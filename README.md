<div align="center">
  <h1><img src="assets/mudcast-wordmark.svg" alt="MUDcast" width="324" height="84" /></h1>
  <p><strong>Open, modern live streaming, instant clips, and live discovery for MUDs.</strong></p>
</div>

MUDcast streams crisp, selectable ANSI text alongside optional structured GMCP state (vitals, room, map) and AI agent decision traces — at a fraction of the bandwidth of video, with protocol-level privacy, server-enforced anti-sniping delay, WCAG-first accessibility, and zero lock-in.

> **MCSP v0.2 · developer preview / release candidate, not yet shipped.** `mudcast.org` is not launched and this repository operates no public hub; run a local or self-hosted hub. The wire format is open for implementation feedback before the v1 freeze. [Broadcast from your own hub](apps/docs/src/content/docs/guides/go-live.md) · [List a MUD](apps/docs/src/content/docs/guides/mud-admins.md) · [Run your own hub](deploy/README.md)
>
> Historical compatibility runs in [`docs/COMPATIBILITY.md`](docs/COMPATIBILITY.md) are undated and not re-verified for this release candidate; do not cite them as current evidence. See [`docs/LAUNCH.md`](docs/LAUNCH.md) for launch gates.

## Three Independent Products

1. **MUDcast Protocol (`docs/spec/`)** — Open, vendor-neutral specifications (`MCSP`, `.mcast`, `GMCP MUDcast 1`, `/.well-known/mudcast.json`), dedicated to the public domain (CC0-1.0). Anyone can build a competing directory, viewer, or self-hosted relay.
2. **MUDcast SDK (`sdk/go/`, `packages/`)** — Independent Go module (`github.com/mudcast/mudcast/sdk/go`), zero-build `<mudcast-player>` Web Component (`packages/player/`), core client/replayer (`packages/core/`), and client/gateway tools (Apache-2.0).
3. **MUDcast Server & Hub (`cmd/mudcast-server/`, `web/`, `apps/web/`)** — Single-binary Go streaming hub suitable for self-hosted MUD deployments and community directories.

The web packages (`packages/core`, `packages/player`) are **zero-build standard ES Modules** — they run directly in modern browsers with no bundler or npm step. The `apps/web/` (Svelte + Vite) and `apps/docs/` (Astro + Starlight) frontends are separate npm-built applications; they are not required to run or self-host a hub.

## Repository Map

MUDcast currently lives in a single monorepo while MCSP is pre-v1.0 so protocol, SDK, hub, and client integration changes stay atomic and testable in one PR.

| Path | What lives here |
|---|---|
| [`docs/spec/`](docs/spec/README.md) | Open protocol specifications ([`MCSP-v0.2.md`](docs/spec/MCSP-v0.2.md), CC0-1.0) & conformance fixtures |
| [`sdk/go/`](sdk/go/) | Standalone Go SDK module (`github.com/mudcast/mudcast/sdk/go`) for MCSP producers & RFC 8628 pairing |
| [`packages/`](packages/) | Zero-build browser ESM packages: `@mudcast/core` (`packages/core/`) and `<mudcast-player>` (`packages/player/`) |
| [`cmd/mudcast-server/`](cmd/mudcast-server/) | Single-binary Go streaming hub, delay ring, clips, OAuth, and HTTP/WS server |
| [`cmd/mudcast/`](cmd/mudcast/) | Universal client CLI (`mudcast proxy host:port`) for any Telnet MUD client |
| [`cmd/mudcast-demo/`](cmd/mudcast-demo/) | Scripted Pippin demo producer (canned steps, no live MUD, no real AI) |
| [`internal/`](internal/) | Hub core (delay ring, panic purge, clips), Ed25519 attestation, directory/MSSP crawler, OAuth |
| [`web/`](web/) | Zero-build standalone viewer (`index.html`) and RFC 8628 pairing UI (`pair.html`) |
| [`apps/web/`](apps/web/) | Packaged Svelte + Vite streaming directory & viewer web app |
| [`apps/docs/`](apps/docs/) | Astro + Starlight documentation site (served at `/docs/` by a packaged hub) |
| [`integrations/`](integrations/) | Pure-Lua [Mudlet package](integrations/mudlet/README.md) & screen-reader-friendly [TinTin++ script](integrations/tintin/README.md) |
| [`deploy/`](deploy/README.md) | Self-hosting deployment guide, systemd unit, Caddyfile, and environment template |

