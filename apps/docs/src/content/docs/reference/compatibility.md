---
title: Engine & Client Compatibility Matrix
description: Dated 28 December 2026 greeting tests and earlier undated runs. Read the evidence limits on this page before you cite a row.
---

## 28 December 2026 · isolated production binaries

Nine simultaneous proxies carried real server greetings at five- and 30-second delays. The longer run used the updated watcher. Only stock CircleMUD also had a two-character gameplay test. See the [test conditions and limitations](https://github.com/mudcast/mudcast/blob/main/docs/VALIDATION-2026-12-28.md). These results cover greeting output for the other engines. They cover neither native integrations nor public game servers.

## Earlier runs

Recorded test runs against MUD server engines and clients. The runs are undated and are not a re-validation of this release candidate. Mudlet GUI and native Dark Pawns runs are not recorded here.

:::note[How to read this matrix]
Each row records an observed validation run with the named engine or client and the checks listed. It is a compatibility snapshot. It gives you no support guarantee. Rows describe what was tested. They do not show ongoing uptime. They do not show endorsement by the listed MUDs. Untested engines and clients are simply absent.

These earlier runs carry no run dates. The repository records no revision hashes or retained artefacts for them. You cannot reproduce the Pass rows or the timings from this page alone. Please do not cite them as current verification. Before broad adoption, re-run against your target engine. Then [report your results](https://github.com/mudcast/mudcast/issues) with the client version and date so rows can carry dates.
:::

In those earlier runs, every server below was streamed live through `mudcast proxy --delay 2` into `mudcast-server`. Each run paired via RFC 8628 (`##live` + `POST /v1/device/approve`). The test then verified `GET /v1/streams` and WebSocket `GET /v1/watch/{id}`. It also exported `.mcast` clips and `card.svg` social cards.

## Server engines in the earlier runs

| Platform | Engine / Stack | Encoding | Live Stream (`o` frames) | Raw `0xFF` IAC Leaks | Mask / Blackout / Panic | Clip + `card.svg` | Telnet MSSP (`FetchMSSP`) |
|---|---|---|---|---|---|---|---|
| **Evennia 6.1.0** (local) | Python / Twisted / Django | UTF-8 | Pass (43 frames) | 0 | Pass (`map`, `blackout`, `none`) | Pass (`.mcast` + SVG) | Pass (69 fields, 1 ms) |
| **Aardwolf MUD** (`aardmud.org:4000`) | Classic ROM / C | Latin-1 | Pass (6 frames) | 0 | Pass (`map`, `blackout`, `none`) | Pass (`.mcast` + SVG) | N/A (MSSP not advertised) |
| **Discworld MUD** (`discworld.starturtle.net:4242`) | FluffOS / LPMud | Latin-1 | Pass (29 frames) | 0 | Pass (`map`, `blackout`, `none`) | Pass (`.mcast` + SVG) | Pass (29 fields, 304 ms) |
| **Procedural Realms** (`proceduralrealms.com:3000`) | Node.js (custom) | UTF-8 | Pass (3 frames) | 0 | Pass (`map`, `blackout`, `none`) | Pass (`.mcast` + SVG) | Pass (38 fields, 74 ms) |
| **Alter Aeon** (`alteraeon.com:3000`) | Custom C | Latin-1 | Pass (6 frames) | 0 | Idle disconnect on login screen | Pass (`.mcast` + SVG) | Pass (58 fields, 200 ms) |
| **Echo / GMCP Harness** (local RFC 857) | Telnet ECHO + GMCP | Latin-1 | Pass + 2 GMCP frames | 0 | `IAC WILL ECHO` suppressed secret | Pass (0 secret leaks) | N/A |

## Clients in the earlier runs

| Client | Target MUD | Validation Summary |
|---|---|---|
| **TinTin++ (`tt++ -G -s`)** | Evennia 6.1.0 | Real screen-reader-mode TinTin++ session over PTY through `mudcast proxy` with `##live`, login, `look`, `say`, `##stop`, and `.mcast` export. Zero MCCP2 compression errors and zero password leaks. |
| **Scripted TCP/Telnet Client** | Evennia, Aardwolf, Discworld, Procedural Realms, Alter Aeon | End-to-end pairing, single `t_pub` delay ring, WebSocket fanout, `##mask`, `##blackout`, `##unmask`, `##panic`, `##clip`, and `card.svg`. |

## Two interoperability fixes from those runs

Testing against live, unrelated engines found two Telnet issues. Both fixes ship in the code named in each item:

1. **MCCP1/2/3 Compression Declination (`cmd/mudcast`):** When connecting TinTin++ to Evennia through `mudcast proxy`, MCCP2 zlib compression prevented transparent frame inspection and caused `#COMPRESSION ERROR, DISABLING MCCP2, RETVAL -3` when local `[mudcast]` status lines were injected. `mudcast proxy` now declines MCCP1 (85), MCCP2 (86), and MCCP3 (87) cleanly before forwarding to the upstream MUD.
2. **Proactive Client-Initiated MSSP (`internal/directory`):** Discworld (FluffOS) and Procedural Realms (Node.js) wait for a client-initiated `IAC DO MSSP` rather than advertising `IAC WILL MSSP` on connect. `directory.FetchMSSP` now sends `IAC DO MSSP` immediately on connect, completing all four MSSP-supporting servers in 1–304 ms.

Run your own local test with synthetic text before you rely on any row here. Bridge authors can record a fresh run with the compatibility kit at `tests/compatibility/` in the repository. Keep pairing codes and transcripts out of the record.
