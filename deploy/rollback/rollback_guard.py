#!/usr/bin/env python3
"""rollback-guard: move a MUDcast hub data directory to an older release and back.

Why this exists
---------------
A hub release that predates unlisted streams and block retention reads the
data directory with older structs. JSON it does not know is dropped at load
and gone at the next write, and nothing in the older code looks at the new
fields. Concretely, started on data written by this release, an older binary:

  * lists every clip in directory.json, including clips saved from unlisted
    streams (it has no `unlisted` field), and serves /clip/{id}, the .mcast
    download and the preview cards for any file under clips/ by id alone;
    its next write of directory.json strips `unlisted` from every record;
  * enforces every record in blocks.json as a permanent block, including
    expired and lifted ones (it has no `state`, `expires_at` or `lifted`), and
    drops the retained history on its next write;
  * treats a "principal:<provider>:<subject>" block target as a literal handle
    string that matches nobody (principal-scoped targets require version 3,
    which handle-only block releases refuse at load);
  * ignores the listing lifecycle (`status`): pending and hidden MUD records
    are published again;
  * drops `last_broadcast_at` and the declaration-check fields.

Streams, pairing grants and tokens are memory-only and end at the restart
any rollback needs; there is nothing persisted to neutralise for them.

Nothing in an older binary refuses this data or reminds anyone. The real previous
release (SHA-256 d665a325…, go1.26.9) has no block code at all: it starts on the
version 2 blocks.json without a word, never reads the version 1 file apply writes,
and during the window a blocked broadcaster pairs, ingests and is announced. (A
release with blocks but without retention would refuse any version but 1; that
refusal is a property of that release, not of the one in production before this.)
The mechanical gate is rollback_launch.py beside this file: it is the service's
ExecStart during a rollback and refuses to start an older binary unless apply ran
to completion on this data directory, the data is unchanged since, the binary is a
rehearsed one and -read-only is in effect. Runbook: deploy/README.md "Rollback
launcher" and "Rollback guard"; docs/PREDEPLOY.md "Rollback".

What it does
------------
  plan     read-only. Reports what an older binary would do with the data and
           what apply would change. Exit 0 when an older binary may start as
           is, 3 when apply is needed.
  apply    with the hub stopped: moves unlisted clips (records and media),
           retained block records and pending or hidden MUD listings out of the
           live files into a quarantine directory under the data directory, and
           writes blocks.json in the version 1 format with only the legacy
           (non-principal) blocks in force, after explicit decisions for TTL
           and principal-scoped blocks. In-force principal blocks are held in
           the quarantine manifest (`blocks_principal`, never disguised as
           handles in v1) because no older binary can enforce them by
           principal; rollback_launch.py's mandatory -read-only closes
           pairing and ingest during the window, and `restore` puts them back
           (writing version 3 when any principal target returns). Active
           legacy blocks, public clips, listed MUD records and
           revoked-sessions.json are untouched. Every removed byte is kept,
           hashed, in the quarantine. Nothing is published that this release
           does not publish: a pending or hidden listing simply does not exist
           for the older release (it vanishes from the directory and badge
           rather than being served), which is the fail-closed reading of the
           launch decision to hide listings promptly on request. When there is
           nothing to take out, apply --yes still records a manifest holding
           nothing, because rollback_launch.py starts an older release only
           when apply has run to completion here.
  restore  with the hub stopped, before starting this release again: puts the
           quarantined clips, listings and block records back, merges them with
           what the older binary wrote meanwhile, and marks the quarantine done.
           A quarantined listing is put back verbatim; one the older release
           filed again meanwhile keeps its newer record and gets its lifecycle
           back (hidden again, pending again).
  verify   checks a quarantine directory's integrity and reports what is
           still held there and for how long the hub would keep it (a
           quarantine is an operator-held copy: delete it once no
           roll-forward is planned, as you would rotate a backup).

Fail-safe: nothing is deleted that is not copied and hashed first; files are
replaced atomically; a running hub on the same data directory is refused; a
half-finished apply (quarantine without a complete manifest) blocks further
runs until a human looks at it. Only Python 3 standard library. Nothing here
contacts a network, reads a secret or starts a binary — starting the older
binary, gated on all of the above, is rollback_launch.py's one job.

  python3 rollback_guard.py plan    --data-dir /var/lib/mudcast
  python3 rollback_guard.py apply   --data-dir /var/lib/mudcast --yes [--accept-ttl-blocks] [--accept-principal-blocks]
  python3 rollback_launch.py --data-dir /var/lib/mudcast --binary /opt/mudcast/previous/mudcast-server --check -- -data-dir /var/lib/mudcast … -read-only
  python3 rollback_guard.py restore --data-dir /var/lib/mudcast --from /var/lib/mudcast/rollback-guard/<stamp> --yes
  python3 rollback_guard.py verify --from /var/lib/mudcast/rollback-guard/<stamp>

Exit codes: 0 done or clean, 1 failed, 2 refused (a prerequisite is missing:
a running hub, an unfinished apply, an unknown argument), 3 apply needed or a
decision outstanding (plan and apply alike: there is something to quarantine,
or a time-limited block in force without --accept-ttl-blocks; nothing is
written until the decision is made). Runbook: deploy/README.md "Rollback guard",
whose "Rehearsal with the real previous binary" is what this tool's tests cannot
do: they model the older release, and only the actual previous mudcast-server
on a copy of the data directory shows what it really serves meanwhile.
"""

import argparse
import datetime
import hashlib
import json
import os
import re
import secrets
import shutil
import stat
import sys
import tempfile

TOOL = "rollback-guard"
MANIFEST_FORMAT = 1
QUARANTINE_DIRNAME = "rollback-guard"
# blocks.json format versions: what this release writes and what the release
# before retention wrote (and alone accepts). Keep in step with
# internal/hub/blocks.go blockStoreVersion / legacyBlockStoreVersion.
BLOCKS_VERSION = 2
# Principal-scoped broadcaster targets ("principal:<provider>:<subject>") are
# written as version 3 only when at least one such target exists (in force or
# retained). A release with handle-only block code refuses 3 rather than
# treating "principal:..." as a literal handle and silently dropping blocks.
PRINCIPAL_BLOCKS_VERSION = 3
LEGACY_BLOCKS_VERSION = 1
PRINCIPAL_TARGET_PREFIX = "principal:"
PRINCIPAL_TARGET_RE = re.compile(r"^principal:(google|discord|github):[!-9;-~]{1,128}$")
MAX_PRINCIPAL_TARGET = 160
STATE_ACTIVE = "active"
EXIT_OK, EXIT_FAILED, EXIT_REFUSED, EXIT_APPLY_NEEDED = 0, 1, 2, 3

RETENTION_NOTE = (
    "retained block records are kept for 90 days by the hub; a quarantine is an operator-held "
    "copy the hub never purges, so once no roll-forward is planned, or once verify reports every "
    "purge date in it has passed, delete the quarantine directory")


class GuardError(Exception):
    def __init__(self, message, exit_code=EXIT_REFUSED):
        super().__init__(message)
        self.exit_code = exit_code


# ---------------------------------------------------------------- time / json

_RFC3339 = re.compile(r"^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})?$")


