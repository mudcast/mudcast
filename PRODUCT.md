# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Stack

- **Public discovery hub (`mudcast.org`):** Svelte + TypeScript (`apps/web/`, static build served by `cmd/mudcast-server`)
- **Documentation & MUD Admin Dev Kit:** Astro + Starlight (`apps/docs/`)
- **Embeddable player & client SDK:** Zero-build standard ES Modules (`packages/core/` `@mudcast/core`, `packages/player/` `<mudcast-player>`)
- **Streaming hub, protocol & CLI:** Stdlib-first Go (`cmd/mudcast-server`, `cmd/mudcast`, `sdk/go`, `internal/hub`, `internal/directory`, `internal/attest`, `internal/auth`)
- **Hosting:** Initially hosted alongside Dark Pawns on a VPS, strictly isolated (resource-capped systemd service) behind Cloudflare; also self-hostable offline/independently via single binary or Docker.

## Users

1. **MUD players (broadcasters & viewers),** including blind and low-vision players using screen readers (NVDA, JAWS, VoiceOver) and keyboard-driven clients (Mudlet, TinTin++). They want to broadcast live ANSI gameplay in under 10 minutes with explicit privacy/delay controls, or watch/clip live runs and jump straight into playing.
2. **MUD administrators & engine developers** (Evennia, CircleMUD/Diku/ROM, FluffOS/LPMud, ToastStunt, custom servers). They want live discovery, zero-lock-in embeds, dynamic live-status badges for their repos/websites, and cryptographic identity verification without jeopardizing server uptime.
3. **Automated consumers (bots, AI agents, directory crawlers, Discord unfurlers)** consuming open JSON APIs, `.mcast` replays, `/.well-known/mudcast.json`, and machine-readable documentation.

## Product Purpose

MUDcast is an open, community-owned live streaming, instant clip, and live discovery platform for MUDs — and an independent protocol/SDK that any MUD can embed or self-host. Humans broadcasting live comes first; AI gameplay streaming is supported by the protocol as a separate, longer-term track. Success means any MUD player can go live in under 10 minutes without modifying server source code, MUD admins proudly display live MUDcast badges and embeds, and the protocol belongs to the MUD community rather than a single game.

## Positioning

- **Protocol-first, zero lock-in:** Wire protocol (`MCSP`), `.mcast` clip format, `GMCP MUDcast 1`, and `/.well-known/mudcast.json` are CC0-1.0 public domain; anyone can run a competing hub, directory, or viewer.
- **Native ANSI text + structured GMCP at a fraction of video bandwidth:** Crisp, selectable UTF-8 text (never video/canvas-only), live DVR, instant `.mcast` clips, and optional GMCP vitals/room HUD.
- **Honest, composable trust & anti-sniping:** Single publication timeline (`t_pub`) delay enforcement, instant panic purge + blackout masking, and independent capability badges (`verified_mud` ≠ `structural` privacy ≠ `delay_enforced`).
- **No hidden telemetry or mandatory phoning home** for self-hosters.

## Operating Context

- Broadcasters play through Mudlet (`mudcast.mpackage` or native GMCP), TinTin++ (`mudcast.tin`), or any Telnet/TLS client via `mudcast proxy host:port`.
- MUD admins evaluate MUDcast via `mudcast.org`, documentation/guides, GitHub README badges (`LIVE · N streams` / `MUDcast Verified`), Discord clip/go-live embeds, and `/.well-known/mudcast.json` verification.
- First founding MUD is Dark Pawns (`darkpawns.org`), validated alongside unrelated engines (Evennia, Aardwolf ROM/C, Discworld FluffOS, Procedural Realms Node.js, Alter Aeon) before broader community outreach.

## Capabilities and Constraints

