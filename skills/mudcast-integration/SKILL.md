---
name: mudcast-integration
description: Add independent MCSP v0.2 streaming to a third-party MUD bridge, TUI, or native server adapter. Use for RFC 8628 pairing, Go Live consent flows, hub selection, delay and status updates, mask, panic confirmation, stop/revoke, faithful ANSI/SGR output, and synthetic compatibility evidence; not for hub deployment, public directory listing, or game-specific server module integrations.
---

# MUDcast Integration

Build a game-independent MCSP v0.2 producer against the developer's chosen hub. Keep game-specific hooks, commands, rooms, and fixtures out of shared protocol code. Use the local Go SDK (`github.com/mudcast/mudcast/sdk/go`) for WebSocket producers; use the protocol directly for non-Go bridges or HTTPS micro-batches.

## Authoritative local sources

In a MUDcast checkout, prefer local files over memory or network fetches:

- `docs/spec/MCSP-v0.2.md` — sections 6.3–6.4 (`MUST`/`MUST NOT`/`SHOULD`/`MAY`) and `docs/spec/fixtures/*` are normative. Section 6.6 defines gameplay presentation fidelity. Other prose and JSON snippets are illustrative.
- `sdk/go/` — `protocol.go`, `producer.go`, `pairing.go`, `transport.go`, `attest.go`, `WIRE-CHANGES.md`. On conflict between SDK notes and spec, spec wins.
- `examples/native/capture.go` and `session.go` — deny-by-default classification and server-to-hub pairing patterns (inspect critically; write `SessionAttestation.MUD` as the well-known **slug**, and `Domain` as its domain).
- `examples/sdk-consumer/` — standalone module importing only public `sdk/go`.
- `cmd/mudcast/proxy.go` and `integrations/mudlet/src/mudcast.lua` — reference bridge/batch behavior. Do not copy game-specific aliases or privacy shortcuts blindly.
- `apps/docs/src/content/docs/guides/go-live.md`, `native-server.md`, `mud-admins.md`, `custom-client.md`, `web-bridge.md`, `docs/DATA-INVENTORY.md`, `docs/ACCESSIBILITY.md`.
- `tests/compatibility/README.md`, `compat.py`, `template.json` — evidence record rules.

MCSP is `mcsp/0.2`, a pre-v1 release candidate. Do not present `mudcast gateway`, `evennia-mudcast`, the C helper, or public npm downloads as implemented or published deliverables; verify what exists in the checkout.

## Non-negotiable invariants

