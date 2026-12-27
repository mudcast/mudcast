# Predeploy walkthrough

For a person to run before any deployment. Use synthetic data and a staging host you own. Record the revision, date and result of each item.

## Build
- [ ] `make release` passes with Go 1.26.9 and Node 22 (includes the smoke probes).
- [ ] `node --test docs/docs.test.mjs` passes.
- [ ] `make docker` passes, if the image will be used.

## Configuration
- [ ] `-public-url`, Caddy site name and OAuth callback URLs all use your domain.
- [ ] Session secret is fresh, at least 32 bytes, and stored only in the env file (mode 0600).
- [ ] The service starts (its preflight passes).
- [ ] Hub listens on loopback; two distinct clients get independent rate limits.
- [ ] Behind the proxy, `X-Forwarded-For` carries exactly one value: the proxy must overwrite (never append to) any incoming header. With a production host configured, a missing or multi-value `X-Forwarded-For` is rejected — including on `GET /readyz` — so health checks through the proxy fail until the proxy sends a single client address.

## Behaviour
- [ ] `/readyz`, `/`, `/pair`, `/docs/`, `/?sample=1` load through the proxy.
- [ ] Pair a test broadcaster; nothing appears before the delay elapses, including for a late joiner.
- [ ] Mask, blackout and panic behave as documented; panic reports confirmation.
- [ ] Save a clip (with opt-in), then delete it and stop a stream through the operator socket.
- [ ] Restart staging with `-read-only`: ingest, clip creation, MUD verification, and device pairing answer `503` (no CORS), while `/v1/streams`, `/v1/watch/*`, `/packages/*`, `/readyz`, device revoke, logout, and the operator socket still work; restart without it and confirm writes reopen.
- [ ] After a restart, clips and listings remain and pairing is required again.

- [ ] The [custom client](../apps/docs/src/content/docs/guides/custom-client.md) viewer and producer work against a loopback hub with synthetic text.
- [ ] [Set Up Without Go](../apps/docs/src/content/docs/guides/setup.md) still matches what is actually published.

## Accessibility
- [ ] Keyboard-only and screen-reader pass of pairing and player; record findings.

## Recovery and publication
- [ ] Previous binary, `web/`, `packages/` and data directory are backed up; rollback tried.
- [ ] Backup/restore rehearsal executed on staging (restore into a clean data directory, restart, verify listings and clips); revision, date, and result recorded here or in the release notes.
- [ ] The private vulnerability reporting link works.
- [ ] Every `mudcast.org` and GitHub link in the docs resolves, or is corrected. Note `mudcast.org` is not launched — links presented as live must be corrected, not assumed.

## Rollback

Rehearse this before launch so a faulty deploy can be undone without improvisation. The single built-in "public writes closed" switch is `-read-only` (default off): restart the hub with `-read-only` and new public writes — ingest (`GET /v1/ingest`, `POST /v1/ingest/batch`), clip creation (`POST /v1/streams/{id}/clips`), MUD verification (`POST /v1/muds/verify`), and device pairing (`POST /v1/device/*`, `GET /v1/device/lookup`) — answer `503` with no CORS grant. Reads (`GET /v1/streams*`, `/v1/watch/*`, `/packages/*`, static preview), health (`GET /readyz`), revocation (`POST /v1/device/revoke`, `POST /auth/logout`), and the operator socket stay available, so an operator can still stop a stream or delete a clip and a broadcaster can still revoke while the hold is on. Restart without `-read-only` to reopen writes. `-read-only` gates new requests only (already-established WebSocket connections, MSSP crawling, and webhooks for existing streams are unaffected); the remaining steps below are the proxy/service procedure for a full shutdown.

1. Serve the previous staged static preview (`web/`, `packages/`, packaged site) so viewers get a coherent static page.
2. Restart the hub with `-read-only` (and/or stop ingest at the reverse proxy, or stop the hub service for a full shutdown); confirm write routes (ingest, clip creation, device pairing, MUD verification) answer `503` and no longer accept traffic while static reads continue, if that is the intent.
3. Suspend publication and outbound webhooks: remove or empty the webhooks configuration and restart, or block webhook egress at the proxy; confirm no further deliveries occur.
4. Restrict access to saved artifacts (data directory permissions) until any incident review is complete.
5. Purge caches at the origin **and** at the CDN/proxy; verify the old content is actually gone from both.
6. Contact affected MUD admins, broadcasters, and viewers; tell them what was exposed and when.
7. Remember: text already delivered to viewers cannot be recalled. Rollback stops further publication; it does not retract what was already read or copied.

See [`LAUNCH.md`](LAUNCH.md) for the release gates that must pass before launch.
