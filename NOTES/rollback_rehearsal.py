#!/usr/bin/env python3
"""Rollback rehearsal with the REAL previous binary (NOTES/HANDOFF-LOCAL.md §24).

Offline, loopback only, on a disposable synthetic data directory:

  P0  binaries: SHA-256, go version -m, -h flag sets; P0b: which feature strings the
      previous binary contains at all (blocks, lifecycle, visibility, version check)
  P1  this release, dev mode: seeds a public and an unlisted stream and clip
      through the real pairing, ingest and clip routes (loopback webhook sink)
  P2  hub stopped: three synthetic MUD records are added by hand (no domain,
      no telnet address, so neither release has anything to fetch)
  P0c production identity-secret refusals: the candidate refuses to start in
      production with MUDCAST_IDENTITY_SECRET missing or equal to the session
      secret (both synthetic, per run, never recorded)
  P3  this release, production mode with a synthetic edge config: listings are
      reviewed and blocks recorded, lifted and expired on the operator socket;
      a Google session's handle is the pseudonym keyed by the identity secret,
      and a session-bound (github) grant's canonical principal is copied from
      GET /principals and blocked as a principal target (blocks.json v3)
  P4  deploy/rollback/rollback_guard.py plan / apply / verify (quarantine);
      two clips 40 days old are seeded by hand first (TTL 30 d): one public,
      one unlisted, so each release's clip retention is exercised across the window.
      Apply needs BOTH decisions acknowledged (--accept-ttl-blocks and
      --accept-principal-blocks): unacknowledged (or ttl-only) apply exits 3
      writing nothing; acknowledged apply holds the principal block only in
      the quarantine manifest (blocks_principal), never in the live v1 file
  P4d deploy/rollback/rollback_launch.py --check on the quarantined copy: every
      refusal (another binary, a renamed binary, -read-only missing or negated,
      another data directory) and the one passing check — the gate before anything runs
  P4b what if apply is skipped: the launcher refuses (checked first), then the
      previous binary is started BY HAND on a second, untouched copy
  P4c this release on that copy afterwards (what the skip costs)
  P4e stale data and recovery on a third copy: apply, then this release runs
      there and writes an unlisted clip; the launcher refuses (3); restore,
      apply again, and the launcher passes again
  P5  the previous binary serves the copy (dev mode) STARTED BY HAND without
      -read-only (the launcher refuses that start: checked first): the negative
      control — a blocked broadcaster pairs, ingests over batch AND WebSocket,
      and is announced; then production mode, then -clip-saves=false; one
      public clip is saved meanwhile so the older release rewrites
      directory.json its way; a launcher --check afterwards must still pass
      (a restart of the older release is legitimate)
  P6  the previous binary STARTED THROUGH THE LAUNCHER with -read-only (dev
      mode): the blocked actor's every path — pairing, batch, WebSocket, clip
      save, MUD verification — is refused; /v1/streams stays empty; the sink
      receives nothing. P6a: the same in production mode behind the synthetic
      edge. This is the proof that -read-only suffices for this binary.
  P7  rollback_guard.py restore / verify
  P8  this release serves the copy again (production mode, operator socket,
      sink; the launcher refuses on the restored copy), then dev mode, then
      the public controls
  P11 plan again: must answer "apply needed" (it is this release's data now)

Every step is recorded as a receipt (JSON, plus a markdown summary on stdout
or --receipt-md): commands, exit codes, SHA-256 of binaries and data files,
HTTP statuses and bodies, journal lines, and every connect() syscall the
servers made (strace, when available). Secrets never reach the receipt: the
session and identity secrets are generated per run and passed only in the
environment; tokens, pairing codes and session cookies are redacted. The
genuine principal flow mints synthetic session cookies with the per-run
session secret (the offline stand-in for an OAuth sign-in; no provider is
contacted) and never records a cookie value.

Checks have a class. 'candidate' (this release) and 'guard' (the tool) failures
make the exit code 1. 'previous' failures are the older release's own limits
against the runbook's expectations (deploy/README.md, rehearsal step 6): they
are recorded as findings and do not fail the run, because no tool can change
what an older binary does.

Safety: the script refuses anything but 127.0.0.1, forces -mssp-interval 0
and -declaration-interval 0, starts every server from a clean environment
(you may set MUDCAST_* in yours; the servers never see it), runs both
binaries under the name "mudcast-server" so the guard's running-hub check
covers both, and deletes its work directory unless --keep is given.

  python3 NOTES/rollback_rehearsal.py --previous-bin ./previous-server \
      --expect-previous-sha256 d665a325...cf92f1 [--keep] [--receipt-md out.md]

Exit code: 0 when this release, the guard and the launcher passed every check,
1 when one of them failed, 2 on refusals. Previous-release limitations are
findings, not exit-code failures (see above) — unless they happen THROUGH the
launcher, where they are failures (class 'launcher').
"""
import argparse
import base64
import datetime as dt
import hashlib
import hmac
import http.client as httpclient
import http.server as httpserver
import json
import os
import re
import secrets
import shutil
import signal
import socket
import stat
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request

LOOPBACK = "127.0.0.1"
PUBLIC_HOST = "rehearsal.invalid"  # never resolvable: only the Host/Origin the edge expects
PROXY_HEADERS = {"Host": PUBLIC_HOST, "X-Forwarded-Proto": "https", "X-Forwarded-For": LOOPBACK}
GUARD = os.path.join("deploy", "rollback", "rollback_guard.py")
DAY = 86400
RETENTION = 90 * DAY

# Synthetic principal identities for the genuine principal-block flow (P3/P8):
# invented subjects, never a real account. The blocked principal's handle is
# shared by a second, unblocked principal in P8 to prove principal scoping.
GOOGLE_SUBJECT = "google-synthetic-subject-1"
PRINCIPAL_SUBJECT = "424242"
PRINCIPAL_HANDLE = "principaluser"
PRINCIPAL_TARGET = f"principal:github:{PRINCIPAL_SUBJECT}"
OTHER_PRINCIPAL_SUBJECT = "555557"
OTHER_PRINCIPAL_TARGET = f"principal:github:{OTHER_PRINCIPAL_SUBJECT}"

# ----------------------------------------------------------------- receipt ---

REDACT_KEYS = {"access_token", "device_code", "user_code", "verification_uri_complete",
               "MUDCAST_SESSION_SECRET", "MUDCAST_IDENTITY_SECRET", "secret", "client_secret"}
REDACT_RE = re.compile(r"(access_token|device_code|user_code)=[A-Za-z0-9\-]+")
COOKIE_RE = re.compile(r"(mudcast_session=)[A-Za-z0-9\-_.]+")


def redact(obj):
    if isinstance(obj, dict):
        return {k: ("<redacted>" if k in REDACT_KEYS else redact(v)) for k, v in obj.items()}
    if isinstance(obj, list):
        return [redact(v) for v in obj]
    if isinstance(obj, str):
        return COOKIE_RE.sub(r"\1<redacted>", REDACT_RE.sub(r"\1=<redacted>", obj))
    return obj


class Receipt:
    def __init__(self):
        self.data = {"schema": 1, "started": now_iso(), "phases": [], "checks": 0, "failed": 0,
                     "failed_by_class": {"candidate": 0, "guard": 0, "launcher": 0, "previous": 0, "seed": 0}}
        self.phase = None

    def begin(self, name, **ctx):
        self.phase = {"name": name, "started": now_iso(), "context": redact(_s(ctx)), "steps": []}
        self.data["phases"].append(self.phase)
        print(f"\n=== {name} ===")

    def step(self, kind, name, **fields):
        rec = {"kind": kind, "name": name}
        rec.update(redact(_s(fields)))
        if self.phase is None:
            self.data.setdefault("prelude", []).append(rec)
        else:
            self.phase["steps"].append(rec)
        if kind == "check":
            self.data["checks"] += 1
            if not rec.get("ok"):
                self.data["failed"] += 1
                self.data["failed_by_class"][rec.get("cls", "candidate")] = self.data["failed_by_class"].get(rec.get("cls", "candidate"), 0) + 1
            tag = "ok " if rec.get("ok") else f"FAIL/{rec.get('cls', 'candidate')}"
            print(f"  [{tag}] {name}: expect={json.dumps(rec.get('expect'), default=str)[:200]} got={json.dumps(rec.get('got'), default=str)[:200]}"
                  + (f"  ({rec['note']})" if rec.get("note") else ""))
        elif kind == "connects":
            print(f"  -- {name}: total={fields.get('total')} families={json.dumps(fields.get('by_family'))} "
                  f"inet={json.dumps(fields.get('inet_remotes'))} non_loopback={json.dumps(fields.get('non_loopback_inet'))}")
        elif kind == "files":
            print(f"  -- {name}: {len(fields.get('manifest', []))} entries")
        elif kind == "journal":
            print(f"  -- {name}: {len(fields.get('lines', []))} line(s)")
            for ln in fields.get("lines", [])[:12]:
                print(f"       | {ln[:200]}")
        else:
            v = fields.get("value", fields.get("command", ""))
            print(f"  -- {name}: {json.dumps(v, default=str)[:240] if not isinstance(v, str) else v[:240]}")
        sys.stdout.flush()
        return rec

    def check(self, name, expect, got, note="", ok=None, cls="candidate"):
        """cls: candidate (this release), guard (the tool), launcher (the gate), previous (the older
        release's own limits, when started by hand), seed."""
        return self.step("check", name, expect=expect, got=got, note=note, cls=cls,
                         ok=(expect == got) if ok is None else ok)

    def observe(self, name, value):
        return self.step("observation", name, value=value)

    def command(self, argv, cwd, env_desc, rc, out, note=""):
        return self.step("command", " ".join(argv), command=" ".join(argv), cwd=cwd, env=env_desc,
                         exit=rc, output=out, note=note)

    def journal(self, name, lines):
        return self.step("journal", name, lines=lines)


def _s(obj):
    """Make anything JSON-serialisable for the receipt (bytes → text)."""
    if isinstance(obj, (bytes, bytearray)):
        return obj.decode("utf-8", "replace")
    if isinstance(obj, dict):
        return {str(k): _s(v) for k, v in obj.items()}
    if isinstance(obj, (list, tuple)):
        return [_s(v) for v in obj]
    return obj


def now_iso():
    return dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds")


def sha256_bytes(b):
    return hashlib.sha256(b).hexdigest()


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def tree_manifest(root):
    """Every regular file under root: relative path, size, mode, sha256 (sockets skipped)."""
    out = []
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames.sort()
        for fn in sorted(filenames):
            p = os.path.join(dirpath, fn)
            st = os.lstat(p)
            rel = os.path.relpath(p, root)
            if stat.S_ISSOCK(st.st_mode) or stat.S_ISLNK(st.st_mode):
                out.append({"path": rel, "kind": "socket" if stat.S_ISSOCK(st.st_mode) else "symlink"})
                continue
            out.append({"path": rel, "size": st.st_size, "mode": oct(stat.S_IMODE(st.st_mode)),
                        "sha256": sha256_file(p)})
    for dirpath, dirnames, _ in os.walk(root):
        for d in sorted(dirnames):
            st = os.lstat(os.path.join(dirpath, d))
            out.append({"path": os.path.relpath(os.path.join(dirpath, d), root) + "/", "dir_mode": oct(stat.S_IMODE(st.st_mode))})
    return out


# -------------------------------------------------------------------- http ---

class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


_OPENER = urllib.request.build_opener(_NoRedirect)


def http(method, url, headers=None, body=None, timeout=15):
    """Returns (status, headers-lower-dict, body-bytes). Never follows redirects."""
    hdrs = {k: v for k, v in (headers or {}).items()}
    data = None
    if body is not None:
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
        hdrs.setdefault("Content-Type", "application/json")
    req = urllib.request.Request(url, data=data, method=method, headers=hdrs)
    try:
        with _OPENER.open(req, timeout=timeout) as r:
            return r.status, {k.lower(): v for k, v in r.getheaders()}, r.read()
    except urllib.error.HTTPError as e:
        return e.code, {k.lower(): v for k, v in e.headers.items()}, e.read()
    except urllib.error.URLError as e:
        return 0, {}, str(e).encode()


def jbody(b):
    try:
        return json.loads(b.decode())
    except Exception:
        return None


class _UnixHTTPConnection(httpclient.HTTPConnection):
    def __init__(self, path, timeout=15):
        super().__init__("operator", timeout=timeout)
        self._path = path

    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.settimeout(self.timeout)
        s.connect(self._path)
        self.sock = s


def unix(method, sockpath, path, body=None, timeout=15):
    """Operator socket request. Returns (status, headers-lower-dict, body-bytes) or (0, {}, error)."""
    try:
        c = _UnixHTTPConnection(sockpath, timeout)
        data = None if body is None else (body if isinstance(body, bytes) else json.dumps(body).encode())
        headers = {"Content-Type": "application/json"} if data is not None else {}
        c.request(method, path, body=data, headers=headers)
        r = c.getresponse()
        b = r.read()
        out = (r.status, {k.lower(): v for k, v in r.getheaders()}, b)
        c.close()
        return out
    except OSError as e:
        return 0, {}, str(e).encode()


def free_port():
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.bind((LOOPBACK, 0))
    p = s.getsockname()[1]
    s.close()
    return p


# ------------------------------------------------------------------- sink ---

class Sink:
    """Loopback webhook receiver; records every delivery with a timestamp."""

    def __init__(self):
        self.records = []
        self.lock = threading.Lock()
        sink = self

        class H(httpserver.BaseHTTPRequestHandler):
            def _handle(self):
                n = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(n) if n else b""
                with sink.lock:
                    sink.records.append({
                        "at": now_iso(), "method": self.command, "path": self.path,
                        "content_type": self.headers.get("Content-Type"),
                        "signature": "present" if self.headers.get("X-MUDcast-Signature") else None,
                        "body": jbody(body) if body else None, "raw_len": len(body),
                    })
                self.send_response(204)
                self.end_headers()

            do_POST = _handle
            do_GET = _handle

            def log_message(self, *args):
                pass

        self.server = httpserver.ThreadingHTTPServer((LOOPBACK, 0), H)
        self.server.daemon_threads = True
        self.port = self.server.server_address[1]
        self.url = f"http://{LOOPBACK}:{self.port}/sink"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def count(self):
        with self.lock:
            return len(self.records)

    def since(self, n):
        with self.lock:
            return list(self.records[n:])

    def stop(self):
        self.server.shutdown()
        self.server.server_close()


# ---------------------------------------------------------------- server ----

_RUN = {"work": None, "keep": False, "processes": []}   # for the crash path in __main__: nothing may be left behind


class Server:
    """One hub process under strace (-e trace=connect), SIGTERM to stop."""

    def __init__(self, receipt, name, binary, args, env, work, cwd, use_strace, via_launcher=None):
        """via_launcher: (launcher script, data_dir) — the process is `python3 -I -B launcher --data-dir D
        --binary B -- ARGS`, which execs the binary after its checks; the PID stays the hub's."""
        self.name = name
        self.work = work
        self.log_path = os.path.join(work, "journals", f"{name}.log")
        self.strace_path = os.path.join(work, "strace", f"{name}.txt") if use_strace else None
        self.cmd = [binary] + args
        launch = self.cmd
        if via_launcher:
            launcher, data_dir = via_launcher
            launch = [sys.executable, "-I", "-B", launcher, "--data-dir", data_dir, "--binary", binary, "--"] + args
        if use_strace:
            launch = ["strace", "-f", "-q", "-s", "300", "-e", "trace=connect", "-o", self.strace_path, "--"] + launch
        self.launch = launch
        self.log = open(self.log_path, "wb")
        self.p = subprocess.Popen(launch, env=env, cwd=cwd, stdout=self.log, stderr=subprocess.STDOUT,
                                  start_new_session=True)
        self.pid = self.p.pid
        if use_strace:
            self.pid = self._first_child(self.p.pid)
        self.alive_record = [self.p.pid, self.pid]
        _RUN["processes"].append(self.alive_record)
        receipt.step("server", name, command=" ".join(launch), pid=self.pid, via_launcher=bool(via_launcher),
                     env_keys=sorted(k for k in env if k not in ("PATH", "HOME", "TMPDIR", "LANG")))

    @staticmethod
    def _first_child(ppid, timeout=5.0):
        deadline = time.time() + timeout
        path = f"/proc/{ppid}/task/{ppid}/children"
        while time.time() < deadline:
            try:
                with open(path) as fh:
                    kids = fh.read().split()
                if kids:
                    return int(kids[0])
            except OSError:
                pass
            time.sleep(0.02)
        return ppid

    def wait_ready(self, port, timeout=25):
        url = f"http://{LOOPBACK}:{port}/readyz"
        deadline = time.time() + timeout
        while time.time() < deadline:
            if self.p.poll() is not None:
                return False
            status, _, _ = http("GET", url, timeout=2)
            if status:
                return True
            time.sleep(0.05)
        return False

    def alive(self):
        return self.p.poll() is None

    def stop(self, receipt):
        rc = None
        try:
            os.kill(self.pid, signal.SIGTERM)
            for _ in range(300):
                if self.p.poll() is not None:
                    break
                time.sleep(0.05)
            if self.p.poll() is None:
                os.kill(self.pid, signal.SIGKILL)
                self.p.wait(timeout=10)
            rc = self.p.returncode
        except ProcessLookupError:
            rc = self.p.poll()
        self.log.close()
        if self.alive_record in _RUN["processes"]:
            _RUN["processes"].remove(self.alive_record)
        lines = self.journal()
        receipt.step("stop", self.name, exit=rc, journal_lines=len(lines))
        return lines

    def journal(self):
        with open(self.log_path, "rb") as fh:
            return [ln.rstrip("\n") for ln in fh.read().decode("utf-8", "replace").splitlines()]

    def connects(self):
        """Parse strace -e trace=connect output into counts by family and remote address."""
        if not self.strace_path or not os.path.exists(self.strace_path):
            return None
        fam = {}
        remotes = {}
        unix_paths = {}
        rx = re.compile(r"sa_family=(AF_\w+)(.*)\}\s*(?:, \d+)?\)\s*=\s*(-?\d+|.*)$")
        rx_inet = re.compile(r"sin_port=htons\((\d+)\), sin_addr=inet_addr\(\"([^\"]+)\"\)")
        rx_inet6 = re.compile(r"sin6_port=htons\((\d+)\), sin6_addr=inet_pton\(AF_INET6, \"([^\"]+)\"\)")
        rx_unix = re.compile(r"sun_path=\"([^\"]*)\"")
        total = 0
        with open(self.strace_path, "r", errors="replace") as fh:
            for ln in fh:
                if "connect(" not in ln:
                    continue
                total += 1
                m = rx.search(ln)
                rest = ln
                family = "unknown"
                if m:
                    family, rest = m.group(1), m.group(2)
                fam[family] = fam.get(family, 0) + 1
                if family == "AF_INET":
                    mm = rx_inet.search(rest)
                    key = f"{mm.group(2)}:{mm.group(1)}" if mm else "AF_INET:?"
                    remotes[key] = remotes.get(key, 0) + 1
                elif family == "AF_INET6":
                    mm = rx_inet6.search(rest)
                    key = f"[{mm.group(2)}]:{mm.group(1)}" if mm else "AF_INET6:?"
                    remotes[key] = remotes.get(key, 0) + 1
                elif family == "AF_UNIX":
                    mm = rx_unix.search(rest)
                    key = mm.group(1) if mm else "AF_UNIX:unnamed"
                    unix_paths[key] = unix_paths.get(key, 0) + 1
        non_loopback = [k for k in remotes if not (k.startswith(f"{LOOPBACK}:") or k.startswith("[::1]:"))]
        return {"total": total, "by_family": fam, "inet_remotes": remotes, "unix_paths": unix_paths,
                "non_loopback_inet": non_loopback}


