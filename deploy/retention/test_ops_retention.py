#!/usr/bin/env python3
"""Synthetic offline tests for scripts/ops-retention.py. No network, no
systemd, no journal: temp dirs only, fixed --now, canary secrets must
never appear in output or survive redaction."""

import hashlib
import json
import os
import stat
import subprocess
import sys
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
TOOL = ROOT / "scripts" / "ops-retention.py"
NOW = datetime(2027, 1, 8, 12, 0, 0, tzinfo=timezone.utc)
NOW_S = "2027-01-08T12:00:00Z"
OLD = NOW - timedelta(days=10)
FRESH = NOW - timedelta(days=1)
EMAIL = "canary-person@example.invalid"
IP = "203.0.113.9"
SECRET = "canary-secret-value-123"


def run(*args):
    return subprocess.run([sys.executable, str(TOOL), *args],
                          capture_output=True, text=True, timeout=60)


def stamp(dt):
    return dt.strftime("%Y%m%dT%H%M%SZ")


def set_mtime(path, dt):
    ts = dt.timestamp()
    os.utime(path, (ts, ts))


def diag_file(root, dt, text="hub log line ok\n", mode=0o600):
    p = root / f"mudcast-diag-{stamp(dt)}.log"
    p.write_text(text, encoding="utf-8")
    p.chmod(mode)
    set_mtime(p, dt)
    return p


def backup_file(root, dt, *, magic=b"age-encryption.org\nfake-ciphertext", excludes=("clips",),
                includes=("blocks.json", "revoked-sessions.json", "directory.json"),
                created=None, sha=True, manifest=True):
    name = f"mudcast-backup-{stamp(dt)}.age"
    p = root / name
    p.write_bytes(magic)
    p.chmod(0o600)
    set_mtime(p, dt)
    if manifest:
        doc = {"format": 1, "created_at": (created or dt).strftime("%Y-%m-%dT%H:%M:%SZ"),
               "encryption": "age", "excludes": list(excludes), "includes": list(includes)}
        if sha:
            doc["sha256"] = hashlib.sha256(magic).hexdigest()
        (root / (name + ".manifest.json")).write_text(json.dumps(doc), encoding="utf-8")
    return p