def parse_time(value):
    """RFC3339 as Go writes it (RFC3339Nano: optional fraction, Z or offset) to an aware datetime."""
    if not value:
        return None
    m = _RFC3339.match(str(value).strip())
    if not m:
        raise GuardError("timestamp %r is not RFC3339" % value)
    year, month, day, hour, minute, second = (int(m.group(i)) for i in range(1, 7))
    micro = int((m.group(7) or "")[:6].ljust(6, "0"))
    tz = datetime.timezone.utc
    if m.group(8) and m.group(8) != "Z":
        sign = 1 if m.group(8)[0] == "+" else -1
        off = datetime.timedelta(hours=int(m.group(8)[1:3]), minutes=int(m.group(8)[4:6]))
        tz = datetime.timezone(sign * off)
    try:
        return datetime.datetime(year, month, day, hour, minute, second, micro, tz)
    except ValueError as exc:
        raise GuardError("timestamp %r is not RFC3339: %s" % (value, exc))


def now_utc():
    return datetime.datetime.now(datetime.timezone.utc).replace(microsecond=0)


def load_json(path, what):
    try:
        with open(path, "r", encoding="utf-8") as fh:
            return json.load(fh)
    except FileNotFoundError:
        return None
    except (OSError, ValueError) as exc:
        raise GuardError("%s at %s cannot be read (%s); the hub refuses such a file too, "
                         "so fix or restore it before rolling back" % (what, path, exc))


BLOCK_RETENTION = datetime.timedelta(days=90)
# MUDRecord fields only this release has (internal/directory/store.go): the listing
# lifecycle and the store-owned activity and declaration facts. A release without them
# drops each on its next write of directory.json.
LISTING_STORE_FIELDS = ("status", "reviewed_by", "reviewed_at", "created_at", "last_broadcast_at",
                        "declaration_checked_at", "declaration_failures", "declaration_needs_review")


def purge_date_of(raw):
    """When the hub deletes a retained record: purge_at as written, else lifted_at + 90 days
    (the hub recomputes it from lifted_at on load and never trusts the file's value)."""
    if raw.get("purge_at"):
        when = parse_time(raw["purge_at"])
    elif raw.get("lifted_at"):
        when = parse_time(raw["lifted_at"]) + BLOCK_RETENTION
    else:
        return None
    return when


def sha256_file(path):
    digest = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 16), b""):
            digest.update(chunk)
    return digest.hexdigest()


def mcast_visibility(path):
    """The header line of a .mcast file, or None when it cannot be read."""
    try:
        with open(path, "r", encoding="utf-8", errors="replace") as fh:
            first = fh.readline()
        header = json.loads(first)
        return header.get("visibility") if isinstance(header, dict) else None
    except (OSError, ValueError):
        return None


def fsync_dir(path):
    try:
        fd = os.open(path, os.O_RDONLY)
    except OSError:
        return
    try:
        os.fsync(fd)
    except OSError:
        pass
    finally:
        os.close(fd)


def owner_of(path):
    """(mode, uid, gid) for a new or rewritten file: those of `like` when it is an existing
    file, else 0600 owned by whoever owns `like` (a directory) or by us."""
    try:
        st = os.stat(path)
    except OSError:
        return 0o600, os.getuid(), os.getgid()
    mode = stat.S_IMODE(st.st_mode) if stat.S_ISREG(st.st_mode) else 0o600
    return mode, st.st_uid, st.st_gid


def write_file_atomic(path, data, like):
    """Replace path with data, atomically, with the mode and owner of `like`."""
    mode, uid, gid = owner_of(like)
    directory = os.path.dirname(os.path.abspath(path)) or "."
    fd, tmp = tempfile.mkstemp(prefix=".%s-" % os.path.basename(path), suffix=".tmp", dir=directory)
    try:
        with os.fdopen(fd, "wb") as fh:
            fh.write(data)
            fh.flush()
            os.fsync(fh.fileno())
        os.chmod(tmp, mode)
        try:
            os.chown(tmp, uid, gid)
        except OSError:
            pass  # not root: the file keeps our ownership (the hub runs as this user then)
        os.replace(tmp, path)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise
    fsync_dir(directory)


def dump_json(obj):
    return (json.dumps(obj, indent=2, ensure_ascii=False) + "\n").encode("utf-8")


# ---------------------------------------------------------------- running hub

def data_dir_of(argv, cwd):
    """The -data-dir a mudcast-server command line names, or its default."""
    value = None
    for i, arg in enumerate(argv):
        if arg == "-data-dir" and i + 1 < len(argv):
            value = argv[i + 1]
        elif arg.startswith("-data-dir="):
            value = arg[len("-data-dir="):]
    if value is None:
        value = "data"
    return os.path.realpath(os.path.join(cwd, value)) if not os.path.isabs(value) else os.path.realpath(value)


def running_servers(data_dir, proc_root="/proc"):
    """PIDs of mudcast-server processes whose data directory is data_dir."""
    target = os.path.realpath(data_dir)
    found = []
    try:
        entries = os.listdir(proc_root)
    except OSError:
        return found
    for entry in entries:
        if not entry.isdigit():
            continue
        try:
            with open(os.path.join(proc_root, entry, "cmdline"), "rb") as fh:
                argv = [a.decode("utf-8", "replace") for a in fh.read().split(b"\0") if a]
            cwd = os.readlink(os.path.join(proc_root, entry, "cwd"))
        except (OSError, IOError):
            continue
        if not argv or os.path.basename(argv[0]) != "mudcast-server":
            continue
        try:
            if data_dir_of(argv, cwd) == target:
                found.append(int(entry))
        except (OSError, IOError):
            continue
    return sorted(found)


def require_stopped(data_dir, args):
    """Refuse a running hub — only when this run will change files."""
    if not getattr(args, "yes", False):
        return
    if args.skip_process_check:
        print("NOTE  process check skipped: make sure no hub is running on this data directory")
        return
    pids = running_servers(data_dir, proc_root=args.proc_root)
    if pids:
        raise GuardError("mudcast-server (pid %s) is running on %s; stop it first — the hub rewrites "
                         "these files from memory and would undo this tool" % (", ".join(map(str, pids)), data_dir))


# ---------------------------------------------------------------- reading state

class Clip(object):
    def __init__(self, clip_id, record, media, card, header_visibility):
        self.id = clip_id
        self.record = record            # the verbatim JSON object, or None for an orphan file
        self.media = media              # path of <id>.mcast under clips/, or None
        self.card = card                # path of <id>.card.png, or None
        self.header_visibility = header_visibility

    @property
    def unlisted(self):
        # Fail safe: the record or the file says unlisted.
        if self.record is not None and self.record.get("unlisted") is True:
            return True
        return self.header_visibility == "unlisted"

    @property
    def inconsistent(self):
        rec = bool(self.record and self.record.get("unlisted") is True)
        return rec != (self.header_visibility == "unlisted") or self.record is None

    @property
    def files(self):
        return [p for p in (self.media, self.card) if p]


class Block(object):
    def __init__(self, raw, array):
        self.raw = raw                # verbatim JSON object
        self.array = array            # "blocks" or "lifted"
        state = str(raw.get("state") or STATE_ACTIVE).strip().lower()
        self.state = state
        expires = parse_time(raw.get("expires_at")) if raw.get("expires_at") else None
        self.expires_at = expires

    def in_force(self, now):
        if self.state not in (STATE_ACTIVE,):
            return False
        return self.expires_at is None or now < self.expires_at

    @property
    def time_limited(self):
        return self.expires_at is not None

    @property
    def principal_scoped(self):
        return is_principal_target(self.raw.get("kind"), self.raw.get("target"))

    @property
    def key(self):
        return (self.raw.get("kind"), self.raw.get("target"))

    def as_retained(self, now):
        """The record as the hub's sweep would have written it: an active record past its
        expiry becomes the expired record (lifted_at = expires_at, purge 90 days after);
        anything else is kept verbatim."""
        if not (self.array == "blocks" and self.state == STATE_ACTIVE and self.expires_at is not None and self.expires_at <= now):
            return self.raw
        purge = self.expires_at + BLOCK_RETENTION
        out = dict(self.raw)
        out["state"] = "expired"
        out["lifted_at"] = out["expires_at"]
        out["purge_at"] = purge.isoformat().replace("+00:00", "Z")
        out.pop("lifted_by", None)
        return out


