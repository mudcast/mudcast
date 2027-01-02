"""Tests for deploy/rollback/rollback_launch.py: the gate that starts an older release.

Offline, synthetic, temp directories only. Run from this directory: python3 -B -m unittest
(or: python3 -I -B -m unittest discover -s deploy/rollback, the Makefile's check-scripts).

The launcher reads its policy (older-releases.json) from its own directory and never takes a
flag to point elsewhere, so these tests run a byte-identical copy of the launcher and the
guard from a temp directory beside a test policy. The "older binary" is a stand-in script
that prints how it was started (its PID, which proves the launcher exec'd rather than forked,
and whether -read-only is in effect under Go's last-one-wins flag parsing). The real previous
binary's behaviour — no blocks, no refusal, blocked broadcaster announced — is modelled here
as PreviousRelease and was measured against the binary itself in NOTES/rollback_rehearsal.py.
"""

import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import rollback_guard  # noqa: E402
import rollback_launch  # noqa: E402
from test_rollback_guard import (DAY, DataDir, FakeProc, NOW, typical, run as run_guard, load, rfc, block,  # noqa: E402
                                 clip_record)

EXIT_OK, EXIT_FAILED, EXIT_REFUSED, EXIT_APPLY_NEEDED = 0, 1, 2, 3
PREVIOUS_SHA256 = "d665a32573929a2be41024d7b9b671a608056e163b38377d34dece32ffcd92f1"

FAKE_SERVER = r"""#!/bin/sh
# A stand-in for an older mudcast-server. Prints its PID (the launcher's, when it exec'd), whether
# -read-only is in effect under Go's flag parsing (last occurrence wins) and its arguments.
ro=off
for a in "$@"; do
  case "$a" in
    -read-only|-read-only=true) ro=on ;;
    -read-only=false) ro=off ;;
  esac
done
echo "FAKE mudcast-server pid=$$ read-only=$ro args=$*"
"""


def sha256_text(text):
    return hashlib.sha256(text.encode()).hexdigest()


class Launcher(object):
    """A temp copy of deploy/rollback (launcher, guard, test policy) with stand-in binaries."""

    def __init__(self, root):
        self.dir = os.path.join(root, "tool")
        os.makedirs(self.dir)
        for name in ("rollback_guard.py", "rollback_launch.py"):
            shutil.copy2(os.path.join(HERE, name), os.path.join(self.dir, name))
        self.policy_path = os.path.join(self.dir, "older-releases.json")
        self.binaries = os.path.join(root, "bin")
        os.makedirs(self.binaries)
        self.releases = {}
        self.binary("mudcast-server", FAKE_SERVER, {"read_only": True, "evidence": "test receipt", "note": "stand-in"})
        self.write_policy()

    def binary(self, name, text, policy):
        path = os.path.join(self.binaries, name)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)
        os.chmod(path, 0o755)
        digest = sha256_text(text)
        if policy is not None:
            self.releases[digest] = policy
        return path, digest

    def write_policy(self):
        with open(self.policy_path, "w", encoding="utf-8") as fh:
            json.dump({"format": 1, "releases": self.releases}, fh)

    def run(self, data_dir, *server_args, **kw):
        argv = [sys.executable, "-I", "-B", os.path.join(self.dir, "rollback_launch.py"),
                "--data-dir", data_dir, "--binary", kw.get("binary", os.path.join(self.binaries, "mudcast-server"))]
        for flag in ("check", "skip_process_check"):
            if kw.get(flag):
                argv.append("--" + flag.replace("_", "-"))
        if kw.get("from"):
            argv += ["--from", kw["from"]]
        if kw.get("proc_root"):
            argv += ["--proc-root", kw["proc_root"]]
        argv += ["--"] + list(server_args)
        proc = subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, cwd=_ROOT_CWD)
        out, err = proc.communicate(timeout=30)
        return proc.returncode, out, err, proc.pid


_ROOT_CWD = os.getcwd()


