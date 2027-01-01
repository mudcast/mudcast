#!/usr/bin/env python3
"""engine-output.py - provenance test for *actual* local engine output.

NO GAMEPLAY. SYNTHETIC AUTH. LOOPBACK ONLY.

For each running local engine (engines/*.json: name, port, banner, encoding):

  engine 127.0.0.1:<port> <- gate <- `mudcast proxy` -> local hub -> watcher

The gate accepts the proxy's upstream dial but does not connect to the engine
until every stream is paired (RFC 8628), live and watched. The engine's real
greeting therefore arrives while the stream is live, and we check that it is
published only after the delay, only on its own stream.

Nothing is ever sent to an engine: the gate discards all proxy->engine bytes.
No login, no commands, no player data.

Game text, tokens, cookies and device codes stay in memory. Child process
output goes to /dev/null. The result file holds names, booleans, counts and
timings only. The hub runs with --require-auth and session-gated approval,
using a throwaway secret and placeholder OAuth client values; no OAuth
provider is contacted.

Run (from the repo root, engines already listening on loopback):

  python3 -I scripts/engine-output.py --engines "engines/*.json" --output results.json

Options: --engines GLOB --mudcast PATH --hub-bin PATH --delay SEC
         --only NAME[,NAME] --output PATH
Exit: 0 all checks passed, 1 a check failed, 2 setup error.
"""

import argparse
import base64
import glob
import hashlib
import hmac
import http.client
import json
import os
import re
import secrets
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
HOST = "127.0.0.1"
MAX_SOURCE = 256 * 1024  # per-engine in-memory cap

TELNET_RE = re.compile(
    rb"\xff\xfa.*?\xff\xf0"          # subnegotiation
    rb"|\xff[\xfb-\xfe]."            # WILL/WONT/DO/DONT
    rb"|\xff[\xf0-\xfa]",            # two-byte commands
    re.S,
)
ANSI_RE = re.compile(
    r"\x1b\][^\x07\x1b]*(\x07|\x1b\\)"  # OSC
    r"|\x1b\[[0-?]*[ -/]*[@-~]"         # CSI
    r"|\x1b[ -/]*[0-~]"                 # other escapes
)


def norm(text: str) -> str:
    """Visible text only, so source bytes and published frames are comparable."""
    text = ANSI_RE.sub("", text)
    return "".join(c for c in text if c == "\n" or c >= " " and not "\x7f" <= c <= "\x9f")


def free_port() -> int:
    with socket.socket() as s:
        s.bind((HOST, 0))
        return s.getsockname()[1]


def wait_for(pred, timeout: float, interval: float = 0.05) -> bool:
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if pred():
            return True
        time.sleep(interval)
    return bool(pred())


def listening(port: int) -> bool:
    """Read /proc instead of connecting: a probe would consume the one-shot gate
    and counts against engines that throttle connections."""
    for table in ("/proc/net/tcp", "/proc/net/tcp6"):
        with open(table) as fh:
            for f in [line.split() for line in fh][1:]:
                if f[3] == "0A" and int(f[1].rsplit(":", 1)[1], 16) == port:
                    return True
    return False


class Gate:
    """One-shot loopback gate. Engine->proxy only; proxy->engine is discarded."""

    def __init__(self, engine_port: int, encoding: str, marker: str):
        self.engine_port = engine_port
        self.encoding = encoding
        self.marker = marker
        self.release = threading.Event()
        self.accepted = threading.Event()
        self.stop = threading.Event()
        self.raw = bytearray()
        self.marker_at = None
        self.upstream_opened_at = None
        self.discarded = 0
        self.engine_closed = False
        self.error = ""
        self.socks = []
        self.srv = socket.socket()
        self.srv.bind((HOST, 0))
        self.srv.listen(1)
        self.port = self.srv.getsockname()[1]
        threading.Thread(target=self._run, daemon=True).start()

    def source(self) -> str:
        data = TELNET_RE.sub(b"", bytes(self.raw))
        return norm(data.decode(self.encoding, errors="replace"))

    def _sink(self, down):
        down.settimeout(0.3)
        while not self.stop.is_set():
            try:
                data = down.recv(4096)
            except socket.timeout:
                continue
            except OSError:
                return
            if not data:
                return
            self.discarded += len(data)

    def _run(self):
        try:
            down, _ = self.srv.accept()
            self.socks.append(down)
            self.accepted.set()
            threading.Thread(target=self._sink, args=(down,), daemon=True).start()
            while not self.release.wait(0.2):
                if self.stop.is_set():
                    return
            self.upstream_opened_at = time.monotonic()
            up = socket.create_connection((HOST, self.engine_port), timeout=5)
            self.socks.append(up)
            up.settimeout(0.3)
            while not self.stop.is_set():
                try:
                    data = up.recv(8192)
                except socket.timeout:
                    continue
                if not data:
                    self.engine_closed = True
                    return
                if len(self.raw) < MAX_SOURCE:
                    self.raw.extend(data)
                    # Stamped before forwarding, so it is never later than hub ingest.
                    if self.marker_at is None and self.marker in self.source():
                        self.marker_at = time.monotonic()
                down.sendall(data)
        except OSError as exc:
            if not self.stop.is_set():
                self.error = type(exc).__name__

    def close(self):
        self.stop.set()
        self.release.set()
        for s in [self.srv, *self.socks]:
            try:
                s.close()
            except OSError:
                pass


