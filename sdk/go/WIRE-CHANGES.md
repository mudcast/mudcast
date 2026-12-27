# Wire and SDK changes

Status: the wire items below are merged into `docs/spec/MCSP-v0.2.md`
(sections 6.3-6.4 are normative; "illustrative" elsewhere). This file
records Go-SDK-specific behavior and links the conformance fixtures so
"Go, Lua and JS" stays auditable. On conflict the spec wins.

Conformance evidence (all local, synthetic):

- Golden fixtures: `docs/spec/fixtures/batch.json`,
  `replay.ndjson`, `envelopes.json`, `scenarios.json`.
- JS: `node --test docs/spec/fixtures/conformance.test.mjs
  docs/spec/fixtures/standalone-consumer.test.mjs`.
- Go (hub fixture): `go test ./internal/hub -run TestCommunityFixture`
  (root module) and the SDK consumer tests in `sdk/go/consumer_test.go`.
- Go (standalone module): `examples/sdk-consumer/` (own `go.mod`).
- Lua: `node --test integrations/integrations.test.mjs` evaluates
  `integrations/mudlet/src/mudcast.lua`.

All wire fields are additive.

## Ingest WebSocket
- Hub -> producer `{"type":"ack","code":"p","seq":N}`: sent only after the unpublished ring is purged and blackout applied. `seq` echoes the panic frame.
- A panic whose seq is at or below the pane cursor is still applied (the published status then carries seq 0).
- `welcome.last_seq`: highest seq ingested for a resumed session. Omitted when 0. Producers continue above it.
- Resume is single-cursor by design in v0.2: `last_seq` is the session-wide high-water mark across panes (spec 6.3), and one session-wide producer counter satisfies per-pane ordering. `welcome.last_seq_by_pane` is reserved for a future per-pane resume; v0.2 hubs omit it and the Go SDK folds any value it receives into the session cursor.
- `welcome.protocol`: the SDK rejects a welcome whose protocol is present and differs from `mcsp/0.2`. The reference hub now rejects a present, unsupported `hello.protocol` (WS nested error and batch HTTP 400, code `unsupported_protocol`, golden in `envelopes.json`) instead of answering welcome, on both ingest transports. An absent/empty `hello.protocol` is tolerated for compatibility (all in-repo producers and the golden fixtures send `mcsp/0.2`; older/minimal producers omit it, and the client side likewise only rejects a *present* unsupported welcome protocol).
- Critical acks: the reference hub acks `p`/`s`/`x` frames after applying them and acks any deduplicated frame (`deduplicated:true`, same `code`/`seq`); accepted non-critical frames stay silent. `s` acks carry `effective_delay_sec`; acks/errors carry cumulative `dropped_frames`. The SDK read loop keeps reading past all acks, resolves `EmitPanic` only on a matching seq+code ack, and delivers other acks to `DialOptions.OnAck`. `EmitMask`/`EmitDelay` remain write-complete (they do not wait), so older panic-only hubs still work.
- Batch dropped counts: `BatchAck.dropped` is per-batch (neither accepted nor deduplicated, incl. frames held behind an overflow/rate rejection) and `BatchAck.dropped_frames` is the stream cumulative (same counter as `GET /v1/ingest/stats`). Partial-error batch responses (e.g. 429) carry these counts with `batch_id`/`accepted`/`deduplicated`/`highest_seq`/`effective_delay_sec` alongside the flat error body; pre-ingest rejections report per-batch `dropped:0`. Older consumers (Lua/JS) ignore the additive fields.
- `error.error.seq`: the frame that caused a frame error.
- The Bearer token is revalidated on every producer message, including ping. Revoked or expired: `unauthorized` error, then close.

## Batch
- A new batch containing a stale-seq panic still applies it. An already-seen `batch_id` is deduplicated as before.
- Status `delay_sec` presence is significant: omitted means "delay unchanged"; explicit `0` requests zero streamer delay (the hub still applies `max(mud_policy_min_delay, streamer_delay)`).

## Go SDK behavior
- `EmitPanic` returns nil only after the ack, else an error wrapping `ErrPanicUnconfirmed`. Against a hub without ack support it always fails.
- Tokens and device pairing require https/wss except on loopback. `AllowInsecure` opts out for dial and batch only. Credentialed dial/batch requests do not follow redirects.
- New: `PostBatchWithOptions`, `BatchOptions`, `EmitDelay` (can request 0), `LastSeq`, `DialOptions.{ResumeFromSeq,AllowInsecure,OnError}`.
- `StatusPayload` delay zero: struct users use `DelayPayload(sec)` or set `DelaySecSet: true` with `DelaySec: 0`; a raw `StatusPayload{DelaySec: 0}` without the flag still omits `delay_sec`, preserving the pre-existing field shape for nonzero values.
- Agent harness: use `AgentHarnessScriptedDemo`, `AgentHarnessAutonomous`, or `AgentHarnessHumanIntervention` for `AgentMeta.Harness`; consumers must tolerate legacy free text.
- `Err()` now also reports asynchronous hub errors. `PostBatch` rejects a mismatched `batch_id` in the ack.
- Default timeouts apply when the context has no deadline.
- Device pairing calls never follow redirects, including with a caller-supplied client.
- A batch carrying a panic needs a nonempty `batch_id` and an ack covering all frames; every failure wraps `ErrPanicUnconfirmed`.
- A lower `welcome.max_frame_bytes` is honored (panic exempt). `windows-1252` is accepted as an alias for `cp1252`.