class PreviousRelease(object):
    """The real previous binary as measured (NOTES/HANDOFF-LOCAL.md §30–§31): no blocks.json code
    (starts on a version 2 file without a word and enforces nothing), no listing lifecycle (every
    record is public), no `unlisted` field, every clip page served by file name, `stream.live`
    announced for whoever pairs — unless started with -read-only, which refuses every public write."""

    def __init__(self, data_dir, read_only=False):
        self.dir = data_dir
        self.read_only = read_only
        self.announced = []
        dpath = os.path.join(data_dir, "directory.json")
        self.directory = load(dpath) if os.path.exists(dpath) else {"version": 1, "muds": {}, "clips": {}}
        for rec in self.directory["clips"].values():
            rec.pop("unlisted", None)
        for rec in self.directory["muds"].values():
            rec.pop("status", None)
        self.blocks = []                      # no block code: the file is never read

    def _write(self):
        if self.read_only:
            raise self.Refused(503)
        with open(os.path.join(self.dir, "directory.json"), "w", encoding="utf-8") as fh:
            json.dump(self.directory, fh, indent=2)

    class Refused(Exception):
        pass

    def hello(self, broadcaster):
        """A batch hello naming a broadcaster handle (accepted by a dev hub without a token)."""
        if self.read_only:
            raise self.Refused(503)
        self.announced.append(broadcaster)
        return 200

    def list_clips(self):
        return sorted(self.directory["clips"])

    def list_muds(self):
        return sorted(self.directory["muds"])

    def enforced(self, kind, target):
        return False

    def save_clip(self, rec):
        self.directory["clips"][rec["clip_id"]] = rec
        self._write()


class RollbackLaunchTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="rollback-launch-test-")
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.l = Launcher(self.tmp)
        self.d = DataDir(self.tmp)
        self.bin = os.path.join(self.l.binaries, "mudcast-server")

    def args(self, *extra):
        return ["-addr", "127.0.0.1:8787", "-data-dir", self.d.path, "-read-only"] + list(extra)

    def applied(self):
        code, out = run_guard("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        return self.d.quarantines()[0]

    # ------------------------------------------------------------ the premise

    def test_previous_release_publishes_a_blocked_actor_when_the_gate_is_absent(self):
        # F1/F2 as a test: on unprepared data the previous release starts without a word, lists the
        # unlisted clips, publishes the pending listing, enforces no block and announces the blocked
        # handle. This is what the launcher exists to make impossible; nothing in the model refuses.
        typical(self.d)
        prev = PreviousRelease(self.d.path)
        self.assertEqual(prev.list_clips(), ["hid1", "hid2", "pub1"])
        self.assertEqual(prev.list_muds(), ["delta", "gamma"])
        for kind, target in (("broadcaster", "spammy"), ("stream", "perm-1")):
            self.assertFalse(prev.enforced(kind, target))
        self.assertEqual(prev.hello("spammy"), 200)
        self.assertEqual(prev.announced, ["spammy"])

    # ------------------------------------------------------------ 1. no apply

    def test_launch_refuses_without_apply_and_starts_nothing(self):
        typical(self.d)
        before = self.d.snapshot()
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_APPLY_NEEDED, err)
        self.assertIn("no rollback-guard quarantine", err)
        self.assertIn("apply has not run", err)
        self.assertIn("rollback_guard.py apply", err)
        self.assertNotIn("FAKE mudcast-server", out + err, "nothing may start")
        self.assertEqual(self.d.snapshot(), before)
        # A real launch (not --check) is refused the same way.
        code, out, err, _ = self.l.run(self.d.path, *self.args())
        self.assertEqual(code, EXIT_APPLY_NEEDED, err)
        self.assertNotIn("FAKE mudcast-server", out + err)

    def test_launch_on_clean_data_needs_apply_to_have_recorded_it(self):
        # Nothing to quarantine: apply --yes records a manifest holding nothing, and only then does
        # the launcher start an older release. Without that record the launcher cannot tell "apply
        # ran and found nothing" from "apply was skipped", so it refuses.
        self.d.write_directory(muds={"gamma": {"slug": "gamma", "status": "listed"}}, clips={"pub1": clip_record("pub1")})
        self.d.write_media("pub1")
        self.d.write_blocks(1, blocks=[block("stream", "perm-1")])
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_APPLY_NEEDED, err)
        self.assertIn("no rollback-guard quarantine", err)
        code, out = run_guard("apply", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertIn("record that with --yes", out)
        self.assertEqual(self.d.quarantines(), [], "without --yes nothing is recorded")
        code, out = run_guard("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("nothing to quarantine; recorded in", out)
        self.assertIn("start it through rollback_launch.py", out)
        q = self.d.quarantines()[0]
        manifest = load(os.path.join(q, "manifest.json"))
        self.assertTrue(manifest["complete"])
        self.assertTrue(manifest["nothing_held"])
        self.assertEqual((manifest["clips"], manifest["listings"], manifest["files"]), ([], [], {}))
        self.assertEqual(oct(os.stat(q).st_mode & 0o777), "0o700")
        self.assertEqual(oct(os.stat(os.path.join(q, "manifest.json")).st_mode & 0o777), "0o600")
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_OK, err)
        self.assertIn("quarantine %s: complete, intact" % q, out)
        # A second apply does not create a second quarantine for the same clean data.
        code, out = run_guard("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("quarantine %s stands" % q, out)
        self.assertEqual(len(self.d.quarantines()), 1)
        code, out = run_guard("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("unrestored: rollback_launch.py runs under it", out)
        # plan on clean data with no record says what to do.
        shutil.rmtree(q)
        code, out = run_guard("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("apply --yes records that nothing needed quarantining", out)

    # ------------------------------------------------------------ 2. -read-only

    def test_launch_requires_read_only_in_effect(self):
        typical(self.d)
        q = self.applied()
        base = ["-addr", "127.0.0.1:8787", "-data-dir", self.d.path]
        for bad in ([], ["-read-only=false"], ["-read-only", "-read-only=false"], ["-read-only=false", "-read-only=false"]):
            code, out, err, _ = self.l.run(self.d.path, *(base + bad), check=True)
            self.assertEqual(code, EXIT_REFUSED, (bad, err))
            self.assertIn("-read-only is not in effect", err)
            self.assertIn("enforces no moderation block", err)
            self.assertIn("no option of this launcher overrides that", err)
            self.assertNotIn("FAKE mudcast-server", out + err)
        for good in (["-read-only"], ["-read-only=true"], ["-read-only=false", "-read-only"], ["-read-only", "-read-only=false", "-read-only"]):
            code, out, err, _ = self.l.run(self.d.path, *(base + good), check=True)
            self.assertEqual(code, EXIT_OK, (good, err))
            self.assertIn("-read-only required and in effect", out)

    def test_read_only_in_effect_follows_go_flag_parsing(self):
        f = rollback_launch.read_only_in_effect
        self.assertFalse(f([]))
        self.assertTrue(f(["-read-only"]))
        self.assertTrue(f(["-addr", "x:1", "-read-only"]))
        self.assertTrue(f(["-read-only=true"]))
        self.assertFalse(f(["-read-only=false"]))
        self.assertFalse(f(["-read-only", "-read-only=false"]))
        self.assertTrue(f(["-read-only=false", "-read-only"]))
        self.assertTrue(f(["-read-only", "-read-only=false", "-read-only"]))
        self.assertFalse(f(["-addr=-read-only"]))          # a value is not a flag
        self.assertFalse(f(["--read-only"]))                # Go's flag package accepts two dashes, but the runbook writes one

    # ------------------------------------------------------------ 1. the binary and its policy

    def test_launch_refuses_a_binary_that_was_never_rehearsed(self):
        typical(self.d)
        self.applied()
        other, digest = self.l.binary("other-server", FAKE_SERVER + "# other\n", None)
        # Not named mudcast-server: the guard's running-hub check would not see it.
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, binary=other)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("not named mudcast-server", err)
        # Named right but not in the policy.
        named = os.path.join(self.l.binaries, "mudcast-server")
        shutil.copy2(other, named)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("sha256 %s" % digest, err)
        self.assertIn("not a rehearsed older release", err)
        self.assertIn("static site with the hub stopped", err)
        self.assertIn("older-releases.json", err)
        self.assertNotIn("FAKE mudcast-server", out + err)
        # A missing or non-executable binary is refused too.
        os.chmod(named, 0o644)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("not executable", err)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, binary=os.path.join(self.l.binaries, "gone"))
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("cannot be examined", err)

    def test_policy_file_is_fail_closed(self):
        typical(self.d)
        self.applied()
        os.unlink(self.l.policy_path)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("no older-releases.json beside this script", err)
        with open(self.l.policy_path, "w") as fh:
            fh.write("{not json")
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_FAILED, err)
        self.assertIn("cannot be read", err)
        with open(self.l.policy_path, "w") as fh:
            json.dump({"format": 2, "releases": {}}, fh)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_FAILED, err)
        self.assertIn("not format 1", err)
        # An entry that is not an object, or read_only absent: fail closed (required).
        digest = sha256_text(FAKE_SERVER)
        with open(self.l.policy_path, "w") as fh:
            json.dump({"format": 1, "releases": {digest: "yes"}}, fh)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_FAILED, err)
        self.assertIn("is not an object", err)
        with open(self.l.policy_path, "w") as fh:
            json.dump({"format": 1, "releases": {digest: {}}}, fh)
        code, out, err, _ = self.l.run(self.d.path, "-addr", "127.0.0.1:8787", "-data-dir", self.d.path, check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("-read-only is not in effect", err)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_OK, err)
        # Only an explicit "read_only": false releases the requirement, and only for that binary.
        with open(self.l.policy_path, "w") as fh:
            json.dump({"format": 1, "releases": {digest: {"read_only": False}}}, fh)
        code, out, err, _ = self.l.run(self.d.path, "-addr", "127.0.0.1:8787", "-data-dir", self.d.path, check=True)
        self.assertEqual(code, EXIT_OK, err)
        self.assertNotIn("FAKE mudcast-server", out + err)

    def test_full_stop_policy_never_starts_the_binary(self):
        typical(self.d)
        self.applied()
        stopped, digest = self.l.binary("stopped-server", FAKE_SERVER + "# stopped\n", {"full_stop": True, "evidence": "receipt X"})
        self.l.write_policy()
        named = os.path.join(self.l.binaries, "mudcast-server")
        shutil.copy2(stopped, named)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("sha256 %s" % digest, err)
        self.assertIn("-read-only did not suffice (receipt X)", err)
        self.assertIn("never started", err)
        self.assertIn("static-only", err)
        self.assertNotIn("FAKE mudcast-server", out + err)

    def test_shipped_policy_pins_the_rehearsed_previous_binary_with_read_only(self):
        with open(os.path.join(HERE, "older-releases.json"), encoding="utf-8") as fh:
            doc = json.load(fh)
        self.assertEqual(doc.get("format"), 1)
        self.assertIn(PREVIOUS_SHA256, doc["releases"])
        entry = doc["releases"][PREVIOUS_SHA256]
        self.assertIs(entry.get("read_only"), True)
        self.assertIs(entry.get("full_stop"), False)
        self.assertTrue(entry.get("evidence"))
        self.assertTrue(entry.get("rehearsed"))
        # The shipped launcher reads exactly that file from its own directory.
        with open(os.path.join(HERE, "rollback_launch.py"), encoding="utf-8") as fh:
            launcher = fh.read()
        self.assertIn('POLICY_FILENAME = "older-releases.json"', launcher)
        self.assertNotIn("--policy", launcher, "no flag points the launcher at another policy")
        self.assertNotIn("--now", launcher, "no clock override: the launcher reads the real clock")

    # ------------------------------------------------------------ 3. data directory

    def test_launch_requires_this_data_dir_in_the_arguments_and_no_running_hub(self):
        typical(self.d)
        self.applied()
        other = DataDir(tempfile.mkdtemp(prefix="rollback-launch-other-", dir=self.tmp))
        code, out, err, _ = self.l.run(self.d.path, "-addr", "127.0.0.1:8787", "-read-only", check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("do not name this data directory", err)
        self.assertIn("the hub would run on %s" % rollback_guard.data_dir_of(["mudcast-server"], _ROOT_CWD), err)
        code, out, err, _ = self.l.run(self.d.path, "-addr", "127.0.0.1:8787", "-data-dir", other.path, "-read-only", check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("the hub would run on %s" % os.path.realpath(other.path), err)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, proc_root="/nonexistent")
        self.assertEqual(code, EXIT_OK, err)
        proc = FakeProc(self.tmp)
        proc.add(7, ["mudcast-server", "-data-dir", self.d.path], cwd="/")
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, proc_root=proc.root)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("mudcast-server (pid 7) is running on %s; stop it first" % os.path.realpath(self.d.path), err)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, proc_root=proc.root, skip_process_check=True)
        self.assertEqual(code, EXIT_OK, err)
        self.assertIn("process check skipped", out)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, proc_root="/nonexistent")
        self.assertEqual(code, EXIT_OK, err)
        code, out, err, _ = self.l.run(self.d.path, check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("no server arguments after --", err)
        code, out, err, _ = self.l.run(os.path.join(self.tmp, "nowhere"), *self.args(), check=True, proc_root="/nonexistent")
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("does not exist", err)

    # ------------------------------------------------------------ 4. the quarantine

    def test_launch_refuses_an_incomplete_tampered_or_foreign_quarantine(self):
        typical(self.d)
        q = self.applied()
        # Tampered: the quarantined media no longer matches its hash.
        with open(os.path.join(q, "clips", "hid1.mcast"), "a") as fh:
            fh.write("tampered\n")
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_FAILED, err)
        self.assertIn("not intact", err)
        self.assertIn("does not match its recorded hash", err)
        with open(os.path.join(q, "clips", "hid1.mcast"), "r+") as fh:   # untamper
            fh.truncate(os.path.getsize(os.path.join(q, "clips", "hid1.mcast")) - len("tampered\n"))
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_OK, err)
        # Incomplete: a second quarantine directory without a complete manifest.
        unfinished = os.path.join(self.d.path, "rollback-guard", "20270101T000000Z-000000")
        os.makedirs(unfinished)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("an unfinished apply exists (%s)" % unfinished, err)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, **{"from": unfinished})
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("has no manifest.json", err)
        shutil.rmtree(unfinished)
        # Foreign: the quarantine was taken from another data directory.
        other = DataDir(tempfile.mkdtemp(prefix="rollback-launch-other-", dir=self.tmp))
        shutil.copytree(q, os.path.join(other.path, "rollback-guard", os.path.basename(q)))
        code, out, err, _ = self.l.run(other.path, "-addr", "127.0.0.1:8787", "-data-dir", other.path, "-read-only", check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("not from this data directory", err)
        # --from outside rollback-guard/ is not a quarantine.
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, **{"from": self.d.path})
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("is not a quarantine directory under", err)

    def test_launch_refuses_once_the_quarantine_is_restored(self):
        typical(self.d)
        q = self.applied()
        code, out = run_guard("restore", "--data-dir", self.d.path, "--from", q, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("every quarantine under %s was restored already" % os.path.join(os.path.realpath(self.d.path), "rollback-guard"), err)
        self.assertIn("apply again for a new rollback", err)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, **{"from": q})
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("was restored at", err)
        self.assertNotIn("FAKE mudcast-server", out + err)
        # Even if the data happens to be clean: a restored quarantine never launches again.
        self.d.write_blocks(1, blocks=[block("stream", "perm-1")])
        self.d.write_directory(muds={"gamma": {"slug": "gamma", "status": "listed"}}, clips={"pub1": clip_record("pub1")})
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)

    def test_launch_with_several_standing_quarantines_needs_from(self):
        self.d.write_blocks(2, blocks=[block("stream", "perm-1")])
        q1 = self.applied()
        q2 = os.path.join(os.path.dirname(q1), "20270101T000000Z-ffffff")
        shutil.copytree(q1, q2)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("several unrestored quarantines exist", err)
        self.assertIn(q2, err)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True, **{"from": q2})
        self.assertEqual(code, EXIT_OK, err)
        self.assertIn("quarantine %s: complete, intact" % q2, out)

    # ------------------------------------------------------------ 5. stale data, and recovery

    def test_launch_refuses_stale_data_and_recovers_through_restore_and_apply(self):
        # apply ran; then THIS release ran on the directory meanwhile and wrote what only it
        # writes: an unlisted clip, a hidden listing, a version 2 blocks.json. The launcher must
        # not start the older release on that (it would publish all three), and the message names
        # both ways out. Recovery as recommended: restore (roll forward), then apply again.
        typical(self.d)
        q = self.applied()
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_OK, err)
        # This release runs: pairs an unlisted stream, saves an unlisted clip, hides a listing, blocks.
        self.d.write_directory(
            muds={"gamma": {"slug": "gamma", "status": "listed", "updated_at": rfc(NOW)},
                  "delta": {"slug": "delta", "status": "hidden", "reviewed_by": "zach", "updated_at": rfc(NOW)}},
            clips={"pub1": clip_record("pub1"), "new1": clip_record("new1", True, "New quiet")})
        self.d.write_media("new1", visibility="unlisted")
        self.d.write_blocks(2, blocks=[block("stream", "perm-1"), block("broadcaster", "spammy", expires_at=rfc(NOW + 6 * DAY))],
                            lifted=[block("broadcaster", "mallory", state="lifted", lifted_at=rfc(NOW), lifted_by="grace")])
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_APPLY_NEEDED, err)
        self.assertIn("the live data is not in the shape apply leaves it", err)
        self.assertIn("list 1 unlisted clip(s)", err)
        self.assertIn("publish 1 pending or hidden listing(s)", err)
        self.assertIn("restore --data-dir %s --from %s --yes" % (os.path.realpath(self.d.path), q), err)
        self.assertIn("then apply, then launch", err)
        code, out, err, _ = self.l.run(self.d.path, *self.args())
        self.assertEqual(code, EXIT_APPLY_NEEDED, err)
        self.assertNotIn("FAKE mudcast-server", out + err)
        # Recovery: restore puts the first quarantine back (roll forward) ...
        code, out = run_guard("restore", "--data-dir", self.d.path, "--from", q, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_REFUSED, err)
        self.assertIn("restored already", err)
        # ... and a fresh apply takes everything out again for the new rollback ...
        code, out = run_guard("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        qs = self.d.quarantines()
        self.assertEqual(len(qs), 2)
        q2 = [x for x in qs if x != q][0]
        self.assertIn("start the older release through rollback_launch.py", out)
        # ... after which the launcher picks the standing one and starts the binary.
        code, out, err, pid = self.l.run(self.d.path, *self.args())
        self.assertEqual(code, EXIT_OK, err)
        self.assertIn("FAKE mudcast-server pid=%d read-only=on" % pid, out)
        self.assertIn("quarantine %s: complete, intact" % q2, out)
        self.assertIn("0 unlisted clip(s), 0 not listed, blocks.json version 1", out)
        self.assertIn("blocks in force 2 — the older release enforces none of them", out)
        after = self.d.read("directory.json")
        self.assertEqual(sorted(after["clips"]), ["pub1"])
        self.assertEqual(sorted(after["muds"]), ["gamma"])

    def test_launch_accepts_a_restart_after_the_older_release_ran(self):
        # After apply the OLDER release ran and rewrote the files its way (a new public clip, a
        # rewritten listing without the lifecycle fields). The data is still in its shape: a
        # restart of the older release through the launcher must not be blocked as "stale".
        typical(self.d)
        q = self.applied()
        d = self.d.read("directory.json")
        d["clips"]["newc"] = clip_record("newc", False, "New")
        for key in ("status", "last_broadcast_at", "updated_at"):
            d["muds"]["gamma"].pop(key, None)
        # A slug the older release verified again meanwhile (its public POST /v1/muds/verify has
        # no review step) is filed without a status: in shape for the launcher — it is the older
        # release's own write, published by it, and restore leaves it for this release to read as
        # pending. (With -read-only, which the launcher requires, it cannot happen at all.)
        d["muds"]["filed-meanwhile"] = {"slug": "filed-meanwhile", "name": "Meanwhile", "updated_at": rfc(NOW)}
        with open(os.path.join(self.d.path, "directory.json"), "w") as fh:
            json.dump(d, fh, indent=2)
        self.d.write_media("newc")
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_OK, err)
        self.assertIn("0 unlisted clip(s), 0 not listed, blocks.json version 1; 2 listing(s) the older release rewrote without a status key (in shape)", out)
        self.assertEqual(q, self.d.quarantines()[0])
        # Control: a status-less record BEFORE apply is quarantined, not trusted (the guard's
        # rule is fail closed; the launcher's reading applies only after apply).
        fresh = DataDir(tempfile.mkdtemp(prefix="rollback-launch-fresh-", dir=self.tmp))
        fresh.write_blocks(1, blocks=[block("stream", "perm-1")])
        fresh.write_directory(muds={"gamma": {"slug": "gamma"}, "delta": {"slug": "delta", "status": "listed"}}, clips={})
        code, out = run_guard("apply", "--data-dir", fresh.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(sorted(fresh.read("directory.json")["muds"]), ["delta"])

    # ------------------------------------------------------------ starting

    def test_launch_replaces_itself_with_the_binary(self):
        typical(self.d)
        self.applied()
        code, out, err, pid = self.l.run(self.d.path, "-addr", "127.0.0.1:8799", "-data-dir", self.d.path, "-production", "-read-only")
        self.assertEqual(code, EXIT_OK, err)
        # The stand-in ran with the launcher's own PID: exec, not a child process (systemd's main
        # PID, SIGTERM and the journal stay with the hub).
        self.assertIn("FAKE mudcast-server pid=%d read-only=on" % pid, out)
        self.assertIn("args=-addr 127.0.0.1:8799 -data-dir %s -production -read-only" % self.d.path, out)
        for needle in ("rehearsed older release: stand-in (test receipt)", "-read-only required and in effect",
                       "complete, intact, taken", "blocks in force 2 — the older release enforces none of them",
                       "starting %s -addr 127.0.0.1:8799" % self.bin):
            self.assertIn(needle, out)
        self.assertEqual(err, "")
        # --check prints the same and starts nothing.
        code, out, err, _ = self.l.run(self.d.path, "-addr", "127.0.0.1:8799", "-data-dir", self.d.path, "-read-only", check=True)
        self.assertEqual(code, EXIT_OK, err)
        self.assertIn("--check: everything needed to start the older release is in place; not starting", out)
        self.assertNotIn("FAKE mudcast-server", out)

    def test_launch_output_never_names_an_unlisted_clip(self):
        typical(self.d)
        self.applied()
        code, out, err, _ = self.l.run(self.d.path, *self.args(), check=True)
        self.assertEqual(code, EXIT_OK, err)
        self.assertNotIn("hid1", out + err)
        self.assertNotIn("hid2", out + err)
        self.assertNotIn("Quiet", out + err)
        self.assertIn("clips 2", out, "a count only")


if __name__ == "__main__":
    unittest.main()