class State(object):
    """Everything plan/apply need, read once from the data directory."""

    def __init__(self, data_dir, now):
        self.data_dir = os.path.realpath(data_dir)
        self.now = now
        if not os.path.isdir(self.data_dir):
            raise GuardError("data directory %s does not exist" % data_dir)
        self.directory_path = os.path.join(self.data_dir, "directory.json")
        self.blocks_path = os.path.join(self.data_dir, "blocks.json")
        self.clips_dir = os.path.join(self.data_dir, "clips")

        self.directory = load_json(self.directory_path, "directory.json")
        if self.directory is not None and not isinstance(self.directory, dict):
            raise GuardError("directory.json is not a JSON object")
        clips = (self.directory or {}).get("clips") or {}
        muds = (self.directory or {}).get("muds") or {}
        if not isinstance(clips, dict) or not isinstance(muds, dict):
            raise GuardError("directory.json: clips and muds must be JSON objects keyed by id/slug")

        # Clips: by record, plus any hub-named media file without a record.
        self.clips = []
        by_id = {}
        for clip_id, record in sorted(clips.items()):
            if not isinstance(record, dict):
                raise GuardError("directory.json: clip %s is not an object" % clip_id)
            media = os.path.join(self.clips_dir, clip_id + ".mcast")
            card = os.path.join(self.clips_dir, clip_id + ".card.png")
            media = media if os.path.lexists(media) else None
            card = card if os.path.lexists(card) else None
            clip = Clip(clip_id, record, media, card, mcast_visibility(media) if media else None)
            by_id[clip_id] = clip
            self.clips.append(clip)
        if os.path.isdir(self.clips_dir):
            for name in sorted(os.listdir(self.clips_dir)):
                if len(name) == 18 and name.endswith(".mcast") and all(c in "0123456789abcdef" for c in name[:12]):
                    clip_id = name[:12]
                    if clip_id not in by_id:
                        media = os.path.join(self.clips_dir, name)
                        card = os.path.join(self.clips_dir, clip_id + ".card.png")
                        clip = Clip(clip_id, None, media, card if os.path.lexists(card) else None, mcast_visibility(media))
                        by_id[clip_id] = clip
                        self.clips.append(clip)

        # MUD listing lifecycle: an older release publishes every record. Anything but
        # an explicit "listed" is not public under this release (empty and unknown read as
        # pending), so that is what apply takes out: the record leaves directory.json verbatim
        # and the older release has nothing to serve. The slugs are sorted for a stable manifest.
        self.not_listed_records = []
        for slug, rec in sorted(muds.items()):
            if not isinstance(rec, dict):
                raise GuardError("directory.json: mud %s is not an object" % slug)
            if rec.get("status") != "listed":
                self.not_listed_records.append((slug, rec))
        self.listings = len(muds)
        self.not_listed = len(self.not_listed_records)

        # Blocks.
        self.blocks_file = load_json(self.blocks_path, "blocks.json")
        if self.blocks_file is None:
            self.blocks_file = None
            self.blocks_version = None
            self.blocks = []
            self.history = []
        else:
            if not isinstance(self.blocks_file, dict):
                raise GuardError("blocks.json is not a JSON object")
            version = self.blocks_file.get("version")
            if version not in (BLOCKS_VERSION, PRINCIPAL_BLOCKS_VERSION, LEGACY_BLOCKS_VERSION):
                raise GuardError("blocks.json version %r is not 1, 2 or 3; the hub refuses it too" % version)
            self.blocks_version = version
            self.blocks = self._read_blocks(self.blocks_file.get("blocks") or [], "blocks")
            self.history = self._read_blocks(self.blocks_file.get("lifted") or [], "lifted")
        for b in self.blocks + self.history:
            if b.state not in (STATE_ACTIVE, "lifted", "expired"):
                raise GuardError("blocks.json: block state %r is not active, lifted or expired" % b.state)
        # An older binary enforces everything in `blocks`, whatever its state or
        # expiry, and ignores `lifted` altogether: both are lost or misread.
        self.in_force = [b for b in self.blocks if b.in_force(now)]
        self.retained = [b for b in self.blocks if not b.in_force(now)] + list(self.history)
        self.time_limited = [b for b in self.in_force if b.time_limited]
        self.principal_in_force = [b for b in self.in_force if b.principal_scoped]
        self.legacy_in_force = [b for b in self.in_force if not b.principal_scoped]

    def _read_blocks(self, items, array):
        out = []
        for raw in items:
            if not isinstance(raw, dict):
                raise GuardError("blocks.json: an entry in %s is not an object" % array)
            if raw.get("kind") not in ("stream", "broadcaster") or not raw.get("target"):
                raise GuardError("blocks.json: an entry in %s lacks kind (stream|broadcaster) or target" % array)
            if isinstance(raw.get("target"), str) and raw["target"].startswith(PRINCIPAL_TARGET_PREFIX):
                if not is_principal_target(raw.get("kind"), raw["target"]) or not valid_principal_target(raw["target"]):
                    raise GuardError("blocks.json: an entry in %s has an invalid principal target; refusing ambiguous migration "
                                     "rather than treating it as a handle" % array)
            out.append(Block(raw, array))
        return out

    # -- hazards an older binary would cause on this state
    def unlisted_clips(self):
        return [c for c in self.clips if c.unlisted]

    def hazards(self):
        out = []
        if self.unlisted_clips():
            out.append("list %d unlisted clip(s) and strip their flag on the next write" % len(self.unlisted_clips()))
        if self.retained:
            out.append("enforce %d lifted or expired record(s) again as permanent blocks (a release with blocks but without "
                       "retention; the previous release enforces nothing at all) and drop the history on the next write"
                       % len(self.retained))
        if self.time_limited:
            out.append("keep %d time-limited block(s) past their expiry" % len(self.time_limited))
        if self.not_listed:
            out.append("publish %d pending or hidden listing(s) again" % self.not_listed)
        if self.principal_in_force:
            out.append("misread %d principal-scoped block target(s) as literal handle names that match nobody" % len(self.principal_in_force))
        return out

    def needs_apply(self):
        return bool(self.unlisted_clips() or self.retained or self.not_listed
                    or self.blocks_version in (BLOCKS_VERSION, PRINCIPAL_BLOCKS_VERSION) or self.principal_in_force)

    def launch_hazards(self):
        """What rollback_launch.py refuses on: the live data is not in the shape apply leaves it.
        Like hazards() for clips and blocks, with one difference that matters only after apply:
        a MUD record with no status key at all is in shape. apply leaves behind only records
        whose status is exactly "listed"; this release always writes the key (a new submission is
        "pending"); and the older release strips it when it rewrites directory.json. So an absent
        status after apply means the OLDER release wrote the record (a restart of it must not be
        refused as stale), while a present status other than "listed" means THIS release ran here
        meanwhile and the older release would publish it."""
        out = []
        if self.unlisted_clips():
            out.append("list %d unlisted clip(s) and strip their flag on the next write" % len(self.unlisted_clips()))
        muds = (self.directory or {}).get("muds") or {}
        present = [slug for slug, rec in sorted(muds.items()) if "status" in rec and rec.get("status") != "listed"]
        if present:
            out.append("publish %d pending or hidden listing(s) again" % len(present))
        if self.retained or self.blocks_version in (BLOCKS_VERSION, PRINCIPAL_BLOCKS_VERSION):
            out.append("misread blocks.json (version %s): this release wrote it after apply" % self.blocks_version)
        return out

    def rewritten_by_older_release(self):
        """MUD records without a status key: written by the older release (see launch_hazards)."""
        muds = (self.directory or {}).get("muds") or {}
        return [slug for slug, rec in sorted(muds.items()) if "status" not in rec]


