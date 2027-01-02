# Release build

Nothing here publishes, uploads or deploys. Publishing, tagging, signing,
pushing an image, and deploying are separate human decisions outside every
workflow in this repository; see the operator plan below and
[`LAUNCH.md`](LAUNCH.md).

## Dependency maintenance

[Dependabot](../.github/dependabot.yml) checks Go modules, the two npm apps, GitHub Actions and Docker base images on Mondays at 09:00 Eastern. The portable packages currently have no external npm dependencies. Update the directory list when adding manifests.

Review each PR and wait for the required checks. Compare Go and Node upgrades with the versions used in CI, containers and contributor instructions. Security updates can arrive between scheduled checks. No dependency update merges automatically.

The [dependency review workflow](../.github/workflows/dependency-review.yml) runs on every PR, including automated updates. Newly introduced high or critical advisories fail the check across runtime, development and unknown scopes. Review the job summary, upgrade the affected dependency or its parent and rerun CI. Check existing Dependabot alerts separately before release. A clean diff cannot establish that the base revision is free of known advisories.

## Contribution checks

- `make fmt-check` checks Go formatting. Use the Go version in `go.mod`.
- `node --test scripts/contribution.test.mjs scripts/wiring.test.mjs` checks suite registration, declared runtime dependencies and literal hosted URLs in portable source. Reviewers still check behavior, including dynamically constructed URLs.
- `make verify-server` compares two static builds byte for byte (the second uses a fresh build cache) on the same runner and toolchain. The CLI matrix separately checks repeat builds. Neither comparison proves reproducibility across machines.
- The PR metadata workflow reads the event JSON on open, edit, reopen, synchronization and transition to ready. It checks the conventional title and one explained documentation choice. Reviewers verify that the explanation matches the diff. The merge policy must require the check for it to block merges.

## Offline deployment tests

`make check-scripts` requires Python 3 and runs the bandwidth, rollback and retention tests with synthetic data. CI and `make release` both run this target. A missing interpreter fails the gate. Register new deployment suites here with an explicit discovery command in the Makefile. Run `node --test scripts/wiring.test.mjs` to catch unregistered suites.

## Pipeline map (existing boundaries, preserved)

- [`ci.yml`](../.github/workflows/ci.yml) — per push to `main` and per pull
  request: Go build/vet/test, JS packages and staging tests (with
  `REQUIRE_BROWSER=1`, redis-server and TinTin++ installed so suites do not
  skip silently), web/docs/site build, route smoke, the strict staged-site
  browser gate, and a container image **build only** (never pushed). The
  offline documentation checks (`make docs-check`) also run as their own
  fast job on the same triggers, and inside the packages job via
  `make test-node`.
- [`cli.yml`](../.github/workflows/cli.yml) — per push to `main` and per pull
  request: cross-compiles the CLI for six targets, rebuilds and requires
  identical `SHA256SUMS`, then runs the offline install/launcher checks on
  Linux (x64 and ARM), macOS (Apple silicon and Intel), and Windows (x64 and
  ARM). This is the platform-install evidence; record its run for a candidate
  SHA, do not assume an older run covers a newer SHA.
- [`release-candidate.yml`](../.github/workflows/release-candidate.yml) —
  manual only (`workflow_dispatch`, below). It adds no new build logic: it
  runs the same `make release`, CLI rebuild, and container rehearsal commands
  on one pinned revision and uploads the staged output as a short-lived
  Actions artifact. It does not replace the two workflows above.

All three run with `permissions: contents: read` and need no secrets. The
candidate workflow never connects to a public MUD and never uses a public
stream; validation is local/loopback with synthetic data only.

## Local staging (reproducible)

```sh
make clean              # make cli does not empty dist/cli/ here, so start clean
make release            # all gates, site, hub binary, CLI builds, downloads, verify, route smoke, site browser gate
make docker             # optional container image
make rehearse           # optional local rehearsal of that image
```

