#!/usr/bin/env python3
"""Estimated monthly eth0 bandwidth tracker (stdlib only, Linux).

Run from cron every 5 minutes: it samples /sys/class/net/eth0 counters,
accumulates reset-safe RX+TX deltas by UTC date, and alerts locally (plus
optionally to Discord or ntfy over https) at 50/75/90/95% of 4096 GB.
State/config/logs live privately under ~/.local/state/mudcast-bandwidth.
See README.md. Secrets are only ever read from the private config file or
typed hidden at `setup`; they are never accepted as CLI arguments and
never written to logs or status output.
"""

from __future__ import annotations

import argparse
import fcntl
import getpass
import json
import os
import sys
import tempfile
import uuid
from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
from pathlib import Path
from urllib.parse import urlparse
from urllib.request import Request, build_opener, HTTPRedirectHandler

GB = 1_000_000_000  # decimal gigabyte
QUOTA_BYTES = 4096 * GB
THRESHOLDS = (50, 75, 90, 95)
REARM_MARGIN = 2.0  # percentage points below a threshold before it can refire
RESET_DAY = 9
SPIKE_BYTES = 10 * GB  # in a single sample interval
SPIKE_COOLDOWN = timedelta(hours=1)
MAX_RETRY_DELAY = timedelta(hours=1)

STATE_DIR = Path.home() / ".local" / "state" / "mudcast-bandwidth"
COUNTER_DIR = Path("/sys/class/net/eth0/statistics")
STATE_NAME = "state.json"
CONFIG_NAME = "config.json"
LOG_NAME = "alerts.log"
LOCK_NAME = "bandwidth.lock"


class AlreadyRunning(RuntimeError):
    pass


class UserError(RuntimeError):
    pass


def utcnow() -> datetime:
    return datetime.now(timezone.utc)


def as_utc(dt: datetime) -> datetime:
    if dt.tzinfo is None:
        return dt.replace(tzinfo=timezone.utc)
    return dt.astimezone(timezone.utc)


def fmt_ts(dt: datetime) -> str:
    return as_utc(dt).isoformat().replace("+00:00", "Z")


def parse_ts(value):
    if not value:
        return None
    try:
        return as_utc(datetime.fromisoformat(str(value).replace("Z", "+00:00")))
    except ValueError:
        return None


def default_state() -> dict:
    return {
        "version": 1,
        "last_rx": None,
        "last_tx": None,
        "last_at": None,
        "seed_bytes": 0,
        "seed_at": None,
        "days": {},
        "fired": {str(t): False for t in THRESHOLDS},
        "pending": [],
        "last_spike_at": None,
    }


def ensure_private_dir(path: Path) -> Path:
    path.mkdir(parents=True, exist_ok=True)
    os.chmod(path, 0o700)
    return path


def atomic_write_json(path: Path, obj) -> None:
    """Write JSON via a same-directory temp file + os.replace (0600, fsynced)."""
    fd, tmp = tempfile.mkstemp(dir=str(path.parent), prefix=".tmp-", suffix=".json")
    try:
        os.fchmod(fd, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            json.dump(obj, fh, indent=2, sort_keys=True)
            fh.write("\n")
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp, path)
        os.chmod(path, 0o600)
        dir_fd = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(dir_fd)
        finally:
            os.close(dir_fd)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


@contextmanager
def acquire_lock(state_dir: Path):
    """Exclusive non-blocking flock; raises AlreadyRunning if held."""
    ensure_private_dir(state_dir)
    lock_path = state_dir / LOCK_NAME
    fd = os.open(lock_path, os.O_CREAT | os.O_RDWR, 0o600)
    try:
        os.fchmod(fd, 0o600)
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as exc:
            raise AlreadyRunning("another bandwidth run is in progress") from exc
        yield lock_path
    finally:
        try:
            fcntl.flock(fd, fcntl.LOCK_UN)
        finally:
            os.close(fd)


