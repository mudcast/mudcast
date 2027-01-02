---
title: Go live
description: Broadcast live ANSI MUD gameplay using Mudlet, TinTin++, or the universal mudcast proxy CLI — zero MUD server changes required.
---

Connect your client, review what viewers can see, then pair with a hub you trust. You can [install a broadcaster without Go](/docs/guides/setup/).

## Choose a broadcaster

Use [Mudlet](#option-1-mudlet-mudcastmpackage), the [proxy](#option-2-universal-cli-proxy-mudcast-proxy) for other clients, or [TinTin++](#option-3-tintin-mudcasttin). TinTin++ can use the proxy route too. If your game offers native streaming, follow its in-game instructions.

:::caution[Before broadcasting]
Check your MUD’s rules and get consent. Start after login. Approving a pairing asks who can find the broadcast. **Public** is the default. Anyone can watch a public broadcast. It is listed on the hub’s Watch page and public stream list while it is live. **Unlisted** is a choice on the same page. Only people with the link can watch an unlisted broadcast. It is on no list. Anyone you share the link with can pass it on. Either way, approving starts the stream.

Client filters can hide public text and miss private messages, especially unfamiliar channels and wrapped lines beyond Mudlet’s five or the proxy’s eight continuation lines. In rehearsal, `PUBLIC` means unclassified. Review the actual text.

Panic must reach the hub before publication. Wait for confirmation. If you disconnect, assume panic is unconfirmed. Text viewers have already seen cannot be recalled.
:::

## Check the hub

- Mudlet code defaults to `https://mudcast.org`. That hub has not launched. It operates no public hub. Set a hub you trust first with `mc hub <url>`. Then run `mc live`. Check the Hub line in the preview.
- The proxy defaults to `http://127.0.0.1:8787`. That address only reaches a hub running on your own computer. For a remote hub, pass `--hub <url>` when you start the proxy.

GMCP defaults differ by route. Mudlet shares no GMCP until you run `mc gmcp on`. The proxy shares allowlisted GMCP unless you pass `--no-gmcp`.

Replace `https://your-hub.example` below with your hub’s address.

| Broadcaster | Best For | Server Changes Needed? |
|---|---|---|
| **Mudlet (`mudcast.mpackage`)** | Mudlet 4.x players on any MUD | None |
| **Universal CLI (`mudcast proxy`)** | Any Telnet/TLS client (TinTin++, MUSHclient, BlowTorch, BeipMU, etc.) | None |
| **TinTin++ (`mudcast.tin`)** | Screen-reader players. Proxy mode on any MUD. Native mode on MUDs supporting `GMCP MUDcast 1` | None in proxy mode. Native mode needs server GMCP `MUDcast 1` |

:::note[Zero Credentials Over Telnet]
All MUDcast broadcasters authenticate via **RFC 8628 device pairing** directly with the hub over HTTPS. You will never be asked to type a password or Bearer token into an in-game MUD command.
:::

---

## Option 1: Mudlet (`mudcast.mpackage`)

The universal Mudlet package is pure Lua. It uses only Mudlet built-ins. It sends MCSP v0.2 batches to the hub over HTTPS. It uses Mudlet's `postHTTP()` and `yajl` JSON library (`POST /v1/ingest/batch`).

### 1. Install the package

1. Download `mudcast.mpackage` from your hub's `/downloads/` page (see [Set Up Without Go](/docs/guides/setup/)) or from [`integrations/mudlet`](https://github.com/mudcast/mudcast/tree/main/integrations/mudlet) in a checkout.
2. Open the profile you play in, in **Mudlet 4.x**.
3. Open **Toolbox &rarr; Package Manager &rarr; Install** and select `mudcast.mpackage`.
4. Type `mc help` in the Mudlet command bar to verify it loaded. You should see the `[ MUDcast ]` help list. It lists `mc live` first.

### 2. Pair and go live

```text
mc hub https://your-hub.example
mc live 30
mc confirm
```

`mc live` is a safe preview only. It sends nothing. Check the preview's Hub, Listing, delay, GMCP, clips, VOD and character lines. The Listing line says PUBLIC by default. You can choose Unlisted on the pairing page instead.

`mc confirm` asks the hub for a pairing code over HTTPS. Mudlet prints the code and an approval link. One example link is `https://your-hub.example/pair`. Open that link and approve the code there. The pairing page may show the delay, privacy, clips and GMCP details. It may ask you to sign in if the hub requires it. Choose Public or Unlisted on that page. Read what each choice means there. Approving starts the stream. The stream goes live only after the hub accepts the approved token. The delay you set applies then. The hub may enforce a longer minimum delay.

After approval, Mudlet prints a PUBLIC or UNLISTED line and a Watch link. Share that link only with people you want to watch.

If the code expires, run `mc live` and then `mc confirm` again. The pairing page may show a wait time after too many tries. The hub sends that wait as `Retry-After` / `retry_after_sec`. Wait for the countdown to end. Then retry pairing. Nothing streams until approval completes.

If the hub cannot be reached, Mudlet prints `Failed to request pairing code from ...`. Check the Hub line in the preview. Check the hub address you set.

### 3. Essential Mudlet commands

All commands accept `mc` or `mudcast` and are swallowed client-side (never sent to the MUD):

| Command | Action |
|---|---|
| `mc live [delay]` | Safe preview only — review capture settings, sends nothing (default delay: `30`s) |
| `mc confirm` | Accept the preview, request a pairing code, and start after browser approval |
| `mc preview` | Show the preview again. Sends nothing |
| `mc stop` | Stop capture at once and end the stream. Done only when the hub acknowledges. Does not purge the delay buffer or revoke the token |
| `mc revoke` | Revoke your ingest token at the hub (pair again to resume). On failure the token may stay valid for 24 hours. Run `mc revoke` again to retry |
| `mc mask` | Toggle **map mask** (`Room.Info` suppressed while terminal text, including room names, still continues) |
| `mc blackout` | Toggle **full blackout** (all terminal output, GMCP, and markers suppressed) |
| `mc panic` | Stop capture, wipe the local queue and request a purge of the hub's unpublished delay ring. Confirmed only when the hub acknowledges |
| `mc clip [title]` | Request a clip of already published text after `mc clips on` (refused during blackout). Saved only once a link appears |
| `mc gmcp on\|off`, `mc clips on\|off`, `mc vod on\|off` | Consent toggles for the next stream (all default **off**. `mc gmcp off` applies right away) |
| `mc character <name>` | Public character name (default **not shared**. `off` clears) |
| `mc test <line>` | Classify one line: would the filter drop it? Sends nothing |
| `mc unmask` | Resume after blackout, map mask, or a confirmed panic |
| `mc delay <sec>` | Update stream delay in seconds (0 to 86400). The hub may enforce a higher floor |
| `mc hub <url>` | Point at a self-hosted hub. Use `https://` only, except `http://` on localhost or loopback. No credentials or query |
| `mc status` | Display connection state, watch URL, delay, mask, and filtered line count |
| `mc help` | Show the command list |

### Privacy behavior in Mudlet

Client-side capture cannot know a MUD's internal channel types. The package declares `verified_mud: false` and `privacy_mode: "heuristic"`. Before lines enter the outbound queue, `mudcast.isPrivateLine()` suppresses common private tells, whispers, pages, password and token prompts, and party or group chat. Party chat suppression is on by default (`mudcast.include_party_chat = false`). If sensitive text appears on screen while streaming with a delay, run `mc panic` within your delay window to wipe it before viewers see it.

---

## Option 2: Universal CLI Proxy (`mudcast proxy`)

`mudcast proxy` is a local Telnet/TLS proxy on your computer. It sits between **any** MUD client and **any** MUD server. It handles RFC 857 `IAC WILL ECHO` password suppression. It declines MCCP1, MCCP2 and MCCP3 compression. The proxy can then read frames without breaking clients like TinTin++. It streams UTF-8 ANSI output and GMCP to any MCSP v0.2 hub.

### 1. Get the `mudcast` binary (no Go build for players)

Download the native binary for your system from your hub's `/downloads/` page and check it against `SHA256SUMS`, or install the CLI tarball globally with Node 20+. See [Set Up Without Go](/docs/guides/setup/) for both routes and checksums. Treat a binary from a source you do not trust as untrusted. Building from a [`github.com/mudcast/mudcast`](https://github.com/mudcast/mudcast) checkout with Go is a developer alternative, not the player route.

### 2. Start the local proxy

Run the proxy in a terminal. Leave that terminal running while you play. You should see a `mudcast proxy listening on ...` line. The next line tells you to connect your MUD client to the listen address and type `##live`. Press Ctrl-C in that terminal to stop the proxy.

Examples on this page use `mudcast` as the command name. With the native binary, use your downloaded file name instead. One Linux example is `./mudcast-linux-x64 proxy ...`. Mac file names start with `mudcast-darwin-`. Replace `./mudcast` in the example below the same way. Flags accept one dash or two. `--hub` and `-hub` mean the same thing.

```bash
./mudcast proxy --hub https://your-hub.example --delay 30 --mud-name "My MUD" --char "Hero" mud.example.org:4000
```

Useful flags:

| Flag | Default | Description |
|---|---|---|
| `--listen` | `127.0.0.1:7777` | Local TCP address for your MUD client |
| `--tls` | `false` | Dial the upstream MUD over TLS |
| `--hub` | `http://127.0.0.1:8787` | Hub base URL. Remote (non-loopback) hubs require `https://`. Plaintext `http://` is loopback-only. `--tls` is the upstream MUD transport only, never the hub |
| `--allow-clips` / `--allow-vod` | off | Permit viewer clips / longer retention. Both stay off unless you pass the flag |
| `--no-gmcp` | off | Omit structured status. GMCP is sent by default. Pass this flag to stop sending it |
| `--delay` | `30` | Publication delay in seconds |
| `--encoding` | `latin1` | Upstream text encoding (`latin1`, `utf-8` or `cp1252`) |
| `--mud` | upstream host | MUD host/identifier |
| `--mud-name` | `""` | Human-readable MUD display name |
| `--privacy-profile` | `generic` | Privacy profile: `generic` (default, auto-selected by `--mud` slug), `groupchat`, or `clan` — extra channel vocabulary layered on the base heuristic, never a proof of safety |
| `--char` | `""` | Public character name. An empty value shares no character name |
| `--title` | `""` | Stream title |

### 3. Connect your MUD client and go live

Connect your MUD client (TinTin++, MUSHclient, Mudlet, etc.) to `127.0.0.1:7777`. Log in to your MUD through the proxy as usual. Nothing is broadcast yet.

All proxy commands start with `##`. The proxy handles them on your computer. It does not send them to the MUD. Use one broadcaster route at a time for a stream. Mudlet `mc` commands and proxy `##` commands pair in different ways.

- `##preview [title]` — Show what would be public. Sends nothing
- `##test <line>` — Classify one line `PRIVATE` (filtered) or `PUBLIC (unclassified)`. Sends nothing
- `##rehearsal <line>` — Same classification plus the blanket heuristic warning. Sends nothing
- `##live [title]` — Show what will be public and start device pairing. Approving the code in the browser starts the stream. If the code expires or pairing fails, type `##live` again to retry
- `##mask` — Toggle map/room masking
- `##blackout` — Toggle full blackout
- `##unmask` — Clear active mask
- `##panic` — Stop capture and ask the hub to purge unpublished output `[t_pub, t_now]`. Wait for the `PANIC confirmed` message. A request alone does not prove the purge happened
- `##clip [title]` — Send a clip marker (needs `--allow-clips`). The proxy does not save it — save published text from the viewer's published window
- `##status` — Check live, mask and panic state.
- `##stop` — Stop broadcasting or cancel pairing. Does not purge already-sent output or revoke the token
- `##revoke` — Revoke your ingest token at the hub (pair again to resume). On failure the token may stay valid up to 24 hours after approval. Type `##revoke` again to retry
- `##help` — List proxy commands

When you type `##live`, the proxy first prints what will be public. It then prints a pairing link and code. It prints `Waiting for approval...` next. Open the link and approve the code. Choose Public or Unlisted on the pairing page. After the hub accepts, you should see a `LIVE — Watch:` line with a watch link and delay in your client. An unlisted stream adds a line that only people with the link can watch.

The proxy has no delay command while live. Stop the proxy and restart it with a new `--delay` value to change delay.

---

## Option 3: TinTin++ (`mudcast.tin`)

The TinTin++ script uses short `[MUDcast]` status lines. It uses **no ASCII box art**. That suits screen-reader players.

- **Proxy mode.** Start the proxy (Option 2 above). Load `mudcast.tin` if you want short aliases. Connect TinTin++ to the proxy with `#session game 127.0.0.1 7777`. Log in through the proxy. Then use `#send {##live}`, `#send {##panic}`, `#send {##stop}` or `#send {##revoke}`. The loaded script also provides one-word aliases. They are `mclive`, `mcstatus`, `mcpanic`, `mcblackout`, `mcunmask`, `mcstop`, `mcmask`, `mcclip`, `mcpreview`, `mctest`, `mcrehearsal` and `mchelp`. There is no `mcrevoke` alias. Send `#send {##revoke}` for that one.
- **On a MUD with native `GMCP MUDcast 1`:** Load the TinTin++ script before `#session`. The script must see GMCP negotiation when you connect. From a downloaded file, run `#read mudcast.tin`. In a checkout, run `#read integrations/tintin/mudcast.tin`.

`dp` commands are TinTin++ script commands. Type them in TinTin++ input. They are not in-game commands. The script negotiates `Core.Supports.Add ["MUDcast 1"]` over Telnet Option 201. It provides commands (`dp live`, `dp start`, `dp confirm`, `dp clips on|off`, `dp mask`, `dp blackout`, `dp unmask`, `dp panic`, `dp clip`, `dp stop`, `dp delay <seconds>`, `dp help`). `dp start` only shows a preview and sends nothing. `dp confirm` sends the stream request. `dp live` shows the pairing code and URL from the current MUD's `MUDcast.PairCode`. If the code or URL is absent or invalid, the script says so. It does not substitute another hub.

---

Native GMCP panic is a request. MUDcast 1 has no confirmation for it. The script never says a native panic succeeded. Check the watch page before you resume. Published text cannot be recalled. Delayed text may still publish if the request was lost.

### Rehearse offline before you go live

Nothing is sent and no MUD or hub is contacted. Flags accept `-flag` or `--flag`. Examples use `mudcast` as the command name. Substitute your downloaded file name if you use the native binary:

```bash
mudcast rehearsal --privacy-profile groupchat "Some public line" "Ada tells you: secret"
mudcast proxy --rehearsal --privacy-profile clan < lines.txt
```

You should see `PUBLIC (unclassified)` for the first example line. You should see `PRIVATE` for the second line. Each line gets that verdict with a warning that unrecognized private chat can still be broadcast.

`##test` and `##rehearsal` inside a proxy session classify one line the same way. The selected profile applies. They check only that one line. They do not show wrapped lines after it. They also do not show password hiding at the login prompt.

---

## Try it locally with the scripted demo

This section needs a developer checkout with Go. Players without Go can skip it. To watch the whole pipeline without a MUD connection, run the hub and the bundled demo producer:

```bash
go run ./cmd/mudcast-server -min-delay 30   # viewer at http://127.0.0.1:8787
go run ./cmd/mudcast-demo                   # demo stream appears in the viewer
```

**Pippin is a scripted demo.** The loop is canned and hand-authored. The title is "Pippin attempts to buy bread (again)". Vitals and decision traces are synthetic. It connects to no real MUD. It uses no real AI model. It streams no real gameplay. Use it to explore the viewer, delay ring, DVR rewind, and `.mcast` export safely.
