#!/usr/bin/env python3
"""rollback-launch: the only supported way to start an older mudcast-server on a data
directory this release wrote.

Why this exists
---------------
rollback_guard.py (same directory) prepares a data directory for an older release: apply
quarantines what that release would misread or publish, restore puts it back afterwards.
Nothing in an older binary refuses data that was not prepared. The real previous release
(SHA-256 d665a325…, go1.26.9; NOTES/HANDOFF-LOCAL.md §31–§32) starts on a version 2
blocks.json with unlisted clips and unreviewed listings in the file and no word of warning,
publishes them, and enforces no moderation block at all — it has no block code. During such
a window a blocked broadcaster pairs, ingests and is announced. A runbook line cannot be
relied on under pressure; this script is the step that is impossible to forget when it is
the service's ExecStart.

What it checks before it starts anything (each refusal names the fix)
---------------------------------------------------------------------
  1. The binary is a regular executable file named mudcast-server (the guard's running-hub
     check, restore included, recognises a hub by that name) and its SHA-256 is a rehearsed
     older release in older-releases.json beside this script. An unknown binary is refused:
     serve the static site with the hub stopped until that binary has been rehearsed and
     added there with its evidence.
  2. That release's rehearsed policy. read_only (the default): -read-only must be in effect
     in the arguments — the previous release enforces no block, and -read-only is what closes
     pairing, ingest (WebSocket and batch), clip saves and MUD verification with 503, so
     nothing can be published or announced meanwhile. Go's flag parser is last-one-wins, so
     "-read-only -read-only=false" counts as off. full_stop: the binary is never started.
     No flag of this launcher overrides a policy.
  3. The arguments name this data directory, and no hub runs on it.
  4. A complete, intact, unrestored rollback-guard quarantine for this data directory exists:
     apply ran and finished. An unfinished one, a tampered one, one taken from another
     directory, or one already restored (the data is this release's again) is refused.
  5. The live data is still in the shape apply leaves it: this release did not run here
     meanwhile and write something the older release would misread. Recovery: restore (roll
     forward), or restore then apply again (roll back again); the message says both.

Only then does it replace itself with the binary (exec), so the service manager's main
PID, signals and journal stay with the hub. --check does all of the above and exits 0
without starting anything.

Exit codes: 0 started (with --check: everything is in place), 1 failed (the quarantine is
not intact, the policy file is broken, or the binary could not be started), 2 refused (a
prerequisite is missing: read the message), 3 apply needed (no quarantine for this data
directory, or the live data is not in the shape apply leaves it). Nothing here contacts a
network or reads a secret: it reads the data directory, older-releases.json and /proc, and
starts exactly one binary, which it has verified.

  python3 rollback_launch.py --data-dir /var/lib/mudcast --binary /opt/mudcast/previous/mudcast-server --check -- \\
      -addr 127.0.0.1:8787 -data-dir /var/lib/mudcast -web-dir /opt/mudcast/previous/web \\
      -packages-dir /opt/mudcast/previous/packages -production -require-auth -min-delay 30 -read-only
  python3 rollback_launch.py --data-dir /var/lib/mudcast --binary /opt/mudcast/previous/mudcast-server -- \\
      -addr 127.0.0.1:8787 -data-dir /var/lib/mudcast ... -read-only

Systemd: deploy/rollback/rollback.conf (a drop-in for mudcast-server.service) is ExecStart.
Runbook: deploy/README.md "Rollback launcher". Rehearsal with the real previous binary:
NOTES/rollback_rehearsal.py and its receipt.
"""

import argparse
import json
import os
import stat
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
if HERE not in sys.path:          # python3 -I does not add the script's directory
    sys.path.insert(0, HERE)
import rollback_guard  # noqa: E402

TOOL = "rollback-launch"
POLICY_FILENAME = "older-releases.json"
POLICY_FORMAT = 1
EXIT_OK, EXIT_FAILED, EXIT_REFUSED, EXIT_APPLY_NEEDED = 0, 1, 2, 3
READ_ONLY_FLAG = "-read-only"


class LaunchError(Exception):
    def __init__(self, message, exit_code=EXIT_REFUSED):
        super().__init__(message)
        self.exit_code = exit_code