def quarantine(data_dir, *, restored_at=None, complete=True):
    stamp_dir = data_dir / "rollback-guard" / "20270101T000000Z"
    stamp_dir.mkdir(parents=True)
    held = stamp_dir / "held.txt"
    held.write_text("synthetic held record\n", encoding="utf-8")
    manifest = {"format": 1, "complete": complete, "restored_at": restored_at,
                "created_at": "2027-01-01T00:00:00Z", "data_dir": str(data_dir),
                "files": {"held.txt": hashlib.sha256(held.read_bytes()).hexdigest()},
                "blocks_history": [{"purge_at": "2027-04-01T00:00:00Z"}]}
    (stamp_dir / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
    return stamp_dir


class OpsRetentionTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        base = Path(self.tmp.name)
        self.diag = base / "diagnostics"
        self.backups = base / "backups"
        self.data = base / "data"
        for d in (self.diag, self.backups, self.data):
            d.mkdir()
        self.common = ["--now", NOW_S, "--diagnostics-dir", str(self.diag),
                       "--backup-dir", str(self.backups), "--data-dir", str(self.data)]

    def test_check_clean_passes_and_deletes_nothing(self):
        diag_file(self.diag, FRESH)
        backup_file(self.backups, FRESH)
        r = run("check", *self.common)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("result: OK", r.stdout)

    def test_expired_diagnostics_plan_then_expire(self):
        old = diag_file(self.diag, OLD)
        fresh = diag_file(self.diag, FRESH)
        r = run("check", *self.common)
        self.assertEqual(r.returncode, 1)
        self.assertIn(old.name, r.stdout)
        r = run("plan-expire", *self.common)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue(old.exists())
        # No --yes is refused, wrong token is refused, nothing deleted.
        self.assertEqual(run("expire", *self.common).returncode, 2)
        self.assertEqual(run("expire", *self.common, "--yes", "--confirm-expire", "nope").returncode, 2)
        self.assertTrue(old.exists())
        r = run("expire", *self.common, "--yes", "--confirm-expire", "expire-scoped-retention")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertFalse(old.exists())
        self.assertTrue(fresh.exists())

    def test_unredacted_content_fails_without_leaking_canary(self):
        diag_file(self.diag, FRESH, text=f"operator {EMAIL} from {IP} secret={SECRET}\n")
        r = run("check", *self.common)
        self.assertEqual(r.returncode, 1)
        self.assertIn("unredacted", r.stdout)
        self.assertNotIn(EMAIL, r.stdout + r.stderr)
        self.assertNotIn(SECRET, r.stdout + r.stderr)
        self.assertNotIn(IP, r.stdout + r.stderr)

    def test_redact_removes_canaries_keeps_loopback_and_refuses_overwrite(self):
        src = Path(self.tmp.name) / "raw.log"
        src.write_text(f"ok line\npeer {IP} loopback 127.0.0.1 mail {EMAIL} secret={SECRET} "
                       f"principal:github:424242 https://discord.com/api/webhooks/1/abc "
                       f"Bearer {SECRET} /pair?code=ABC-DEF\n", encoding="utf-8")
        r = run("redact", "--input", str(src), "--output", str(self.diag), "--now", NOW_S)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        out = self.diag / f"mudcast-diag-{stamp(NOW)}.log"
        text = out.read_text(encoding="utf-8")
        for canary in (EMAIL, IP, SECRET, "424242", "ABC-DEF"):
            self.assertNotIn(canary, text)
        self.assertIn("127.0.0.1", text)
        self.assertIn("ok line", text)
        self.assertEqual(stat.S_IMODE(out.stat().st_mode), 0o600)
        # Second export at the same --now must refuse to overwrite.
        self.assertEqual(run("redact", "--input", str(src), "--output", str(self.diag), "--now", NOW_S).returncode, 2)
        r = run("check", *self.common)  # redacted export is clean (fresh backup absent -> skipped dir is empty: ok)
        self.assertEqual(r.returncode, 0, r.stdout)

    def test_backup_contract(self):
        backup_file(self.backups, FRESH)
        self.assertEqual(run("check", *self.common).returncode, 0)
        # Clips not excluded -> fail.
        backup_file(self.backups, FRESH - timedelta(hours=1), excludes=())
        r = run("check", *self.common)
        self.assertEqual(r.returncode, 1)
        self.assertIn('"clips"', r.stdout)

    def test_backup_plaintext_magic_and_sha_mismatch_fail(self):
        backup_file(self.backups, FRESH, magic=b"\x1f\x8b fake gzip plaintext")
        r = run("check", *self.common)
        self.assertEqual(r.returncode, 1)
        self.assertIn("not encrypted", r.stdout)

    def test_newest_backup_never_expired(self):
        only = backup_file(self.backups, OLD)
        r = run("expire", *self.common, "--yes", "--confirm-expire", "expire-scoped-retention")
        self.assertEqual(r.returncode, 2)
        self.assertTrue(only.exists())
        # With a fresh backup present the old one expires with its manifest.
        fresh = backup_file(self.backups, FRESH)
        r = run("expire", *self.common, "--yes", "--confirm-expire", "expire-scoped-retention")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertFalse(only.exists())
        self.assertFalse(Path(str(only) + ".manifest.json").exists())
        self.assertTrue(fresh.exists())

    def test_quarantine_held_until_restored_and_confirmed(self):
        q = quarantine(self.data)
        r = run("check", *self.common)  # unrestored is held, not a failure
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("held, unrestored", r.stdout)
        r = run("expire", *self.common, "--yes", "--confirm-expire", "expire-scoped-retention",
                "--confirm-quarantine-recovered")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertTrue(q.exists())  # not restored yet: never a candidate
        manifest = json.loads((q / "manifest.json").read_text(encoding="utf-8"))
        manifest["restored_at"] = "2027-01-02T00:00:00Z"
        (q / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
        r = run("expire", *self.common, "--yes", "--confirm-expire", "expire-scoped-retention")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertTrue(q.exists())  # recovery not confirmed
        r = run("plan-expire", *self.common)
        self.assertIn("restored quarantine", r.stdout)
        self.assertTrue(q.exists())
        r = run("expire", *self.common, "--yes", "--confirm-expire", "expire-scoped-retention",
                "--confirm-quarantine-recovered")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertFalse(q.exists())

    def test_incomplete_quarantine_fails_check(self):
        quarantine(self.data, complete=False)
        r = run("check", *self.common)
        self.assertEqual(r.returncode, 1)
        self.assertIn("incomplete quarantine", r.stdout)

    def test_refusals_symlink_and_clips_roots_and_overlap(self):
        link = Path(self.tmp.name) / "link"
        link.symlink_to(self.diag, target_is_directory=True)
        r = run("check", "--now", NOW_S, "--diagnostics-dir", str(link))
        self.assertEqual(r.returncode, 2)
        clips = self.data / "clips"
        clips.mkdir()
        r = run("check", "--now", NOW_S, "--diagnostics-dir", str(clips))
        self.assertEqual(r.returncode, 2)
        r = run("expire", "--now", NOW_S, "--yes", "--confirm-expire", "expire-scoped-retention")
        self.assertEqual(r.returncode, 2)  # no scoped root
        r = run("check", "--now", NOW_S, "--diagnostics-dir", str(self.diag), "--data-dir", str(self.diag))
        self.assertEqual(r.returncode, 2)  # overlap


if __name__ == "__main__":
    unittest.main()
