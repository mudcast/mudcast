# MUDcast for TinTin++

MUDcast supports TinTin++ as a first-class, screen-reader-friendly broadcaster in two modes:

1. **Native `GMCP MUDcast 1` mode** (`mudcast.tin`) — for MUDs with native MUDcast support (such as **Dark Pawns**). Zero credentials over Telnet. Privacy filtering and delay enforcement are done by the MUD server, so they are only as strong as that server's implementation.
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
| `dp live` | Request an RFC 8628 device pairing code (`MUDcast.Pair`). Nothing streams yet |
| `dp start [title]` | Preview title, delay, and clip permission. Sends nothing |
| `dp confirm` | Accept the preview and request the stream (`MUDcast.Start`) |
| `dp clips on\|off` | Let viewers save clips of your next stream (default **off**) |
| `dp mask` | Toggle `map` masking. Refused during blackout |
| `dp blackout` | Toggle full `blackout` masking (hides output and GMCP) |
| `dp unmask` | Clear masking. After a panic you must type `dp unmask confirm` |
| `dp panic` | Request a purge of unpublished delayed output and blackout |
| `dp clip [title]` | Request a 60-second clip (`MUDcast.Clip`); saved only when the server reports a usable `MUDcast.ClipCreated` link |
| `dp stop` | Request the end of the broadcast (`MUDcast.Stop`) |
| `dp delay <seconds>` | Delay for your next stream, whole seconds (default `90`) |
| `dp help` | Print the command list locally |

Load the script **before** `#session` so it can see GMCP negotiation. Without a known MUDcast GMCP connection, commands say they were not sent (`dp panic` still tries). Titles are limited to ASCII letters, digits, spaces, and `. , ! ? ' _ -`. The pairing URL is taken only from the current MUD's `MUDcast.PairCode`; if it is absent or invalid, the script says so instead of substituting another hub. Disconnecting clears pending previews, stream/pairing state, masking and panic state, and restores clips **off** and delay **90** for the next connection.

**Panic has no acknowledgement in GMCP MUDcast 1.** The script therefore never says a native-mode panic succeeded. Check the watch page. Output already published cannot be recalled, and output still in the delay buffer may publish if the request was lost.

---

## Mode 2: Universal Broadcasting (`mudcast proxy` for Any MUD)

`mudcast proxy` sits between TinTin++ (or any Telnet/MUD client) and any upstream MUD server. It relays TCP bytes transparently while stripping passwords (`IAC WILL ECHO` / `Password:` heuristics) and private tells, forwarding public ANSI output and `Char.Vitals` / `Char.Status` / `Room.Info` GMCP frames over MCSP v0.2.

### 1. Start `mudcast proxy`

Get the `mudcast` binary from your hub's `/downloads/` page (native binary verified against `SHA256SUMS`, or the global npm CLI tarball with Node 20+) — see `apps/docs/src/content/docs/guides/setup.md` in a checkout. Players do not build it with `go run`/`go build`. `mudcast.org` has not launched, so name your own hub:

```bash
mudcast proxy \
  -hub https://your-hub.example \
  -mud examplemud.org \
  -mud-name "Example MUD" \
  -delay 30 \
  examplemud.org:4000
```

Omitting `-hub` uses loopback `http://127.0.0.1:8787` only; remote hubs require `https://` (`-tls` below is the upstream MUD transport only, never the hub). Flags accept `-flag` or `--flag`. Add `-tls` if the upstream MUD uses Telnet-over-TLS, or `-encoding utf-8` if the MUD sends UTF-8 instead of Latin-1.

Sharing extras is opt-in: `-char <name>` publishes a character name, `-allow-clips` lets viewers save clips, `-allow-vod` permits retention. GMCP room, vitals, and status data **is sent by default**; add `-no-gmcp` to keep it private. `##live` prints what will be public before you approve pairing in the browser.

### 2. Connect TinTin++ to the Local Proxy

```tintin
#session game 127.0.0.1 7777
```

### 3. Control Your Stream with `##` Commands

