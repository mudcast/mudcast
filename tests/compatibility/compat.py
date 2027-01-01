#!/usr/bin/env python3
"""MUDcast compatibility kit: result records, validation, redaction, greeting run.

Standard library only. Makes no external connections. `greeting` runs
scripts/engine-output.py (loopback only, Linux only).

Exit: 0 ok, 1 invalid record or failed check, 2 usage or setup error.
"""

import argparse
import datetime
import hashlib
import json
import os
import re
import socket
import subprocess
import sys
import tempfile
import threading

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
HARNESS = os.path.join(REPO, "scripts", "engine-output.py")
# Must match the --mudcast/--hub-bin defaults in scripts/engine-output.py.
DEFAULT_MUDCAST = os.path.join(REPO, "dist", "web", "downloads", "release", "mudcast-linux-x64")
DEFAULT_HUB_BIN = os.path.join(REPO, "dist", "bin", "mudcast-server")
SCHEMA = "mudcast-compat/1"

CHECKS = {
    # Connect-and-greet only. Never enough for "compatible".
    "greeting": {
        "greeting_after_delay": "Server greeting reaches a watcher no earlier than the delay",
        "late_joiner_not_ahead": "A late joiner cannot read the greeting before the delay",
        "passthrough": "The local client still receives the greeting",
        "clean_stop": "Stream stops and processes exit",
    },
    "gameplay": {
        "commands_and_output": "Login and at least two commands; output is published in order",
        "secret_not_published": "Password/ECHO-off input is absent from stream, clip and logs",
        "delay_enforced": "Nothing is visible before the effective delay, clips included",
        "mask_blackout": "Mask and blackout suppress output, GMCP, AI and map frames",
        "panic_purge": "Panic purges the unpublished delay ring",
        "client_unaffected": "Play in the local client is unchanged while streaming",
        "clean_stop": "Stream stops; the game session stays usable",
    },
    "native": {
        "no_proxy_required": "The game server publishes itself, with no proxy or client add-on",
        "playing_state_gate": "Only in-game output is sent; login and secret prompts are dropped",
        "policy_delay": "The MUD policy minimum delay is enforced",
        "native_panic": "In-game panic control purges unpublished output",
        "no_telnet_credentials": "No broadcaster token or secret crosses Telnet",
    },
}
LEVELS = ["untested", "tested", "compatible", "native"]
STATUSES = ("pass", "fail", "not_run", "not_applicable")
INTEGRATIONS = ("proxy", "client-package", "gateway", "native")
IDENTITY = ("unverified", "hub-verified")
PRIVACY = ("none", "heuristic", "structural")
EVIDENCE_KINDS = ("harness-output", "log-excerpt", "screenshot", "attestation", "note")

# Best-effort patterns. A person must still review evidence before sharing it.
REDACTIONS = [
    ("private-key", re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|\Z)", re.S)),
    ("session-cookie", re.compile(r"mudcast_session=(?!\[)[^\s;\"']+")),
    ("bearer-token", re.compile(r"(?i)\bbearer\s+(?!\[)[A-Za-z0-9._~+/=-]{8,}")),
    ("secret", re.compile(r"(?i)\b(password|passwd|token|secret|api[_-]?key)(\s*[=:]\s*)(?!\[)[^\s,;\"']+")),
    ("mud-login", re.compile(r"(?im)^(\s*>?\s*connect\s+)(?!\[)\S+[ \t]+\S+")),
    ("device-code", re.compile(r"(?i)\b(code:?\s+)[A-Z2-9]{3}-?[A-Z2-9]{3}\b")),
    ("email", re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}")),
    ("home-path", re.compile(r"(/home/|/Users/|[A-Za-z]:\\Users\\)(?!\[)[^/\\\s\"']+")),
    ("ip-address", re.compile(r"\b(?!127\.|0\.0\.0\.0)(?:\d{1,3}\.){3}\d{1,3}\b")),
]


