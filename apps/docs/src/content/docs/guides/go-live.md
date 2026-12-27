---
title: Go Live in Under 10 Minutes
description: Broadcast live ANSI MUD gameplay using Mudlet, TinTin++, or the universal mudcast proxy CLI — zero MUD server changes required.
---

:::note[Release candidate]
`mudcast.org` has not launched and operates no public hub. Substitute your own hub URL (`https://your-hub.example` below) everywhere it appears. Defaults differ per client: Mudlet's code default is `https://mudcast.org` (not launched — set `mc hub <url>` before `mc live`, and check the Hub line in the preview); `mudcast proxy` defaults to loopback `http://127.0.0.1:8787` (set `--hub <url>` for a remote hub).
:::

:::caution[Before broadcasting]
Check your MUD’s rules and get consent. Start after login. Client filters are line-based heuristics, not proof of safety: they over-suppress some public lines, miss unrecognized private text (including wrapped continuations beyond Mudlet's 5 / proxy's 8 lines and channel formats outside the shipped patterns/profiles), and a `PUBLIC` rehearsal verdict means *unclassified*, never proven public. Nothing can retract a download. A panic request must reach the hub before publication. Wait for confirmation and treat a lost connection as unconfirmed.
:::

No Go toolchain? See [Set Up Without Go](/docs/guides/setup/).

You do **not** need server administrator privileges or MUD source-code changes to broadcast on MUDcast. Pick the broadcaster that matches your client:

| Broadcaster | Best For | Server Changes Needed? |
|---|---|---|
| **Mudlet (`mudcast.mpackage`)** | Mudlet 4.x players on any MUD | None |
| **Universal CLI (`mudcast proxy`)** | Any Telnet/TLS client (TinTin++, MUSHclient, BlowTorch, BeipMU, etc.) | None |
| **TinTin++ (`mudcast.tin`)** | Screen-reader players; proxy mode on any MUD, native mode on MUDs supporting `GMCP MUDcast 1` | None in proxy mode; native mode needs server GMCP `MUDcast 1` |

:::note[Zero Credentials Over Telnet]
All MUDcast broadcasters authenticate via **RFC 8628 device pairing** directly with the hub over HTTPS. You will never be asked to type a password or Bearer token into an in-game MUD command.
:::

---

## Option 1: Mudlet (`mudcast.mpackage`)

The universal Mudlet package is pure Lua with zero external dependencies. It streams over Mudlet's built-in `postHTTP()` and `yajl` JSON library using MCSP v0.2 HTTPS micro-batching (`POST /v1/ingest/batch`).

### 1. Install the package

1. Download `mudcast.mpackage` from your hub's `/downloads/` page (see [Set Up Without Go](/docs/guides/setup/)) or from [`integrations/mudlet`](https://github.com/mudcast/mudcast/tree/main/integrations/mudlet) in a checkout.
2. Open your profile in **Mudlet 4.x**.
3. Open **Toolbox &rarr; Package Manager &rarr; Install** and select `mudcast.mpackage`.
4. Type `mc help` in the Mudlet command bar to verify it loaded.

### 2. Pair and go live

```text
mc hub https://your-hub.example
mc live 30
mc confirm
```

`mc live` is a safe preview only: it sends nothing. Check the preview's Hub, delay, GMCP/clips/VOD and character lines, then `mc confirm` requests a short-lived pairing code from the hub over HTTPS and prints a verification URL (for example `https://your-hub.example/pair`). Open that URL, approve the code (the pairing page may show the delay/privacy/clips/GMCP disclosure and ask you to sign in if the hub requires it), and the stream goes live only after the hub accepts the approved token, with a 30-second publication delay. If the code expires (run `mc live` + `mc confirm` again) or the pairing page shows a “too many attempts” countdown (hub `Retry-After` / `retry_after_sec`), wait it out and retry pairing; nothing streams until approval completes.

### 3. Essential Mudlet commands

All commands accept `mc` or `mudcast` and are swallowed client-side (never sent to the MUD):

