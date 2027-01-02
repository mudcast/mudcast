#!/usr/bin/env python3
"""Scoped ops-privacy retention checks for a hosted MUDcast hub.

Proposed hosted configuration (owner-approved policy), NOT measured hub
defaults: per-service redacted diagnostics kept 7 days, encrypted backups
kept 7 days excluding clips/gameplay, rollback quarantine removed only
after a verified restore. This tool only ever touches roots the operator
passes explicitly. It never touches the global journal
(/etc/systemd/journald.conf is never read or written), the live data
directory (except read-only quarantine verification under
<data-dir>/rollback-guard/), revoked-sessions.json or blocks.json, and it
never runs automatically: `check` and `plan-expire` delete nothing, and
`expire` needs --yes plus a typed confirmation token.

Standard library only; no network. Runbook: deploy/README.md
"Ops privacy retention". Exit codes: 0 ok, 1 findings (check) / failure
(expire), 2 refused (bad root, missing confirmation, ambiguous scope).
"""

import argparse
import gzip
import hashlib
import importlib.util
import json
import os
import re
import shutil
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path

TOOL = "ops-retention"
RETENTION_DAYS = 7
CONFIRM_TOKEN = "expire-scoped-retention"
MAX_SCAN_BYTES = 8 * 1024 * 1024

DIAG_NAME = re.compile(r"^mudcast-diag-\d{8}T\d{6}Z\.(log|txt)(\.gz)?$")
BACKUP_NAME = re.compile(r"^mudcast-backup-\d{8}T\d{6}Z\.(age|gpg|enc)$")
MANIFEST_SUFFIX = ".manifest.json"
SHA_SUFFIX = ".sha256"

# Redaction / unredacted-content patterns. Reports carry pattern name and
# line number only, never the matched text.
PATTERNS = [
    ("secret-assignment", re.compile(r"(?i)\b(password|passwd|secret|token|api[_-]?key|authorization)\b\s*[:=]\s*(?!\[redacted\])\S+")),
    ("webhook-url", re.compile(r"https?://[^\s/]+/api/webhooks/")),
    ("email", re.compile(r"[\w.+-]+@[\w-]+\.[\w.-]+")),
    ("principal-subject", re.compile(r"principal:(google|discord|github):(?!\[redacted\])[^\s\"']+")),
    ("private-key", re.compile(r"BEGIN [A-Z ]*PRIVATE KEY")),
    ("pairing-code", re.compile(r"[?&]code=(?!\[redacted\])[A-Za-z0-9-]{4,}")),
]
IPV4 = re.compile(r"\b(?:(?:25[0-5]|2[0-4]\d|1?\d{1,2})\.){3}(?:25[0-5]|2[0-4]\d|1?\d{1,2})\b")


class Refused(Exception):
    pass


def parse_time(text):
    dt = datetime.fromisoformat(text.replace("Z", "+00:00"))
    if dt.tzinfo is None:
        raise ValueError("timestamp needs a timezone offset")
    return dt.astimezone(timezone.utc)


def fmt(dt):
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def root_of_tool():
    return Path(__file__).resolve().parent.parent


# ---------------------------------------------------------------- redaction

def redact_text(text):
    text = re.sub(r"-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----",
                  "[redacted-private-key]", text, flags=re.S)
    text = re.sub(r"https?://[^\s/]+/api/webhooks/\S+", "[redacted-webhook]", text)
    text = re.sub(r"principal:(google|discord|github):[^\s\"']+", r"principal:\1:[redacted]", text)
    text = re.sub(r"[\w.+-]+@[\w-]+\.[\w.-]+", "[redacted-email]", text)
    text = re.sub(r"(?i)\b(password|passwd|secret|token|api[_-]?key|authorization)(\b\s*[:=]\s*)\S+",
                  r"\1\2[redacted]", text)
    text = re.sub(r"(?i)\bBearer\s+\S+", "Bearer [redacted]", text)
    text = re.sub(r"([?&]code=)[A-Za-z0-9-]{4,}", r"\1[redacted]", text)

    def _ip(m):
        return m.group(0) if m.group(0).startswith("127.") else "[redacted-ip]"
    return IPV4.sub(_ip, text)


