"""Ember regression coverage for durable principal-block migration.

Complements PrincipalBlockRollbackTest in test_rollback_guard.py (which
covers in-force principal blocks) with the retained-history cases:
a version 3 file whose only principal target is a lifted record must
round-trip through apply/restore without losing the record or needing
--accept-principal-blocks for a block that is not in force, and a
malformed principal target in the lifted array must be refused
untouched. Offline, synthetic, temp directories only.
"""

import datetime
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
TOOL = os.path.join(HERE, "rollback_guard.py")
sys.path.insert(0, HERE)

EXIT_OK, EXIT_REFUSED, EXIT_APPLY_NEEDED = 0, 2, 3
NOW = datetime.datetime(2026, 12, 31, 12, 0, 0, tzinfo=datetime.timezone.utc)
T0 = "2026-12-31T12:00:00Z"


def run(*args):
    proc = subprocess.run([sys.executable, "-B", TOOL] + list(args),
                          capture_output=True, text=True)
    return proc.returncode, proc.stdout + proc.stderr


def rfc(dt):
    return dt.strftime("%Y-%m-%dT%H:%M:%SZ")


def read_doc(path):
    with open(os.path.join(path, "blocks.json"), encoding="utf-8") as fh:
        return json.load(fh)


def write_doc(path, doc):
    with open(os.path.join(path, "blocks.json"), "w", encoding="utf-8") as fh:
        json.dump(doc, fh, indent=2)


def lifted_record(target):
    return {"kind": "broadcaster", "target": target, "reason": "note",
            "by": "zach", "at": T0, "state": "lifted",
            "lifted_at": T0, "lifted_by": "zach"}


class EmberPrincipalHistoryTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="rollback-ember-principal-")
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.path = os.path.join(self.tmp, "data")
        os.makedirs(os.path.join(self.path, "clips"))
        os.makedirs(os.path.join(self.path, "operator"))
        with open(os.path.join(self.path, "directory.json"), "w", encoding="utf-8") as fh:
            json.dump({"version": 1,
                       "muds": {"gamma": {"slug": "gamma", "status": "listed"}},
                       "clips": {}}, fh, indent=2)

    def test_lifted_only_principal_roundtrips_without_decision(self):
        target = "principal:github:4242"
        write_doc(self.path, {"version": 3, "blocks": [], "lifted": [lifted_record(target)]})
        before = read_doc(self.path)

        code, out = run("plan", "--data-dir", self.path, "--now", rfc(NOW))
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertNotIn("DECISION NEEDED", out,
                         "a lifted (not in-force) principal block needs no acceptance decision")

        code, out = run("apply", "--data-dir", self.path, "--yes", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(read_doc(self.path), {"version": 1, "blocks": []})

        code, out = run("restore", "--data-dir", self.path, "--yes", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        restored = read_doc(self.path)
        self.assertEqual(restored["version"], 3,
                         "retained principal record still requires version 3 after restore")
        self.assertEqual(restored["blocks"], [])
        self.assertEqual(len(restored["lifted"]), 1)
        self.assertEqual(restored["lifted"][0]["target"], target)
        self.assertEqual(restored["lifted"][0]["state"], "lifted")
        self.assertEqual(before["lifted"][0]["target"], restored["lifted"][0]["target"])

    def test_malformed_principal_in_lifted_refused_untouched(self):
        for target in ("principal:gitlab:1", "principal:github:has space",
                       "principal:github:"):
            with self.subTest(target=target):
                write_doc(self.path, {"version": 3, "blocks": [],
                                      "lifted": [lifted_record(target)]})
                with open(os.path.join(self.path, "blocks.json"), encoding="utf-8") as fh:
                    before = fh.read()
                for subcmd in ("plan", "apply"):
                    args = [subcmd, "--data-dir", self.path]
                    if subcmd == "apply":
                        args += ["--yes", "--accept-principal-blocks"]
                    code, out = run(*args, "--now", rfc(NOW))
                    self.assertEqual(code, EXIT_REFUSED, (target, subcmd, out))
                    self.assertIn("refusing ambiguous migration", out)
                with open(os.path.join(self.path, "blocks.json"), encoding="utf-8") as fh:
                    self.assertEqual(fh.read(), before)


if __name__ == "__main__":
    unittest.main()