def listing_state(rec):
    """The lifecycle as this release reads it: listed, hidden, or pending for anything else."""
    status = str(rec.get("status") or "").strip().lower()
    return status if status in ("listed", "hidden") else "pending"


def describe(state):
    print("data directory: %s" % state.data_dir)
    if state.directory is None:
        print("directory.json: absent")
    else:
        print("directory.json: %d clip(s), %d unlisted; %d MUD record(s), %d not listed"
              % (len(state.clips), len(state.unlisted_clips()), state.listings, state.not_listed))
        for slug, rec in state.not_listed_records:
            print("  not listed: %s (%s) — quarantined by apply, absent for the older release" % (slug, listing_state(rec)))
        for clip in state.clips:
            if clip.unlisted:
                extra = ""
                if clip.record is None:
                    extra = " (media without a record)"
                elif clip.header_visibility != "unlisted":
                    extra = " (record says unlisted, file header does not)"
                elif clip.record.get("unlisted") is not True:
                    extra = " (file header says unlisted, record does not)"
                print("  unlisted clip %s%s" % (clip.id, extra))
    if state.blocks_file is None:
        print("blocks.json: absent")
    else:
        print("blocks.json: version %d; %d in force (%d time-limited), %d retained record(s)"
              % (state.blocks_version, len(state.in_force), len(state.time_limited), len(state.retained)))
        for b in state.time_limited:
            print("  time-limited block in force: %s %s expires %s" % (b.key[0], b.key[1], b.raw.get("expires_at")))
        for b in state.retained:
            print("  retained record: %s %s (%s)" % (b.key[0], b.key[1], b.state))
        for b in state.principal_in_force:
            print("  principal-scoped block in force: %s %s — held in quarantine for an older release, never rewritten as a handle"
                  % (b.key[0], b.key[1]))
    if state.hazards():
        print("an older release would: %s" % "; ".join(state.hazards()))
    else:
        print("an older release would misread nothing here")
    if state.in_force:
        print("note: the previous release (sha256 d665a325…) has no block code: during the window it enforces none of the %d "
              "block(s) in force, so rollback_launch.py starts an older release only with -read-only, which closes pairing, "
              "ingest, clip saves and MUD verification (503)" % len(state.in_force))


# ---------------------------------------------------------------- quarantine

def find_quarantines(data_dir):
    root = os.path.join(os.path.realpath(data_dir), QUARANTINE_DIRNAME)
    if not os.path.isdir(root):
        return []
    out = []
    for name in sorted(os.listdir(root)):
        path = os.path.join(root, name)
        if os.path.isdir(path):
            out.append(path)
    return out


def read_manifest(qdir):
    path = os.path.join(qdir, "manifest.json")
    if not os.path.isfile(path):
        raise GuardError("%s has no manifest.json; it is not a rollback-guard quarantine" % qdir)
    manifest = load_json(path, "manifest.json")
    if not isinstance(manifest, dict) or manifest.get("format") != MANIFEST_FORMAT:
        raise GuardError("manifest in %s is not rollback-guard format %d" % (qdir, MANIFEST_FORMAT))
    return manifest


def incomplete_quarantines(data_dir):
    out = []
    for qdir in find_quarantines(data_dir):
        manifest_path = os.path.join(qdir, "manifest.json")
        if not os.path.isfile(manifest_path):
            out.append(qdir)
            continue
        try:
            manifest = read_manifest(qdir)
        except GuardError:
            out.append(qdir)
            continue
        if not manifest.get("complete"):
            out.append(qdir)
    return out


def standing_quarantines(data_dir):
    """Complete quarantines not yet restored: the ones an older release may run under
    (rollback_launch.py picks exactly one). Incomplete ones are not listed here; they
    are an error to clear by hand (see incomplete_quarantines)."""
    out = []
    for qdir in find_quarantines(data_dir):
        try:
            manifest = read_manifest(qdir)
        except GuardError:
            continue
        if manifest.get("complete") and not manifest.get("restored_at"):
            out.append(qdir)
    return out


def verify_quarantine(qdir):
    """Check every hashed file is still there, byte for byte. Returns the manifest."""
    manifest = read_manifest(qdir)
    problems = []
    for rel, digest in sorted((manifest.get("files") or {}).items()):
        path = os.path.join(qdir, rel)
        if not os.path.isfile(path):
            problems.append("%s is missing" % rel)
        elif sha256_file(path) != digest:
            problems.append("%s does not match its recorded hash" % rel)
    if problems:
        raise GuardError("quarantine %s is not intact: %s" % (qdir, "; ".join(problems)), EXIT_FAILED)
    return manifest


def copy_with_hash(src, dst_dir, rel, files):
    dst = os.path.join(dst_dir, rel)
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    shutil.copy2(src, dst)
    files[rel] = sha256_file(dst)
    return dst


# ---------------------------------------------------------------- apply

def is_principal_target(kind, target):
    return kind == "broadcaster" and isinstance(target, str) and target.startswith(PRINCIPAL_TARGET_PREFIX)


def valid_principal_target(target):
    # Same syntax as internal/auth/principal.go + blocks.go:
    # provider in {google, discord, github}; subject 1..128 printable ASCII chars
    # excluding space and ':'; whole target <= 160 bytes.
    return isinstance(target, str) and len(target) <= MAX_PRINCIPAL_TARGET and PRINCIPAL_TARGET_RE.fullmatch(target) is not None


def legacy_block(block):
    """A version 1 record: only what a release without retention has a field for."""
    out = {}
    for key in ("kind", "target", "reason", "by", "at"):
        if key in block.raw:
            out[key] = block.raw[key]
    return out


def tool_now(args):
    """The clock the tool reads. --now exists for the offline tests only; an operator
    must never set it, since the hub decides expiry on the real clock."""
    value = getattr(args, "now", None)
    return parse_time(value) if value else now_utc()


