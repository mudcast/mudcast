<div align="center">
  <h1><img src="assets/mudcast-wordmark.svg" alt="MUDcast" width="324" height="84" /></h1>
  <p><strong>Watch a MUD as it happens, one line at a time.</strong></p>
</div>

A MUD is a multiplayer game played in text. You type a command, and the world answers:

```text
You shatter the bone sentinel.
The chapel is quiet.
69H 9M 84V > ring bell
One clear note rolls out across the water.
```

That's Wren, down to 69 health and 9 mana, ringing a ferryman's bell in a drowned chapel. Back at the landing, the ferryman is already untying his boat. "I heard it," he says. "Climb in."

MUDcast lets you follow an adventure like this in your browser as it unfolds. The hub delays the broadcast. If something private slips through, the broadcaster can use panic to clear what’s still waiting to go out. You can select the text, resize it, or have a screen reader speak it. Games can show health, location and combat updates beside the text. Testing with blind screen-reader users is still pending.

> **Private preview.** `mudcast.org` is not launched publicly yet, and access is limited. The protocol, [MCSP v0.2](docs/spec/MCSP-v0.2.md), is a draft release candidate and open for feedback. You can run your own hub today.

- **Watch the demo.** Wren's story is a 74-second script, with no real player or game behind it. [Build the site](#try-the-complete-site) with Go and Node.js, then open `/demo` on your local hub. You don't need an account.
- **Stream a game you play.** [Set up Mudlet, TinTin++ or the command-line proxy](apps/docs/src/content/docs/guides/setup.md) without installing Go, then [check what viewers will see](apps/docs/src/content/docs/guides/go-live.md) before you start.
- **Build something.** Start with the [JavaScript guide](apps/docs/src/content/docs/guides/custom-client.md), build a server-side [web bridge](apps/docs/src/content/docs/guides/web-bridge.md), or follow the [Go bridge quickstart](skills/mudcast-integration/references/bridge-quickstart.md). For any other language, use the [wire format](docs/spec/MCSP-v0.2.md) and [test fixtures](docs/spec/fixtures/). If you work with a coding agent, give it the [integration skill](skills/mudcast-integration/SKILL.md).
- **List your MUD.** [Prepare a listing](apps/docs/src/content/docs/guides/mud-admins.md) for a hub. Its operator reviews each submission before it appears.
- **Run a hub.** Follow the [self-hosting guide](deploy/README.md).
- **Make a small first contribution.** [Run one short local check and pick a task](CONTRIBUTING.md). A clearer help message or a synthetic test is a good start.

Independent clients, hubs and directories are welcome, and you don't need permission to make one. The protocol specifications are [CC0-1.0](docs/spec/LICENSE) and the code is [Apache-2.0](LICENSE).

## Build an integration with a coding agent

The [MUDcast integration skill](skills/mudcast-integration/SKILL.md) walks an agent through pairing, consent, delayed playback, masking, panic and revocation. Give your agent access to both your project and this checkout so it can read the SDK, examples and tests alongside the skill. Start with a small local task.

> Read `skills/mudcast-integration/SKILL.md` in the MUDcast checkout. Find where my client or bridge receives game output. Explain which events are safe to share and which must stay private. Build a proof of concept using synthetic data and a loopback hub. If you filter Telnet text, label the filter heuristic. Test that private messages stay out and panic clears unpublished output. Show me the results before connecting to any real game or hub.

The Go examples use Go 1.26.9. Explore the [Glassharbor example](skills/mudcast-integration/assets/glassharbor-example/README.md) or the [Telnet starter](skills/mudcast-integration/assets/telnet-starter/README.md). Use the [compatibility kit](tests/compatibility/README.md) to record what you tested. A greeting alone does not establish gameplay compatibility.

See the [release checklist](docs/LAUNCH.md) for current gates. The [historical compatibility runs](docs/COMPATIBILITY.md) have not been reverified for this candidate.