def load_state(state_dir: Path) -> dict:
    path = state_dir / STATE_NAME
    if not path.exists():
        return default_state()
    try:
        raw = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as exc:
        raise UserError(f"state file is corrupt or unreadable: {path.name}") from exc
    if not isinstance(raw, dict):
        raise UserError(f"state file is corrupt or unreadable: {path.name}")
    state = default_state()
    state.update(raw)
    for key, fallback in default_state().items():
        state.setdefault(key, fallback)
    if not isinstance(state["days"], dict) or not isinstance(state["pending"], list):
        raise UserError(f"state file is corrupt or unreadable: {path.name}")
    if not isinstance(state["fired"], dict):
        state["fired"] = {str(t): False for t in THRESHOLDS}
    for thr in THRESHOLDS:
        state["fired"].setdefault(str(thr), False)
    return state


def validate_remote(kind: str, url: str) -> str:
    """Validate a remote-alert URL. Messages never include the URL itself."""
    url = (url or "").strip()
    if not url or any(c.isspace() for c in url):
        raise UserError("URL must be a single https URL without spaces")
    parsed = urlparse(url)
    if parsed.scheme != "https" or not parsed.hostname or parsed.username or parsed.password:
        raise UserError("URL must be https without embedded credentials")
    if kind == "discord":
        if parsed.hostname not in ("discord.com", "discordapp.com") or not parsed.path.startswith(
            "/api/webhooks/"
        ):
            raise UserError("Discord URL must be an https://discord.com/api/webhooks/... URL")
    elif kind == "ntfy":
        if not [seg for seg in parsed.path.split("/") if seg]:
            raise UserError("ntfy URL must be https://<host>/<topic>")
    else:
        raise UserError("unknown remote alert kind")
    return url.rstrip("/")


def load_config(state_dir: Path):
    """Return {'kind','url'} or None (missing/invalid config = local only)."""
    path = state_dir / CONFIG_NAME
    if not path.exists():
        return None
    try:
        raw = json.loads(path.read_text(encoding="utf-8"))
        kind = raw["kind"]
        url = validate_remote(kind, raw["url"])
    except Exception:
        return None
    return {"kind": kind, "url": url}


def read_counters(counter_dir: Path):
    try:
        rx = int((counter_dir / "rx_bytes").read_text(encoding="utf-8").strip())
        tx = int((counter_dir / "tx_bytes").read_text(encoding="utf-8").strip())
    except (OSError, ValueError) as exc:
        raise UserError(f"cannot read eth0 counters under {counter_dir}") from exc
    if rx < 0 or tx < 0:
        raise UserError(f"cannot read eth0 counters under {counter_dir}")
    return rx, tx


def window_start(now: datetime):
    today = as_utc(now).date()
    if today.day < RESET_DAY:
        today = today.replace(day=1) - timedelta(days=1)
    return today.replace(day=RESET_DAY)


def seed_active(state: dict, now: datetime) -> bool:
    seed_at = parse_ts(state.get("seed_at"))
    return bool(seed_at and int(state.get("seed_bytes") or 0) > 0 and as_utc(seed_at).date() >= window_start(now))


def prune(state: dict, now: datetime) -> dict:
    """Discard counters from the previous estimated billing cycle."""
    cutoff = window_start(now).isoformat()
    days = {}
    for day, value in state.get("days", {}).items():
        try:
            amount = int(value)
        except (TypeError, ValueError):
            continue
        if day >= cutoff and amount > 0:
            days[str(day)] = amount
    state["days"] = days
    if parse_ts(state.get("seed_at")) is None or not seed_active(state, now):
        if state.get("seed_at") and not seed_active(state, now):
            state["seed_bytes"] = 0
            state["seed_at"] = None
    return state


def total_bytes(state: dict, now: datetime) -> int:
    cutoff = window_start(now).isoformat()
    total = sum(int(v) for d, v in state.get("days", {}).items() if d >= cutoff)
    if seed_active(state, now):
        total += int(state["seed_bytes"])
    return total


def counter_delta(current: int, last) -> int:
    """Bytes since last sample; a decrease means counters reset, so count current."""
    if last is None:
        return 0
    return current - int(last) if current >= int(last) else current