`make release` requires `packages/client` and `scripts/build-cli.sh` or
`scripts/build-cli.mjs`. `make site` (and so `make smoke`) rebuilds `dist/web/`,
which removes staged downloads. To restage them afterwards, run
`make cli downloads verify-downloads`.

`make test-staged-site` runs the staged-site browser suite against the existing
`dist/` without rebuilding it (`DIST=` selects another tree). It needs Node 22
and Chrome or Chromium, and a skip fails it. `make test-site` rebuilds first.

`make docs-check` is the offline documentation gate (links, anchors and guide
claims in `docs/docs.test.mjs` and `apps/docs/regressions.test.mjs`; no
network, browser or install). `make release` runs it exactly once, through
`check` → `test-node`; `make test-node` alone runs it too.

Ordering caveats that affect evidence, not just builds:

- `dist/manifest.json` is written by the site stage, **before** downloads are
  staged into `dist/web/downloads/`. Verify downloads with
  `dist/web/downloads/SHA256SUMS` and `dist/cli/SHA256SUMS`, not the manifest.
- `make release` runs the smoke probe, with downloads required, and then the
  staged-site browser gate. Neither is followed by another site build. A
  hand-run `make site` afterwards wipes the staged downloads again.

## Manual candidate workflow

Dispatch it from the Actions tab (**release-candidate → Run workflow**) on
the branch or tag that pins the candidate revision. There is no push, pull
request, schedule, or tag trigger: a candidate run is always a deliberate
operator action on a named revision (`github.sha` is recorded in the
evidence).

Inputs:

- `version_label` (default `candidate`) — short label for the artifact name;
  letters, digits, `.`, `_`, `-`, at most 64 characters. The workflow
  validates it before use and fails fast on anything else.
- `include_container_rehearsal` (default `true`) — also run `make docker`
  and `make rehearse` in the runner. Leave it on unless you will run the
  rehearsal locally and record that evidence separately.

What a run does, in order:

1. Checks out the pinned revision with `persist-credentials: false`, then
   Go from `go.mod` and Node 22 — the same versions as `ci.yml`.
2. Records revision, ref, run URL, UTC date, tool versions, and
   `git status --porcelain` (in a fresh checkout this must be empty) into
   `candidate-evidence/environment.txt`.
3. Installs the same integration tools as `ci.yml` (redis-server, TinTin++,
   headless Chromium), records which optional tools were found, and runs
   the policy test (`node --test scripts/release-candidate.test.mjs`)
   that guards this workflow's no-publish boundaries.
4. Runs `make clean`, then `make release` with `REQUIRE_INTEGRATED=1` and
   `REQUIRE_BROWSER=1`, teeing the full log to
   `candidate-evidence/make-release.log`. Search that log for `SKIP`
   before calling any suite tested.
5. Rebuilds the CLI (`node scripts/build-cli.mjs`) and requires
   `SHA256SUMS` identical to the first build, as `cli.yml` does.
6. If enabled, builds the image (`make docker`, tag
   `mudcast/mudcast:local`) and runs the local rehearsal
   (`make rehearse`, loopback only, synthetic secrets, no pulls, no host
   mounts), copying its kept evidence into the bundle.
7. On success only, assembles `candidate-evidence/evidence.md` and uploads
   one artifact: `dist/web`, `dist/packages`, `dist/bin`, `dist/cli`,
   `dist/manifest.json`, and `candidate-evidence/`, retained **30 days**.
   A failed run uploads no candidate artifact.

The artifact is evidence, not a release. Copy it out of GitHub before the
30 days expire and record the revision, date, and run URL against the gates
in [`LAUNCH.md`](LAUNCH.md). After expiry the run page and logs are the only
remnant, and they are not a substitute for the copied bundle.

