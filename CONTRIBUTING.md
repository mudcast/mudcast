# Contributing to MUDcast

Thank you for your interest in **MUDcast**! Whether you are a MUD player, a MUD administrator, a screen-reader user, a Go or JavaScript developer, or a client script author (Mudlet, TinTin++, MUSHclient, Blightmud), you are welcome here.

Read [AGENTS.md](AGENTS.md) for the architectural invariants. Exercise contributions on local hubs with synthetic events only. Run the gates in [AGENTS.md](AGENTS.md) before submitting; `make release` additionally builds the packaged site and runs route smoke, and its app checks may need npm dependencies. Never test against live services or real sessions.

## Quick Local Setup

Writing a JavaScript client against an existing hub needs no Go: see [Build a Custom Client](apps/docs/src/content/docs/guides/custom-client.md). Working on this repository does.

Requirements:

- **Go 1.26.9** (declared in `go.mod`). If your installed Go is older, the exact toolchain is downloaded automatically on first build (`GOTOOLCHAIN=auto` is the default; set `GOTOOLCHAIN=local` to fail instead — useful to confirm truly offline builds). Install Go 1.26.9 directly for machines with no network.
- **Node.js 22** — only needed for the Node test suites, the Svelte/`apps/web` app, and the Astro/`apps/docs` docs site. The `packages/core` and `packages/player` web packages are **zero-build standard ES Modules**; they require no npm install and no bundler to run in a browser.

```bash
# Terminal 1: start the hub.
#   Launches the zero-build viewer from web/index.html at http://127.0.0.1:8787
go run ./cmd/mudcast-server -min-delay 30

# Terminal 2: run the scripted Pippin demo stream (canned steps, no live MUD, no real AI).
go run ./cmd/mudcast-demo
```

Open `http://127.0.0.1:8787` in your browser. The hub (`mudcast-server`) serves the built-in viewer; `mudcast-demo` is a producer only — it streams the scripted demo and serves no pages.

To exercise the broadcaster path from **any** MUD client against your local hub:

```bash
go build -o mudcast ./cmd/mudcast
./mudcast proxy <mud-host>:<port>
# Then point Mudlet, TinTin++, MUSHclient, etc. at 127.0.0.1:7777 and type ##live
```

The separate npm apps are built and checked with:

```bash
(cd apps/web  && npm ci && npm run check && npm run build)   # Svelte + Vite hub frontend
(cd apps/docs && npm ci && npm run build)                    # Astro + Starlight docs site
```

## Ways to Help Right Now

Starter tasks with concrete acceptance criteria (open or comment on a GitHub issue before starting):

1. **Badge deep-link fixture** — `TestMUDBadgeSVG` (`internal/hub/badges_http_test.go`) already fixes badge output for a synthetic log; extend it so a listed MUD lights LIVE for proxy (`host`) and Mudlet (`host:port`) streams as well as name-matched streams, and asserts the badge deep-links to the correct MUD (`?mud={slug}`) across `flat` and `broadcast` styles.
2. **Accessible empty state** — an empty-state message for the viewer and directory lists that is announced politely by screen readers, honors `prefers-reduced-motion`, and includes a concrete "what to do next" line (acceptance: Axe-clean, keyboard-navigable).
3. **Non-Go `.mcast` replay reader** — a small reader for `.mcast` NDJSON replays in a non-Go language that passes the same fixture set as `McastReplayer` (header parsing, delta timestamps, frame codes), to strengthen protocol independence ahead of the v1.0 conformance suite.

Other high-value areas:

- **Accessibility & screen-reader testing:** Try `@mudcast/player` and the pairing UI with **NVDA**, **JAWS**, **VoiceOver**, or **Orca** and report anything that feels noisy, awkward, or unnavigable. See [`docs/ACCESSIBILITY.md`](docs/ACCESSIBILITY.md). Note: broad accessibility claims wait on real blind-player sign-off (see [PRODUCT.md](PRODUCT.md)), so report findings as observations, not validation.
- **Test against your favorite MUD (self-hosted hubs):** Try `mudcast proxy` against CircleMUD, ROM, SMAUG, Evennia, CoffeeMUD, MUSH, or IRE games and open an issue for any Telnet/GMCP/encoding edge cases you hit. Use synthetic characters and never broadcast other players' private lines.
- **Protocol conformance fixtures:** Help expand the CC0 fixture set — `docs/spec/fixtures/` currently has batch and replay fixtures only — toward the promised scenarios (hello/welcome, duplicate retry, sequence gaps, reconnect, delay change, panic, blackout recovery, clip refusal, end) that independent implementations will be tested against before any v1 freeze.
- **Client & server integrations:** MUSHclient plugins, Evennia/Python SDK, engine-native gateways, and improvements to the pure-Lua Mudlet package and TinTin++ script.

## Protocol Changes (RFC Process)

Wire-format and semantic changes to `MCSP`, `.mcast`, `GMCP MUDcast 1`, or `/.well-known/mudcast.json` follow a lightweight RFC process:

1. Open a GitHub issue titled `protocol-rfc: <summary>` describing the problem, the proposed change, and its effect on the single `t_pub` timeline and privacy guarantees.
2. Spec changes are made against `docs/spec/MCSP-v0.2.md` (CC0-1.0) and stay in **preview** (v0.x) until independent implementations pass identical fixtures — the v1.0 freeze requires that evidence.
3. Self-hosted hubs and independent clients participate as first-class reviewers; nothing in the process requires running the reference hub.

## Before Opening a Pull Request

1. Read [`AGENTS.md`](AGENTS.md) for the core architectural invariants (especially `t_pub` delay consistency, panic purge/masking, and accessibility).
2. Run the full verification suite. `make check` runs the Go and Node tests, syntax checks and the Svelte check. The core Go and Node gates are:
   ```bash
   go build ./...
   go vet ./...
   go test -race -count=1 ./...
   (cd sdk/go && go vet ./... && go test -race -count=1 ./...)
   node --test packages/core/core.test.mjs
   node --check packages/player/mudcast-player.js
   node --test docs/docs.test.mjs   # documentation checks
   ```
   If your change touches `apps/web` or `apps/docs`, run the matching `npm run check` / `npm run build` above on a clean checkout.
3. Use clear commit messages (`feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`).

## Reporting Bugs

When opening an issue, please include:

- The versions involved (Go/Node versions, browser and assistive technology where relevant, commit hash).
- A **minimal synthetic reproduction** — scripted demo output, a synthetic `.mcast` file, or a local fixture — rather than live sessions.

Please **never** attach raw private MUD logs, other players' messages, pairing codes, Bearer tokens, or session secrets to a public issue. Security-sensitive findings go through [SECURITY.md](SECURITY.md) instead.

## Licensing

By contributing to MUDcast, you agree that:

- Code contributions are licensed under **Apache-2.0** (`LICENSE`).
- Protocol specification contributions under `docs/spec/` are dedicated to the public domain under **CC0-1.0** (`docs/spec/LICENSE`).