def cmd_apply(args):
    now = tool_now(args)
    state = State(args.data_dir, now)
    require_stopped(state.data_dir, args)
    describe(state)

    pending = incomplete_quarantines(state.data_dir)
    if pending:
        raise GuardError("an unfinished apply exists (%s): its *.orig copies hold the files as they were; "
                         "inspect it by hand before running again" % ", ".join(pending))

    decisions = []
    if state.time_limited and not args.accept_ttl_blocks:
        decisions.append("%d time-limited block(s) in force: an older release keeps them past their expiry. "
                         "Lift them on the operator socket first (or wait for them to expire), or pass "
                         "--accept-ttl-blocks to keep them as permanent for the older release and lift them "
                         "by hand at their expiry (restore re-attaches the original expiry)" % len(state.time_limited))
    if state.principal_in_force and not args.accept_principal_blocks:
        decisions.append("%d principal-scoped broadcaster block(s) in force: an older binary cannot enforce principal targets. "
                         "They are held in quarantine (blocks_principal), NOT written into the version 1 handle file, and put back "
                         "by restore. During the window the older binary must run with -read-only under rollback_launch.py (pairing "
                         "and ingest closed). Pass --accept-principal-blocks to acknowledge this" % len(state.principal_in_force))
    # Pending and hidden listings are not a decision: the older release would publish
    # them, and nothing it can do serves a listing it does not have, so apply takes them
    # out. (There is no flag to leave them in place on purpose; hide nothing before a
    # rollback — apply hides everything that is not listed for the duration.)
    if decisions:
        for d in decisions:
            print("DECISION NEEDED  %s" % d)

    if not state.needs_apply():
        if decisions:
            raise GuardError("nothing to quarantine, but a decision is outstanding", EXIT_APPLY_NEEDED)
        standing = standing_quarantines(state.data_dir)
        if standing:
            print("result: an older release may start on this data directory as it is (quarantine %s stands; "
                  "rollback_launch.py checks it)" % standing[0])
            return EXIT_OK
        if not args.yes:
            print("apply would: quarantine nothing — the data directory is already in the older release's shape; "
                  "record that with --yes, so rollback_launch.py can verify that apply ran (a manifest holding nothing)")
            raise GuardError("re-run with --yes to record it", EXIT_APPLY_NEEDED)
        # Nothing to take out, recorded: the launcher starts an older release only when
        # apply has run to completion here, and this is what completion looks like when
        # there was nothing to hold. restore marks it restored like any other.
        stamp = now.strftime("%Y%m%dT%H%M%SZ") + "-" + secrets.token_hex(3)
        qdir = os.path.join(state.data_dir, QUARANTINE_DIRNAME, stamp)
        os.makedirs(qdir, mode=0o700, exist_ok=False)
        try:
            os.chmod(qdir, 0o700)
        except OSError:
            pass
        manifest = {
            "format": MANIFEST_FORMAT,
            "tool": TOOL,
            "created_at": now.isoformat().replace("+00:00", "Z"),
            "data_dir": state.data_dir,
            "complete": True,
            "restored_at": None,
            "nothing_held": True,
            "accept_ttl_blocks": bool(args.accept_ttl_blocks),
            "accept_principal_blocks": bool(args.accept_principal_blocks),
            "clips": [],
            "listings": [],
            "blocks_history": [],
            "blocks_kept": [],
            "blocks_principal": [],
            "blocks_time_limited": [],
            "lift_by": [],
            "files": {},
            "note": RETENTION_NOTE,
        }
        write_file_atomic(os.path.join(qdir, "manifest.json"), dump_json(manifest), qdir)  # 0600, owned like qdir
        fsync_dir(os.path.dirname(qdir))
        print("nothing to quarantine; recorded in %s" % qdir)
        print("result: an older release may start on this data directory as it is (start it through rollback_launch.py)")
        return EXIT_OK

    clips = state.unlisted_clips()
    listings = state.not_listed_records
    if state.principal_in_force:
        print("apply also: quarantine %d principal-scoped broadcaster block(s) in force out of the version 1 handle file "
              "(acknowledge with --accept-principal-blocks)" % len(state.principal_in_force))
    print("apply would: quarantine %d unlisted clip(s) with their media; quarantine %d pending or hidden listing(s); "
          "quarantine %d retained block record(s); write blocks.json version %d with %d block(s) in force%s"
          % (len(clips), len(listings), len(state.retained), LEGACY_BLOCKS_VERSION, len(state.legacy_in_force),
             " (%d of them time-limited, kept as permanent)" % len(state.time_limited) if state.time_limited else ""))
    if decisions:
        raise GuardError("apply needs a decision first", EXIT_APPLY_NEEDED)
    if not args.yes:
        raise GuardError("re-run with --yes to apply", EXIT_APPLY_NEEDED)

    # 1. A quarantine directory with a copy of everything before anything moves.
    stamp = now.strftime("%Y%m%dT%H%M%SZ") + "-" + secrets.token_hex(3)
    qdir = os.path.join(state.data_dir, QUARANTINE_DIRNAME, stamp)
    os.makedirs(qdir, mode=0o700, exist_ok=False)
    try:
        os.chmod(qdir, 0o700)
    except OSError:
        pass
    files = {}
    manifest = {
        "format": MANIFEST_FORMAT,
        "tool": TOOL,
        "created_at": now.isoformat().replace("+00:00", "Z"),
        "data_dir": state.data_dir,
        "complete": False,
        "restored_at": None,
        "accept_ttl_blocks": bool(args.accept_ttl_blocks),
        "accept_principal_blocks": bool(args.accept_principal_blocks),
        "clips": [],
        "listings": [],
        "blocks_history": [],
        "blocks_kept": [],
        "blocks_principal": [b.raw for b in state.principal_in_force],
        "blocks_time_limited": [],
        "lift_by": [],
        "files": files,
        "note": RETENTION_NOTE,
    }
    if state.directory is not None:
        copy_with_hash(state.directory_path, qdir, "directory.json.orig", files)
    if state.blocks_file is not None:
        copy_with_hash(state.blocks_path, qdir, "blocks.json.orig", files)
    for clip in clips:
        entry = {"clip_id": clip.id, "record": clip.record, "files": []}
        for path in clip.files:
            rel = os.path.join("clips", os.path.basename(path))
            copy_with_hash(path, qdir, rel, files)
            entry["files"].append(rel)
        manifest["clips"].append(entry)
    # Listings verbatim, slug and record: the record is the whole of what this release
    # knows about the listing (its lifecycle, reviewer, creation time and hub-observed
    # facts included), so restore can put it back exactly as it was.
    for slug, rec in listings:
        manifest["listings"].append({"slug": slug, "record": rec})
    for block in state.retained:
        manifest["blocks_history"].append(block.as_retained(now))
    # Principal blocks live only in blocks_principal (never also in blocks_kept).
    for block in state.legacy_in_force:
        manifest["blocks_kept"].append(block.raw)
    for block in state.time_limited:
        if block.principal_scoped:
            continue  # not written into legacy v1, so no LIFT BY HAND on the older binary
        manifest["blocks_time_limited"].append(block.raw)
        manifest["lift_by"].append({"kind": block.key[0], "target": block.key[1], "expires_at": block.raw.get("expires_at"),
                                    "by": block.raw.get("by")})

    # 2. The live files, rewritten for the older release.
    if state.directory is not None:
        new_directory = dict(state.directory)
        new_clips = dict(state.directory.get("clips") or {})
        for clip in clips:
            if clip.id in new_clips:
                del new_clips[clip.id]
        new_directory["clips"] = new_clips
        # Pending and hidden listings leave the file: the older release lists every
        # record it has, so the only way it does not publish them is not to have them.
        new_muds = dict(state.directory.get("muds") or {})
        for slug, _ in listings:
            new_muds.pop(slug, None)
        new_directory["muds"] = new_muds
        write_file_atomic(state.directory_path, dump_json(new_directory), state.directory_path)
    if state.blocks_file is not None:
        new_blocks = {"version": LEGACY_BLOCKS_VERSION, "blocks": [legacy_block(b) for b in state.legacy_in_force]}
        write_file_atomic(state.blocks_path, dump_json(new_blocks), state.blocks_path)

    # 3. Only now that every byte is copied and hashed: take the media out of clips/.
    for clip in clips:
        for path in clip.files:
            try:
                os.unlink(path)
            except FileNotFoundError:
                pass

    manifest["complete"] = True
    write_file_atomic(os.path.join(qdir, "manifest.json"), dump_json(manifest), qdir)  # 0600, owned like qdir
    fsync_dir(os.path.dirname(qdir))
    print("quarantined in %s" % qdir)
    print("  clips: %d; listings not listed: %d; retained block records: %d; blocks in force kept: %d"
          % (len(clips), len(listings), len(state.retained), len(state.legacy_in_force)))
    if state.principal_in_force:
        print("  principal-scoped blocks held in quarantine (not in the older release's file): %d; restored by restore. "
              "Keep the older release under rollback_launch.py with -read-only for the whole window." % len(state.principal_in_force))
    for item in manifest["lift_by"]:
        print("  LIFT BY HAND at %s: %s %s (the older release keeps it past its expiry)" % (item["expires_at"], item["kind"], item["target"]))
    if listings:
        print("  hidden for the older release (back in their state after restore): %s"
              % ", ".join("%s (%s)" % (slug, listing_state(rec)) for slug, rec in listings))
        print("  note: a listing filed again meanwhile (a public verification under the older release, "
              "which has no review step) exists for it and is published until restore; run the older "
              "release with -read-only if that matters, and restore hides it again")
    print("next: start the older release through rollback_launch.py, which refuses unless this quarantine is complete and "
          "the data is unchanged since, the binary is a rehearsed one and -read-only is in effect. Before starting this "
          "release again, run: %s restore --data-dir %s --from %s --yes"
          % (sys.argv[0], state.data_dir, qdir))
    print("remember: unlisted share links (/?stream=<id>) are dead either way — streams do not survive a restart; "
          "an older release pairs every broadcaster as public with a fresh, listed link")
    print("note: %s" % RETENTION_NOTE)
    return EXIT_OK


