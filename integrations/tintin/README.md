# MUDcast for TinTin++

MUDcast supports TinTin++ in two modes:

1. **Native `GMCP MUDcast 1` mode** (`mudcast.tin`). Use this mode on a MUD whose server speaks `GMCP MUDcast 1`. The MUD server does privacy filtering and delay enforcement in this mode. They are only as strong as that server's implementation.
2. **`mudcast proxy` mode**. Use this mode on any MUD. It needs no server changes.

No public native-mode support is claimed here. Check with the MUD operator before you rely on native mode. Dark Pawns reference work is described as a development candidate in the native server guide.

Announcements use short single lines. They use no ASCII box art. Script and proxy messages use a `[MUDcast]` prefix.

### Which commands where

| Type this in | Commands | Use it when |
|---|---|---|
| Mudlet command bar | `mc live`, `mc confirm` | Mudlet package is installed. Works on any MUD |
| TinTin++ through local proxy | `##live` or `mclive` | `mudcast proxy` runs on your computer |
| TinTin++ direct to MUD | `dp live`, `dp start`, `dp confirm` | Script loaded before `#session`. MUD speaks `GMCP MUDcast 1` |

`mclive` is one word. The Mudlet command is two words. Mudlet uses `mc live`. The TinTin++ alias uses `mclive`.

---

## Mode 1: Native GMCP (`mudcast.tin`)

Load the script inside TinTin++. Load it before `#session`. From a downloaded file, run `#read mudcast.tin`. In a checkout, run:

```tintin
#read integrations/tintin/mudcast.tin
```

Connect to your MUD as usual. One example is `#session game your-mud.example 4000`. Use your usual TLS setup if the MUD needs it. Examples include TLS through `stunnel` or TinTin++ `#ssl`. When the server advertises Telnet option `201` (`GMCP`), the script sends `Core.Supports.Add ["MUDcast 1"]` for you. You do not need to type GMCP setup by hand.

### Commands (`dp ...`)

| Command | Action |
|---|---|
| `dp live` | Request an RFC 8628 device pairing code (`MUDcast.Pair`). Nothing streams yet. The server replies with a code and a pairing URL |
| `dp start [title]` | Preview title, delay, and clip permission. Sends nothing |
| `dp confirm` | Accept the preview and request the stream (`MUDcast.Start`) |
| `dp clips on\|off` | Let viewers save clips of your next stream (default **off**) |
| `dp mask` | Toggle `map` masking. Refused during blackout |
| `dp blackout` | Toggle full `blackout` masking (hides output and GMCP) |
| `dp unmask` | Clear masking. After a panic you must type `dp unmask confirm` |
| `dp panic` | Request a purge of unpublished delayed output and blackout |
| `dp clip [title]` | Request a 60-second clip (`MUDcast.Clip`). Saved only when the server reports a usable `MUDcast.ClipCreated` link |
| `dp stop` | Request the end of the broadcast (`MUDcast.Stop`) |
| `dp delay <seconds>` | Delay you ask for your next stream, in whole seconds (default `90`). The server may set a longer minimum |
| `dp help` | Print the command list locally |

`dp` is the TinTin++ alias name in the script. Type `dp` commands in TinTin++ input. They are not in-game commands. The script sends GMCP messages to the MUD server for you.

Load the script **before** `#session`. It must see GMCP negotiation when you connect. Without a known MUDcast GMCP connection, commands say they were not sent. `dp panic` still tries to send its request. Changing clips or delay clears a pending preview. Run `dp start` again. Then run `dp confirm`.

Titles allow only ASCII letters, digits, spaces, and `. , ! ? ' _ -`. The pairing URL comes only from the current MUD's `MUDcast.PairCode`. If it is absent or invalid, the script says so. It does not substitute another hub. Disconnecting clears pending previews and stream, pairing, masking and panic state. It also restores clips **off** and delay **90** for the next connection.

**Panic has no acknowledgement in GMCP MUDcast 1.** The script therefore never says a native-mode panic succeeded. Check the watch page. Output already published cannot be recalled, and output still in the delay buffer may publish if the request was lost.

---

## Mode 2: Universal Broadcasting (`mudcast proxy` for Any MUD)

`mudcast proxy` sits between TinTin++ (or any Telnet/MUD client) and any upstream MUD server. It relays TCP bytes. It strips passwords (`IAC WILL ECHO` / `Password:` heuristics) and private tells. It forwards public ANSI output and GMCP frames over MCSP v0.2. The GMCP packages are `Char.Vitals`, `Char.Status` and `Room.Info`.

### 1. Start `mudcast proxy`

Get the `mudcast` binary from your hub's `/downloads/` page. Verify a native binary against `SHA256SUMS`. Or install the global npm CLI tarball with Node 20+. See `apps/docs/src/content/docs/guides/setup.md` in a checkout. Players do not build it with `go run`/`go build`. Examples here use `mudcast` as the command name. Substitute your downloaded file name if you use a native binary file. `mudcast.org` has not launched. Name your own hub:

```bash
mudcast proxy \
  -hub https://your-hub.example \
  -mud examplemud.org \
  -mud-name "Example MUD" \
  -delay 30 \
  examplemud.org:4000
```

The terminal should print a `mudcast proxy listening on ...` line. Leave that terminal running while you play.