def scan_lines(lines):
    """Yield (pattern_name, lineno) for the first hit of each pattern."""
    found = []
    seen = set()
    for lineno, line in enumerate(lines, 1):
        for name, rx in PATTERNS:
            if name not in seen and rx.search(line):
                seen.add(name)
                found.append((name, lineno))
        if "ipv4" not in seen:
            for m in IPV4.finditer(line):
                if not m.group(0).startswith("127."):
                    seen.add("ipv4")
                    found.append(("ipv4", lineno))
                    break
        if len(found) == len(PATTERNS) + 1:
            break
    return found


def read_diag_lines(path):
    opener = gzip.open if path.name.endswith(".gz") else open
    with opener(path, "rt", encoding="utf-8", errors="replace") as f:
        return f.read(MAX_SCAN_BYTES).splitlines()


# ---------------------------------------------------------------- roots

def checked_root(value, label):
    """Fail-closed root validation shared by every subcommand."""
    p = Path(value)
    if p.is_symlink() or not p.is_dir():
        raise Refused(f"{label} {value} is not a real directory (symlinked or missing roots are refused)")
    real = p.resolve()
    if str(real) == "/":
        raise Refused(f"{label} {value} resolves to /; refusing")
    if "clips" in real.parts:
        raise Refused(f"{label} {value} is inside a clips/ tree (gameplay is never in scope)")
    return real


def refuse_scoped_overlap(diag, backup, data_dir):
    roots = [x for x in (diag, backup, data_dir) if x is not None]
    for i, a in enumerate(roots):
        for b in roots[i + 1:]:
            if a == b or a in b.parents or b in a.parents:
                raise Refused(f"scoped roots overlap ({a} vs {b}); keep diagnostics, backups and the live data directory separate")


class Findings:
    def __init__(self):
        self.rows = []

    def add(self, level, area, message):
        self.rows.append((level, area, message))

    def fail(self, area, message):
        self.add("FAIL", area, message)

    def warn(self, area, message):
        self.add("WARN", area, message)

    def info(self, area, message):
        self.add("INFO", area, message)

    def has_fail(self):
        return any(level == "FAIL" for level, _, _ in self.rows)

    def print(self):
        for level, area, message in self.rows:
            print(f"{level:4s} [{area}] {message}")


# ---------------------------------------------------------------- diagnostics

def scan_diagnostics(root, now, days, findings):
    candidates = []
    cutoff = now - timedelta(days=days)
    for entry in sorted(root.iterdir()):
        if entry.is_symlink():
            findings.fail("diagnostics", f"{entry.name}: symlinks are refused (expiry never follows them)")
            continue
        if entry.is_dir():
            findings.fail("diagnostics", f"{entry.name}: unexpected subdirectory (diagnostics are flat files only)")
            continue
        if not DIAG_NAME.match(entry.name):
            findings.fail("diagnostics", f"{entry.name}: unexpected name (expected mudcast-diag-<UTC stamp>.log[.gz])")
            continue
        mtime = datetime.fromtimestamp(entry.stat().st_mtime, tz=timezone.utc)
        if mtime < cutoff:
            findings.fail("diagnostics", f"{entry.name}: older than {days} days (mtime {fmt(mtime)})")
            candidates.append(entry)
        if entry.stat().st_mode & 0o077:
            findings.warn("diagnostics", f"{entry.name}: group/world accessible; proposed mode is 0600")
        try:
            hits = scan_lines(read_diag_lines(entry))
        except (OSError, EOFError) as exc:
            findings.fail("diagnostics", f"{entry.name}: unreadable ({exc.__class__.__name__})")
            continue
        for name, lineno in hits:
            findings.fail("diagnostics", f"{entry.name}: unredacted {name} at line {lineno} (export through `redact` again)")
    return candidates


# ---------------------------------------------------------------- backups