def redact(text):
    """Return (clean_text, sorted names of the patterns that matched)."""
    found = set()
    for name, pat in REDACTIONS:
        def sub(m, name=name):
            found.add(name)
            keep = ""
            if name == "secret":
                keep = m.group(1) + m.group(2)
            elif name in ("mud-login", "device-code", "home-path"):
                keep = m.group(1)
            return keep + "[REDACTED:" + name + "]"
        text = pat.sub(sub, text)
    return text, sorted(found)


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for block in iter(lambda: fh.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def template():
    return {
        "schema": SCHEMA,
        "claim": "untested",
        "run_date": None,
        "subject": {"name": "", "version": "", "encoding": "utf-8",
                    "integration": "proxy", "synthetic": False},
        "revision": {"commit": None, "dirty": None, "binaries_sha256": {}},
        "capabilities": {
            "identity": {"status": "unverified", "evidence": []},
            "privacy_filter": {"mode": "heuristic", "evidence": []},
            "delay_sec": None,
        },
        "checks": {group: {cid: {"status": "not_run", "evidence": [], "note": ""}
                           for cid in ids} for group, ids in CHECKS.items()},
        "evidence": [],
        "privacy": {"redaction_reviewed": False},
        "limitations": [],
    }


def supported_level(rec):
    """Highest claim the record's checks support."""
    checks = rec["checks"]
    statuses = [c["status"] for g in checks.values() for c in g.values()]
    if not any(s in ("pass", "fail") for s in statuses):
        return "untested"
    if ("fail" in statuses or rec["subject"]["synthetic"]
            or any(c["status"] != "pass" for c in checks["gameplay"].values())):
        return "tested"
    if (rec["subject"]["integration"] == "native"
            and all(c["status"] == "pass" for c in checks["native"].values())):
        return "native"
    return "compatible"


def validate(rec, base_dir):
    """Return a list of problems; empty means valid."""
    errors = []
    try:
        _validate(rec, base_dir, errors)
    except (KeyError, TypeError, AttributeError) as exc:
        errors.append("malformed record: %s %s" % (type(exc).__name__, exc))
    return errors


def _validate(rec, base_dir, errors):
    want = template()
    if rec.get("schema") != SCHEMA:
        errors.append("schema must be " + SCHEMA)
    if set(rec) != set(want):
        errors.append("top-level keys must be exactly: " + ", ".join(sorted(want)))
        return
    subject, caps = rec["subject"], rec["capabilities"]
    if subject["integration"] not in INTEGRATIONS:
        errors.append("subject.integration must be one of " + ", ".join(INTEGRATIONS))
    if not isinstance(subject["synthetic"], bool):
        errors.append("subject.synthetic must be true or false")

    evidence, root = {}, os.path.realpath(base_dir)
    for item in rec["evidence"]:
        eid, rel = item.get("id"), item.get("path")
        if not eid or eid in evidence:
            errors.append("evidence ids must be present and unique")
            continue
        evidence[eid] = item
        if item.get("kind") not in EVIDENCE_KINDS:
            errors.append(eid + ": unknown evidence kind")
        path = os.path.realpath(os.path.join(root, str(rel)))
        if not rel or os.path.isabs(str(rel)) or not path.startswith(root + os.sep):
            errors.append(eid + ": path must be relative and inside the record's directory")
        elif not os.path.isfile(path):
            errors.append(eid + ": file not found")
        else:
            if sha256(path) != item.get("sha256"):
                errors.append(eid + ": sha256 does not match the file")
            with open(path, "rb") as fh:
                data = fh.read()
            try:
                found = redact(data.decode("utf-8"))[1]
            except UnicodeDecodeError:
                found = []
                if item.get("kind") != "screenshot":
                    errors.append(eid + ": only screenshots may be binary")
            if found:
                errors.append(eid + ": unredacted " + ", ".join(found))

    def refs(where, ids, required):
        if required and not ids:
            errors.append(where + ": needs evidence")
        for i in ids:
            if i not in evidence:
                errors.append(where + ": unknown evidence id " + str(i))

    if set(rec["checks"]) != set(CHECKS):
        errors.append("checks must have groups: " + ", ".join(CHECKS))
        return
    ran = False
    for group, ids in CHECKS.items():
        if set(rec["checks"][group]) != set(ids):
            errors.append("checks.%s must list exactly: %s" % (group, ", ".join(ids)))
            return
        for cid, c in rec["checks"][group].items():
            where = group + "." + cid
            if c["status"] not in STATUSES:
                errors.append(where + ": bad status")
            ran = ran or c["status"] in ("pass", "fail")
            refs(where, c["evidence"], c["status"] in ("pass", "fail"))
            if c["status"] == "not_applicable" and not c["note"]:
                errors.append(where + ": not_applicable needs a note")
            if group == "native" and c["status"] == "pass" and subject["integration"] != "native":
                errors.append(where + ": native checks cannot pass for a non-native integration")

    identity, privacy = caps["identity"], caps["privacy_filter"]
    if identity["status"] not in IDENTITY:
        errors.append("capabilities.identity.status must be one of " + ", ".join(IDENTITY))
    refs("capabilities.identity", identity["evidence"], identity["status"] == "hub-verified")
    if identity["status"] == "hub-verified" and not any(
            evidence.get(i, {}).get("kind") == "attestation" for i in identity["evidence"]):
        errors.append("capabilities.identity: hub-verified needs attestation evidence")
    if privacy["mode"] not in PRIVACY:
        errors.append("capabilities.privacy_filter.mode must be one of " + ", ".join(PRIVACY))
    refs("capabilities.privacy_filter", privacy["evidence"], privacy["mode"] == "structural")
    if privacy["mode"] == "structural" and subject["integration"] in ("proxy", "client-package"):
        errors.append("capabilities.privacy_filter: %s line filtering is not structural" % subject["integration"])

    if ran:
        try:
            day = datetime.date.fromisoformat(rec["run_date"])
            # One day of slack for time zones ahead of UTC.
            if day > datetime.datetime.now(datetime.timezone.utc).date() + datetime.timedelta(days=1):
                errors.append("run_date is in the future")
        except (TypeError, ValueError):
            errors.append("run_date must be YYYY-MM-DD once a check has run")
        if not subject["name"] or not subject["version"]:
            errors.append("subject.name and subject.version are required")
        if not re.fullmatch(r"[0-9a-f]{7,40}", str(rec["revision"]["commit"])):
            errors.append("revision.commit must be a git hash")
        if not isinstance(rec["revision"]["dirty"], bool):
            errors.append("revision.dirty must be true or false")
        if not isinstance(caps["delay_sec"], int) or caps["delay_sec"] < 0:
            errors.append("capabilities.delay_sec must be a non-negative integer")

    if rec["claim"] not in LEVELS:
        errors.append("claim must be one of " + ", ".join(LEVELS))
    else:
        top = supported_level(rec)
        if LEVELS.index(rec["claim"]) > LEVELS.index(top):
            errors.append("claim '%s' exceeds what the checks support ('%s')" % (rec["claim"], top))
        if LEVELS.index(rec["claim"]) >= 2 and rec["privacy"]["redaction_reviewed"] is not True:
            errors.append("privacy.redaction_reviewed must be true to claim " + rec["claim"])

    found = redact(json.dumps(rec, ensure_ascii=False))[1]
    if found:
        errors.append("record contains unredacted " + ", ".join(found))


def from_harness(result, names, revision, run_date, out_dir):
    """Write one greeting-only record per (name, synthetic) from engine-output.py results."""
    evidence_name = "harness-output.json"
    path = os.path.join(out_dir, evidence_name)
    with open(path, "w", encoding="utf-8") as fh:
        json.dump(result, fh, indent=1)
        fh.write("\n")
    rows = result["checks"]
    mapping = {"greeting_after_delay": ["marker_via_watcher_after_delay"],
               "late_joiner_not_ahead": ["late_joiner_not_ahead_of_delay"],
               "passthrough": ["proxy_passthrough_marker"],
               "clean_stop": ["stopped", "cleanup"]}
    written = []
    for name, synthetic in names:
        rec = template()
        rec.update(run_date=run_date)
        rec["subject"].update(name=name, version="synthetic" if synthetic else "unspecified",
                              synthetic=synthetic)
        rec["revision"] = dict(revision, binaries_sha256=result.get("binaries_sha256", {}))
        rec["capabilities"]["delay_sec"] = result["delay_sec"]
        rec["evidence"] = [{"id": "harness", "kind": "harness-output", "path": evidence_name,
                            "sha256": sha256(path), "description": "engine-output.py results"}]
        for cid, sources in mapping.items():
            hits = [[r for r in rows if r["check"] == s and r["engine"] in (name, "")] for s in sources]
            if any(not r["ok"] for h in hits for r in h):
                status = "fail"
            elif all(hits):
                status = "pass"
            else:
                status = "not_run"
            rec["checks"]["greeting"][cid].update(
                status=status, evidence=["harness"] if status != "not_run" else [])
        rec["claim"] = "untested" if supported_level(rec) == "untested" else "tested"
        rec["limitations"] = ["Greeting only: no login, commands or gameplay.",
                              "Loopback with synthetic auth; identity is unverified.",
                              "revision is the checkout at run time; the binaries were not "
                              "necessarily built from it (see binaries_sha256)."]
        dest = os.path.join(out_dir, name + ".result.json")
        with open(dest, "w", encoding="utf-8") as fh:
            json.dump(rec, fh, indent=2)
            fh.write("\n")
        written.append(dest)
    return written


class SyntheticGreeter:
    """Loopback TCP server that sends a fixed greeting. Not a MUD engine."""

    def __init__(self, banner):
        self.banner, self.conns = banner, []
        self.srv = socket.socket()
        self.srv.bind(("127.0.0.1", 0))
        self.srv.listen(4)
        self.port = self.srv.getsockname()[1]
        threading.Thread(target=self._run, daemon=True).start()

    def _run(self):
        while True:
            try:
                conn, _ = self.srv.accept()
                self.conns.append(conn)
                conn.sendall((self.banner + "\r\n").encode())
            except OSError:
                return

    def close(self):
        for s in [self.srv, *self.conns]:
            s.close()


def git_revision():
    """Read-only; --no-optional-locks keeps `status` from writing the index."""
    def run(*args):
        return subprocess.run(["git", "--no-optional-locks", "-C", REPO, *args],
                              capture_output=True, text=True, check=True).stdout.strip()
    return {"commit": run("rev-parse", "HEAD"), "dirty": bool(run("status", "--porcelain"))}


def _greeting_clashes(out):
    """Existing greeting outputs in --out that a run would overwrite."""
    if not os.path.isdir(out):
        return []
    found = []
    if os.path.exists(os.path.join(out, "harness-output.json")):
        found.append("harness-output.json")
    found += sorted(f for f in os.listdir(out) if f.endswith(".result.json"))
    return found


def cmd_greeting(args):
    if args.sample == bool(args.engines):
        print("error: give exactly one of --sample or --engines", file=sys.stderr)
        return 2
    try:
        revision = git_revision()
    except (OSError, subprocess.CalledProcessError):
        print("error: greeting record writing needs a git checkout for the repository root "
              "(git rev-parse HEAD failed); run test_compat.py and validate instead",
              file=sys.stderr)
        return 2
    if args.delay < 3:
        print("error: --delay must be >= 3 (got %s)" % args.delay, file=sys.stderr)
        return 2
    if os.path.exists(args.out) and not os.path.isdir(args.out):
        print("error: greeting --out %s exists and is not a directory; pass a directory path"
              % args.out, file=sys.stderr)
        return 2
    if not args.overwrite:
        clashes = _greeting_clashes(args.out)
        if clashes:
            print("error: greeting would overwrite existing file(s) in %s: %s; "
                  "use a fresh --out directory or pass --overwrite to replace them"
                  % (args.out, ", ".join(clashes)), file=sys.stderr)
            return 2
    for label, given, default, flag, build in (
            ("mudcast", args.mudcast, DEFAULT_MUDCAST, "--mudcast", "./cmd/mudcast"),
            ("mudcast-server", args.hub_bin, DEFAULT_HUB_BIN, "--hub-bin", "./cmd/mudcast-server")):
        path = os.path.abspath(given) if given else default
        if not (os.path.isfile(path) and os.access(path, os.X_OK)):
            print("error: greeting needs an executable %s binary at %s; "
                  "build it locally (go build -o %s %s) or pass %s <path-to-%s>"
                  % (label, path, path, build, flag, label), file=sys.stderr)
            return 2
    os.makedirs(args.out, exist_ok=True)
    greeters = []
    with tempfile.TemporaryDirectory(prefix="mudcast-compat-") as tmp:
        try:
            pattern = args.engines
            if args.sample:
                for n in ("synthetic-a", "synthetic-b"):
                    banner = "Welcome to the %s test greeting." % n
                    g = SyntheticGreeter(banner)
                    greeters.append(g)
                    with open(os.path.join(tmp, n + ".json"), "w", encoding="utf-8") as fh:
                        json.dump({"name": n, "port": g.port, "banner": banner, "encoding": "utf8"}, fh)
                pattern = os.path.join(tmp, "*.json")
            out = os.path.join(tmp, "harness.out")
            cmd = [sys.executable, "-I", HARNESS, "--engines", pattern, "--output", out,
                   "--delay", str(args.delay)]
            if args.mudcast:
                cmd += ["--mudcast", os.path.abspath(args.mudcast)]
            if args.hub_bin:
                cmd += ["--hub-bin", os.path.abspath(args.hub_bin)]
            code = subprocess.run(cmd).returncode
            if not os.path.exists(out):
                return 2
            with open(out, encoding="utf-8") as fh:
                result = json.load(fh)
        finally:
            for g in greeters:
                g.close()
    names = sorted({r["engine"] for r in result["checks"] if r["engine"]})
    today = datetime.datetime.now(datetime.timezone.utc).date().isoformat()
    for dest in from_harness(result, [(n, args.sample) for n in names], revision, today, args.out):
        print("record", dest)
    return code


def main(argv=None):
    ap = argparse.ArgumentParser(prog="compat.py", description=__doc__.split("\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("new", help="write a blank result record")
    p.add_argument("output")
    p = sub.add_parser("validate", help="validate result records")
    p.add_argument("records", nargs="+")
    p = sub.add_parser("redact", help="write a redacted copy of a text file")
    p.add_argument("input")
    p.add_argument("output")
    p = sub.add_parser("hash", help="print sha256 of evidence files")
    p.add_argument("files", nargs="+")
    p = sub.add_parser("greeting", help="loopback greeting checks (Linux, built binaries)")
    p.add_argument("--sample", action="store_true", help="use two built-in synthetic greeters")
    p.add_argument("--engines", help="quoted glob of local engine JSON descriptors")
    p.add_argument("--out", required=True, help="output directory")
    p.add_argument("--delay", type=int, default=5)
    p.add_argument("--mudcast")
    p.add_argument("--hub-bin")
    p.add_argument("--overwrite", action="store_true",
                   help="replace existing greeting outputs in --out (default: refuse)")
    args = ap.parse_args(argv)
    try:
        if args.cmd == "new":
            with open(args.output, "x", encoding="utf-8") as fh:
                json.dump(template(), fh, indent=2)
                fh.write("\n")
            return 0
        if args.cmd == "redact":
            with open(args.input, encoding="utf-8", errors="replace") as fh:
                text, found = redact(fh.read())
            with open(args.output, "x", encoding="utf-8") as fh:
                fh.write(text)
            print("redacted:", ", ".join(found) or "nothing matched (review by hand anyway)")
            return 0
        if args.cmd == "hash":
            for f in args.files:
                print(sha256(f), f)
            return 0
        if args.cmd == "greeting":
            return cmd_greeting(args)
        failed = 0
        for path in args.records:
            with open(path, encoding="utf-8") as fh:
                rec = json.load(fh)
            errors = validate(rec, os.path.dirname(os.path.abspath(path)))
            if errors:
                failed = 1
                for e in errors:
                    print("INVALID %s: %s" % (path, e))
            else:
                print("OK %s claim=%s supports=%s identity=%s privacy=%s" % (
                    path, rec["claim"], supported_level(rec),
                    rec["capabilities"]["identity"]["status"],
                    rec["capabilities"]["privacy_filter"]["mode"]))
        return failed
    except (OSError, ValueError, subprocess.CalledProcessError) as exc:
        print("error:", exc, file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