Commands starting with `##` are swallowed locally by `mudcast proxy` before reaching the MUD:

| Command | Action |
|---|---|
| `##preview [title]` | Show what would be public. Sends nothing |
| `##test <line>` | Classify one line `PRIVATE` (would be filtered) or `PUBLIC` (unclassified). Sends nothing |
| `##rehearsal <line>` | Same classification plus the blanket heuristic warning. Sends nothing |
| `##live [title]` | Start RFC 8628 pairing, print the 6-character code, and go live once approved |
| `##mask` | Toggle `map` / `none` masking |
| `##blackout` | Toggle `blackout` / `none` masking |
| `##unmask` | Clear masking (`none`) |
| `##panic` | Stop capture and ask the hub to purge. Trust only the later `PANIC confirmed` message |
| `##clip [title]` | Send a clip marker (needs `-allow-clips`). It is not saved by the proxy — save it from the viewer's published window |
| `##revoke` | Revoke your ingest token at the hub (pair again to resume); on failure type `##revoke` again to retry |
| `##status` | Show live, mask, delay, and panic state |
| `##stop` | Stop broadcasting (or cancel pending pairing) |
| `##help` | Print the command list locally |

If TinTin++ treats a bare `##...` line as its own command, send the bytes literally, for example `#send {##panic}` or `#send {##stop}`. Loading `mudcast.tin` gives short, screen-reader-friendly aliases for these: `mclive`, `mcstatus`, `mcpanic`, `mcblackout`, `mcunmask`, `mcstop`, `mcmask`, `mcclip`, `mcpreview`, `mctest`, `mcrehearsal`, `mchelp`. There is no `mcrevoke` alias — send `#send {##revoke}` literally. If a pairing code expires or pairing fails, type `##live` again; polling backs off on `slow_down`, and the hub pairing page shows a `Retry-After` countdown on rate limits.

### Privacy Notes for `mudcast proxy`

- **Client keystrokes (`stdin`) are never broadcast.**
- **RFC 857 `IAC WILL ECHO` .. `IAC WONT ECHO`** and `Password:` prompt heuristics pause output capture during password entry.
- **Private-line heuristics** drop lines matching common tell/whisper/clan patterns before anything leaves your machine. Rehearse offline first with `mudcast rehearsal -privacy-profile groupchat < lines.txt`, `mudcast proxy --rehearsal -privacy-profile clan < lines.txt`, or positional lines (`mudcast rehearsal "..."`); lines not recognized are `PUBLIC (unclassified)`, never proven public. `-privacy-profile` is `generic` (default; auto-selected by `-mud` slug — e.g. darkpawns/aardwolf/aardmud slugs map to `groupchat`, which is *not* a verified per-game channel list), `groupchat`, or `clan`, layered on the base heuristic; it over-suppresses by design. Limits: English-oriented base patterns (plus some DE/FR/ES/IT tell forms), wrapped continuations suppressed only up to 8 lines after a quoted private line, and if compression/framing is lost the proxy pauses capture and warns `capture paused: compression/framing lost; NOTHING is being broadcast`.
- **GMCP fields are allowlisted.** Only vitals numbers, `level`/`class`/`race`/`position`, and `num`/`vnum`/`name`/`zone`/`area`/`environment`/`terrain`/`exits` for rooms are sent. Other members (character names, gold, targets) are removed.

### Profile limits (both modes)

- Only the `basic` profile is offered: scrolling UTF-8 text with ANSI SGR, plus the three GMCP packages above. No panes, maps, audio, or input capture.
- GMCP with other package or field names (for example `char.maxstats`) is not shared.
- The filter is line-based and English-oriented. `##test` checks one line, so it does not show wrapped continuation lines or password-echo suppression.
- The proxy has no live delay change (restart with `-delay`) and cannot purge a stream after `##stop` or a disconnect. Use `##panic` first.
- The stream explicitly declares `capabilities.verified_mud: false` and `capabilities.privacy_mode: "heuristic"` so spectators know the capture boundary.
