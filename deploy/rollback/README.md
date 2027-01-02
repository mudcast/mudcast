# Rollback guard and rollback launcher

`rollback_guard.py` moves a MUDcast hub data directory to an older `mudcast-server`
release and back without letting that release serve or destroy what it cannot
read: clips saved from unlisted streams, pending or hidden MUD listings, retained
(lifted or expired) block records and block expiries. Nothing an older release
would publish that this release does not publish stays in its reach: a pending or
hidden listing leaves `directory.json` for the duration and comes back in its
state, so the downgrade window is closed, not merely warned about.

`rollback_launch.py` is the only supported way to **start** the older release.
Nothing in an older binary refuses unprepared data: the previous release in
production before this one (`d665a325…`) has no block code at all — it starts on
a version 2 `blocks.json` without a word, lists unlisted clips, publishes
pending and hidden listings, and lets a blocked broadcaster pair, ingest and be
announced. The launcher is the service's `ExecStart` during a rollback
(`rollback.conf`, a systemd drop-in) and refuses — so the hub stays down and
viewers get the static site — unless **all** of these hold:

1. `rollback_guard.py apply` ran to completion on this data directory: a
   complete, intact, unrestored quarantine exists for it (`--from` to pick one
   of several; `apply --yes` also records a manifest when there was nothing to
   take out, so the rule is absolute);
2. the data is unchanged since: this release did not run there meanwhile and
   write something the older release would misread (an unlisted clip, a record
   with a status other than `listed`, a version 2 `blocks.json`). Listings the
   older release rewrote without a `status` key are in shape: a restart of it is
   legitimate;
3. the binary's SHA-256 is a **rehearsed** older release in
   `older-releases.json` (by that name, `mudcast-server`, so the guard's
   running-hub check sees it). An unknown binary is refused: serve the static
   site with the hub stopped until it has been rehearsed and added there with
   its evidence;
4. `-read-only` is in effect in the arguments, as the rehearsed policy for that
   binary requires: the previous release enforces no moderation block, and
   `-read-only` is what closes pairing, ingest (WebSocket and batch), clip
   saves and MUD verification with `503`, so nothing can be published or
   announced meanwhile. Go's flag parser is last-one-wins, so
   `-read-only -read-only=false` counts as off. No option overrides a policy.

On success the launcher replaces itself with the binary (`exec`), so the service
manager's main PID, signals and journal stay with the hub. `--check` does all of
the above and exits 0 without starting anything.

The procedure, the decision table and the rehearsal (including with the real
previous binary) are in [`../README.md`](../README.md) (*Rollback guard:
returning to an older release* and *Rollback launcher*); the privacy side is in
[`docs/DATA-INVENTORY.md`](../../docs/DATA-INVENTORY.md) §9.1 and §13.

Python 3 standard library only. The guard opens no socket, reads no secret and
starts no binary; the launcher reads the data directory, `older-releases.json`
and `/proc`, and starts exactly one binary it has verified. Run them on the
host, as the user that owns the data directory (or with `sudo`; rewritten files
keep the hub's mode and owner), with the hub stopped.

```sh
python3 rollback_guard.py plan    --data-dir /var/lib/mudcast
python3 rollback_guard.py apply   --data-dir /var/lib/mudcast --yes [--accept-ttl-blocks]
python3 rollback_launch.py --data-dir /var/lib/mudcast --binary /opt/mudcast/previous/mudcast-server --check -- \
    -addr 127.0.0.1:8787 -data-dir /var/lib/mudcast -web-dir /opt/mudcast/previous/web -read-only   # and the rest of the flag set
python3 rollback_guard.py restore --data-dir /var/lib/mudcast [--from /var/lib/mudcast/rollback-guard/<stamp>] --yes
python3 rollback_guard.py verify  --from /var/lib/mudcast/rollback-guard/<stamp>
```

Exit codes (both tools): **0** done, clean, or (launcher) started / would start;
**1** failed (a file cannot be read, a quarantine is not intact, the policy file
is broken, the binary could not be started); **2** refused — a prerequisite is
missing: a running hub, an unfinished apply, an unknown argument, a binary that
is not a rehearsed older release, `-read-only` not in effect, a quarantine that
was restored or taken from another directory; **3** apply needed or a decision
outstanding — there is something to quarantine, or a time-limited block in
force without `--accept-ttl-blocks` (plan and apply alike; nothing is written
until the decision is made), or, for the launcher, no quarantine for this data
directory or live data not in the shape apply leaves it. Every refusal names
its fix.
`apply` and `restore` without `--yes` only print what they would do.

Files: `rollback_guard.py`, `rollback_launch.py`, `older-releases.json` (the
rehearsed binaries and their policy — add a binary only with its rehearsal
evidence), `rollback.conf` (the systemd drop-in), the tests.

Run the tests offline from this directory: `python3 -I -B -m unittest`. They
build synthetic data directories in a temp directory. `test_rollback_guard.py`
models a release **with blocks but without retention** for the guard's file
transforms (what to take out, what to put back) and asserts the version check
`internal/hub/blocks_test.go` has always asserted; it is not the previous
binary in production, which has no blocks and refuses nothing. That binary's
behaviour and the gate that makes it safe to run are in `test_rollback_launch.py`
(`PreviousRelease`, and the launcher's every refusal and recovery, run from a
byte-identical copy beside a test policy). This release reading what the tools
write is covered by `go test ./internal/hub -run TestRollbackGuard` from the
repository root. The real binary is exercised only by
`NOTES/rollback_rehearsal.py` (its receipt is the evidence the policy file
points at).

Boundaries: streams, pairing grants and tokens are memory-only and cannot be
carried across a restart, so unlisted share links die at every rollback. Under
`-read-only` nobody can pair during the window, so no broadcaster gets a listed
link by accident; the alternative — running the older release by hand without
the hold — is exactly what the launcher refuses, and what the rehearsal
measures as the negative control. The quarantine under `<data-dir>/rollback-guard/`
is an operator-held copy the hub never purges; delete it once no roll-forward
is planned.