| Command | Action |
|---|---|
| `mc live [delay]` | Safe preview only — review capture settings, sends nothing (default delay: `30`s) |
| `mc confirm` | Accept the preview, request a pairing code, and start after browser approval |
| `mc preview` | Show the preview again; sends nothing |
| `mc stop` | Stop capture at once and end the stream; done only when the hub acknowledges. Does not purge the delay buffer or revoke the token |
| `mc revoke` | Revoke your ingest token at the hub (pair again to resume); on failure the token may stay valid for 24 hours — run `mc revoke` again to retry |
| `mc mask` | Toggle **map mask** (`Room.Info` suppressed while terminal text, including room names, still continues) |
| `mc blackout` | Toggle **full blackout** (all terminal output, GMCP, and markers suppressed) |
| `mc panic` | Stop capture, wipe the local queue and request a purge of the hub's unpublished delay ring; confirmed only when the hub acknowledges |
| `mc clip [title]` | Request a clip of already published text after `mc clips on` (refused during blackout); saved only once a link appears |
| `mc gmcp on\|off`, `mc clips on\|off`, `mc vod on\|off` | Consent toggles for the next stream (all default **off**; `mc gmcp off` applies immediately) |
| `mc character <name>` | Public character name (default **not shared**; `off` clears) |
| `mc test <line>` | Classify one line: would the filter drop it? Sends nothing |
| `mc unmask` | Resume after blackout, map mask, or a confirmed panic |
| `mc delay <sec>` | Update stream delay in seconds |
| `mc hub <url>` | Point at a self-hosted hub (`https://` only, except `http://` on localhost/loopback; no credentials or query) |
| `mc status` | Display connection state, watch URL, delay, mask, and filtered line count |

### Privacy behavior in Mudlet

Because client-side capture cannot know a MUD's internal channel types, `mudcast.mpackage` honestly declares `verified_mud: false` and `privacy_mode: "heuristic"`. Before lines enter the outbound queue, `mudcast.isPrivateLine()` suppresses common private tells, whispers, pages, password/token prompts, and party/group chat (`mudcast.include_party_chat = false` by default). If sensitive text ever appears on screen while streaming with a delay, run `mc panic` within your delay window to wipe it before viewers see it.

---

## Option 2: Universal CLI Proxy (`mudcast proxy`)

`mudcast proxy` is a lightweight local Telnet/TLS proxy that sits between **any** MUD client and **any** MUD server. It handles RFC 857 `IAC WILL ECHO` password suppression, declines MCCP1/2/3 compression cleanly so it can inspect frames without breaking clients like TinTin++, and streams UTF-8 ANSI output + GMCP to any MCSP v0.2 hub.

### 1. Get the `mudcast` binary (no Go build for players)

Download the native binary for your system from your hub's `/downloads/` page and check it against `SHA256SUMS`, or install the CLI tarball globally with Node 20+ — see [Set Up Without Go](/docs/guides/setup/) for both routes, checksums, and upgrade/uninstall steps. Treat a binary from a source you do not trust as untrusted. Building from a [`github.com/mudcast/mudcast`](https://github.com/mudcast/mudcast) checkout with Go is a developer alternative, not the player route.

### 2. Start the local proxy

```bash
./mudcast proxy --hub https://your-hub.example --delay 30 --mud-name "My MUD" --char "Hero" mud.example.org:4000
```

Useful flags:

| Flag | Default | Description |
|---|---|---|
| `--listen` | `127.0.0.1:7777` | Local TCP address for your MUD client |
| `--tls` | `false` | Dial the upstream MUD over TLS |
| `--hub` | `http://127.0.0.1:8787` | Hub base URL. Remote (non-loopback) hubs require `https://`; plaintext `http://` is loopback-only. `--tls` is the upstream MUD transport only, never the hub |
| `--allow-clips` / `--allow-vod` | off | Permit viewer clips / longer retention |
| `--no-gmcp` | off | Omit structured status |
| `--delay` | `30` | Publication delay in seconds |
| `--encoding` | `latin1` | Upstream text encoding (`latin1`, `utf-8` or `cp1252`) |
| `--mud` | upstream host | MUD host/identifier |
| `--mud-name` | `""` | Human-readable MUD display name |
| `--privacy-profile` | `generic` | Privacy profile: `generic` (default, auto-selected by `--mud` slug), `groupchat`, or `clan` — extra channel vocabulary layered on the base heuristic, never a proof of safety |
| `--char` | `""` | Character name |
| `--title` | `""` | Stream title |