1. **Scope and consent:** Stay within the user's authorized target, local files, and loopback tests. Never use real player data, private logs, public MUD streams, or production hubs to rehearse. Preview sends nothing. Explicit consent precedes pairing and a fresh consent decision precedes Go Live. Published output, downloads, and viewer recordings cannot be recalled.
2. **Protocol and hub independence:** Never hardcode a hosted hub or a game-specific server module. Require an explicit/configured hub base URL (loopback is a good development default). Bind pairing, token, session, and watch URL to that hub origin; never fall back to another hub when a pairing URL is missing or unsafe.
3. **Authentication != privacy:** A bridge or client package using line/ECHO/regex filtering reports `privacy_mode: "heuristic"` (or `"none"` if unfiltered), `verified_mud: false`, and `delay_enforced: false`. Claim `structural` only when a game-server adapter allowlists typed output classes before private data is combined into socket output. Generic bridge code must **refuse** `structural` rather than trust the caller: `assets/glassharbor-example` rejects it in `normalizeOptions` (error before any hub contact), and its `tap.go` forwards a unit only on an explicit public-allowlist match. `verified_mud` is set by the hub only after Ed25519 attestation and well-known verification. Domain verification, privacy filtering, and delay floors are separate facts.
4. **Zero credentials over Telnet:** Run RFC 8628 directly between the bridge/MUD server and the hub over `https` (or `http` on loopback only). `device_code`, `access_token`, and persistent tokens never cross Telnet, game commands, chat, URLs, logs, or GMCP status messages. Only the short-lived public user code and `verification_uri` go to the human approver. Never automate a real user's browser approval.
5. **One publication timeline:** `effective_delay = max(hub floor, MUD policy floor, attested floor, streamer delay)` and `t_pub = t_now - effective_delay`. Every viewer surface must read at or behind `t_pub` (immediate hub-generated panic/blackout status is the intentional privacy exception). Delay increases must never leak early; decreases never reorder `seq`.
6. **Panic confirmation:** Close the local capture gate and discard local pending content/SGR state *before* network I/O. Report panic confirmed only on a matching hub acknowledgement (`seq` and code `"p"` over WS, or a matching fully covered HTTP batch response). Timeout, wrong ack, disconnect, or GMCP `MUDcast.Panic` alone leaves panic **unconfirmed**: keep local capture off, do not auto-unmask, and say unpublished output may still publish.
7. **Safe secrets and URLs:** Allow `https:`/`wss:` for remote hubs and `http:`/`ws:` only on `localhost` or loopback IPs. Reject URL userinfo, query/fragment on hub base URLs, and unsafe `verification_uri`/`watch_url` schemes (`javascript:`, `data:`, `//host`). Never follow redirects with device codes or Bearer tokens. Leave SDK `AllowInsecure` false.
8. **No unsafe rendering:** Escape HTML and strip OSC (including OSC 52), DCS, APC, and non-SGR CSI at the viewer boundary. Keep terminal text selectable UTF-8. Never forward Telnet IAC bytes, raw socket buffers, player keystrokes, or unclassified output to fill style gaps — and never by default either: a Telnet tap is fail closed, forwarding only units whose styling-stripped plain copy matches an anchored public allowlist (`telnetstarter.PlainText`/`FoldForMatch`; `assets/glassharbor-example/tap.go`).

## Choose the integration path