# ---------------------------------------------------------------- policy

def load_policy(path):
    """older-releases.json: the older binaries this launcher may start, by SHA-256, with the
    policy each was rehearsed under. Fail closed: unreadable or malformed means nothing starts."""
    try:
        with open(path, "r", encoding="utf-8") as fh:
            doc = json.load(fh)
    except FileNotFoundError:
        raise LaunchError("no %s beside this script (%s): no older binary may start without one" % (POLICY_FILENAME, path))
    except (OSError, ValueError) as exc:
        raise LaunchError("%s at %s cannot be read (%s)" % (POLICY_FILENAME, path, exc), EXIT_FAILED)
    if not isinstance(doc, dict) or doc.get("format") != POLICY_FORMAT or not isinstance(doc.get("releases"), dict):
        raise LaunchError("%s at %s is not format %d with a releases object" % (POLICY_FILENAME, path, POLICY_FORMAT), EXIT_FAILED)
    return doc["releases"]


def policy_for(releases, digest):
    """The rehearsed policy for one binary, or None when it was never rehearsed.
    read_only is required unless the entry says false in so many words; full_stop only when true."""
    entry = releases.get(digest)
    if entry is None:
        return None
    if not isinstance(entry, dict):
        raise LaunchError("%s: the entry for %s is not an object" % (POLICY_FILENAME, digest), EXIT_FAILED)
    return {
        "read_only": entry.get("read_only", True) is not False,
        "full_stop": entry.get("full_stop") is True,
        "evidence": str(entry.get("evidence") or ""),
        "note": str(entry.get("note") or ""),
    }


# ---------------------------------------------------------------- checks

def check_binary(path):
    """A regular executable named mudcast-server. Returns its SHA-256."""
    try:
        st = os.stat(path)
    except OSError as exc:
        raise LaunchError("binary %s cannot be examined (%s)" % (path, exc))
    if not stat.S_ISREG(st.st_mode):
        raise LaunchError("binary %s is not a regular file" % path)
    if not os.access(path, os.X_OK):
        raise LaunchError("binary %s is not executable" % path)
    if os.path.basename(path) != "mudcast-server":
        raise LaunchError("binary %s is not named mudcast-server: the guard's running-hub check (restore included) "
                          "recognises a hub by that name, so a hub started under another name would be invisible to it; "
                          "copy or link it under that name" % path)
    return rollback_guard.sha256_file(path)


def read_only_in_effect(server_args):
    """Whether the hub's flag parser would end up with -read-only set: Go's flag package takes
    the last occurrence, and accepts -flag, -flag=true and -flag=false."""
    effective = False
    for arg in server_args:
        if arg == READ_ONLY_FLAG or arg == READ_ONLY_FLAG + "=true":
            effective = True
        elif arg == READ_ONLY_FLAG + "=false":
            effective = False
    return effective


def check_policy(server_args, policy, digest, binary):
    where = " (%s)" % policy["evidence"] if policy["evidence"] else ""
    if policy["full_stop"]:
        raise LaunchError("binary %s (sha256 %s) was rehearsed and -read-only did not suffice%s: it is never started. "
                          "The rollback is static-only — serve the previous web tree with the hub stopped"
                          % (binary, digest, where))
    if policy["read_only"] and not read_only_in_effect(server_args):
        raise LaunchError("-read-only is not in effect for %s (sha256 %s). This older release enforces no moderation block — "
                          "it has none — so without -read-only a blocked broadcaster pairs, ingests and is announced for the "
                          "whole window; -read-only closes pairing, ingest, clip saves and MUD verification with 503. "
                          "Add -read-only to the server arguments; no option of this launcher overrides that" % (binary, digest))


def check_data_dir_arg(server_args, data_dir):
    named = rollback_guard.data_dir_of(["mudcast-server"] + server_args, os.getcwd())
    if named != data_dir:
        raise LaunchError("the server arguments do not name this data directory: --data-dir is %s, the hub would run on %s; "
                          "pass -data-dir %s among the server arguments" % (data_dir, named, data_dir))