def backup_magic_ok(path):
    with open(path, "rb") as f:
        head = f.read(512)
    if path.name.endswith(".age"):
        return head.startswith(b"age-encryption.org"), "age"
    if head.startswith(b"PK\x03\x04") or head[257:262] == b"ustar" or head[:2] == b"\x1f\x8b":
        return False, "plaintext-archive"
    return None, "suffix-only"


def scan_backups(root, now, days, findings):
    candidates = []  # (backup_path, [sidecar paths])
    cutoff = now - timedelta(days=days)
    seen_sidecars = set()
    backups = []
    for entry in sorted(root.iterdir()):
        if entry.name.endswith(MANIFEST_SUFFIX) or entry.name.endswith(SHA_SUFFIX):
            seen_sidecars.add(entry.name)
            continue
        if entry.is_symlink():
            findings.fail("backups", f"{entry.name}: symlink refused")
            continue
        if entry.is_dir() or not BACKUP_NAME.match(entry.name):
            findings.fail("backups", f"{entry.name}: unexpected entry (expected encrypted mudcast-backup-<UTC stamp>.age plus a .manifest.json sidecar; plaintext/clips archives are refused)")
            continue
        backups.append(entry)
    newest = None
    newest_mtime = None
    for entry in backups:
        mtime = datetime.fromtimestamp(entry.stat().st_mtime, tz=timezone.utc)
        if newest_mtime is None or mtime > newest_mtime:
            newest, newest_mtime = entry, mtime
    for entry in backups:
        mtime = datetime.fromtimestamp(entry.stat().st_mtime, tz=timezone.utc)
        expired = mtime < cutoff
        ok, kind = backup_magic_ok(entry)
        if ok is False:
            findings.fail("backups", f"{entry.name}: not encrypted ({kind} magic; plaintext backups are refused)")
        elif kind == "suffix-only":
            findings.warn("backups", f"{entry.name}: encryption magic not verified (.gpg/.enc suffix only); prefer .age")
        if entry.stat().st_mode & 0o077:
            findings.warn("backups", f"{entry.name}: group/world accessible; proposed mode is 0600")
        sidecars = []
        manifest = entry.with_name(entry.name + MANIFEST_SUFFIX)
        if manifest.is_symlink() or not manifest.is_file():
            findings.fail("backups", f"{entry.name}: missing manifest sidecar {manifest.name}")
        else:
            sidecars.append(manifest)
            try:
                doc = json.loads(manifest.read_text(encoding="utf-8"))
            except (OSError, ValueError):
                findings.fail("backups", f"{manifest.name}: unreadable or invalid JSON")
                doc = None
            if isinstance(doc, dict):
                if doc.get("format") != 1:
                    findings.fail("backups", f"{manifest.name}: format is not 1")
                try:
                    created = parse_time(str(doc.get("created_at", "")))
                    if created < cutoff:
                        expired = True
                        findings.fail("backups", f"{entry.name}: manifest created_at {fmt(created)} is older than {days} days")
                except ValueError:
                    findings.fail("backups", f"{manifest.name}: created_at is missing or unparsable")
                excludes = doc.get("excludes") or []
                includes = doc.get("includes") or []
                if "clips" not in excludes:
                    findings.fail("backups", f"{manifest.name}: excludes does not list \"clips\" (gameplay/clip media must stay out of backups)")
                for item in includes:
                    parts = Path(str(item)).parts
                    if "clips" in parts or str(item).endswith(".mcast"):
                        findings.fail("backups", f"{manifest.name}: includes names clip/gameplay data ({item})")
                for required in ("blocks.json", "revoked-sessions.json"):
                    if required not in includes:
                        findings.fail("backups", f"{manifest.name}: includes omits {required} (expiry must never outlive revocation/block state in a restore)")
                digest = sha256_file(entry)
                if doc.get("sha256") and doc["sha256"] != digest:
                    findings.fail("backups", f"{manifest.name}: sha256 does not match the ciphertext")
                if not doc.get("sha256"):
                    findings.warn("backups", f"{manifest.name}: no sha256 recorded")
            elif doc is not None:
                findings.fail("backups", f"{manifest.name}: manifest is not a JSON object")
        sha_file = entry.with_name(entry.name + SHA_SUFFIX)
        if sha_file.is_file() and not sha_file.is_symlink():
            sidecars.append(sha_file)
            try:
                recorded = sha_file.read_text(encoding="utf-8").split()[0]
                if recorded != sha256_file(entry):
                    findings.fail("backups", f"{sha_file.name}: sha256 does not match the ciphertext")
            except (OSError, IndexError):
                findings.fail("backups", f"{sha_file.name}: unreadable")
        if expired:
            findings.fail("backups", f"{entry.name}: older than {days} days (mtime {fmt(mtime)})")
            if entry == newest:
                findings.fail("backups", f"{entry.name}: newest backup is expired; refusing to expire the last backup (make a current encrypted backup first)")
            else:
                candidates.append((entry, sidecars))
    return candidates


