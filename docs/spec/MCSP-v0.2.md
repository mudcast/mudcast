# MUDcast — Architecture & Protocol Specification (v0.2 Draft)

> [!IMPORTANT]
> **Status:** `MCSP v0.2` release candidate, not yet shipped. `mudcast gateway`, `evennia-mudcast`, the C helper and signed federation are design targets, not implemented in this repository. **Protocol v1 freeze is intentionally held** until Milestone 0.4 (a second, unrelated MUD broadcasting independently) and Milestone 1.0 (conformance suite).
>
> **Core Architectural Principle:** The **MUDcast Protocol** is strictly independent of **MUDcast (`mudcast.org`)**. Anyone can build a competing directory, a standalone viewer, or a self-hosted streaming server without permission or lock-in.

**Domain:** `mudcast.org` · **GitHub Org:** `github.com/mudcast` · **License:** Apache-2.0 (code) / CC0-1.0 (protocol specs)

**Founding Ecosystem:**
- **Dark Pawns** — Native reference integration under development. The client-side Mudlet broadcast and the server-side GMCP integration are separate paths.
- **Pawn** — First autonomous AI streamer (Pippin, D2/Jev races, 24/7 AI adventuring parties).
- **Observer / Pawn App** — Remains its own full workbench (missions, model config, decisions, Memento, party management), consuming the shared neutral `@mudcast/core` and `@mudcast/player` packages alongside `mudcast.org`.

---

## 1. Three Distinct Products & Package Layering

| Product | Scope | Independence Guarantee |
|---|---|---|
| **MUDcast Protocol** | Open specs: `MCSP` (live ingest & playback), `.mcast` (clips/replays), `GMCP MUDcast 1` (client↔server control), `/.well-known/mudcast.json` (MUD discovery & Ed25519 attestation). | Zero dependency on `mudcast.org`. Versioned, plain-text RFC-style specs in `github.com/mudcast/mudcast/docs/spec/`. |
| **MUDcast SDK** | `sdk/go` (server tee), `mudcast gateway` (zero-C TLS+WS+streaming sidecar), `mudcast proxy` (universal CLI broadcaster), pure-Lua `mudcast.mpackage`, `mudcast.tin`, `@mudcast/core`, and `@mudcast/player`. | Works against any `MCSP`-compliant server (hosted `mudcast.org` or self-hosted). |
| **MUDcast (`mudcast.org`)** | Hosted public directory (*Live Now*, *Clips*, *Supports MUDcast*), live channels, instant clip hosting, MSSP enrichment, OAuth login (Google / Discord / GitHub), and *"Watch → Play"* funnel. | One hub among potentially many; supports signed federation from self-hosted `mudcast-server` instances. |

### Shared Rendering Extraction (Preserving Observer)

```mermaid
flowchart TD
  P["MUDcast Protocol (MCSP + .mcast)"]
  C["@mudcast/core (Events · Delay Timeline · Replay · GMCP State)"]
  PL["@mudcast/player (Terminal · HUD · DVR · Embeddable Web Component)"]
  HUB["mudcast.org &amp; MUD Embeds (Spectators · Directory · Watch → Play)"]
  OBS["Observer / Pawn App (Supervisor · Decisions · Memento · Missions)"]

  P --> C --> PL
  PL --> HUB
  PL --> OBS
```

---

## 2. Independent Capability Matrix (Auth ≠ Privacy)

Authentication ("is this really Dark Pawns?") and privacy guarantees ("can private tells leak?") are **independent capabilities**, never bundled into a single tier badge:

| Capability | Native SDK (`sdk/go`, Evennia) | Sidecar (`mudcast gateway`) | Client (`mudcast proxy` / `.mpackage`) |
|---|---|---|---|
| **Verified MUD identity** (Ed25519 `/.well-known/mudcast.json`) | ✅ | ✅ | — |
| **Structural privacy filtering** (positive output classification) | ✅ | Optional | — |
| **Heuristic privacy filtering** (ECHO / regex / GMCP strip) | Optional | ✅ | ✅ |
| **Configurable delay** (single publication timeline) | ✅ | ✅ | ✅ |
| **Server-enforced delay floor** | ✅ | ✅ | — |
| **Zone-aware dynamic delay** | Optional | Optional | — |