## Three Independent Products

1. **MUDcast Protocol (`docs/spec/`)** — Open, vendor-neutral specifications (`MCSP`, `.mcast`, `GMCP MUDcast 1`, `/.well-known/mudcast.json`), dedicated to the public domain (CC0-1.0). Anyone can build a competing directory, viewer, or self-hosted relay.
2. **MUDcast SDK (`sdk/go/`, `packages/`)** — Independent Go module (`github.com/mudcast/mudcast/sdk/go`), zero-build `<mudcast-player>` Web Component (`packages/player/`), core client/replayer (`packages/core/`), and broadcaster SDK (`packages/client/`) (Apache-2.0). `@mudcast/client` and the `mudcast` CLI launcher package (`packages/cli/`) are `private: true` in this repo — built locally, not published to a registry.
3. **MUDcast Server & Hub (`cmd/mudcast-server/`, `web/`, `apps/web/`)** — Single-binary Go streaming hub suitable for self-hosted MUD deployments and community directories.

The browser packages (`packages/core`, `packages/player`, `packages/client`) are **zero-build standard ES Modules** — they run directly in modern browsers with no bundler step. `make site` stages only core and player under `/packages/`; import `@mudcast/client` from this repo or a downloads tarball (see [`packages/client/README.md`](packages/client/README.md)). The `apps/web/` (Svelte + Vite) and `apps/docs/` (Astro + Starlight) frontends are separate npm-built applications; they are not required to run or self-host a hub.

## Repository Map

MUDcast currently lives in a single monorepo while MCSP is pre-v1.0 so protocol, SDK, hub, and client integration changes stay atomic and testable in one PR.

| Path | What lives here |
|---|---|
| [`docs/spec/`](docs/spec/README.md) | Open protocol specifications ([`MCSP-v0.2.md`](docs/spec/MCSP-v0.2.md), CC0-1.0) & conformance fixtures |
| [`sdk/go/`](sdk/go/) | Standalone Go SDK module (`github.com/mudcast/mudcast/sdk/go`) for MCSP producers & RFC 8628 pairing |
| [`packages/`](packages/) | Zero-build browser ESM packages: `@mudcast/core`, `@mudcast/player`, and `@mudcast/client`; plus the private `mudcast` CLI launcher package (`packages/cli/`, local tarballs/binaries only) |
| [`cmd/mudcast-server/`](cmd/mudcast-server/) | Single-binary Go streaming hub, delay ring, clips, OAuth, and HTTP/WS server |
| [`cmd/mudcast/`](cmd/mudcast/) | Universal client CLI (`mudcast proxy host:port`) for any Telnet MUD client |
| [`cmd/mudcast-demo/`](cmd/mudcast-demo/) | Scripted Pippin demo producer (canned steps, no live MUD, no real AI) |
| [`internal/`](internal/) | Hub core (delay ring, panic purge, clips), Ed25519 attestation, directory/MSSP crawler, OAuth |
| [`web/`](web/) | Zero-build standalone viewer (`index.html`) and RFC 8628 pairing UI (`pair.html`) |
| [`apps/web/`](apps/web/) | Packaged Svelte + Vite streaming directory & viewer web app |
| [`apps/docs/`](apps/docs/) | Astro + Starlight documentation site (served at `/docs/` by a packaged hub) |
| [`integrations/`](integrations/) | Pure-Lua [Mudlet package](integrations/mudlet/README.md) & screen-reader-friendly [TinTin++ script](integrations/tintin/README.md) |
| [`deploy/`](deploy/README.md) | Self-hosting deployment guide, systemd unit, Caddyfile, and environment template |
| [`examples/`](examples/) | Native capture/session patterns and the standalone `sdk-consumer` Go module |
| [`skills/`](skills/mudcast-integration/SKILL.md) | `mudcast-integration` coding-agent skill, bridge quickstart, Glassharbor example, Telnet starter |
| [`tests/`](tests/compatibility/README.md) | Compatibility kit, assistive-technology browser tests, TinTin++ end-to-end tests |
| [`scripts/`](scripts/) | Site staging, smoke/browser gates, CLI and downloads packaging |