class Watcher:
    """Minimal RFC 6455 reader for /v1/watch/{id}. Keeps arrival times."""

    def __init__(self, port: int, stream_id: str):
        self.messages = []  # (arrival, envelope)
        self.closed = False
        self.sock = socket.create_connection((HOST, port), timeout=10)
        key = base64.b64encode(secrets.token_bytes(16)).decode()
        self.sock.sendall(
            (f"GET /v1/watch/{stream_id} HTTP/1.1\r\nHost: {HOST}:{port}\r\n"
             "Upgrade: websocket\r\nConnection: Upgrade\r\n"
             f"Sec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n\r\n").encode())
        self.rf = self.sock.makefile("rb")
        if b" 101" not in self.rf.readline():
            raise ConnectionError("watch upgrade refused")
        while self.rf.readline() not in (b"\r\n", b""):
            pass
        self.sock.settimeout(None)
        self.write_lock = threading.Lock()
        self.done = threading.Event()
        threading.Thread(target=self._read, daemon=True).start()

        threading.Thread(target=self._heartbeat, daemon=True).start()

    def _send(self, opcode, payload):
        mask = secrets.token_bytes(4)
        frame = bytes([0x80 | opcode, 0x80 | len(payload)]) + mask
        with self.write_lock:
            self.sock.sendall(frame + bytes(b ^ mask[i % 4] for i, b in enumerate(payload)))

    def _heartbeat(self):
        # Match @mudcast/core. Control-frame pongs alone do not reset the
        # hub's 60-second JSON read deadline.
        while not self.done.wait(20):
            try:
                self._send(1, b'{"type":"ping"}')
            except OSError:
                return

    def _exact(self, n: int) -> bytes:
        data = self.rf.read(n)
        if len(data) != n:
            raise ConnectionError("eof")
        return data

    def _read(self):
        buf = bytearray()
        try:
            while not self.closed:
                b1, b2 = self._exact(2)
                n = b2 & 0x7F
                if n == 126:
                    n = struct.unpack(">H", self._exact(2))[0]
                elif n == 127:
                    n = struct.unpack(">Q", self._exact(8))[0]
                if n > 4 * MAX_SOURCE:
                    break
                payload = self._exact(n)
                op = b1 & 0x0F
                if op == 0x8:
                    break
                if op == 0x9:  # ping -> masked pong
                    self._send(10, payload)
                    continue
                if op not in (0x0, 0x1):
                    continue
                if op == 0x1:
                    buf.clear()
                buf.extend(payload)
                if b1 & 0x80:
                    self.messages.append((time.monotonic(), json.loads(buf.decode())))
        except (OSError, ValueError, ConnectionError):
            pass
        finally:
            self.done.set()
            self.closed = True

    def snapshot(self):
        for _, m in list(self.messages):
            if m.get("type") == "init":
                return m.get("init") or {}
        return None

    def published(self):
        """(arrival, text) for every snapshot scrollback block and output frame."""
        out = []
        for at, m in list(self.messages):
            if m.get("type") == "init":
                out += [(at, s) for s in (m.get("init") or {}).get("scrollback") or []]
            elif m.get("type") == "frame":
                f = m.get("frame") or {}
                if f.get("code") == "o" and isinstance(f.get("data"), str):
                    out.append((at, f["data"]))
        return out

    def text(self) -> str:
        return norm("".join(t for _, t in self.published()))

    def marker_arrival(self, marker: str):
        acc = ""
        for at, chunk in self.published():
            acc += chunk
            if marker in norm(acc):
                return at
        return None

    def close(self):
        self.done.set()
        self.closed = True
        try:
            self.sock.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        self.sock.close()


