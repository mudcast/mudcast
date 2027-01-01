# MCSP v0.2 wire and Go SDK reference

Read this when implementing transport, pairing, handshake/resume, batch retry, attestation, or GMCP `MUDcast 1`. Source of truth: `docs/spec/MCSP-v0.2.md` (normative 6.3–6.4 and golden fixtures), `sdk/go/`, and `internal/hub/http.go`. Protocol status is release-candidate `mcsp/0.2`; fields are additive and clients must ignore unknown optional frame codes and tolerate additive fields.

Contents: endpoints · metadata · WS ingest · batch ingest · pairing · Go SDK map · attestation · GMCP MUDcast 1 · viewer verification.

## Endpoints and URL rules

Derive endpoints from the configured hub base URL; preserve any path prefix and never accept embedded credentials, query strings, or fragments in a hub base URL.

| Purpose | Method & path | Auth / origin behavior (reference hub) |
|---|---|---|
| Pairing start | `POST /v1/device/code` | Browser-style non-Origin or same-origin clients; rate-limited; no wildcard CORS. JSON `DeviceCodeRequest` -> `DeviceCodeResponse`. |
| Pairing poll | `POST /v1/device/token` | Same-origin-or-empty Origin. HTTP 200 token or HTTP 400 `{error: ...}`. Rate-limited; slow-down response has HTTP 400 `error:"slow_down"`, `Retry-After`, and `retry_after_sec`. |
| Pairing browser approval | `/pair` UI, `POST /v1/device/approve` | Strict same-origin and hub login when auth is enabled. Do not automate approval or bypass Origin checks. |
| Token revocation | `POST /v1/device/revoke` | Bearer token in `Authorization` header plus hub's own `Origin` header. SDK sets both. Revokes token, stops bound stream, disconnects producer. |
| WS ingest | `GET /v1/ingest` (Upgrade; `wss`/`ws`) | Bearer header when paired. Same-origin-or-empty Origin. First message must be `hello`. |
| HTTP batch ingest | `POST /v1/ingest/batch` | Optional Bearer header (depends on hub auth policy). Body `BatchRequest`. |
| Dropped-frame counter | `GET /v1/ingest/stats` | Token-bound Bearer; returns `{stream_id, dropped_frames}`; no stream ID parameter. |
| Public directory | `GET /v1/streams` | Public consumer read, wildcard CORS, published state only. Never use as a substitute for pairing or proof of privacy. |
| WS watch | `GET /v1/watch/{stream_id}` | Public viewer socket. Send JSON `{"type":"ping"}` periodically (every 20s works against reference 60s read timeout; WebSocket protocol control pings do not reset that timer). |
| Export clip | `GET /v1/streams/{id}/clip.mcast` | Requires `retention.allow_clips:true`, public window, and published frames. `.mcast` NDJSON v3. |

URL conversions and validation:

- Convert `http` base -> `ws` and `https` base -> `wss` for `/v1/ingest`, keeping `strings.TrimRight(u.Path, "/") + "/v1/ingest"`. Do not naively strip a non-root base path.
- SDK `requireSecureURL` allows `https`/`wss` anywhere and `http`/`ws` only when hostname is case-insensitive `localhost` or a parsed IP with `IsLoopback()` (e.g. `127.0.0.1`, `::1`). It does not treat `127.0.0.1.evil.example` as loopback.
- Pairing, batch ingest with a token, and WS ingest with a token disable redirects in the SDK so secrets cannot be replayed to another origin. Keep that behavior in custom HTTP code (`CheckRedirect` returning `http.ErrUseLastResponse`).
- Validate `verification_uri`, `verification_uri_complete`, and `watch_url` with `net/url.Parse` (or `new URL` in JS): require `http:`/`https:`, non-empty host, no userinfo. `verification_uri` should be `https` except loopback `http`. Resolve relative `welcome.watch_url` against the hub base (reference proxy appends path starting `/` to base); never display/open `javascript:` or `data:` URLs.
- Bind a session's hub URL at pairing start (`sessionHub`). Later configuration edits must not cause an old Bearer token to be sent to a new hub.

## Handshake and StreamMeta

WS first message:

```json
{"type":"hello","hello":{"type":"hello","protocol":"mcsp/0.2","meta":{...}}}
```