Omitting `-hub` uses loopback `http://127.0.0.1:8787` only. Remote hubs require `https://`. `-tls` below is the upstream MUD transport only. It is never the hub transport. Flags accept `-flag` or `--flag`. Add `-tls` if the upstream MUD uses Telnet-over-TLS. Add `-encoding utf-8` if the MUD sends UTF-8 instead of Latin-1.

Sharing extras is opt-in. `-char <name>` publishes a character name. `-allow-clips` lets viewers save clips. `-allow-vod` permits retention. GMCP room, vitals, and status data **is sent by default**. Add `-no-gmcp` to stop sending it. `##live` prints what will be public before you approve pairing in the browser.

### 2. Connect TinTin++ to the Local Proxy

Load `mudcast.tin` if you want the short aliases in Step 3. The script is optional in proxy mode. `#send {##...}` works without it.

```tintin
#session game 127.0.0.1 7777
```

Log in to your MUD through the proxy as usual. Nothing is broadcast until you approve pairing in Step 3.

### 3. Control Your Stream with `##` Commands

Commands starting with `##` are swallowed locally by `mudcast proxy` before reaching the MUD:

| Command | Action |
|---|---|
| `##preview [title]` | Show what would be public. Sends nothing |
| `##test <line>` | Classify one line `PRIVATE` (would be filtered) or `PUBLIC` (unclassified). Sends nothing |
| `##rehearsal <line>` | Same classification plus the blanket heuristic warning. Sends nothing |
| `##live [title]` | Start RFC 8628 pairing. The proxy prints a pairing code and approval link. The stream goes live once you approve |
| `##mask` | Toggle `map` / `none` masking |
| `##blackout` | Toggle `blackout` / `none` masking |
| `##unmask` | Clear masking (`none`) |
| `##panic` | Stop capture and ask the hub to purge. Trust only the later `PANIC confirmed` message |
| `##clip [title]` | Send a clip marker (needs `-allow-clips`). It is not saved by the proxy — save it from the viewer's published window |
| `##revoke` | Revoke your ingest token at the hub (pair again to resume). On failure the token may stay valid up to 24 hours after approval. Type `##revoke` again to retry |
| `##status` | Show live, mask, delay, and panic state |
| `##stop` | Stop broadcasting or cancel pending pairing. Does not purge sent output or revoke the token |
| `##help` | Print the command list locally |

If TinTin++ treats a bare `##...` line as its own command, send the bytes literally. Examples are `#send {##panic}` and `#send {##stop}`. Loading `mudcast.tin` gives short aliases for these commands. They are `mclive`, `mcstatus`, `mcpanic`, `mcblackout`, `mcunmask`, `mcstop`, `mcmask`, `mcclip`, `mcpreview`, `mctest`, `mcrehearsal`, and `mchelp`. Aliases are one word each. The Mudlet command is two words. Mudlet uses `mc live`. This alias uses `mclive`. There is no `mcrevoke` alias. Send `#send {##revoke}` for that one. Hub and delay are proxy startup flags. No alias sets them.

If a pairing code expires or pairing fails, type `##live` again. Polling backs off on `slow_down`. The hub pairing page shows a `Retry-After` countdown on rate limits.

### Privacy Notes for `mudcast proxy`

- **Client keystrokes (`stdin`) are never broadcast.**
- **RFC 857 `IAC WILL ECHO` .. `IAC WONT ECHO`** and `Password:` prompt heuristics pause output capture during password entry.
- **Private-line heuristics.** These drop lines matching common tell, whisper and clan patterns. Nothing matching leaves your machine. Rehearse offline first. Examples are `mudcast rehearsal -privacy-profile groupchat < lines.txt`, `mudcast proxy --rehearsal -privacy-profile clan < lines.txt`, and positional lines such as `mudcast rehearsal "..."`. Lines that are not recognized get `PUBLIC (unclassified)`. That verdict never proves a line is public.

  `-privacy-profile` takes `generic`, `groupchat`, or `clan`. Default is `generic`. The `-mud` slug can auto-select `groupchat`. Slugs `darkpawns`, `aardwolf` and `aardmud` map to `groupchat`. That map is not a verified per-game channel list. The profile adds words on the base heuristic. It over-suppresses by design. Base patterns are English oriented. Some tell forms cover German, French, Spanish and Italian. Wrapped continuations are suppressed only up to 8 lines after a quoted private line. If compression or framing is lost, the proxy pauses capture. It warns `capture paused: compression/framing lost; NOTHING is being broadcast`.
- **GMCP fields are allowlisted.** Only vitals numbers, `level`/`class`/`race`/`position`, and `num`/`vnum`/`name`/`zone`/`area`/`environment`/`terrain`/`exits` for rooms are sent. Other members (character names, gold, targets) are removed.

### Profile limits (both modes)

- Only the `basic` profile is offered: scrolling UTF-8 text with ANSI SGR, plus the three GMCP packages above. No panes, maps, audio, or input capture.
- GMCP with other package or field names (for example `char.maxstats`) is not shared.
- The filter is line-based and English-oriented. `##test` checks one line, so it does not show wrapped continuation lines or password-echo suppression.
- The proxy has no live delay change (restart with `-delay`) and cannot purge a stream after `##stop` or a disconnect. Use `##panic` first.
- The stream explicitly declares `capabilities.verified_mud: false` and `capabilities.privacy_mode: "heuristic"` so spectators know the capture boundary.