A green candidate run does **not** prove: dated platform compatibility
re-runs, blind-player accessibility sign-off, an independent implementation
passing the protocol fixtures, staging-host backup/restore or rollback, or
readiness of any distribution channel. Those remain separate gates.

## Evidence bundle

Inside the artifact, `candidate-evidence/` contains:

- `environment.txt` — revision, ref, run URL, UTC date, labels/inputs, Go,
  Node and npm versions, clean-tree check, and optional tool presence.
- `make-release.log` — the full `make release` output for that revision.
- `cli-SHA256SUMS.first` and `cli-SHA256SUMS` — first build and rebuild;
  identical or the run fails.
- `downloads-SHA256SUMS` — checksums of the staged player downloads.
- `manifest.json` — the site-stage manifest (pre-downloads; see caveat above).
- `container-rehearsal.log` (pass and failure counts only) — only when the rehearsal ran.
- `evidence.md` — what ran, what explicitly did not run, and the caveats.
- `docs-review.md` — the recorded independent docs diff review (operator
  plan step 8). The workflow does not produce it: the reviewer writes it from
  the copied bundle and the pinned sources, and it is kept with the evidence.
  Empty fields mean the review has not happened.

The bundle contains no data directory, pairing grant, or credential, and the
rehearsal log redacts its synthetic token. Still scan any log before sharing
it publicly, and keep evidence synthetic-only: no private MUD logs, tokens,
or real player text (see [`../SECURITY.md`](../SECURITY.md)).

## Operator plan: v1.0 candidate, then future releases

Current component versions are not aligned and the workflow does not bump
them: the CLI reports `0.4.0-dev` (`cmd/mudcast/main.go`), the JS packages
and client SDK are `0.2.0`, and the wire protocol is `mcsp/0.2`. Before
dispatching a v1.0 candidate, the operator decides and records the exact
per-component versions for that revision; the candidate evidence then pins
them to the SHA for later comparison.

1. **Pin the revision.** Clean tree on the exact branch/tag to be baked.
   Record the full SHA. Do not dispatch from a dirty or moving ref.
2. **Dispatch release-candidate** on that ref (container rehearsal on, unless
   a local `make rehearse` run will be recorded separately with date and
   image digest). On success, copy the artifact out within 30 days.
3. **Record the linked evidence for the same SHA:** the `ci.yml` run and the
   `cli.yml` six-OS install matrix run for that revision. Cross-compiled
   binaries for non-Linux targets are built and checksum-verified in CI, not
   run on their target OSes; run each native binary on its target OS (Linux
   x64/ARM64, macOS x64/ARM64, Windows x64/ARM64) or record why not.
4. **Stage on a host you own** following [`PREDEPLOY.md`](PREDEPLOY.md) with
   synthetic data only: backup and restore into a clean data directory,
   `-read-only` hold, pairing/delay/mask/blackout/panic, clip save/delete,
   and operator stop. The container rehearsal removing its own throwaway
   container is not a host rollback rehearsal.
5. **Refresh platform evidence.** Re-run the
   [`COMPATIBILITY.md`](COMPATIBILITY.md) rows locally or against a
   self-hosted hub with synthetic production and record date + revision, or
   remove the claims. The existing rows are historical and undated.
6. **Accessibility gate.** Record the keyboard/screen-reader pass. Blind-
   player sign-off is still pending for the v0.2 release candidate; do not
   claim validated accessibility until it happens.