# ---------------------------------------------------------------- restore

def cmd_restore(args):
    now = tool_now(args)
    state = State(args.data_dir, now)
    require_stopped(state.data_dir, args)
    if not args.quarantine:
        candidates = find_quarantines(state.data_dir)
        if len(candidates) == 1:
            args.quarantine = candidates[0]
        elif not candidates:
            raise GuardError("no quarantine directory under %s" % os.path.join(state.data_dir, QUARANTINE_DIRNAME))
        else:
            raise GuardError("several quarantine directories exist; pass --from with the one to restore: %s"
                             % ", ".join(candidates))
    qdir = os.path.realpath(args.quarantine)
    manifest = verify_quarantine(qdir)
    if not manifest.get("complete"):
        raise GuardError("quarantine %s is incomplete (its apply did not finish); nothing to restore from it" % qdir)
    if manifest.get("restored_at"):
        print("quarantine %s was already restored at %s; nothing to do" % (qdir, manifest["restored_at"]))
        return EXIT_OK
    if os.path.realpath(manifest.get("data_dir") or "") != state.data_dir:
        raise GuardError("quarantine %s was taken from %s, not from this data directory (%s)"
                         % (qdir, manifest.get("data_dir"), state.data_dir))
    for q in incomplete_quarantines(state.data_dir):
        raise GuardError("an unfinished apply exists (%s)" % q)

    clips = manifest.get("clips") or []
    listings = manifest.get("listings") or []
    history = manifest.get("blocks_history") or []
    kept = manifest.get("blocks_kept") or []
    time_limited = [r for r in kept if r.get("expires_at")]

    # directory.json as it will be written: what the older release left, plus what goes back.
    new_directory = dict(state.directory) if state.directory is not None else {"version": 1, "muds": {}, "clips": {}}

    # Listings apply took out: back verbatim where the slug is absent meanwhile (nothing
    # filed it, so the record as it was is the whole truth). Where the older release filed
    # the slug again — a public verification, which it has no review step for — its newer
    # record stays and the lifecycle goes back onto it below, so it is hidden or pending
    # again rather than published. Nothing is resurrected: a slug neither quarantined nor
    # present is not created.
    listings_back = []
    new_muds = dict(new_directory.get("muds") or {})
    for entry in listings:
        slug, record = entry.get("slug"), entry.get("record")
        if not slug or not isinstance(record, dict):
            raise GuardError("manifest in %s has a listing entry without a slug or record" % qdir, EXIT_FAILED)
        if slug in new_muds:
            continue
        new_muds[slug] = record
        listings_back.append(slug)
    new_directory["muds"] = new_muds
    refilled = [e["slug"] for e in listings if e.get("slug") not in listings_back]

    # Clips: conflicts with anything the older release saved meanwhile.
    conflicts = []
    current_clips = (state.directory or {}).get("clips") or {}
    plan = []
    for entry in clips:
        clip_id = entry.get("clip_id")
        record = entry.get("record")
        present_record = clip_id in current_clips
        present_file = any(os.path.lexists(os.path.join(state.clips_dir, os.path.basename(rel))) for rel in entry.get("files") or [])
        if present_record or present_file:
            conflicts.append({"clip_id": clip_id, "record": present_record, "file": present_file})
            continue
        plan.append(entry)
    if conflicts:
        for c in conflicts:
            print("CONFLICT  clip %s exists again in the live data (record=%s file=%s)" % (c["clip_id"], c["record"], c["file"]))
        if args.on_conflict == "refuse":
            raise GuardError("%d clip id(s) saved by the older release collide with quarantined ones; pass "
                             "--on-conflict keep-new (drop the quarantined copy from the live data, it stays in "
                             "the quarantine) or keep-quarantined (the quarantined clip replaces the new one)"
                             % len(conflicts))
        if args.on_conflict == "keep-quarantined":
            plan = plan + [e for e in clips if e not in plan]

    # Listings that stayed in the file: the older release has no field for the lifecycle or
    # the hub-observed activity and declaration facts, so its writes dropped them. Put them
    # back from the pre-rollback copy, per slug, only where they are absent now: a value the
    # newer release wrote is never overwritten, a record deleted meanwhile is not resurrected
    # and a record filed meanwhile stays pending. (This also covers a quarantined listing the
    # older release filed again: its record is current, its lifecycle comes back.)
    orig = load_json(os.path.join(qdir, "directory.json.orig"), "directory.json.orig") or {}
    restored_fields = []
    for slug, before in (orig.get("muds") or {}).items():
        cur = new_muds.get(slug)
        if not isinstance(cur, dict) or not isinstance(before, dict):
            continue
        changed = False
        for field in LISTING_STORE_FIELDS:
            if field in before and field not in cur:
                cur[field] = before[field]
                changed = True
        if changed:
            new_muds[slug] = cur
            restored_fields.append(slug)
    new_directory["muds"] = new_muds

    # Blocks: current file (written by the older release) plus what was quarantined.
    if state.blocks_file is None:
        new_blocks = {"version": LEGACY_BLOCKS_VERSION, "blocks": []}
    else:
        new_blocks = {"version": state.blocks_file.get("version", LEGACY_BLOCKS_VERSION),
                      "blocks": list(state.blocks_file.get("blocks") or []),
                      "lifted": list(state.blocks_file.get("lifted") or [])}
    current_by_key = {}
    for raw in new_blocks["blocks"]:
        current_by_key[(raw.get("kind"), raw.get("target"))] = raw
    merged_history = list(new_blocks.get("lifted") or [])
    have = {(r.get("kind"), r.get("target"), r.get("at"), r.get("lifted_at")) for r in merged_history}
    reattached, expired_on_restore, lifted_meanwhile, expired_meanwhile, reput_meanwhile = [], [], [], [], []
    for raw in kept:
        key = (raw.get("kind"), raw.get("target"))
        cur = current_by_key.get(key)
        if cur is None:
            # Gone from the file while the older release ran: lifted by hand (apply's LIFT BY
            # HAND, at or before the expiry) or removed some other way; the older release kept
            # no record of who or when. A time-limited block whose expiry has passed by now is
            # the expired record the hub's own sweep would have written, purged 90 days after
            # that expiry — the same record as if it had still been in the file (below), so the
            # purge date never depends on when the operator got to it. Only a block lifted
            # before its expiry (or a permanent one) is recorded as lifted now, the one time
            # the tool knows; its record is kept 90 days from here.
            rec = {k: raw[k] for k in ("kind", "target", "reason", "by", "at", "expires_at") if k in raw}
            expiry = parse_time(raw["expires_at"]) if raw.get("expires_at") else None
            if expiry is not None and expiry <= now:
                rec["state"] = "expired"
                rec["lifted_at"] = raw["expires_at"]
                rec["purge_at"] = (expiry + BLOCK_RETENTION).isoformat().replace("+00:00", "Z")
                expired_meanwhile.append(rec)
            else:
                rec["state"] = "lifted"
                rec["lifted_at"] = now.isoformat().replace("+00:00", "Z")
                rec["lifted_by"] = "rollback-guard"
                lifted_meanwhile.append(rec)
            merged_history.append(rec)
            have.add((rec.get("kind"), rec.get("target"), rec.get("at"), rec.get("lifted_at")))
        elif raw.get("expires_at") and cur.get("at") == raw.get("at") and not cur.get("expires_at"):
            # The same time-limited decision, still in force: give it its expiry back.
            cur["state"] = STATE_ACTIVE
            cur["expires_at"] = raw.get("expires_at")
            if parse_time(raw.get("expires_at")) <= now:
                expired_on_restore.append(raw)
            else:
                reattached.append(raw)
        elif raw.get("expires_at"):
            reput_meanwhile.append(raw)   # re-PUT by the operator under the older release: a new, permanent decision
    principal_restored, principal_expired_on_restore = [], []
    for raw in (manifest.get("blocks_principal") or []):
        if not isinstance(raw, dict) or not is_principal_target(raw.get("kind"), raw.get("target")) or not valid_principal_target(raw.get("target")):
            raise GuardError("manifest blocks_principal has an invalid principal target; refusing ambiguous migration")
        key = (raw.get("kind"), raw.get("target"))
        if key in current_by_key:
            continue  # operator re-PUT the same target during the window: keep the newer decision
        rec = {k: raw[k] for k in ("kind", "target", "reason", "by", "at", "expires_at") if k in raw}
        expiry = parse_time(raw["expires_at"]) if raw.get("expires_at") else None
        if expiry is not None and expiry <= now:
            rec["state"] = "expired"
            rec["lifted_at"] = raw["expires_at"]
            rec["purge_at"] = (expiry + BLOCK_RETENTION).isoformat().replace("+00:00", "Z")
            merged_history.append(rec)
            principal_expired_on_restore.append(rec)
        else:
            rec["state"] = STATE_ACTIVE
            new_blocks["blocks"].append(rec)
            principal_restored.append(rec)
        current_by_key[key] = rec
    for raw in history:
        k = (raw.get("kind"), raw.get("target"), raw.get("at"), raw.get("lifted_at"))
        if k not in have:
            merged_history.append(raw)
            have.add(k)
    if merged_history:
        new_blocks["lifted"] = merged_history
        new_blocks["version"] = BLOCKS_VERSION
    elif reattached or expired_on_restore:
        new_blocks["version"] = BLOCKS_VERSION

    if any(is_principal_target(r.get("kind"), r.get("target")) for r in (list(new_blocks["blocks"]) + list(merged_history))):
        new_blocks["version"] = PRINCIPAL_BLOCKS_VERSION
        new_blocks["lifted"] = merged_history

    overdue = [r for r in merged_history if purge_date_of(r) is not None and purge_date_of(r) <= now]
    print("restore would: put back %d clip(s) with their media; put back %d pending or hidden listing(s) verbatim%s; "
          "re-attach %d retained record(s); "
          "re-attach the expiry of %d time-limited block(s) (%d already past); record %d block(s) lifted meanwhile, "
          "%d as expired at their original expiry (lifted by hand after it); "
          "%d re-PUT meanwhile stay permanent; write blocks.json version %d"
          % (len(plan), len(listings_back), " (%d filed again meanwhile get their lifecycle back)" % len(refilled) if refilled else "",
             len(history), len(reattached) + len(expired_on_restore), len(expired_on_restore),
             len(lifted_meanwhile), len(expired_meanwhile), len(reput_meanwhile), new_blocks["version"]))
    if overdue:
        print("  NOTE  %d retained record(s) are past their purge date; the hub purges them when it starts" % len(overdue))
    if principal_restored or principal_expired_on_restore:
        print("principal-scoped block(s) returning from quarantine: %d in force, %d expired at their original expiry"
              % (len(principal_restored), len(principal_expired_on_restore)))
    actions = bool(plan or listings_back or refilled or history or lifted_meanwhile or expired_meanwhile or reattached
                    or expired_on_restore or restored_fields or principal_restored or principal_expired_on_restore)
    if not actions:
        manifest["restored_at"] = now.isoformat().replace("+00:00", "Z")
        write_file_atomic(os.path.join(qdir, "manifest.json"), dump_json(manifest), qdir)
        print("nothing to put back: every kept block is still in force unchanged and no clip or record was quarantined; "
              "quarantine marked restored")
        return EXIT_OK
    if not args.yes:
        raise GuardError("re-run with --yes to restore", EXIT_REFUSED)

    # Media first (copied, hash-checked), then the records, then the copies go.
    new_directory_clips = dict(new_directory.get("clips") or {})
    os.makedirs(state.clips_dir, exist_ok=True)
    for entry in plan:
        clip_id = entry["clip_id"]
        for rel in entry.get("files") or []:
            src = os.path.join(qdir, rel)
            dst = os.path.join(state.clips_dir, os.path.basename(rel))
            if os.path.lexists(dst) and args.on_conflict == "keep-quarantined":
                os.unlink(dst)
            if not os.path.lexists(dst):
                shutil.copy2(src, dst)
                if sha256_file(dst) != manifest["files"][rel]:
                    raise GuardError("restoring %s did not copy byte for byte" % dst, EXIT_FAILED)
        if entry.get("record") is not None:
            new_directory_clips[clip_id] = entry["record"]
    new_directory["clips"] = new_directory_clips
    # directory.json is written only when there was one, or a clip record or a listing
    # goes back into it: orphan media alone does not conjure a directory file the hub
    # never had.
    if state.directory is not None or new_directory_clips or new_directory.get("muds"):
        write_file_atomic(state.directory_path, dump_json(new_directory),
                          state.directory_path if state.directory is not None else state.data_dir)
    write_file_atomic(state.blocks_path, dump_json(new_blocks), state.blocks_path if state.blocks_file is not None else state.data_dir)

    manifest["restored_at"] = now.isoformat().replace("+00:00", "Z")
    manifest["restore_summary"] = {"clips": [e["clip_id"] for e in plan], "conflicts": conflicts, "on_conflict": args.on_conflict,
                                   "listings_restored": listings_back, "listings_refilled_meanwhile": refilled,
                                   "listing_fields_restored": restored_fields,
                                   "history_reattached": len(history), "expiry_reattached": [r.get("target") for r in reattached],
                                   "expired_on_restore": [r.get("target") for r in expired_on_restore],
                                   "lifted_meanwhile": [r.get("target") for r in lifted_meanwhile],
                                   "expired_meanwhile": [r.get("target") for r in expired_meanwhile],
                                   "reput_meanwhile": [r.get("target") for r in reput_meanwhile],
                                   "principal_blocks_restored": [r.get("target") for r in principal_restored]}
    write_file_atomic(os.path.join(qdir, "manifest.json"), dump_json(manifest), qdir)
    print("restored from %s" % qdir)
    if listings_back:
        print("  NOTE  %d listing(s) apply took out are back verbatim in their state: %s"
              % (len(listings_back), ", ".join(sorted(listings_back))))
    for slug in refilled:
        print("  NOTE  listing %s was filed again meanwhile (the older release published it, having no review step); "
              "its record stays and its lifecycle is back from the pre-rollback copy" % slug)
    if restored_fields:
        print("  NOTE  listing lifecycle and store-owned fields put back from the pre-rollback copy for: %s"
              % ", ".join(sorted(restored_fields)))
    for rec in expired_on_restore:
        print("  NOTE  block %s %s expired at %s while the older release kept it; this release records it as expired at start "
              "and purges the record 90 days after that expiry" % (rec.get("kind"), rec.get("target"), rec.get("expires_at")))
    for rec in lifted_meanwhile:
        print("  NOTE  block %s %s was lifted or removed during the rollback window; recorded as lifted by rollback-guard at %s"
              % (rec.get("kind"), rec.get("target"), rec["lifted_at"]))
    for rec in expired_meanwhile:
        print("  NOTE  block %s %s passed its expiry at %s during the rollback window and was lifted before restore; "
              "recorded as expired at that expiry (the older release kept no record of the lift), purged 90 days after it"
              % (rec.get("kind"), rec.get("target"), rec.get("expires_at")))
    print("next: start this release. Unlisted clip links (/clip/<id>) work again; unlisted stream links do not — "
          "broadcasters pair again and receive a fresh link.")
    print("the quarantine stays in place as the record of this rollback; %s" % RETENTION_NOTE)
    return EXIT_OK