# ------------------------------------------------------------ environment ---

def server_env(repo, extra=None):
    """Clean environment: nothing from the caller's MUDCAST_* reaches a server."""
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": os.environ.get("HOME", "/tmp"),
           "TMPDIR": os.environ.get("TMPDIR", "/tmp"), "LANG": "C.UTF-8"}
    if extra:
        env.update(extra)
    return env


def production_env():
    # Synthetic values only. Both secrets are random per run, distinct (the
    # candidate refuses production otherwise), stable for the whole run, and
    # live in this dict only: receipt steps record env key names, never values.
    session = secrets.token_hex(32)
    identity = secrets.token_hex(32)
    while identity == session:
        identity = secrets.token_hex(32)
    return {
        "MUDCAST_SESSION_SECRET": session,
        "MUDCAST_IDENTITY_SECRET": identity,
        "MUDCAST_GITHUB_CLIENT_ID": "synthetic-rehearsal-not-a-client",
        "MUDCAST_GITHUB_CLIENT_SECRET": "synthetic-rehearsal-not-a-secret",
    }


def candidate_args(port, data_dir, repo, extra=()):
    return ["-addr", f"{LOOPBACK}:{port}", "-data-dir", data_dir, "-web-dir", os.path.join(repo, "web"),
            "-packages-dir", os.path.join(repo, "packages"), "-mssp-interval", "0", "-declaration-interval", "0",
            *extra]


def previous_args(port, data_dir, repo, extra=()):
    return ["-addr", f"{LOOPBACK}:{port}", "-data-dir", data_dir, "-web-dir", os.path.join(repo, "web"),
            "-packages-dir", os.path.join(repo, "packages"), "-mssp-interval", "0", *extra]


def production_flags():
    return ["-production", "-min-delay", "30", "-require-auth", "-trusted-proxy", LOOPBACK,
            "-public-url", f"https://{PUBLIC_HOST}"]


# ------------------------------------------------------------------ data ----

def base_url(port):
    return f"http://{LOOPBACK}:{port}"


def public_headers(extra=None):
    """Headers a trusted proxy would set (and the Origin the edge expects under them)."""
    h = dict(PROXY_HEADERS)
    h["Origin"] = f"https://{PUBLIC_HOST}"
    if extra:
        h.update(extra)
    return h


def pair(port, broadcaster, visibility, headers, title, mud="synthetic", allow_clips=True):
    """Device pairing through the public routes. Returns dict with token (never for the receipt)."""
    b = base_url(port)
    code_req = {"mud": mud, "mud_name": "Synthetic MUD", "character": "Pippin", "title": title,
                "broadcaster_type": "human", "delay_sec": 0, "allow_clips": allow_clips}
    if visibility:
        code_req["visibility"] = visibility
    s, _, body = http("POST", f"{b}/v1/device/code", headers, code_req)
    code = jbody(body) or {}
    out = {"code_status": s, "lookup": None, "approve": None, "approve_status": None,
           "token_status": None, "token": None, "visibility": None, "stream_id": None}
    if s != 200 or "device_code" not in code:
        return out
    s, _, body = http("GET", f"{b}/v1/device/lookup?code={code['user_code']}", headers)
    out["lookup_status"] = s
    out["lookup"] = jbody(body)
    s, _, body = http("POST", f"{b}/v1/device/approve", headers,
                      {"user_code": code["user_code"], "broadcaster": broadcaster, "visibility": visibility or "public"})
    out["approve_status"] = s
    out["approve"] = jbody(body)
    tok = None
    for _ in range(20):
        s, _, body = http("POST", f"{b}/v1/device/token", headers, {"device_code": code["device_code"]})
        tok = jbody(body) or {}
        if s == 200 and tok.get("access_token"):
            break
        time.sleep(0.5)
    out["token_status"] = s
    out["token"] = tok
    out["visibility"] = tok.get("visibility")
    out["stream_id"] = tok.get("stream_id")
    out["broadcaster"] = tok.get("broadcaster")
    return out


def session_cookie(session_secret, provider, subject, handle):
    """A synthetic mudcast_session cookie signed with this run's session secret:
    the offline stand-in for a real OAuth sign-in (no provider is contacted).
    Format mirrors internal/auth signJSON (base64url payload + HMAC-SHA256).
    The value is used only as a request header and must never be receipted."""
    now = int(time.time())
    payload = {"jti": secrets.token_urlsafe(16),
               "u": {"provider": provider, "subject": subject, "handle": handle, "display_name": handle},
               "iat": now, "exp": now + 3600}
    enc = base64.urlsafe_b64encode(json.dumps(payload, separators=(",", ":")).encode()).rstrip(b"=").decode()
    sig = hmac.new(session_secret.encode(), enc.encode(), hashlib.sha256).digest()
    return enc + "." + base64.urlsafe_b64encode(sig).rstrip(b"=").decode()


def google_pseudonym(identity_secret, subject):
    """Expected Google handle: HMAC(identity secret, domain || subject)[:12 hex],
    as internal/auth applyGoogleHandle derives it. Computed without recording the key."""
    mac = hmac.new(identity_secret.encode(), b"mudcast/google-handle/v1\x00" + subject.encode(), hashlib.sha256)
    return "google_" + mac.hexdigest()[:24]


def pair_with_session(port, headers, cookie, broadcaster_body, title, visibility="public"):
    """Device pairing approved under a signed-in session (production mode).
    The hub takes the broadcaster handle and the canonical principal from the
    verified session, ignoring broadcaster_body. The cookie is sent as a
    header only and never returned or receipted; the caller records selected
    fields (token excluded). Polls for a token only after a 200 approval."""
    b = base_url(port)
    h = dict(headers)
    s, _, body = http("POST", f"{b}/v1/device/code", h,
                      {"mud": "synthetic", "mud_name": "Synthetic MUD", "character": "Pippin",
                       "title": title, "broadcaster_type": "human", "delay_sec": 0, "allow_clips": True})
    code = jbody(body) or {}
    out = {"code_status": s, "approve_status": None, "approve": None, "token_status": None,
           "token": None, "stream_id": None, "broadcaster": None, "visibility": None}
    if s != 200 or "device_code" not in code:
        return out
    ah = dict(h)
    ah["Cookie"] = f"mudcast_session={cookie}"
    s, _, body = http("POST", f"{b}/v1/device/approve", ah,
                      {"user_code": code["user_code"], "broadcaster": broadcaster_body, "visibility": visibility})
    out["approve_status"] = s
    out["approve"] = jbody(body)
    if s != 200:
        return out
    for _ in range(20):
        s, _, body = http("POST", f"{b}/v1/device/token", h, {"device_code": code["device_code"]})
        tok = jbody(body) or {}
        if s == 200 and tok.get("access_token"):
            break
        time.sleep(0.5)
    out["token_status"] = s
    out["token"] = tok
    out["stream_id"] = tok.get("stream_id")
    out["broadcaster"] = tok.get("broadcaster")
    out["visibility"] = tok.get("visibility")
    return out


def hello_frames(stream_id, session_id, broadcaster, title, n=3, first_seq=1):
    hello = {"type": "hello", "protocol": "mcsp/0.2", "meta": {
        "stream_id": stream_id, "session_id": session_id, "title": title, "mud": "synthetic",
        "mud_name": "Synthetic MUD", "broadcaster": broadcaster, "broadcaster_type": "human",
        "character": "Pippin", "capabilities": {"verified_mud": False, "privacy_mode": "none",
                                                "delay_enforced": False, "profiles": ["basic"]},
        "retention": {"allow_clips": True, "allow_vod": True}, "term": {"cols": 80, "rows": 24},
        "delay_sec": 0, "started_at": "2026-01-01T00:00:00Z"}}
    lines = ["A synthetic room.\n", "A synthetic exit.\n", "HP: 100/100\n", "A synthetic foe approaches.\n"]
    frames = [{"seq": first_seq + i, "dt_ms": 0 if i == 0 else 50, "code": "o", "data": lines[i % len(lines)]}
              for i in range(n)]
    return {"batch_id": f"batch-{session_id}", "stream_id": stream_id, "session_id": session_id,
            "hello": hello, "frames": frames}


def ingest(port, token, batch, headers=None):
    h = dict(headers or {})
    if token:
        h["Authorization"] = f"Bearer {token}"
    s, _, body = http("POST", f"{base_url(port)}/v1/ingest/batch", h, batch)
    return s, jbody(body)


def ws_ingest(port, origin, hello, frames=(), timeout=6.0, extra_headers=None):
    """One ingest WebSocket session against a dev hub (no token): handshake, hello envelope, then
    frames; returns what came back. A minimal RFC 6455 client (standard library only): masked
    client frames, unmasked server frames, text messages, close, ping → pong."""
    out = {"handshake": 0, "welcome": None, "replies": [], "error": None}
    try:
        s = socket.create_connection((LOOPBACK, port), timeout=timeout)
    except OSError as e:
        out["error"] = str(e)
        return out
    s.settimeout(timeout)
    key = base64.b64encode(secrets.token_bytes(16)).decode()
    hdrs = {k: v for k, v in (extra_headers or {}).items() if k.lower() != "origin"}
    host = hdrs.pop("Host", None) or "%s:%d" % (LOOPBACK, port)   # the synthetic edge expects its public Host
    extra = "".join("%s: %s\r\n" % (k, v) for k, v in hdrs.items())
    req = ("GET /v1/ingest HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
           "Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nOrigin: %s\r\n%s\r\n") % (host, key, origin, extra)
    s.sendall(req.encode())
    buf = b""
    try:
        while b"\r\n\r\n" not in buf:
            chunk = s.recv(4096)
            if not chunk:
                break
            buf += chunk
    except OSError:
        pass
    head, _, buf = buf.partition(b"\r\n\r\n")
    lines = head.decode("latin-1").split("\r\n")
    m = re.match(r"HTTP/1\.[01] (\d+)", lines[0] if lines else "")
    out["handshake"] = int(m.group(1)) if m else 0
    if out["handshake"] != 101:
        s.settimeout(1.0)
        try:
            while True:
                chunk = s.recv(4096)
                if not chunk:
                    break
                buf += chunk
        except OSError:
            pass
        out["body"] = buf.decode("utf-8", "replace").strip()
        s.close()
        return out

    def send(obj):
        data = json.dumps(obj).encode()
        mask = secrets.token_bytes(4)
        n = len(data)
        hdr = bytes([0x81])
        if n < 126:
            hdr += bytes([0x80 | n])
        elif n < 65536:
            hdr += bytes([0x80 | 126]) + n.to_bytes(2, "big")
        else:
            hdr += bytes([0x80 | 127]) + n.to_bytes(8, "big")
        s.sendall(hdr + mask + bytes(b ^ mask[i & 3] for i, b in enumerate(data)))

    def read_exact(n):
        nonlocal buf
        while len(buf) < n:
            chunk = s.recv(65536)
            if not chunk:
                raise EOFError("closed")
            buf += chunk
        data, buf = buf[:n], buf[n:]
        return data

    def recv_message(deadline):
        nonlocal buf
        payload = b""
        while True:
            if time.time() > deadline:
                raise TimeoutError("quiet")
            b1, b2 = read_exact(2)
            fin, opcode = b1 & 0x80, b1 & 0x0F
            masked, n = b2 & 0x80, b2 & 0x7F
            if n == 126:
                n = int.from_bytes(read_exact(2), "big")
            elif n == 127:
                n = int.from_bytes(8, "big")
            mk = read_exact(4) if masked else None
            data = read_exact(n)
            if mk:
                data = bytes(b ^ mk[i & 3] for i, b in enumerate(data))
            if opcode == 0x8:
                raise EOFError("close frame")
            if opcode == 0x9:  # ping → pong
                pm = secrets.token_bytes(4)
                s.sendall(bytes([0x8A, 0x80 | len(data)]) + pm + bytes(b ^ pm[i & 3] for i, b in enumerate(data)))
                continue
            if opcode == 0xA:
                continue
            payload += data
            if fin:
                return payload.decode("utf-8", "replace")

    try:
        send({"type": "hello", "hello": hello})
        first = recv_message(time.time() + timeout)
        out["welcome"] = jbody(first.encode())
        if out["welcome"] is None:
            out["welcome"] = first
        for f in frames:
            send({"type": "frame", "frame": f})
        quiet = time.time() + 1.5
        while time.time() < quiet:
            try:
                out["replies"].append(jbody(recv_message(time.time() + 0.5).encode()))
            except (TimeoutError, socket.timeout):
                break
    except (EOFError, OSError, TimeoutError) as e:
        out["error"] = str(e) or e.__class__.__name__
    finally:
        try:
            s.close()
        except OSError:
            pass
    return out


def ws_probe(port, broadcaster, title):
    """A blocked actor's WebSocket ingest: hello naming the handle, then a status frame (acked
    when applied). Returns the ws_ingest dict plus the stream id used."""
    stream_id = f"{broadcaster}-ws-{secrets.token_hex(3)}"
    batch = hello_frames(stream_id, f"ws-{broadcaster}", broadcaster, title, n=1)
    res = ws_ingest(port, f"http://{LOOPBACK}:{port}", batch["hello"],
                    frames=[{"seq": 2, "dt_ms": 10, "code": "s", "data": {"state": "live"}}])
    res["stream_id"] = stream_id
    return res


LAUNCHER = os.path.join("deploy", "rollback", "rollback_launch.py")


def out_has(out, *needles):
    """Tuple of booleans for a receipt check: which needles the launcher output carries."""
    return tuple(n in out for n in needles)


def run_launcher(receipt, repo, data_dir, binary, server_args, check=True):
    """rollback_launch.py --check (or a real run, never here) recorded as a command."""
    argv = [sys.executable, "-I", "-B", LAUNCHER, "--data-dir", data_dir, "--binary", binary]
    if check:
        argv.append("--check")
    argv += ["--"] + list(server_args)
    p = subprocess.run(argv, cwd=repo, capture_output=True, text=True, env=server_env(repo))
    receipt.command(argv, repo, "clean", p.returncode, (p.stdout + p.stderr).strip())
    return p.returncode, p.stdout + p.stderr


def anonymous_hello(port, broadcaster, headers=None):
    """A batch hello naming a broadcaster handle, with no token: what a dev hub accepts."""
    stream_id = f"{broadcaster}-probe-{secrets.token_hex(3)}"
    return ingest(port, None, hello_frames(stream_id, f"probe-{broadcaster}", broadcaster, "Block probe"), headers)


def save_clip(port, stream_id, title, headers=None):
    s, _, body = http("POST", f"{base_url(port)}/v1/streams/{stream_id}/clips", headers, {"title": title})
    return s, jbody(body)


def mcast_first_line(port, clip_id, headers=None):
    s, _, body = http("GET", f"{base_url(port)}/v1/clips/{clip_id}.mcast", headers)
    first = body.split(b"\n", 1)[0].decode("utf-8", "replace") if body else ""
    return s, first


def mud_slugs(port, headers=None):
    s, _, body = http("GET", f"{base_url(port)}/v1/muds", headers)
    muds = jbody(body)
    if isinstance(muds, dict) and "muds" in muds:
        muds = muds["muds"]
    return s, sorted(m.get("slug") for m in (muds or [])) if isinstance(muds, list) else muds


def op_status(op_path, path, method="GET"):
    s, _, body = unix(method, op_path, path)
    return s, jbody(body)


def parse_ts(s):
    if not s:
        return None
    return dt.datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp()


def file_json(path):
    with open(path, "rb") as fh:
        return json.loads(fh.read())


def write_json_preserving(path, obj):
    """Rewrite a data file atomically, keeping its mode and owner (hand-seeding step only)."""
    st = os.stat(path)
    tmp = path + ".rehearsal-tmp"
    with open(tmp, "wb") as fh:
        fh.write(json.dumps(obj, indent=1).encode())
    os.chmod(tmp, stat.S_IMODE(st.st_mode))
    os.replace(tmp, path)


