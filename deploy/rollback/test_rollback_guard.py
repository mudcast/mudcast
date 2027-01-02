"""Tests for deploy/rollback/rollback_guard.py. Offline, synthetic, temp directories only.

Run from this directory: python3 -B -m unittest   (or: python3 -B -m unittest discover -s deploy/rollback)

The "older release" here is a model, not a binary. LegacyHub below models a
release with operator blocks but without retention — a ClipRecord with no
`unlisted` field, a Block with no state/expiry/lifted fields, a blocks.json
that must be version 1 and has no `lifted` array (a version 2 file is
refused), media and clip pages served by file name alone, every record in
`blocks` enforced as a permanent block — and writes it back the way
encoding/json would, from those structs. That is the right shape for the
guard's file transforms (what to take out, what to put back), and it is what
internal/hub/blocks_version_test.go asserts about the version check.

It is NOT the previous binary that is actually in production before this
release. That one (SHA-256 d665a325…, measured in NOTES/HANDOFF-LOCAL.md
§29–§32) has no block code at all: it starts on a version 2 blocks.json
without a word, never reads a version 1 file, enforces nothing, and
announces a blocked broadcaster. Its model — PreviousRelease — and the gate
that makes it safe to run, rollback_launch.py, are tested in
test_rollback_launch.py. The real hub reading a restored directory is
exercised by internal/hub/rollback_guard_test.go.
"""

import datetime
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
TOOL = os.path.join(HERE, "rollback_guard.py")
sys.path.insert(0, HERE)
import rollback_guard  # noqa: E402

EXIT_OK, EXIT_FAILED, EXIT_REFUSED, EXIT_APPLY_NEEDED = 0, 1, 2, 3
NOW = datetime.datetime(2026, 12, 31, 12, 0, 0, tzinfo=datetime.timezone.utc)
T0 = "2026-12-31T12:00:00Z"
DAY = datetime.timedelta(days=1)


def run(*args, **kw):
    proc = subprocess.run([sys.executable, "-B", TOOL] + list(args), capture_output=True, text=True, **kw)
    return proc.returncode, proc.stdout + proc.stderr


def rfc(dt):
    return dt.strftime("%Y-%m-%dT%H:%M:%SZ")


def load(path):
    with open(path, "r", encoding="utf-8") as fh:
        return json.load(fh)


def read_text(path):
    with open(path, "r", encoding="utf-8") as fh:
        return fh.read()


def mcast(visibility=None, text="hello"):
    header = {"version": 3, "format": "mcast", "mud": "gamma", "broadcaster": "loud", "title": "Loud"}
    if visibility:
        header["visibility"] = visibility
    return json.dumps(header) + "\n" + json.dumps([0, "o", text + "\n"]) + "\n"


def clip_record(clip_id, unlisted=False, title="A clip", created=T0):
    rec = {"clip_id": clip_id, "stream_id": "s-" + clip_id, "mud": "gamma", "broadcaster": "loud",
           "broadcaster_type": "human", "title": title, "duration_ms": 1000, "frame_count": 1,
           "file_path": "", "created_at": created}
    if unlisted:
        rec["unlisted"] = True
    return rec


def legacy(kind, target, at=T0, reason="note", by="zach"):
    """A version 1 record: only the fields a release without retention has."""
    return {"kind": kind, "target": target, "reason": reason, "by": by, "at": at}


def block(kind, target, at=T0, **extra):
    rec = {"kind": kind, "target": target, "reason": "note", "by": "zach", "at": at, "state": "active"}
    rec.update(extra)
    return rec


class DataDir(object):
    """A hub data directory with the files this release writes."""

    def __init__(self, root):
        self.path = os.path.join(root, "data")
        os.makedirs(os.path.join(self.path, "clips"))
        os.makedirs(os.path.join(self.path, "operator"))

    def write_directory(self, muds, clips):
        path = os.path.join(self.path, "directory.json")
        if muds is None and clips is None:
            return
        with open(path, "w", encoding="utf-8") as fh:
            json.dump({"version": 1, "muds": muds or {}, "clips": clips or {}}, fh, indent=2)
        os.chmod(path, 0o600)

    def write_blocks(self, version, blocks, lifted=None):
        doc = {"version": version, "blocks": blocks}
        if lifted is not None:
            doc["lifted"] = lifted
        with open(os.path.join(self.path, "blocks.json"), "w", encoding="utf-8") as fh:
            json.dump(doc, fh, indent=2)
        os.chmod(os.path.join(self.path, "blocks.json"), 0o600)

    def write_media(self, clip_id, visibility=None, card=False):
        name = os.path.join(self.path, "clips", clip_id + ".mcast")
        with open(name, "w", encoding="utf-8") as fh:
            fh.write(mcast(visibility))
        if card:
            with open(os.path.join(self.path, "clips", clip_id + ".card.png"), "wb") as fh:
                fh.write(b"\x89PNG fake card " + clip_id.encode())

    def read(self, name):
        with open(os.path.join(self.path, name), "r", encoding="utf-8") as fh:
            return json.load(fh)

    def exists(self, rel):
        return os.path.lexists(os.path.join(self.path, rel))

    def digest(self, rel):
        with open(os.path.join(self.path, rel), "rb") as fh:
            return hashlib.sha256(fh.read()).hexdigest()

    def quarantines(self):
        root = os.path.join(self.path, "rollback-guard")
        return sorted(os.path.join(root, n) for n in os.listdir(root)) if os.path.isdir(root) else []

    def snapshot(self):
        out = {}
        for dirpath, _, files in os.walk(self.path):
            for f in files:
                full = os.path.join(dirpath, f)
                out[os.path.relpath(full, self.path)] = self.digest(os.path.relpath(full, self.path))
        return out


def typical(d):
    """One public clip, two unlisted clips (one with a cached card), two listings (one pending),
    and a version 2 blocks.json with every kind of record."""
    d.write_directory(
        muds={
            "gamma": {"slug": "gamma", "domain": "gamma.example", "name": "Gamma", "verified": True,
                      "supports_mudcast": True, "status": "listed", "last_broadcast_at": "2026-12-30T10:00:00Z",
                      "updated_at": T0},
            "delta": {"slug": "delta", "name": "Delta", "status": "pending", "updated_at": T0},
        },
        clips={"pub1": clip_record("pub1", False, "Loud"), "hid1": clip_record("hid1", True, "Quiet"),
               "hid2": clip_record("hid2", True, "Quieter")},
    )
    d.write_media("pub1")
    d.write_media("hid1", visibility="unlisted", card=True)
    d.write_media("hid2", visibility="unlisted")
    d.write_blocks(2, blocks=[
        block("stream", "perm-1"),                                                   # in force, permanent
        block("broadcaster", "spammy", expires_at=rfc(NOW + 7 * DAY)),               # in force, time-limited
        block("stream", "stale-1", expires_at=rfc(NOW - DAY)),                       # expired, not yet swept
        block("broadcaster", "forgiven", state="lifted", lifted_at=rfc(NOW - DAY),   # hand-lifted, left in blocks
              lifted_by="grace"),
    ], lifted=[
        block("broadcaster", "mallory", state="lifted", lifted_at=rfc(NOW - 2 * DAY), lifted_by="grace",
              purge_at=rfc(NOW + 88 * DAY)),
        block("stream", "old-1", state="expired", expires_at=rfc(NOW - 10 * DAY), lifted_at=rfc(NOW - 10 * DAY),
              purge_at=rfc(NOW + 80 * DAY)),
    ])
    return d