- **Implemented:** `MCSP v0.2` hub (`t_pub` delay ring, panic purge, `.mcast` clips, RFC 8628 device pairing, OAuth2+PKCE, Ed25519 `/.well-known/mudcast.json` attestation, MSSP Option 70 crawler, `/clip/{id}` OG pages), `mudcast proxy` + `mudcast keygen`, `integrations/tintin/mudcast.tin`, `integrations/mudlet/mudcast.mpackage`, `@mudcast/core`, and `<mudcast-player>` (with live DVR).
- **In progress for v1.0:** Svelte/TS `mudcast.org` frontend, Astro/Starlight docs + Admin Dev Kit, dynamic live-status SVG badges (`GET /v1/muds/{slug}/badge.svg`), Discord-compatible PNG clip cards, outbound webhooks (`stream.live` at `t_pub` for `#mudlog` / `#live`), SQLite production store option, native engine integrations (Evennia, ToastStunt, CircleMUD/Diku gateway), `MCSP v1.0` freeze + conformance suite.
- **Hard constraints:** Never transmit credentials over Telnet; never read ahead of `t_pub`; zero-build ESM for `packages/core` and `packages/player`; offline/self-hosted operation must work without external dependencies; VPS hosting must never jeopardize Dark Pawns game server uptime.

## Brand Commitments

- **Independent of Dark Pawns' brand:** MUDcast must feel community-owned, trustworthy, and developer-friendly — never a Dark Pawns sub-feature.
- **Approved visual direction (standing preference):** Clean, familiar modern streaming-directory standard (`The usual` / canon comp) with a terminal-prompt wordmark icon, dark terminal as the hero (`#0f172a` / `#1e293b` + crisp blue `#3b82f6` primary accent + live red tally dot), first-class Light Mode and WCAG AAA High Contrast Mode, executed at high craft with room to grow cleanly over time.

## Evidence on Hand

- Live-validated streaming compatibility matrix across 5 unrelated MUD engines + TinTin++ (`docs/COMPATIBILITY.md`).
- Working protocol specification (`docs/spec/MCSP-v0.2.md`), accessibility contract (`docs/ACCESSIBILITY.md`), and demo producer (`cmd/mudcast-demo`).
- Universal Mudlet package (`integrations/mudlet/mudcast.mpackage`) and TinTin++ script (`integrations/tintin/mudcast.tin`).
- **Absences (do not fabricate):** No third-party testimonials, no live production user counts, and no real blind-player testing sign-off yet (planned with Withmore Hope / ErionMUD prior to broad launch).

## Product Principles

1. **Belongs to the MUD community:** Open CC0 protocol, self-hostable offline, zero lock-in, zero Dark Pawns brand coupling.
2. **Humans first, under 10 minutes to live:** Make pairing, going live, masking, panicking, and stopping effortless from Mudlet, TinTin++, or `mudcast proxy`.
3. **Accessibility is founding:** Real selectable UTF-8 text, screen-reader pacing with Pause & Catch-Up, full keyboard control, first-class Dark + Light + WCAG AAA High Contrast modes, and reduced motion.
4. **Honest privacy & security:** Single `t_pub` timeline, instant panic purge, never overclaim verification or privacy mode, zero hidden telemetry.
5. **Built for humans and machines:** Clean semantic HTML, open JSON APIs, dynamic SVG badges, and agent-readable docs.

## Accessibility & Inclusion

- Must uphold `docs/ACCESSIBILITY.md`: selectable UTF-8 terminal text, controlled screen-reader live regions (`Off` / `Highlights` / `All`), Pause & Catch-Up (`Alt+P` / `Alt+C`), spoken vitals/room/AI on demand (`Alt+V` / `Alt+R` / `Alt+A`), full keyboard navigation, adjustable font size and line spacing, `prefers-reduced-motion`, first-class **Light Mode** (anti-halation/daylight accessibility) alongside Dark Mode, and **WCAG AAA High Contrast** (`prefers-contrast: more`).
- Must be validated with real blind MUD players (e.g., Withmore Hope / ErionMUD) before broad public launch.
