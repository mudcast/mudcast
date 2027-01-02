"""First install only. Run the verified, rendered copy from a root-owned path."""
import hashlib
import io
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time

BUNDLE_SHA = "@BUNDLE_SHA@"
ENV_SHA = "@ENV_SHA@"
base = Path("/opt/mudcast")
conf = Path("/etc/mudcast")
binary = Path("/usr/local/bin/mudcast-server")
unit = Path("/etc/systemd/system/mudcast-server.service")
caddy = Path("/etc/caddy/Caddyfile")
service = unit.name


def run(*args, **kw):
    return subprocess.run(args, check=True, timeout=45, **kw)


def fetch(name, digest):
    raw = run("/usr/sbin/runuser", "-u", "deploy", "--", "/bin/cat",
              "/home/deploy/.mc-preview/" + name, stdout=subprocess.PIPE).stdout
    if hashlib.sha256(raw).hexdigest() != digest:
        sys.exit("Staged file mismatch: " + name)
    return raw


def replace_caddy(content):
    fd, path = tempfile.mkstemp(dir=caddy.parent, prefix=".mc-")
    try:
        with os.fdopen(fd, "wb") as stream:
            stream.write(content)
        shutil.chown(path, "root", "caddy")
        os.chmod(path, 0o640)
        os.replace(path, caddy)
    finally:
        Path(path).unlink(missing_ok=True)


def ready():
    for _ in range(20):
        r = subprocess.run(["curl", "-q", "--noproxy", "*", "-s", "--max-time", "2",
                            "-o", "/dev/null", "-w", "%{http_code}", "-H", "Host: mudcast.org",
                            "-H", "X-Forwarded-Proto: https", "-H", "X-Forwarded-For: 127.0.0.1",
                            "http://127.0.0.1:8787/readyz"], stdout=subprocess.PIPE)
        if r.stdout == b"204":
            run("systemctl", "is-active", "--quiet", service)
            return
        time.sleep(0.5)
    raise RuntimeError("MUDcast readiness failed")


def main():
    if os.geteuid() or not sys.flags.isolated or "@" in BUNDLE_SHA:
        sys.exit("Use the verified root copy with python3 -I")
    os.umask(0o077)
    os.chdir("/")
    os.environ["PATH"] = "/usr/sbin:/usr/bin:/sbin:/bin"
    for p in (base, conf, binary, unit, Path("/var/lib/mudcast")):
        if os.path.lexists(p):
            sys.exit("Existing installation detected. Stop: " + str(p))
    if caddy.is_symlink() or not caddy.is_file():
        sys.exit("Expected a regular Caddyfile")
    old = caddy.read_bytes()
    if b"mudcast.org" in old.lower():
        sys.exit("Existing MUDcast Caddy entry detected")
    run("systemctl", "is-active", "--quiet", "caddy")
    data = fetch("release.tar.gz", BUNDLE_SHA)
    env = fetch("oauth.env", ENV_SHA)
    keys = {b"MUDCAST_" + provider + b"_CLIENT_" + suffix
            for provider in (b"GITHUB", b"DISCORD", b"GOOGLE") for suffix in (b"ID", b"SECRET")}
    lines = env.splitlines()
    if len(lines) != 6 or any(not re.fullmatch(rb"[A-Z_]+=[a-zA-Z0-9._~-]{5,512}", x) for x in lines) or {x.split(b"=")[0] for x in lines} != keys:
        sys.exit("Invalid OAuth file")
    with tempfile.TemporaryDirectory(dir="/root", prefix="mc-") as tmp:
        stage = Path(tmp)
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as tar:
            if not all(m.isdir() or m.isfile() for m in tar):
                sys.exit("Only regular files permitted")
            tar.extractall(stage, filter="data")
        candidate = old + b"\n\n" + (stage / "preview.caddy").read_bytes()
        # Validate with the same account and config directory used by Caddy.
        fd, check = tempfile.mkstemp(dir=caddy.parent, prefix=".preview-")
        try:
            with os.fdopen(fd, "wb") as f:
                f.write(candidate)
            shutil.chown(check, "root", "caddy")
            os.chmod(check, 0o640)
            run("/usr/sbin/runuser", "-u", "caddy", "--", "/usr/bin/caddy", "validate",
                "--adapter", "caddyfile", "--config", check)
        finally:
            Path(check).unlink(missing_ok=True)
        backup = Path("/root") / ("Caddyfile.before-mudcast-" + str(time.time_ns()))
        backup.write_bytes(old)
        print("Caddy backup", backup, flush=True)
        changed = False
        try:
            conf.mkdir(mode=0o700)
            (conf / "mudcast.env").write_bytes(env.rstrip() + b"\nMUDCAST_SESSION_SECRET=" +
                secrets.token_hex(32).encode() + b"\nMUDCAST_IDENTITY_SECRET=" +
                secrets.token_hex(32).encode() + b"\nMUDCAST_CLIP_MAX_BYTES=1000000000\n")
            shutil.copytree(stage / "site", base)
            for p in [base, *base.rglob("*")]:
                p.chmod(0o755 if p.is_dir() else 0o644)
            (base / "scripts/preflight-env.sh").chmod(0o755)
            shutil.copyfile(stage / "mudcast-server", binary)
            binary.chmod(0o755)
            shutil.copyfile(stage / unit.name, unit)
            unit.chmod(0o644)
            run("systemctl", "daemon-reload")
            run("systemctl", "start", service)
            ready()
            if caddy.read_bytes() != old:
                raise RuntimeError("Caddyfile changed during install")
            replace_caddy(candidate)
            changed = True
            run("systemctl", "reload", "caddy")
            run("systemctl", "is-active", "--quiet", "caddy", service)
            run("systemctl", "enable", service)
        except BaseException:
            if changed and caddy.read_bytes() == candidate:
                replace_caddy(old)
                subprocess.run(["systemctl", "reload", "caddy"])
            subprocess.run(["systemctl", "disable", "--now", service])
            print("Install stopped. MUDcast files retained for diagnosis.")
            raise
    run("/usr/sbin/runuser", "-u", "deploy", "--", "/bin/rm", "-f",
        "/home/deploy/.mc-preview/oauth.env", "/home/deploy/.mc-preview/release.tar.gz")
    print("MUDcast private preview installed. Check TLS and sign-in next.")


if __name__ == "__main__":
    main()
