# Contributing to MUDcast

Thank you for your interest in **MUDcast**! Whether you are a MUD player, a MUD administrator, a screen-reader user, a Go or JavaScript developer, or a client script author (Mudlet, TinTin++, MUSHclient, Blightmud), you are welcome here.

Read [AGENTS.md](AGENTS.md) for the architectural invariants. Exercise contributions on local hubs with synthetic events only. Run the gates in [AGENTS.md](AGENTS.md) before submitting. `make release` additionally builds the packaged site and runs route smoke. Its app checks may need npm dependencies. Never test against live services or real sessions.

Building an integration with a coding agent? Read [`skills/mudcast-integration/SKILL.md`](skills/mudcast-integration/SKILL.md). Give the agent your project and this checkout. Start with synthetic data on a loopback hub. Show the results before you connect to any real game or hub. If you filter Telnet text, label the filter heuristic.

## Start here: first check, then one small PR

Welcome — whether you are thinking about a MUD integration or a viewer improvement, you can finish this path locally with the supplied synthetic fixtures. No account, no external MUD, and no live hub are needed. Work through the steps in order. Each step names the output that means it worked.

### 1. First successful check (Python 3 only, about 2 minutes)

From the repository root:

```bash
python3 -I tests/compatibility/test_compat.py
python3 -I tests/compatibility/compat.py validate \
  tests/compatibility/samples/synthetic-a.result.json \
  tests/compatibility/samples/synthetic-b.result.json
```

Expected output. The test time varies. Look for the last lines:

```text
................
----------------------------------------------------------------------
Ran 16 tests

OK
OK tests/compatibility/samples/synthetic-a.result.json claim=tested supports=tested identity=unverified privacy=heuristic
OK tests/compatibility/samples/synthetic-b.result.json claim=tested supports=tested identity=unverified privacy=heuristic
```

That proves the compatibility kit and the two supplied synthetic records. It says nothing about any real MUD.

### 2. Pick one small PR

**Integration path (synthetic greeting).** In a git clone on Linux, build into a throwaway local folder and run the greeting checks against the two built-in synthetic greeters:

```bash
mkdir -p .first-check/gocache
GOCACHE="$PWD/.first-check/gocache" GOPROXY=off go build -o .first-check/ \
  ./cmd/mudcast ./cmd/mudcast-server
python3 -I tests/compatibility/compat.py greeting --sample \
  --mudcast .first-check/mudcast --hub-bin .first-check/mudcast-server \
  --out .first-check/out
python3 -I tests/compatibility/compat.py validate .first-check/out/*.result.json
rm -rf .first-check
```

Expected (trimmed. The harness temp path and timings vary):

```text
31 passed, 0 failed -> .../harness.out
record .first-check/out/synthetic-a.result.json
record .first-check/out/synthetic-b.result.json
OK .first-check/out/synthetic-a.result.json claim=tested supports=tested identity=unverified privacy=heuristic
OK .first-check/out/synthetic-b.result.json claim=tested supports=tested identity=unverified privacy=heuristic
```

A good first PR on this path is small and honest: for example, a wording fix in [tests/compatibility/README.md](tests/compatibility/README.md), a clearer `limitations` note, or a descriptor example for a loopback greeter you wrote yourself. Keep `claim=tested`, `synthetic=true`, and identity `unverified` — a greeting run cannot support more. See that README for the exact rules. Note: the greeting step records the checkout's git revision, so run it in a clone. In a plain copy without `.git` it exits 2 before creating `--out` or running the harness. Step 1 above is your check there.

**Viewer path.** Pick starter task 2 in *Ways to Help Right Now* below (*Accessible empty state*) or a similarly scoped wording or help-text fix in the viewer or core, and gate it with:

```bash
node --test packages/core/core.test.mjs
node --check packages/player/mudcast-player.js
node --test docs/docs.test.mjs
```

Expected (trimmed): core ends `# pass 40` / `# fail 0`, the player syntax check exits 0, and the docs checks end `# pass 13` / `# fail 0`.

For either PR: keep it to one topic, add or update the nearest test, paste the commands you ran and their last lines into the PR description, and say plainly what you did not test. Conventional-commit titles (`docs:`, `test:`, `feat:`, `fix:`) help reviewers — see *Before Opening a Pull Request* below.

## How we build

Small fixes are welcome. A few lines that explain and reproduce a bug can help as much as a patch. If you're fixing it, keep the change simple and show how to catch the bug if it comes back.

For performance changes, share what you measured, how to repeat it and what improved. A benchmark is useful for a faster parser. A typo fix needs no benchmark.

## Quick Local Setup

Writing a JavaScript client against an existing hub needs no Go: see [Build a Custom Client](apps/docs/src/content/docs/guides/custom-client.md). Working on this repository does.

Requirements:

- **Go 1.26.9** (declared in `go.mod`). If your installed Go is older, the exact toolchain downloads automatically on first build. `GOTOOLCHAIN=auto` is the default. Set `GOTOOLCHAIN=local` to fail instead. That helps confirm truly offline builds. Install Go 1.26.9 directly for machines with no network.
- **Node.js 22** — only needed for the Node test suites, the Svelte/`apps/web` app, and the Astro/`apps/docs` docs site. The `packages/core` and `packages/player` web packages are **zero-build standard ES Modules**. They require no npm install and no bundler to run in a browser.

```bash
# Terminal 1: start the hub.
#   Launches the zero-build viewer from web/index.html at http://127.0.0.1:8787
go run ./cmd/mudcast-server -min-delay 30

# Terminal 2: run the scripted Pippin demo stream (canned steps, no live MUD, no real AI).
go run ./cmd/mudcast-demo
```

Open `http://127.0.0.1:8787` in your browser. The hub (`mudcast-server`) serves the built-in viewer. `mudcast-demo` is a producer only. It streams the scripted demo and serves no pages.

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

1. **Badge deep-link fixture** — `TestMUDBadgeSVG` (`internal/hub/badges_http_test.go`) already fixes badge output for a synthetic log. Extend it so a listed MUD lights LIVE for proxy (`host`) and Mudlet (`host:port`) streams as well as name-matched streams, and asserts the badge deep-links to the correct MUD (`?mud={slug}`) across `flat` and `broadcast` styles.
2. **Accessible empty state** — an empty-state message for the viewer and directory lists that is announced politely by screen readers, honors `prefers-reduced-motion`, and includes a concrete "what to do next" line (acceptance: Axe-clean, keyboard-navigable).
3. **Non-Go `.mcast` replay reader** — a small reader for `.mcast` NDJSON replays in a non-Go language that passes the same fixture set as `McastReplayer` (header parsing, delta timestamps, frame codes), to strengthen protocol independence ahead of the v1.0 conformance suite.

Other high-value areas:

- **Accessibility & screen-reader testing:** Try `@mudcast/player` and the pairing UI with **NVDA**, **JAWS**, **VoiceOver**, or **Orca** and report anything that feels noisy, awkward, or unnavigable. See [`docs/ACCESSIBILITY.md`](docs/ACCESSIBILITY.md). Note: broad accessibility claims wait on real blind-player sign-off (see [PRODUCT.md](PRODUCT.md)), so report findings as observations, not validation.
- **Test with a local MUD server you run:** Run `mudcast proxy` against a local copy of CircleMUD, ROM, SMAUG, Evennia, CoffeeMUD, MUSH, or IRE that you operate. Open an issue for any Telnet, GMCP, or encoding edge case you hit. Use synthetic characters. Never broadcast other players' private lines.
- **Protocol conformance fixtures:** Help expand the CC0 fixture set — `docs/spec/fixtures/` currently has batch and replay fixtures only — toward the promised scenarios (hello/welcome, duplicate retry, sequence gaps, reconnect, delay change, panic, blackout recovery, clip refusal, end) that independent implementations will be tested against before any v1 freeze.
- **Client & server integrations:** MUSHclient plugins, Evennia/Python SDK, engine-native gateways, and improvements to the pure-Lua Mudlet package and TinTin++ script.

## Find Your Path

The [Community guide](apps/docs/src/content/docs/community.md) (served at `/docs/community/` on a packaged hub) has a concrete first step for each audience. In short:

- **Players & broadcasters:** follow [Go Live](apps/docs/src/content/docs/guides/go-live.md) on your own local hub, rehearse first, and check your MUD's rules and consent before broadcasting. Without Go, see [Set Up Without Go](apps/docs/src/content/docs/guides/setup.md).
- **Assistive-technology users:** test the player, pairing UI, or TinTin++ script with your screen reader or keyboard setup and report plain-text observations (what you heard/read, in what order, with which keys) plus versions — synthetic reproductions only. See [`docs/ACCESSIBILITY.md`](docs/ACCESSIBILITY.md).
- **Client developers:** build against the CC0 protocol with [`@mudcast/core`](apps/docs/src/content/docs/guides/custom-client.md) — no permission needed, and independent implementations are first-class reviewers before the v1 freeze. For coding agents, see the [integration skill](skills/mudcast-integration/SKILL.md). Keep secrets off Telnet (RFC 8628 pairing over HTTPS/TLS).
- **MUD administrators:** start with [Get Listed & Badges](apps/docs/src/content/docs/guides/mud-admins.md), then the [native-server capability ladder](apps/docs/src/content/docs/guides/native-server.md) and [self-hosting guide](apps/docs/src/content/docs/guides/self-hosting.md). Verified identity, privacy mode, and delay enforcement are independent claims — never overstate them.
- **Artists & designers:** propose player-theme, wordmark, badge, or clip-card work as a pull request against the tokens and contrast floors in [`DESIGN.md`](DESIGN.md). WCAG AA body text is at least 4.5:1. High Contrast is at least 7:1. Include a text alternative for image-only content. Check Light and High Contrast modes, not Dark alone.
- **Translators:** documentation and player strings are currently English-only with no locale build yet. Open an issue titled `translation: <language>` naming your scope first, then translate Markdown docs by pull request. Extracting player strings for localization is also welcome. Raise it in an issue first.
- **Code contributors:** follow the local setup and gates below, keep changes small with tests, and exercise everything on local hubs with synthetic events only.