Viewers see an honest, composable capability pill — e.g.:
- `✓ Verified MUD · Native capture · 90s delay`
- `✓ Verified MUD · Gateway capture (heuristic filter) · 90s delay`
- `Client capture (unverified · heuristic filter) · 30s delay`

This also gives MUD administrators a clear, visible reason to progress up the integration ladder.

---

## 3. Single Publication Timeline (Delay Consistency)

Every stream has a single authoritative publication horizon:

```text
t_pub = t_now - effective_delay
effective_delay = max(mud_policy_min_delay, streamer_delay)
```

- **Ingest ring `[t_pub, t_now]`:** Holds unpublished frames in memory only. **No consumer may read ahead of `t_pub`.**
- **Published horizon `<= t_pub`:** Every consumer-facing surface advances strictly from frames as they cross `t_pub`:
  - Live viewer WebSocket fanout
  - Late-joiner `init` snapshots (scrollback + `gmcp_latest` + recent AI decisions)
  - Directory live metadata (current room/zone, active status, thumbnails)
  - Clips, bookmarks, markers, and reconnects
- **Why:** Prevents late-joiner / directory-preview leaks where a spectator discovers a player's *current* location while watching their 90-second-delayed feed.

---

## 4. Privacy, Consent & Anti-Sniping (Foundational Protocol Rules)