def pick_quarantine(data_dir, chosen):
    """The quarantine this rollback runs under: --from, or the only complete unrestored one."""
    root = os.path.join(data_dir, rollback_guard.QUARANTINE_DIRNAME)
    if chosen:
        qdir = os.path.realpath(chosen)
        if os.path.dirname(qdir) != root or not os.path.isdir(qdir):
            raise LaunchError("--from %s is not a quarantine directory under %s" % (chosen, root))
        manifest = rollback_guard.read_manifest(qdir)
        if not manifest.get("complete"):
            raise LaunchError("quarantine %s is incomplete (its apply did not finish); nothing starts under it" % qdir)
        if manifest.get("restored_at"):
            raise LaunchError("quarantine %s was restored at %s: the data is this release's again, do not start an older "
                              "release on it (apply again for a new rollback)" % (qdir, manifest["restored_at"]))
        return qdir, manifest
    for qdir in rollback_guard.incomplete_quarantines(data_dir):
        raise LaunchError("an unfinished apply exists (%s): its *.orig copies hold the files as they were; inspect it by "
                          "hand before starting anything" % qdir)
    standing = rollback_guard.standing_quarantines(data_dir)
    if not standing:
        if rollback_guard.find_quarantines(data_dir):
            raise LaunchError("every quarantine under %s was restored already: the data is this release's again, do not start "
                              "an older release on it (apply again for a new rollback)" % root)
        raise LaunchError("no rollback-guard quarantine under %s: apply has not run on this data directory, and an older "
                          "release started here would list unlisted clips, publish pending or hidden listings and enforce "
                          "no block. Run rollback_guard.py apply first (deploy/README.md \"Rollback guard\")" % root,
                          EXIT_APPLY_NEEDED)
    if len(standing) > 1:
        raise LaunchError("several unrestored quarantines exist; pass --from with the one this rollback runs under: %s"
                          % ", ".join(standing))
    return standing[0], rollback_guard.read_manifest(standing[0])


def check_live_data(data_dir, qdir):
    """The live files are in the shape apply leaves them. Anything that only this release
    writes (an unlisted clip, a record with a present status other than listed, a version 2 or 3
    blocks.json, a retained block record) means it ran here meanwhile: refuse. Records the older
    release rewrote without a status key are in shape (a restart of it is legitimate)."""
    state = rollback_guard.State(data_dir, rollback_guard.now_utc())
    hazards = state.launch_hazards()
    if not hazards:
        return state
    raise LaunchError("the live data is not in the shape apply leaves it (an older release would: %s): this release ran on "
                      "%s after apply, or the quarantine belongs to other data. Nothing starts. To roll forward: "
                      "rollback_guard.py restore --data-dir %s --from %s --yes. To roll back again: restore as above, then "
                      "apply, then launch" % ("; ".join(hazards), data_dir, data_dir, qdir), EXIT_APPLY_NEEDED)


# ---------------------------------------------------------------- entry