- **Web bridge (JavaScript, server-side):** The browser page talks only to its own Node bridge; the bridge calls `@mudcast/client` (`MUDcastBroadcaster`, HTTP micro-batches) against the hub. The pairing token stays in bridge memory and is never returned to the page (`pair()` yields only the public code/`verificationUri` plus `complete()`; `status()` exposes only `paired`). The same lifecycle invariants below apply — consent before `pair`/`start`, panic confirmed only on a matching ack, stop does not purge — with the batch SDK's documented limits (no mask/delay changes, GMCP, resume, or WebSocket ingest; see `packages/client/README.md`). Newcomer path: `apps/docs/src/content/docs/guides/web-bridge.md` with the tested zero-dependency example in `examples/web-bridge/` (`bridge.mjs`, fake-hub and real loopback-hub tests). Its contract requires explicit `review(sourceId)` before `pair`/`start`, always-tagged `output(text, sourceId)` matching the one reviewed main (never focus/leader selection or fallback), fresh consent after stop/source loss (loss of the bound feed stops the session — live, starting, idle, or paired-idle — drains only pre-loss output and never falls back), `pairing` code/URLs in status only while approval is pending, and loopback `Host` + exact `Origin` + JSON + session capability on HTTP control POSTs. Backends on another origin embed `createBridge()` in-process (never listen on `bridge.server`) instead of proxying the loopback page. Get the SDK by importing from a local checkout or installing the checkout folder offline; there is no published registry package for `@mudcast/client`.
- **Native server adapter (Go or Go companion process):** Tap typed output before Telnet formatting/merging. Require active playing state (never login/character-creation/password prompts) and per-character consent. Allowlist public room/combat output and selected numeric GMCP; bind stream ownership to one character/session and stop on logout, character switch, or controlling connection loss. Only a native server adapter can support `privacy_mode: "structural"`, and only if the allowlist is real. Keep signing keys on the MUD server, never in a player TUI.
- **Bridge / sidecar / TUI over Telnet:** Parse Telnet IAC and subnegotiations, handle escaped `IAC IAC`, normalize `latin1`/`cp1252`/`utf-8` at the input boundary (after reassembling partial multi-byte UTF-8 runes), decline MCCP1/2/3 (or decompress correctly) if inspecting text, pause local capture on RFC 857 `IAC WILL ECHO` (option 1) until `WONT ECHO` plus prompt heuristics, and swallow local controls before forwarding to the MUD. Never capture keystrokes. Never pass raw Telnet IAC commands or the bridge's Telnet negotiation replies into `EmitOutput`. Start from the minimal stdlib-only byte parser [`assets/telnet-starter/telnet.go`](assets/telnet-starter/telnet.go) (tests included; handles split IAC/SB across reads, ECHO pause, MCCP refusal + sticky `Lost`, bounded lines, `GA`/`EOR`/idle prompt flush, `DiscardLine`, `CompleteUTF8Prefix`, and the `PlainText`/`FoldForMatch` classification-copy helpers) and layer a **fail-closed** line classifier on top — forward only units whose plain copy matches an anchored public allowlist, drop everything else (unclassified, private/secret shapes, malformed escapes, OSC/DCS payloads the classifier cannot see), and classify the plain copy, never the raw bytes, so SGR/zero-width/8-bit-CSI interleaving cannot split a keyword. The starter alone is framing/ECHO gating, not a private-line filter. Full heuristic reference: `cmd/mudcast/telnet_filter.go` (a denylist that forwards unmatched lines — mine its patterns, not that default). This path is heuristic, not structural.
- **Client speaking `GMCP MUDcast 1` (Telnet option 201):** Translate local UI buttons/aliases into `MUDcast.Pair`, `Start`, `Mask`, `Panic`, `Stop` and display only server `PairCode`/`Status`/`ClipCreated` messages. `Pair` has no hub-URL parameter in v0.2: the server/operator's configured hub is used. Never substitute a fallback hub when `PairCode.verify_url` is absent or invalid. Native GMCP panic is request-only and has no confirmation. See `references/protocol-and-sdk.md`.

## Lifecycle to implement

Use a small explicit state machine (`idle/preview -> pairing -> connecting -> live -> reconnecting -> stopped`, with orthogonal `mask`, `panicState`, and `hubURL` fields). Serialize producer calls on one bridge worker so data cannot overtake a control decision; never block the game loop with pairing polls or hub writes—hand already-classified events to a bounded worker queue. Keep panic and mask-tightening paths able to bypass or prioritize ahead of ordinary content without dropping privacy controls.