## Without Go

Players can use the [Mudlet package](integrations/mudlet/README.md), or the [TinTin++ script](integrations/tintin/README.md) on MUDs with `GMCP MUDcast 1`. A packaged hub (built with `make release`, or the container image) serves CLI binaries and npm tarballs under `/downloads/`; no npm registry release is published yet. See [Set Up Without Go](apps/docs/src/content/docs/guides/setup.md) and, for developers, [Build a Custom Client](apps/docs/src/content/docs/guides/custom-client.md) (same-origin, consent first).

## Try the complete site

With Go 1.26.9, Node 22 and npm registry access for the first `npm ci` (a warm npm cache also works), run `make site server`, then `dist/bin/mudcast-server -web-dir dist/web -packages-dir dist/packages`. Open [Wren’s scripted adventure](http://127.0.0.1:8787/demo). Start `go run ./cmd/mudcast-demo` in another terminal to watch a live scripted producer.

## Go-only quickstart

**Requirements.** The Go module declares **Go 1.26.9** (`go.mod`). If your installed Go is older, the toolchain is downloaded automatically on first build (default `GOTOOLCHAIN=auto`); for offline machines, install Go 1.26.9 directly. JavaScript is only needed to run tests or build the apps: **Node.js 22** is what this repo is tested with.

```bash
# Terminal 1: start the hub.
#   Serves the zero-build viewer (web/index.html) at http://127.0.0.1:8787
#   -min-delay 30 enforces a 30-second publication delay floor.
go run ./cmd/mudcast-server -min-delay 30

# Terminal 2: stream the Pippin demo.
#   Pippin is a SCRIPTED demo producer — canned steps, no live MUD, no real AI.
go run ./cmd/mudcast-demo
```

Then open `http://127.0.0.1:8787` in your browser to watch the scripted sample with the delayed publication timeline, GMCP vitals/room HUD, AI decision trace, DVR rewind, and `.mcast` clip export. The viewer is served by `mudcast-server`; the demo is only a producer. The Svelte app in `apps/web/` is the packaged frontend built by `make site`; this Go-only quickstart does not use it.

To try the broadcaster path against a real MUD:

```bash
go build -o mudcast ./cmd/mudcast
./mudcast proxy --delay 30 <mud-host>:<port>   # then point your MUD client at 127.0.0.1:7777 and type ##live
```

## How It Works (Architecture)

MUDcast separates **broadcasters**, the **streaming hub**, and **viewers** behind the open MCSP v0.2 wire protocol. Every consumer surface reads strictly at or behind a single server-enforced publication horizon (`t_pub`).

```mermaid
flowchart LR
    subgraph Broadcasters["Broadcasters (Zero Secrets Over Telnet)"]
        Client["MUD Client\n(Mudlet / TinTin++ / Any Telnet)"]
        Proxy["mudcast proxy\n(Local Telnet + GMCP Filter)"]
        Native["MUD Server\n(sdk/go or MCSP Producer)"]
        Client -->|"Telnet + GMCP"| Proxy
    end

    subgraph Hub["MUDcast Hub (Single-Binary Go Server)"]
        Auth["RFC 8628 Device Pairing\n(/v1/device/* over HTTPS)"]
        Ingest["MCSP Ingest\n(/v1/ingest WS or /batch)"]
        Ring["Delay Ring [t_pub .. t_now]\n+ ##panic Instant Purge"]
        Horizon["Single Publication Horizon\nt_pub = t_now - effective_delay"]
        Attest["Ed25519 Attestation\n(/.well-known/mudcast.json)"]
        Ingest --> Ring --> Horizon
    end

    subgraph Consumers["Viewers & Consumers"]
        Player["<mudcast-player>\n(Selectable ANSI + GMCP HUD\n+ Screen-Reader Pacing)"]
        Clips[".mcast Clips & DVR\n(Lossless NDJSON Replay)"]
        Dir["Live Directory & Badges\n(/v1/streams, SVG Badges)"]
    end

    Proxy -->|"HTTPS Pairing"| Auth
    Proxy -->|"MCSP Frames"| Ingest
    Native -->|"MCSP Frames"| Ingest
    Horizon -->|"Live WS + InitSnapshot"| Player
    Horizon -->|"Bounded to <= t_pub"| Clips
    Horizon -->|"Published Metadata"| Dir
    Attest -.->|"verified_mud"| Dir
```

### Single Publication Timeline (`t_pub`) & Panic Purge

When a player triggers `##panic`, the hub immediately wipes the entire unpublished delay ring `[t_pub, t_now]`, clears `Room.Info`, and suppresses output (`o`, `g`, `a`, `m`) across live fanout, late-joiner snapshots, and `.mcast` clips until blackout ends.

```mermaid
sequenceDiagram
    participant P as Broadcaster (t_now)
    participant H as Hub Delay Ring
    participant V as Viewers & Clips (t_pub)

    P->>H: MCSP frames (ANSI + GMCP) at t_now
    Note over H: Held in ring for effective_delay<br/>max(mud_policy_min_delay, streamer_delay)
    H->>V: Publish frames once t <= t_pub (live WS, InitSnapshot, .mcast)

    P->>H: CodePanic ("p" / ##panic)
    Note over H: Immediately purge [t_pub, t_now]<br/>Clear Room.Info & enter blackout
    H-->>V: Blackout active (no unpublished frames ever leak)
```

## Production posture (self-hosters)

Common `cmd/mudcast-server` flags (run `-h` for the full list):

| Flag | Default | Purpose |
|---|---|---|
| `-addr` | `127.0.0.1:8787` | HTTP listen address |
| `-public-url` | *(empty)* | Canonical public base URL (OAuth callbacks, `verification_uri`, watch links) |
| `-min-delay` | `0` | Hub-wide minimum publication delay floor (seconds) |
| `-require-auth` | `false` | Require Bearer tokens on `/v1/ingest*` |
| `-mssp-interval` | `0` | Background Telnet MSSP crawl interval (`0` disables crawling) |
| `-data-dir` | `data` | Persistent directory store and saved `.mcast` clips |
| `-web-dir` / `-packages-dir` | `web` / `packages` | Static viewer and zero-build ESM assets |
| `-webhooks-file` | *(empty)* | Optional outbound webhook configuration |
| `-production` | `false` | Require HTTPS origin, trusted proxy, `-require-auth`, an OAuth provider, and a durable session secret; also requires `-min-delay` ≥ 30 |
| `-trusted-proxy` | *(empty)* | Single trusted reverse-proxy IP supplying client address and HTTPS scheme |
| `-max-streams` | `12` | Maximum resident streams, including retained histories |
| `-read-only` | `false` | Prelaunch hold: public writes answer 503; reads, health, and revocation keep serving |
| `-clip-saves` | `true` | Allow public clip saves; `false` refuses new saves with 403 `clips_disabled` |
| `-dev-allow-verified` | `false` | Dev only: allow producers to self-assert `verified_mud` |

Use `-production -trusted-proxy 127.0.0.1 -require-auth -min-delay 30 -public-url https://your-hub.example` behind a trusted HTTPS proxy. Production startup refuses to run below a 30-second `-min-delay`, without an HTTPS public origin and trusted proxy, without `-require-auth` and a configured OAuth provider, or without a persistent random session secret of at least 32 bytes. The loopback demo intentionally accepts manual pairing.

- Outside `-production`, treat `-require-auth` without a configured OAuth provider as an open-hub configuration; it still starts and pairs by an entered broadcaster name.
- Outside `-production`, if OAuth is configured but `MUDCAST_SESSION_SECRET` is unset or shorter than 16 bytes, the hub generates an **ephemeral** secret — login sessions do not survive restarts. In production the secret must be set and stable; generate one with `openssl rand -hex 32` (at least 32 bytes) and keep it per deployment.

See the [self-hosting guide](apps/docs/src/content/docs/guides/self-hosting.md) for flags, the systemd unit, the explicit outbound-network inventory, and data survival/backup notes.

## Documentation

- Docs site source: [`apps/docs/`](apps/docs/src/content/docs/) (Astro + Starlight; served at `/docs/` by a packaged hub)
- Architecture & invariants: [`AGENTS.md`](AGENTS.md) · [`DESIGN.md`](DESIGN.md)
- Predeploy walkthrough (including rollback): [`docs/PREDEPLOY.md`](docs/PREDEPLOY.md)
- Launch gates / release checklist: [`docs/LAUNCH.md`](docs/LAUNCH.md)
- In-repo specs & guides: [`docs/spec/MCSP-v0.2.md`](docs/spec/MCSP-v0.2.md) (CC0-1.0), [`docs/ACCESSIBILITY.md`](docs/ACCESSIBILITY.md), [`docs/COMPATIBILITY.md`](docs/COMPATIBILITY.md)
- Build a third-party bridge: [Generic bridge quickstart](skills/mudcast-integration/references/bridge-quickstart.md) · [Integration skill](skills/mudcast-integration/SKILL.md) · [Compatibility test kit](tests/compatibility/README.md)
- Machine-readable summary: [`apps/docs/public/llms.txt`](apps/docs/public/llms.txt)

## Contributing & Community

A good first contribution is a synthetic [compatibility test](tests/compatibility/README.md) for your client. Include a prompt, a public line, a private message that must stay hidden, and a panic before publication. Report what you tested and what you left out.

New contributors are very welcome. MUDcast is an open protocol first: the specifications under `docs/spec/` are CC0-1.0 public domain and the code is Apache-2.0, so anyone can run a self-hosted hub, a competing directory, or a standalone viewer — and feedback from independent implementations shapes the protocol before the v1 freeze.

- **Find your path:** the [Community guide](apps/docs/src/content/docs/community.md) (served at `/docs/community/` on a packaged hub) gives a concrete, safe first step for players & broadcasters, assistive-technology testers (NVDA, JAWS, VoiceOver, Orca), client developers, MUD administrators, artists & designers, translators, and code contributors.
- **Feedback:** open an issue at <https://github.com/mudcast/mudcast/issues> (bugs, accessibility observations, self-hosting findings — synthetic reproductions only, never private logs or tokens). Title protocol proposals `protocol-rfc: <summary>`; see [`CONTRIBUTING.md`](CONTRIBUTING.md) for the RFC process.
- **Changes:** open a pull request at <https://github.com/mudcast/mudcast/pulls> after running the gates below.
- Start here: [`CONTRIBUTING.md`](CONTRIBUTING.md) (local setup, starter tasks, protocol RFC process)
- Release decisions and evidence: [acceptance checklist](docs/ACCEPTANCE.md)
- Current priorities: [`ROADMAP.md`](ROADMAP.md)
- Verify before opening a PR: `make check` (see [`Makefile`](Makefile) — Go vet/tests, Node tests, and the Svelte check; browser suites need Chrome/Chromium and self-skip without it unless `REQUIRE_BROWSER=1`)
- Security reports: [`SECURITY.md`](SECURITY.md) (private disclosure only — please do not open public issues for vulnerabilities)
- Code of Conduct: [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) (report conduct concerns privately to the repository owners)

## License

- Code: [Apache-2.0](LICENSE)
- Protocol specifications under `docs/spec/`: [CC0-1.0](docs/spec/LICENSE)

---

If you like this project, please consider donating to [withmorehope.org](https://withmorehope.org).