## Try the complete site

With Go 1.26.9, Node 22 and npm registry access, run `make site server`, then `dist/bin/mudcast-server -web-dir dist/web -packages-dir dist/packages`. Open [the sample adventure](http://127.0.0.1:8787/?sample=1). Start `go run ./cmd/mudcast-demo` in another terminal to watch a live scripted producer.

## Without Go

Players can use the [Mudlet package](integrations/mudlet/README.md), or the [TinTin++ script](integrations/tintin/README.md) on MUDs with `GMCP MUDcast 1`. CLI binaries and an npm package are not published. See [Set Up Without Go](apps/docs/src/content/docs/guides/setup.md) and, for developers, [Build a Custom Client](apps/docs/src/content/docs/guides/custom-client.md) (same-origin, consent first).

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

`cmd/mudcast-server` supports these flags today:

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

Use `-production -trusted-proxy 127.0.0.1 -require-auth -min-delay 30 -public-url https://your-hub.example` behind a trusted HTTPS proxy. Production startup requires an OAuth provider and a persistent random session secret of at least 32 bytes. The loopback demo intentionally accepts manual pairing.

- Treat `-require-auth` without a configured OAuth provider as an open-hub configuration; it still starts and pairs by an entered broadcaster name.
- If `MUDCAST_SESSION_SECRET` is unset or shorter than 16 bytes, the hub generates an **ephemeral** secret — login sessions do not survive restarts. Set a fresh 32-byte secret (`openssl rand -hex 32`) and keep it stable per deployment.

See the [self-hosting guide](apps/docs/src/content/docs/guides/self-hosting.md) for flags, the systemd unit, the explicit outbound-network inventory, and data survival/backup notes.

## Documentation

- Docs site source: [`apps/docs/`](apps/docs/src/content/docs/) (Astro + Starlight; served at `/docs/` by a packaged hub)
- Architecture & invariants: [`AGENTS.md`](AGENTS.md) · [`DESIGN.md`](DESIGN.md)
- Predeploy walkthrough (including rollback): [`docs/PREDEPLOY.md`](docs/PREDEPLOY.md)
- Launch gates / release checklist: [`docs/LAUNCH.md`](docs/LAUNCH.md)
- In-repo specs & guides: [`docs/spec/MCSP-v0.2.md`](docs/spec/MCSP-v0.2.md) (CC0-1.0), [`docs/ACCESSIBILITY.md`](docs/ACCESSIBILITY.md), [`docs/COMPATIBILITY.md`](docs/COMPATIBILITY.md)
- Machine-readable summary: [`apps/docs/public/llms.txt`](apps/docs/public/llms.txt)

## Contributing & Community

New contributors are very welcome — whether you write Go, JavaScript, Lua (Mudlet), TinTin++ scripts, or want to test accessibility with a screen reader.

- Start here: [`CONTRIBUTING.md`](CONTRIBUTING.md) (local setup, starter tasks, protocol RFC process)
- Current priorities: [`ROADMAP.md`](ROADMAP.md)
- Verify before opening a PR: `make check` (runs Go build/vet/race tests, SDK tests, Node package & docs checks, and Svelte check)
- Security reports: [`SECURITY.md`](SECURITY.md) (private disclosure only — please do not open public issues for vulnerabilities)
- Code of Conduct: [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md)

## License

- Code: [Apache-2.0](LICENSE)
- Protocol specifications under `docs/spec/`: [CC0-1.0](docs/spec/LICENSE)

---

If you like this project, please consider donating to [withmorehope.org](https://withmorehope.org).