# ---------------------------------------------------------------- quarantine

def load_guard():
    path = root_of_tool() / "deploy" / "rollback" / "rollback_guard.py"
    spec = importlib.util.spec_from_file_location("rollback_guard_for_retention", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def scan_quarantines(data_dir, findings):
    """Read-only. Returns quarantine dirs eligible after confirmed recovery."""
    candidates = []
    qroot = data_dir / "rollback-guard"
    if not qroot.is_dir():
        findings.info("quarantine", "no rollback-guard quarantine under the data directory")
        return candidates
    try:
        guard = load_guard()
    except Exception:
        findings.fail("quarantine", "rollback_guard.py could not be loaded; quarantine state is unverified (fail closed)")
        return candidates
    for qdir in sorted(p for p in qroot.iterdir() if p.is_dir()):
        if qdir.is_symlink():
            findings.fail("quarantine", f"{qdir.name}: symlinked quarantine refused")
            continue
        try:
            manifest = guard.verify_quarantine(str(qdir))
        except Exception as exc:
            findings.fail("quarantine", f"{qdir.name}: not intact/unverified ({exc})")
            continue
        latest_purge = None
        for raw in manifest.get("blocks_history") or []:
            try:
                when = parse_time(str((raw or {}).get("purge_at", "")))
            except ValueError:
                continue
            if latest_purge is None or when > latest_purge:
                latest_purge = when
        purge_note = f"; latest retained-block purge_at {fmt(latest_purge)}" if latest_purge else ""
        if not manifest.get("complete"):
            findings.fail("quarantine", f"{qdir.name}: incomplete quarantine (clear by hand per deploy/README.md, never by expiry)")
        elif not manifest.get("restored_at"):
            findings.info("quarantine", f"{qdir.name}: held, unrestored rollback in progress or pending restore{purge_note}")
        else:
            findings.info("quarantine", f"{qdir.name}: restored at {manifest['restored_at']}; eligible for cleanup only with --confirm-quarantine-recovered{purge_note}")
            candidates.append(qdir)
    return candidates


# ---------------------------------------------------------------- shipped config

def check_shipped_config(caddyfile, unit_file, findings):
    root = root_of_tool()
    caddy = Path(caddyfile) if caddyfile else root / "deploy" / "Caddyfile"
    try:
        active = [ln.strip() for ln in caddy.read_text(encoding="utf-8").splitlines()
                  if ln.strip() and not ln.strip().startswith("#")]
    except OSError:
        findings.fail("config", f"{caddy}: unreadable")
        active = []
    for ln in active:
        if re.match(r"log(\s|\{|$)", ln):
            findings.fail("config", "Caddyfile has an active log directive (hosted policy: access logs off)")
        if re.search(r"(?i)google-analytics|googletagmanager|analytics\.js|beacon", ln):
            findings.fail("config", "Caddyfile names a third-party analytics/beacon (hosted policy: none)")
    findings.info("config", "Caddy access logging: no active log directive in the shipped Caddyfile (proposed hosted setting; verify the installed file on the host)")
    unit = Path(unit_file) if unit_file else root / "deploy" / "mudcast-server.service"
    try:
        text = unit.read_text(encoding="utf-8")
    except OSError:
        findings.fail("config", f"{unit}: unreadable")
        text = ""
    if "LogRateLimit" not in text:
        findings.warn("config", "shipped service unit has no LogRateLimit; install deploy/mudcast-diagnostics.conf (per-service bound, journal untouched)")
    findings.info("config", "global journald configuration is out of scope and was not read or changed")


# ---------------------------------------------------------------- commands

def resolve_roots(args, *, for_expire):
    diag = checked_root(args.diagnostics_dir, "diagnostics-dir") if args.diagnostics_dir else None
    backup = checked_root(args.backup_dir, "backup-dir") if args.backup_dir else None
    data_dir = checked_root(args.data_dir, "data-dir") if args.data_dir else None
    refuse_scoped_overlap(diag, backup, data_dir)
    if for_expire and diag is None and backup is None and data_dir is None:
        raise Refused("expire needs at least one explicit scoped root (--diagnostics-dir, --backup-dir and/or --data-dir for quarantine)")
    return diag, backup, data_dir


def run_scan(args, findings):
    now = parse_time(args.now) if args.now else datetime.now(timezone.utc)
    diag, backup, data_dir = resolve_roots(args, for_expire=False)
    if diag is None:
        findings.info("diagnostics", "no --diagnostics-dir supplied; skipped (proposed hosted path: /var/log/mudcast-diagnostics)")
    if backup is None:
        findings.info("backups", "no --backup-dir supplied; skipped (proposed hosted path: operator-chosen encrypted backup root)")
    if data_dir is None:
        findings.info("quarantine", "no --data-dir supplied; quarantine skipped")
    diag_candidates = scan_diagnostics(diag, now, args.retention_days, findings) if diag else []
    backup_candidates = scan_backups(backup, now, args.retention_days, findings) if backup else []
    quarantine_candidates = scan_quarantines(data_dir, findings) if data_dir else []
    check_shipped_config(args.caddyfile, args.unit_file, findings)
    return diag_candidates, backup_candidates, quarantine_candidates


def cmd_check(args):
    findings = Findings()
    run_scan(args, findings)
    findings.print()
    print(f"result: {'FAIL' if findings.has_fail() else 'OK'} (check is read-only; nothing was deleted)")
    return 1 if findings.has_fail() else 0


def print_plan(diag_candidates, backup_candidates, quarantine_candidates, findings):
    findings.print()
    for p in diag_candidates:
        print(f"would expire diagnostics: {p}")
    for p, sidecars in backup_candidates:
        print(f"would expire backup: {p} (+ {', '.join(s.name for s in sidecars) or 'no sidecars'})")
    for p in quarantine_candidates:
        print(f"would remove restored quarantine (needs --confirm-quarantine-recovered): {p}")
    if not (diag_candidates or backup_candidates or quarantine_candidates):
        print("would expire: nothing")


def cmd_plan_expire(args):
    findings = Findings()
    diag_c, backup_c, quar_c = run_scan(args, findings)
    print_plan(diag_c, backup_c, quar_c, findings)
    print("result: plan only; nothing was deleted")
    return 0


def cmd_expire(args):
    if not args.yes:
        raise Refused("expire needs --yes (without it, use plan-expire)")
    if args.confirm_expire != CONFIRM_TOKEN:
        raise Refused(f"expire needs --confirm-expire {CONFIRM_TOKEN}")
    findings = Findings()
    now = parse_time(args.now) if args.now else datetime.now(timezone.utc)
    diag, backup, data_dir = resolve_roots(args, for_expire=True)
    diag_c = scan_diagnostics(diag, now, args.retention_days, findings) if diag else []
    backup_c = scan_backups(backup, now, args.retention_days, findings) if backup else []
    quar_c = scan_quarantines(data_dir, findings) if data_dir else []
    findings.print()
    print_plan(diag_c, backup_c, quar_c, Findings())
    candidate_names = {p.name for p in diag_c} | {p.name for p, _ in backup_c}
    def _is_candidate_row(message):
        return message.split(":")[0] in candidate_names and ("older than" in message or "unredacted" in message)
    blockers = [m for level, _, m in findings.rows if level == "FAIL" and not _is_candidate_row(m)]
    if blockers:
        print("result: REFUSED, findings above must be resolved first; nothing was deleted", file=sys.stderr)
        return 2
    removed = 0
    for p in diag_c:
        p.unlink()
        removed += 1
        print(f"expired diagnostics: {p}")
    for p, sidecars in backup_c:
        for sidecar in sidecars:
            Path(sidecar).unlink()
        p.unlink()
        removed += 1
        print(f"expired backup: {p}")
    if quar_c and not args.confirm_quarantine_recovered:
        for p in quar_c:
            print(f"held quarantine (recovery not confirmed with --confirm-quarantine-recovered): {p}")
    elif quar_c:
        guard = load_guard()
        for p in quar_c:
            manifest = guard.verify_quarantine(str(p))  # re-verify immediately before removal
            if not manifest.get("complete") or not manifest.get("restored_at"):
                raise Refused(f"{p}: no longer a complete restored quarantine; refusing")
            shutil.rmtree(p)
            removed += 1
            print(f"removed restored quarantine: {p}")
    print(f"result: expired {removed} item(s) within the scoped roots only")
    return 0


def cmd_redact(args):
    src = Path(args.input)
    if src.is_symlink() or not src.is_file():
        raise Refused(f"--input {src} is not a regular file")
    out = Path(args.output)
    now = parse_time(args.now) if args.now else datetime.now(timezone.utc)
    name = f"mudcast-diag-{now.strftime('%Y%m%dT%H%M%SZ')}.log"
    if out.is_dir():
        target = out / name
    elif not out.exists() and DIAG_NAME.match(out.name) and out.parent.is_dir():
        target = out
    else:
        raise Refused("--output must be an existing diagnostics directory or a new mudcast-diag-<UTC stamp>.log path in an existing directory; existing files are never overwritten")
    text = redact_text(src.read_text(encoding="utf-8", errors="replace"))
    hits = scan_lines(text.splitlines())
    if hits:
        raise Refused(f"redaction left patterns {[n for n, _ in hits]}; refusing to write (see `redact` patterns in the runbook)")
    fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write(text)
    print(f"wrote {target} (mode 0600)")
    return 0


def build_parser():
    p = argparse.ArgumentParser(prog=TOOL, description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="command")
    for name in ("check", "plan-expire", "expire"):
        sp = sub.add_parser(name, help=name)
        sp.add_argument("--diagnostics-dir")
        sp.add_argument("--backup-dir")
        sp.add_argument("--data-dir")
        sp.add_argument("--caddyfile")
        sp.add_argument("--unit-file")
        sp.add_argument("--retention-days", type=int, default=RETENTION_DAYS)
        sp.add_argument("--now", help=argparse.SUPPRESS)
    e = sub.choices["expire"]
    e.add_argument("--yes", action="store_true", help="perform the scoped expiry")
    e.add_argument("--confirm-expire", default="", help=f"must equal {CONFIRM_TOKEN}")
    e.add_argument("--confirm-quarantine-recovered", action="store_true",
                   help="confirm the named quarantines were restored and verified (rollback_guard.py restore)")
    r = sub.add_parser("redact", help="redact one exported journal/diag file into the scoped diagnostics dir")
    r.add_argument("--input", required=True)
    r.add_argument("--output", required=True, help="diagnostics directory, or a mudcast-diag-<UTC stamp>.log path")
    r.add_argument("--now", help=argparse.SUPPRESS)
    return p


def main(argv=None):
    args = build_parser().parse_args(argv)
    if not getattr(args, "command", None):
        build_parser().print_help()
        return 2
    if getattr(args, "retention_days", RETENTION_DAYS) < 1:
        print("error: --retention-days must be at least 1", file=sys.stderr)
        return 2
    try:
        if args.command == "check":
            return cmd_check(args)
        if args.command == "plan-expire":
            return cmd_plan_expire(args)
        if args.command == "expire":
            return cmd_expire(args)
        if args.command == "redact":
            return cmd_redact(args)
    except Refused as exc:
        print(f"refused: {exc}", file=sys.stderr)
        return 2
    except (OSError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2
    return 2


if __name__ == "__main__":
    sys.exit(main())
