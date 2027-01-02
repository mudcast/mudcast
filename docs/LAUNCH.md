# Launch gates (release checklist)

Record outcomes in the [acceptance checklist](ACCEPTANCE.md) against the exact candidate.

`mudcast.org` is not launched. This checklist records what must be true — with dated evidence — before any public launch from this repository. It does not publish, upload, or deploy anything. Work through [`PREDEPLOY.md`](PREDEPLOY.md) on a staging host you own, with synthetic data only, and record the revision, date, and result of each item.

## Sequencing

1. **Static-only fallback first.** Rehearse serving the staged static preview (`web/`, `packages/`, packaged site) with ingest stopped. The hub has a single built-in "public writes closed" switch for this: start it with `-read-only` (default off; restart without the flag to reopen writes). While it is on, new ingest (`GET /v1/ingest`, `POST /v1/ingest/batch`), clip creation (`POST /v1/streams/{id}/clips`), MUD verification (`POST /v1/muds/verify`), and device pairing (`POST /v1/device/*`, `GET /v1/device/lookup`) answer `503` with no CORS grant, while reads (`GET /v1/streams*`, `/v1/watch/*`, `/packages/*`, static preview), health (`GET /readyz`), revocation (`POST /v1/device/revoke`, `POST /auth/logout`), and the operator socket keep working. `-read-only` gates new requests only: already-established WebSocket connections, the MSSP crawler, and webhooks for existing streams are unaffected, so stopping the service or the stream is still the full shutdown — see the rollback steps in [`PREDEPLOY.md`](PREDEPLOY.md).
2. **Rehearsal with named roles.** Operator, broadcaster, viewer, and accessibility tester each have a named person for the rehearsal run; record who played each role.
3. **Pin the release.** SDK, spec fixtures, and conformance suite are pinned to the release revision; build and test evidence matches that revision. The manual candidate workflow (below) produces the pinned build evidence; it does not by itself satisfy the remaining gates.

## Candidate evidence

- [ ] A [`release-candidate`](../.github/workflows/release-candidate.yml) run (`workflow_dispatch` only; see [`RELEASE.md`](RELEASE.md)) completed on the exact launch revision, and its artifact was copied out before the 30-day retention expiry. Record revision, date, run URL, and the container-rehearsal outcome (ran in CI, or ran locally with `make rehearse` and its image digest) in the launch record. A green run uploads no candidate artifact and proves only its own steps: `make release` on that SHA, an identical CLI rebuild, and — only if that input was on — the container rehearsal.
- [ ] The per-change evidence for the same revision is recorded with it: the `ci.yml` run and the `cli.yml` six-OS offline-install matrix run. Do not reuse runs from a different revision.
- [ ] Evidence is synthetic-only and scanned before sharing: no data directory, pairing grants, tokens, session secrets, or private MUD logs in anything attached to the launch record (see [`../SECURITY.md`](../SECURITY.md)).

## Gates