| Operation | Required behavior |
|---|---|
| **Go Live** (preview then confirm) | Preview hub origin, MUD/character, title, requested delay, privacy mode, `verified_mud:false`, retention (`allow_clips:false`, `allow_vod:false`), GMCP off, character omitted, party chat off, and heuristic warning. Send nothing until explicit confirm. Safe default delay: `30s` (never below policy floor). Start local capture only after ingest handshake succeeds (`welcome`); label it live locally until published at delay. |
| **Pair** | `RequestDeviceCode` with disclosure matching preview (`VerifiedMUD:false`). Validate returned `verification_uri` (`https` or loopback `http`); show `user_code`, URL, expiry. Poll off the game loop until `expires_in`, honoring cancellation. Keep polling on `authorization_pending`; back off on `slow_down` (and `Retry-After` if doing raw HTTP). Fail closed on `expired_token`, `access_denied`, `invalid_grant`, or code-request HTTP 429—do not stream. Use token response `StreamID` and keep the token in memory. |
| **Delay** | Reject negative values. `EmitDelay(ctx, sec)` supports explicit `0` (`DelayPayload(0)` sets `DelaySecSet`). Treat return as write-complete; observe `OnAck` `s` acks **matched by the emitted status `seq`** (on a single serialized worker, `Producer.LastSeq()` right after `EmitDelay`) for confirmation. Effective delay is `max(floors, sec)`. Wire caveat verified against hub source: reference `s` acks omit `effective_delay_sec` when it is `0` (`AckMessage.EffectiveDelaySec` `omitempty` — raw WS presence parsing cannot recover a key the hub never sent). Exact `0` confirmation uses non-omitempty `welcome.effective_delay_sec`, HTTP 200 `BatchAck.EffectiveDelay`, or published `init` (details in protocol reference). Display requested and effective values separately. |
| **Status** | Show pairing/live/reconnecting/stopped locally, hub URL, watch URL, mask, requested vs effective delay, privacy mode, hub-verified identity (false unless verified hub state was read), retention/GMCP consent, token-held boolean (never the token), and panic state. Distinguish local capture stopped from hub-acknowledged end and panic purge. |
| **Mask / Unmask** | `none`, `map`, `blackout` via `EmitMask`. Tightening closes the local gate before sending and clears local queued content/SGR state. `map` suppresses `Room.Info` GMCP and all `a` traces (withhold `agent.goal` on viewers), **but `o` terminal text still flows and can name the room**—never call map mask full location privacy. `blackout` gates `o`, `g`, `a`, `m` locally and at the hub. Pending/unconfirmed panic locks mask toggles; after confirmed panic only an explicit Unmask resumes capture. |
| **Panic** | If pairing, cancel pairing. If live, set local blackout + `panicPending` (local gate closed) and clear local queue/partial line/SGR carry **before** network I/O, then call `EmitPanic` on the still-open socket under a **per-attempt timeout context** (`context.WithTimeout(ctx, ackTimeout)`). SDK `EmitPanic` uses its 10s `DefaultPanicAckTimeout` only when `ctx` has no deadline — a long-lived session ctx can stretch an unanswered panic to that whole deadline, and `context.Background()` still blocks ~10s on a dropped ack. While blocked, concurrent `Status()` must already report local capture OFF and **PENDING / NOT CONFIRMED** (not a hang). On nil error set `panicConfirmed` and keep blackout until explicit Unmask. On any error (`errors.Is(err, mudcast.ErrPanicUnconfirmed)`) set `panicUnconfirmed`, report **PANIC NOT CONFIRMED**, keep local capture off, and allow retry. Do not close the socket to cancel panic. |
| **Stop** | Cancel in-flight pairing (generation token/cancel func so late polls cannot start a stream), or close local capture immediately and `Close(ctx, "stopped")` (sends `x`). Stop does **not** purge already-sent delay-ring frames or revoke the 24h reference-hub token. Refuse closing a WS socket while panic confirmation is pending/unconfirmed (offer panic retry or revoke); report that already-sent text can still publish. |
| **Revoke** (recommended alongside Stop) | Refuse while panic is still pending. Stop local capture and call `RevokeDeviceToken` (SDK supplies Bearer header, hub `Origin`, and no-redirect policy). On failure keep local capture off, retain token for retry, and report revoke unconfirmed. Pair again after revoke. |

Also handle WebSocket `Done()`/`Err()` and token expiry: local gate closes on unexpected disconnect. Resume a transient reconnect with the same `SessionID` and `ResumeFromSeq: lastSeq` so numbering continues above `welcome.last_seq`; drop output captured while disconnected instead of replaying stale text, and never widen privacy/retention on resume. Use a fresh `SessionID` for a genuinely new broadcast session. Batch producers retry ordinary batches with an identical body and `batch_id`, at most one ordinary batch in flight, and use dedicated panic batches—see the protocol reference.

## Faithful style and accessibility

