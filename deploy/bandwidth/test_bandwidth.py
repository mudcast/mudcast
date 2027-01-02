#!/usr/bin/env python3
"""Tests for bandwidth.py. No network: senders/openers are fakes."""

import io
import json
import os
import stat
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from datetime import datetime, timedelta, timezone
from pathlib import Path
from urllib.error import URLError

import bandwidth as bw

GB = bw.GB
T0 = datetime(2026, 1, 1, 12, 0, tzinfo=timezone.utc)
DISCORD_URL = "https://discord.com/api/webhooks/123456/secret-token"
NTFY_URL = "https://ntfy.sh/my-secret-topic"


def write_counters(counter_dir: Path, rx: int, tx: int) -> None:
    counter_dir.mkdir(parents=True, exist_ok=True)
    (counter_dir / "rx_bytes").write_text(f"{rx}\n")
    (counter_dir / "tx_bytes").write_text(f"{tx}\n")


class FakeSender:
    def __init__(self, results=()):
        self.results = list(results)
        self.calls = []

    def __call__(self, alert, config):
        self.calls.append((alert, config))
        return self.results.pop(0) if self.results else True


class FakeResponse:
    def __init__(self, status=200):
        self.status = status

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


class FakeOpener:
    def __init__(self, status=200, fail=False):
        self.status = status
        self.fail = fail
        self.requests = []

    def open(self, request, timeout=None):
        self.requests.append(request)
        if self.fail:
            raise URLError("fake failure")
        return FakeResponse(self.status)


def thresholds(result):
    return [a["percent"] for a in result["alerts"] if a["kind"] == "threshold"]


def spikes(result):
    return [a for a in result["alerts"] if a["kind"] == "spike"]


class BandwidthTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.state = self.root / "state"
        self.counters = self.root / "eth0" / "statistics"
        write_counters(self.counters, 0, 0)

    def sample(self, now, sender=None, rx=None, tx=None):
        if rx is not None:
            write_counters(self.counters, rx, tx)
        return bw.do_sample(self.state, self.counters, now=now, sender=sender or FakeSender())

    def write_config(self, kind="discord", url=DISCORD_URL):
        bw.ensure_private_dir(self.state)
        bw.atomic_write_json(self.state / bw.CONFIG_NAME, {"kind": kind, "url": url})

    def load_state(self):
        return json.loads((self.state / bw.STATE_NAME).read_text())

    def test_first_sample_seeds_boot_bytes_then_deltas_by_day(self):
        sender = FakeSender()
        result = self.sample(T0, sender, rx=600 * GB, tx=400 * GB)
        self.assertEqual(result["delta_bytes"], 0)
        self.assertEqual(result["total_bytes"], 1000 * GB)
        self.assertEqual(result["alerts"], [])
        self.assertEqual(sender.calls, [])
        info = bw.get_status(self.state, now=T0)
        self.assertEqual(info["seed_bytes"], 1000 * GB)
        self.assertEqual(info["days"], {})

        result = self.sample(T0 + timedelta(minutes=5), sender, rx=900 * GB, tx=500 * GB)
        self.assertEqual(result["delta_bytes"], 400 * GB)
        self.assertEqual(result["total_bytes"], 1400 * GB)
        info = bw.get_status(self.state, now=T0)
        self.assertEqual(info["days"], {"2026-01-01": 400 * GB})

    def test_counter_reset_counts_current_value(self):
        self.sample(T0, rx=100 * GB, tx=100 * GB)
        result = self.sample(T0 + timedelta(minutes=5), rx=50 * GB, tx=60 * GB)
        self.assertEqual(result["delta_bytes"], 110 * GB)
        self.assertEqual(result["total_bytes"], 310 * GB)
        self.assertEqual(bw.counter_delta(5, 9), 5)
        self.assertEqual(bw.counter_delta(9, 5), 4)
        self.assertEqual(bw.counter_delta(9, None), 0)

    def test_reset_on_ninth_utc(self):
        jan8 = T0.replace(day=8, hour=23, minute=55)
        self.assertEqual(str(bw.window_start(jan8)), "2025-12-09")
        self.sample(jan8, rx=1000 * GB, tx=0)
        jan9 = jan8 + timedelta(minutes=5)
        result = self.sample(jan9, rx=1002 * GB, tx=0)
        self.assertEqual(result["total_bytes"], 2 * GB)
        self.assertEqual(bw.get_status(self.state, now=jan9)["seed_bytes"], 0)
        self.assertEqual(str(bw.window_start(jan9)), "2026-01-09")

    def test_threshold_dedup_hysteresis_and_rearm(self):
        self.sample(T0, rx=0, tx=0)
        result = self.sample(T0 + timedelta(minutes=5), rx=2048 * GB, tx=0)  # exactly 50%
        self.assertEqual(thresholds(result), [50])
        info = bw.get_status(self.state, now=T0)
        self.assertTrue(info["fired"][50])

        result = self.sample(T0 + timedelta(minutes=10), rx=2048 * GB, tx=0)
        self.assertEqual(thresholds(result), [])  # deduped
        result = self.sample(T0 + timedelta(minutes=15), rx=2058 * GB, tx=0)
        self.assertEqual(thresholds(result), [])  # still above, no refire

        later = T0 + timedelta(days=31)  # Jan 1 bucket leaves the window
        result = self.sample(later, rx=2058 * GB, tx=0)
        self.assertEqual(result["total_bytes"], 0)
        self.assertFalse(bw.get_status(self.state, now=later)["fired"][50])  # rearmed

        result = self.sample(later + timedelta(minutes=5), rx=2058 * GB + 2048 * GB, tx=0)
        self.assertEqual(thresholds(result), [50])  # fires again after rearm

    def test_spike_alert_and_cooldown(self):
        self.sample(T0, rx=0, tx=0)
        result = self.sample(T0 + timedelta(minutes=5), rx=11 * GB, tx=0)
        self.assertEqual(len(spikes(result)), 1)
        result = self.sample(T0 + timedelta(minutes=10), rx=22 * GB, tx=0)
        self.assertEqual(spikes(result), [])  # within 1h cooldown
        result = self.sample(T0 + timedelta(minutes=70), rx=33 * GB, tx=0)
        self.assertEqual(len(spikes(result)), 1)  # cooldown elapsed

    def test_retry_delivery_persists_and_backs_off(self):
        self.write_config()
        sender = FakeSender([False, True])
        # Seed crosses 50% exactly (no interval delta, so no spike alert).
        result = self.sample(T0, sender, rx=2048 * GB, tx=0)
        self.assertEqual(thresholds(result), [50])
        self.assertEqual(result["pending"], 1)
        pending = self.load_state()["pending"]
        self.assertEqual(len(pending), 1)
        self.assertEqual(pending[0]["attempts"], 1)
        self.assertEqual(
            bw.parse_ts(pending[0]["next_retry_at"]), T0 + timedelta(minutes=1)
        )

        # Not yet due: no retry attempt.
        self.sample(T0 + timedelta(seconds=30), sender, rx=2048 * GB, tx=0)
        self.assertEqual(len(sender.calls), 1)

        # Due: retries and succeeds, pending clears.
        result = self.sample(T0 + timedelta(minutes=1), sender, rx=2048 * GB, tx=0)
        self.assertEqual(len(sender.calls), 2)
        self.assertEqual(result["delivered"], 1)
        self.assertEqual(result["pending"], 0)
        self.assertEqual(self.load_state()["pending"], [])

    def test_send_alert_builds_requests_without_network(self):
        alert = {"message": "hello alert"}
        opener = FakeOpener()
        ok = bw.send_alert(alert, {"kind": "discord", "url": DISCORD_URL}, opener=opener)
        self.assertTrue(ok)
        request = opener.requests[0]
        self.assertEqual(request.full_url, DISCORD_URL)
        self.assertEqual(json.loads(request.data), {"content": "hello alert"})

        opener = FakeOpener()
        ok = bw.send_alert(alert, {"kind": "ntfy", "url": NTFY_URL}, opener=opener)
        self.assertTrue(ok)
        request = opener.requests[0]
        self.assertEqual(request.data, b"hello alert")
        self.assertEqual(request.get_header("Title"), "Bandwidth alert")

        self.assertFalse(bw.send_alert(alert, {"kind": "discord", "url": DISCORD_URL},
                                        opener=FakeOpener(fail=True)))
        self.assertFalse(bw.send_alert(alert, {"kind": "ntfy", "url": NTFY_URL},
                                        opener=FakeOpener(status=500)))
        self.assertFalse(bw.send_alert(alert, None, opener=FakeOpener()))

    def test_local_only_when_no_remote_configured(self):
        sender = FakeSender()
        self.sample(T0, sender, rx=0, tx=0)
        result = self.sample(T0 + timedelta(minutes=5), sender, rx=2048 * GB, tx=0)
        self.assertEqual(thresholds(result), [50])
        self.assertEqual(sender.calls, [])  # nothing to send to, no pending kept
        self.assertEqual(result["pending"], 0)
        log = (self.state / bw.LOG_NAME).read_text()
        self.assertIn("Threshold 50% crossed", log)
        self.assertEqual(self.load_state()["pending"], [])

    def test_setup_hidden_entry_never_echoes_secret_and_permissions(self):
        answers = iter(["1"])
        secrets = iter([DISCORD_URL, DISCORD_URL])
        out = io.StringIO()
        with redirect_stdout(out):
            kind = bw.do_setup(self.state, input_fn=lambda prompt: next(answers),
                                 getpass_fn=lambda prompt: next(secrets))
        self.assertEqual(kind, "discord")
        self.assertNotIn("secret-token", out.getvalue())
        self.assertIn("discord configured", out.getvalue())
        config = json.loads((self.state / bw.CONFIG_NAME).read_text())
        self.assertEqual(config, {"kind": "discord", "url": DISCORD_URL})

        rendered = bw.render_status(bw.get_status(self.state, now=T0))
        self.assertIn("remote: discord", rendered)
        self.assertNotIn("secret-token", rendered)
        self.assertNotIn(DISCORD_URL, rendered)

        # Mismatched confirmation retries, then ntfy works and can be cleared.
        answers = iter(["2", "2"])
        secrets = iter([NTFY_URL, "https://ntfy.sh/other", NTFY_URL, NTFY_URL])
        with redirect_stdout(io.StringIO()):
            kind = bw.do_setup(self.state, input_fn=lambda prompt: next(answers),
                                 getpass_fn=lambda prompt: next(secrets))
        self.assertEqual(kind, "ntfy")
        rendered = bw.render_status(bw.get_status(self.state, now=T0))
        self.assertNotIn("my-secret-topic", rendered)
        with redirect_stdout(io.StringIO()):
            self.assertEqual(bw.do_setup(self.state, input_fn=lambda prompt: "0"), "none")
        self.assertFalse((self.state / bw.CONFIG_NAME).exists())

        mode = stat.S_IMODE(os.stat(self.state).st_mode)
        self.assertEqual(mode, 0o700)

    def test_validate_remote_rejects_bad_urls(self):
        self.assertEqual(bw.validate_remote("discord", DISCORD_URL + "/"), DISCORD_URL)
        self.assertEqual(bw.validate_remote("ntfy", NTFY_URL), NTFY_URL)
        for kind, url in [
            ("discord", "http://discord.com/api/webhooks/1/x"),
            ("discord", "https://example.com/api/webhooks/1/x"),
            ("discord", "https://discord.com/not-a-webhook"),
            ("ntfy", "https://ntfy.sh/"),
            ("ntfy", "https://user:pw@ntfy.sh/topic"),
            ("discord", DISCORD_URL + " has-space"),
        ]:
            with self.assertRaises(bw.UserError, msg=url):
                bw.validate_remote(kind, url)

    def test_flock_blocks_concurrent_sample(self):
        self.sample(T0, rx=0, tx=0)
        with bw.acquire_lock(self.state):
            with self.assertRaises(bw.AlreadyRunning):
                self.sample(T0 + timedelta(minutes=5), rx=1, tx=1)
        result = self.sample(T0 + timedelta(minutes=5), rx=1, tx=1)
        self.assertEqual(result["delta_bytes"], 2)

    def test_missing_counters_and_corrupt_state_fail_safely(self):
        empty = self.root / "empty"
        empty.mkdir()
        with self.assertRaises(bw.UserError):
            bw.do_sample(self.state, empty, now=T0, sender=FakeSender())
        self.assertFalse((self.state / bw.STATE_NAME).exists())

        self.sample(T0, rx=0, tx=0)
        (self.state / bw.STATE_NAME).write_text("{not json")
        with self.assertRaises(bw.UserError):
            self.sample(T0 + timedelta(minutes=5), rx=1, tx=1)

    def test_corrupt_config_is_local_only(self):
        self.sample(T0, rx=0, tx=0)
        bw.ensure_private_dir(self.state)
        (self.state / bw.CONFIG_NAME).write_text("{not json")
        sender = FakeSender()
        result = self.sample(T0 + timedelta(minutes=5), sender, rx=2048 * GB, tx=0)
        self.assertEqual(thresholds(result), [50])
        self.assertEqual(sender.calls, [])
        self.assertEqual(bw.get_status(self.state, now=T0)["remote"], "none")

    def test_private_permissions_and_no_temp_leftovers(self):
        self.write_config()
        self.sample(T0, rx=0, tx=0)
        self.sample(T0 + timedelta(minutes=5), rx=2048 * GB, tx=0)
        for name in (bw.STATE_NAME, bw.CONFIG_NAME, bw.LOG_NAME):
            mode = stat.S_IMODE(os.stat(self.state / name).st_mode)
            self.assertEqual(mode, 0o600, name)
        leftovers = [p.name for p in self.state.iterdir() if p.name.startswith(".tmp-")]
        self.assertEqual(leftovers, [])
        json.loads((self.state / bw.STATE_NAME).read_text())  # valid after atomic writes

    def test_status_fresh_state(self):
        info = bw.get_status(self.state, now=T0)
        self.assertEqual(info["total_bytes"], 0)
        self.assertEqual(info["remote"], "none")
        self.assertIn("threshold 50%: armed", bw.render_status(info))

    def test_cli_default_sample_status_and_errors(self):
        script = str(Path(__file__).resolve().parent / "bandwidth.py")
        env = dict(os.environ)
        env["BANDWIDTH_STATE_DIR"] = str(self.state)
        env["BANDWIDTH_COUNTER_DIR"] = str(self.counters)
        write_counters(self.counters, 100 * GB, 50 * GB)

        run = subprocess.run([sys.executable, script], capture_output=True, text=True, env=env)
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn("total=150.00 GB (3.7%)", run.stdout)

        run = subprocess.run([sys.executable, script], capture_output=True, text=True, env=env)
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn("delta=0.0000 GB", run.stdout)

        run = subprocess.run([sys.executable, script, "status"], capture_output=True,
                             text=True, env=env)
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn("total: 150.00 GB / 4096 GB (3.7%)", run.stdout)
        self.assertIn("remote: none", run.stdout)

        # Missing counters: sample fails, prior state is untouched.
        env["BANDWIDTH_COUNTER_DIR"] = str(self.root / "missing")
        run = subprocess.run([sys.executable, script], capture_output=True, text=True, env=env)
        self.assertEqual(run.returncode, 1)
        self.assertIn("cannot read eth0 counters", run.stderr)
        env["BANDWIDTH_COUNTER_DIR"] = str(self.counters)
        run = subprocess.run([sys.executable, script, "status"], capture_output=True,
                             text=True, env=env)
        self.assertIn("total: 150.00 GB", run.stdout)


if __name__ == "__main__":
    unittest.main(verbosity=2)