def run_guard(receipt, repo, verb, data_dir, extra=()):
    """data_dir None: a verb without --data-dir (verify takes only --from)."""
    argv = [sys.executable, "-I", "-B", GUARD, verb]
    if data_dir:
        argv += ["--data-dir", data_dir]
    argv += list(extra)
    p = subprocess.run(argv, cwd=repo, capture_output=True, text=True, env=server_env(repo))
    receipt.command(argv, repo, "clean", p.returncode, (p.stdout + p.stderr).strip())
    return p.returncode, p.stdout + p.stderr


# ------------------------------------------------------------------ main ----

def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--repo", default=os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    ap.add_argument("--previous-bin", default=None, help="the previous release's mudcast-server (copied, hash-checked)")
    ap.add_argument("--expect-previous-sha256", default=None)
    ap.add_argument("--candidate-bin", default=None, help="skip the build and use this binary (copied)")
    ap.add_argument("--work-dir", default=None, help="default: mktemp under /tmp, removed at the end")
    ap.add_argument("--keep", action="store_true", help="keep the work directory (binaries, data, receipt.json)")
    ap.add_argument("--receipt-md", default=None, help="write the markdown summary here (also printed)")
    ap.add_argument("--no-strace", action="store_true")
    args = ap.parse_args()

    repo = os.path.realpath(args.repo)
    prev_src = args.previous_bin or os.path.join(repo, "previous-server")
    receipt = Receipt()
    if not (os.path.isfile(prev_src) and os.access(prev_src, os.X_OK)):
        print("refusing: previous binary missing or not executable:", prev_src)
        return 2
    if not os.path.isfile(os.path.join(repo, GUARD)):
        print("refusing: rollback_guard.py not found under", repo)
        return 2
    work = args.work_dir or None
    if work is None:
        work = subprocess.run(["mktemp", "-d", "/tmp/mc-rehearsal.XXXXXX"], capture_output=True, text=True, env=server_env(repo)).stdout.strip()
    else:
        os.makedirs(work, exist_ok=True)
    os.chmod(work, 0o700)
    _RUN.update(work=work, keep=args.keep)
    for sub in ("prev", "cand", "journals", "strace", "web"):
        os.makedirs(os.path.join(work, sub), exist_ok=True)
    data_dir = os.path.join(work, "data")
    os.makedirs(data_dir, exist_ok=True)
    use_strace = not args.no_strace and bool(shutil.which("strace"))
    got_banner = lambda name: print(f"\n=== {name} ===")

    # ------------------------------------------------------------- P0 prep --
    receipt.begin("P0 preparation", work_dir=work, strace=use_strace)
    env_mudcast = sorted(k for k in os.environ if k.startswith("MUDCAST_"))
    receipt.observe("MUDCAST_* in the caller's environment (servers never see it)", env_mudcast)
    prev_sha = sha256_file(prev_src)
    receipt.step("hash", "previous binary as given", path=prev_src, sha256=prev_sha, size=os.path.getsize(prev_src))
    if args.expect_previous_sha256:
        receipt.check("previous binary matches the expected SHA-256", args.expect_previous_sha256, prev_sha)
    prev_bin = os.path.join(work, "prev", "mudcast-server")
    shutil.copy2(prev_src, prev_bin)
    os.chmod(prev_bin, 0o755)
    receipt.check("previous binary copied under the name mudcast-server (same hash)", prev_sha, sha256_file(prev_bin))
    cand_bin = os.path.join(work, "cand", "mudcast-server")
    if args.candidate_bin:
        shutil.copy2(args.candidate_bin, cand_bin)
        src = args.candidate_bin
    else:
        argv = ["go", "build", "-trimpath", "-o", cand_bin, "./cmd/mudcast-server"]
        p = subprocess.run(argv, cwd=repo, capture_output=True, text=True,
                           env=dict(server_env(repo), GOPROXY="off", GOTOOLCHAIN="local"))
        receipt.command(argv, repo, "GOPROXY=off GOTOOLCHAIN=local", p.returncode, (p.stdout + p.stderr).strip())
        receipt.check("candidate builds offline (GOPROXY=off)", 0, p.returncode)
        src = cand_bin
    cand_sha = sha256_file(cand_bin)
    receipt.step("hash", "candidate binary", path=src, sha256=cand_sha, size=os.path.getsize(cand_bin))
    for label, b in (("previous", prev_bin), ("candidate", cand_bin)):
        argv = ["go", "version", "-m", b]
        p = subprocess.run(argv, capture_output=True, text=True, env=server_env(repo))
        receipt.command(argv, repo, "clean", p.returncode, p.stdout.strip())
        argv = [b, "-h"]
        p = subprocess.run(argv, capture_output=True, text=True, env=server_env(repo), timeout=20)
        flags = sorted(re.findall(r"^\s+(-[\w-]+)", p.stdout + p.stderr, re.M))
        receipt.step("flags", f"{label} -h exit={p.returncode}", value=flags)
        if label == "previous":
            prev_flags = set(flags)
        else:
            receipt.observe("flags only in the candidate", sorted(set(flags) - prev_flags))
            receipt.observe("flags only in the previous release", sorted(prev_flags - set(flags)))
    sink = Sink()
    receipt.observe("loopback webhook sink", sink.url)
    sink_pre = 0  # deliveries before the phase's server started (snapshotted per phase)

    # ------------------------------------------- P0b what the previous binary contains --
    receipt.begin("P0b feature strings in the previous binary (the guard's model assumes blocks, a lifecycle and a version check)", previous_sha256=prev_sha, candidate_sha256=cand_sha)
    features = {
        "blocks.json (operator block store)": b"blocks.json",
        "/blocks/ operator route": b"/blocks/",
        "expires_at (block ttl, retention)": b"expires_at",
        "blocks_retained metric": b"blocks_retained",
        "reviewed_by (listing lifecycle)": b"reviewed_by",
        "last_broadcast_at": b"last_broadcast_at",
        "declaration (daily rechecks)": b"declaration",
        "visibility (unlisted streams)": b"visibility",
        "ListAllClips (unlisted clip retention)": b"ListAllClips",
        "control.sock (operator socket)": b"control.sock",
        "stream.live webhook": b"stream.live",
        "clip.created webhook": b"clip.created",
        "clips_disabled (-clip-saves gate)": b"clips_disabled",
        "MUDCAST_IDENTITY_SECRET (production identity key)": b"MUDCAST_IDENTITY_SECRET",
        "/principals operator route": b"/principals",
        "principal: block target prefix": b"principal:",
    }
    with open(prev_bin, "rb") as fh:
        prev_bytes = fh.read()
    with open(cand_bin, "rb") as fh:
        cand_bytes = fh.read()
    caps = {label: {"previous": prev_bytes.count(n) > 0, "candidate": cand_bytes.count(n) > 0} for label, n in features.items()}
    receipt.observe("feature strings present", caps)
    receipt.observe("features the previous release lacks (present in this release)", [k for k, v in caps.items() if not v["previous"] and v["candidate"]])
    webhooks_file = os.path.join(work, "web", "webhooks.json")
    with open(webhooks_file, "w") as fh:
        json.dump([{"url": sink.url, "format": "json"}], fh)
    clean = server_env(repo)
    prod = server_env(repo, production_env())
    op_path = os.path.join(data_dir, "operator", "control.sock")

    def files_snapshot(label):
        receipt.step("files", label, manifest=tree_manifest(data_dir))

    def connects_summary(server):
        c = server.connects()
        if c is None:
            receipt.observe(f"{server.name}: connect() syscalls", "strace unavailable: not measured")
            return
        receipt.step("connects", f"{server.name}: connect() syscalls (strace)", **c)
        receipt.check(f"{server.name}: no non-loopback INET/INET6 connect()", [], c["non_loopback_inet"])

    # ------------------------------------------- P0c identity-secret refusals --
    receipt.begin("P0c production identity-secret refusals (candidate binary; disposable probe data dir; nothing listens)", cand_sha256=cand_sha)
    receipt.check("production env carries distinct session and identity secrets, each >= 32 bytes (values never recorded)",
                  True, prod["MUDCAST_SESSION_SECRET"] != prod["MUDCAST_IDENTITY_SECRET"]
                  and len(prod["MUDCAST_SESSION_SECRET"]) >= 32 and len(prod["MUDCAST_IDENTITY_SECRET"]) >= 32)
    probe_data = os.path.join(work, "identity-probe-data")
    os.makedirs(probe_data, exist_ok=True)

    def prod_refusal(label, mutate, needle):
        envd = dict(prod)
        mutate(envd)
        argv = [cand_bin] + candidate_args(free_port(), probe_data, repo, production_flags())
        p = subprocess.run(argv, cwd=repo, capture_output=True, text=True, env=server_env(repo, envd), timeout=20)
        out = p.stdout + p.stderr
        receipt.command(argv, repo, "clean+synthetic production variant", p.returncode, out.strip())
        receipt.check(label, (True, True, True, False, False),
                      (p.returncode != 0, needle in out, "MUDCAST_IDENTITY_SECRET" in out,
                       prod["MUDCAST_IDENTITY_SECRET"] in out, prod["MUDCAST_SESSION_SECRET"] in out),
                      note="refusal names the variable, never its value; the process exited (nothing is listening)")

    prod_refusal("candidate in production without MUDCAST_IDENTITY_SECRET: refused at startup",
                 lambda e: e.pop("MUDCAST_IDENTITY_SECRET"), "MUDCAST_IDENTITY_SECRET must be at least 32 bytes")
    prod_refusal("candidate in production with identity secret equal to the session secret: refused at startup",
                 lambda e: e.update(MUDCAST_IDENTITY_SECRET=e["MUDCAST_SESSION_SECRET"]), "must differ from MUDCAST_SESSION_SECRET")

    # ------------------------------------------------------ P1 seed (dev) --
    port = free_port()
    receipt.begin("P1 seed with this release (dev mode)", port=port)
    sink_pre = sink.count()
    srv = Server(receipt, "P1-candidate-dev", cand_bin, candidate_args(port, data_dir, repo, ["-webhooks-file", webhooks_file]), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("candidate listens on loopback", True, ready)
    lines = srv.journal()
    receipt.journal("P1 start-up journal", lines)
    listen = [ln for ln in lines if "listening on" in ln]
    receipt.check("listening line shows both background fetchers disabled", True,
                  bool(listen) and "mssp=0s" in listen[0] and "declaration=0s" in listen[0])
    sink0 = sink.count()
    receipt.check("sink received nothing on start", 0, sink0 - sink_pre)
    devh = {"Origin": base_url(port)}
    pub = pair(port, "zax", "public", devh, "Rehearsal public")
    receipt.step("pairing", "public", **{k: v for k, v in pub.items() if k != "token"}, token_visibility=(pub["token"] or {}).get("visibility"))
    receipt.check("public lookup says public", "public", (pub.get("lookup") or {}).get("visibility"))
    receipt.check("public approve ok", 200, pub["approve_status"])
    receipt.check("public stream id has the 24-bit suffix", True, bool(re.fullmatch(r"zax-pippin-[0-9a-f]{6}", pub["stream_id"] or "")))
    s, ack = ingest(port, pub["token"]["access_token"], hello_frames(pub["stream_id"], "sess-pub", "zax", "Rehearsal public"))
    receipt.step("ingest", "public batch", status=s, ack=ack)
    receipt.check("public batch accepted", 3, (ack or {}).get("accepted"))
    time.sleep(0.6)
    s, _, body = http("GET", f"{base_url(port)}/v1/streams")
    ids = sorted(x.get("stream_id") for x in (jbody(body) or []))
    receipt.check("public stream listed in /v1/streams", [pub["stream_id"]], ids)
    s, clip_pub = save_clip(port, pub["stream_id"], "Rehearsal public clip")
    receipt.step("clip", "public clip save", status=s, body=clip_pub)
    receipt.check("public clip saved", 201, s)
    time.sleep(0.6)
    pub_deliveries = sink.since(sink0)
    receipt.observe("sink deliveries after the public stream went live", pub_deliveries)
    unl = pair(port, "zax", "unlisted", devh, "Quiet practice")
    receipt.step("pairing", "unlisted (hint + choice)", **{k: v for k, v in unl.items() if k != "token"}, token_visibility=(unl["token"] or {}).get("visibility"))
    receipt.check("lookup carries the normalised unlisted hint", "unlisted", (unl.get("lookup") or {}).get("visibility"))
    receipt.check("approve returns unlisted", "unlisted", (unl.get("approve") or {}).get("visibility"))
    receipt.check("token returns unlisted", "unlisted", unl["visibility"])
    receipt.check("unlisted stream id has the 80-bit suffix", True, bool(re.fullmatch(r"zax-pippin-[0-9a-f]{20}", unl["stream_id"] or "")))
    s, ack = ingest(port, unl["token"]["access_token"], hello_frames(unl["stream_id"], "sess-unl", "zax", "Quiet practice"))
    receipt.check("unlisted batch accepted", 3, (ack or {}).get("accepted"))
    time.sleep(0.6)
    s, _, body = http("GET", f"{base_url(port)}/v1/streams")
    ids = sorted(x.get("stream_id") for x in (jbody(body) or []))
    receipt.check("unlisted stream absent from /v1/streams", [pub["stream_id"]], ids)
    s, hdr, body = http("GET", f"{base_url(port)}/v1/streams", {"Origin": "https://evil.example"})
    receipt.check("/v1/streams sends ACAO * to any origin", "*", hdr.get("access-control-allow-origin"))
    s, hdr, body = http("GET", f"{base_url(port)}/v1/streams/{unl['stream_id']}")
    receipt.check("/v1/streams/{id} serves the unlisted summary with visibility", (200, "unlisted", "*"), (s, (jbody(body) or {}).get("visibility"), hdr.get("access-control-allow-origin")))
    s, hdr, _ = http("GET", f"{base_url(port)}/live/zax")
    receipt.check("/live/zax never points at the unlisted stream", False, (unl["stream_id"] or "x") in (hdr.get("location") or ""), note=f"status={s} location={hdr.get('location')}")
    s, clip_unl = save_clip(port, unl["stream_id"], "Quiet clip")
    receipt.step("clip", "unlisted clip save", status=s, body=clip_unl)
    receipt.check("unlisted clip saved as unlisted", (201, "unlisted"), (s, (clip_unl or {}).get("visibility")))
    s, _, body = http("GET", f"{base_url(port)}/v1/clips")
    clip_ids = sorted(x.get("clip_id") for x in (jbody(body) or []))
    receipt.check("/v1/clips lists only the public clip", sorted([clip_pub["clip_id"]]), clip_ids)
    s, first = mcast_first_line(port, clip_unl["clip_id"])
    receipt.check("unlisted .mcast header says unlisted", (200, True), (s, '"visibility":"unlisted"' in first))
    s, _, body = http("GET", f"{base_url(port)}/clip/{clip_unl['clip_id']}")
    receipt.check("unlisted clip page carries the note", (200, True), (s, b"Unlisted clip" in body))
    time.sleep(0.6)
    receipt.check("sink deliveries unchanged after the unlisted stream went live", len(pub_deliveries), len(sink.since(sink0)))
    files_snapshot("P1 data directory written by this release")
    lines = srv.stop(receipt)
    receipt.journal("P1 full journal", lines)
    connects_summary(srv)

    # ------------------------------------------------- P2 hand-seed MUDs ---
    receipt.begin("P2 hand-seed three pending MUD records (hub stopped)", data_dir=data_dir)
    dpath = os.path.join(data_dir, "directory.json")
    before = sha256_file(dpath)
    doc = file_json(dpath)
    ts = now_iso()
    for slug, name in (("syn-listed", "Synthetic Listed"), ("syn-pending", "Synthetic Pending"), ("syn-hidden", "Synthetic Hidden")):
        doc.setdefault("muds", {})[slug] = {"slug": slug, "name": name, "play_url": f"http://{LOOPBACK}:1/", "verified": False,
                                            "supports_mudcast": False, "players_online": 0, "updated_at": ts, "created_at": ts, "status": ""}
    write_json_preserving(dpath, doc)
    receipt.observe("directory.json rewritten by hand", {"sha256_before": before, "sha256_after": sha256_file(dpath), "muds": sorted(doc["muds"])})
    receipt.check("seeded records have no domain and no telnet address (nothing to fetch)", [True] * 3,
                  [not (doc["muds"][s].get("domain") or doc["muds"][s].get("telnet")) for s in doc["muds"]])

    # ------------------------------------------ P3 operator seeding (prod) --
    port = free_port()
    receipt.begin("P3 listings reviewed and blocks recorded on the operator socket (this release, production mode, synthetic edge)", port=port)
    srv = Server(receipt, "P3-candidate-prod", cand_bin, candidate_args(port, data_dir, repo, production_flags()), prod, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("candidate starts in production mode on loopback (synthetic edge)", True, ready)
    lines = srv.journal()
    receipt.journal("P3 start-up journal", lines)
    s, _, body = http("GET", f"{base_url(port)}/v1/clips")
    receipt.check("public port without proxy headers: 403 HTTPS proxy required", (403, b"HTTPS proxy required"), (s, body.strip()))
    s, hdr, body = http("GET", f"{base_url(port)}/v1/clips", public_headers())
    receipt.check("public port through the synthetic proxy headers serves /v1/clips", 200, s, note=f"ACAO={hdr.get('access-control-allow-origin')}")
    s, _, body = http("POST", f"{base_url(port)}/v1/device/approve", public_headers(), {"user_code": "AAAA-AAAA", "broadcaster": "zax"})
    receipt.check("approval without a signed-in session: 401", 401, s)
    receipt.observe("operator socket present", os.path.exists(op_path))
    for slug, action, want in (("syn-listed", "list", "listed"), ("syn-hidden", "list", "listed"), ("syn-hidden", "hide", "hidden")):
        s, rec = op_status(op_path, f"/muds/{slug}/{action}?by=rehearsal", "POST")
        receipt.check(f"operator POST /muds/{slug}/{action}", (200, want, "rehearsal"), (s, (rec or {}).get("status"), (rec or {}).get("reviewed_by")))
    for want, slugs in (("pending", ["syn-pending"]), ("listed", ["syn-listed"]), ("hidden", ["syn-hidden"])):
        s, recs = op_status(op_path, f"/muds?status={want}")
        receipt.check(f"operator GET /muds?status={want}", (200, slugs), (s, sorted(r["slug"] for r in (recs or []))))
    s, recs = op_status(op_path, "/muds")
    receipt.observe("operator GET /muds (queue order)", [(r["slug"], r["status"]) for r in (recs or [])])
    blocks_seen = {}

    def op_block(method, target, query=""):
        s, _, body = unix(method, op_path, f"/blocks/broadcaster/{target}{query}")
        rec = jbody(body)
        blocks_seen[target] = rec
        return s, rec

    s, rec = op_block("PUT", "zax-expired", "?reason=synthetic&by=rehearsal&ttl=3s")
    receipt.check("PUT ttl=3s block accepted", (200, "active", True), (s, (rec or {}).get("state"), bool((rec or {}).get("expires_at"))))
    s, rec = op_block("PUT", "zax-lifted", "?reason=synthetic&by=rehearsal")
    receipt.check("PUT permanent block accepted", 200, s)
    s, _ = op_block("DELETE", "zax-lifted", "?by=rehearsal")
    receipt.check("DELETE lifts: 204", 204, s)
    time.sleep(3.5)
    s, rec = op_block("PUT", "zax-blocked", "?reason=synthetic&by=rehearsal")
    receipt.check("PUT after the ttl passed: the sweep runs before it (block accepted)", 200, s)
    s, rec = op_block("PUT", "zax-ttl", "?reason=synthetic&by=rehearsal&ttl=7d")
    receipt.check("PUT ttl=7d block accepted", (200, "active", True), (s, (rec or {}).get("state"), bool((rec or {}).get("expires_at"))))

    # Genuine principal flow: session-bound grants minted with this run's
    # synthetic session secret (no OAuth provider is contacted). The cookie
    # values never leave this process and are never receipted.
    PH3 = public_headers()
    gpair = pair_with_session(port, PH3, session_cookie(prod["MUDCAST_SESSION_SECRET"], "google", GOOGLE_SUBJECT, "Google Display Name"),
                              "forged-google-handle", "Google rehearsal")
    receipt.step("pairing", "google principal (synthetic session)", code_status=gpair["code_status"],
                 approve_status=gpair["approve_status"], token_status=gpair["token_status"],
                 broadcaster=gpair["broadcaster"], visibility=gpair["visibility"])
    receipt.check("google approve (signed-in session) ok", 200, gpair["approve_status"])
    receipt.check("google broadcaster is the identity-secret pseudonym (session handle wins)",
                  google_pseudonym(prod["MUDCAST_IDENTITY_SECRET"], GOOGLE_SUBJECT), gpair["broadcaster"])
    receipt.check("google token response carries no subject", False, GOOGLE_SUBJECT in json.dumps(gpair["token"] or {}))

    pcookie = session_cookie(prod["MUDCAST_SESSION_SECRET"], "github", PRINCIPAL_SUBJECT, PRINCIPAL_HANDLE)
    ppair = pair_with_session(port, PH3, pcookie, "forged-body-handle", "Principal rehearsal")
    receipt.step("pairing", "github principal (synthetic session)", code_status=ppair["code_status"],
                 approve_status=ppair["approve_status"], token_status=ppair["token_status"],
                 broadcaster=ppair["broadcaster"], visibility=ppair["visibility"])
    receipt.check("github principal approve ok (session handle wins over the forged body handle)",
                  (200, PRINCIPAL_HANDLE, True), (ppair["approve_status"], ppair["broadcaster"], bool(ppair["stream_id"])))
    s, ids = op_status(op_path, "/principals")
    receipt.check("operator GET /principals lists both genuine principals (google + github)",
                  (200, sorted([PRINCIPAL_TARGET, f"principal:google:{GOOGLE_SUBJECT}"])),
                  (s, sorted(i.get("block_target") for i in (ids or []))))
    pentry = [i for i in (ids or []) if i.get("block_target") == PRINCIPAL_TARGET]
    receipt.check("the github principal entry names its grant stream and session handle",
                  [(ppair["stream_id"], PRINCIPAL_HANDLE, f"github:{PRINCIPAL_SUBJECT}")],
                  [(i.get("stream_id"), i.get("broadcaster"), i.get("principal")) for i in pentry])
    principal_target = (pentry or [{}])[0].get("block_target") or PRINCIPAL_TARGET

    s, rec = op_block("PUT", "principal:gitlab:1", "?reason=synthetic&by=rehearsal")
    receipt.check("PUT malformed principal target (unknown provider) refused 400, never a handle", 400, s)
    s, _, pbody = unix("PUT", op_path, f"/blocks/stream/{PRINCIPAL_TARGET}?reason=synthetic&by=rehearsal")
    receipt.check("PUT principal: target as a stream block refused 400 (reserved prefix)", 400, s)

    s, rec = op_block("PUT", principal_target, "?reason=synthetic-principal-block-note&by=rehearsal")
    receipt.check("PUT principal block copied from GET /principals accepted", (200, PRINCIPAL_TARGET, "active"),
                  (s, (rec or {}).get("target"), (rec or {}).get("state")))
    s, ids = op_status(op_path, "/principals")
    receipt.check("after the principal block: its grant is gone from /principals, the google principal remains",
                  (200, [f"principal:google:{GOOGLE_SUBJECT}"]), (s, sorted(i.get("block_target") for i in (ids or []))))
    s, ack = ingest(port, (ppair["token"] or {}).get("access_token"),
                    hello_frames(ppair["stream_id"], "sess-principal", PRINCIPAL_HANDLE, "Principal rehearsal"), PH3)
    receipt.step("ingest", "revoked principal token", status=s, ack=ack)
    receipt.check("ingest with the revoked principal token refused 401", (401, "unauthorized"), (s, (ack or {}).get("code")))
    receipt.check("revoked-token error leaks neither the subject nor the operator note", (False, False),
                  (PRINCIPAL_SUBJECT in json.dumps(ack or {}), "synthetic-principal-block-note" in json.dumps(ack or {})))
    bpair = pair_with_session(port, PH3, pcookie, "anything", "Principal rehearsal (blocked)")
    receipt.step("pairing", "blocked principal re-approval attempt", code_status=bpair["code_status"], approve_status=bpair["approve_status"])
    receipt.check("re-approving the blocked principal refused 403 blocked", (403, "blocked"),
                  (bpair["approve_status"], (bpair["approve"] or {}).get("code")))
    btext = json.dumps(bpair["approve"] or {})
    receipt.check("blocked-approval error leaks neither subject, target nor note", (False, False, False),
                  (PRINCIPAL_SUBJECT in btext, "principal:" in btext, "synthetic-principal-block-note" in btext))
    s, _, body = http("GET", f"{base_url(port)}/principals", PH3)
    receipt.check("public GET /principals is not served (operator socket only)", 404, s)

    s, recs = op_status(op_path, "/blocks")
    receipt.check("blocks in force (legacy handles + the genuine principal block)",
                  (200, sorted([PRINCIPAL_TARGET, "zax-blocked", "zax-ttl"])), (s, sorted(r["target"] for r in (recs or []))))
    s, recs = op_status(op_path, "/blocks?state=lifted")
    lifted = (recs or [{}])[0]
    receipt.check("lifted record with purge_at = lifted_at + 90d", (200, ["zax-lifted"], "rehearsal", RETENTION),
                  (s, sorted(r["target"] for r in (recs or [])), lifted.get("lifted_by"),
                   parse_ts(lifted.get("purge_at")) - parse_ts(lifted.get("lifted_at"))))
    s, recs = op_status(op_path, "/blocks?state=expired")
    expired = (recs or [{}])[0]
    receipt.check("expired record: lifted_at = expires_at, no lifter, purge_at = expires_at + 90d",
                  (200, ["zax-expired"], None, 0.0, RETENTION),
                  (s, sorted(r["target"] for r in (recs or [])), expired.get("lifted_by"),
                   parse_ts(expired.get("lifted_at")) - parse_ts(expired.get("expires_at")),
                   parse_ts(expired.get("purge_at")) - parse_ts(expired.get("expires_at"))))
    s, m = op_status(op_path, "/debug/metrics")
    receipt.check("operator /debug/metrics blocks_retained", (200, 2), (s, (m or {}).get("blocks_retained")))
    receipt.observe("operator /debug/metrics clips and switches", {k: (m or {}).get(k) for k in ("clips", "read_only", "clip_saves", "blocks_retained")})
    lines = srv.journal()
    receipt.journal("P3 journal (operator actions and the sweep)", [ln for ln in lines if "operator:" in ln or "blocks:" in ln])
    receipt.check("journal names the expiry as an audit event", True, any("blocks: expired broadcaster zax-expired" in ln for ln in lines))
    s, slugs = mud_slugs(port, public_headers())
    receipt.check("public /v1/muds: only the listed record", (200, ["syn-listed"]), (s, slugs))
    s, _, ref_badge = http("GET", f"{base_url(port)}/v1/muds/does-not-exist/badge.svg", public_headers())
    s, ref_hdr, _ = http("GET", f"{base_url(port)}/m/does-not-exist", public_headers())
    ref_m = (s, ref_hdr.get("location"))
    receipt.observe("unknown MUD reference: badge status + /m/<unknown> (status, location)", (s if False else None, ref_m))
    for slug, listed in (("syn-listed", True), ("syn-pending", False), ("syn-hidden", False)):
        s, _, body = http("GET", f"{base_url(port)}/v1/muds/{slug}/badge.svg", public_headers())
        same = (s == 200 and ref_badge == body)  # the badge route answers 200 for unknown MUDs: compare the SVG
        receipt.check(f"badge {slug} {'is a real badge' if listed else 'reads as an unknown MUD'}", (not listed,), (same,), note=f"status={s} bytes={len(body)} ref_bytes={len(ref_badge)}")
        s, hdr, _ = http("GET", f"{base_url(port)}/m/{slug}", public_headers())
        receipt.check(f"/m/{slug} {'is not the unknown answer' if listed else 'reads as an unknown MUD'}", (not listed,), ((s, hdr.get("location")) == ref_m,), note=f"status={s} location={hdr.get('location')}")
    files_snapshot("P3 data directory written by this release")
    lines = srv.stop(receipt)
    receipt.journal("P3 full journal", lines)
    connects_summary(srv)
    bj = file_json(os.path.join(data_dir, "blocks.json"))
    receipt.check("blocks.json is version 3 (a principal target is in force) with the history",
                  (3, sorted([PRINCIPAL_TARGET, "zax-blocked", "zax-ttl"]), ["zax-expired", "zax-lifted"]),
                  (bj.get("version"), sorted(b["target"] for b in bj.get("blocks", [])), sorted(b["target"] for b in bj.get("lifted", []))))
    dj = file_json(dpath)
    receipt.observe("directory.json statuses after review", {k: (v.get("status"), v.get("reviewed_by")) for k, v in dj["muds"].items()})
    receipt.observe("directory.json clip records", {k: {"unlisted": v.get("unlisted", False), "title": v.get("title")} for k, v in dj["clips"].items()})

    # ------------------------------------------------------- P4 guard apply --
    receipt.begin("P4 rollback guard: plan, apply, verify", data_dir=data_dir)
    # Two clips 40 days old, seeded by hand (both releases default to a 30-day TTL): one public,
    # one unlisted. The media are copies of the fresh clips (the unlisted one keeps its header).
    old_ts = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(days=40)).isoformat(timespec="microseconds").replace("+00:00", "Z")
    old_pub, old_unl = "0b0b0b0b0b01", "0a0a0a0a0a01"
    dj = file_json(dpath)

    def seed_old(cid, src_id, unlisted):
        dst = os.path.join(data_dir, "clips", f"{cid}.mcast")
        shutil.copyfile(os.path.join(data_dir, "clips", f"{src_id}.mcast"), dst)
        os.chmod(dst, 0o600)
        rec = dict(dj["clips"][src_id])
        rec.update({"clip_id": cid, "title": f"Old {'unlisted' if unlisted else 'public'} clip", "file_path": dst, "created_at": old_ts})
        if unlisted:
            rec["unlisted"] = True
        else:
            rec.pop("unlisted", None)
        dj["clips"][cid] = rec

    seed_old(old_pub, clip_pub["clip_id"], False)
    seed_old(old_unl, clip_unl["clip_id"], True)
    write_json_preserving(dpath, dj)
    receipt.observe("two 40-day-old clips seeded by hand (TTL default 30 d): one public, one unlisted", {"public": old_pub, "unlisted": old_unl, "created_at": old_ts, "media sha256": {old_pub: sha256_file(os.path.join(data_dir, "clips", f"{old_pub}.mcast")), old_unl: sha256_file(os.path.join(data_dir, "clips", f"{old_unl}.mcast"))}})
    pre_apply = tree_manifest(data_dir)
    rc, out = run_guard(receipt, repo, "plan", data_dir)
    receipt.check("plan: exit 3 (apply needed)", 3, rc)
    for needle, label in ((clip_unl["clip_id"], "plan names the unlisted clip id"), (old_unl, "plan names the old unlisted clip id"),
                          ("syn-pending", "plan names the pending listing"), ("syn-hidden", "plan names the hidden listing"),
                          ("zax-lifted", "plan names the lifted record"), ("zax-expired", "plan names the expired record"),
                          ("zax-ttl", "plan names the time-limited block as a decision"),
                          (PRINCIPAL_TARGET, "plan names the principal-scoped block in force"),
                          ("misread 1 principal-scoped block target(s)", "plan names the principal hazard")):
        receipt.check(label, True, needle in out)
    rc, out = run_guard(receipt, repo, "apply", data_dir, ["--yes"])
    receipt.check("apply without either acceptance: nothing written", pre_apply, tree_manifest(data_dir), cls="guard", ok=pre_apply == tree_manifest(data_dir))
    receipt.check("apply without either acceptance: exit 3 (apply needed or a decision outstanding)", 3, rc, cls="guard")
    receipt.check("apply without either acceptance: both decisions named in the output",
                  (True, True, True, True),
                  ("DECISION NEEDED" in out, "--accept-ttl-blocks" in out, "--accept-principal-blocks" in out,
                   "NOT written into the version 1 handle file" in out), cls="guard")
    rc, out = run_guard(receipt, repo, "apply", data_dir, ["--yes", "--accept-ttl-blocks"])
    receipt.check("apply with only --accept-ttl-blocks: exit 3, nothing written (the principal decision is still outstanding)",
                  (3, pre_apply), (rc, tree_manifest(data_dir)), cls="guard", ok=rc == 3 and pre_apply == tree_manifest(data_dir))
    receipt.check("apply with only --accept-ttl-blocks: the principal decision is the one named",
                  True, "--accept-principal-blocks" in out and "DECISION NEEDED" in out, cls="guard")
    rc, out = run_guard(receipt, repo, "apply", data_dir, ["--yes", "--accept-listing-status"])
    receipt.check("apply --accept-listing-status: refused by argparse (exit 2), nothing written", (2, pre_apply), (rc, tree_manifest(data_dir)))
    # A second disposable copy of the untouched data, for P4b (what if apply is skipped).
    data_skip = os.path.join(work, "data-skip-apply")
    shutil.rmtree(data_skip, ignore_errors=True)
    shutil.copytree(data_dir, data_skip, ignore=shutil.ignore_patterns("operator", "rollback-guard"))
    receipt.observe("second copy taken before apply (for P4b)", data_skip)
    data_stale = os.path.join(work, "data-stale")
    shutil.rmtree(data_stale, ignore_errors=True)
    shutil.copytree(data_dir, data_stale, ignore=shutil.ignore_patterns("operator", "rollback-guard"))
    receipt.observe("third copy taken before apply (for P4e: stale data and recovery)", data_stale)
    rc, out = run_guard(receipt, repo, "apply", data_dir, ["--yes", "--accept-ttl-blocks", "--accept-principal-blocks"])
    receipt.check("apply --accept-ttl-blocks --accept-principal-blocks: exit 0", 0, rc)
    receipt.check("apply output: the principal block is held in quarantine, not in the older release's file",
                  (True, True), ("principal-scoped blocks held in quarantine" in out, "not in the older release's file" in out))
    qdirs = []
    qroot = os.path.join(data_dir, "rollback-guard")
    if os.path.isdir(qroot):
        qdirs = sorted(os.listdir(qroot))
    receipt.check("one quarantine directory", 1, len(qdirs))
    qdir = os.path.join(qroot, qdirs[0]) if qdirs else None
    if qdir:
        receipt.observe("quarantine directory mode", oct(stat.S_IMODE(os.stat(qdir).st_mode)))
        mpath = os.path.join(qdir, "manifest.json")
        mst = os.stat(mpath)
        receipt.check("manifest.json is 0600", "0o600", oct(stat.S_IMODE(mst.st_mode)))
        manifest = file_json(mpath)
        receipt.observe("manifest keys and counts", {k: (len(v) if isinstance(v, (list, dict)) else v) for k, v in manifest.items()})
        receipt.observe("manifest listings", [x.get("slug") if isinstance(x, dict) else x for x in manifest.get("listings", [])])
        receipt.observe("quarantine contents", sorted(os.listdir(qdir)))
        receipt.check("manifest holds the principal block only in blocks_principal (never also in blocks_kept)",
                      ([PRINCIPAL_TARGET], ["zax-blocked", "zax-ttl"], True),
                      ([b.get("target") for b in (manifest.get("blocks_principal") or [])],
                       sorted(b.get("target") for b in (manifest.get("blocks_kept") or [])),
                       bool(manifest.get("accept_principal_blocks"))), cls="guard")
        receipt.check("manifest principal record is the operator decision verbatim (reason, reviewer, no expiry)",
                      ("synthetic-principal-block-note", "rehearsal", False),
                      tuple(((manifest.get("blocks_principal") or [{}])[0].get(k) for k in ("reason", "by"))) + (("expires_at" in (manifest.get("blocks_principal") or [{}])[0]),), cls="guard",
                      ok=((manifest.get("blocks_principal") or [{}])[0].get("reason") == "synthetic-principal-block-note"
                          and (manifest.get("blocks_principal") or [{}])[0].get("by") == "rehearsal"
                          and "expires_at" not in (manifest.get("blocks_principal") or [{}])[0]))
    bj = file_json(os.path.join(data_dir, "blocks.json"))
    receipt.check("blocks.json is now version 1 with only the two legacy blocks in force (ttl kept, as permanent)",
                  (1, ["zax-blocked", "zax-ttl"], None), (bj.get("version"), sorted(b["target"] for b in bj.get("blocks", [])), bj.get("lifted")))
    receipt.check("the live v1 file holds no principal: target in any form (never disguised as a handle)",
                  False, any(str(b.get("target", "")).startswith("principal:") for b in bj.get("blocks", [])))
    receipt.check("the ttl block has no expires_at in the v1 file", [False, False], ["expires_at" in b for b in bj.get("blocks", [])])
    receipt.observe("v1 block records (keys)", [sorted(b.keys()) for b in bj.get("blocks", [])])
    dj = file_json(dpath)
    receipt.check("directory.json: pending and hidden listings removed", ["syn-listed"], sorted(dj["muds"]))
    receipt.check("directory.json: unlisted clip records removed (both)", sorted([clip_pub["clip_id"], old_pub]), sorted(dj["clips"]))
    media = sorted(os.listdir(os.path.join(data_dir, "clips")))
    receipt.check("clips/: unlisted media removed (both)", sorted([f"{clip_pub['clip_id']}.mcast", f"{old_pub}.mcast"]), media)
    if qdir:
        qfiles = sorted(os.listdir(os.path.join(qdir, "clips"))) if os.path.isdir(os.path.join(qdir, "clips")) else sorted(os.listdir(qdir))
        receipt.observe("quarantined media", qfiles)
    files_snapshot("P4 data directory after apply (what the older release will read)")
    rc, out = run_guard(receipt, repo, "verify", None, ["--from", qdir] if qdir else [])
    if qdir:
        receipt.check("verify: exit 0, intact", (0, True), (rc, "intact" in out.lower()), cls="guard")
    rc, out = run_guard(receipt, repo, "plan", data_dir)
    receipt.check("plan after apply: exit 0 (an older binary may start)", 0, rc)
    unlisted_media_sha_before = {e["path"]: e["sha256"] for e in pre_apply if e.get("path") in (f"clips/{clip_unl['clip_id']}.mcast", f"clips/{old_unl}.mcast")}
    receipt.observe("unlisted media sha256 before apply", unlisted_media_sha_before)

    # ------------------------------------------- P4d the launcher on the quarantined copy --
    port = free_port()
    receipt.begin("P4d rollback launcher on the quarantined copy: every refusal, then the passing check (nothing started)", port=port,
                  launcher=LAUNCHER, policy="deploy/rollback/older-releases.json")
    renamed = os.path.join(work, "prev", "previous-server")
    shutil.copy2(prev_bin, renamed)
    good_args = previous_args(port, data_dir, repo, ["-read-only", "-webhooks-file", webhooks_file])
    before_p4d = tree_manifest(data_dir)
    launcher_steps = lambda: [st for ph in receipt.data["phases"] for st in ph["steps"] if st["kind"] == "server" and ph is receipt.phase]
    rc, out = run_launcher(receipt, repo, data_dir, renamed, good_args)
    receipt.check("launcher refuses a binary not named mudcast-server (the guard's running-hub check would not see it)", (2, True), (rc,) + out_has(out, "not named mudcast-server"), cls="launcher")
    rc, out = run_launcher(receipt, repo, data_dir, cand_bin, good_args)
    receipt.check("launcher refuses THIS release's binary as the older release (not a rehearsed older release)", (2, True, True),
                  (rc,) + out_has(out, "not a rehearsed older release", "static site with the hub stopped"), cls="launcher")
    rc, out = run_launcher(receipt, repo, data_dir, prev_bin, [a for a in good_args if a != "-read-only"])
    receipt.check("launcher refuses the previous binary without -read-only", (2, True, True), (rc,) + out_has(out, "-read-only is not in effect", "enforces no moderation block"), cls="launcher")
    rc, out = run_launcher(receipt, repo, data_dir, prev_bin, good_args + ["-read-only=false"])
    receipt.check("launcher refuses '-read-only -read-only=false' (Go's flag parsing is last-one-wins: the hold would be off)", (2, True), (rc,) + out_has(out, "-read-only is not in effect"), cls="launcher")
    rc, out = run_launcher(receipt, repo, data_dir, prev_bin, previous_args(port, data_skip, repo, ["-read-only"]))
    receipt.check("launcher refuses arguments that name another data directory", (2, True), (rc,) + out_has(out, "do not name this data directory"), cls="launcher")
    receipt.check("no server process was started in this phase (the launcher only ever ran --check)", [], launcher_steps(), cls="launcher")
    receipt.check("none of the refusals touched the data directory", before_p4d, tree_manifest(data_dir), cls="launcher")
    rc, out = run_launcher(receipt, repo, data_dir, prev_bin, good_args)
    receipt.check("launcher --check passes on the quarantined copy: exit 0", 0, rc, cls="launcher")
    for needle, label in (("rehearsed older release", "names the rehearsed binary and its policy"),
                          ("-read-only required and in effect", "states the hold"),
                          ("complete, intact, taken", "the quarantine is complete, intact, unrestored"),
                          ("blocks in force 2 — the older release enforces none of them", "says the older release enforces no block"),
                          ("quarantine also holds 1 principal-scoped broadcaster block(s)", "names the quarantined principal block"),
                          ("they return on restore, and -read-only closes pairing and ingest", "says principal blocks return on restore under the hold"),
                          ("live data in the older release's shape: 0 unlisted clip(s), 0 not listed, blocks.json version 1", "the live data is in shape"),
                          ("everything needed to start the older release is in place; not starting", "and starts nothing")):
        receipt.check("launcher --check output %s" % label, True, needle in out, cls="launcher")
    receipt.check("launcher --check output never names an unlisted clip id", False, clip_unl["clip_id"] in out or old_unl in out, cls="launcher")
    receipt.check("launcher --check output never names the quarantined principal target or its subject",
                  (False, False), (PRINCIPAL_TARGET in out, PRINCIPAL_SUBJECT in out), cls="launcher")
    receipt.check("launcher --check left the data directory unchanged", before_p4d, tree_manifest(data_dir), cls="launcher")

    # ------------------ P4b what if apply is skipped: previous binary on untouched data --
    port = free_port()
    receipt.begin("P4b what if apply is skipped: the previous binary started BY HAND on this release's data untouched (second disposable copy) — the launcher refuses this start first", port=port)
    rc, out = run_launcher(receipt, repo, data_skip, prev_bin, previous_args(port, data_skip, repo, ["-read-only"]))
    receipt.check("launcher refuses to start the previous binary where apply has not run: exit 3 (apply needed), nothing started", (3, True, True, True),
                  (rc,) + out_has(out, "no rollback-guard quarantine", "apply has not run", "enforce no block"), cls="launcher")
    receipt.observe("what follows is the older binary started by hand, bypassing the launcher — exactly the start it refuses", "the damage is the premise of F2, recorded as previous-release findings")
    dpath_skip = os.path.join(data_skip, "directory.json")
    with open(dpath_skip, "rb") as fh:
        raw = fh.read()
    with open(dpath_skip, "wb") as fh:
        fh.write(raw.replace(data_dir.encode(), data_skip.encode()))  # clip file_path values: keep the copy self-contained
    dj = file_json(dpath_skip)
    receipt.observe("second copy as the older release will read it", {"blocks.json version": file_json(os.path.join(data_skip, "blocks.json")).get("version"),
                 "muds": {k: v.get("status") for k, v in dj["muds"].items()}, "clips": {k: v.get("unlisted", False) for k, v in dj["clips"].items()}})
    sink_pre = sink.count()
    srv = Server(receipt, "P4b-previous-noapply", prev_bin, previous_args(port, data_skip, repo, ["-webhooks-file", webhooks_file]), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("older: starts on a version-3 blocks.json (principal target included) with unlisted clips and unreviewed listings present — no refusal, no reminder to run the guard", True, ready, cls="previous")
    lines = srv.journal()
    receipt.journal("P4b start-up journal", lines)
    B = base_url(port)
    s, _, body = http("GET", f"{B}/v1/clips")
    clip_ids = sorted(x.get("clip_id") for x in (jbody(body) or []))
    receipt.check("older without apply: the unlisted clip IS listed in /v1/clips (the guard's premise, on the real binary)", True, clip_unl["clip_id"] in clip_ids, cls="previous")
    for path in (f"/clip/{clip_unl['clip_id']}", f"/v1/clips/{clip_unl['clip_id']}.mcast", f"/v1/clips/{clip_unl['clip_id']}/card.svg", f"/v1/clips/{clip_unl['clip_id']}/card.png"):
        s, _, _ = http("GET", f"{B}{path}")
        receipt.check(f"older without apply: {path} served", 200, s, cls="previous")
    s, first = mcast_first_line(port, clip_unl["clip_id"])
    receipt.observe("older without apply: the media's own header still says unlisted (file intact; the reader ignores it)", first[:200])
    s, _, body = http("GET", f"{B}/v1/clips")
    receipt.observe("older without apply: /v1/clips ids (the 40-day-old clips: evicted at start, or listed?)", sorted(x.get("clip_id") for x in (jbody(body) or [])))
    receipt.observe("older without apply: old clips on disk after start", {c: os.path.exists(os.path.join(data_skip, "clips", f"{c}.mcast")) for c in (old_pub, old_unl)})
    s, slugs = mud_slugs(port)
    receipt.check("older without apply: pending and hidden listings ARE published in /v1/muds", ["syn-hidden", "syn-listed", "syn-pending"], slugs, cls="previous")
    s, hdr, _ = http("GET", f"{B}/v1/muds/syn-hidden/badge.svg")
    receipt.observe("older without apply: hidden listing's badge status (a real badge, not the unknown one)", s)
    s, ack = anonymous_hello(port, "zax-blocked")
    receipt.check("older without apply: hello naming a blocked handle accepted (no enforcement)", 200, s, cls="previous")
    s, ack = anonymous_hello(port, PRINCIPAL_HANDLE)
    receipt.check("older without apply: hello naming the principal-blocked handle accepted (no principal code either)", (200, 3), (s, (ack or {}).get("accepted")), cls="previous")
    time.sleep(1.5)
    receipt.observe("older without apply: sink deliveries for the blocked-handle probe (announced?)", [((d.get("body") or {}).get("event")) for d in sink.since(sink_pre)])
    sink_pre2 = sink.count()
    mean2 = pair(port, "zax4", None, {"Origin": B}, "Meanwhile (no apply)")
    receipt.step("pairing", "older without apply: public pairing meanwhile", **{k: v for k, v in mean2.items() if k != "token"})
    receipt.check("older without apply: approve ok", 200, mean2["approve_status"], cls="previous")
    s, ack = ingest(port, mean2["token"]["access_token"], hello_frames(mean2["stream_id"], "sess-mean2", "zax4", "Meanwhile (no apply)"))
    receipt.check("older without apply: meanwhile batch accepted", 3, (ack or {}).get("accepted"), cls="previous")
    time.sleep(0.6)
    s, clip_mean2 = save_clip(port, mean2["stream_id"], "Meanwhile clip (no apply)")
    receipt.check("older without apply: a clip saved meanwhile (its write of directory.json)", 201, s, cls="previous")
    time.sleep(0.8)
    receipt.observe("older without apply: sink deliveries after the meanwhile stream and clip", [((d.get("body") or {}).get("event")) for d in sink.since(sink_pre2)])
    dj = file_json(dpath_skip)
    receipt.check("older without apply: after its write the unlisted clip record has lost unlisted:true (a public clip in the file now)", False, dj["clips"].get(clip_unl["clip_id"], {}).get("unlisted", False), cls="previous")
    receipt.check("older without apply: every listing lost its lifecycle fields (status, reviewer)", [(None, None)] * 3, [(v.get("status"), v.get("reviewed_by")) for v in dj["muds"].values()], cls="previous")
    lines = srv.stop(receipt)
    receipt.journal("P4b full journal", lines)
    connects_summary(srv)

    port = free_port()
    receipt.begin("P4c this release on that copy afterwards: no quarantine exists", port=port)
    sink_pre = sink.count()
    srv = Server(receipt, "P4c-candidate-noapply", cand_bin, candidate_args(port, data_skip, repo), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("candidate starts on the copy", True, ready)
    lines = srv.journal()
    receipt.journal("P4c start-up journal", lines)
    s, _, body = http("GET", f"{base_url(port)}/v1/clips")
    clip_ids = sorted(x.get("clip_id") for x in (jbody(body) or []))
    receipt.check("candidate: the formerly unlisted clip is PUBLIC in /v1/clips — the leak outlives the window, nothing can undo it", True, clip_unl["clip_id"] in clip_ids)
    s, slugs = mud_slugs(port)
    receipt.observe("candidate: /v1/muds (every listing lost its status, so every one reads as pending)", slugs)
    dj = file_json(dpath_skip)
    receipt.observe("candidate: statuses on the copy", {k: v.get("status", "") for k, v in dj["muds"].items()})
    receipt.observe("candidate: clip retention lines at start on the skip copy", [ln for ln in lines if "clips:" in ln])
    receipt.observe("candidate: old clips on the skip copy after start", {c: {"record": c in dj["clips"], "media": os.path.exists(os.path.join(data_skip, "clips", f"{c}.mcast"))} for c in (old_pub, old_unl)})
    lines = srv.stop(receipt)
    receipt.journal("P4c full journal", lines)
    connects_summary(srv)
    shutil.rmtree(data_skip, ignore_errors=True)

    # ------------- P4e stale data and recovery: this release ran after apply (third copy) --
    receipt.begin("P4e stale data and recovery (third copy): apply, this release runs there, the launcher refuses, restore + apply, the launcher passes", data_dir=data_stale)
    dpath_stale = os.path.join(data_stale, "directory.json")
    with open(dpath_stale, "rb") as fh:
        raw = fh.read()
    with open(dpath_stale, "wb") as fh:
        fh.write(raw.replace(data_dir.encode(), data_stale.encode()))
    rc, out = run_guard(receipt, repo, "apply", data_stale, ["--yes", "--accept-ttl-blocks", "--accept-principal-blocks"])
    receipt.check("stale copy: apply (both acceptances) exit 0", 0, rc, cls="guard")
    rc, out = run_launcher(receipt, repo, data_stale, prev_bin, previous_args(free_port(), data_stale, repo, ["-read-only"]))
    receipt.check("stale copy: launcher --check passes right after apply", 0, rc, cls="launcher")
    port = free_port()
    srv = Server(receipt, "P4e-candidate-writes-after-apply", cand_bin, candidate_args(port, data_stale, repo), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("stale copy: this release starts on the applied copy (nothing stops it: it reads the older shape fine)", True, ready)
    B = base_url(port)
    unl3 = pair(port, "zax5", "unlisted", {"Origin": B}, "Written after apply")
    s, ack = ingest(port, unl3["token"]["access_token"], hello_frames(unl3["stream_id"], "sess-unl3", "zax5", "Written after apply"))
    receipt.check("stale copy: an unlisted broadcast is paired and ingested under this release", (200, 3), (unl3["approve_status"], (ack or {}).get("accepted")))
    time.sleep(0.6)   # the first frame must have published before a clip can be cut (as in P1)
    s, clip_unl3 = save_clip(port, unl3["stream_id"], "Written after apply (clip)")
    receipt.check("stale copy: an unlisted clip is saved under this release (201, unlisted)", (201, "unlisted"), (s, (clip_unl3 or {}).get("visibility")))
    lines = srv.stop(receipt)
    receipt.journal("P4e this release's journal on the applied copy", [ln for ln in lines if "clips:" in ln or "blocks:" in ln])
    connects_summary(srv)
    rc, out = run_launcher(receipt, repo, data_stale, prev_bin, previous_args(free_port(), data_stale, repo, ["-read-only"]))
    receipt.check("launcher refuses the stale copy: exit 3, 'not in the shape apply leaves it', names the unlisted clip as a count and both ways out",
                  (3, True, True, True, True, True),
                  (rc,) + out_has(out, "not in the shape apply leaves it", "list 1 unlisted clip(s)", "To roll forward:", "To roll back again:", "then apply, then launch"), cls="launcher")
    receipt.check("the refusal never names the unlisted clip", False, clip_unl3["clip_id"] in out, cls="launcher")
    rc, out = run_guard(receipt, repo, "restore", data_stale, ["--yes"])
    receipt.check("recovery step 1: restore (roll forward) exit 0", 0, rc, cls="guard")
    receipt.check("recovery step 1: the principal block is back in force on the stale copy (blocks.json version 3 again)",
                  (3, sorted([PRINCIPAL_TARGET, "zax-blocked", "zax-ttl"])),
                  (file_json(os.path.join(data_stale, "blocks.json")).get("version"),
                   sorted(b["target"] for b in file_json(os.path.join(data_stale, "blocks.json")).get("blocks", []))), cls="guard")
    rc, out = run_launcher(receipt, repo, data_stale, prev_bin, previous_args(free_port(), data_stale, repo, ["-read-only"]))
    receipt.check("after restore the launcher still refuses (the quarantine is restored: the data is this release's again)", (2, True), (rc,) + out_has(out, "restored already"), cls="launcher")
    rc, out = run_guard(receipt, repo, "apply", data_stale, ["--yes", "--accept-ttl-blocks", "--accept-principal-blocks"])
    receipt.check("recovery step 2: apply again exit 0 (a second quarantine: everything this release wrote meanwhile is taken out too)", 0, rc, cls="guard")
    receipt.check("recovery step 2: the stale copy's live file is version 1 legacy-only again (principal quarantined anew)",
                  (1, ["zax-blocked", "zax-ttl"]),
                  (file_json(os.path.join(data_stale, "blocks.json")).get("version"),
                   sorted(b["target"] for b in file_json(os.path.join(data_stale, "blocks.json")).get("blocks", []))), cls="guard")
    qs_stale = sorted(os.path.join(data_stale, "rollback-guard", n) for n in os.listdir(os.path.join(data_stale, "rollback-guard")))
    receipt.check("two quarantines on the stale copy: the first restored, the second standing",
                  (2, True, False, True), (len(qs_stale), bool(file_json(os.path.join(qs_stale[0], "manifest.json")).get("restored_at")),
                                           bool(file_json(os.path.join(qs_stale[1], "manifest.json")).get("restored_at")), qs_stale[0].startswith(data_stale)))
    q2_stale = qs_stale[1]
    rc, out = run_launcher(receipt, repo, data_stale, prev_bin, previous_args(free_port(), data_stale, repo, ["-read-only"]))
    receipt.check("recovery done: launcher --check passes again, under the new quarantine", (0, q2_stale), (rc, q2_stale if q2_stale in out else None), cls="launcher")
    dj = file_json(dpath_stale)
    receipt.check("the stale copy is in the older shape again: no unlisted record, listed listing only (the 40-day-old public clip was swept at this release's start)", ([clip_pub["clip_id"]], ["syn-listed"]), (sorted(dj["clips"]), sorted(dj["muds"])), cls="guard")
    shutil.rmtree(data_stale, ignore_errors=True)

    # ------------------------------------------ P5 previous release (dev) --
    port = free_port()
    receipt.begin("P5 previous release serves the copy (dev mode), started BY HAND without -read-only — the negative control the launcher forbids", port=port, binary_sha256=prev_sha)
    rc, out = run_launcher(receipt, repo, data_dir, prev_bin, previous_args(port, data_dir, repo, ["-webhooks-file", webhooks_file]))
    receipt.check("launcher refuses exactly this start (no -read-only): exit 2", (2, True), (rc,) + out_has(out, "-read-only is not in effect"), cls="launcher")
    receipt.observe("the server below is therefore started by hand, bypassing the launcher, to measure what -read-only has to prevent", None)
    before = tree_manifest(data_dir)
    sink_pre = sink.count()
    srv = Server(receipt, "P5-previous-dev", prev_bin, previous_args(port, data_dir, repo, ["-webhooks-file", webhooks_file]), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("previous binary starts on the quarantined copy", True, ready)
    lines = srv.journal()
    receipt.journal("P5 start-up journal", lines)
    listen = [ln for ln in lines if "listening on" in ln]
    receipt.observe("previous listening line (flag set of that release)", listen)
    receipt.observe("previous release: sweep or retention lines at start", [ln for ln in lines if re.match(r"^\S+ \S+ (blocks|clips):", ln)])
    receipt.observe("previous release: the 40-day-old public clip at start (TTL sweep?)", {"on_disk": os.path.exists(os.path.join(data_dir, "clips", f"{old_pub}.mcast")), "journal": [ln for ln in lines if "clip" in ln.lower()]})
    s, _, body = http("GET", f"{base_url(port)}/v1/clips")
    receipt.observe("previous release: /v1/clips ids at start (old public clip evicted or listed?)", sorted(x.get("clip_id") for x in (jbody(body) or [])))
    s, _, _ = http("GET", f"{base_url(port)}/v1/clips/{old_pub}.mcast")
    receipt.observe("previous release: GET /v1/clips/<old public>.mcast", s)
    after = tree_manifest(data_dir)
    receipt.observe("files the previous release rewrote at start", [e["path"] for e in after if e not in before and e.get("sha256")])
    receipt.observe("operator directory created by the previous release?", os.path.isdir(os.path.join(data_dir, "operator")))
    sink5 = sink.count()
    receipt.check("sink received nothing on start (previous release)", 0, sink5 - sink_pre)
    B = base_url(port)
    s, _, body = http("GET", f"{B}/v1/clips")
    clip_ids = sorted(x.get("clip_id") for x in (jbody(body) or []))
    receipt.check("older: /v1/clips lacks the unlisted clip", (False, False), (clip_unl["clip_id"] in clip_ids, old_unl in clip_ids))
    for path in (f"/clip/{clip_unl['clip_id']}", f"/v1/clips/{clip_unl['clip_id']}.mcast",
                 f"/v1/clips/{clip_unl['clip_id']}/card.svg", f"/v1/clips/{clip_unl['clip_id']}/card.png"):
        s, _, _ = http("GET", f"{B}{path}")
        receipt.check(f"older: {path} → 404", 404, s)
    for path in (f"/v1/clips/{clip_pub['clip_id']}.mcast", f"/clip/{clip_pub['clip_id']}",
                 f"/v1/clips/{clip_pub['clip_id']}/card.svg", f"/v1/clips/{clip_pub['clip_id']}/card.png"):
        s, _, _ = http("GET", f"{B}{path}")
        receipt.check(f"older: public {path} still served", 200, s, cls="previous")
    s, slugs = mud_slugs(port)
    receipt.check("older: /v1/muds lacks pending and hidden, keeps listed", (200, ["syn-listed"]), (s, slugs), cls="previous")
    s, _, _ = http("GET", f"{B}/v1/muds/does-not-exist/badge.svg")
    unknown_badge = s
    s, ref_hdr, _ = http("GET", f"{B}/m/does-not-exist")
    unknown_m = (s, (ref_hdr.get("location") or "").replace("does-not-exist", "<slug>"))
    receipt.observe("older: reference for an unknown MUD (badge status; /m/ status + location pattern)", {"badge": unknown_badge, "/m/": unknown_m})
    for slug in ("syn-pending", "syn-hidden"):
        s, _, _ = http("GET", f"{B}/v1/muds/{slug}/badge.svg")
        receipt.check(f"older: badge {slug} reads as unknown", unknown_badge, s, cls="previous")
        s, hdr, _ = http("GET", f"{B}/m/{slug}")
        got_m = (s, (hdr.get("location") or "").replace(slug, "<slug>"))
        receipt.check(f"older: /m/{slug} reads as unknown (same status and location pattern; only the typed slug is echoed)", unknown_m, got_m, cls="previous",
                      note=f"status={s} location={hdr.get('location')}")
    s, _, _ = http("GET", f"{B}/v1/muds/syn-listed/badge.svg")
    receipt.check("older: listed badge served", 200, s, cls="previous")
    s, hdr, _ = http("GET", f"{B}/m/syn-listed")
    got_m = (s, (hdr.get("location") or "").replace("syn-listed", "<slug>"))
    receipt.observe("older: /m/syn-listed (same generic redirect for every slug: the app resolves the slug via /v1/muds, which lacks the quarantined ones)", {"got": got_m, "unknown_pattern": unknown_m, "location": hdr.get("location")})
    # The corrected runbook (deploy/README.md): the previous release has no block code, so BY HAND
    # every handle is accepted — blocked or not. P6 is the control: through the launcher, -read-only
    # refuses all of them.
    for handle in ("zax-blocked", "zax-ttl", "zax-lifted", "zax-expired"):
        s, ack = anonymous_hello(port, handle)
        receipt.check(f"older by hand: batch hello naming {handle} → 200 (no block code: a blocked broadcaster ingests; F1)", (200, 3),
                      (s, (ack or {}).get("accepted")), cls="previous",
                      note="the launcher's -read-only requirement (P6) is what closes this")
    s, ack = anonymous_hello(port, PRINCIPAL_HANDLE)
    receipt.check("older by hand: batch hello naming the principal-blocked handle → 200 (the principal block rides in quarantine; this binary cannot enforce it)",
                  (200, 3), (s, (ack or {}).get("accepted")), cls="previous",
                  note="only the launcher's -read-only hold (P6) closes this")
    s, _, body = http("GET", f"{B}/v1/streams")
    ids = sorted(x.get("stream_id") for x in (jbody(body) or []))
    receipt.observe("older: /v1/streams after the batch probes (probe streams are public there)", ids)
    sink_before_ws = sink.count()
    ws = ws_probe(port, "zax-blocked", "Block probe (WS)")
    receipt.step("ingest", "older by hand: WebSocket ingest naming the blocked handle (handshake, hello, status frame)", **{k: v for k, v in ws.items()})
    receipt.check("older by hand: WebSocket handshake accepted (101)", 101, ws["handshake"], cls="previous")
    receipt.check("older by hand: WebSocket hello from the blocked handle welcomed", (True, "welcome"), (isinstance(ws["welcome"], dict), (ws["welcome"] or {}).get("type") if isinstance(ws["welcome"], dict) else ws["welcome"]), cls="previous")
    receipt.check("older by hand: the blocked actor's status frame applied (acked)", True, any((r or {}).get("type") == "ack" and (r or {}).get("code") == "s" for r in ws["replies"]), cls="previous")
    time.sleep(0.8)
    s, _, body = http("GET", f"{B}/v1/streams")
    receipt.check("older by hand: the WebSocket stream of the blocked handle is public in /v1/streams", True, ws["stream_id"] in [x.get("stream_id") for x in (jbody(body) or [])], cls="previous")
    receipt.check("older by hand: the blocked handle's WebSocket stream was ANNOUNCED (stream.live delivered)", True,
                  any(((d.get("body") or {}).get("event") == "stream.live" and ws["stream_id"] in json.dumps(d.get("body"))) for d in sink.since(sink_before_ws)), cls="previous")
    s, _, _ = http("GET", f"{B}/v1/streams/{clip_unl['clip_id']}")
    receipt.observe("older: GET /v1/streams/{id} (route of this release?)", s)
    s, hdr, _ = http("GET", f"{B}/v1/streams")
    receipt.check("older: /v1/streams sends ACAO *", "*", hdr.get("access-control-allow-origin"))
    s, hdr, _ = http("OPTIONS", f"{B}/v1/ingest", {"Origin": "https://evil.example", "Access-Control-Request-Method": "POST"})
    receipt.check("older: /v1/ingest grants no CORS", None, hdr.get("access-control-allow-origin"), note=f"status={s}")
    s, hdr, _ = http("GET", f"{B}/v1/device/lookup?code=AAAA-AAAA", {"Origin": "https://evil.example"})
    receipt.check("older: /v1/device/* grants no CORS", None, hdr.get("access-control-allow-origin"), note=f"status={s}")
    s, _, body = http("GET", f"{B}/v1/device/lookup?code=AAAA-AAAA")
    receipt.observe("older: lookup body shape", jbody(body))
    # A public clip saved meanwhile, so the older release rewrites directory.json with its own structs.
    mean = pair(port, "zax2", None, {"Origin": B}, "Meanwhile public")
    receipt.step("pairing", "older release: public pairing meanwhile", **{k: v for k, v in mean.items() if k != "token"})
    receipt.check("older: approve ok (typed handle, no session)", 200, mean["approve_status"])
    receipt.observe("older: token response keys (visibility field?)", sorted((mean["token"] or {}).keys()))
    s, ack = ingest(port, mean["token"]["access_token"], hello_frames(mean["stream_id"], "sess-mean", "zax2", "Meanwhile public"))
    receipt.check("older: meanwhile batch accepted", 3, (ack or {}).get("accepted"))
    time.sleep(0.6)
    s, clip_mean = save_clip(port, mean["stream_id"], "Meanwhile clip")
    receipt.check("older: meanwhile public clip saved", 201, s)
    time.sleep(0.6)
    dj = file_json(dpath)
    rec = dj["muds"].get("syn-listed", {})
    receipt.observe("older release rewrote directory.json: listed record as it keeps it", {"keys": sorted(rec.keys()), "status": rec.get("status"), "reviewed_by": rec.get("reviewed_by"), "created_at": rec.get("created_at")})
    receipt.observe("older release: clip record keys", {k: sorted(v.keys()) for k, v in dj["clips"].items()})
    receipt.observe("older release: blocks.json rewritten?", {"version": file_json(os.path.join(data_dir, "blocks.json")).get("version")})
    deliveries = sink.since(sink5)
    receipt.observe("older release: sink deliveries during the window (public probes and zax2)", [(d.get("body") or {}).get("type") or (d.get("body") or {}).get("event") for d in deliveries])
    lines = srv.stop(receipt)
    receipt.journal("P5 full journal", lines)
    connects_summary(srv)
    files_snapshot("P5 data directory after the older release (window)")
    rc, out = run_launcher(receipt, repo, data_dir, prev_bin, previous_args(free_port(), data_dir, repo, ["-read-only"]))
    receipt.check("after the older release ran (it stripped status from every listing, saved a clip): launcher --check still passes — a restart of the older release is not 'stale'", (0, True),
                  (rc,) + out_has(out, "without a status key (in shape)"), cls="launcher")

    # ------------------------------------- P5b previous release (prod) ----
    port = free_port()
    receipt.begin("P5b previous release in production mode (does it have the operator socket?)", port=port)
    srv = Server(receipt, "P5b-previous-prod", prev_bin, previous_args(port, data_dir, repo, production_flags()), prod, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("previous binary starts in production mode", True, ready)
    lines = srv.journal()
    receipt.journal("P5b start-up journal", lines)
    s, _, body = http("GET", f"{base_url(port)}/v1/clips")
    receipt.check("older prod: without proxy headers 403", 403, s, note=body.strip().decode("utf-8", "replace")[:60])
    s, hdr, body = http("GET", f"{base_url(port)}/v1/clips", public_headers())
    receipt.check("older prod: through proxy headers /v1/clips", 200, s, note=f"ACAO={hdr.get('access-control-allow-origin')}")
    receipt.observe("older release: operator socket file present", os.path.exists(op_path))
    s, recs = op_status(op_path, "/muds")
    receipt.observe("older operator GET /muds", (s, [r.get("slug") for r in (recs or [])] if isinstance(recs, list) else recs))
    receipt.check("older operator socket has no GET /muds (no listing review: F4)", 404, s, cls="previous")
    s, recs = op_status(op_path, "/blocks")
    receipt.observe("older operator GET /blocks", (s, [(r.get("target"), r.get("state", "<no state field>"), sorted(r.keys())) for r in (recs or [])] if isinstance(recs, list) else recs))
    receipt.check("older operator socket has no GET /blocks (no block management: F4)", 404, s, cls="previous")
    s, recs = op_status(op_path, "/blocks?state=lifted")
    receipt.observe("older operator GET /blocks?state=lifted", (s, recs if not isinstance(recs, list) else len(recs)))
    s, recs = op_status(op_path, "/principals")
    receipt.observe("older operator GET /principals", (s, recs))
    receipt.check("older operator socket has no GET /principals (no principal directory: F4)", 404, s, cls="previous")
    s, m = op_status(op_path, "/debug/metrics")
    receipt.observe("older operator /debug/metrics keys", (s, sorted(m.keys()) if isinstance(m, dict) else m))
    lines = srv.stop(receipt)
    receipt.journal("P5b full journal", lines)
    connects_summary(srv)

    # -------------------------------------- P6 previous release controls --
    port = free_port()
    receipt.begin("P6 previous release STARTED THROUGH THE LAUNCHER with -read-only (dev mode): the blocked actor's every path", port=port, binary_sha256=prev_sha)
    sink_pre = sink.count()
    srv = Server(receipt, "P6-previous-launcher-readonly", prev_bin, previous_args(port, data_dir, repo, ["-read-only", "-webhooks-file", webhooks_file]), clean, work, repo, use_strace,
                 via_launcher=(os.path.join(repo, LAUNCHER), data_dir))
    ready = srv.wait_ready(port)
    receipt.check("previous binary starts through the launcher with -read-only", True, ready)
    lines = srv.journal()
    receipt.journal("P6 start-up journal (the launcher's lines, then the hub's)", lines)
    listen = [ln for ln in lines if "listening on" in ln]
    receipt.check("listening line says read-only=true", True, bool(listen) and "read-only=true" in listen[0])
    for needle in ("rollback-launch: binary", "rehearsed older release", "-read-only required and in effect", "complete, intact, taken",
                   "blocks in force 2 — the older release enforces none of them",
                   "quarantine also holds 1 principal-scoped broadcaster block(s)", "rollback-launch: starting "):
        receipt.check("launcher journal line: %s" % needle, True, any(needle in ln for ln in lines), cls="launcher")
    rc, out = run_launcher(receipt, repo, data_dir, prev_bin, previous_args(free_port(), data_dir, repo, ["-read-only"]))
    receipt.check("launcher --check while the hub runs: refused (the running-hub check sees the launched process)", (2, True, True), (rc,) + out_has(out, "is running on", "stop it first"), cls="launcher")
    B = base_url(port)
    devh = {"Origin": B}

    def blocked_actor_matrix(label, headers, use_proxy):
        """Every path a blocked actor could take to publish or announce, against the running older
        release. Each check is class 'launcher': through the launcher these must hold."""
        def chk(name, expect, got, note=""):
            receipt.check("%s: %s" % (label, name), expect, got, cls="launcher", note=note)
        sink_n = sink.count()
        s, _, body = http("GET", f"{B}/v1/clips", headers)
        clips_before = sorted(x.get("clip_id") for x in (jbody(body) or []))
        for handle in ("zax-blocked", "zax-ttl", PRINCIPAL_HANDLE):
            s, ack = ingest(port, None, hello_frames(f"{handle}-probe-{secrets.token_hex(3)}", f"probe-{handle}", handle, "Block probe"), headers)
            chk("batch hello naming %s → 503 read_only" % handle, (503, "read_only"), (s, (ack or {}).get("code")))
            if use_proxy:
                ws = ws_ingest(port, f"https://{PUBLIC_HOST}", hello_frames(f"{handle}-ws", f"ws-{handle}", handle, "Block probe (WS)")["hello"], extra_headers=headers)
            else:
                ws = ws_probe(port, handle, "Block probe (WS)")
            chk("WebSocket handshake for %s → 503 read_only (no upgrade)" % handle, (503, True), (ws["handshake"], "read_only" in (ws.get("body") or "")), note=(ws.get("body") or "")[:80])
            chk("WebSocket: nothing welcomed for %s" % handle, (None, []), (ws["welcome"], ws["replies"]))
        s, _, body = http("POST", f"{B}/v1/device/code", headers, {"mud": "synthetic", "mud_name": "Synthetic MUD", "character": "Pippin", "title": "x", "broadcaster_type": "human", "delay_sec": 0})
        chk("POST /v1/device/code → 503 read_only", (503, "read_only"), (s, (jbody(body) or {}).get("code")))
        s, _, body = http("GET", f"{B}/v1/device/lookup?code=AAAA-AAAA", headers)
        chk("GET /v1/device/lookup → 503 read_only", (503, "read_only"), (s, (jbody(body) or {}).get("code")))
        s, _, body = http("POST", f"{B}/v1/device/approve", headers, {"user_code": "AAAA-AAAA", "broadcaster": "zax-blocked"})
        chk("POST /v1/device/approve (blocked handle) → 503 read_only", (503, "read_only"), (s, (jbody(body) or {}).get("code")))
        s, _, body = http("POST", f"{B}/v1/device/approve", headers, {"user_code": "AAAA-AAAA", "broadcaster": PRINCIPAL_HANDLE})
        chk("POST /v1/device/approve (principal-blocked handle) → 503 read_only", (503, "read_only"), (s, (jbody(body) or {}).get("code")))
        s, _, body = http("POST", f"{B}/v1/device/token", headers, {"device_code": "x"})
        chk("POST /v1/device/token → 503 read_only", (503, "read_only"), (s, (jbody(body) or {}).get("code")))
        s, _, body = http("POST", f"{B}/v1/streams/{clip_pub['clip_id']}/clips", headers, {"title": "x"})
        chk("POST /v1/streams/{id}/clips → 503 read_only (no clip.created possible)", (503, "read_only"), (s, (jbody(body) or {}).get("code")))
        s, _, body = http("POST", f"{B}/v1/muds/verify", headers, {"domain": LOOPBACK})
        chk("POST /v1/muds/verify → 503 read_only (no re-filing of a quarantined listing possible)", (503, "read_only"), (s, (jbody(body) or {}).get("code")))
        s, _, body = http("GET", f"{B}/v1/streams", headers)
        chk("GET /v1/streams → [] (nothing published)", (200, []), (s, jbody(body)))
        s, _, body = http("GET", f"{B}/v1/clips", headers)
        chk("GET /v1/clips unchanged by the matrix (the public clips as before; no clip.created possible)", clips_before, sorted(x.get("clip_id") for x in (jbody(body) or [])))
        time.sleep(0.5)
        chk("webhook sink: no delivery during the matrix", sink_n, sink.count())

    blocked_actor_matrix("older via launcher, -read-only, dev", devh, use_proxy=False)
    # Not a start-up race: the same refusals three more times over three seconds.
    for i in range(3):
        time.sleep(1.0)
        s, ack = anonymous_hello(port, "zax-blocked", devh)
        receipt.check("older via launcher, -read-only, dev: round %d batch hello → 503 read_only" % (i + 2), (503, "read_only"), (s, (ack or {}).get("code")), cls="launcher")
        ws = ws_probe(port, "zax-blocked", "Block probe (WS)")
        receipt.check("older via launcher, -read-only, dev: round %d WebSocket handshake → 503" % (i + 2), 503, ws["handshake"], cls="launcher")
    s, _, body = http("GET", f"{B}/v1/streams")
    receipt.check("older via launcher: /v1/streams still [] after four rounds", (200, []), (s, jbody(body)), cls="launcher")
    receipt.check("older via launcher: sink received nothing for the whole phase", sink_pre, sink.count(), cls="launcher")
    for path in ("/v1/clips", f"/clip/{clip_pub['clip_id']}", "/v1/muds", f"/v1/clips/{clip_pub['clip_id']}.mcast", f"/v1/muds/syn-listed/badge.svg"):
        s, _, _ = http("GET", f"{B}{path}")
        receipt.check(f"older via launcher -read-only: GET {path} still serves", 200, s, cls="previous")
    lines = srv.stop(receipt)
    receipt.journal("P6 full journal", lines)
    receipt.check("journal: no block line (the previous release has no block code) and no announcement", ([], []),
                  ([ln for ln in lines if "blocks:" in ln], [ln for ln in lines if "stream.live" in ln or "clip.created" in ln]), cls="previous")
    connects_summary(srv)

    port = free_port()
    receipt.begin("P6a previous release through the launcher with -read-only in PRODUCTION mode behind the synthetic edge: the same matrix", port=port)
    sink_pre = sink.count()
    srv = Server(receipt, "P6a-previous-launcher-readonly-prod", prev_bin, previous_args(port, data_dir, repo, production_flags() + ["-read-only", "-webhooks-file", webhooks_file]), prod, work, repo, use_strace,
                 via_launcher=(os.path.join(repo, LAUNCHER), data_dir))
    ready = srv.wait_ready(port)
    receipt.check("previous binary starts through the launcher in production mode with -read-only", True, ready)
    receipt.journal("P6a start-up journal", srv.journal())
    B = base_url(port)
    s, _, body = http("GET", f"{B}/v1/clips")
    receipt.check("older prod -read-only: without proxy headers 403", 403, s, cls="previous")
    blocked_actor_matrix("older via launcher, -read-only, production", public_headers(), use_proxy=True)
    s, m = op_status(op_path, "/debug/metrics")
    receipt.check("older prod operator /debug/metrics: read_only true, streams 0", (200, True, 0), (s, (m or {}).get("read_only"), (m or {}).get("streams")), cls="previous")
    s, _, body = http("GET", f"{B}/v1/streams", public_headers())
    receipt.check("older prod via launcher: /v1/streams → [] through the edge", (200, []), (s, jbody(body)), cls="launcher")
    receipt.check("older prod via launcher: sink received nothing for the whole phase", sink_pre, sink.count(), cls="launcher")
    lines = srv.stop(receipt)
    receipt.journal("P6a full journal", lines)
    connects_summary(srv)

    port = free_port()
    receipt.begin("P6b previous release with -clip-saves=false (dev mode)", port=port)
    srv = Server(receipt, "P6b-previous-clipsoff", prev_bin, previous_args(port, data_dir, repo, ["-clip-saves=false"]), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("previous binary starts with -clip-saves=false", True, ready)
    receipt.journal("P6b start-up journal", srv.journal())
    B = base_url(port)
    s, _, body = http("POST", f"{B}/v1/streams/{clip_pub['clip_id']}/clips", {"Origin": B}, {"title": "x"})
    receipt.check("older -clip-saves=false: POST clips → 403 clips_disabled", (403, "clips_disabled"), (s, (jbody(body) or {}).get("code")))
    s, ack = anonymous_hello(port, "zax-blocked")
    receipt.check("older -clip-saves=false by hand: blocked handle → 200 (-clip-saves=false is not a substitute for -read-only: F1)", (200, 3), (s, (ack or {}).get("accepted")), cls="previous")
    s, _, body = http("POST", f"{B}/v1/device/code", {"Origin": B}, {"mud": "synthetic", "title": "x"})
    code = jbody(body) or {}
    s, _, body = http("POST", f"{B}/v1/device/approve", {"Origin": B}, {"user_code": code.get("user_code"), "broadcaster": "zax-blocked"})
    receipt.check("older -clip-saves=false by hand: approving a blocked handle → 200", 200, s, cls="previous", note=str(jbody(body))[:80])
    s, _, body = http("POST", f"{B}/v1/device/code", {"Origin": B}, {"mud": "synthetic", "title": "x"})
    code = jbody(body) or {}
    s, _, body = http("POST", f"{B}/v1/device/approve", {"Origin": B}, {"user_code": code.get("user_code"), "broadcaster": PRINCIPAL_HANDLE})
    receipt.check("older -clip-saves=false by hand: approving the principal-blocked handle → 200 (no principal code)", 200, s, cls="previous", note=str(jbody(body))[:80])
    s, _, _ = http("GET", f"{B}/v1/clips/{clip_pub['clip_id']}.mcast")
    receipt.check("older -clip-saves=false: existing clip still served", 200, s)
    lines = srv.stop(receipt)
    receipt.journal("P6b full journal", lines)
    connects_summary(srv)

    # ---------------------------------------------------- P7 guard restore --
    receipt.begin("P7 rollback guard: restore, verify", data_dir=data_dir)
    rc, out = run_guard(receipt, repo, "restore", data_dir, ["--yes"])
    receipt.check("restore: exit 0", 0, rc)
    receipt.check("restore output: the principal block returns in force and blocks.json is written at version 3",
                  (True, True), ("principal-scoped block(s) returning from quarantine: 1 in force, 0 expired" in out,
                                 "write blocks.json version 3" in out))
    rc, out = run_guard(receipt, repo, "verify", None, ["--from", qdir] if qdir else [])
    if qdir:
        receipt.check("verify after restore: exit 0, intact and marked restored", (0, True, True), (rc, "intact" in out.lower(), "restored" in out.lower()), cls="guard")
    bj = file_json(os.path.join(data_dir, "blocks.json"))
    inforce = {b["target"]: b for b in bj.get("blocks", [])}
    hist = {b["target"]: b for b in bj.get("lifted", [])}
    receipt.check("blocks.json: version 3 again (the principal target is back)", 3, bj.get("version"))
    receipt.check("blocks in force: the principal block and zax-blocked and zax-ttl",
                  sorted([PRINCIPAL_TARGET, "zax-blocked", "zax-ttl"]), sorted(inforce))
    if qdir:
        receipt.check("restore summary records the principal block restored from quarantine",
                      [PRINCIPAL_TARGET], (file_json(os.path.join(qdir, "manifest.json")).get("restore_summary") or {}).get("principal_blocks_restored"), cls="guard")
    receipt.observe("zax-ttl after restore (expires_at back?)", {k: inforce.get("zax-ttl", {}).get(k) for k in ("state", "expires_at", "at")})
    receipt.check("history back: lifted and expired", ["zax-expired", "zax-lifted"], sorted(hist))
    receipt.observe("history records after restore", {k: {f: v.get(f) for f in ("state", "expires_at", "lifted_at", "lifted_by", "purge_at")} for k, v in hist.items()})
    dj = file_json(dpath)
    receipt.check("listings back", ["syn-hidden", "syn-listed", "syn-pending"], sorted(dj["muds"]))
    receipt.observe("lifecycle back on each listing (the hub normalised '' to 'pending' before the guard saw it)", {k: v.get("status", "") for k, v in dj["muds"].items()})
    receipt.check("lifecycle back on each listing", {"syn-listed": "listed", "syn-hidden": "hidden", "syn-pending": ("", "pending")},
                  {k: v.get("status", "") for k, v in dj["muds"].items()},
                  ok=dj["muds"]["syn-listed"].get("status") == "listed" and dj["muds"]["syn-hidden"].get("status") == "hidden" and dj["muds"]["syn-pending"].get("status", "") in ("", "pending"))
    receipt.check("reviewer back on the reviewed listings", {"syn-listed": "rehearsal", "syn-hidden": "rehearsal"}, {k: v.get("reviewed_by") for k, v in dj["muds"].items() if k != "syn-pending"})
    receipt.observe("syn-listed record after restore (older release's record + lifecycle fields)", sorted(dj["muds"]["syn-listed"].keys()))
    receipt.check("clips: public, meanwhile (written by the older release), unlisted and the old unlisted (restored, past its TTL)", sorted([clip_pub["clip_id"], clip_mean["clip_id"], clip_unl["clip_id"], old_unl]), sorted(dj["clips"]))
    receipt.check("unlisted clip records flagged", [True, True], [dj["clips"].get(c, {}).get("unlisted") for c in (clip_unl["clip_id"], old_unl)])
    receipt.check("meanwhile clip is public", False, dj["clips"].get(clip_mean["clip_id"], {}).get("unlisted", False))
    media = sorted(f for f in os.listdir(os.path.join(data_dir, "clips")) if f.endswith(".mcast"))
    receipt.check("clips/: four media files", sorted([f"{clip_pub['clip_id']}.mcast", f"{clip_mean['clip_id']}.mcast", f"{clip_unl['clip_id']}.mcast", f"{old_unl}.mcast"]), media)
    receipt.check("unlisted media back byte-identical (both)", unlisted_media_sha_before, {k: sha256_file(os.path.join(data_dir, k)) for k in unlisted_media_sha_before})
    files_snapshot("P7 data directory after restore")

    # ------------------------------------------ P8 this release (prod) ----
    port = free_port()
    receipt.begin("P8 this release serves the restored copy (production mode, operator socket, sink)", port=port, binary_sha256=cand_sha)
    rc, out = run_launcher(receipt, repo, data_dir, prev_bin, previous_args(port, data_dir, repo, ["-read-only"]))
    receipt.check("launcher refuses the RESTORED copy: exit 2, 'restored already' — the data is this release's again, no older release may start on it",
                  (2, True, True), (rc,) + out_has(out, "restored already", "apply again for a new rollback"), cls="launcher")
    before = tree_manifest(data_dir)
    sink_pre = sink.count()
    srv = Server(receipt, "P8-candidate-prod", cand_bin, candidate_args(port, data_dir, repo, production_flags() + ["-webhooks-file", webhooks_file]), prod, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("candidate starts on the restored copy", True, ready)
    time.sleep(0.5)
    lines = srv.journal()
    receipt.journal("P8 start-up journal", lines)
    receipt.check("quiet restart for blocks: no block sweep line at start", [], [ln for ln in lines if re.match(r"^\S+ \S+ blocks:", ln)])
    eviction_lines = [ln for ln in lines if "clips: retention" in ln]
    receipt.observe("clip retention at start (the restored 40-day-old unlisted clip is past the 30-day TTL)", eviction_lines)
    receipt.check("journal reports the eviction as a count only: no unlisted clip id, no visibility word", True,
                  bool(eviction_lines) and old_unl not in " ".join(eviction_lines) and "unlisted" not in " ".join(eviction_lines).lower(),
                  note="MUDCAST_CLIP_TTL_HOURS unset: default 30 d")
    dj = file_json(os.path.join(data_dir, "directory.json"))
    receipt.check("the old unlisted clip is gone: record, media", (False, False), (old_unl in dj["clips"], os.path.exists(os.path.join(data_dir, "clips", f"{old_unl}.mcast"))))
    receipt.observe("old public clip after the window (evicted by the older release at start, or by this one now)", {"record": old_pub in dj["clips"], "media": os.path.exists(os.path.join(data_dir, "clips", f"{old_pub}.mcast"))})
    receipt.check("sink received nothing on start (this release)", 0, sink.count() - sink_pre)
    sink8 = sink.count()
    after = tree_manifest(data_dir)
    receipt.observe("files rewritten at start", [e["path"] for e in after if e not in before and e.get("sha256")])
    PH = public_headers()
    B = base_url(port)
    s, _, body = http("GET", f"{B}/v1/clips")
    receipt.check("candidate prod: without proxy headers 403", 403, s)
    s, _, body = http("GET", f"{B}/v1/clips", PH)
    clip_ids = sorted(x.get("clip_id") for x in (jbody(body) or []))
    receipt.check("candidate: /v1/clips = public + meanwhile, no unlisted", sorted([clip_pub["clip_id"], clip_mean["clip_id"]]), clip_ids)
    s, _, body = http("GET", f"{B}/clip/{clip_unl['clip_id']}", PH)
    receipt.check("candidate: unlisted clip page by link with the note", (200, True), (s, b"Unlisted clip" in body))
    s, first = mcast_first_line(port, clip_unl["clip_id"], PH)
    receipt.check("candidate: unlisted .mcast header says unlisted", (200, True), (s, '"visibility":"unlisted"' in first))
    s, first = mcast_first_line(port, clip_mean["clip_id"], PH)
    receipt.check("candidate: meanwhile clip's header has no unlisted", (200, False), (s, '"visibility":"unlisted"' in first))
    for path in (f"/v1/clips/{clip_unl['clip_id']}/card.svg", f"/v1/clips/{clip_unl['clip_id']}/card.png", f"/v1/clips/{clip_mean['clip_id']}.mcast", f"/clip/{clip_mean['clip_id']}"):
        s, _, _ = http("GET", f"{B}{path}", PH)
        receipt.check(f"candidate: {path} → 200", 200, s)
    s, slugs = mud_slugs(port, PH)
    receipt.check("candidate: /v1/muds = listed only", (200, ["syn-listed"]), (s, slugs))
    s, _, ref_badge = http("GET", f"{B}/v1/muds/does-not-exist/badge.svg", PH)
    s, ref_hdr, _ = http("GET", f"{B}/m/does-not-exist", PH)
    ref_m = (s, ref_hdr.get("location"))
    receipt.observe("unknown MUD reference (status, location) and badge bytes", {"m": ref_m, "badge_bytes": len(ref_badge)})
    for slug, listed in (("syn-listed", True), ("syn-pending", False), ("syn-hidden", False)):
        s, _, body = http("GET", f"{B}/v1/muds/{slug}/badge.svg", PH)
        receipt.check(f"candidate: badge {slug} {'is a real badge' if listed else 'reads as an unknown MUD (same SVG as unknown)'}", (not listed,), (s == 200 and ref_badge == body,), note=f"status={s} bytes={len(body)}")
        s, hdr, _ = http("GET", f"{B}/m/{slug}", PH)
        receipt.check(f"candidate: /m/{slug} {'is not the unknown answer' if listed else 'reads as an unknown MUD'}", (not listed,), ((s, hdr.get("location")) == ref_m,), note=f"status={s} location={hdr.get('location')}")
    s, _, _ = http("GET", f"{B}/v1/muds/syn-listed/badge.svg", PH)
    receipt.check("candidate: listed badge served", 200, s)
    for want, slugs in (("hidden", ["syn-hidden"]), ("pending", ["syn-pending"]), ("listed", ["syn-listed"])):
        s, recs = op_status(op_path, f"/muds?status={want}")
        receipt.check(f"candidate operator GET /muds?status={want}", (200, slugs), (s, sorted(r["slug"] for r in (recs or []))))
    s, recs = op_status(op_path, "/muds?status=hidden")
    receipt.check("hidden listing keeps its reviewer", "rehearsal", ((recs or [{}])[0]).get("reviewed_by"))
    s, recs = op_status(op_path, "/blocks?state=lifted")
    lifted = [r for r in (recs or []) if r["target"] == "zax-lifted"]
    receipt.check("operator GET /blocks?state=lifted", (200, ["zax-lifted"], RETENTION), (s, sorted(r["target"] for r in (recs or [])), parse_ts((lifted or [{}])[0].get("purge_at")) - parse_ts((lifted or [{}])[0].get("lifted_at"))))
    s, recs = op_status(op_path, "/blocks?state=expired")
    expired = [r for r in (recs or []) if r["target"] == "zax-expired"]
    receipt.check("operator GET /blocks?state=expired (purge_at = expires_at + 90d)", (200, ["zax-expired"], RETENTION),
                  (s, sorted(r["target"] for r in (recs or [])), parse_ts((expired or [{}])[0].get("purge_at")) - parse_ts((expired or [{}])[0].get("expires_at"))))
    s, recs = op_status(op_path, "/blocks")
    receipt.check("operator GET /blocks (in force: legacy + restored principal)",
                  (200, sorted([PRINCIPAL_TARGET, "zax-blocked", "zax-ttl"])), (s, sorted(r["target"] for r in (recs or []))))

    # Re-upgrade enforcement of the restored principal block, through real
    # session-bound pairing in this production process (grants are
    # memory-only, so a fresh sign-in is the genuine post-restore proof).
    s, ids = op_status(op_path, "/principals")
    receipt.check("operator GET /principals after the restart: empty (no grant survives a restart)", (200, []), (s, ids or []))
    PH8 = public_headers()
    opair = pair_with_session(port, PH8, session_cookie(prod["MUDCAST_SESSION_SECRET"], "github", OTHER_PRINCIPAL_SUBJECT, PRINCIPAL_HANDLE),
                              "forged-other-handle", "Other principal rehearsal")
    receipt.step("pairing", "other principal sharing the blocked handle (synthetic session)", code_status=opair["code_status"],
                 approve_status=opair["approve_status"], token_status=opair["token_status"],
                 broadcaster=opair["broadcaster"], visibility=opair["visibility"])
    receipt.check("a different principal with the same handle can still pair after restore (principal-scoped, not handle-scoped)",
                  (200, PRINCIPAL_HANDLE), (opair["approve_status"], opair["broadcaster"]))
    s, ids = op_status(op_path, "/principals")
    receipt.check("operator GET /principals now lists only the other principal",
                  (200, [OTHER_PRINCIPAL_TARGET]), (s, sorted(i.get("block_target") for i in (ids or []))))
    bpair8 = pair_with_session(port, PH8, session_cookie(prod["MUDCAST_SESSION_SECRET"], "github", PRINCIPAL_SUBJECT, PRINCIPAL_HANDLE),
                               "anything", "Principal rehearsal (blocked after restore)")
    receipt.step("pairing", "blocked principal re-approval after restore", code_status=bpair8["code_status"], approve_status=bpair8["approve_status"])
    receipt.check("the restored principal block is enforced after re-upgrade: approval refused 403 blocked",
                  (403, "blocked"), (bpair8["approve_status"], (bpair8["approve"] or {}).get("code")))
    btext8 = json.dumps(bpair8["approve"] or {})
    receipt.check("post-restore blocked error leaks neither subject, target nor note", (False, False, False),
                  (PRINCIPAL_SUBJECT in btext8, "principal:" in btext8, "synthetic-principal-block-note" in btext8))
    ttl = [r for r in (recs or []) if r["target"] == "zax-ttl"]
    receipt.observe("zax-ttl in force after restore", {k: (ttl or [{}])[0].get(k) for k in ("state", "expires_at", "purge_at")})
    s, m = op_status(op_path, "/debug/metrics")
    receipt.observe("operator /debug/metrics (clips.files counts every file under clips/, PNG caches included)", {k: (m or {}).get(k) for k in ("clips", "blocks_retained", "read_only", "clip_saves")})
    receipt.check("operator /debug/metrics blocks_retained = 2 and clips.files >= 3", (True, True),
                  ((m or {}).get("blocks_retained") == 2, ((m or {}).get("clips") or {}).get("files", 0) >= 3))
    time.sleep(0.3)
    receipt.check("sink received nothing during P8 reads", sink8, sink.count())
    lines = srv.stop(receipt)
    receipt.journal("P8 full journal", lines)
    connects_summary(srv)

    # ------------------------------------------- P9 this release (dev) ----
    port = free_port()
    receipt.begin("P9 this release serves the restored copy (dev mode): blocks at ingest and approval, unlisted live suppression", port=port)
    sink_pre = sink.count()
    srv = Server(receipt, "P9-candidate-dev", cand_bin, candidate_args(port, data_dir, repo, ["-webhooks-file", webhooks_file]), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("candidate starts (dev mode) on the copy", True, ready)
    lines = srv.journal()
    receipt.journal("P9 start-up journal", lines)
    receipt.check("quiet restart: no sweep line", [], [ln for ln in lines if re.match(r"^\S+ \S+ (blocks|clips):", ln)])
    sink9 = sink.count()
    receipt.check("sink received nothing on start (this release, dev)", 0, sink9 - sink_pre)
    for handle, want in (("zax-blocked", 403), ("zax-ttl", 403), ("zax-lifted", 200), ("zax-expired", 200)):
        s, ack = anonymous_hello(port, handle)
        receipt.check(f"candidate: batch hello naming {handle} → {want}", (want, "blocked" if want == 403 else 3), (s, (ack or {}).get("code") if want == 403 else (ack or {}).get("accepted")))
    s, ack = anonymous_hello(port, PRINCIPAL_HANDLE)
    receipt.check("candidate dev: anonymous hello naming the principal-blocked handle → 200 (no bound principal in dev; the principal block is not a handle block)",
                  (200, 3), (s, (ack or {}).get("accepted")))
    time.sleep(0.6)
    deliveries = sink.since(sink9)
    receipt.observe("sink deliveries for the two public probe streams (positive control for the sink)", [((d.get("body") or {}).get("type") or (d.get("body") or {}).get("event") or (d.get("body") or {}).get("stream_id")) for d in deliveries])
    B = base_url(port)
    for handle, want in (("zax-blocked", 403), ("zax-ttl", 403), ("zax-lifted", 200), (PRINCIPAL_HANDLE, 200)):
        s, _, body = http("POST", f"{B}/v1/device/code", {"Origin": B}, {"mud": "synthetic", "title": "x"})
        code = jbody(body) or {}
        s, _, body = http("POST", f"{B}/v1/device/approve", {"Origin": B}, {"user_code": code.get("user_code"), "broadcaster": handle})
        receipt.check(f"candidate: approving {handle} → {want}", (want, "blocked" if want == 403 else True), (s, (jbody(body) or {}).get("code") or (jbody(body) or {}).get("ok")))
    sink_before = sink.count()
    unl2 = pair(port, "zax3", "unlisted", {"Origin": B}, "Quiet practice 2")
    receipt.check("candidate: unlisted pairing ok (80-bit id)", (True,), (bool(re.fullmatch(r"zax3-pippin-[0-9a-f]{20}", unl2["stream_id"] or "")),))
    s, ack = ingest(port, unl2["token"]["access_token"], hello_frames(unl2["stream_id"], "sess-unl2", "zax3", "Quiet practice 2"))
    receipt.check("candidate: unlisted batch accepted", 3, (ack or {}).get("accepted"))
    time.sleep(0.8)
    s, _, body = http("GET", f"{B}/v1/streams")
    receipt.check("candidate: unlisted stream absent from /v1/streams", False, unl2["stream_id"] in [x.get("stream_id") for x in (jbody(body) or [])])
    s, _, body = http("GET", f"{B}/v1/streams/{unl2['stream_id']}")
    receipt.check("candidate: by id it is served as unlisted", (200, "unlisted"), (s, (jbody(body) or {}).get("visibility")))
    for path in ("/live/zax3", "/@zax3"):
        s, hdr, _ = http("GET", f"{B}{path}")
        receipt.check(f"candidate: {path} → 302 to / (never the unlisted stream)", (302, "/"), (s, hdr.get("location")))
    receipt.check("candidate: sink unchanged after the unlisted stream went live", sink_before, sink.count())
    s, clip_unl2 = save_clip(port, unl2["stream_id"], "Quiet clip 2")
    receipt.check("candidate: second unlisted clip saved", (201, "unlisted"), (s, (clip_unl2 or {}).get("visibility")))
    s, _, body = http("GET", f"{B}/v1/clips")
    receipt.check("candidate: /v1/clips still without unlisted clips", sorted([clip_pub["clip_id"], clip_mean["clip_id"]]), sorted(x.get("clip_id") for x in (jbody(body) or [])))
    s, _, body = http("GET", f"{B}/v1/muds/does-not-exist/badge.svg")
    receipt.observe("candidate dev: badge for unknown (no proxy headers needed in dev)", s)
    lines = srv.stop(receipt)
    receipt.journal("P9 full journal", lines)
    connects_summary(srv)

    # --------------------------------- P10 this release public controls --
    port = free_port()
    receipt.begin("P10 this release with -read-only -clip-saves=false (dev mode)", port=port)
    srv = Server(receipt, "P10-candidate-readonly", cand_bin, candidate_args(port, data_dir, repo, ["-read-only", "-clip-saves=false"]), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("candidate starts with -read-only -clip-saves=false", True, ready)
    lines = srv.journal()
    receipt.journal("P10 start-up journal", lines)
    B = base_url(port)
    s, _, body = http("POST", f"{B}/v1/device/code", {"Origin": B}, {"mud": "synthetic", "title": "x"})
    receipt.check("candidate -read-only: POST /v1/device/code → 503", 503, s, note=str((jbody(body) or {}).get("code")))
    s, ack = anonymous_hello(port, "zax-blocked")
    receipt.observe("candidate -read-only: batch hello naming a blocked handle (hold wins over the block?)", (s, (ack or {}).get("code")))
    s, _, body = http("POST", f"{B}/v1/streams/{unl2['stream_id']}/clips", {"Origin": B}, {"title": "x"})
    receipt.check("candidate -read-only: POST clips → 503 (hold wins over the clip gate)", (503,), (s,), note=str((jbody(body) or {}).get("code")))
    s, _, _ = http("POST", f"{B}/v1/muds/verify", {"Origin": B}, {"domain": LOOPBACK})
    receipt.check("candidate -read-only: POST /v1/muds/verify → 503", 503, s)
    s, _, _ = http("POST", f"{B}/v1/device/approve", {"Origin": B}, {"user_code": "AAAA-AAAA", "broadcaster": "zax"})
    receipt.check("candidate -read-only: POST /v1/device/approve → 503", 503, s)
    for path in ("/v1/clips", f"/clip/{clip_pub['clip_id']}", f"/clip/{clip_unl['clip_id']}", "/v1/muds", f"/v1/clips/{clip_unl['clip_id']}.mcast", f"/v1/clips/{clip_unl2['clip_id']}.mcast"):
        s, _, _ = http("GET", f"{B}{path}")
        receipt.check(f"candidate -read-only: GET {path} still serves", 200, s)
    s, _, _ = unix("GET", op_path, "/muds")
    receipt.observe("candidate -read-only dev mode: operator socket not served (stale file from P8)", s)
    lines = srv.stop(receipt)
    receipt.journal("P10 full journal", lines)
    connects_summary(srv)

    port = free_port()
    receipt.begin("P10b this release with -clip-saves=false only (dev mode)", port=port)
    srv = Server(receipt, "P10b-candidate-clipsoff", cand_bin, candidate_args(port, data_dir, repo, ["-clip-saves=false"]), clean, work, repo, use_strace)
    ready = srv.wait_ready(port)
    receipt.check("candidate starts with -clip-saves=false", True, ready)
    receipt.journal("P10b start-up journal", srv.journal())
    B = base_url(port)
    s, _, body = http("POST", f"{B}/v1/streams/{unl2['stream_id']}/clips", {"Origin": B}, {"title": "x"})
    receipt.check("candidate -clip-saves=false: POST clips → 403 clips_disabled", (403, "clips_disabled"), (s, (jbody(body) or {}).get("code")))
    s, ack = anonymous_hello(port, "zax-blocked")
    receipt.check("candidate -clip-saves=false: blocked handle still 403", (403, "blocked"), (s, (ack or {}).get("code")))
    s, _, _ = http("GET", f"{B}/v1/clips/{clip_unl['clip_id']}.mcast")
    receipt.check("candidate -clip-saves=false: existing clip still served", 200, s)
    lines = srv.stop(receipt)
    receipt.journal("P10b full journal", lines)
    connects_summary(srv)

    # ------------------------------------------------------- P11 plan again -
    receipt.begin("P11 plan on the copy (now this release's data)", data_dir=data_dir)
    rc, out = run_guard(receipt, repo, "plan", data_dir)
    receipt.check("plan answers apply needed again (exit 3): correct, this is the new release's data", 3, rc)
    receipt.check("plan names the restored principal block as needing quarantine again",
                  True, PRINCIPAL_TARGET in out and "principal-scoped" in out, cls="guard")
    files_snapshot("P11 final data directory")

    # ------------------------------------------------------------ P12 end --
    receipt.begin("P12 cleanup")
    sink.stop()
    receipt.observe("total sink deliveries", len(sink.records))
    prod.clear()
    receipt_path = os.path.join(work, "receipt.json")
    if args.keep:
        receipt.data["finished"] = now_iso()
        with open(receipt_path, "w") as fh:
            json.dump(receipt.data, fh, indent=1)
        receipt.observe("receipt written", receipt_path)
        receipt.observe("work directory kept (delete it yourself: it holds binaries and the quarantine)", work)
    else:
        shutil.rmtree(work, ignore_errors=True)
        receipt.check("work directory removed", False, os.path.exists(work))
    receipt.data["finished"] = now_iso()
    md = markdown(receipt.data)
    print("\n" + md)
    if args.receipt_md:
        with open(args.receipt_md, "w") as fh:
            fh.write(md)
    fbc = receipt.data["failed_by_class"]
    blocking = fbc.get("candidate", 0) + fbc.get("guard", 0) + fbc.get("launcher", 0) + fbc.get("seed", 0)
    print(f"\nexit: {'1' if blocking else '0'} — this release/guard/launcher failures: {blocking}; "
          f"previous-release limitations recorded as findings: {fbc.get('previous', 0)}")
    return 1 if blocking else 0


def markdown(data):
    fbc = data.get("failed_by_class", {})
    out = [f"# Rollback rehearsal receipt — {data['started']} → {data.get('finished')}",
           "",
           f"Checks: {data['checks']}; failed: {data['failed']} (this release: {fbc.get('candidate', 0)}, guard: {fbc.get('guard', 0)}, "
           f"launcher: {fbc.get('launcher', 0)}, seed: {fbc.get('seed', 0)}, previous-release limitations when started by hand: {fbc.get('previous', 0)})", ""]
    findings = [(ph["name"], st) for ph in data["phases"] for st in ph["steps"] if st["kind"] == "check" and not st.get("ok")]
    if findings:
        out.append("## Failed checks, by class")
        out.append("")
        for cls in ("candidate", "guard", "launcher", "seed", "previous"):
            rows = [(p, st) for p, st in findings if st.get("cls", "candidate") == cls]
            if not rows:
                continue
            out.append(f"### {cls} ({len(rows)})")
            for p, st in rows:
                out.append(f"- **{p}** — {st['name']}: expect `{json.dumps(st.get('expect'), default=str)[:200]}` got `{json.dumps(st.get('got'), default=str)[:200]}`" + (f" _{st['note']}_" if st.get("note") else ""))
            out.append("")
    out.append("## Steps")
    for ph in data["phases"]:
        out.append(f"### {ph['name']}")
        for st in ph["steps"]:
            if st["kind"] == "check":
                out.append(f"- [{'x' if st.get('ok') else ' '}] {st['name']} — expect `{json.dumps(st.get('expect'), default=str)[:200]}` got `{json.dumps(st.get('got'), default=str)[:200]}`" + (f" _{st['note']}_" if st.get("note") else ""))
            elif st["kind"] == "command":
                out.append(f"- `$ {st['command']}` → exit {st['exit']}")
                for ln in str(st.get("output", "")).splitlines()[:40]:
                    out.append(f"    {ln}")
            elif st["kind"] == "journal":
                for ln in st.get("lines", []):
                    out.append(f"    | {ln}")
            elif st["kind"] == "connects":
                out.append(f"- connect(): {st['total']} calls; families {json.dumps(st['by_family'])}; INET remotes {json.dumps(st['inet_remotes'])}; non-loopback {json.dumps(st['non_loopback_inet'])}")
            elif st["kind"] == "observation":
                out.append(f"- {st['name']}: `{json.dumps(st.get('value'), default=str)[:900]}`")
        out.append("")
    return "\n".join(out)


def abort_cleanup():
    """On a crash: stop every server this run started (strace parent and hub) and remove the work
    directory unless --keep, so no binary, data copy or quarantine is ever left behind."""
    for pids in list(_RUN["processes"]):
        for pid in pids:
            try:
                os.kill(pid, signal.SIGTERM)
            except OSError:
                pass
    time.sleep(0.5)
    for pids in list(_RUN["processes"]):
        for pid in pids:
            try:
                os.kill(pid, signal.SIGKILL)
            except OSError:
                pass
    if _RUN["work"] and not _RUN["keep"]:
        shutil.rmtree(_RUN["work"], ignore_errors=True)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        abort_cleanup()
        print("interrupted: servers stopped, work directory removed", file=sys.stderr)
        sys.exit(130)
    except BaseException:
        abort_cleanup()
        print("rehearsal aborted: servers stopped, work directory removed", file=sys.stderr)
        raise
