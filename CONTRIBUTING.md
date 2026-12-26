# Contributing to MUDcast

Thank you for your interest in **MUDcast**! Whether you are a MUD player, a MUD administrator, a screen-reader user, a Go or JavaScript developer, or a client script author (Mudlet, TinTin++, MUSHclient, Blightmud), you are welcome here.

## Quick Local Setup

Requirements: **Go 1.24+** and **Node 22+** (zero npm install or build step required for the web packages).

```bash
# Terminal 1: start the self-hosted MUDcast hub
go run ./cmd/mudcast-server

# Terminal 2: run the standalone Pippin AI demo stream
go run ./cmd/mudcast-demo
```

Open `http://127.0.0.1:8787` in your browser.

To test broadcasting from **any** MUD using your favorite desktop client:

```bash
go run ./cmd/mudcast proxy <mud-host>:<port>
# Then point Mudlet, TinTin++, MUSHclient, etc. at 127.0.0.1:7777 and type ##live
```

## Ways to Help Right Now

- **Accessibility & Screen-Reader Testing:** Try `@mudcast/player` and `web/pair.html` with **NVDA**, **JAWS**, **VoiceOver**, or **Orca** and report anything that feels noisy, awkward, or unnavigable. See [`docs/ACCESSIBILITY.md`](docs/ACCESSIBILITY.md).
- **Test Against Your Favorite MUD:** Try `mudcast proxy` against CircleMUD, ROM, SMAUG, Evennia, CoffeeMUD, MUSH, or IRE games and open an issue for any Telnet/GMCP/encoding edge cases you hit.
- **Client & Server Integrations:** Pure-Lua universal `mudcast.mpackage` (using Mudlet's `postHTTP()`), MUSHclient plugins, Evennia/Python SDK, and `mudcast gateway` (zero-C TLS+streaming sidecar).
- **Hub & Directory:** Wiring `internal/attest`, `internal/directory`, and `internal/auth` into `cmd/mudcast-server` and the `mudcast.org` directory UI.

## Before Opening a Pull Request

1. Read [`AGENTS.md`](AGENTS.md) for the core architectural invariants (especially `t_pub` delay consistency, privacy/masking rules, and accessibility).
2. Run the full verification suite:
   ```bash
   go build ./...
   go vet ./...
   go test -race -count=1 ./...
   (cd sdk/go && go vet ./... && go test -race -count=1 ./...)
   node --test packages/core/core.test.mjs
   node --check packages/player/mudcast-player.js
   ```
3. Use clear commit messages (`feat:`, `fix:`, `docs:`, `test:`, `refactor:`).

## Licensing

By contributing to MUDcast, you agree that:
- Code contributions are licensed under **Apache-2.0** (`LICENSE`).
- Protocol specification contributions under `docs/spec/` are dedicated to the public domain under **CC0-1.0** (`docs/spec/LICENSE`).
