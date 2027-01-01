---
title: MCSP v0.2 Protocol & .mcast Reference
description: Concise wire reference for MCSP v0.2, the single t_pub publication timeline, panic purge semantics, and the .mcast NDJSON replay format.
---

The **MUDcast Streaming Protocol (`MCSP v0.2`)**, `.mcast` replay format, `GMCP MUDcast 1`, and `/.well-known/mudcast.json` are dedicated to the public domain under **CC0-1.0**.

For the complete normative draft, see the specification in the main repository:

- [`docs/spec/MCSP-v0.2.md` (GitHub blob)](https://github.com/mudcast/mudcast/blob/main/docs/spec/MCSP-v0.2.md)
- [Raw spec (plain text, for agents)](https://raw.githubusercontent.com/mudcast/mudcast/main/docs/spec/MCSP-v0.2.md)

This page is a concise companion to the spec. Where wording differs, the spec is authoritative.

Start here if you build a bridge, a TUI, or another producer:

- Read the spec sections for your transport. The fixtures show golden request and reply shapes.
- Use the [`envelopes.json` fixture](https://github.com/mudcast/mudcast/blob/main/docs/spec/fixtures/envelopes.json) for hello, welcome, ack and batch ack examples.
- For JavaScript, follow [Build a Custom Client](/docs/guides/custom-client/).
- For Go, follow the [Native Server SDK guide](/docs/guides/native-server/). The `sdk/go` directory holds the Go SDK.
- From a repository checkout, read `skills/mudcast-integration/SKILL.md` for bridge pairing, panic and synthetic test rules. Follow the local checkout copy.

---

## Single Publication Timeline (`t_pub`)

Every live stream enforces a single authoritative publication horizon:

```text
effective_delay = max(mud_policy_min_delay, streamer_delay)
t_pub           = t_now - effective_delay
```

- Frames arriving in the delay ring `[t_pub, t_now]` remain **unpublished in memory only**.
- **No consumer surface may ever read ahead of `t_pub`:** live WebSocket fanout (`/v1/watch/{id}`), late-joiner `init` snapshots, `GET /v1/streams`, `GET /v1/muds/{slug}/badge.svg`, `.mcast` clip export, and AI decision traces all advance strictly as frames cross `t_pub`.
- Increasing delay never leaks future frames early. Decreasing delay never reorders monotonic `seq` numbers.
- A hub floor or a MUD policy floor can raise the effective delay above the streamer delay. Read the effective value in the welcome, the batch ack, or the `init` snapshot. Show that value to the broadcaster.

---

## Panic Purge & Masking

- **Panic Purge (`p`):** Immediately wipes the entire unpublished delay ring `[t_pub, t_now]` on the hub, clears `Room.Info`, and transitions the stream into `blackout` mode. If a broadcaster spots sensitive text while streaming on a 90-second delay, issuing `p` within 90 seconds prevents a single byte from reaching viewers or clips.
- **Mask Modes (`s`):**
  - `none` — Normal streaming.
  - `map` — Redacts `Room.Info` / map coordinates while terminal text continues.
  - `blackout` — Suppresses `o`, `g`, `a`, and `m` frames across live fanout, late-joiner snapshots, and `.mcast` exports without dropping the stream.

---

## Wire Transport & Ordering

- **Transports:**
  - WebSocket ingest (`GET /v1/ingest`) and viewer fanout (`GET /v1/watch/{id}`)
  - HTTPS micro-batch ingest (`POST /v1/ingest/batch`, ~250ms, enabling zero-dependency pure-Lua clients like Mudlet)
- **Handshake** — Send a hello inside a WebSocket ingest envelope. The hello carries `type: "hello"`, `protocol: "mcsp/0.2"`, and a `meta` object. Read the welcome reply before you send game output. The welcome gives `effective_delay_sec`, `max_frame_bytes`, `heartbeat_sec` and `last_seq`. Stay inside those limits. After a reconnect, continue numbering above `last_seq`. The `envelopes.json` fixture shows each shape.
- **Ordering** — Use positive, increasing sequence numbers per session and pane. Retry HTTP batches with an identical body and batch ID.
- **Panic** — Stop local capture before sending. Wait for an acknowledgement with type `ack`, code `p` and the matching sequence number. On HTTP use a dedicated batch and check the returned batch ID and accepted count.
- **Failures** — Check the structured error code, message and retryable flag. Back off before retrying a full queue.

## Frame Vocabulary

An ingest frame is a JSON object such as `{"seq":1,"dt_ms":0,"code":"o","data":"Hello"}`. The optional pane defaults to `main`.

| Code | Name | Payload / Purpose |
|---|---|---|
| `init` | Delayed Snapshot | Metadata, capabilities, `term`, `gmcp_latest`, last 150 lines of SGR-clean scrollback, recent `a` decisions, and `visibility` (all at `<= t_pub`). Treat a missing `visibility` as `public`. Show `unlisted` streams as link-only. |
| `o` | Output | UTF-8 terminal text with ANSI SGR color sequences. |
| `g` | GMCP State | Structured GMCP update (`{"pkg": "Char.Vitals", "data": {...}}`). |
| `m` | Marker | Clip or chapter bookmark (`{"label": "...", "kind": "clip"|"chapter"}`). |
| `r` | Resize | Terminal dimensions (`"80x28"`). |
| `a` | AI Decision | Optional AI agent decision trace (`{"choice": "...", "candidates": [...], "note": "..."}`). |
| `s` | Stream State | Mask & delay update (`{"mask": "none"|"map"|"blackout", "delay_sec": 90}`). |
| `p` | Panic Purge | Ingest control frame: wipes `[t_pub, t_now]` ring and enters `blackout`. |
| `x` | End of Stream | Clean termination (`{"reason": "stopped"|"disconnect"|"revoked"}`). |

---

## `.mcast` NDJSON Replay Format

`.mcast` files are plain UTF-8 Newline-Delimited JSON (NDJSON) modeled on delta-timestamped `asciicast v3` semantics:

Line 1 is a header object. It describes the stream and the terminal. Each later line is a frame row such as `[0,"o","Café square\n"]`. The row shape is `[dt_ms, code, data, pane?]`. Compare the [batch and replay fixtures](https://github.com/mudcast/mudcast/tree/main/docs/spec/fixtures).

To replay a file locally, use `parseMcast` and `McastReplayer` from `@mudcast/core`. The snippet in `docs/spec/README.md` in the repository sends nothing to a hub.

## Security and CORS

Wildcard CORS covers public reads only. It applies to `GET`, `HEAD` and `OPTIONS` requests for `/v1/streams`, `/v1/streams/{id}`, `/v1/streams/{id}/clip.mcast`, `/v1/watch/{id}` and `/packages/*`. Directory listings and saved clips stay public without wildcard CORS. Cross-site image tags can still display badges. Pairing, ingest, listing verification and clip creation get no wildcard access. Serve producer pages from the hub origin.