# ---------------------------------------------------------------- plan / verify

def cmd_plan(args):
    state = State(args.data_dir, tool_now(args))
    describe(state)
    standing = standing_quarantines(state.data_dir)
    for qdir in find_quarantines(state.data_dir):
        print("note: quarantine %s exists (use verify or restore)%s" % (qdir, " — unrestored: rollback_launch.py runs under it" if qdir in standing else ""))
    if state.needs_apply():
        print("result: APPLY NEEDED before an older release starts here (see deploy/README.md \"Rollback guard\")")
        return EXIT_APPLY_NEEDED
    if state.time_limited:
        print("result: DECISION NEEDED (apply --accept-ttl-blocks, or act first)")
        return EXIT_APPLY_NEEDED
    if state.principal_in_force:
        print("result: DECISION NEEDED (apply --accept-principal-blocks to quarantine principal blocks for a -read-only older release, or lift them first)")
        return EXIT_APPLY_NEEDED
    if not standing:
        print("note: no quarantine recorded: apply --yes records that nothing needed quarantining, which "
              "rollback_launch.py requires before it starts an older release here")
    print("result: an older release may start on this data directory as it is (through rollback_launch.py)")
    return EXIT_OK


def cmd_verify(args):
    if not args.quarantine:
        raise GuardError("verify needs --from <quarantine directory>")
    manifest = verify_quarantine(args.quarantine)
    print("quarantine %s: intact" % args.quarantine)
    print("  taken at %s from %s; complete=%s restored_at=%s"
          % (manifest.get("created_at"), manifest.get("data_dir"), manifest.get("complete"), manifest.get("restored_at")))
    clips = manifest.get("clips") or []
    print("  clips: %d (%s)" % (len(clips), ", ".join(e.get("clip_id") for e in clips) or "none"))
    listings = manifest.get("listings") or []
    print("  listings not listed: %d (%s)" % (len(listings), ", ".join(
        "%s (%s)" % (e.get("slug"), listing_state(e.get("record") or {})) for e in listings) or "none"))
    history = manifest.get("blocks_history") or []
    print("  retained block records: %d; time-limited blocks kept as permanent: %d" % (len(history), len(manifest.get("blocks_time_limited") or [])))
    principal_blocks = manifest.get("blocks_principal") or []
    if principal_blocks:
        print("  principal-scoped broadcaster blocks held for restore (unenforced by the older release): %d" % len(principal_blocks))
    latest = None
    for raw in history:
        when = purge_date_of(raw)
        if when and (latest is None or when > latest):
            latest = when
    if latest:
        overdue = latest <= now_utc()
        print("  latest purge date among them: %s%s" % (latest.isoformat().replace("+00:00", "Z"),
                                                      " (passed: the hub would have purged these by now)" if overdue else ""))
    for item in manifest.get("lift_by") or []:
        print("  lift-by reminder for the older release: %s %s at %s" % (item.get("kind"), item.get("target"), item.get("expires_at")))
    print("  %s" % RETENTION_NOTE)
    return EXIT_OK


