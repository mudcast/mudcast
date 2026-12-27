# MUDcast Roadmap & Milestone Status

Protocol `MCSP v1` freeze is intentionally held until **Milestone 0.4**, **Milestone 1.0** (conformance suite), and an independent (non-reference) implementation passes the same fixtures — see [CONTRIBUTING.md](CONTRIBUTING.md). `mudcast.org` is not launched. The 0.4 live runs below are historical and undated; see [`docs/COMPATIBILITY.md`](docs/COMPATIBILITY.md).

| Milestone | Status | Summary |
|---|---|---|
| **0.1 — First Light** | ✅ Complete | `MCSP v0.2` draft spec, `sdk/go`, `cmd/mudcast-server` (single `t_pub` timeline, panic purge, `.mcast` clips, batch idempotency), `@mudcast/core`, `<mudcast-player>` (Dark & Haunted Paperback), and `cmd/mudcast-demo` (Pippin AI stream). |
| **0.1.5 — First-Class Accessibility** | ✅ Complete | Controlled live-region speech modes (`Off` / `Highlights` / `All`), Pause & Catch-Up (`Alt+P`/`Alt+C`), spoken vitals/room/AI on demand (`Alt+V`/`Alt+R`/`Alt+A`), WCAG AAA High Contrast theme (`prefers-contrast: more`), font scaling (`12–28px`), line spacing, `prefers-reduced-motion`, skip links, and `docs/ACCESSIBILITY.md`. |
| **0.2 — Human Broadcasting** | ✅ Complete | RFC 8628 server-to-hub device pairing (`POST /v1/device/code`, `/pair`, `POST /v1/device/token`), Bearer ingest auth, `authBound` anti-hijacking, Producer 15s heartbeat + `Done()`, and reference Dark Pawns (`GMCP MUDcast 1` + Mudlet `dp live`/`dp mask`/`dp blackout`/`dp panic`/`dp clip`/`dp stop` + Haunted Paperback `darkpawns.org/live` + `/.well-known/mudcast.json`). |
| **0.3 — Replay & Delay Consistency** | ✅ Core Complete | Single `t_pub` publication timeline enforced across WS fanout, `InitSnapshot`, `GET /v1/streams`, and `.mcast` clip export; `McastReplayer` enforces `map`/`blackout` masks and preserves `play_url`. Remaining polish: live DVR scrubber UI for in-progress streams. |
| **0.4 — Independence** | ✅ Complete | `cmd/mudcast` (`mudcast proxy host:port` with `##live`/`##mask`/`##blackout`/`##panic`/`##clip`/`##stop`, `mudcast keygen`, RFC 857 `IAC WILL ECHO` pause, GMCP extraction, heuristic tell filter), screen-reader-friendly `integrations/tintin/mudcast.tin`, and universal pure-Lua `integrations/mudlet/mudcast.mpackage` (`postHTTP()`). Historical, undated live runs across 4 unrelated MUD engines: **Evennia 6.1.0** (Python), **Aardwolf** (ROM/C), **Discworld** (FluffOS/LPMud), and **Procedural Realms** (Node.js) — not re-verified for the current release candidate; see [`docs/COMPATIBILITY.md`](docs/COMPATIBILITY.md). |
| **0.5 — Discovery (`mudcast.org`)** | ✅ Wired (not launched) | `internal/attest` (Ed25519 `/.well-known/mudcast.json` + `sdk/go` signing), `internal/directory` (atomic MUD/clip store + MSSP Option 70 crawler), and `internal/auth` (Google/Discord/GitHub OAuth2+PKCE + HMAC-SHA256 cookies) wired into `cmd/mudcast-server`, `/pair` OAuth login, `/v1/muds`, `/v1/clips`, `/clip/{id}` OG/SVG cards, `mudcast.org` hub UI (*Live Now*, *Clips*, *Supports MUDcast*, Watch → Play), `<mudcast-player>` live DVR, and Docker/Caddy/systemd deployment (`deploy/`). |
| **0.6 — Community Presence & Webhooks** | ✅ Complete | Pure-Go `GET /v1/clips/{id}/card.png` for Discord/Slack/Bluesky clip unfurls, outbound webhooks (`stream.live` fired strictly at `t_pub`, `clip.created`) with native **Discord `#mudlog` / `#live` embeds** & HMAC-signed generic JSON webhooks, friendly vanity URLs (`/@{handle}`, `/live/{handle}`, `/m/{slug}`), and cgroup-isolated VPS systemd/Cloudflare config (`deploy/`; config present, no deployment made from this repository). |
| **1.0 — Polish, Dev Kit & Ecosystem** | 🟡 In Progress | Svelte/TS `mudcast.org` frontend (`apps/web/`), Astro/Starlight docs & MUD Admin Dev Kit (`apps/docs/`), dynamic live-status SVG badges (`GET /v1/muds/{slug}/badge.svg`), first-class Dark / Light / High Contrast accessibility (validation with real blind MUD players still pending), `mudcast.mpackage` on `packages.mudlet.org`, `MCSP v1.0` freeze + conformance suite, `mudcast gateway` (CircleMUD/Diku/ROM), `evennia-mudcast`, ToastStunt adapter, and isolated VPS deployment behind Cloudflare. |

## Immediate Next Tasks

1. **Step 1 (In Progress) — v1.0 Frontend, Docs & Admin Dev Kit:**
   - Dynamic live-status SVG badge API (`GET /v1/muds/{slug}/badge.svg`) — ✅ Built & race-tested.
   - Svelte/TS `mudcast.org` frontend (`apps/web/`) with first-class Dark, Light, and WCAG AAA High Contrast themes + live badge preview.
   - Astro/Starlight documentation & MUD Admin Dev Kit (`apps/docs/`) with interactive Badge Generator, `<mudcast-player>` Embed Builder, `llms.txt`, and <10-minute onboarding guides.
2. **Step 2 — Discord PNG Cards, M0.6 Webhooks & Vanity URLs:** Pure-Go `card.png` for Discord `og:image`, `#mudlog` go-live webhooks at `t_pub`, and `/@{handle}` routing. A SQLite directory store remains a future option — the store is JSON-backed today.
3. **Step 3 — Native Engines, `MCSP v1.0` Freeze & Founding Launch:** `mudcast gateway`, `evennia-mudcast`, `packages.mudlet.org` submission, Dark Pawns `feat/mudcast-m02` PR (`sdk/go/v0.2.0-alpha.3` + `#mudlog`), isolated VPS deploy behind Cloudflare, and real blind-player testing (Withmore Hope / ErionMUD).

## Launch gates (release checklist)

No launch has happened from this repository. Before any public launch, each gate below needs dated, recorded evidence (revision, date, result) from a staging host the operator owns — see [`docs/PREDEPLOY.md`](docs/PREDEPLOY.md) for the walkthrough and [`docs/LAUNCH.md`](docs/LAUNCH.md) for the checklist:

- Static-only fallback plan rehearsed: serve the staged static preview with ingest stopped (the hub has no single built-in "public writes closed" mode today, so this is a proxy/service procedure).
- Rehearsal run with named roles (operator, broadcaster, viewer, accessibility tester) using synthetic data only.
- SDK, fixtures, and conformance suite pinned to the release revision.
- One named feedback channel (public synthetic-only issues; private vulnerability reporting for security) — see [SECURITY.md](SECURITY.md).
- v1 claims, compatibility "Pass" rows, and accessibility claims gated on fresh dated evidence: an independent implementation for the freeze, dated re-runs for compatibility, and blind-player sign-off for accessibility.