7. **Migration and privacy check.** There is no migration runner in this
   repository: persistent state is the hub data directory (JSON directory
   store, saved clips, `revoked-sessions.json`). Back it up before upgrade,
   test restore on staging, and keep the session secret stable (rotating it
   ends sessions and renames Google broadcasters; see
   [`../deploy/README.md`](../deploy/README.md)). Restoring an older data
   copy can revive signed-out sessions until they expire, and an older
   binary ignores `revoked-sessions.json` on rollback. In-flight pairings
   are memory-only and must be redone after any restart. This release's
   downgrade path is the rollback guard and the rollback launcher
   (`deploy/README.md` *Rollback guard* and *Rollback launcher*): the
   older binary is started only through `rollback_launch.py`, which refuses
   unless `rollback_guard.py apply` has moved unlisted clips, pending and
   hidden listings and retained block records out of reach, the data is
   unchanged since, the binary is a rehearsed one and `-read-only` is in
   effect (the previous release enforces no moderation block and refuses
   nothing on its own); `restore` runs before this release starts again.
   The previous binary is not in this repository: the runbook's *Rehearsal
   with the real previous binary* (`deploy/README.md`, performed by
   `NOTES/rollback_rehearsal.py`) is what turns the model into evidence, and
   its result belongs in `docs/ACCEPTANCE.md`. Any future release that changes the data format must ship
   and rehearse its migration (and downgrade note) before its candidate
   run — the workflow will not invent one.
8. **Independent docs diff review (mandatory, recorded).** A reviewer who
   is not the candidate's preparer diffs the documentation at the pinned
   candidate SHA against the previous release (record its ref/tag) and
   checks that the staged site in the candidate artifact matches the
   source docs on that SHA. Record it with the copied evidence as
   `docs-review.md`: previous-release ref, candidate SHA, reviewer, date,
   diff scope and result, staged routes checked, and findings or fixes.
   Leave fields empty until the review has actually happened — a blank
   or self-signed record is not evidence, and a green `make docs-check`
   does not substitute for the diff. The candidate is not ready for the
   distribution decisions below until this record exists.
9. **Distribution decisions (human, outside the workflow).** Nothing above
   tags, signs, pushes, or publishes. Still to decide and execute separately:
   the tag itself; signing (`SHA256SUMS` detects corruption,
   it is not a signature); the npm `private: true` flags on the CLI and
   client packages; container registry push (CI builds only); and the
   Mudlet package submission. Check the staged `/downloads/` page shows the
   exact commands below with the staged file names.
10. **Rollback readiness before launch.** Previous binary, `web/`, `packages/`
   and data backup held until the new revision passes staging smoke; the
   `-read-only` hold and full-stop steps are in
   [`PREDEPLOY.md`](PREDEPLOY.md). Text already delivered cannot be recalled.

Future releases repeat the same sequence per revision: pin, dispatch, copy
evidence out, independent docs diff review against the previous release with
the staged site checked on the pinned candidate, staging rehearsal, dated
compat/platform records, then separate distribution decisions. Keep the
previous candidate's evidence and backup until its successor has passed
staging.

## Test tools

Mudlet tests need `redis-server`. The TinTin++ end-to-end test needs `tt++` and
util-linux `script`. Both skip when the tool is missing, so check the skip count
before calling a release tested.

## Downloads

A hub serving `dist/web/` offers them at `/downloads/`. None of them need Go.
Native binaries need no Node.js either. The npm tarballs need Node.js:

- Players install only the CLI tarball, globally:
  `npm install -g --offline ./mudcast-0.4.0-dev.tgz`
- Developers install only the client SDK tarball, locally in a development
  project (never globally):
  `npm install --offline ./mudcast-client-0.2.0.tgz`

Also offered: `mudcast.mpackage` for Mudlet, `mudcast.tin` for TinTin++,
`LICENSE.txt`, `THIRD-PARTY-LICENSES.txt` and `SHA256SUMS`.

The container image builds and includes them.

## Manual checks

- Install `mudcast.mpackage` in the Mudlet GUI and run `mc help`.
- Run each native binary on its target operating system.
- Run `make verify-downloads`: it checks `SHA256SUMS`, then installs the CLI
  tarball alone into a global prefix and the SDK tarball alone into a local
  project, offline.
- Open `/downloads/` and confirm the page shows the exact global CLI command
  and the exact local SDK command above, using the staged file names.
- `SHA256SUMS` detects corruption. It is not a signature.