# ---------------------------------------------------------------- entry

def build_parser():
    p = argparse.ArgumentParser(prog=TOOL, description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="command")
    for name, help_text in (("plan", "report what an older release would do with this data directory"),
                            ("apply", "quarantine what an older release would misread; write blocks.json version 1"),
                            ("restore", "put a quarantine back before starting this release again")):
        sp = sub.add_parser(name, help=help_text, description=help_text)
        sp.add_argument("--data-dir", required=True, help="the hub's -data-dir (stop the hub first)")
        sp.add_argument("--skip-process-check", action="store_true", help="do not refuse when mudcast-server runs on this data directory")
        if name == "apply":
            sp.add_argument("--yes", action="store_true", help="perform the change (without it, print the plan only)")
            sp.add_argument("--accept-ttl-blocks", action="store_true", help="keep time-limited blocks in force as permanent for the older release")
            sp.add_argument("--accept-principal-blocks", action="store_true",
                            help="quarantine principal-scoped blocks out of the legacy handle file for a -read-only older release")
        if name == "restore":
            sp.add_argument("--from", dest="quarantine", help="the quarantine directory (default: the only one)")
            sp.add_argument("--yes", action="store_true", help="perform the restore (without it, print the plan only)")
            sp.add_argument("--on-conflict", choices=("refuse", "keep-new", "keep-quarantined"), default="refuse",
                            help="what to do when the older release saved a clip with a quarantined id (default refuse)")
    sv = sub.add_parser("verify", help="check a quarantine directory's integrity")
    sv.add_argument("--from", dest="quarantine", required=True, help="the quarantine directory")
    for name, sp in sub.choices.items():
        sp.add_argument("--proc-root", default="/proc", help=argparse.SUPPRESS)
        if name != "verify":
            sp.add_argument("--now", help=argparse.SUPPRESS)
    return p


def main(argv=None):
    parser = build_parser()
    args = parser.parse_args(argv)
    if not getattr(args, "command", None):
        parser.print_help()
        return EXIT_REFUSED
    try:
        if args.command == "plan":
            return cmd_plan(args)
        if args.command == "apply":
            return cmd_apply(args)
        if args.command == "restore":
            return cmd_restore(args)
        if args.command == "verify":
            return cmd_verify(args)
    except GuardError as exc:
        print("%s: %s" % ("error" if exc.exit_code != EXIT_APPLY_NEEDED else "apply needed", exc), file=sys.stderr)
        return exc.exit_code
    except OSError as exc:
        print("error: %s" % exc, file=sys.stderr)
        return EXIT_FAILED
    return EXIT_REFUSED


if __name__ == "__main__":
    sys.exit(main())