- [ ] Static-only fallback rehearsed and rollback tried (see [`PREDEPLOY.md`](PREDEPLOY.md)).
- [ ] Backup and restore rehearsed on the staging host; result recorded (date, revision, outcome).
- [ ] Pairing, delay, mask/blackout/panic, clip save/delete, and operator stop verified through the proxy with synthetic streams.
- [ ] Keyboard and screen-reader pass recorded; findings filed with synthetic reproductions. Blind-player sign-off is still pending for the v0.2 release candidate — do not claim validated accessibility until it happens. The approved human-testing sequence is the one in [B3](ACCEPTANCE.md#b-hosted-product): the other opening checks for the exact candidate pass (including a labelled, no-sign-in hosted `/demo` through the real player and a tested plain-text feedback contact), the operator records approval to invite screen-reader volunteers, and volunteers are invited to `https://mudcast.org/demo` with the [five-minute feedback guide](SCREEN-READER-FEEDBACK.md) and [walkthrough](AT-WALKTHROUGH.md) — no Node.js, installation or account required, local developer fallback preserved. Keep the human-test box open and track validation separately; an invitation is not a pass, and holding accessibility claims and broad outreach until recorded human results are reviewed is part of the sequence.
- [ ] Feedback channels named and working: public issues for synthetic-only reports, private vulnerability reporting for security (see [`../SECURITY.md`](../SECURITY.md)).
- [ ] Compatibility claims: rows in [`COMPATIBILITY.md`](COMPATIBILITY.md) are historical and undated. Re-run and re-record with a date and revision before citing them, or remove them.
- [ ] v1 claims gated on evidence: no v1 freeze claim until an independent implementation passes the same fixtures; no "released/stable" wording before a tagged release exists.
- [ ] Downloads, if published, carry checksums; note that checksums detect corruption and are not signatures.

## Platform evidence

- [ ] Each native download binary was run on its target operating system (Linux x64/ARM64, macOS x64/ARM64, Windows x64/ARM64), or the launch record states plainly which targets were not run. CI cross-compiles and checksum-verifies them and the `cli.yml` matrix proves the offline install path per OS; neither runs a foreign binary on its target.
- [ ] Compatibility re-runs happen locally or against a self-hosted hub with synthetic production — never by connecting CI or a candidate run to a public MUD. Record engine/client, date, and revision per row, or remove the row.

## Migration, privacy, and rollback evidence

- [ ] Data-format changes are rehearsed before launch. The repository has no migration runner: persistent state is the hub data directory (JSON directory store, saved clips, `revoked-sessions.json`). A release that changes that format needs a shipped, staging-tested migration and a downgrade note recorded with the candidate; the candidate workflow does not create one.
- [ ] Restore caveats recorded for the staging host: keeping the session secret stable (rotating it ends sessions and renames Google broadcasters); restoring an older data copy can revive signed-out sessions until they expire, and an older binary ignores `revoked-sessions.json`; in-flight pairings are memory-only and must be redone after restart. See [`../deploy/README.md`](../deploy/README.md).
- [ ] Rollback rehearsed as a host procedure (previous binary, `web/`, `packages/`, and data backup restored; `-read-only` hold tried; full stop distinguished from the hold), not inferred from the container rehearsal removing its own throwaway container. Text already delivered to viewers cannot be recalled.

## Distribution readiness

None of these steps is performed by any workflow in this repository; each is a separate, recorded human decision after the gates above:

- [ ] Tag created for the exact candidate revision, and "released/stable" wording used only from that point.
- [ ] Signing decided and executed outside CI, or the launch record states that downloads are checksum-only (`SHA256SUMS` is not a signature).
- [ ] npm publication decided explicitly, including the `private: true` flags currently on the CLI and client SDK packages; the `/downloads/` page shows the exact global CLI and local SDK install commands for the staged file names.
- [ ] Container image pushed (CI and the candidate workflow build only), and any Mudlet package submission completed, each with its own dated record.

## v1.0 and future releases

The sequence is the same for the v1.0 candidate and every later release: pin the revision and record per-component versions, run the candidate workflow and copy its evidence out, record the same-revision `ci.yml`/`cli.yml` evidence, rehearse staging backup/restore and rollback, refresh dated compatibility and platform records, complete the accessibility gate, and only then take the separate tagging/signing/publication decisions above. Keep the previous revision's evidence and backup until its successor passes staging. Component versions today differ (CLI `0.4.0-dev`, JS packages and client SDK `0.2.0`, protocol `mcsp/0.2`); the candidate evidence pins whatever versions the operator chose for that revision rather than aligning them automatically.

## Named feedback channel

- Public: GitHub issues on `github.com/mudcast/mudcast` — synthetic reproductions only, never private logs or credentials.
- Hosted-demo accessibility feedback from volunteers: plain text by email to `privacy@mudcast.org` (the existing contact in the privacy notice), with no account required and no attachments, recordings, real logs, or credentials. The address's end-to-end delivery subtask is complete: the operator confirmed on 2027-01-01 that a test message to `privacy@mudcast.org` reached the intended inbox. Keep that delivery in place before volunteers are invited under B3 (whose other checks still gate invitations).
- Security and confidential conduct reports: see [`../SECURITY.md`](../SECURITY.md) and [`../CODE_OF_CONDUCT.md`](../CODE_OF_CONDUCT.md).

Milestone context and the longer sequence live in [`../ROADMAP.md`](../ROADMAP.md).