### 3. Connect your MUD client and go live

Connect your MUD client (TinTin++, MUSHclient, Mudlet, etc.) to `127.0.0.1:7777`. All proxy commands start with `##` and are swallowed locally before reaching the MUD:

- `##preview [title]` — Show what would be public; sends nothing
- `##test <line>` — Classify one line `PRIVATE` (filtered) or `PUBLIC (unclassified)`; sends nothing
- `##rehearsal <line>` — Same classification plus the blanket heuristic warning; sends nothing
- `##live [title]` — Show what will be public and start device pairing; approving the code in the browser starts the stream. If the code expires or pairing fails, type `##live` again to retry
- `##mask` — Toggle map/room masking
- `##blackout` — Toggle full blackout
- `##unmask` — Clear active mask
- `##panic` — Wipe the unpublished delay ring `[t_pub, t_now]` and enter blackout
- `##clip [title]` — Send a clip marker (needs `--allow-clips`). The proxy does not save it — save published text from the viewer's published window
- `##status` — Check live, mask and panic state.
- `##stop` — Stop broadcasting or cancel pairing. Does not purge already-sent output or revoke the token
- `##revoke` — Revoke your ingest token at the hub (pair again to resume); on failure type `##revoke` again to retry
- `##help` — List proxy commands

---

## Option 3: TinTin++ (`mudcast.tin`)

**TinTin++** is a first-class broadcaster target, designed for screen-reader players with **zero ASCII box-art** and clean, concise `[MUDcast]` status announcements.

- **Proxy mode** — Connect to `127.0.0.1:7777` and use `#send {##live}`, `#send {##panic}`, `#send {##stop}` or `#send {##revoke}`. When loaded, the script provides `mclive`, `mcstatus`, `mcpanic`, `mcblackout`, `mcunmask`, `mcstop`, `mcmask`, `mcclip`, `mcpreview`, `mctest`, `mcrehearsal` and `mchelp` (there is no `mcrevoke` alias — send `##revoke` literally).
- **On a MUD with native `GMCP MUDcast 1`:** Load the TinTin++ script directly:

```text
#read integrations/tintin/mudcast.tin
```

It negotiates `Core.Supports.Add ["MUDcast 1"]` over Telnet Option 201 and provides screen-reader-friendly commands (`dp live`, `dp start`, `dp confirm`, `dp clips on|off`, `dp mask`, `dp blackout`, `dp unmask`, `dp panic`, `dp clip`, `dp stop`, `dp delay <seconds>`). `dp live` shows the pairing code and URL only from the current MUD's `MUDcast.PairCode`; if absent or invalid, no fallback hub is substituted.

---

Native GMCP panic is a request without a confirmation in MUDcast 1. Check with the operator before resuming.

### Rehearse offline before you go live

Nothing is sent and no MUD or hub is contacted (flags accept `-flag` or `--flag`):

```bash
mudcast rehearsal --privacy-profile groupchat "Some public line" "Ada tells you: secret"
mudcast proxy --rehearsal --privacy-profile clan < lines.txt
```

Each line is classified `PRIVATE` (would be filtered) or `PUBLIC (unclassified)`, with the blanket warning that unrecognized private chat can still be broadcast. `##test`/`##rehearsal` inside a proxy session classify one line the same way (the selected profile applies; wrapped continuations and password-echo suppression are not shown).

---

## Try it locally with the scripted demo

Developer checkout with Go — not a player route. To watch the whole pipeline without a MUD connection, run the hub and the bundled demo producer:

```bash
go run ./cmd/mudcast-server -min-delay 30   # viewer at http://127.0.0.1:8787
go run ./cmd/mudcast-demo                   # demo stream appears in the viewer
```

**Pippin is a scripted demo**: a canned, hand-authored adventure loop ("Pippin attempts to buy bread (again)") with synthetic vitals and decision traces. It connects to no real MUD, uses no real AI model, and streams no real gameplay — use it to explore the viewer, delay ring, DVR rewind, and `.mcast` export safely.