def build_parser():
    p = argparse.ArgumentParser(prog=TOOL, description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--data-dir", required=True, help="the hub's -data-dir, prepared by rollback_guard.py apply")
    p.add_argument("--binary", required=True, help="the older release's mudcast-server (by that name; verified against older-releases.json)")
    p.add_argument("--from", dest="quarantine", help="the quarantine to run under (default: the only complete unrestored one)")
    p.add_argument("--check", action="store_true", help="verify everything and exit 0 without starting the binary")
    p.add_argument("--skip-process-check", action="store_true", help="do not refuse when mudcast-server runs on this data directory")
    p.add_argument("--proc-root", default="/proc", help=argparse.SUPPRESS)
    p.add_argument("server_args", nargs=argparse.REMAINDER, metavar="-- ARGS",
                   help="the server arguments, including -data-dir <this directory> and -read-only")
    return p


def run(args):
    server_args = list(args.server_args)
    if server_args and server_args[0] == "--":
        server_args = server_args[1:]
    if not server_args:
        raise LaunchError("no server arguments after -- (the hub needs at least -data-dir %s and -read-only)" % args.data_dir)
    data_dir = os.path.realpath(args.data_dir)
    if not os.path.isdir(data_dir):
        raise LaunchError("data directory %s does not exist" % args.data_dir)

    # 1. the binary, and whether it may ever run here
    binary = os.path.realpath(args.binary)
    digest = check_binary(binary)
    releases = load_policy(os.path.join(HERE, POLICY_FILENAME))
    policy = policy_for(releases, digest)
    if policy is None:
        raise LaunchError("binary %s (sha256 %s) is not a rehearsed older release: it is not in %s. Refusing to start it on %s. "
                          "Serve the static site with the hub stopped until that binary has been rehearsed "
                          "(deploy/README.md \"Rehearsal with the real previous binary\") and added there with its evidence"
                          % (binary, digest, POLICY_FILENAME, data_dir))
    # 2. its policy
    check_policy(server_args, policy, digest, binary)
    # 3. this data directory, and nothing running on it
    check_data_dir_arg(server_args, data_dir)
    if args.skip_process_check:
        print("NOTE  process check skipped: make sure no hub is running on %s" % data_dir)
    else:
        pids = rollback_guard.running_servers(data_dir, proc_root=args.proc_root)
        if pids:
            raise LaunchError("mudcast-server (pid %s) is running on %s; stop it first" % (", ".join(map(str, pids)), data_dir))
    # 4. the quarantine
    qdir, manifest = pick_quarantine(data_dir, args.quarantine)
    rollback_guard.verify_quarantine(qdir)
    if os.path.realpath(manifest.get("data_dir") or "") != data_dir:
        raise LaunchError("quarantine %s was taken from %s, not from this data directory (%s)" % (qdir, manifest.get("data_dir"), data_dir))
    # 5. the live data
    state = check_live_data(data_dir, qdir)

    print("%s: binary %s sha256 %s — rehearsed older release%s%s" % (
        TOOL, binary, digest, ": %s" % policy["note"] if policy["note"] else "",
        " (%s)" % policy["evidence"] if policy["evidence"] else ""))
    print("%s: policy: -read-only required and in effect — pairing, ingest, clip saves and MUD verification answer 503; "
          "nothing can be published or announced meanwhile" % TOOL)
    print("%s: quarantine %s: complete, intact, taken %s, not restored (clips %d, listings %d, retained block records %d, "
          "blocks in force %d%s)" % (TOOL, qdir, manifest.get("created_at"), len(manifest.get("clips") or []),
                                     len(manifest.get("listings") or []), len(manifest.get("blocks_history") or []),
                                     len(manifest.get("blocks_kept") or []),
                                     " — the older release enforces none of them" if manifest.get("blocks_kept") else ""))
    principal_q = manifest.get("blocks_principal") or []
    if principal_q:
        print("%s: quarantine also holds %d principal-scoped broadcaster block(s): an older binary cannot enforce them; "
              "they return on restore, and -read-only closes pairing and ingest for the whole window" % (TOOL, len(principal_q)))
    print("%s: live data in the older release's shape: %d unlisted clip(s), %d not listed, blocks.json %s%s"
          % (TOOL, len(state.unlisted_clips()),
             state.not_listed - len(state.rewritten_by_older_release()),
             "version %d" % state.blocks_version if state.blocks_version is not None else "absent",
             "; %d listing(s) the older release rewrote without a status key (in shape)" % len(state.rewritten_by_older_release())
             if state.rewritten_by_older_release() else ""))
    if args.check:
        print("%s: --check: everything needed to start the older release is in place; not starting" % TOOL)
        return EXIT_OK
    print("%s: starting %s" % (TOOL, " ".join([binary] + server_args)))
    sys.stdout.flush()
    sys.stderr.flush()
    try:
        os.execv(binary, [binary] + server_args)
    except OSError as exc:
        raise LaunchError("could not start %s: %s" % (binary, exc), EXIT_FAILED)
    return EXIT_FAILED  # not reached when exec succeeds


def main(argv=None):
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        return run(args)
    except LaunchError as exc:
        print("%s: %s" % (TOOL, exc), file=sys.stderr)
        return exc.exit_code
    except rollback_guard.GuardError as exc:
        print("%s: %s" % (TOOL, exc), file=sys.stderr)
        return exc.exit_code
    except OSError as exc:
        print("%s: %s" % (TOOL, exc), file=sys.stderr)
        return EXIT_FAILED


if __name__ == "__main__":
    sys.exit(main())
