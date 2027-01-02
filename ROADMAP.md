# MUDcast roadmap

**30 December 2026** · MCSP v0.2 release candidate · `mudcast.org` is not launched. The hosted preview is restricted.

The next goal is a broadcast that a player can start from their usual client and a viewer can follow as easily as a MUD session. A game administrator should be able to explain exactly what leaves the game. A contributor should be able to build another client, viewer or directory without asking us for access.

Use the [acceptance checklist](docs/ACCEPTANCE.md) to decide what can ship. It separates three decisions.

1. **Dark Pawns v1.0.6** tests the native integration in one production game. Finish Discord consent, validate the exact release commit and compare the broadcast with Mudlet.
2. **MUDcast.org 1.0** opens the hosted product. Keep the preview restricted until the candidate passes the public opening checks. The site can run on the explicitly labeled v0.2 protocol.
3. **MCSP v1** freezes the wire contract after independent implementations demonstrate interoperability and presentation fidelity. A website launch does not make the protocol stable.

## Milestones and evidence

| Milestone | What exists | What remains |
| --- | --- | --- |
| 0.1 First Light | Go SDK, hub, web components, demo and clips | Pin these artifacts to the candidate. |
| 0.1.5 Accessibility | Paced speech, pause and catch-up, keyboard controls, adjustable text and contrast | Exercise real assistive technology and obtain blind-player feedback before claiming validation. |
| 0.2 Human broadcasting | Device approval, authenticated ingest and native Dark Pawns streaming in the private preview | Repeat with the release package, including opt-outs and older clients. |
| 0.3 Replay and delay | Shared publication timeline, masks, panic purge, clip replay and live DVR | Recheck late joins and clips across privacy transitions. |
| 0.4 Independence | Proxy, TinTin++ and Mudlet integration. [Nine isolated engine connections](docs/VALIDATION-2026-12-28.md) exercised delayed greeting delivery. | Record an unrelated game broadcasting on the pinned candidate without hub changes. [Historical runs](docs/COMPATIBILITY.md) do not certify current compatibility. |
| 0.5 Discovery | OAuth pairing, directory, domain declarations, clips and Watch → Play | Review the first listing and verify moderation and public ordering. |
| 0.6 Community | Clip preview cards, vanity URLs, published-event webhooks and live badges | Verify the separate native Discord announcement path end to end. |
| 1.0 Product and ecosystem | Watch, docs, [contributor guide](CONTRIBUTING.md), [compatibility kit](tests/compatibility/README.md) and [protocol fixtures](docs/spec/fixtures/) | Complete the hosted release and independent protocol gates below. |

## 1.1 — Public API for builders (planned)

An independent developer should be able to build a live directory, a TUI browser or a MUD website widget against any compatible hub without registering an application. This milestone follows the hosted 1.0 launch and is independent of the MCSP wire freeze.

- Adopt Huma incrementally for the existing read-only HTTP routes covering streams, MUDs, clips and badges. Preserve current URLs and response shapes. Keep WebSocket gameplay on MCSP.
- Publish a downloadable OpenAPI 3.1 contract and interactive reference at `/developers`. Include rate limits, error responses and runnable examples with a configurable hub URL. Keep public reads free, anonymous and rate-limited.
- Run contract tests in CI against the reference hub. Reject breaking changes, undocumented fields, private identity leaks, unlisted entries in discovery and data published before the effective delay.
- Verify the quickstart by building a standalone directory against a self-hosted hub using only the published contract. Use that example to guide generated clients and community integrations.

## 1.1 — Generated documentation (planned)

Build on the 1.0 documentation checks. A contributor changing a default or adding a command should be able to refresh the affected references with one documented command.

- Generate CLI and environment references from their definitions, privacy retention tables from tested defaults, and API documentation from the Huma OpenAPI contract.
- Publish protocol examples from validated MCSP fixtures. Build compatibility tables from recorded results with engine versions, test scope and dates. Keep connection tests distinct from verified integrations.
- Draft release notes from reviewed changes. Require editorial review for user-facing explanations, privacy commitments and release claims.
- Regenerate in CI and fail on stale output. Verify that a second run produces no changes and show contributors how to refresh the files locally.

## Where contributors can help

- **Client authors** can implement device pairing and safe output in a bridge or terminal client. Try the same fixture in two viewers and report the first difference.
- **Game administrators** can document a working integration and submit a synthetic demonstration for [directory review](docs/PUBLIC-OPENING.md). One reviewed game is enough to open. Scheduled checks can follow.
- **Players** can test the [keyboard and speech controls](docs/ACCESSIBILITY.md) and share a synthetic reproduction. Send sensitive findings through [private reporting](SECURITY.md).
- **Engine developers** can help build the legacy gateway and C helper, Evennia package and ToastStunt adapter. Independent hubs and directories are welcome.

## Scope that stays visible

The [original roadmap](https://github.com/mudcast/mudcast/blob/50974a6f8b8d9641815d6f6c94a55dbccd5acab3/ROADMAP.md) included signed federation and native adapters. Track those commitments against the [specification](docs/spec/MCSP-v0.2.md) until implemented or explicitly revised with contributors. Track Mudlet catalog and other package publication separately from opening the website.