Follow spec section 6.6: preserve permitted game output exactly (combat colors, prompts, visible effects, item alignment, spacing, blank lines, leading/trailing spaces, and prompts without newline) at declared terminal width. Keep SGR active across chunks; frame boundaries never insert `\n` or `\x1b[0m`. Normalize split CRLF once per logical newline and convert source encoding once — never twice. `Producer.EmitOutput` (and Glassharbor `Bridge.EmitOutput`) runs `NormalizeUTF8(raw, Term.SourceEncoding)` itself: either pass raw source-encoded line/prompt bytes with matching `SourceEncoding` (`latin1`/`cp1252` included) and classify a `NormalizeUTF8` copy, or pass pre-converted UTF-8 with `SourceEncoding: "utf-8"`. Passing UTF-8 into `EmitOutput` with `SourceEncoding: "latin1"` turns `"é"` into `"Ã©"`. Do not advertise `terminal` unless your VT state snapshots actually implement it; default to `basic`. Read `references/fidelity-and-evidence.md` before claiming fidelity—current `@mudcast/core` does not render SGR reverse (`7`) even though producers must preserve it on the wire.

For TUI/viewer UI, keep real selectable text, concise status announcements rather than combat spam, keyboard-operable controls (including panic/stop), high-contrast/reduced-motion support, and never bridge viewer chat into the game world.

## Minimal runnable synthetic example (fictional Glassharbor)

`assets/glassharbor-example/` is a standalone Go module using only public `sdk/go` and a loopback `httptest` fake hub. It runs pairing with pending + `slow_down`, consent-gated Go Live, delay floor and explicit zero with seq-matched `s` acks, masks, opt-in GMCP gate, faithful split-frame SGR/CRLF output, confirmed and bounded-unconfirmed panic tests, stop, revoke, and secret-leak checks. Its `NewBridge` refuses non-loopback hubs by design, its `Options.PrivacyMode` refuses `structural`, and its `tap.go` is the tested fail-closed Telnet tap (the quickstart embeds it verbatim; `TestQuickstartTapBlockMatchesSource` keeps them identical, and `tap_test.go` proves styled private tells, wrapped tells, channel prefixes, styled password prompts with and without ECHO, echoed passwords, OSC-hidden payloads, unterminated escapes, and a `nil` classifier never reach the hub).

`assets/telnet-starter/` is a second, stdlib-only Go module (zero external dependencies) providing the minimal server→client Telnet parser described above.

To wire the two together from clean scratch, follow the **[generic bridge quickstart](references/bridge-quickstart.md)** (copy-paste `tap` pipeline tested against both). Key reuse boundary: `telnet-starter` is an importable library package (`telnetstarter`), but `glassharbor-example` is `package main` — copy `bridge.go` into your own package with your own entry point (and test-only handling of `synthetic_hub.go`); importing the example fails (`is a program, not an importable package`), and `bridge.go` alone fails `go build` (`function main is undeclared`) even if bare `go test` passes with `[no test files]`. `NewBridge` here refuses non-loopback hubs by design.

From the MUDcast checkout root (offline, scratch dir kept **outside module directories** and removed afterwards):

```bash
ROOT="$PWD"
SCRATCH="$ROOT/.skill-scratch"
mkdir -p "$SCRATCH/gocache" "$SCRATCH/tmp"

# 1) Glassharbor bridge example (requires github.com/coder/websocket in module cache)
cd "$ROOT/skills/mudcast-integration/assets/glassharbor-example"
export GOPROXY=off GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp"
gofmt -l .          # must print nothing; fix with gofmt -w *.go (go vet does not check this)
go vet ./...
go test -race -count=1 ./...
go run .

# 2) Minimal Telnet starter (passes offline even on a cold GOMODCACHE)
cd "$ROOT/skills/mudcast-integration/assets/telnet-starter"
export TMPDIR="$SCRATCH/tmp"
go vet ./...
go test -race -count=1 ./...

cd "$ROOT" && rm -rf "$SCRATCH"
```