1. **Positive Classification First:** Wherever a game server supports it (Tier 1 / Native SDK), streaming uses an **allowlist** of publicly shareable output classes rather than a fragile blocklist. Legacy integrations (gateway / proxy) must explicitly declare `privacy_mode: "heuristic"` so broadcasters and viewers know the boundary.
2. **Filter Before Everything:** Privacy filtering runs *at the producer* before buffering, recording, snapshotting, or transmission. Filtered content never enters `mudcast-server`.
3. **Sensitive Input & Echo Handling:**
   - `stdin` (player keystrokes) is never captured by default.
   - Native adapters MUST gate output to `CON_PLAYING` and drop `Secret` prompts (login, creation, password change). The transport SDK cannot infer these classifications. See the [deny-by-default Go example](../../examples/native/capture.go).
   - Gateway/proxy integrations pause ingest during `IAC WILL ECHO`..`IAC WONT ECHO` ([RFC 857](https://www.rfc-editor.org/rfc/rfc857)) plus prompt heuristics as defense-in-depth — explicitly documented as heuristic, not a universal password detector.
4. **Delay-Window Panic Button (`dp panic` / `##panic`):**
   - Immediately **purges the entire unpublished delay ring `[t_pub, t_now]`** on the hub and enters blackout mode until resumed.
   - The hub must process the panic before the content becomes eligible for publication. Clients MUST stop local capture immediately and report a purge as confirmed only after a matching acknowledgement. Lost connections and timeouts leave the purge unconfirmed. Already delivered content cannot be recalled.
5. **Two Masking Levels:**
   - **`dp mask` (Light):** Redacts `Room.Info` / map coordinates and suppresses `a` agent frames entirely, while keeping scrolling text flowing. Agent decisions can name the hidden room in free text, so a structured-package-only redaction is not enough.
   - **`dp blackout` (Full):** Replaces both terminal output and GMCP state with a blackout state (prevents location leaks via room names, descriptions, NPCs, or navigation messages) without dropping the stream.
6. **Explicit Retention & Party Consent:**
   - Stream session headers declare `retention: { allow_clips: bool, allow_vod: bool }`.
   - Party-member communication (`gsay` / group chat) is excluded by default and treated separately (`include_party_chat: false` default) so non-consenting party members aren't broadcast without explicit opt-in.
7. **Hard Viewer Chat Boundary & Admin Kill-Switch:**
   - Viewer chat lives strictly on the web layer — never bridged into the MUD game world.
   - A verified domain owner can publish `policy.stop_streams` (an array of stream IDs) in the well-known document and request re-verification via `POST /v1/muds/verify` with `{"domain":"yourmud.example"}`. The reference hub disconnects matching broadcasts claiming that listing's slug or domain, invalidates grants and rejects those IDs while the rule remains. A display name alone confers no authority. For ambiguous claims and existing saved clips, contact the host operator.

---

## 5. Identity, Auth & Zero-Secret-Over-Telnet Pairing

Dark Pawns (and other MUDs) do **not** need web SSO or user accounts.

### 5.1 Broadcaster Identity (Hub-Side)
- **Sign-in providers:** **Google**, **Discord**, and **GitHub** OAuth2/OIDC.
- **Unlisted Streams (link-only), for authenticated broadcasters:** Pairing approval defaults to **public** and offers a visible **unlisted** choice (a client may hint it; the broadcaster decides in the browser, and the decision is explained before approval). An unlisted broadcast is reachable only through its share link (`/?stream=<id>`, `GET /v1/streams/{id}`, `/v1/watch/{id}`): anyone with the link can watch, and a hub MUST keep it out of every discovery or promotion surface — the public stream list (`GET /v1/streams`) and the Watch page, `/live/{handle}` and `/@handle` redirects, live badges, MUD activity ranking, the public clip list, and `stream.live`/`clip.created` announcements. A clip cut from an unlisted stream is itself unlisted (link-only, never listed, never announced). Visibility is hub-side publication state bound to the approved ingest grant: a producer never sets it in a hello, a resume keeps it, and an unlisted stream id carries an unguessable suffix because the link is the capability. *Implementation status (v0.2 reference hub): implemented. Where a sign-in provider is configured, approval — and therefore unlisted — requires a signed-in session, and production mode requires a provider.*
- **Publishing without an account is not offered.** An earlier draft of this section allowed "unlisted ephemeral streams without an account"; that is struck rather than shipped. The hosted service approves pairing only in a signed-in session, and no hub code path creates an unlisted stream without an approval. Public listing, persistent `/@handle` channels and permanent clips likewise require an account. (A hub started without sign-in providers is a local test mode: everything it streams is anonymous, public and unlisted alike, and it is not a hosted configuration.) Broadcaster-facing documentation must therefore say: *approval needs a sign-in; public is the default; unlisted is a choice.*

### 5.2 Server-Initiated Device Pairing ([RFC 8628](https://www.rfc-editor.org/rfc/rfc8628) — Zero Credentials Over Telnet)
Persistent bearer tokens must **never** be transmitted over an ordinary Telnet session ([RFC 6750](https://www.rfc-editor.org/rfc/rfc6750)). Instead:

1. After consent, the client requests pairing via GMCP (for example, `MUDcast.Pair {}`). The client consumes its own controls locally. **No secret is sent from client to MUD.**
2. **MUD server → Hub (HTTPS):** Server calls `POST https://mudcast.org/v1/device/code` and receives `{device_code, user_code: "K7P-9X2", verification_uri, interval, expires_in}`. The request carries the client's disclosure (delay, privacy mode, clips/VOD/GMCP consent) and may add `visibility: "unlisted"` as a **hint** that pre-selects the unlisted choice on the approval page; anything else, or nothing, pre-selects public. A hint never decides anything. Disclosed `delay_sec` is likewise a client-requested hint, never an enforced minimum: `GET /v1/device/lookup` returns `delay_sec` as the normalised requested value (including explicit `0`) or `null` when omitted, plus `hub_min_delay_sec` for the hub's configured floor, while the enforced effective delay is settled at ingest as `max(hub_floor, mud_policy_floor, hello.delay_sec)` and reported in `effective_delay_sec`.
3. **MUD server → Client (GMCP):** Server sends `MUDcast.PairCode {"code":"K7P-9X2","verify_url":"https://mudcast.org/pair","expires_in":300}` (a short-lived code for the player to enter privately).
4. **Broadcaster → Hub (Browser):** Broadcaster opens `mudcast.org/pair`, signs in (Google/Discord/GitHub), chooses who can find the broadcast (**public** by default, or **unlisted**), and approves `K7P-9X2` (`POST /v1/device/approve` with `visibility`). An absent or unknown value is public.
5. **MUD server → Hub (HTTPS):** Server polls `POST https://mudcast.org/v1/device/token` and receives a **narrowly scoped, session-bound (or revocable) ingest credential directly from the hub over TLS**, together with the approved `visibility` so the client can tell the player what was approved.

The hub binds the approved visibility to the minted credential. Every stream that credential registers carries it, whatever the producer's hello says; a resume keeps it. An unlisted credential therefore cannot be widened into a listed stream by the producer.

Zero bearer credentials ever touch Telnet (cleartext or TLS) or the game's command parser.

### 5.3 MUD Discovery & Ed25519 Attestation (`/.well-known/mudcast.json`)
Hosted statically at `https://<mud-domain>/.well-known/mudcast.json`:

```json
{
  "spec": "mudcast-wellknown/1",
  "name": "Dark Pawns",
  "slug": "darkpawns",
  "play_url": "https://darkpawns.org/play",
  "live_url": "https://darkpawns.org/live",
  "connect": {
    "telnet_tls": "darkpawns.org:7778",
    "telnet": "darkpawns.org:7777",
    "mudlet_package": "https://darkpawns.org/download/darkpawns.mpackage"
  },
  "policy": {
    "min_delay_sec": 90,
    "allow_client_streams": true
  },
  "signing_keys": [
    {
      "kid": "dp-2026-01",
      "alg": "Ed25519",
      "pub": "<base64url-ed25519-public-key>"
    }
  ]
}
```

Producers asserting verified MUD identity include an optional `attestation` object in their `hello` message (`domain`, `mud`, optional `character`, `broadcaster_type`, `min_delay_sec`, `issued_at`, `kid`, and base64url Ed25519 `sig`). The hub fetches `https://<domain>/.well-known/mudcast.json`, verifies the signature against the matching `kid`, enforces `max(policy.min_delay_sec, attestation.min_delay_sec)`, and only then marks `capabilities.verified_mud: true`.

### 5.4 Human & AI Broadcasters (Pawn Crossover)
Every stream declares `broadcaster_type: "human" | "ai"`. AI streams include optional `agent` metadata (`name`, `model`, `harness`, `goal`); `harness` MUST be one of `scripted-demo` | `autonomous` | `human-intervention` (consumers MUST tolerate legacy free text) and optional `"a"` decision-trace frames (whose `choice`/`candidates`/`goal`/`note` and the `agent.goal` metadata MUST NOT carry the hidden room/zone or unpublished map knowledge; consumers MUST withhold `agent.goal` under `mask=map`/`blackout`), with transparent **Human** / **AI Agent** badges and directory filters.

---

## 6. Wire Protocol (`MCSP v0.2` Draft) & `.mcast` Format

### 6.1 Simplified Wire Format
- **Transports:** WebSocket (`wss://<hub>/v1/ingest`, `wss://<hub>/v1/watch/<id>`) and HTTPS micro-batching (`POST /v1/ingest/batch`, ~250ms, enabling zero-dependency pure-Lua Mudlet `postHTTP()`).
- **Encoding:** **UTF-8 JSON only** ([RFC 8259](https://www.rfc-editor.org/rfc/rfc8259)) on the wire and in `.mcast` NDJSON files. (Binary/CBOR deferred unless measurements justify it.)
  - Legacy encodings (e.g., Latin-1 / CP1252) are converted to UTF-8 once, at the producer boundary: `o` frame `data` strings and GMCP strings on the wire are always UTF-8 JSON strings, whatever `source_encoding` says. Undecodable bytes become U+FFFD; producers chunking an arbitrary UTF-8 byte stream must reassemble a rune split across reads before conversion (a partial sequence on its own converts to U+FFFD).
  - `term.source_encoding` is descriptive metadata recording the **original** producer input encoding (e.g. `"latin1"`, `"cp1252"`, `"utf-8"`; omitted or empty means UTF-8). After conversion the producer **preserves** `"source_encoding": "latin1"` (or `"cp1252"`) as metadata — it is not rewritten to `"utf-8"` — and consumers render `o` `data` directly as UTF-8 without re-decoding it with `source_encoding` (re-decoding UTF-8 `"é"` bytes as Latin-1 yields mojibake `"Ã©"`). Reference Go SDK contract: `Producer.EmitOutput` expects raw bytes in `term.source_encoding` and normalizes once, so pass raw source bytes unless `term.source_encoding` is `"utf-8"`.

### 6.2 Terminal Capability Profiles
- **`basic` (v0.1–0.5 default):** ANSI SGR colors, scrolling text, prompts, line wrapping, bounded SGR-clean scrollback snapshots. Covers ~95% of MUDs cleanly without full VT emulation ambiguity.
- **`terminal` (optional extension):** Cursor movement, screen regions, fullscreen ASCII maps/bars, full VT state snapshots.

Negotiated explicitly during handshake (`"profiles": ["basic"]`).

### 6.3 Delivery, Ordering & Recovery Semantics (Required Before v1 Freeze)
**Normative language:** In sections 6.3-6.4, MUST/MUST NOT/SHOULD/MAY are normative (RFC 2119). JSON examples elsewhere are illustrative, except the golden files under `fixtures/` (`batch.json`, `envelopes.json`, `scenarios.json`, `replay.ndjson`), which are normative wire forms. The frame-vocabulary bullets in 6.4 that use MUST/MUST NOT (notably the `a` bullet) are normative; other 6.4 prose is illustrative.

Every ingest and viewer session enforces:
- **Handshake (`hello` / `welcome`):** Protocol version, capability profiles (`basic` | `terminal`), stream ID, session ID, max payload/snapshot limits. A hub MUST reject an unsupported `hello.protocol` with an `unsupported_protocol` error (see `fixtures/envelopes.json`) instead of answering a normal `welcome`; a client MUST reject a `welcome` whose `protocol` is present and unsupported.
- **Monotonic sequence numbers (`seq`):** Strictly increasing integer per `(stream_id, pane)`.
- **Batch idempotency:** A JSON POST contains `batch_id`, `stream_id`, `session_id`, optional `hello` and `frames`. Retry the identical body with the same nonempty batch ID. Sequence bounds come from the frames. The JSON response carries `batch_id`, `accepted`, `deduplicated`, `highest_seq` and `effective_delay_sec`. A producer must correlate its own batch before clearing in-flight state. An unrelated callback cannot confirm a purge.
- **Resumption:** Retain the same session ID. A producer can include `resume_from_seq` in hello. A WebSocket welcome can carry `last_seq`, the high-water mark across panes (omitted when zero). Continue above that value; one session-wide counter across panes satisfies the per-pane ordering rule. This single-cursor resume is by design in v0.2; `last_seq_by_pane` is reserved for a future per-pane resume and v0.2 hubs omit it. An HTTP batch response reports the same mark as `highest_seq`. A viewer reconnect receives a new delayed init. Per-frame replay on viewer reconnect is outside the v0.2 contract.
- **WebSocket acknowledgements:** The reference hub sends an `ack` with the frame’s `code` and `seq` after applying status (`s`), exit (`x`) or panic (`p`). It also acknowledges duplicates with `deduplicated: true`. A status acknowledgement can include `effective_delay_sec`. Producers must keep reading responses and match the code and sequence before treating a panic as confirmed.
- **Loss reporting:** An optional `dropped_frames` on a WebSocket or batch acknowledgement counts cumulative refusals for the stream. The optional batch field `dropped` counts frames in that request that were neither accepted nor deduplicated, including those held for retry after an earlier refusal. A partial HTTP 429 response may include these counts. Follow the batch retry rule above.
- **Panic confirmation:** On WebSocket ingest the hub sends `{"type":"ack","code":"p","seq":7}` only after applying panic 7. An older hub that does not acknowledge cannot confirm a purge. A panic is applied even when its `seq` is at or below the pane's high-water mark. An HTTP producer should use a separate panic batch with a fresh, nonempty ID and require a matching successful response whose `accepted + deduplicated` covers every frame.
- **Heartbeat:** Use the advertised heartbeat interval. A producer sends `{"type":"ping"}` and receives `{"type":"pong"}`. Revalidate bearer grants on active ingest.
- **Backpressure:** Respect the negotiated frame limit. Slow viewers must be resynchronized from the delayed snapshot. Never discard a privacy control to make room for output. A 64 KiB/s per-pane rate, 64 KiB compressed snapshots and 45-second disconnect grace are v1 interoperability targets pending conformance testing.
- **Unknown frames & errors:** Errors are sent as `{"type":"error","error":{"type":"error","code":"...","message":"...","retryable":false,"seq":7}}`; `seq` names the offending producer frame and is omitted if unknown. Viewers ignore unknown optional frame codes cleanly.
- **Viewer heartbeat:** The reference hub closes watch connections after 60 seconds without an incoming JSON message, even during continuous playback. The reference client sends `{"type":"ping"}` every 20 seconds and the hub replies with `{"type":"pong"}`. WebSocket control frames alone do not reset this deadline. After a disconnect, reconnect and apply the new delayed snapshot. Other hubs may use different timeouts.
- **Viewer envelopes:** `type` is `init` (with `init`), `frame` (with `frame`), `viewers` (with `viewer_count`), `error` or `pong`. An `init` replaces all viewer state and may arrive again when a new session takes over the stream. `init.last_seq` is the published cursor: skip later `main`-pane frames with `0 < seq <= last_seq`. A frame with `seq` 0 is unnumbered (such as the hub's immediate blackout status): always apply it and do not move the cursor.
- **Credentials:** Send bearer tokens and device codes only over `https`/`wss` (loopback excepted), and do not follow redirects with them.

### 6.4 Frame Vocabulary & `.mcast` Replay Format
The first ingest WebSocket message is `{"type":"hello","hello":{...}}`. Subsequent events use `{"type":"frame","frame":{"seq":1,"dt_ms":0,"code":"o","data":"Hello\n"}}`. The same frame **objects** appear in HTTP batches. Optional `pane` defaults to `"main"`. See the [complete batch fixture](fixtures/batch.json).

The following codes describe events. The viewer init is a separate envelope.
- `init` — Delayed `t_pub` snapshot: metadata, capabilities, `term`, `gmcp_latest`, last 150 lines of SGR-clean scrollback, recent `"a"` agent decisions, and `visibility` (`"public"` | `"unlisted"`, see §5.1). A consumer that receives no `visibility` treats the stream as public; a viewer SHOULD show an unlisted stream as unlisted, since its audience reached it through a link and not a list.
- `o` — Output text (UTF-8 with ANSI SGR).
- `g` — GMCP state update (`{"pkg": "Char.Vitals", "data": {...}}`).
- `m` — Marker / bookmark (`{"label": "...", "kind": "clip"|"chapter"}`).
- `r` — Resize (`"80x28"`).
- `a` — Optional AI decision trace. Minimal form: `{"step": 1, "choice": "..."}`. (**Normative:**) `choice`, opt-in `candidates`/`goal`/`note`/`ts`, and the `agent.goal` stream metadata MUST NOT carry hidden reasoning, private prompts, raw tool output, credentials, other players' text, or unpublished map knowledge — including the current room/zone name while `mask=map`/`blackout` may apply. (**Normative stricter map rule:**) under `mask=map` a hub MUST suppress `a` frames entirely — at ingest, in the pending delay ring (dropping frames queued before a tightening), at publication/fanout, in `init`/`recent_agent`, in `.mcast` clip export, and in any spoken/agent view — and MUST clear previously published `recent_agent` when the published mask becomes `map`; consumers MUST likewise drop `a` frames and clear agent history while `map` is in force, and MUST withhold `agent.goal`. Under `mask=map`, `o` text and non-`Room.Info` GMCP still flow, so producers MUST NOT move agent-only hidden-room knowledge into `o`/`m`/`g` frames to evade this rule.
- `s` — Stream state (`{"mask": "none"|"map"|"blackout", "delay_sec": 90}`). Omitted `delay_sec` means unchanged; explicit `"delay_sec": 0` requests zero streamer delay (hub minimum still applies).
- `p` — Panic purge notice (internal ingest control: wipes `[t_pub, t_now]` ring).
- `x` — End of stream (`{"reason": "stopped"|"disconnect"|"revoked"}`).

`.mcast` files store a version 3 JSON header followed by one `[dt_ms, code, data, pane?]` array per line. The first element is the elapsed time in milliseconds since the preceding event. Replay order is line order. Ingest sequence numbers are not required in a clip. A clip cut from an unlisted stream carries `"visibility": "unlisted"` in its header; the field is absent on public clips. See the [paired replay fixture](fixtures/replay.ndjson). Golden files: `fixtures/batch.json`, `fixtures/replay.ndjson`, `fixtures/envelopes.json`, `fixtures/scenarios.json` (virtual clock in-fixture). From the repository root, run `go test ./internal/hub -run TestCommunityFixture`, `node --test docs/spec/fixtures/conformance.test.mjs docs/spec/fixtures/standalone-consumer.test.mjs`, `(cd examples/sdk-consumer && go test ./...)`, and `node --test integrations/integrations.test.mjs` (Lua).

### 6.5 `GMCP MUDcast 1` (Zero-Command Client ↔ Server Control)
Uses Telnet Option 201 (`IAC SB 201 ... IAC SE`), preserving Dark Pawns R1/R2:
- **Client → Server:** `MUDcast.Pair {}`, `MUDcast.Start {"delay_sec":90,"title":"...","allow_clips":true,"include_party_chat":false}`, `MUDcast.Clip {"seconds":60,"title":"..."}`, `MUDcast.Mask {"mode":"map"|"blackout"|"none"}`, `MUDcast.Panic {}`, `MUDcast.Stop {}`.
- **Server → Client:** `MUDcast.PairCode {"code":"K7P-9X2","verify_url":"https://mudcast.org/pair","expires_in":300}`, `MUDcast.Status {"state":"live"|"reconnecting"|"stopped","url":"...","effective_delay_sec":90}`, `MUDcast.ClipCreated {"url":"..."}`.

---

### 6.6 Gameplay presentation fidelity (required before v1 freeze)

A viewer connecting to a stream should recognize the game from its transcript alone. Use the output a player sees in a named client, at the same terminal width, palette and game settings, as the reference. This is a v1 acceptance requirement. It does not change the v0.2 wire format or certify current implementations.

- **Producer.** Preserve the presentation of permitted output, including game-specific combat colors, prompt segments, visible effects, item alignment and spacing between rounds. Document intentionally omitted categories and unsupported features separately. Never forward raw session output to fill gaps. Exclude private input and suppressed content, including any formatting state that could reveal it.
- **Transport.** Preserve ordered UTF-8 text and safe SGR styling. Frame boundaries must not add line breaks or reset styling. Treat CRLF and LF as one logical newline each, including split CRLF. Preserve blank lines, leading and trailing spaces and prompts without a newline. Preserve relative timing after the publication delay, subject to scheduling and network jitter. Never relax the publication horizon or masking rules for fidelity.
- **Viewer.** Preserve the game's choice of colors and emphasis by default. Define fixtures for 16-color, indexed 256-color and truecolor SGR, bold, italic, underline, reverse and resets, including changes within a line and across frames. Keep text selectable. Allow palette, contrast, wrapping and speech overrides without rewriting the source transcript. Never execute unsafe control sequences.
- **Evidence.** Compare paired synthetic client and viewer transcripts for two distinct engine families. Record the client settings, versions and intentional omissions. Compare text, hard line breaks, style spans and cadence separately. Check live viewing, late join and clip replay over matching published ranges, including split frames and a privacy transition. A hidden interval must not restore suppressed text or style. Every unexplained mismatch blocks the freeze. Require an independent implementation to pass the same portable fixtures.

## 7. Accessibility (Founding Protocol & Player Requirement)

Because MUDs have a vibrant blind and low-vision community for whom video streams are fundamentally inaccessible, **MUDcast treats accessibility as a first-class protocol and UX requirement**:

- **Structured sidebands enable non-visual HUDs:** Carrying `Char.Vitals`, `Room.Info`, and `"a"` decision traces as typed JSON frames lets compliant players offer **spoken vitals, location, and AI decisions on demand** (`Alt+V`, `Alt+R`, `Alt+A`) without fragile text scraping.
- **`basic` profile favors screen readers:** Clean UTF-8 scrolling text + ANSI SGR avoids cursor-positioned ASCII spam.
- **Controlled live-region pacing:** Compliant web players MUST provide Pause & Catch-Up buffering and configurable live-region speech modes so fast combat never floods NVDA, JAWS, or VoiceOver queues.
- **Low-vision ergonomics:** Compliant players SHOULD support a WCAG AAA High Contrast theme (`prefers-contrast: more`), adjustable font size (`12px–28px`), line spacing, `prefers-reduced-motion`, and full keyboard navigation.
- **Accessible broadcasting:** **TinTin++** (the primary screen-reader MUD client) is a first-class broadcaster target alongside Mudlet and `mudcast proxy`.

See [`docs/ACCESSIBILITY.md`](../ACCESSIBILITY.md) for the full keyboard contract and assistive-technology testing plan prior to `MCSP v1` freeze.

---

## 8. The Homepage Pitch: Anonymous Spectating → Instant Play

The flagship embed for any MUD homepage (`<mudcast-live-strip>` + `<mudcast-player>`) solves the MUD genre's oldest onboarding barrier — letting a curious visitor *see* a living world before downloading a client or typing a single command:

> **12 adventurers online · 3 broadcasting**
> - 🟢 **Arcanis** — Exploring the Underdark *(Human)*
> - 🟢 **Pippin** — Attempting to buy bread, again *(AI Agent)*
> - 🟢 **Zax** — Three-character dungeon run *(Human)*
>
> **[Watch Live]** · **[Play Now]**

When nobody is live, the widget seamlessly falls back to featured `.mcast` raid/PK/AI clips.

---

## 9. Milestone-Driven Roadmap (0.1 → 1.0)

| Milestone | Acceptance Criterion |
|---|---|
| **0.1 — First Light** | **Pippin (Pawn)** broadcasts over `MCSP v0.2` (`basic` profile) to a standalone browser viewer (`@mudcast/player`) through a self-hosted Go `mudcast-server`. |
| **0.2 — Human Broadcasting** | Zach pairs Mudlet on Dark Pawns via RFC 8628 server-to-hub flow (zero credentials over Telnet), goes live (`dp live`), tests `dp mask`, `dp blackout`, `dp panic`, and `dp stop` with zero R1/R2 regressions. |
| **0.3 — Replay & Delay Consistency** | A spectator joins late, sees exact `t_pub`-delayed scrollback + GMCP + AI state (zero future leak), rewinds DVR, and shares a `.mcast` clip with clean retention controls. |
| **0.4 — Independence** | A **second, unrelated MUD** broadcasts via `mudcast proxy` / `mudcast gateway` with zero changes to the central platform — validating that the protocol isn't Dark Pawns-specific. |
| **0.5 — Discovery (`mudcast.org`)** | Public directory (*Live Now*, *Clips*, *Supports MUDcast*), Google/Discord/GitHub OAuth, `/.well-known/mudcast.json` Ed25519 verification, homepage Watch → Play strip, and Haunted Paperback `darkpawns.org/live`. |
| **1.0 — Interoperability** | Published `MCSP v1` freeze + conformance test suite passed by independent producers, servers, and viewers; `evennia-mudcast`, C helper, Discord/OG clip preview cards, and signed hub federation. |
