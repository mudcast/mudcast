# MUDcast Platform Compatibility Report (M0.4 Validation)

## 28 December 2026 · isolated production binaries

Nine simultaneous proxies carried real server greetings at five- and 30-second delays with the updated watcher on the longer run. Only stock CircleMUD also had a two-character gameplay test. See the [test conditions and limitations](VALIDATION-2026-12-28.md). These results cover neither native integrations nor public game servers.

## Earlier runs

This report records live end-to-end streaming validation of `mudcast proxy`, `mudcast-server`, and `directory.FetchMSSP` across unrelated MUD server engines and real MUD clients.

Every platform below was streamed live through `mudcast proxy --delay 2` into a local `mudcast-server`, paired via RFC 8628 (`##live` + `POST /v1/device/approve`), verified on `GET /v1/streams` and `GET /v1/watch/{id}` (WebSocket), and exported as `.mcast` clips and `card.svg` social cards.

These are undated observed runs, not re-verified for the current release candidate. They do not cover the Mudlet GUI or any npm or binary distribution.

**Evidence status:** no run dates, revision hashes, or retained artefacts are recorded in this repository, so the "Pass" rows and timings below cannot be reproduced or checked locally. Do not cite them as current verification, and do not use them for broad outreach until each row is re-run (local or self-hosted hub, synthetic production) and re-recorded with a date and revision — or removed. See [`LAUNCH.md`](LAUNCH.md).

## Server Platforms Tested

| Platform | Engine / Stack | Encoding | Live Stream (`o` frames) | Raw `0xFF` IAC Leaks | Mask / Blackout / Panic (`s`) | Clip + `card.svg` | `directory.FetchMSSP` |
| --- | --- | --- | --- | --- | --- | --- | --- |
| **Evennia 6.1.0** (local) | Python / Twisted / Django | UTF-8 | Pass (43 frames) | 0 | Pass (`map`, `blackout`, `none`) | Pass (`.mcast` + SVG) | Pass (69 fields, 1 ms) |
| **Aardwolf MUD** (`aardmud.org:4000`) | Classic ROM / C | Latin-1 | Pass (6 frames) | 0 | Pass (`map`, `blackout`, `none`) | Pass (`.mcast` + SVG) | N/A (MSSP not advertised) |
| **Discworld MUD** (`discworld.starturtle.net:4242`) | FluffOS / LPMud | Latin-1 | Pass (29 frames) | 0 | Pass (`map`, `blackout`, `none`) | Pass (`.mcast` + SVG) | Pass (29 fields, 304 ms) |
| **Procedural Realms** (`proceduralrealms.com:3000`) | Node.js (custom) | UTF-8 | Pass (3 frames) | 0 | Pass (`map`, `blackout`, `none`) | Pass (`.mcast` + SVG) | Pass (38 fields, 74 ms) |
| **Alter Aeon** (`alteraeon.com:3000`) | Custom C | Latin-1 | Pass (6 frames) | 0 | Idle disconnect on login screen | Pass (`.mcast` + SVG) | Pass (58 fields, 200 ms) |
| **Echo/GMCP Harness** (local RFC 857) | Telnet ECHO + GMCP | Latin-1 | Pass + 2 GMCP frames | 0 | `IAC WILL ECHO` suppressed secret | Pass (0 secret leaks) | N/A |

## Clients Tested

| Client | Target MUD | Notes |
| --- | --- | --- |
| **TinTin++ (`tt++ -G -s`)** | Evennia 6.1.0 | Verified real screen-reader-mode TinTin++ session over PTY through `mudcast proxy` with `##live`, login, `look`, `say`, `##stop`, and `.mcast` export. Zero MCCP2 compression errors and zero password leaks. |
| **Scripted TCP/Telnet Client** | Evennia, Aardwolf, Discworld, Procedural Realms, Alter Aeon | Verified pairing, delay timeline, WebSocket fanout, `##mask`, `##blackout`, `##unmask`, `##panic`, `##clip`, `POST /v1/streams/{id}/clips`, and `GET /v1/clips/{id}/card.svg`. |

## Real-World Bugs Discovered & Fixed

1. **MCCP1/2/3 Compression Breakage (`cmd/mudcast/proxy.go`, `cmd/mudcast/telnet_filter.go`)**
   - **Discovery:** Connecting real **TinTin++** to **Evennia 6.1.0** through `mudcast proxy` caused Evennia and TinTin++ to negotiate MCCP2 (`IAC WILL 86` / `IAC DO 86` / `IAC SB 86 IAC SE`). Once zlib compression started, `mudcast proxy` could no longer inspect Telnet/ECHO/GMCP frames, and injecting plaintext `[mudcast]` status lines into the compressed stream caused TinTin++ to abort decompression with `#COMPRESSION ERROR, DISABLING MCCP2, RETVAL -3`.
   - **Fix:** `clientLineFilter` now declines MCCP1 (85), MCCP2 (86), and MCCP3 (87) negotiations (`IAC DO 85/86/87` -> `IAC DONT`, `IAC WILL 87` -> `IAC WONT`) before forwarding to the upstream MUD, keeping the stream uncompressed for transparent filtering and local `[mudcast]` messages.
   - **Regression test:** `TestClientLineFilterDeclinesMCCP` in `cmd/mudcast/proxy_test.go`.

2. **Client-Initiated MSSP Discovery (`internal/directory/mssp.go`)**
   - **Discovery:** **Discworld MUD** (FluffOS) and **Procedural Realms** (Node.js) do not advertise `IAC WILL MSSP` on connect; they only send MSSP in response to a client-initiated `IAC DO MSSP`. Previously, `directory.FetchMSSP` waited for `IAC WILL MSSP` and timed out after 5 s on both servers.
   - **Fix:** `FetchMSSP` now sends `IAC DO MSSP` proactively immediately after connecting (with `sentDoMSSP = true` to avoid duplicate negotiation when servers also send `IAC WILL MSSP`, such as Evennia and Alter Aeon). All four MSSP-supporting servers now complete in 1–304 ms.
   - **Regression test:** `TestFetchMSSP_ProactiveClientDO` in `internal/directory/directory_test.go`.