## Protocol Changes (RFC Process)

Wire-format and semantic changes to `MCSP`, `.mcast`, `GMCP MUDcast 1`, or `/.well-known/mudcast.json` follow a lightweight RFC process:

1. Open a GitHub issue titled `protocol-rfc: <summary>` describing the problem, the proposed change, and its effect on the single `t_pub` timeline and privacy guarantees.
2. Spec changes are made against `docs/spec/MCSP-v0.2.md` (CC0-1.0) and stay in **preview** (v0.x) until independent implementations pass identical fixtures — the v1.0 freeze requires that evidence.
3. Self-hosted hubs and independent clients participate as first-class reviewers. Nothing in the process requires running the reference hub.

## Before Opening a Pull Request

1. Read [`AGENTS.md`](AGENTS.md) for the core architectural invariants (especially `t_pub` delay consistency, panic purge/masking, and accessibility).
2. Run the full verification suite. `make check` runs the Go and Node tests, syntax checks and the Svelte check. The core Go and Node gates are:
   ```bash
   make fmt-check
   go build ./...
   go vet ./...
   go test -race -count=1 ./...
   (cd sdk/go && go vet ./... && go test -race -count=1 ./...)
   node --test packages/core/core.test.mjs
   node --check packages/player/mudcast-player.js
   node --test docs/docs.test.mjs   # documentation checks
   make check-scripts   # includes offline deployment tests (Python 3)
   make docs-check   # offline documentation checks (links, anchors, guide claims)
   ```
   If your change touches `apps/web` or `apps/docs`, run the matching `npm run check` / `npm run build` above on a clean checkout.

   Documentation is part of the gate: `make docs-check` must pass. If your change alters behaviour a reader can observe, update the document that owns it (see the path-to-document mapping in [AGENTS.md](AGENTS.md#which-document-a-change-touches)). If it genuinely does not, tick "No doc impact because: …" in the pull request template with a one-line reason instead of editing docs.
3. Give the PR a conventional title such as `fix(player): preserve line breaks`. Check one documentation box in the template and replace the blank with the updated paths or a reason. Editing the title or body reruns the metadata check. Dependabot and Renovate bot PRs are exempt from that check.
4. Use clear commit messages (`feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`).

## Reporting Bugs

When opening an issue, please include:

- The versions involved (Go/Node versions, browser and assistive technology where relevant, commit hash).
- A **minimal synthetic reproduction** — scripted demo output, a synthetic `.mcast` file, or a local fixture — rather than live sessions.

Please **never** attach raw private MUD logs, other players' messages, pairing codes, Bearer tokens, or session secrets to a public issue. Security-sensitive findings go through [SECURITY.md](SECURITY.md) instead.

## Community, Feedback & Safety

- **Feedback and changes:** open an issue at <https://github.com/mudcast/mudcast/issues> for bugs, questions, and protocol feedback, and a pull request at <https://github.com/mudcast/mudcast/pulls> for changes. These GitHub pages are the community channels documented in this repository. For protocol proposals, title the issue `protocol-rfc: <summary>` (see *Protocol Changes* above) — independent and self-hosted implementations review as first-class participants, and anyone may build a competing hub or viewer against the CC0 spec.
- **Security reports stay private:** do not open a public issue, discussion, or pull request for a vulnerability. Use GitHub's private vulnerability reporting on [`github.com/mudcast/mudcast`](https://github.com/mudcast/mudcast/security/advisories) as described in [SECURITY.md](SECURITY.md). MUDcast is maintained by volunteers, so expect a best-effort acknowledgment in the private thread — there is no guaranteed response time or bounty.
- **Conduct reports stay private too:** the [Code of Conduct](CODE_OF_CONDUCT.md) applies in all project spaces. Contact the maintainer team (the repository owners) through a private GitHub conversation, or use the same private reporting route and state that it is a conduct report. Never include private MUD logs or credentials in any report.
- **Test only what you own:** exercise contributions on local hubs with synthetic events only. Never test against live services, real sessions, or MUDs you do not operate.

## Licensing

By contributing to MUDcast, you agree that:

- Code contributions are licensed under **Apache-2.0** (`LICENSE`).
- Protocol specification contributions under `docs/spec/` are dedicated to the public domain under **CC0-1.0** (`docs/spec/LICENSE`).
