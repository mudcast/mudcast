# MUDcast — Contributor & Agent Guide

Welcome to **MUDcast** (`github.com/mudcast/mudcast`) — an open protocol, SDK, embeddable player, and self-hostable streaming hub for MUDs.

This guide gives human contributors and coding agents the architectural invariants, repository map, and verification gates needed to contribute cleanly without breaking protocol guarantees.

---

## Core Architectural Invariants

1. **Protocol Independence.** The MUDcast Protocol (`docs/spec/`, CC0-1.0) belongs to the MUD community, not to `mudcast.org`. Never couple the wire spec, `sdk/go`, `@mudcast/core`, or `@mudcast/player` to a single hosted hub. Anyone must be able to run a self-hosted hub, competing directory, or standalone viewer.
2. **Single Publication Timeline (`t_pub`).** Every stream has one publication horizon: `t_pub = t_now - effective_delay` (`effective_delay = max(mud_policy_min_delay, streamer_delay)`). No consumer surface — live WebSocket fanout, late-joiner `InitSnapshot`, `GET /v1/streams`, `.mcast` clip export, or AI decision traces — may ever read ahead of `t_pub`. Delay increases must never leak early; delay decreases must never reorder `seq`.
3. **Panic Purge & Masking.** `CodePanic ("p")` immediately wipes the entire unpublished delay ring `[t_pub, t_now]`, clears `Room.Info`, and enters `blackout`. Under `blackout`, suppress `o`, `g`, `a`, and `m` frames across live fanout, snapshots, and `.mcast` clips.
4. **Authentication ≠ Privacy.** Verified MUD identity (`/.well-known/mudcast.json` Ed25519 attestation), privacy filtering mode (`structural` vs `heuristic` vs `none`), and delay enforcement are independent capabilities. Display them honestly and never self-assert `verified_mud: true` without hub-side verification or claim `structural` on heuristic line filters.
5. **Zero Credentials Over Telnet.** Broadcaster tokens follow RFC 8628 device pairing (server-to-hub or local proxy over HTTPS/TLS). Never transmit persistent Bearer tokens over Telnet or ask players to type secrets into in-game commands.
6. **Accessibility Is Founding.** Real selectable UTF-8 text (never canvas-only), controlled screen-reader live-region pacing with Pause & Catch-Up (`Alt+P` / `Alt+C`), spoken GMCP/AI status on demand (`Alt+V` / `Alt+R` / `Alt+A`), WCAG AAA High Contrast (`prefers-contrast: more`), adjustable font size & line spacing, `prefers-reduced-motion`, and first-class TinTin++ support. See [`docs/ACCESSIBILITY.md`](docs/ACCESSIBILITY.md).
7. **Lean Dependencies & Zero-Build Web Packages.** Keep `sdk/go`, `cmd/mudcast-server`, and `cmd/mudcast` minimal and single-binary friendly (stdlib-first). Keep `packages/core` and `packages/player` as pure standard ES Modules that run directly in modern browsers without requiring a bundler.
8. **Security Boundaries.**
   - Escape HTML before ANSI SGR rendering; strip OSC (including OSC 52), DCS, APC, and non-SGR CSI control sequences.
   - Validate all external and hub URLs with `new URL()` allowing only `http:`/`https:` (and `ws:`/`wss:` for WebSockets); reject `javascript:`, `data:`, and protocol-relative `//...` URLs.
   - Keep `Access-Control-Allow-Origin: *` strictly on public consumer endpoints (`/v1/streams*`, `/v1/watch/*`, `/packages/*`), never on `/v1/ingest*` or `/v1/device/*`.

---

## Repository Map

```text
docs/
├── spec/MCSP-v0.2.md         Open protocol spec (CC0-1.0; v1 freeze held until M0.4 + M1.0)
└── ACCESSIBILITY.md          Screen-reader, low-vision, and keyboard contract
sdk/go/                       Go submodule (`github.com/mudcast/mudcast/sdk/go`): MCSP v0.2, WS/batch producer, RFC 8628 client
cmd/
├── mudcast-server/           Self-hostable streaming hub & web server
├── mudcast/                  Universal client CLI (`mudcast proxy host:port`)
└── mudcast-demo/             Standalone AI streamer demo (Pippin)
internal/
├── hub/                      Single-timeline delay ring, panic purge, clips, WS/batch ingest, RFC 8628 pairing
├── attest/                   `/.well-known/mudcast.json` fetcher & Ed25519 session attestation
├── directory/                Atomic JSON-backed MUD & clip directory + Telnet MSSP (Option 70) crawler
└── auth/                     Stdlib Google / Discord / GitHub OAuth2+PKCE + HMAC-SHA256 session cookies
packages/
├── core/                     `@mudcast/core` — `MUDcastClient`, `McastReplayer`, XSS/OSC-safe `ansiToHtml`, a11y speech helpers
└── player/                   `@mudcast/player` — `<mudcast-player>` Web Component (Dark, Haunted Paperback, High Contrast)
web/                          Standalone viewer (`index.html`) and RFC 8628 pairing UI (`pair.html`)
integrations/tintin/          Screen-reader-friendly TinTin++ script (`mudcast.tin`)
```

---

## Verification Gates

Run all gates before opening a PR or pushing:

```bash
go build ./...
go vet ./...
go test -race -count=1 ./...
(cd sdk/go && go vet ./... && go test -race -count=1 ./...)
node --test packages/core/core.test.mjs
node --check packages/player/mudcast-player.js
```

Use conventional commits (`feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`). Keep protocol changes in sync with `docs/spec/MCSP-v0.2.md` and see [`ROADMAP.md`](ROADMAP.md) for current milestone priorities.