Environment and demo facts to know before running (details in each asset's README):

- **Never set `TMPDIR` to a directory containing `go.mod`.** With Go 1.26, `TMPDIR` equal to the module directory makes Go ignore that `go.mod` (`warning: ignoring go.mod in system temp root ...` then `directory prefix . does not contain main module`). Use the external scratch subdir above, not `TMPDIR="$PWD"` inside the module.
- **`GOPROXY=off` assumes a warm module cache.** Glassharbor needs `github.com/coder/websocket v1.8.17` (version from `sdk/go/go.mod`) already in `GOMODCACHE` plus its committed two-line `go.sum` (copied from `sdk/go/go.sum`; do not run `go mod tidy` offline on a cold cache). On a cold cache offline `GOPROXY=off` fails closed with `module lookup disabled by GOPROXY=off` — no offline flag can fetch missing modules. Pre-warm `GOMODCACHE` once with `go mod download` (or vendor with `go mod vendor` and use `-mod=vendor`) only in an environment separately authorized for network module downloads, or copy an offline module-cache archive. `telnet-starter` has no `require` lines and passes with an empty `GOMODCACHE`.
- **`go run .` pairing approval is simulated.** Glassharbor's demo prints a notice stating no human is prompted and no browser opens: its fake hub auto-approves on token poll 3 after `authorization_pending` + `slow_down`, with no-op sleeps. Never simulate or automate approval for a real user.

The Glassharbor asset `go.mod` uses `replace github.com/mudcast/mudcast/sdk/go => ../../../../sdk/go`. After copying the example out of the skill, point that `replace` to a local checkout's `sdk/go` (never install or fetch code implicitly).

## Verification and honest evidence

Run compatibility kit self-tests and validate its supplied synthetic records without building or touching a `.git` directory:

```bash
python3 -I tests/compatibility/test_compat.py
python3 -I tests/compatibility/compat.py validate \
  tests/compatibility/samples/synthetic-a.result.json \
  tests/compatibility/samples/synthetic-b.result.json
```

`compat.py greeting --sample` can run only against its loopback greeters and built local binaries, and needs a `.git` checkout at the repository root to write records. Without `.git` it exits `2` immediately (before creating `--out` or running the harness) with `error: greeting record writing needs a git checkout for the repository root ...` — do not run `git init` or fabricate `revision.commit` to work around it. It likewise fails fast (exit `2`, before `--out`/harness) when `--delay < 3`, when the effective `--mudcast`/`--hub-bin` binaries are missing or not executable (build locally and pass paths explicitly), or when `--out` already holds `harness-output.json`/`*.result.json` (use a fresh `--out`, or pass `--overwrite` to replace). It proves greeting only. A synthetic run can support at most `claim: "tested"` in `mudcast-compat/1` (even all-pass `compatible` requires `subject.synthetic: false` plus human redaction review, which this synthetic-only workflow must not claim). Leave `privacy.redaction_reviewed: false`; never set it true for a human. Identity and privacy filter claims remain separate and need their own evidence. Historical matrix rows in `docs/COMPATIBILITY.md` are undated and are not current evidence.

## Read references as needed

- [references/protocol-and-sdk.md](references/protocol-and-sdk.md) — MCSP envelopes, endpoints, ack/resume/backpressure rules, batch semantics, Go SDK quirks, attestation, and GMCP MUDcast 1.
- [references/lifecycle-and-safety.md](references/lifecycle-and-safety.md) — state ownership, pairing edge cases, hub switching, reconnect, mask/panic/stop races, native vs bridge privacy, Telnet handling, and GMCP control rules.
- [references/fidelity-and-evidence.md](references/fidelity-and-evidence.md) — section 6.6 fidelity rules, current renderer limits, fidelity test matrix, and `mudcast-compat/1` claims/redaction workflow.
- [references/bridge-quickstart.md](references/bridge-quickstart.md) — concise generic Telnet-bridge quickstart: honest labels, asset copy-out, tested pipeline skeleton, lifecycle minimums, and offline compat-kit checks.
