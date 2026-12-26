# MUDcast

**Open, modern live streaming, instant clips, and live discovery for MUDs.**

MUDcast streams crisp, selectable ANSI text alongside optional structured GMCP state (vitals, room, map) and AI agent decision traces — at a fraction of the bandwidth of video, with protocol-level privacy, server-enforced anti-sniping delay, and zero lock-in.

## Three Independent Products

1. **MUDcast Protocol (`docs/spec/`)** — Open, vendor-neutral specifications (`MCSP`, `.mcast`, `GMCP MUDcast 1`, `/.well-known/mudcast.json`), dedicated to the public domain (CC0-1.0). Anyone can build a competing directory, viewer, or self-hosted relay.
2. **MUDcast SDK (`sdk/go/`, `packages/core/`, `packages/player/`)** — Libraries, embeddable `<mudcast-player>` Web Component, and client/gateway tools (Apache-2.0).
3. **MUDcast Server & Hub (`cmd/mudcast-server/`, `web/`)** — Single-binary Go streaming hub powering `mudcast.org` and self-hosted MUD deployments.

## Quickstart (Milestone 0.1 — First Light)

```bash
# Terminal 1: Start the self-hosted MUDcast server (serves viewer UI at http://127.0.0.1:8787)
go run ./cmd/mudcast-server

# Terminal 2: Stream the Pippin AI demo (or connect a real producer)
go run ./cmd/mudcast-demo
```

Then open `http://127.0.0.1:8787` in your browser to watch live with delayed publication timeline, GMCP vitals/room HUD, AI decision trace, DVR rewind, and `.mcast` clip export.

## License

- Code: [Apache-2.0](LICENSE)
- Protocol specifications under `docs/spec/`: [CC0-1.0](docs/spec/LICENSE)
