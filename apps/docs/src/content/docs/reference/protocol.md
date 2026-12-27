---
title: MCSP v0.2 Protocol & .mcast Reference
description: Concise wire reference for MCSP v0.2, the single t_pub publication timeline, panic purge semantics, and the .mcast NDJSON replay format.
---

The **MUDcast Streaming Protocol (`MCSP v0.2`)**, `.mcast` replay format, `GMCP MUDcast 1`, and `/.well-known/mudcast.json` are dedicated to the public domain under **CC0-1.0**.

For the complete normative draft, see [`docs/spec/MCSP-v0.2.md`](https://github.com/mudcast/mudcast/blob/main/docs/spec/MCSP-v0.2.md) in the main repository.

---

## Single Publication Timeline (`t_pub`)

Every live stream enforces a single authoritative publication horizon:

```text
effective_delay = max(mud_policy_min_delay, streamer_delay)
t_pub           = t_now - effective_delay
```

- Frames arriving in the delay ring `[t_pub, t_now]` remain **unpublished in memory only**.
- **No consumer surface may ever read ahead of `t_pub`:** live WebSocket fanout (`/v1/watch/{id}`), late-joiner `init` snapshots, `GET /v1/streams`, `GET /v1/muds/{slug}/badge.svg`, `.mcast` clip export, and AI decision traces all advance strictly as frames cross `t_pub`.
- Increasing delay never leaks future frames early; decreasing delay never reorders monotonic `seq` numbers.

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
- **Encoding:** UTF-8 JSON only ([RFC 8259](https://www.rfc-editor.org/rfc/rfc8259)). Legacy server encodings (Latin-1 / CP1252) are converted to UTF-8 at the producer boundary with `"source_encoding"` preserved in metadata.
- **Profiles:** Negotiated in `hello`/`welcome` (`"profiles": ["basic"]` for ANSI SGR scrolling output, or optional `"terminal"` extension).
- **Monotonic `seq` & Idempotency:** Strictly increasing `seq` per `(stream_id, pane)`. HTTPS batches carry `batch_id` + `first_seq`..`last_seq` so retried POSTs are deduplicated without dropping identical consecutive game lines.
- **Limits & Heartbeats:** 15s ping/pong, 45s producer disconnect grace (`reconnecting` state), 32 KB max frame, 64 KB/s sustained per pane, 64 KB gzipped snapshot cap.

---

## Frame Vocabulary

Every wire frame is a JSON array `[seq, dt_ms, code, payload, pane?]` (`pane` defaults to `"main"`):

| Code | Name | Payload / Purpose |
|---|---|---|
| `init` | Delayed Snapshot | Metadata, capabilities, `term`, `gmcp_published`, last 150 lines of SGR-clean scrollback, recent `a` decisions (all at `<= t_pub`). |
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

1. **Line 1:** JSON header object containing stream metadata, capabilities, `term`, and `retention`.
2. **Lines 2+:** Delta-timestamped MCSP frames (`[seq, dt_ms, code, payload]`).

Because timestamps are relative deltas (`dt_ms`), clipping, trimming, and stitching `.mcast` replays require zero timestamp rewriting.

```json
{"version":"mcsp/0.2","stream_id":"demo-1","mud":"darkpawns","term":{"cols":80,"rows":24}}
[1,0,"o","\u001b[32mYou step into the misty courtyard.\u001b[0m\r\n"]
[2,420,"g",{"pkg":"Char.Vitals","data":{"hp":120,"maxhp":120}}]
[3,1250,"m",{"label":"Boss pull","kind":"clip"}]
```

---

## Security & CORS Boundaries

- **HTML/ANSI sanitization:** Escape HTML before ANSI SGR rendering; strip OSC (including OSC 52 clipboard injection), DCS, APC, and non-SGR CSI control sequences.
- **URL validation:** Only `http:` / `https:` (and `ws:` / `wss:` for WebSockets) are accepted; `javascript:`, `data:`, and protocol-relative `//...` URLs are rejected.
- **CORS:** `Access-Control-Allow-Origin: *` is set strictly on public consumer endpoints (`/v1/streams*`, `/v1/watch/*`, `/v1/muds*`, `/v1/clips*`, `/packages/*`), never on `/v1/ingest*` or `/v1/device/*`.
