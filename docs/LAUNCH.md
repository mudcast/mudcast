# Launch gates (release checklist)

`mudcast.org` is not launched. This checklist records what must be true — with dated evidence — before any public launch from this repository. It does not publish, upload, or deploy anything. Work through [`PREDEPLOY.md`](PREDEPLOY.md) on a staging host you own, with synthetic data only, and record the revision, date, and result of each item.

## Sequencing

1. **Static-only fallback first.** Rehearse serving the staged static preview (`web/`, `packages/`, packaged site) with ingest stopped. The hub has a single built-in "public writes closed" switch for this: start it with `-read-only` (default off; restart without the flag to reopen writes). While it is on, new ingest (`GET /v1/ingest`, `POST /v1/ingest/batch`), clip creation (`POST /v1/streams/{id}/clips`), MUD verification (`POST /v1/muds/verify`), and device pairing (`POST /v1/device/*`, `GET /v1/device/lookup`) answer `503` with no CORS grant, while reads (`GET /v1/streams*`, `/v1/watch/*`, `/packages/*`, static preview), health (`GET /readyz`), revocation (`POST /v1/device/revoke`, `POST /auth/logout`), and the operator socket keep working. `-read-only` gates new requests only: already-established WebSocket connections, the MSSP crawler, and webhooks for existing streams are unaffected, so stopping the service or the stream is still the full shutdown — see the rollback steps in [`PREDEPLOY.md`](PREDEPLOY.md).
2. **Rehearsal with named roles.** Operator, broadcaster, viewer, and accessibility tester each have a named person for the rehearsal run; record who played each role.
3. **Pin the release.** SDK, spec fixtures, and conformance suite are pinned to the release revision; build and test evidence matches that revision.

## Gates

- [ ] Static-only fallback rehearsed and rollback tried (see [`PREDEPLOY.md`](PREDEPLOY.md)).
- [ ] Backup and restore rehearsed on the staging host; result recorded (date, revision, outcome).
- [ ] Pairing, delay, mask/blackout/panic, clip save/delete, and operator stop verified through the proxy with synthetic streams.
- [ ] Keyboard and screen-reader pass recorded; findings filed with synthetic reproductions. Blind-player sign-off is still pending for the v0.2 release candidate — do not claim validated accessibility until it happens.
- [ ] Feedback channels named and working: public issues for synthetic-only reports, private vulnerability reporting for security (see [`../SECURITY.md`](../SECURITY.md)).
- [ ] Compatibility claims: rows in [`COMPATIBILITY.md`](COMPATIBILITY.md) are historical and undated. Re-run and re-record with a date and revision before citing them, or remove them.
- [ ] v1 claims gated on evidence: no v1 freeze claim until an independent implementation passes the same fixtures; no "released/stable" wording before a tagged release exists.
- [ ] Downloads, if published, carry checksums; note that checksums detect corruption and are not signatures.

## Named feedback channel

- Public: GitHub issues on `github.com/mudcast/mudcast` — synthetic reproductions only, never private logs or credentials.
- Security and confidential conduct reports: see [`../SECURITY.md`](../SECURITY.md) and [`../CODE_OF_CONDUCT.md`](../CODE_OF_CONDUCT.md).

Milestone context and the longer sequence live in [`../ROADMAP.md`](../ROADMAP.md#launch-gates-release-checklist).
