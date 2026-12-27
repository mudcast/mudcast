---
title: Go Live in Under 10 Minutes
description: Broadcast live ANSI MUD gameplay using Mudlet, TinTin++, or the universal mudcast proxy CLI — zero MUD server changes required.
---

You do **not** need server administrator privileges or MUD source-code changes to broadcast on MUDcast. Pick the broadcaster that matches your client:

| Broadcaster | Best For | Server Changes Needed? |
|---|---|---|
| **Mudlet (`mudcast.mpackage`)** | Mudlet 4.x players on any MUD | None |
| **Universal CLI (`mudcast proxy`)** | Any Telnet/TLS client (TinTin++, MUSHclient, BlowTorch, BeipMU, etc.) | None |
| **TinTin++ (`mudcast.tin`)** | Screen-reader players on MUDs supporting `GMCP MUDcast 1` | Server-side GMCP `MUDcast 1` |

:::note[Zero Credentials Over Telnet]
All MUDcast broadcasters authenticate via **RFC 8628 device pairing** directly with the hub over HTTPS. You will never be asked to type a password or Bearer token into an in-game MUD command.
:::

---

## Option 1: Mudlet (`mudcast.mpackage`)

The universal Mudlet package is pure Lua with zero external dependencies. It streams over Mudlet's built-in `postHTTP()` and `yajl` JSON library using MCSP v0.2 HTTPS micro-batching (`POST /v1/ingest/batch`).

### 1. Install the package

1. Download `integrations/mudlet/mudcast.mpackage` from [`github.com/mudcast/mudcast`](https://github.com/mudcast/mudcast/tree/main/integrations/mudlet).
2. Open your profile in **Mudlet 4.x**.
3. Open **Toolbox &rarr; Package Manager &rarr; Install** and select `mudcast.mpackage`.
4. Type `mc help` in the Mudlet command bar to verify it loaded.

### 2. Pair and go live

```text
mc live 30
```

Mudlet requests a short-lived pairing code from the hub over HTTPS and prints a verification URL (for example `https://mudcast.org/pair`). Open that URL in your browser, approve the code, and your stream goes live automatically with a 30-second publication delay.

### 3. Essential Mudlet commands

All commands accept `mc` or `mudcast` and are swallowed client-side (never sent to the MUD):

| Command | Action |
|---|---|
| `mc live [delay]` | Pair via RFC 8628 and start broadcasting (default delay: `30`s) |
| `mc stop` | Send exit frame (`x`), flush, and stop cleanly |
| `mc mask` | Toggle **map mask** (`Room.Info` suppressed while text continues) |
| `mc blackout` | Toggle **full blackout** (all terminal output, GMCP, and markers suppressed) |
| `mc panic` | **Immediately** wipe the local queue, enter blackout, and purge the hub's unpublished delay ring `[t_pub, t_now]` |
| `mc clip [title]` | Emit a clip marker (`m`) and save a shareable `.mcast` clip |
| `mc delay <sec>` | Update stream delay in seconds |
| `mc hub <url>` | Point at a self-hosted hub (`https://` or `http://`) |
| `mc status` | Display connection state, watch URL, delay, mask, and filtered line count |

### Privacy behavior in Mudlet

Because client-side capture cannot know a MUD's internal channel types, `mudcast.mpackage` honestly declares `verified_mud: false` and `privacy_mode: "heuristic"`. Before lines enter the outbound queue, `mudcast.isPrivateLine()` suppresses common private tells, whispers, pages, password/token prompts, and party/group chat (`mudcast.include_party_chat = false` by default). If sensitive text ever appears on screen while streaming with a delay, run `mc panic` within your delay window to wipe it before viewers see it.

---

## Option 2: Universal CLI Proxy (`mudcast proxy`)

`mudcast proxy` is a lightweight local Telnet/TLS proxy that sits between **any** MUD client and **any** MUD server. It handles RFC 857 `IAC WILL ECHO` password suppression, declines MCCP1/2/3 compression cleanly so it can inspect frames without breaking clients like TinTin++, and streams UTF-8 ANSI output + GMCP to any MCSP v0.2 hub.

### 1. Build or install `mudcast`

```bash
go install github.com/mudcast/mudcast/cmd/mudcast@latest
```

Or build directly from a local checkout:

```bash
go build -o mudcast ./cmd/mudcast
```

### 2. Start the local proxy

```bash
mudcast proxy --delay 30 --mud-name "My MUD" --char "Hero" mud.example.org:4000
```

Useful flags:

| Flag | Default | Description |
|---|---|---|
| `--listen` | `127.0.0.1:4000` | Local TCP address for your MUD client |
| `--tls` | `false` | Dial the upstream MUD over TLS |
| `--hub` | `https://mudcast.org` | Target MUDcast hub base URL |
| `--delay` | `30` | Publication delay in seconds |
| `--encoding` | `latin1` | Upstream text encoding (`latin1` or `utf-8`) |
| `--mud` | upstream host | MUD host/identifier |
| `--mud-name` | `""` | Human-readable MUD display name |
| `--char` | `""` | Character name |
| `--title` | `""` | Stream title |

### 3. Connect your MUD client and go live

Connect your MUD client (TinTin++, MUSHclient, Mudlet, etc.) to `127.0.0.1:4000`. All proxy commands start with `##` and are swallowed locally before reaching the MUD:

- `##live` — Pair via RFC 8628 and start broadcasting
- `##mask` — Toggle map/room masking
- `##blackout` — Toggle full blackout
- `##unmask` — Clear active mask
- `##panic` — Wipe the unpublished delay ring `[t_pub, t_now]` and enter blackout
- `##clip [title]` — Save a shareable `.mcast` clip
- `##stop` — Stop broadcasting
- `##help` — List proxy commands

---

## Option 3: TinTin++ (`mudcast.tin`)

**TinTin++** is a first-class broadcaster target, designed for screen-reader players with **zero ASCII box-art** and clean, concise `[MUDcast]` status announcements.

- **On any MUD (no server integration):** Run `mudcast proxy` and connect TinTin++ (`tt++ -G -s`) to `127.0.0.1:4000`, then use `##live`, `##panic`, and `##stop`.
- **On a MUD with native `GMCP MUDcast 1`:** Load the TinTin++ script directly:

```text
#read integrations/tintin/mudcast.tin
```

It negotiates `Core.Supports.Add ["MUDcast 1"]` over Telnet Option 201 and provides screen-reader-friendly commands (`dp live`, `dp start`, `dp mask`, `dp blackout`, `dp unmask`, `dp panic`, `dp clip`, `dp stop`, `dp delay <seconds>`).
