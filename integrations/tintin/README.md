# MUDcast for TinTin++

MUDcast supports TinTin++ as a first-class, screen-reader-friendly broadcaster in two modes:

1. **Native `GMCP MUDcast 1` mode** (`mudcast.tin`) — for MUDs with native MUDcast support (such as **Dark Pawns**). Zero credentials over Telnet, server-side positive privacy filtering, and server-enforced delay.
2. **`mudcast proxy` mode** — for **any MUD on Earth**, with zero server changes required.

All announcements in `mudcast.tin` and `mudcast proxy` use concise, single-line text without ASCII box-art so NVDA, JAWS, VoiceOver, Orca, Speakup, and TDSR read every status update cleanly.

---

## Mode 1: Native GMCP (`mudcast.tin` on Dark Pawns)

Load the script inside TinTin++:

```tintin
#read integrations/tintin/mudcast.tin
```

Connect to your MUD as usual (for example, `#session dp darkpawns.org 7777` or TLS via `stunnel`/TinTin++ `#ssl`). When the server advertises Telnet option `201` (`GMCP`), `mudcast.tin` automatically enables GMCP and registers `Core.Supports.Add ["MUDcast 1"]`.

### Commands (`dp ...`)

| Command | Action |
|---|---|
| `dp live [title]` | Request an RFC 8628 device pairing code (`MUDcast.Pair`) |
| `dp start [title]` | Start streaming once paired (`MUDcast.Start`) |
| `dp mask` | Toggle `map` masking (redacts `Room.Info` and map coordinates) |
| `dp blackout` | Toggle full `blackout` masking (hides output and GMCP) |
| `dp unmask` | Clear masking (`none`) |
| `dp panic` | Purge the unpublished delay ring and enter `blackout` immediately |
| `dp clip [title]` | Save a 60-second clip marker (`MUDcast.Clip`) |
| `dp stop` | Stop broadcasting (`MUDcast.Stop`) |
| `dp delay <seconds>` | Set preferred delay in seconds (default `90`) |
| `dp help` | Print the command list locally |

---

## Mode 2: Universal Broadcasting (`mudcast proxy` for Any MUD)

`mudcast proxy` sits between TinTin++ (or any Telnet/MUD client) and any upstream MUD server. It relays TCP bytes transparently while stripping passwords (`IAC WILL ECHO` / `Password:` heuristics) and private tells, forwarding public ANSI output and `Char.Vitals` / `Char.Status` / `Room.Info` GMCP frames over MCSP v0.2.

### 1. Start `mudcast proxy`

```bash
go run ./cmd/mudcast proxy \
  -hub https://mudcast.org \
  -mud examplemud.org \
  -mud-name "Example MUD" \
  -char MyHero \
  -delay 30 \
  examplemud.org:4000
```

Add `-tls` if the upstream MUD uses Telnet-over-TLS, or `-encoding utf-8` if the MUD sends UTF-8 instead of Latin-1.

### 2. Connect TinTin++ to the Local Proxy

```tintin
#session game 127.0.0.1 7777
```

### 3. Control Your Stream with `##` Commands

Commands starting with `##` are swallowed locally by `mudcast proxy` before reaching the MUD:

| Command | Action |
|---|---|
| `##live [title]` | Start RFC 8628 pairing, print the 6-character code, and go live once approved |
| `##mask` | Toggle `map` / `none` masking |
| `##blackout` | Toggle `blackout` / `none` masking |
| `##unmask` | Clear masking (`none`) |
| `##panic` | Purge the unpublished delay buffer on the hub and enter `blackout` |
| `##clip [title]` | Save a clip marker and print the `.mcast` clip URL |
| `##stop` | Stop broadcasting (or cancel pending pairing) |
| `##help` | Print the command list locally |

### Privacy Notes for `mudcast proxy`

- **Client keystrokes (`stdin`) are never broadcast.**
- **RFC 857 `IAC WILL ECHO` .. `IAC WONT ECHO`** and `Password:` prompt heuristics pause output capture during password entry.
- **Private-line heuristics** drop lines matching common tell/whisper/clan patterns before anything leaves your machine.
- The stream explicitly declares `capabilities.verified_mud: false` and `capabilities.privacy_mode: "heuristic"` so spectators know the capture boundary.
