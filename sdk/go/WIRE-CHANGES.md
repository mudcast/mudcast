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

## Pairing delay disclosure (additive, spec 5.2)
- `DeviceCodeRequest.DelaySec` is a client-reported request for the approval page, never an enforced minimum. Presence matters: set `DelaySecSet: true` (or use a nonzero `DelaySec`) to emit `delay_sec`; a plain `DelaySec: 0` struct literal without `DelaySecSet` still omits it, preserving the pre-existing wire shape for nonzero values. Unmarshalling records presence (including explicit `0`) in `DelaySecSet`.
- `GET /v1/device/lookup` returns `delay_sec` as the normalised requested value (`0` only for an explicit/clamped 0 request, `null` when omitted) and adds `hub_min_delay_sec` (the hub's configured floor). `@mudcast/client` now sends `delay_sec`, `privacy_mode`, `allow_clips`, and `allow_vod` from its constructor options in `pair()`, so a requested `delaySec: 5` no longer looks like `0s`. The `/pair` page labels requested values as requested and not guaranteed; enforced delay is `effective_delay_sec` at ingest.

## Pairing visibility (additive, spec 5.1-5.2)
- `DeviceCodeRequest.Visibility` (`json:"visibility,omitempty"`) is a **hint** for the approval page: `"unlisted"` pre-selects the unlisted choice, anything else public (the default). `mudcast.NormalizeVisibility` maps an absent or unknown value to public.
- `DeviceTokenResponse.Visibility` (`omitempty`) is what the hub approved: `"public"` | `"unlisted"`. Absent on an older hub means public; `PollDeviceToken` passes it through, and the in-repo proxy and Mudlet package print it on going live.
- Visibility is bound to the minted token in the hub, never sent in a hello: a producer cannot list an unlisted grant, and a resume keeps it. Consumers see `InitSnapshot.Visibility` (always emitted by the reference hub; absent on an older hub means public) and `StreamSummary.Visibility`; `GET /v1/streams` lists public streams only and `GET /v1/streams/{id}` resolves an unlisted stream by id for a share link. A clip from an unlisted stream carries `McastHeader.Visibility = "unlisted"` (absent on public clips).
- `StatusPayload` delay zero: struct users use `DelayPayload(sec)` or set `DelaySecSet: true` with `DelaySec: 0`; a raw `StatusPayload{DelaySec: 0}` without the flag still omits `delay_sec`, preserving the pre-existing field shape for nonzero values.
- Agent harness: use `AgentHarnessScriptedDemo`, `AgentHarnessAutonomous`, or `AgentHarnessHumanIntervention` for `AgentMeta.Harness`; consumers must tolerate legacy free text.
- `Err()` now also reports asynchronous hub errors. `PostBatch` rejects a mismatched `batch_id` in the ack.
- Default timeouts apply when the context has no deadline.
- Device pairing calls never follow redirects, including with a caller-supplied client.
- A batch carrying a panic needs a nonempty `batch_id` and an ack covering all frames; every failure wraps `ErrPanicUnconfirmed`.
- A lower `welcome.max_frame_bytes` is honored (panic exempt). `windows-1252` is accepted as an alias for `cp1252`.
- `Term.SourceEncoding` (`source_encoding`) is original-input encoding metadata, not a statement that frame text is in that encoding: `o` `data` on the wire is always UTF-8 JSON while `term.source_encoding` keeps its declared value (e.g. `"latin1"`). `Producer.EmitOutput` expects raw bytes in `Term.SourceEncoding` and normalizes once via `NormalizeUTF8` (empty/unrecognized encoding treated as UTF-8); callers with pre-converted UTF-8 must declare `source_encoding: "utf-8"` (or `""`) to avoid double-encoding. `NormalizeUTF8` is stateless across calls (partial UTF-8 sequences at chunk boundaries become U+FFFD unless callers carry them via `utf8.FullRune`) and replaces invalid UTF-8 with one U+FFFD per undecodable byte (Go `utf8.DecodeRune` / `encoding/json` semantics, rather than collapsing runs of invalid bytes).