`DialWSWithOptions` fills defaults only for missing `StreamID` (error if absent), `SessionID` (generated timestamp string), `StartedAt` (now UTC), `Term.Cols`/`Rows` (80x28), `Profiles` (`["basic"]`), `PrivacyMode` (`none`), and `BroadcasterType` (`human`). Do not rely on SDK defaults for privacy, retention, or delay—set them explicitly.

Metadata fields to set deliberately (`mudcast.StreamMeta`):

- `StreamID`: for paired tokens use `DeviceTokenResponse.StreamID` when present. Reference pairing binds the grant to `(broadcaster, streamID, mud, character)` and hub admission overwrites those meta fields from the token grant, so send matching values and use the returned welcome stream ID.
- `SessionID`: stable random ID for one logical session, reused on reconnect/resume; fresh for a new broadcast session.
- `MUD`: for an unattested bridge, an honest slug/domain/host identifier (used by hub client-stream policy matching). For attested native sessions, must match the well-known `slug` (reference hub also requires `hello.Meta.MUD` to equal the attested slug). `MUDName` is human-readable display text.
- `BroadcasterType`: `"human"` or `"ai"` (never infer from game name). `Character` omitted/empty unless explicitly shared. `Agent` only for AI streams; `Harness` prefer `scripted-demo`, `autonomous`, or `human-intervention` constants (consumers tolerate free text). `Agent.Goal` must never contain private prompts, secrets, or unpublished room knowledge.
- `Capabilities`:
  - `Profiles: []string{mudcast.ProfileBasic}` unless full VT support is genuinely implemented.
  - `PrivacyMode`: `structural`, `heuristic`, or `none`. Hub normalizes unknown values to `none` (`privacyRank` returns 0), so validate locally with an exact match — a typo must fail, not silently publish the weakest label — and a Telnet bridge or any generic bridge whose classes come from a caller-supplied classifier must reject `structural` locally rather than trust the caller (the Glassharbor example does both in `normalizeOptions`).
  - `VerifiedMUD: false` in producer code. Hub sets it true only from successful session attestation verification (or hub's dev-only flag); device pairing forcibly displays `VerifiedMUD:false`.
  - `DelayEnforced: false` from producer. Hub computes it from effective minimum floors; read the resulting `effective_delay_sec` / published state for reporting.
- `Retention`: `{AllowClips: false, AllowVOD: false}` by default. Both are separate consents. Hub exports and keeps VOD windows within configured clip limits and `allow_vod`; never treat clip consent as VOD consent.
- `Term`: `{Cols, Rows, SourceEncoding}` with `SourceEncoding` one of `utf-8`, `latin1`/`iso-8859-1`, `cp1252`/`windows-1252`. `EmitOutput` normalizes its `raw` argument once using `SourceEncoding` via `NormalizeUTF8`. Passing raw Latin-1 bytes with `SourceEncoding:"utf-8"` produces replacement characters; conversely, passing pre-converted UTF-8 with `SourceEncoding:"latin1"`/`"cp1252"` decodes the UTF-8 bytes again (verified: `"é"` becomes `"Ã©"`). Pass raw source bytes with their real `SourceEncoding` (and classify a `NormalizeUTF8` copy), or pre-convert with `SourceEncoding:"utf-8"`.
- `DelaySec`: requested streamer delay in seconds (`0..86400`; negative rejected by hub). Effective delay includes hub `-min-delay` (production startup requires at least 30s hub floor), well-known/listing policy floor, attested `MinDelaySec`, and requested delay. Reference hub sets `DelayEnforced` when a floor > 0 applies.
- `StartedAt`: ignored for publication timing by reference hub (hub clock sets start).

`welcome` (`WelcomeMessage`) carries `protocol`, `stream_id`, `session_id`, `effective_delay_sec`, optional `watch_url`, `max_frame_bytes`, `heartbeat_sec`, `accepted_profiles`, `last_seq`, and reserved `last_seq_by_pane`. SDK rejects a present `welcome.protocol` other than `mcsp/0.2`. Reference hub rejects unsupported `hello.protocol` with `unsupported_protocol`. A `welcome` means ingest session accepted, not that gameplay is already visible on viewers.

## WebSocket ingest ordering, acks, errors, backpressure

Envelopes: `{"type":"frame","frame":Frame}` for frames and `{"type":"ping"}` / `{"type":"pong"}` for JSON heartbeat. SDK starts its own heartbeat loop using `welcome.HeartbeatSec` (default 15s) and sends `ping`. Reference hub uses a 60s WebSocket JSON read timeout on ingest as well as watch. Send bearer tokens in `Authorization: Bearer ...` only, never in URL query strings.

`Frame` fields: `seq` (uint64), `dt_ms` (int64, `0 <= dt_ms <= 86400000`), `code`, optional `pane` (empty defaults `"main"`), `data` (JSON value matching code, not a double-encoded string for objects).

Frame codes and `data` shapes:

| Code | Constant | `data` payload | Hub ack behavior |
|---|---|---|---|
| `o` | `CodeOutput` | UTF-8 string with safe-to-preserve ANSI SGR (normalize to valid UTF-8 at boundary) | Accepted normal frames are not acked; deduplicated seq gets `deduplicated:true` ack |
| `g` | `CodeGMCP` | `{"pkg":"Char.Vitals","data":{...}}` via `GMCPPayload` | Not acked unless deduplicated |
| `m` | `CodeMarker` | `{"label":"...","kind":"clip"|"chapter"}` (`MarkerPayload`) | Not acked unless deduplicated; suppressed under blackout and needs clip consent for saving |
| `r` | `CodeResize` | `"80x28"` string | Exempt from byte rate/cap in reference hub; no normal ack |
| `a` | `CodeAgentTrace` | `{"step":1,"choice":"..."}` (`AgentTracePayload`) | Optional; never contains private prompts, secrets, other players' text, or unpublished map knowledge; suppressed entirely under `map` and `blackout` |
| `s` | `CodeStatus` | `{"mask":"...","delay_sec":N,"state":"..."}` (`StatusPayload`) | Reference hub acks after applying at ingest; ack may include `effective_delay_sec` and `dropped_frames` |
| `p` | `CodePanic` | `{"reason":"user_panic"}` (`PanicPayload`, optional string) | Hub purges unpublished ring and applies blackout, emits immediate viewer `s` status with `seq:0`, then sends `ack` with code `"p"` and original seq |
| `x` | `CodeExit` | `{"reason":"stopped"|"disconnect"|"revoked"}` (`ExitPayload`) | Reference hub acks `x` and marks ingest ended on timeline; SDK `Close` does not wait to read that ack |

Sequence and ack rules:

- `seq` strictly increases per `(stream_id, pane)`. A session-wide counter across panes is valid and simpler. Sequence gaps are allowed by protocol; `seq:0` is reserved for unnumbered hub status—producers should emit positive seqs.
- `EmitPanic` registers a waiter by seq and code. Only `type:"ack"`, `code:"p"`, and matching `seq` resolve it. An `s` or `x` ack with the same seq cannot confirm panic. SDK read loop keeps reading past every ack. Older hubs without panic acks leave `EmitPanic` failing/unconfirmed; that is safer than guessing.
- `EmitPanic` blocks until ack, socket close, or context deadline — a dropped ack is a full-timeout wait, not an instant failure. `EmitPanic` calls `withDefaultTimeout(ctx, DefaultPanicAckTimeout)` (`10s` in `sdk/go/transport.go`), which applies `10s` **only when `ctx` has no deadline**. Passing `context.Background()` waits ~10s on a dropped ack; passing a long-lived session `ctx` with a 30-minute deadline can block **up to 30 minutes**. Bound each attempt explicitly (`panicCtx, cancel := context.WithTimeout(parentCtx, ackTimeout)`), set the local capture gate closed + `blackout` + `panicState = pending` **before** calling `EmitPanic`, and keep `Status()` cheap/nonblocking so other goroutines can show `PENDING / NOT CONFIRMED` and capture OFF during the wait. Failures are wrapped with two `%w` verbs (`fmt.Errorf("%w: %w", ErrPanicUnconfirmed, err)`), so both `errors.Is(err, mudcast.ErrPanicUnconfirmed)` and `errors.Is(err, context.DeadlineExceeded)` (on timeout) match.
- `EmitMask` and `EmitDelay` are write-complete: they return after `wsjson.Write`. Observe confirmations through `DialOptions.OnAck` (or asynchronous errors through `OnError`). Both callbacks execute on the SDK read goroutine and must not block or call `Emit*`/`EmitPanic`. Use buffered channels or nonblocking state updates. Match `s` acks to the specific control you are confirming by `AckMessage.Seq`: `EmitDelay` does not return its seq, so on a strictly serialized single-worker bridge `Producer.LastSeq()` immediately after `EmitDelay` returns the seq just assigned (`p.seq++` under `writeSem`); do not clear a pending delay confirmation on an unrelated mask `s` ack.
- SDK quirk, verified against hub source: `AckMessage.EffectiveDelaySec` has `json:"effective_delay_sec,omitempty"` (`sdk/go/protocol.go`), and the reference hub builds `mudcast.AckMessage` and assigns `ack.EffectiveDelaySec = effectiveDelay` on `s` acks before marshaling (`internal/hub/http.go` and `http.go` `writeWSJSON`). Therefore a true effective delay of `0` is **omitted from the wire JSON of an `s` ack itself** (and decodes to Go `0` when absent on third-party hubs too). Consequences:
  - Raw WS JSON presence parsing on an `s` ack does **not** recover `0` from the reference hub — the key is absent on the wire. (An earlier draft of this note suggested raw presence parsing; source check disproves it for reference-hub `s` acks.)
  - A third-party hub may omit `effective_delay_sec` on `s` acks for non-zero values too, so `OnAck` cannot treat `EffectiveDelaySec == 0` as proof of an applied `0` without knowing hub ack semantics. Never overwrite a known non-zero effective delay with `0` from a generic `OnAck` callback. Under `hub` policy floors (`effective_delay = max(floors, requested)`), a requested `0` only produces effective `0` when every floor is also `0`.
  - Non-omitempty wire surfaces for exact `0` `effective_delay_sec` (verified tags): initial `welcome` (`WelcomeMessage.EffectiveDelay`, `json:"effective_delay_sec"` — handshake value only, so request `0` at initial `hello.meta.delay_sec` if initial `0` must be confirmed here), HTTP 200 `BatchAck.EffectiveDelay` (`json:"effective_delay_sec"` on normal batch acks — but note HTTP 429 partial `batchErrorBody` in `internal/hub/http.go` uses `omitempty`), and published consumer surfaces `InitSnapshot.EffectiveDelay` (`init` viewer snapshot) and `StreamSummary.EffectiveDelay` (`GET /v1/streams`, published at `<= t_pub`). With single-pane hubs that set `EffectiveDelaySec` on every `s` ack like the reference hub, an `s` ack for your exact delay seq with `EffectiveDelaySec == 0` on wire implies applied `0`.
- `StatusPayload` uses custom `MarshalJSON`: omitted `delay_sec` means unchanged; explicit `"delay_sec":0` means request zero streamer delay. Always call `mudcast.DelayPayload(0)` or `StatusPayload{DelaySec:0, DelaySecSet:true}` for zero. A plain literal `StatusPayload{DelaySec:0}` omits the field. `EmitDelay(ctx, 0)` handles this for you.
- Payload size: `Producer` checks `len(json.Marshal(payload))` against `min(MaxFrameBytes=32768, welcome.MaxFrameBytes if smaller)`. JSON escaping expands control characters and quotes, so leave headroom when pre-splitting strings. Panic is exempt from size negotiation so privacy controls are not withheld.
- Error envelope: `{"type":"error","error":{"type":"error","code":"...","message":"...","retryable":true|false,"seq":7,"dropped_frames":N}}`. `seq` identifies offending producer frame when known. Reference retryable ingest errors include capacity/pending overflow and pane rate limit where rejected seq was not consumed. Non-retryable errors (bad frame, invalid mask/delay, stale session, unauthorized) must not be blindly retried in a loop. `Producer.Err()` returns latest `hubErr` before `readErr` and `Producer.Done()` closes when connection reader exits.
- Heartbeat: SDK handles producer ping automatically. Token revocation/expiry is revalidated by reference hub on every producer message including `ping` and sends `unauthorized` then closes.

### Resume

For a transient WS disconnect (`Done()` closed):

1. Turn off or pause local capture immediately and tell user status is reconnecting. Do not emit a fresh `x` on an already-dead producer. Calling `Producer.Close` sends an `x` frame when the socket still accepts writes; avoid calling it merely as cleanup before a resume unless intentionally ending the session.
2. Dial with the same `StreamID`, fresh or same existing `SessionID` (use same `SessionID`), `DialOptions.ResumeFromSeq` set to prior `Producer.LastSeq()`, and a fresh attestation if signing attested sessions (`IssuedAt` clock-skew window is 5 minutes).
3. SDK sets next seq above `max(welcome.LastSeq, opts.ResumeFromSeq)` (and folds `LastSeqByPane` max if a hub sends it). Reference hub treats `ResumeFromSeq > 0` or matching active `SessionID` as resume and requires identity consistency (`MUD`, `Broadcaster`, `BroadcasterType`, `Character`).
4. Resume can only keep or tighten retention/privacy (`allow_clips`/`allow_vod` ANDed; `privacy_mode` label set via `weakerPrivacy` to the lower `privacyRank` (only weakens the *label* on downgrade — hub never upgrades a weaker label on resume; your local filter is unaffected); `verified_mud` ANDed). It raises or holds delay (never lowers on hello; lowering needs explicit `s`), and requeues a live status transition if needed. Wider consent or changed character requires a new broadcast session (`SessionID`).
5. Drop gameplay produced while disconnected and report the gap rather than replaying old buffer text with misleading timing. A viewer reconnect receives a fresh delayed `init` snapshot, not missed per-frame replay.

## HTTP micro-batch ingest

Use for clients that cannot easily hold a WS (e.g. pure-Lua HTTP POST) or non-Go bridges. Go SDK provides `PostBatch(ctx, client, endpoint, BatchRequest)` and `PostBatchWithOptions(..., BatchOptions)` against `<hub>/v1/ingest/batch`.

`BatchRequest` fields: `batch_id` (nonempty, unique per new logical batch), `stream_id`, `session_id`, optional `hello` (same `HelloMessage` struct with `type:"hello"`, `protocol:"mcsp/0.2"`, `meta`), and `frames` (same frame objects, with `seq`/`dt_ms`).

`BatchAck` fields on HTTP 200: `batch_id`, `accepted`, `deduplicated`, `highest_seq`, `effective_delay_sec`, and additive `dropped` (frames in this batch neither accepted nor deduplicated, including held behind an earlier refusal) and `dropped_frames` (stream cumulative refusals). Suppressed-under-mask frames count as accepted.

Rules that prevent reorder, duplicate output, or false confirmation:

- Keep at most one ordinary batch in flight per session so controls do not overtake older data.
- Retry an uncertain ordinary batch by resending the **identical JSON body and same nonempty `batch_id`**. Hub deduplicates by `batch_id`. Always verify returned `ack.batch_id == req.batch_id` (SDK checks this). Do not change seq numbers or remove already-accepted frames between retries.
- First batch should carry `hello`; track acceptance before omitting it. If an opening batch is retried after timeout, retry identically so derived session IDs and idempotency still match. Keep top-level `stream_id`/`session_id` consistent with `hello.meta`.
- Partial HTTP 429 can carry a body combining flat `type`, `code`, `message`, `retryable`, `dropped_frames` with `batch_id`, `accepted`, `deduplicated`, `dropped`, `highest_seq`, `effective_delay_sec`. **SDK limitation:** `PostBatchWithOptions` returns an error for any non-200 status without decoding partial ack counts. If your bridge needs to account for partial accepts on 429, write the HTTP POST yourself (no redirects, bounded response body, same TLS checks), parse both flat error and batch fields, and follow `Retry-After`/`retry_after_sec`. Never assume all frames failed just because HTTP status is 429.
- Track `dropped` and `dropped_frames`; repeated refusals after bounded retries should fail closed into local blackout and alert the user rather than skipping a failed mask/privacy control and sending later text.
- Panic batch: use a **separate** batch containing the panic frame (plus opening `hello` only if session has never been established). Use a nonempty `batch_id` and a positive higher seq. `PostBatchWithOptions` treats nil return as confirmation only when `ack.batch_id == req.batch_id` (verified inside) and `accepted + deduplicated >= len(req.frames)`; otherwise it returns an error wrapping `ErrPanicUnconfirmed`. For repeated timed-out explicit panic attempts, a fresh panic frame with next seq and fresh `batch_id` avoids an older queued batch or reused seq confusing confirmation (and matches the reference Lua bridge's retry strategy). Retrying the exact same lost-response panic batch with the same ID is also idempotent.
- While panic is unresolved, post **no other non-panic batches**. If panic advances the pane cursor, a delayed older batch would otherwise be deduplicated/rejected. Local capture stays closed until panic is confirmed.
- After HTTP batch `x`, do not claim purge or token revocation. Because HTTP is stateless per request, a token that remains valid can still post a dedicated panic batch to purge unpublished content from the just-stopped session until it publishes or expires; bind retry to the same `stream_id`/`session_id` and hub that received the session.

## RFC 8628 pairing and token lifecycle (SDK details)

`RequestDeviceCode(ctx, client, hubBaseURL, DeviceCodeRequest)`:

- Validates hub URL TLS rule and disables redirects (also clones a caller-supplied client, leaving it unmutated). Default HTTP timeout is 30s when context has no deadline.
- Non-200 response returns an error with status code and up to 160 chars of body snippet. A 429 code-request response therefore surfaces as an error; the SDK does not expose its `Retry-After` header. Tell the user pairing failed/rate-limited and allow an explicit retry after backoff (or use custom HTTP to parse `Retry-After`/`retry_after_sec`).
- Reference `DeviceCodeResponse` contains `device_code` (secret bearer-like polling credential; keep in memory and never show/transmit over Telnet), `user_code` (formatted like `ABC-234`), `verification_uri` (e.g. `<hub>/pair`), optional `verification_uri_complete` (contains `?code=...`; treat as safe-to-open public approval link but still validate http/https), `expires_in` (reference 300s), `interval` (reference 2s).

`PollDeviceToken(ctx, client, hubBaseURL, deviceCode)`:

- HTTP 200 decodes `DeviceTokenResponse` (`access_token`, `token_type`, `broadcaster`, `stream_id`, `expires_in`).
- HTTP 400 with JSON `"error"` returns a decoded struct with **nil Go error**; always switch on `tok.Error` and verify non-empty `AccessToken` on `""`. Do not treat `err == nil` alone as pairing success.
- Handles `authorization_pending` (continue at current interval), `slow_down` (increase interval; reference examples add 1–5s; RFC recommends backing off, and SDK does not surface `Retry-After`/`retry_after_sec` so +5s is conservative), and terminal `expired_token` / `access_denied` / `invalid_grant` (stop polling and require fresh Go Live confirmation/pairing). Other HTTP statuses return Go errors.
- Hub codes and tokens are held **in memory** by reference hub and are lost on hub restart. Reference access tokens expire in 24 hours and are bound to broadcaster, stream, MUD, and character. Never write them to project files, world-readable config, Telnet logs, or `.mcast` metadata.

`RevokeDeviceToken(ctx, client, hubBaseURL, accessToken)` posts to `/v1/device/revoke` with `Authorization: Bearer`, `Origin: <hub scheme://host>`, no redirect, and requires 2xx. On failure the token may still be valid.

## Attestation (native server only)

Do not attach attestation in ordinary client/bridge integrations. For a MUD server:

1. Publish `https://<domain>/.well-known/mudcast.json` with `"spec":"mudcast-wellknown/1"`, `"slug"` (e.g. `"glassharbor"`), `policy.min_delay_sec`, explicit `policy.allow_client_streams`, and `signing_keys:[{"kid":"...","alg":"Ed25519","pub":"<base64url-raw-pubkey>"}]`. Set `allow_client_streams` explicitly rather than relying on omission defaults.
2. Keep private key in server environment/secret manager. `mudcast.ParseSigningKey` accepts 32-byte seed or 64-byte Ed25519 private key in base64url/base64. `mudcast.GenerateSigningKey` and `mudcast.SignAttestation` are SDK helpers.
3. Construct `SessionAttestation{Domain: "<canonical domain>", MUD: "<well-known slug>", Character: optional, BroadcasterType: "human"|"ai", MinDelaySec: optionalFloor, IssuedAt: time.Now().UTC(), KeyID: kid}` and call `SignAttestation` immediately before each dial (including resume). `Domain` is where hub fetches well-known; `MUD` is the document's slug (`internal/attest.VerifyAttestation` rejects slug mismatch, reference hub also checks `meta.MUD` against slug and character consistency). Default allowed clock skew is 5 minutes; keep server clock synced.
4. Pass via `DialOptions.Attestation` (or `BatchOptions.Attestation` with `req.Hello` non-nil). Hub verifies signature, domain well-known over HTTPS, slug/domain binding, timestamp, policy floors, and stop lists, then sets `verified_mud:true`. Self-asserted `verified_mud:true` is cleared by normal hubs. Domain ownership also does not prove structural privacy: classify output honestly.

## GMCP `MUDcast 1` (Telnet option 201) control surface

Use only when a MUD server implements it; it is an optional client↔server control protocol, separate from producer→hub MCSP transport. Telnet framing is `IAC SB 201 <utf8 JSON-ish package message> IAC SE`; handle IAC escaping and GMCP negotiation properly, and never trust a GMCP message from an untrusted non-game peer.

Client → server (spec 6.5):

- `MUDcast.Pair {}` — request server-initiated RFC 8628 pairing. No hub URL field; hub is selected by MUD server/operator config.
- `MUDcast.Start {"delay_sec":90,"title":"...","allow_clips":true,"include_party_chat":false}` — after consent and pairing. `include_party_chat` defaults false; omit/false unless explicit party opt-in.
- `MUDcast.Mask {"mode":"map"|"blackout"|"none"}` — mask control (same map-mask caveat about `o` text).
- `MUDcast.Clip {"seconds":60,"title":"..."}` — clip request, only if clips allowed; saved only when `MUDcast.ClipCreated` returns a valid URL.
- `MUDcast.Panic {}` — panic **request** only. Protocol defines no acknowledgement for it. Even a subsequent `MUDcast.Status` with `state:"stopped"` is not purge confirmation. Tell the user it was requested/not confirmed unless a separate verified server-to-client extension or direct hub observation proves it.
- `MUDcast.Stop {}` — request stop. Display server status rather than inventing success before response.

Server → client (spec 6.5, plus implementations may emit `MUDcast.Error`—ignore/log safely and render only validated fields):

- `MUDcast.PairCode {"code":"...","verify_url":"https://hub.example/pair","expires_in":300}` — validate `code` and `verify_url` as http(s), display exactly that server-supplied hub URL; never fall back to another hub if missing/invalid. Clear pending codes on disconnect/session change. Only `code` here is the public user code, not RFC 8628 `device_code`.
- `MUDcast.Status {"state":"live"|"reconnecting"|"stopped","url":"...","effective_delay_sec":90}` — validate `url` as http(s) before making clickable. Keep prior/hub info honest if fields absent.
- `MUDcast.ClipCreated {"url":"..."}` — validate http(s) before presenting saved clip link; absence means not confirmed saved.

Native server GMCP handlers should accept controls only from the bound authenticated/playing game session after consent, swallow local client aliases so they never reach command parser, cancel pairing on disconnect, and never forward viewer chat into the game.

## Viewer state needed to verify results

Watch WS envelopes have `type`: `init` (`init` payload), `frame` (`frame`), `viewers` (`viewer_count`), `error`, `pong`. `init` replaces viewer state and can arrive again on session takeover/resync. Its `last_seq` is published cursor; skip later main-pane frames with `0 < seq <= last_seq`, always apply `seq == 0` status without advancing cursor, and drop duplicate per-pane `seq` on consumers.

Viewer `init` fields (`InitSnapshot`): `meta`, `published_at`, `last_seq`, `effective_delay_sec`, `mask`, `state` (`starting`/`live`/`reconnecting`/`ended` internally; `InitSnapshot.State` comment lists live/reconnecting/ended and reference hub uses starting pre-publication), `scrollback`, `gmcp_latest`, `recent_agent`, `viewer_count`. Verify privacy transitions on **late-join `init`**, live WS fanout, `GET /v1/streams` fields (`room_name`/`zone_name`), and `.mcast` export—not merely on the producer's local send return.