def make_alert(kind, now, message, percent=None, total=0, delta=0) -> dict:
    return {
        "id": uuid.uuid4().hex,
        "kind": kind,
        "percent": percent,
        "message": message,
        "total_bytes": int(total),
        "delta_bytes": int(delta),
        "created_at": fmt_ts(now),
        "attempts": 0,
        "next_retry_at": fmt_ts(now),
    }


def evaluate(state: dict, now: datetime, delta: int, total: int):
    """Fire crossed thresholds (deduped, rearmed below margin) and spaced spikes."""
    now = as_utc(now)
    pct = (total / QUOTA_BYTES * 100) if QUOTA_BYTES else 0.0
    total_gb = total / GB
    alerts = []
    for thr in THRESHOLDS:
        key = str(thr)
        if pct >= thr and not state["fired"].get(key):
            state["fired"][key] = True
            alerts.append(
                make_alert(
                    "threshold",
                    now,
                    f"Dark Pawns + MUDcast VPS bandwidth alert: {pct:.1f}% of 4096 GB estimated since {window_start(now)} UTC "
                    f"({total_gb:.2f} GB). Threshold {thr}% crossed.",
                    percent=thr,
                    total=total,
                    delta=delta,
                )
            )
        elif pct < thr - REARM_MARGIN:
            state["fired"][key] = False
    last_spike = parse_ts(state.get("last_spike_at"))
    if delta >= SPIKE_BYTES and (last_spike is None or now - last_spike >= SPIKE_COOLDOWN):
        state["last_spike_at"] = fmt_ts(now)
        alerts.append(
            make_alert(
                "spike",
                now,
                f"Dark Pawns + MUDcast VPS bandwidth spike: {delta / GB:.2f} GB in one sample interval. "
                f"Estimated cycle total {total_gb:.2f} GB ({pct:.1f}%).",
                percent=None,
                total=total,
                delta=delta,
            )
        )
    return alerts, pct


def queue_pending(state: dict, alerts) -> list:
    queued = []
    seen = {(a.get("kind"), a.get("percent")) for a in state.get("pending", [])}
    for alert in alerts:
        key = (alert.get("kind"), alert.get("percent"))
        if key in seen:
            continue
        seen.add(key)
        state["pending"].append(alert)
        queued.append(alert)
    return queued


def append_alert_log(state_dir: Path, alert: dict) -> None:
    path = state_dir / LOG_NAME
    fd = os.open(path, os.O_CREAT | os.O_APPEND | os.O_WRONLY, 0o600)
    try:
        os.fchmod(fd, 0o600)
        os.write(fd, f"{alert['created_at']} {alert['message']}\n".encode("utf-8"))
    finally:
        os.close(fd)


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def send_alert(alert: dict, config, opener=None, timeout: float = 10.0) -> bool:
    """POST one alert to Discord/ntfy. Returns True on 2xx; never logs the URL."""
    if not config:
        return False
    message = str(alert.get("message", ""))
    if config.get("kind") == "discord":
        body = json.dumps({"content": message}).encode("utf-8")
        headers = {"Content-Type": "application/json", "User-Agent": "mudcast-bandwidth/1.0"}
    else:  # ntfy: plain-text body with Title/Priority headers
        body = message.encode("utf-8")
        headers = {"Title": "Bandwidth alert", "Priority": "high", "User-Agent": "mudcast-bandwidth/1.0"}
    request = Request(config["url"], data=body, headers=headers, method="POST")
    open_fn = opener.open if opener is not None else build_opener(NoRedirect).open
    try:
        with open_fn(request, timeout=timeout) as response:
            status = getattr(response, "status", 200)
            return 200 <= int(status) < 300
    except Exception:
        return False


def retry_delay(attempts: int) -> timedelta:
    return min(MAX_RETRY_DELAY, timedelta(seconds=60 * (2 ** min(8, max(0, attempts - 1)))))


