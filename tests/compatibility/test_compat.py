#!/usr/bin/env python3
"""Run: python3 -I tests/compatibility/test_compat.py  (no network, no binaries)"""

import contextlib
import importlib.util
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("compat", os.path.join(HERE, "compat.py"))
compat = importlib.util.module_from_spec(spec)
spec.loader.exec_module(compat)


class Kit(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = tmp.name

    def evidence(self, rec, eid="e1", text="observed ok\n", kind="log-excerpt"):
        path = os.path.join(self.dir, eid + ".txt")
        with open(path, "w") as fh:
            fh.write(text)
        rec["evidence"].append({"id": eid, "kind": kind, "path": eid + ".txt",
                                "sha256": compat.sha256(path), "description": "test"})

    def record(self, groups=("gameplay",), integration="proxy", claim="compatible"):
        rec = compat.template()
        rec.update(claim=claim, run_date="2026-01-02")
        rec["subject"].update(name="example", version="1", integration=integration)
        rec["revision"].update(commit="abcdef1", dirty=False)
        rec["capabilities"]["delay_sec"] = 30
        rec["privacy"]["redaction_reviewed"] = True
        self.evidence(rec)
        for g in groups:
            for c in rec["checks"][g].values():
                c.update(status="pass", evidence=["e1"])
        return rec

    def errors(self, rec):
        return "\n".join(compat.validate(rec, self.dir))

    def test_template_is_valid_and_matches_shipped_file(self):
        self.assertEqual(self.errors(compat.template()), "")
        with open(os.path.join(HERE, "template.json")) as fh:
            self.assertEqual(json.load(fh), compat.template())

    def test_shipped_samples_are_valid(self):
        d = os.path.join(HERE, "samples")
        names = [n for n in os.listdir(d) if n.endswith(".result.json")]
        self.assertTrue(names)
        for n in names:
            with open(os.path.join(d, n)) as fh:
                rec = json.load(fh)
            self.assertEqual(compat.validate(rec, d), [], n)
            self.assertEqual(rec["claim"], "tested")

    def test_levels(self):
        self.assertEqual(self.errors(self.record()), "")
        self.assertIn("exceeds", self.errors(self.record(groups=("greeting",))))
        self.assertIn("exceeds", self.errors(self.record(claim="native")))
        rec = self.record(("gameplay", "native"), "native", "native")
        self.assertEqual(self.errors(rec), "")
        self.assertEqual(rec["capabilities"]["identity"]["status"], "unverified")
        rec["subject"]["synthetic"] = True
        self.assertIn("exceeds", self.errors(rec))

    def test_a_failure_blocks_compatible(self):
        rec = self.record()
        rec["checks"]["greeting"]["passthrough"].update(status="fail", evidence=["e1"])
        self.assertIn("exceeds", self.errors(rec))

    def test_native_checks_need_native_integration(self):
        self.assertIn("non-native", self.errors(self.record(("gameplay", "native"))))

    def test_identity_and_privacy_are_separate(self):
        rec = self.record()
        rec["capabilities"]["identity"].update(status="hub-verified", evidence=["e1"])
        self.assertIn("attestation", self.errors(rec))
        rec = self.record()
        rec["capabilities"]["privacy_filter"].update(mode="structural", evidence=["e1"])
        self.assertIn("not structural", self.errors(rec))

    def test_pass_needs_unaltered_evidence_inside_directory(self):
        rec = self.record()
        rec["checks"]["gameplay"]["panic_purge"]["evidence"] = []
        self.assertIn("needs evidence", self.errors(rec))
        rec = self.record()
        rec["evidence"][0]["sha256"] = "0" * 64
        self.assertIn("sha256", self.errors(rec))
        rec["evidence"][0]["path"] = "../e1.txt"
        self.assertIn("inside", self.errors(rec))

    def test_date_and_revision_required(self):
        rec = self.record()
        rec["run_date"], rec["revision"]["commit"] = "2999-01-01", None
        out = self.errors(rec)
        self.assertIn("future", out)
        self.assertIn("revision.commit", out)

    def test_redaction(self):
        # Fabricated values only.
        dirty = ("password=hunter2 Authorization: Bearer abcdefgh12345 a@example.com\n"
                 "connect wizard swordfish\nEnter code: ABC-234\n/home/someone/x 203.0.113.9\n"
                 "mudcast_session=aaa.bbb 127.0.0.1:4000\n")
        clean, found = compat.redact(dirty)
        for leak in ("hunter2", "abcdefgh12345", "a@example.com", "swordfish",
                     "ABC-234", "someone", "203.0.113.9", "aaa.bbb"):
            self.assertNotIn(leak, clean)
        self.assertIn("127.0.0.1:4000", clean)
        self.assertEqual(compat.redact(clean), (clean, []))
        self.assertEqual(len(found), 8)
        rec = self.record()
        self.evidence(rec, "e2", dirty)
        self.assertIn("e2: unredacted", self.errors(rec))
        rec = self.record()
        rec["limitations"] = ["ask a@example.com"]
        self.assertIn("record contains unredacted", self.errors(rec))

    def test_harness_import_is_greeting_only(self):
        rows = [{"check": c, "engine": "a", "ok": True} for c in (
            "marker_via_watcher_after_delay", "proxy_passthrough_marker", "stopped")]
        rows.append({"check": "cleanup", "engine": "", "ok": True})
        [dest] = compat.from_harness({"delay_sec": 5, "checks": rows}, [("a", False)],
                                     {"commit": "abcdef1", "dirty": True}, "2026-01-02", self.dir)
        with open(dest) as fh:
            rec = json.load(fh)
        self.assertEqual(compat.validate(rec, self.dir), [])
        self.assertEqual(rec["claim"], "tested")
        self.assertEqual(rec["checks"]["greeting"]["late_joiner_not_ahead"]["status"], "not_run")
        self.assertEqual(rec["checks"]["gameplay"]["panic_purge"]["status"], "not_run")

    def test_cli(self):
        path = os.path.join(self.dir, "new.json")
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(compat.main(["new", path]), 0)
            self.assertEqual(compat.main(["validate", path]), 0)
            self.assertEqual(compat.main(["new", path]), 2)  # never overwrites
            with open(path, "w") as fh:
                fh.write("{}")
            self.assertEqual(compat.main(["validate", path]), 1)

    def test_greeting_without_git_fails_before_harness(self):
        out = os.path.join(self.dir, "greeting-out")
        stderr = io.StringIO()
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(stderr), \
                mock.patch.object(compat, "git_revision",
                                  side_effect=subprocess.CalledProcessError(128, ["git"])), \
                mock.patch.object(compat.subprocess, "run") as run:
            self.assertEqual(compat.main(["greeting", "--sample", "--out", out]), 2)
            run.assert_not_called()
        self.assertIn("needs a git checkout", stderr.getvalue())
        self.assertFalse(os.path.exists(out))

    def _dummy_binary(self, name, executable=True):
        path = os.path.join(self.dir, name)
        with open(path, "w") as fh:
            fh.write("#!/bin/sh\n")
        os.chmod(path, 0o755 if executable else 0o644)
        return path

    def test_greeting_missing_binary_fails_before_harness(self):
        missing_mudcast = os.path.join(self.dir, "no-mudcast")
        missing_hub = os.path.join(self.dir, "no-hub")
        mudcast = self._dummy_binary("mudcast")
        hub = self._dummy_binary("mudcast-server")
        plain = self._dummy_binary("plain", executable=False)
        cases = [
            # (extra args, stderr needles, mocked default mudcast path or None)
            (["--mudcast", missing_mudcast, "--hub-bin", hub],
             ["needs an executable mudcast binary", missing_mudcast], None),
            (["--mudcast", mudcast, "--hub-bin", missing_hub],
             ["needs an executable mudcast-server binary", missing_hub], None),
            (["--mudcast", plain, "--hub-bin", hub],
             ["needs an executable mudcast binary", plain], None),
            ([], ["needs an executable mudcast binary", missing_mudcast], missing_mudcast),
        ]
        for i, (extra, needles, mocked_default) in enumerate(cases):
            out = os.path.join(self.dir, "missing-out-%d" % i)
            stderr = io.StringIO()
            patches = [mock.patch.object(compat, "git_revision",
                                          return_value={"commit": "abcdef1", "dirty": False})]
            if mocked_default:
                patches.append(mock.patch.object(compat, "DEFAULT_MUDCAST", mocked_default))
            patches.append(mock.patch.object(compat.subprocess, "run"))
            mocks = [p.start() for p in patches]
            try:
                with contextlib.redirect_stdout(io.StringIO()), \
                        contextlib.redirect_stderr(stderr):
                    code = compat.main(["greeting", "--sample", "--out", out] + extra)
                run = mocks[-1]
            finally:
                for p in reversed(patches):
                    p.stop()
            self.assertEqual(code, 2, extra)
            run.assert_not_called()
            self.assertFalse(os.path.exists(out), extra)
            for needle in needles:
                self.assertIn(needle, stderr.getvalue(), extra)

    def test_greeting_refuses_overwrite_before_harness(self):
        out = os.path.join(self.dir, "greeting-out")
        os.makedirs(out)
        sentinels = {"harness-output.json": "SENTINEL-HARNESS\n",
                     "synthetic-a.result.json": "SENTINEL-RECORD\n"}
        for name, text in sentinels.items():
            with open(os.path.join(out, name), "w") as fh:
                fh.write(text)
        file_out = os.path.join(self.dir, "a-file")
        with open(file_out, "w") as fh:
            fh.write("not a dir\n")
        cases = [(out, ["would overwrite", "harness-output.json", "synthetic-a.result.json"]),
                 (file_out, ["is not a directory"])]
        for target, needles in cases:
            stderr = io.StringIO()
            with mock.patch.object(compat, "git_revision",
                                   return_value={"commit": "abcdef1", "dirty": False}), \
                    mock.patch.object(compat.subprocess, "run") as run, \
                    contextlib.redirect_stdout(io.StringIO()), \
                    contextlib.redirect_stderr(stderr):
                self.assertEqual(compat.main(["greeting", "--sample", "--out", target]), 2)
                run.assert_not_called()
            for needle in needles:
                self.assertIn(needle, stderr.getvalue())
        for name, text in sentinels.items():
            with open(os.path.join(out, name)) as fh:
                self.assertEqual(fh.read(), text)

    def test_greeting_overwrite_flag_replaces_outputs(self):
        out = os.path.join(self.dir, "greeting-out")
        os.makedirs(out)
        with open(os.path.join(out, "harness-output.json"), "w") as fh:
            fh.write("SENTINEL-HARNESS\n")
        with open(os.path.join(out, "synthetic-a.result.json"), "w") as fh:
            fh.write("SENTINEL-RECORD\n")
        rows = [{"check": c, "engine": "synthetic-a", "ok": True} for c in (
            "marker_via_watcher_after_delay", "proxy_passthrough_marker", "stopped")]
        rows.append({"check": "cleanup", "engine": "", "ok": True})

        def fake_run(cmd, **_kw):
            dest = cmd[cmd.index("--output") + 1]
            with open(dest, "w") as fh:
                json.dump({"delay_sec": 5, "checks": rows, "binaries_sha256": {}}, fh)
            return subprocess.CompletedProcess(cmd, 0)

        with mock.patch.object(compat, "git_revision",
                               return_value={"commit": "abcdef1", "dirty": False}), \
                mock.patch.object(compat.subprocess, "run", side_effect=fake_run), \
                contextlib.redirect_stdout(io.StringIO()), \
                contextlib.redirect_stderr(io.StringIO()):
            code = compat.main(["greeting", "--sample", "--out", out,
                                "--mudcast", self._dummy_binary("mudcast"),
                                "--hub-bin", self._dummy_binary("mudcast-server"),
                                "--overwrite"])
        self.assertEqual(code, 0)
        with open(os.path.join(out, "synthetic-a.result.json")) as fh:
            rec = json.load(fh)
        self.assertEqual(compat.validate(rec, out), [])
        self.assertEqual(rec["claim"], "tested")

    def test_greeting_rejects_short_delay_before_harness(self):
        out = os.path.join(self.dir, "delay-out")
        stderr = io.StringIO()
        with mock.patch.object(compat, "git_revision",
                               return_value={"commit": "abcdef1", "dirty": False}), \
                mock.patch.object(compat.subprocess, "run") as run, \
                contextlib.redirect_stdout(io.StringIO()), \
                contextlib.redirect_stderr(stderr):
            self.assertEqual(
                compat.main(["greeting", "--sample", "--delay", "2", "--out", out]), 2)
            run.assert_not_called()
        self.assertIn("--delay must be >= 3", stderr.getvalue())
        self.assertFalse(os.path.exists(out))


if __name__ == "__main__":
    unittest.main()