class Client:
    """Local MUD client on the proxy. Sends only ## commands (never forwarded)."""

    def __init__(self, port: int):
        self.buf = bytearray()
        self.sock = socket.create_connection((HOST, port), timeout=10)
        self.sock.settimeout(None)
        threading.Thread(target=self._read, daemon=True).start()

    def _read(self):
        try:
            while True:
                data = self.sock.recv(8192)
                if not data:
                    return
                if len(self.buf) < 2 * MAX_SOURCE:
                    self.buf.extend(data)
        except OSError:
            pass

    def command(self, line: str):
        assert line.startswith("##")
        self.sock.sendall(line.encode() + b"\r\n")

    def find(self, pattern: bytes, timeout: float):
        found = []
        wait_for(lambda: found.extend([m] if (m := re.search(pattern, bytes(self.buf))) else []) or found, timeout)
        return found[0] if found else None

    def close(self):
        try:
            self.sock.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        self.sock.close()


def http_json(port: int, method: str, path: str, body=None, headers=None):
    conn = http.client.HTTPConnection(HOST, port, timeout=10)  # ignores proxy env
    try:
        conn.request(method, path, json.dumps(body) if body is not None else None,
                     {"Content-Type": "application/json", **(headers or {})})
        resp = conn.getresponse()
        data = resp.read()
        try:
            return resp.status, json.loads(data)
        except ValueError:
            return resp.status, None
    finally:
        conn.close()


def session_cookie(secret: str, handle: str) -> str:
    """Synthetic session in the hub's signed-cookie format (internal/auth)."""
    b64 = lambda b: base64.urlsafe_b64encode(b).rstrip(b"=").decode()
    now = int(time.time())
    payload = b64(json.dumps({
        "jti": secrets.token_urlsafe(16),
        "u": {"provider": "github", "subject": "synthetic-" + handle,
              "handle": handle, "display_name": handle},
        "iat": now, "exp": now + 600}).encode())
    return "mudcast_session=" + payload + "." + b64(
        hmac.new(secret.encode(), payload.encode(), hashlib.sha256).digest())


def load_specs(pattern: str, only: str):
    specs, names = [], set()
    wanted = {n.strip().lower() for n in only.split(",") if n.strip()}
    for path in sorted(glob.glob(pattern)):
        with open(path, encoding="utf-8") as fh:
            d = json.load(fh)
        name, port = re.sub(r"[^A-Za-z0-9_-]+", "-", str(d.get("name", ""))), d.get("port")
        enc = str(d.get("encoding", "utf8")).lower().replace("-", "")
        marker = norm(str(d.get("banner", "")))
        if not (re.fullmatch(r"[A-Za-z0-9_-]{1,32}", name) and name.lower() not in names
                and isinstance(port, int) and 0 < port < 65536
                and enc in ("utf8", "latin1") and len(marker.strip()) >= 8):
            raise ValueError("invalid engine descriptor: " + os.path.basename(path))
        names.add(name.lower())
        if not wanted or name.lower() in wanted:
            specs.append({"name": name, "port": port, "marker": marker,
                          "encoding": "utf-8" if enc == "utf8" else "latin-1"})
    return specs