class LegacyHub(object):
    """A release without unlisted visibility, block retention or the listing lifecycle."""

    class Refused(Exception):
        pass

    def __init__(self, data_dir):
        self.dir = data_dir
        dpath = os.path.join(data_dir, "directory.json")
        self.directory = load(dpath) if os.path.exists(dpath) else {"version": 1, "muds": {}, "clips": {}}
        for rec in self.directory["clips"].values():
            rec.pop("unlisted", None)                      # no such field: dropped at load
        for rec in self.directory["muds"].values():
            for key in ("last_broadcast_at", "declaration_checked_at", "declaration_failures",
                        "declaration_needs_review", "created_at", "reviewed_by", "reviewed_at"):
                rec.pop(key, None)                         # same
            rec.pop("status", None)                        # every listing is public to this release
        bpath = os.path.join(data_dir, "blocks.json")
        if not os.path.exists(bpath):
            self.blocks = []
        else:
            doc = load(bpath)
            if doc.get("version") != 1:
                raise self.Refused("hub: block store version %s not supported" % doc.get("version"))
            # Every record in `blocks` is a permanent block; `lifted` has no field to land in.
            self.blocks = [{k: b[k] for k in ("kind", "target", "reason", "by", "at") if k in b} for b in doc["blocks"]]

    def list_clips(self):
        return sorted(self.directory["clips"])

    def list_muds(self):
        """Every MUD record this release publishes: it has no lifecycle, so every record it has is listed."""
        return sorted(self.directory["muds"])

    def file_mud(self, rec):
        """A public verification under this release: it files the record and publishes it (no review step)."""
        rec = dict(rec)
        rec.pop("status", None)
        self.directory["muds"][rec["slug"]] = rec
        self.write()

    def clip_page(self, clip_id):
        return os.path.exists(os.path.join(self.dir, "clips", clip_id + ".mcast"))

    def enforced(self, kind, target):
        return any(b["kind"] == kind and b["target"] == target for b in self.blocks)

    def lift(self, kind, target):
        self.blocks = [b for b in self.blocks if not (b["kind"] == kind and b["target"] == target)]
        self.write()

    def put(self, kind, target, reason, by, at):
        self.blocks = [b for b in self.blocks if not (b["kind"] == kind and b["target"] == target)]
        self.blocks.append({"kind": kind, "target": target, "reason": reason, "by": by, "at": at})
        self.write()

    def save_clip(self, rec):
        self.directory["clips"][rec["clip_id"]] = rec
        self.write()

    def write(self):
        with open(os.path.join(self.dir, "blocks.json"), "w", encoding="utf-8") as fh:
            json.dump({"version": 1, "blocks": self.blocks}, fh, indent=2)   # lifted: never written
        with open(os.path.join(self.dir, "directory.json"), "w", encoding="utf-8") as fh:
            json.dump(self.directory, fh, indent=2)                           # unlisted: never written


class FakeProc(object):
    """A /proc tree with just the processes a test wants."""

    def __init__(self, root):
        self.root = os.path.join(root, "proc")
        os.makedirs(self.root)

    def add(self, pid, argv, cwd="/"):
        d = os.path.join(self.root, str(pid))
        os.makedirs(d)
        with open(os.path.join(d, "cmdline"), "wb") as fh:
            fh.write(b"\0".join(a.encode() for a in argv) + b"\0")
        os.symlink(cwd, os.path.join(d, "cwd"))


class RollbackGuardTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="rollback-guard-test-")
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.d = DataDir(self.tmp)

    # ------------------------------------------------------------ plan

    def test_plan_clean_directory(self):
        self.d.write_directory(muds={"gamma": {"slug": "gamma", "status": "listed"}}, clips={"pub1": clip_record("pub1")})
        self.d.write_media("pub1")
        self.d.write_blocks(1, blocks=[block("stream", "perm-1")])
        code, out = run("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("an older release would misread nothing here", out)
        self.assertIn("may start on this data directory as it is", out)
        self.assertEqual(self.d.quarantines(), [], "plan must not create anything")

    def test_plan_missing_files_are_clean(self):
        code, out = run("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("directory.json: absent", out)
        self.assertIn("blocks.json: absent", out)

    def test_plan_reports_every_hazard(self):
        typical(self.d)
        before = self.d.snapshot()
        code, out = run("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertEqual(self.d.snapshot(), before, "plan is read-only")
        for needle in ("2 unlisted", "list 2 unlisted clip(s)", "enforce 4 lifted or expired record(s)",
                       "keep 1 time-limited block(s) past their expiry", "publish 1 pending or hidden listing(s)",
                       "blocks.json: version 2; 2 in force (1 time-limited), 4 retained record(s)"):
            self.assertIn(needle, out)
        self.assertNotIn("Quiet", out, "clip titles of unlisted clips are not printed")

    def test_plan_refuses_unknown_blocks_version(self):
        self.d.write_blocks(4, blocks=[])
        code, out = run("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("version 4", out)

    def test_plan_refuses_corrupt_files(self):
        with open(os.path.join(self.d.path, "directory.json"), "w") as fh:
            fh.write("{not json")
        code, out = run("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("cannot be read", out)

    # ------------------------------------------------------------ apply

    def test_apply_quarantines_clips_history_and_writes_version_1(self):
        typical(self.d)
        original_directory = self.d.read("directory.json")
        original_blocks = self.d.read("blocks.json")
        hid1_digest = self.d.digest("clips/hid1.mcast")
        card_digest = self.d.digest("clips/hid1.card.png")
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        qs = self.d.quarantines()
        self.assertEqual(len(qs), 1, out)
        q = qs[0]

        # Live directory.json: only the public clip and the listed MUD record. The pending
        # listing is out too: the older release lists every record it has.
        after = self.d.read("directory.json")
        self.assertEqual(sorted(after["clips"]), ["pub1"])
        self.assertEqual(sorted(after["muds"]), ["gamma"])
        self.assertEqual(after["muds"], {"gamma": original_directory["muds"]["gamma"]})
        self.assertEqual(after["version"], 1)
        self.assertFalse(self.d.exists("clips/hid1.mcast"))
        self.assertFalse(self.d.exists("clips/hid1.card.png"))
        self.assertFalse(self.d.exists("clips/hid2.mcast"))
        self.assertTrue(self.d.exists("clips/pub1.mcast"))
        # Live blocks.json: version 1, in force only, legacy fields only.
        b = self.d.read("blocks.json")
        self.assertEqual(b, {"version": 1, "blocks": [legacy("stream", "perm-1"), legacy("broadcaster", "spammy")]})
        # The quarantine holds everything, verbatim and hashed.
        manifest = load(os.path.join(q, "manifest.json"))
        self.assertTrue(manifest["complete"])
        self.assertIsNone(manifest["restored_at"])
        self.assertEqual(manifest["data_dir"], os.path.realpath(self.d.path))
        self.assertEqual(load(os.path.join(q, "directory.json.orig")), original_directory)
        self.assertEqual(load(os.path.join(q, "blocks.json.orig")), original_blocks)
        self.assertEqual([c["clip_id"] for c in manifest["clips"]], ["hid1", "hid2"])
        self.assertEqual([c["record"]["title"] for c in manifest["clips"]], ["Quiet", "Quieter"])
        self.assertEqual(manifest["clips"][0]["files"], ["clips/hid1.mcast", "clips/hid1.card.png"])
        self.assertEqual(manifest["blocks_history"], [
            dict(block("stream", "stale-1", expires_at=rfc(NOW - DAY)), state="expired", lifted_at=rfc(NOW - DAY),
                 purge_at=rfc(NOW + 89 * DAY)),
            block("broadcaster", "forgiven", state="lifted", lifted_at=rfc(NOW - DAY), lifted_by="grace"),
            block("broadcaster", "mallory", state="lifted", lifted_at=rfc(NOW - 2 * DAY), lifted_by="grace", purge_at=rfc(NOW + 88 * DAY)),
            block("stream", "old-1", state="expired", expires_at=rfc(NOW - 10 * DAY), lifted_at=rfc(NOW - 10 * DAY), purge_at=rfc(NOW + 80 * DAY)),
        ])
        self.assertEqual(manifest["lift_by"], [{"kind": "broadcaster", "target": "spammy", "expires_at": rfc(NOW + 7 * DAY), "by": "zach"}])
        # The pending listing, verbatim with its slug, in the manifest.
        self.assertEqual(manifest["listings"], [{"slug": "delta", "record": original_directory["muds"]["delta"]}])
        self.assertNotIn("accept_listing_status", manifest, "no listing decision is recorded: there is none to make")
        with open(os.path.join(q, "clips", "hid1.mcast"), "rb") as fh:
            self.assertEqual(hashlib.sha256(fh.read()).hexdigest(), hid1_digest)
        with open(os.path.join(q, "clips", "hid1.card.png"), "rb") as fh:
            self.assertEqual(hashlib.sha256(fh.read()).hexdigest(), card_digest)
        for rel, digest in manifest["files"].items():
            with open(os.path.join(q, rel), "rb") as fh:
                self.assertEqual(hashlib.sha256(fh.read()).hexdigest(), digest, rel)
        self.assertEqual(manifest["files"]["clips/hid1.mcast"], hid1_digest, "the .mcast keeps its unlisted header, byte for byte")
        self.assertIn('"visibility": "unlisted"', read_text(os.path.join(q, "clips", "hid1.mcast")).splitlines()[0])
        self.assertIn("LIFT BY HAND at %s: broadcaster spammy" % rfc(NOW + 7 * DAY), out)
        self.assertIn("hidden for the older release (back in their state after restore): delta (pending)", out)
        self.assertIn("restore --data-dir %s --from %s --yes" % (os.path.realpath(self.d.path), q), out)
        # Permissions: the rewritten files keep the hub's mode; the quarantine is private.
        self.assertEqual(oct(os.stat(os.path.join(self.d.path, "directory.json")).st_mode & 0o777), "0o600")
        self.assertEqual(oct(os.stat(os.path.join(self.d.path, "blocks.json")).st_mode & 0o777), "0o600")
        self.assertEqual(oct(os.stat(q).st_mode & 0o777), "0o700")
        self.assertEqual(oct(os.stat(os.path.join(q, "manifest.json")).st_mode & 0o777), "0o600")

    def test_older_release_model_serves_nothing_unlisted_after_apply(self):
        typical(self.d)
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        legacy = LegacyHub(self.d.path)
        # Clips: the list has no unlisted clip, and nothing serves one by id.
        self.assertEqual(legacy.list_clips(), ["pub1"])
        for clip_id in ("hid1", "hid2"):
            self.assertFalse(legacy.clip_page(clip_id), clip_id)
        # Listings: the pending one is not there to publish; the listed one stays.
        self.assertEqual(legacy.list_muds(), ["gamma"])
        # Blocks: only in-force blocks; expired and lifted records are not enforced.
        self.assertTrue(legacy.enforced("stream", "perm-1"))
        self.assertTrue(legacy.enforced("broadcaster", "spammy"))
        for kind, target in (("stream", "stale-1"), ("broadcaster", "forgiven"), ("broadcaster", "mallory"), ("stream", "old-1")):
            self.assertFalse(legacy.enforced(kind, target), target)
        # The older release writes (a lift, a new block, a new clip): whatever it drops was
        # already out of the live files, so nothing unlisted or retained can be lost.
        legacy.lift("broadcaster", "spammy")
        legacy.put("stream", "new-1", "spam", "zach", rfc(NOW + DAY))
        legacy.save_clip(clip_record("newc", False, "New"))
        self.d.write_media("newc")
        q = self.d.quarantines()[0]
        manifest = load(os.path.join(q, "manifest.json"))
        for rel, digest in manifest["files"].items():
            with open(os.path.join(q, rel), "rb") as fh:
                self.assertEqual(hashlib.sha256(fh.read()).hexdigest(), digest, rel)
        # Control: the same model on the UNQUARANTINED directory misbehaves as documented.
        fresh = DataDir(tempfile.mkdtemp(prefix="rollback-guard-ctl-", dir=self.tmp))
        typical(fresh)
        with self.assertRaises(LegacyHub.Refused):
            LegacyHub(fresh.path)  # THIS model refuses version 2 — the real previous binary does not (§32 F2)
        # Had the file been version 1 with these records, it would have misread them:
        fresh.write_blocks(1, blocks=load(os.path.join(fresh.path, "blocks.json"))["blocks"])
        bad = LegacyHub(fresh.path)
        self.assertEqual(bad.list_clips(), ["hid1", "hid2", "pub1"])
        self.assertEqual(bad.list_muds(), ["delta", "gamma"], "without apply the older release publishes the pending listing")
        self.assertTrue(bad.clip_page("hid1"))
        self.assertTrue(bad.enforced("broadcaster", "forgiven"))
        self.assertTrue(bad.enforced("stream", "stale-1"))
        bad.lift("stream", "perm-1")
        after = load(os.path.join(fresh.path, "directory.json"))
        self.assertNotIn("unlisted", after["clips"]["hid1"], "the older release strips the flag on write")

    def test_apply_without_yes_changes_nothing(self):
        typical(self.d)
        before = self.d.snapshot()
        code, out = run("apply", "--data-dir", self.d.path, "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertIn("re-run with --yes", out)
        self.assertEqual(self.d.snapshot(), before)

    def test_apply_refuses_time_limited_blocks_until_accepted(self):
        self.d.write_blocks(2, blocks=[block("stream", "perm-1"), block("broadcaster", "spammy", expires_at=rfc(NOW + 7 * DAY))])
        code, out = run("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertIn("DECISION NEEDED", out)
        self.assertIn("1 time-limited block(s) in force", out)
        self.assertEqual(self.d.read("blocks.json")["version"], 2, "nothing written")
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual([b["target"] for b in self.d.read("blocks.json")["blocks"]], ["perm-1", "spammy"])
        self.assertNotIn("expires_at", json.dumps(self.d.read("blocks.json")))

    def test_apply_quarantines_pending_and_hidden_listings_by_default(self):
        # Fail closed: no flag, no decision. A hidden listing, a pending one and a record with
        # no status at all (pre-lifecycle: this release reads it as pending) all leave
        # directory.json for the older release; the listed one stays, untouched.
        self.d.write_blocks(2, blocks=[block("stream", "perm-1")])
        muds = {
            "gamma": {"slug": "gamma", "name": "Gamma", "status": "listed", "updated_at": T0},
            "delta": {"slug": "delta", "name": "Delta", "status": "hidden", "reviewed_by": "zach", "updated_at": T0},
            "epsilon": {"slug": "epsilon", "name": "Epsilon", "status": "pending", "updated_at": T0},
            "zeta": {"slug": "zeta", "name": "Zeta", "updated_at": T0},
            "eta": {"slug": "eta", "name": "Eta", "status": "bogus", "updated_at": T0},
        }
        self.d.write_directory(muds=muds, clips={})
        before = self.d.snapshot()
        code, out = run("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertEqual(self.d.snapshot(), before)
        self.assertIn("4 not listed", out)
        for needle in ("delta (hidden)", "epsilon (pending)", "zeta (pending)", "eta (pending)"):
            self.assertIn("not listed: %s — quarantined by apply, absent for the older release" % needle, out)
        code, out = run("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertNotIn("DECISION NEEDED", out, "a pending or hidden listing is not a decision: it is never published")
        after = self.d.read("directory.json")
        self.assertEqual(after["muds"], {"gamma": muds["gamma"]}, "only the listed record stays")
        manifest = load(os.path.join(self.d.quarantines()[0], "manifest.json"))
        self.assertEqual(manifest["listings"], [{"slug": s, "record": muds[s]} for s in ("delta", "epsilon", "eta", "zeta")])
        self.assertEqual(load(os.path.join(self.d.quarantines()[0], "directory.json.orig"))["muds"], muds,
                         "the pre-rollback copy keeps every record as it was")
        self.assertEqual(LegacyHub(self.d.path).list_muds(), ["gamma"])
        # The flag that used to accept publication is gone: an older one-liner stops, changes nothing.
        before = self.d.snapshot()
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-listing-status")
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("unrecognized arguments", out)
        self.assertEqual(self.d.snapshot(), before)
        # Restore puts all four back exactly as they were, in their states.
        code, out = run("restore", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("put back 4 pending or hidden listing(s) verbatim", out)
        self.assertEqual(self.d.read("directory.json")["muds"], muds)
        self.assertEqual(load(os.path.join(self.d.quarantines()[0], "manifest.json"))["restore_summary"]["listings_restored"],
                         ["delta", "epsilon", "eta", "zeta"])

    def test_apply_leaves_a_directory_with_only_listed_listings_alone(self):
        self.d.write_blocks(2, blocks=[block("stream", "perm-1")])
        self.d.write_directory(muds={"gamma": {"slug": "gamma", "status": "listed"},
                                     "delta": {"slug": "delta", "status": "LISTED"}}, clips={})
        code, out = run("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        # Exactly "listed" counts; an upper-case status is not this release's listed (it reads as pending).
        self.assertEqual(sorted(self.d.read("directory.json")["muds"]), ["gamma"])

    def test_apply_is_idempotent_and_clean_afterwards(self):
        typical(self.d)
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        before = self.d.snapshot()
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("may start on this data directory as it is", out)
        self.assertEqual(len(self.d.quarantines()), 1)
        self.assertEqual({k: v for k, v in self.d.snapshot().items() if not k.startswith("rollback-guard")},
                         {k: v for k, v in before.items() if not k.startswith("rollback-guard")})
        code, out = run("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_OK, out)

    def test_running_servers_sorts_pids_numerically(self):
        proc = FakeProc(self.tmp)
        for pid in (10, 4, 1):
            proc.add(pid, ["mudcast-server", "-data-dir", self.d.path], cwd="/")
        with mock.patch.object(rollback_guard.os, "listdir", return_value=["10", "4", "1"]):
            self.assertEqual(rollback_guard.running_servers(self.d.path, proc.root), [1, 4, 10])

    def test_apply_refuses_a_running_hub(self):
        typical(self.d)
        proc = FakeProc(self.tmp)
        proc.add(1, ["mudcast-server", "-addr", "127.0.0.1:8787", "-data-dir", self.d.path, "-production"], cwd="/")
        proc.add(2, ["mudcast-server", "-data-dir=/somewhere/else"], cwd="/")
        proc.add(3, ["vim", "mudcast-server", self.d.path], cwd="/")
        before = self.d.snapshot()
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks", "--proc-root", proc.root)
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("mudcast-server (pid 1) is running", out)
        self.assertEqual(self.d.snapshot(), before)
        # Without --yes it is only a plan, so a running hub does not block it.
        code, out = run("apply", "--data-dir", self.d.path, "--proc-root", proc.root)
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        code, out = run("plan", "--data-dir", self.d.path, "--proc-root", proc.root)
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        # The relative default (-data-dir absent means ./data under the process cwd).
        proc.add(4, ["mudcast-server"], cwd=self.tmp)
        code, out = run("apply", "--data-dir", os.path.join(self.tmp, "data"), "--yes", "--proc-root", proc.root)
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("pid 1, 4", out)
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks",
                        "--proc-root", proc.root, "--skip-process-check")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("process check skipped", out)

    def test_apply_treats_header_only_and_orphan_media_as_unlisted(self):
        # A public-looking record whose file header says unlisted (inconsistent) and an orphan
        # unlisted file without any record: both are quarantined, fail safe.
        self.d.write_directory(muds={}, clips={"odd1": clip_record("odd1", False), "pub1": clip_record("pub1")})
        self.d.write_media("pub1")
        self.d.write_media("odd1", visibility="unlisted")
        orphan = "0123456789ab"
        self.d.write_media(orphan, visibility="unlisted")
        self.d.write_media("fedcba987654")  # a public orphan: left alone (the hub's own sweep handles it)
        code, out = run("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("odd1 (file header says unlisted, record does not)", out)
        self.assertIn("%s (media without a record)" % orphan, out)
        after = self.d.read("directory.json")
        self.assertEqual(sorted(after["clips"]), ["pub1"])
        self.assertEqual(sorted(os.listdir(os.path.join(self.d.path, "clips"))), ["fedcba987654.mcast", "pub1.mcast"])
        manifest = load(os.path.join(self.d.quarantines()[0], "manifest.json"))
        self.assertEqual([c["clip_id"] for c in manifest["clips"]], ["odd1", orphan])
        self.assertIsNone(manifest["clips"][1]["record"])
        self.assertTrue(os.path.exists(os.path.join(self.d.quarantines()[0], "clips", orphan + ".mcast")))

    def test_apply_refuses_an_unfinished_quarantine(self):
        typical(self.d)
        q = os.path.join(self.d.path, "rollback-guard", "20261231T120000Z-abc123")
        os.makedirs(q)
        with open(os.path.join(q, "directory.json.orig"), "w") as fh:
            fh.write("{}")
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("unfinished apply", out)
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes")
        self.assertEqual(code, EXIT_REFUSED, out)

    def test_apply_leaves_a_v1_blocks_file_with_history_in_blocks_alone(self):
        # Version 1 but a closed record sits in `blocks` (the documented hand-edit): still quarantined,
        # and the file is rewritten as version 1 with the in-force records only.
        self.d.write_blocks(1, blocks=[block("stream", "perm-1"), dict(block("stream", "gone"), state="lifted", lifted_at=rfc(NOW - DAY), lifted_by="grace")])
        code, out = run("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(self.d.read("blocks.json"), {"version": 1, "blocks": [legacy("stream", "perm-1")]})
        self.assertEqual(load(os.path.join(self.d.quarantines()[0], "manifest.json"))["blocks_history"][0]["target"], "gone")

    def test_apply_missing_directory_json_with_media(self):
        self.d.write_media("0123456789ab", visibility="unlisted")
        code, out = run("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertFalse(self.d.exists("clips/0123456789ab.mcast"))
        self.assertTrue(os.path.exists(os.path.join(self.d.quarantines()[0], "clips", "0123456789ab.mcast")))
        self.assertFalse(self.d.exists("directory.json"))

    # ------------------------------------------------------------ restore

    def apply_typical(self):
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        return self.d.quarantines()[0]

    def test_restore_round_trip_after_an_older_release_ran(self):
        typical(self.d)
        original_directory = self.d.read("directory.json")
        original_blocks = self.d.read("blocks.json")
        hid1_digest = self.d.digest("clips/hid1.mcast")
        q = self.apply_typical()

        # The older release runs for a while: a new public clip, a new block, one lift, one re-PUT.
        old = LegacyHub(self.d.path)
        old.save_clip(clip_record("newc", False, "New"))
        self.d.write_media("newc")
        old.put("stream", "new-1", "spam", "zach", rfc(NOW + DAY))
        old.lift("stream", "perm-1")
        old.put("broadcaster", "spammy", "again", "zach", rfc(NOW + 2 * DAY))   # re-PUT: the old release stores no expiry
        before_restore = self.d.snapshot()

        code, out = run("restore", "--data-dir", self.d.path, "--from", q)
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("re-run with --yes", out)
        self.assertEqual(self.d.snapshot(), before_restore)
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("put back 1 pending or hidden listing(s) verbatim", out)
        self.assertIn("1 listing(s) apply took out are back verbatim in their state: delta", out)

        # Clips: the quarantined records are back verbatim next to the new one; media byte-identical.
        after = self.d.read("directory.json")
        self.assertEqual(after["clips"], dict(original_directory["clips"], newc=clip_record("newc", False, "New")))
        self.assertEqual(after["muds"], original_directory["muds"], "the pending listing is back as it was; the listed one has its fields back")
        self.assertEqual(self.d.digest("clips/hid1.mcast"), hid1_digest)
        self.assertTrue(self.d.exists("clips/hid1.card.png"))
        self.assertTrue(self.d.exists("clips/newc.mcast"))
        # Blocks: version 2 again. The lift and the re-PUT the operator made stand; the lifted block
        # that vanished is recorded as lifted; the history is back verbatim; the re-PUT stays permanent.
        b = self.d.read("blocks.json")
        self.assertEqual(b["version"], 2)
        by_target = {r["target"]: r for r in b["blocks"]}
        self.assertEqual(sorted(by_target), ["new-1", "spammy"])
        self.assertEqual(by_target["spammy"], legacy("broadcaster", "spammy", at=rfc(NOW + 2 * DAY), reason="again"))
        self.assertNotIn("expires_at", by_target["spammy"], "a re-PUT under the older release is a new permanent decision")
        history = {r["target"]: r for r in b["lifted"]}
        self.assertEqual(sorted(history), ["forgiven", "mallory", "old-1", "perm-1", "stale-1"])
        self.assertEqual(history["mallory"], original_blocks["lifted"][0])
        self.assertEqual(history["old-1"], original_blocks["lifted"][1])
        self.assertEqual(history["stale-1"]["state"], "expired")
        self.assertEqual(history["forgiven"]["lifted_by"], "grace")
        self.assertEqual(history["perm-1"]["state"], "lifted")
        self.assertEqual(history["perm-1"]["lifted_by"], "rollback-guard")
        self.assertEqual(history["perm-1"]["reason"], "note")
        # The quarantine is marked restored and still intact.
        manifest = load(os.path.join(q, "manifest.json"))
        self.assertIsNotNone(manifest["restored_at"])
        self.assertEqual(manifest["restore_summary"]["reput_meanwhile"], ["spammy"])
        self.assertEqual(manifest["restore_summary"]["lifted_meanwhile"], ["perm-1"])
        self.assertEqual(manifest["restore_summary"]["listings_restored"], ["delta"])
        self.assertEqual(manifest["restore_summary"]["listings_refilled_meanwhile"], [])
        code, out = run("verify", "--from", q)
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("intact", out)
        # Restoring twice is a no-op.
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("already restored", out)
        self.assertEqual(self.d.read("blocks.json"), b)

    def test_restore_reattaches_an_expiry_that_passed_during_the_window(self):
        # Applied while the block still had time; by restore the original expiry has passed.
        # The older release kept it as permanent the whole time. restore gives the record its
        # expiry back, so this release records it as expired at start (purge 90 days after
        # the expiry), and the output says so.
        self.d.write_blocks(2, blocks=[block("broadcaster", "spammy", expires_at=rfc(NOW + 7 * DAY))])
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        q = self.d.quarantines()[0]
        self.d.write_blocks(1, blocks=[legacy("broadcaster", "spammy")])
        later = rfc(NOW + 10 * DAY)
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes", "--now", later)
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("re-attach the expiry of 1 time-limited block(s) (1 already past)", out)
        self.assertIn("expired at %s while the older release kept it" % rfc(NOW + 7 * DAY), out)
        rec = self.d.read("blocks.json")["blocks"][0]
        self.assertEqual(rec["state"], "active")
        self.assertEqual(rec["expires_at"], rfc(NOW + 7 * DAY))

    def test_apply_records_an_expired_unswept_block_as_expired(self):
        # Active in the file but past its expiry (the sweep had not run): quarantined in the
        # form the sweep would have written, never as something an older binary enforces.
        self.d.write_blocks(2, blocks=[block("stream", "stale-1", expires_at=rfc(NOW - DAY))])
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(self.d.read("blocks.json"), {"version": 1, "blocks": []})
        hist = load(os.path.join(self.d.quarantines()[0], "manifest.json"))["blocks_history"]
        self.assertEqual(hist, [dict(block("stream", "stale-1", expires_at=rfc(NOW - DAY)), state="expired",
                                     lifted_at=rfc(NOW - DAY), purge_at=rfc(NOW + 89 * DAY))])
        # restore puts it back as the expired record it is.
        code, out = run("restore", "--data-dir", self.d.path, "--yes", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(self.d.read("blocks.json")["lifted"], hist)

    def test_restore_records_a_hand_lifted_expired_block_as_expired_at_its_expiry(self):
        # apply kept three time-limited blocks as permanent (LIFT BY HAND). During the window
        # the operator lifts one after its expiry (as instructed), one before its expiry, and
        # the fourth runs on untouched. The one lifted after its expiry is the expired record
        # the hub's own sweep would have written — purge 90 days after the EXPIRY, not after
        # the lift or the restore — whatever day the operator got to it; the one lifted early
        # is lifted at restore time, the only time the tool knows; the untouched one gets its
        # expiry re-attached as before.
        self.d.write_blocks(2, blocks=[
            block("broadcaster", "late-lift", expires_at=rfc(NOW + 2 * DAY)),
            block("broadcaster", "early-lift", expires_at=rfc(NOW + 40 * DAY)),
            block("stream", "untouched", expires_at=rfc(NOW + 2 * DAY)),
            block("stream", "perm-1"),
        ])
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        q = self.d.quarantines()[0]
        self.assertEqual(sorted(item["target"] for item in load(os.path.join(q, "manifest.json"))["lift_by"]),
                         ["early-lift", "late-lift", "untouched"])
        # Ten days on, the older release's file: late-lift and early-lift are gone (hand-lifts),
        # untouched and perm-1 remain as permanent records.
        later = NOW + 10 * DAY
        self.d.write_blocks(1, blocks=[legacy("stream", "untouched"), legacy("stream", "perm-1")])
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes", "--now", rfc(later))
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("record 1 block(s) lifted meanwhile, 1 as expired at their original expiry (lifted by hand after it)", out)
        self.assertIn("re-attach the expiry of 1 time-limited block(s) (1 already past)", out)
        self.assertIn("block broadcaster late-lift passed its expiry at %s during the rollback window and was lifted before restore"
                      % rfc(NOW + 2 * DAY), out)
        b = self.d.read("blocks.json")
        self.assertEqual(b["version"], 2)
        self.assertEqual(sorted(r["target"] for r in b["blocks"]), ["perm-1", "untouched"])
        history = {r["target"]: r for r in b["lifted"]}
        self.assertEqual(sorted(history), ["early-lift", "late-lift"])
        self.assertEqual(history["late-lift"], dict(
            block("broadcaster", "late-lift", expires_at=rfc(NOW + 2 * DAY)),
            state="expired", lifted_at=rfc(NOW + 2 * DAY), purge_at=rfc(NOW + 92 * DAY)))
        self.assertNotIn("lifted_by", history["late-lift"], "an expired record has no lifter")
        self.assertEqual(history["early-lift"]["state"], "lifted")
        self.assertEqual(history["early-lift"]["lifted_at"], rfc(later))
        self.assertEqual(history["early-lift"]["lifted_by"], "rollback-guard")
        self.assertEqual(history["early-lift"]["expires_at"], rfc(NOW + 40 * DAY), "the lift before expiry keeps the original expiry on record")
        self.assertEqual(rollback_guard.purge_date_of(history["early-lift"]), later + 90 * DAY)
        self.assertEqual(len(b["lifted"]), 2, "no duplicate history record")
        summary = load(os.path.join(q, "manifest.json"))["restore_summary"]
        self.assertEqual(summary["expired_meanwhile"], ["late-lift"])
        self.assertEqual(summary["lifted_meanwhile"], ["early-lift"])
        self.assertEqual(summary["expired_on_restore"], ["untouched"])

    def test_restore_does_not_create_directory_json_for_orphan_media_alone(self):
        # No directory.json, an unlisted orphan .mcast, and retained block history: restore
        # puts the media back where it was and the history into blocks.json, and must not
        # conjure a directory.json the hub never had.
        self.d.write_media("0123456789ab", visibility="unlisted")
        self.d.write_blocks(2, blocks=[block("stream", "perm-1")], lifted=[
            block("broadcaster", "mallory", state="lifted", lifted_at=rfc(NOW - 2 * DAY), lifted_by="grace")])
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        q = self.d.quarantines()[0]
        self.assertFalse(self.d.exists("directory.json"))
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("put back 1 clip(s)", out)
        self.assertTrue(self.d.exists("clips/0123456789ab.mcast"))
        self.assertFalse(self.d.exists("directory.json"))
        b = self.d.read("blocks.json")
        self.assertEqual(b["version"], 2)
        self.assertEqual([r["target"] for r in b["lifted"]], ["mallory"])
        self.assertEqual([r["target"] for r in b["blocks"]], ["perm-1"])

    def test_restore_conflicts_with_clips_the_older_release_saved(self):
        self.d.write_directory(muds={}, clips={"hid1": clip_record("hid1", True, "Quiet")})
        self.d.write_media("hid1", visibility="unlisted")
        q = self.apply_typical()
        legacy = LegacyHub(self.d.path)
        legacy.save_clip(clip_record("hid1", False, "A different clip with the same id"))
        self.d.write_media("hid1")
        new_digest = self.d.digest("clips/hid1.mcast")
        before = self.d.snapshot()
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes")
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("collide", out)
        self.assertEqual(self.d.snapshot(), before)
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes", "--on-conflict", "keep-new")
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(self.d.read("directory.json")["clips"]["hid1"]["title"], "A different clip with the same id")
        self.assertEqual(self.d.digest("clips/hid1.mcast"), new_digest)
        self.assertTrue(os.path.exists(os.path.join(q, "clips", "hid1.mcast")), "the quarantined copy stays in the quarantine")

    def test_restore_keep_quarantined_replaces_the_new_clip(self):
        self.d.write_directory(muds={}, clips={"hid1": clip_record("hid1", True, "Quiet")})
        self.d.write_media("hid1", visibility="unlisted")
        original = self.d.digest("clips/hid1.mcast")
        q = self.apply_typical()
        LegacyHub(self.d.path).save_clip(clip_record("hid1", False, "Different"))
        self.d.write_media("hid1")
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes", "--on-conflict", "keep-quarantined")
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(self.d.read("directory.json")["clips"]["hid1"]["title"], "Quiet")
        self.assertTrue(self.d.read("directory.json")["clips"]["hid1"]["unlisted"])
        self.assertEqual(self.d.digest("clips/hid1.mcast"), original)

    def test_restore_refuses_a_tampered_quarantine(self):
        self.d.write_directory(muds={}, clips={"hid1": clip_record("hid1", True)})
        self.d.write_media("hid1", visibility="unlisted")
        q = self.apply_typical()
        with open(os.path.join(q, "clips", "hid1.mcast"), "a") as fh:
            fh.write("tampered\n")
        before = self.d.snapshot()
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes")
        self.assertEqual(code, EXIT_FAILED, out)
        self.assertIn("does not match its recorded hash", out)
        self.assertEqual(self.d.snapshot(), before)
        code, out = run("verify", "--from", q)
        self.assertEqual(code, EXIT_FAILED, out)

    def test_restore_keeps_a_listing_filed_again_meanwhile_hidden(self):
        # A hidden listing was quarantined. During the window someone re-submits it through
        # the older release's public verification — which has no review step, so it was
        # published meanwhile. restore keeps the newer record (identity as re-filed) and
        # puts the lifecycle back from the pre-rollback copy: hidden again, never public
        # under this release. Fail closed either way the window went.
        self.d.write_blocks(2, blocks=[block("stream", "perm-1")])
        hidden = {"slug": "delta", "domain": "delta.example", "name": "Delta", "status": "hidden",
                  "reviewed_by": "zach", "reviewed_at": rfc(NOW - 30 * DAY), "created_at": rfc(NOW - 90 * DAY), "updated_at": T0}
        self.d.write_directory(muds={"gamma": {"slug": "gamma", "status": "listed"}, "delta": hidden}, clips={})
        q = self.apply_typical()
        self.assertEqual(LegacyHub(self.d.path).list_muds(), ["gamma"])
        refilled = dict(hidden, name="Delta Reborn", players_online=7, updated_at=rfc(NOW + 3 * DAY))
        LegacyHub(self.d.path).file_mud(refilled)
        self.assertEqual(LegacyHub(self.d.path).list_muds(), ["delta", "gamma"], "published meanwhile: the older release has no review step")
        code, out = run("restore", "--data-dir", self.d.path, "--from", q, "--yes", "--now", rfc(NOW + 5 * DAY))
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("0 pending or hidden listing(s) verbatim (1 filed again meanwhile get their lifecycle back)", out)
        self.assertIn("listing delta was filed again meanwhile (the older release published it, having no review step)", out)
        delta = self.d.read("directory.json")["muds"]["delta"]
        self.assertEqual(delta["status"], "hidden", "hidden again, never public under this release")
        self.assertEqual(delta["reviewed_by"], "zach")
        self.assertEqual(delta["created_at"], hidden["created_at"])
        self.assertEqual((delta["name"], delta["players_online"]), ("Delta Reborn", 7), "the record filed meanwhile stays")
        summary = load(os.path.join(q, "manifest.json"))["restore_summary"]
        self.assertEqual(summary["listings_restored"], [])
        self.assertEqual(summary["listings_refilled_meanwhile"], ["delta"])
        # gamma (listed, never quarantined) gets its dropped lifecycle back too, as before.
        self.assertEqual(sorted(summary["listing_fields_restored"]), ["delta", "gamma"])
        # Nothing else is invented: a slug that was never there is not created.
        self.assertEqual(sorted(self.d.read("directory.json")["muds"]), ["delta", "gamma"])

    def test_restore_without_directory_json_puts_listings_back(self):
        # directory.json went missing during the window (removed by hand): the quarantined
        # listings still come back, in a fresh file, rather than being lost or crashing.
        self.d.write_blocks(2, blocks=[block("stream", "perm-1")])
        self.d.write_directory(muds={"delta": {"slug": "delta", "name": "Delta", "status": "hidden"}}, clips={})
        q = self.apply_typical()
        os.unlink(os.path.join(self.d.path, "directory.json"))
        code, out = run("restore", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(self.d.read("directory.json"), {"version": 1, "muds": {"delta": {"slug": "delta", "name": "Delta", "status": "hidden"}},
                                                         "clips": {}})

    def test_apply_listings_need_no_decision_while_ttl_blocks_still_do(self):
        # The two former decisions are now different in kind: a time-limited block still
        # needs --accept-ttl-blocks; a not-listed listing never needs anything.
        self.d.write_blocks(2, blocks=[block("broadcaster", "spammy", expires_at=rfc(NOW + 7 * DAY))])
        self.d.write_directory(muds={"delta": {"slug": "delta", "status": "hidden"}}, clips={})
        code, out = run("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertIn("DECISION NEEDED  1 time-limited block(s) in force", out)
        self.assertNotIn("listing", out.split("DECISION NEEDED")[1].splitlines()[0])
        self.assertEqual(self.d.read("directory.json")["muds"]["delta"]["status"], "hidden", "nothing written while the decision stands")
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-ttl-blocks")
        self.assertEqual(code, EXIT_OK, out)
        self.assertNotIn("delta", self.d.read("directory.json")["muds"])
        self.assertEqual(load(os.path.join(self.d.quarantines()[0], "manifest.json"))["listings"][0]["slug"], "delta")

    def test_restore_refuses_a_quarantine_from_another_data_dir(self):
        self.d.write_directory(muds={}, clips={"hid1": clip_record("hid1", True)})
        q = self.apply_typical()
        other = DataDir(tempfile.mkdtemp(prefix="rollback-guard-other-", dir=self.tmp))
        code, out = run("restore", "--data-dir", other.path, "--from", q, "--yes")
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("not from this data directory", out)

    def test_restore_without_quarantine_is_refused(self):
        code, out = run("restore", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_REFUSED, out)
        self.assertIn("no quarantine directory", out)

    def test_restore_when_nothing_was_quarantined(self):
        self.d.write_blocks(2, blocks=[block("stream", "perm-1")])
        code, out = run("apply", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        q = self.d.quarantines()[0]
        code, out = run("restore", "--data-dir", self.d.path, "--yes")
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("nothing to put back", out)
        self.assertIsNotNone(load(os.path.join(q, "manifest.json"))["restored_at"])
        self.assertEqual(self.d.read("blocks.json"), {"version": 1, "blocks": [legacy("stream", "perm-1")]})

    # ------------------------------------------------------------ verify

    def test_verify_reports_retention_state(self):
        typical(self.d)
        q = self.apply_typical()
        code, out = run("verify", "--from", q)
        self.assertEqual(code, EXIT_OK, out)
        self.assertIn("clips: 2 (hid1, hid2)", out)
        self.assertIn("listings not listed: 1 (delta (pending))", out)
        self.assertIn("retained block records: 4; time-limited blocks kept as permanent: 1", out)
        self.assertIn("lift-by reminder for the older release: broadcaster spammy at %s" % rfc(NOW + 7 * DAY), out)
        self.assertIn("latest purge date among them: 2027-03-30T12:00:00Z", out)
        self.assertNotIn("(passed:", out)
        self.assertIn("delete the quarantine directory", out)

    # ------------------------------------------------------------ units

    def test_parse_time_accepts_go_formats(self):
        for text, want in (("2026-12-31T12:00:00Z", NOW), ("2026-12-31T12:00:00.123456789Z", NOW.replace(microsecond=123456)),
                           ("2026-12-31T12:00:00+01:00", NOW - datetime.timedelta(hours=1)),
                           ("2026-12-31T12:00:00.5-05:00", NOW + datetime.timedelta(hours=5, microseconds=500000))):
            self.assertEqual(rollback_guard.parse_time(text), want, text)
        self.assertIsNone(rollback_guard.parse_time(""))
        with self.assertRaises(rollback_guard.GuardError):
            rollback_guard.parse_time("yesterday")

    def test_purge_date_of(self):
        self.assertEqual(rollback_guard.purge_date_of({"purge_at": rfc(NOW)}), NOW)
        self.assertEqual(rollback_guard.purge_date_of({"lifted_at": rfc(NOW - DAY)}), NOW - DAY + datetime.timedelta(days=90))
        self.assertIsNone(rollback_guard.purge_date_of({"kind": "stream"}))

    def test_data_dir_of_forms(self):
        self.assertEqual(rollback_guard.data_dir_of(["mudcast-server", "-data-dir", "/v/lib"], "/"), "/v/lib")
        self.assertEqual(rollback_guard.data_dir_of(["mudcast-server", "-data-dir=/v/lib"], "/"), "/v/lib")
        self.assertEqual(rollback_guard.data_dir_of(["mudcast-server"], "/opt/mudcast"), os.path.realpath("/opt/mudcast/data"))
        self.assertEqual(rollback_guard.data_dir_of(["mudcast-server", "-data-dir", "rel/data"], "/opt"), os.path.realpath("/opt/rel/data"))

    def test_running_servers_ignores_other_processes_and_data_dirs(self):
        proc = FakeProc(self.tmp)
        proc.add(10, ["mudcast-server", "-data-dir", self.d.path], cwd="/")
        proc.add(11, ["mudcast-server", "-data-dir", "/elsewhere"], cwd="/")
        proc.add(12, ["mudcast-server-other", "-data-dir", self.d.path], cwd="/")
        proc.add(13, ["tail", "-f", "mudcast-server"], cwd=self.d.path)
        self.assertEqual(rollback_guard.running_servers(self.d.path, proc_root=proc.root), [10])
        self.assertEqual(rollback_guard.running_servers("/elsewhere", proc_root=proc.root), [11])
        self.assertEqual(rollback_guard.running_servers("/nowhere", proc_root=proc.root), [])

    def test_write_file_atomic_keeps_mode_and_replaces_atomically(self):
        path = os.path.join(self.d.path, "blocks.json")
        with open(path, "w") as fh:
            fh.write("old")
        os.chmod(path, 0o640)
        rollback_guard.write_file_atomic(path, b"new", path)
        with open(path) as fh:
            self.assertEqual(fh.read(), "new")
        self.assertEqual(oct(os.stat(path).st_mode & 0o777), "0o640")
        self.assertEqual([n for n in os.listdir(self.d.path) if n.endswith(".tmp")], [])
        # A new file next to a directory gets 0600 with the directory's owner.
        new = os.path.join(self.d.path, "new.json")
        rollback_guard.write_file_atomic(new, b"{}", self.d.path)
        self.assertEqual(oct(os.stat(new).st_mode & 0o777), "0o600")


class PrincipalBlockRollbackTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="rollback-principal-")
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.d = DataDir(self.tmp)
        self.d.write_directory(muds={"gamma": {"slug": "gamma", "status": "listed"}}, clips={})

    def test_principal_quarantine_and_restore_roundtrip(self):
        principal_target = "principal:github:4242"
        self.d.write_blocks(3, blocks=[
            block("broadcaster", principal_target),
            block("broadcaster", "legacyhandle"),
        ])
        before = self.d.read("blocks.json")

        code, out = run("plan", "--data-dir", self.d.path, "--now", rfc(NOW))
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertIn("principal-scoped", out)

        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_APPLY_NEEDED, out)
        self.assertIn("DECISION NEEDED", out)
        self.assertIn("principal-scoped", out)
        self.assertEqual(self.d.read("blocks.json"), before, "unacknowledged apply must write nothing")

        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-principal-blocks", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        live = self.d.read("blocks.json")
        self.assertEqual(live, {"version": 1, "blocks": [legacy("broadcaster", "legacyhandle")]},
                         "legacy v1 file holds only legacy targets; principal target never disguised as a handle")
        # Live data is in the shape apply leaves for the launcher.
        state = rollback_guard.State(self.d.path, NOW)
        self.assertEqual(state.launch_hazards(), [])

        # Model an older handle-only release running on the prepared directory.
        old = LegacyHub(self.d.path)
        self.assertFalse(old.enforced("broadcaster", principal_target))
        self.assertTrue(old.enforced("broadcaster", "legacyhandle"))
        old.write()

        code, out = run("restore", "--data-dir", self.d.path, "--yes", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        restored = self.d.read("blocks.json")
        self.assertEqual(restored["version"], 3)
        by_target = {b["target"]: b for b in restored["blocks"]}
        self.assertEqual(by_target[principal_target]["state"], "active")

        self.assertIn("legacyhandle", by_target)
        self.assertEqual(len(rollback_guard.State(self.d.path, NOW).principal_in_force), 1)

    def test_principal_expiry_during_window_restores_expired_record(self):
        principal_target = "principal:discord:9988"
        self.d.write_blocks(3, blocks=[
            block("broadcaster", principal_target, expires_at=rfc(NOW + 2 * DAY)),
        ])
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-principal-blocks",
                        "--accept-ttl-blocks", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        self.assertEqual(self.d.read("blocks.json")["blocks"], [])

        after_expiry = NOW + 3 * DAY
        code, out = run("restore", "--data-dir", self.d.path, "--yes", "--now", rfc(after_expiry))
        self.assertEqual(code, EXIT_OK, out)
        doc = self.d.read("blocks.json")
        self.assertEqual(doc["version"], 3, "retained principal target still requires version 3")
        self.assertEqual(doc["blocks"], [])
        self.assertEqual(len(doc["lifted"]), 1)
        rec = doc["lifted"][0]
        self.assertEqual(rec["state"], "expired")
        self.assertEqual(rec["lifted_at"], rfc(NOW + 2 * DAY))

    def test_live_v3_after_apply_refused_by_launcher_hazards(self):
        principal_target = "principal:github:55"
        self.d.write_blocks(3, blocks=[block("broadcaster", principal_target)])
        code, out = run("apply", "--data-dir", self.d.path, "--yes", "--accept-principal-blocks", "--now", rfc(NOW))
        self.assertEqual(code, EXIT_OK, out)
        # This release runs again and rewrites a principal block file before launcher start.
        self.d.write_blocks(3, blocks=[block("broadcaster", principal_target)])
        hazards = rollback_guard.State(self.d.path, NOW).launch_hazards()
        self.assertTrue(any("blocks.json (version 3)" in h for h in hazards), hazards)

    def test_ambiguous_or_malformed_principal_targets_refused_untouched(self):
        bad = [
            "principal:github:has space",
            "principal:gitlab:123",
            "principal:GitHub:123",
            "principal:github:",
            "principal:github:a:b",
            "principal:github:" + "a" * 129,
        ]
        for target in bad:
            for version in (2, 3):
                self.d.write_blocks(version, blocks=[block("broadcaster", target)])
                before = read_text(os.path.join(self.d.path, "blocks.json"))
                for subcmd in ("plan", "apply"):
                    args = [subcmd, "--data-dir", self.d.path] + (["--yes", "--accept-principal-blocks"] if subcmd == "apply" else [])
                    code, out = run(*args)
                    self.assertEqual(code, EXIT_REFUSED, (target, version, subcmd, out))
                    self.assertIn("refusing ambiguous migration", out)
                self.assertEqual(read_text(os.path.join(self.d.path, "blocks.json")), before)
        # Reserved prefix on stream kind is refused too.
        self.d.write_blocks(2, blocks=[block("stream", "principal:github:1")])
        code, out = run("plan", "--data-dir", self.d.path)
        self.assertEqual(code, EXIT_REFUSED, out)


if __name__ == "__main__":
    unittest.main()