def attempt_deliveries(state: dict, config, now: datetime, sender) -> dict:
    """Try due pending alerts; failures persist with exponential backoff."""
    now = as_utc(now)
    stats = {"delivered": 0, "failed": 0}
    if config is None:
        state["pending"] = []  # local log already records every alert
        return stats
    remaining = []
    for alert in sorted(state.get("pending", []), key=lambda a: a.get("created_at", "")):
        due = parse_ts(alert.get("next_retry_at")) or now
        if due > now:
            remaining.append(alert)
            continue
        try:
            ok = bool(sender(alert, config))
        except Exception:
            ok = False
        if ok:
            stats["delivered"] += 1
        else:
            alert["attempts"] = int(alert.get("attempts", 0)) + 1
            alert["next_retry_at"] = fmt_ts(now + retry_delay(alert["attempts"]))
            stats["failed"] += 1
            remaining.append(alert)
    state["pending"] = remaining
    return stats


def do_sample(state_dir: Path, counter_dir: Path, now=None, sender=None) -> dict:
    """Sample counters once, persist atomically, log/deliver/retry alerts."""
    now = as_utc(now or utcnow())
    sender = sender or send_alert
    with acquire_lock(state_dir):
        state = prune(load_state(state_dir), now)
        rx, tx = read_counters(counter_dir)
        delta = 0
        if state.get("last_rx") is None and state.get("last_tx") is None:
            # First ever sample: conservatively seed all current boot bytes.
            state["seed_bytes"] = rx + tx
            state["seed_at"] = fmt_ts(now)
        else:
            delta = counter_delta(rx, state.get("last_rx")) + counter_delta(tx, state.get("last_tx"))
            if delta:
                day = now.date().isoformat()
                state["days"][day] = int(state["days"].get(day, 0)) + delta
        state["last_rx"], state["last_tx"], state["last_at"] = rx, tx, fmt_ts(now)
        prune(state, now)
        total = total_bytes(state, now)
        alerts, pct = evaluate(state, now, delta, total)
        queued = queue_pending(state, alerts)
        atomic_write_json(state_dir / STATE_NAME, state)
        for alert in queued:
            append_alert_log(state_dir, alert)
        stats = attempt_deliveries(state, load_config(state_dir), now, sender)
        atomic_write_json(state_dir / STATE_NAME, state)
        return {
            "delta_bytes": delta,
            "total_bytes": total,
            "percent": pct,
            "alerts": queued,
            "delivered": stats["delivered"],
            "failed": stats["failed"],
            "pending": len(state["pending"]),
        }


def get_status(state_dir: Path, now=None) -> dict:
    now = as_utc(now or utcnow())
    with acquire_lock(state_dir):
        state = prune(load_state(state_dir), now)
        config = load_config(state_dir)
        total = total_bytes(state, now)
        return {
            "total_bytes": total,
            "percent": total / QUOTA_BYTES * 100 if QUOTA_BYTES else 0.0,
            "seed_bytes": int(state["seed_bytes"]) if seed_active(state, now) else 0,
            "seed_at": state.get("seed_at") if seed_active(state, now) else None,
            "days": dict(state["days"]),
            "window_start": window_start(now).isoformat(),
            "window_end": now.date().isoformat(),
            "last_rx": state.get("last_rx"),
            "last_tx": state.get("last_tx"),
            "last_at": state.get("last_at"),
            "fired": {int(k): bool(v) for k, v in state["fired"].items()},
            "pending": len(state.get("pending", [])),
            "remote": config["kind"] if config else "none",
            "last_spike_at": state.get("last_spike_at"),
        }


def render_status(info: dict) -> str:
    lines = [
        f"total: {info['total_bytes'] / GB:.2f} GB / 4096 GB ({info['percent']:.1f}%)",
        f"window: {info['window_start']} to {info['window_end']} (estimated, resets on day {RESET_DAY} UTC)",
        f"seed: {info['seed_bytes'] / GB:.2f} GB at {info['seed_at'] or 'none'}",
        f"last sample: {info['last_at'] or 'none'}",
        f"last counters: rx={info['last_rx']} tx={info['last_tx']}",
    ]
    for thr in THRESHOLDS:
        lines.append(f"threshold {thr}%: {'fired' if info['fired'].get(thr) else 'armed'}")
    lines.append(f"pending alerts: {info['pending']}")
    lines.append(f"remote: {info['remote']}")
    lines.append(f"last spike: {info['last_spike_at'] or 'none'}")
    return "\n".join(lines)