def sha256(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for block in iter(lambda: fh.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--engines", required=True, help="Quoted glob of local engine JSON configurations")
    ap.add_argument("--mudcast", default=REPO + "/dist/web/downloads/release/mudcast-linux-x64")
    ap.add_argument("--hub-bin", default=REPO + "/dist/bin/mudcast-server")
    ap.add_argument("--delay", type=int, default=5)
    ap.add_argument("--only", default="", help="comma-separated engine names")
    ap.add_argument("--output", required=True, help="Output JSON path, outside the game directories")
    args = ap.parse_args()
    if args.delay < 3:
        ap.error("--delay must be >= 3")

    checks = []
    lock = threading.Lock()

    def check(name, ok, engine="", **detail):
        with lock:
            checks.append({"check": name, "engine": engine, "ok": bool(ok), **detail})
            extra = " ".join(f"{k}={v}" for k, v in detail.items())
            print(f"{'PASS' if ok else 'FAIL'} {name} {engine} {extra}".rstrip(), flush=True)
        return ok

    def interrupted(*_):
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, interrupted)
    print("NO GAMEPLAY / SYNTHETIC AUTH / LOOPBACK ONLY", flush=True)

    procs, closers, engines = [], [], []
    work = None
    result = {"label": "no gameplay, synthetic auth, loopback only", "delay_sec": args.delay}
    try:
        specs = load_specs(args.engines, args.only)
        result["binaries_sha256"] = {"hub": sha256(args.hub_bin), "cli": sha256(args.mudcast)}
        up = []
        for spec in specs:
            if listening(spec["port"]):
                up.append(spec)
            else:
                check("engine_listening", False, spec["name"])
        if len(up) < 2:
            check("at_least_two_engines", False, count=len(up))
            return 2

        work = tempfile.mkdtemp(prefix="mudcast-wire-")
        for d in ("data", "web", "packages", "home"):
            os.mkdir(os.path.join(work, d))
        # Minimal environment: no inherited credentials, webhooks or proxies.
        env = {"PATH": "/usr/bin:/bin", "HOME": os.path.join(work, "home")}
        secret = secrets.token_hex(32)
        hub_env = dict(env, MUDCAST_SESSION_SECRET=secret,
                       MUDCAST_GITHUB_CLIENT_ID="synthetic-local",
                       MUDCAST_GITHUB_CLIENT_SECRET="synthetic-local")

        def spawn(cmd, environ):
            p = subprocess.Popen(cmd, env=environ, cwd=work, stdin=subprocess.DEVNULL,
                                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            procs.append(p)
            return p

        hub_port = free_port()
        origin = f"http://{HOST}:{hub_port}"
        hub = spawn([args.hub_bin, "-addr", f"{HOST}:{hub_port}", "-require-auth",
                     "-data-dir", work + "/data", "-web-dir", work + "/web",
                     "-packages-dir", work + "/packages", "-mssp-interval", "0",
                     "-max-streams", str(max(12, len(up)))], hub_env)

        def hub_up():
            try:
                return hub.poll() is None and http_json(hub_port, "GET", "/v1/streams")[0] == 200
            except OSError:
                return False

        if not check("hub_up_require_auth", wait_for(hub_up, 10)):
            return 2

        # -- proxies, clients, pairing (upstream still gated) -------------
        for spec in up:
            name = spec["name"]
            gate = Gate(spec["port"], spec["encoding"], spec["marker"])
            closers.append(gate)
            listen = free_port()
            spawn([args.mudcast, "proxy", "--hub", origin, "--listen", f"{HOST}:{listen}",
                   "--delay", str(args.delay), "--encoding", spec["encoding"].replace("latin-1", "latin1"),
                   "--mud", name, f"{HOST}:{gate.port}"], env)

            if not check("proxy_listening", wait_for(lambda: listening(listen), 10), name):
                continue
            client = Client(listen)
            closers.append(client)
            title = "wire-" + name
            client.command("##live " + title)
            m = client.find(rb"Enter code: ([A-Z2-9]{3}-?[A-Z2-9]{3})\b", 15)
            if not check("device_code_issued", m, name):
                continue
            body = {"user_code": m.group(1).decode(), "broadcaster": "x"}
            if not engines:  # once: the hub's approve quota is a burst of 10
                status, _ = http_json(hub_port, "POST", "/v1/device/approve", body, {"Origin": origin})
                check("anonymous_approve_refused", status == 401, name, http=status)
            handle = "synth-" + name.lower()[:20]
            for _ in range(20):
                status, res = http_json(hub_port, "POST", "/v1/device/approve", body,
                                        {"Origin": origin, "Cookie": session_cookie(secret, handle)})
                if status != 429:
                    break
                time.sleep(3.5)
            if not check("synthetic_session_approve", status == 200, name, http=status):
                continue
            if not check("stream_live", client.find(rb"LIVE .* Watch: ", 20), name):
                continue
            w = Watcher(hub_port, res["stream_id"])
            closers.append(w)
            wait_for(lambda: w.snapshot() is not None, 10)
            engines.append({**spec, "gate": gate, "client": client, "watch": w, "id": res["stream_id"]})

        if len(engines) < 2:
            check("at_least_two_streams", False, count=len(engines))
            return 1

        def live_ids():
            status, rows = http_json(hub_port, "GET", "/v1/streams")
            rows = rows if isinstance(rows, list) else (rows or {}).get("streams", [])
            return {r.get("stream_id") for r in rows if r.get("state") == "live"}

        ids = {e["id"] for e in engines}
        # A stream is listed "starting" until its own delay horizon has passed.
        wait_for(lambda: ids <= live_ids(), args.delay + 5, 0.2)
        check("distinct_streams_concurrently_live",
              len(ids) == len(engines) and ids <= live_ids(), count=len(ids))
        for e in engines:
            snap = e["watch"].snapshot()
            check("gated_before_release",
                  e["gate"].accepted.is_set() and e["gate"].upstream_opened_at is None
                  and snap is not None and snap.get("state") in ("starting", "live") and not e["watch"].published(),
                  e["name"])

        # -- release every gate at once: real greetings arrive while live --
        for e in engines:
            e["gate"].release.set()
        released = time.monotonic()

        # Probe each stream with a fresh joiner halfway through its own delay
        # window; engines greet at very different times.
        unprobed = list(engines)
        end = time.monotonic() + 40
        while unprobed and time.monotonic() < end:
            for e in list(unprobed):
                at = e["gate"].marker_at
                if at is None or time.monotonic() - at < args.delay * 0.5:
                    continue
                unprobed.remove(e)
                probe = Watcher(hub_port, e["id"])
                closers.append(probe)
                wait_for(lambda: probe.snapshot() is not None, 3)
                age = time.monotonic() - at
                check("late_joiner_not_ahead_of_delay",
                      age < args.delay and probe.snapshot() is not None and e["marker"] not in probe.text(),
                      e["name"], age_s=round(age, 2))
            time.sleep(0.05)

        for e in engines:
            check("source_marker_from_engine", e["gate"].marker_at, e["name"],
                  bytes=len(e["gate"].raw), gate_error=e["gate"].error or "none", engine_closed=e["gate"].engine_closed)
        got = [e for e in engines if e["gate"].marker_at]
        for e in got:
            marker = e["marker"].encode(e["encoding"])
            check("proxy_passthrough_marker",
                  wait_for(lambda: marker in ANSI_RE.sub("", bytes(e["client"].buf).decode("latin-1"))
                           .encode("latin-1"), 5), e["name"])

        wait_for(lambda: all(e["watch"].marker_arrival(e["marker"]) for e in got), args.delay + 15, 0.1)
        for e in got:
            arrived = e["watch"].marker_arrival(e["marker"])
            elapsed = arrived - e["gate"].marker_at if arrived else None
            check("marker_via_watcher_after_delay",
                  elapsed is not None and elapsed >= args.delay, e["name"],
                  elapsed_s=round(elapsed, 2) if elapsed is not None else None)

        time.sleep(args.delay + 2)  # let any trailing greeting lines publish
        for e in engines:
            source = e["gate"].source()
            lines = [l.strip() for l in e["watch"].text().split("\n") if len(l.strip()) >= 8]
            foreign = sum(1 for l in lines if l not in source)
            check("published_lines_from_own_engine", lines and not foreign, e["name"],
                  lines=len(lines), unmatched=foreign)
            # Markers shared by two codebases are only foreign if absent from own source.
            leaks = [o["name"] for o in engines if o is not e
                     and o["marker"] not in source and o["marker"] in e["watch"].text()]
            check("no_cross_talk", not leaks, e["name"], leaked_from=",".join(leaks) or "none")
            check("nothing_sent_to_engine", e["gate"].discarded == 0, e["name"],
                  discarded_bytes=e["gate"].discarded)
        check("all_streams_still_live", ids <= live_ids(), count=len(ids),
              seconds_after_release=round(time.monotonic() - released, 1))
        for e in engines:
            e["client"].command("##stop")
            check("stopped", e["client"].find(rb"Stream stopped", 10), e["name"])
    except KeyboardInterrupt:
        check("interrupted", False)
    except Exception as exc:  # type and line only: messages could carry content
        check("harness_error", False, type=type(exc).__name__, line=exc.__traceback__.tb_lineno)
    finally:
        for c in closers:
            try:
                c.close()
            except OSError:
                pass
        for p in reversed(procs):
            p.terminate()
        for p in procs:
            try:
                p.wait(timeout=8)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait(timeout=5)
        if work:
            shutil.rmtree(work, ignore_errors=True)
        check("cleanup", all(p.poll() is not None for p in procs) and not (work and os.path.exists(work)))
        failed = sum(not c["ok"] for c in checks)
        result.update(checks=checks, passed=len(checks) - failed, failed=failed)
        with open(args.output, "w", encoding="utf-8") as fh:
            json.dump(result, fh, indent=1)
        print(f"{len(checks) - failed} passed, {failed} failed -> {args.output}", flush=True)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