def do_setup(state_dir: Path, input_fn=input, getpass_fn=getpass.getpass) -> str:
    """Interactively store a Discord/ntfy URL from hidden (getpass) entry."""
    with acquire_lock(state_dir):
        print("Remote alerts: 1=Discord webhook, 2=ntfy topic URL, 0=none")
        for _ in range(3):
            choice = input_fn("Select [0-2]: ").strip()
            if choice == "0":
                try:
                    (state_dir / CONFIG_NAME).unlink()
                except FileNotFoundError:
                    pass
                print("remote alerts: none")
                return "none"
            kinds = {"1": ("discord", "Discord webhook URL: "), "2": ("ntfy", "ntfy URL: ")}
            if choice not in kinds:
                print("Choose 0, 1, or 2.")
                continue
            kind, label = kinds[choice]
            first = getpass_fn(label)
            second = getpass_fn("Confirm URL: ")
            if first != second:
                print("URLs do not match; try again.")
                continue
            try:
                url = validate_remote(kind, first)
            except UserError as exc:
                print(str(exc))
                continue
            atomic_write_json(state_dir / CONFIG_NAME, {"kind": kind, "url": url})
            print(f"remote alerts: {kind} configured")
            return kind
    raise UserError("setup cancelled after 3 attempts")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="bandwidth.py",
        description="Estimated monthly eth0 bandwidth tracker (default: sample).",
    )
    parser.add_argument("--state-dir", type=Path, default=None,
                        help="state directory override (env BANDWIDTH_STATE_DIR; "
                        "default ~/.local/state/mudcast-bandwidth)")
    parser.add_argument("--counter-dir", type=Path, default=None,
                        help="counter directory override (env BANDWIDTH_COUNTER_DIR; "
                        "default /sys/class/net/eth0/statistics)")
    sub = parser.add_subparsers(dest="command")
    sub.add_parser("sample", help="sample counters once (default with no command)")
    sub.add_parser("status", help="print estimated cycle total and alert state (never prints secrets)")
    sub.add_parser("setup", help="interactively configure Discord/ntfy via hidden entry")
    return parser


def main(argv=None) -> int:
    args = build_parser().parse_args(argv)
    state_dir = args.state_dir or (Path(os.environ["BANDWIDTH_STATE_DIR"]) if os.environ.get("BANDWIDTH_STATE_DIR") else STATE_DIR)
    counter_dir = args.counter_dir or (Path(os.environ["BANDWIDTH_COUNTER_DIR"]) if os.environ.get("BANDWIDTH_COUNTER_DIR") else COUNTER_DIR)
    try:
        if args.command == "status":
            print(render_status(get_status(state_dir)))
        elif args.command == "setup":
            if not sys.stdin.isatty():
                raise UserError("Use an interactive terminal for setup")
            kind = do_setup(state_dir)
            if kind != "none":
                if not send_alert({"message": "Dark Pawns / MUDcast VPS bandwidth alerts connected (test)."}, load_config(state_dir)):
                    raise UserError("Saved locally but test delivery failed. Check the webhook.")
                print("Test alert accepted.")
        else:
            result = do_sample(state_dir, counter_dir)
            print(
                f"sampled delta={result['delta_bytes'] / GB:.4f} GB "
                f"total={result['total_bytes'] / GB:.2f} GB ({result['percent']:.1f}%) "
                f"alerts={len(result['alerts'])} pending={result['pending']}"
            )
            for alert in result["alerts"]:
                label = f"{alert['percent']}%" if alert["percent"] is not None else "spike"
                print(f"alert: {alert['kind']} {label}")
    except AlreadyRunning as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2
    except UserError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    except (EOFError, KeyboardInterrupt):
        print("cancelled", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
