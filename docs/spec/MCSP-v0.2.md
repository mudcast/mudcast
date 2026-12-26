# MUDcast — Architecture & Protocol Specification (v0.2 Draft)

> [!IMPORTANT]
> **Status:** Green light for prototyping (`MCSP v0.2` draft). **Protocol v1 freeze is intentionally held** until Milestone 0.4 (a second, unrelated MUD broadcasting independently) and Milestone 1.0 (conformance suite).
>
> **Core Architectural Principle:** The **MUDcast Protocol** is strictly independent of **MUDcast (`mudcast.org`)**. Anyone can build a competing directory, a standalone viewer, or a self-hosted streaming server without permission or lock-in.

**Domain:** `mudcast.org` · **GitHub Org:** `github.com/mudcast` · **License:** Apache-2.0 (code) / CC0-1.0 (protocol specs)

**Founding Ecosystem:**
- **Dark Pawns** (`darkpawns.org/live`) — Reference server implementation & flagship Haunted Paperback showcase (zero in-game commands; 100% R1/R2 faithful).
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
  - Late-joiner `init` snapshots (scrollback + `gmcp_published` + recent AI decisions)
  - Directory live metadata (current room/zone, active status, thumbnails)
  - Clips, bookmarks, markers, and reconnects
- **Why:** Prevents late-joiner / directory-preview leaks where a spectator discovers a player's *current* location while watching their 90-second-delayed feed.

---

## 4. Privacy, Consent & Anti-Sniping (Foundational Protocol Rules)

1. **Positive Classification First:** Wherever a game server supports it (Tier 1 / Native SDK), streaming uses an **allowlist** of publicly shareable output classes rather than a fragile blocklist. Legacy integrations (gateway / proxy) must explicitly declare `privacy_mode: "heuristic"` so broadcasters and viewers know the boundary.
2. **Filter Before Everything:** Privacy filtering runs *at the producer* before buffering, recording, snapshotting, or transmission. Filtered content never enters `mudcast-server`.
3. **Sensitive Input & Echo Handling:**
   - `stdin` (player keystrokes) is never captured by default.
   - Native SDK hard-gates output to `CON_PLAYING` and drops `Secret` entry prompts (login, creation, password change).
   - Gateway/proxy integrations pause ingest during `IAC WILL ECHO`..`IAC WONT ECHO` ([RFC 857](https://www.rfc-editor.org/rfc/rfc857)) plus prompt heuristics as defense-in-depth — explicitly documented as heuristic, not a universal password detector.
4. **Delay-Window Panic Button (`dp panic` / `##panic`):**
   - Immediately **purges the entire unpublished delay ring `[t_pub, t_now]`** on the hub and enters blackout mode until resumed.
   - If a streamer accidentally displays sensitive info on a 90-second delay, they have 90 seconds to wipe it before a single byte reaches viewers or clip storage.
5. **Two Masking Levels:**
   - **`dp mask` (Light):** Redacts `Room.Info` / map coordinates while keeping scrolling text flowing.
   - **`dp blackout` (Full):** Replaces both terminal output and GMCP state with a blackout state (prevents location leaks via room names, descriptions, NPCs, or navigation messages) without dropping the stream.
6. **Explicit Retention & Party Consent:**
   - Stream session headers declare `retention: { allow_clips: bool, allow_vod: bool }`.
   - Party-member communication (`gsay` / group chat) is excluded by default and treated separately (`include_party_chat: false` default) so non-consenting party members aren't broadcast without explicit opt-in.
7. **Hard Viewer Chat Boundary & Admin Kill-Switch:**
   - Viewer chat lives strictly on the web layer — never bridged into the MUD game world.
   - Verified MUD admins hold a kill-switch to revoke/unlist any stream claiming their MUD.

---

## 5. Identity, Auth & Zero-Secret-Over-Telnet Pairing

Dark Pawns (and other MUDs) do **not** need web SSO or user accounts.

### 5.1 Broadcaster Identity (Hub-Side)
- **Sign-in providers:** **Google**, **Discord**, and **GitHub** OAuth2/OIDC.
- **Unlisted Ephemeral Streams:** Allowed without an account (random 24h URL, never listed in public directory); public directory listing, persistent `/@handle` channels, and permanent clips require an account.

### 5.2 Server-Initiated Device Pairing ([RFC 8628](https://www.rfc-editor.org/rfc/rfc8628) — Zero Credentials Over Telnet)
Persistent bearer tokens must **never** be transmitted over an ordinary Telnet session ([RFC 6750](https://www.rfc-editor.org/rfc/rfc6750)). Instead:

1. Player triggers pairing via client-swallowed command (`dp live` in Mudlet → `GMCP MUDcast.Pair {}`, or "Go Live" in `/play`). **No secret is sent from client to MUD.**
2. **MUD server → Hub (HTTPS):** Server calls `POST https://mudcast.org/v1/device/code` and receives `{device_code, user_code: "K7P-9X2", verification_uri, interval, expires_in}`.
3. **MUD server → Client (GMCP):** Server sends `MUDcast.PairCode {"code":"K7P-9X2","verify_url":"https://mudcast.org/pair","expires_in":300}` (a short-lived, public display code).
4. **Broadcaster → Hub (Browser):** Broadcaster opens `mudcast.org/pair`, signs in (Google/Discord/GitHub), and approves `K7P-9X2`.
5. **MUD server → Hub (HTTPS):** Server polls `POST https://mudcast.org/v1/device/token` and receives a **narrowly scoped, session-bound (or revocable) ingest credential directly from the hub over TLS**.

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
Every stream declares `broadcaster_type: "human" | "ai"`. AI streams include optional `agent` metadata (`name`, `model`, `harness`, `goal`) and optional `"a"` decision-trace frames, with transparent **Human** / **AI Agent** badges and directory filters.

---

## 6. Wire Protocol (`MCSP v0.2` Draft) & `.mcast` Format

### 6.1 Simplified Wire Format
- **Transports:** WebSocket (`wss://<hub>/v1/ingest`, `wss://<hub>/v1/watch/<id>`) and HTTPS micro-batching (`POST /v1/ingest/batch`, ~250ms, enabling zero-dependency pure-Lua Mudlet `postHTTP()`).
- **Encoding:** **UTF-8 JSON only** ([RFC 8259](https://www.rfc-editor.org/rfc/rfc8259)) on the wire and in `.mcast` NDJSON files. Legacy encodings (e.g., Latin-1 / CP1252) are converted to UTF-8 at the producer boundary while preserving `"source_encoding": "latin1"` as metadata. (Binary/CBOR deferred unless measurements justify it.)

### 6.2 Terminal Capability Profiles
- **`basic` (v0.1–0.5 default):** ANSI SGR colors, scrolling text, prompts, line wrapping, bounded SGR-clean scrollback snapshots. Covers ~95% of MUDs cleanly without full VT emulation ambiguity.
- **`terminal` (optional extension):** Cursor movement, screen regions, fullscreen ASCII maps/bars, full VT state snapshots.

Negotiated explicitly during handshake (`"profiles": ["basic"]`).

### 6.3 Delivery, Ordering & Recovery Semantics (Required Before v1 Freeze)
Every ingest and viewer session enforces:
- **Handshake (`hello` / `welcome`):** Protocol version, capability profiles (`basic` | `terminal`), stream ID, session ID, max payload/snapshot limits.
- **Monotonic sequence numbers (`seq`):** Strictly increasing integer per `(stream_id, pane)`.
- **Batch idempotency (`batch_id`):** Every HTTPS batch carries a client-generated `batch_id` + `first_seq`..`last_seq`. Retried batches are deduplicated idempotently — two identical combat lines (`You hit the guard hard.`) with different `seq` are both rendered, while a retried HTTP POST with the same `seq` is silently acked.
- **Resumption:** Producers and viewers reconnect with `resume_from_seq`; hub either replays missed frames from the ring or sends a fresh delayed `init` snapshot if the gap exceeds retention.
- **Heartbeats & timeouts:** 15s ping/pong, 45s producer disconnect grace period (stream transitions to `reconnecting` before closing cleanly with `x`).
- **Backpressure & limits:** Hard caps on frame size (`32 KB`), sustained rate (`64 KB/s` per pane), snapshot size (`64 KB` gzipped), and slow-viewer drop/resync policy (if a viewer's outbound queue overflows, drop intermediate deltas and issue a fresh `init` snapshot).
- **Unknown frames & errors:** Structured `{code, message, retryable}` error frames; viewers ignore unknown optional frame codes cleanly.

### 6.4 Frame Vocabulary & `.mcast` Replay Format
Frames carry `[seq, dt_ms, code, payload, pane?]` (where `pane` defaults to `"main"`):
- `init` — Delayed `t_pub` snapshot: metadata, capabilities, `term`, `gmcp_published`, last 150 lines of SGR-clean scrollback, recent `"a"` agent decisions.
- `o` — Output text (UTF-8 with ANSI SGR).
- `g` — GMCP state update (`{"pkg": "Char.Vitals", "data": {...}}`).
- `m` — Marker / bookmark (`{"label": "...", "kind": "clip"|"chapter"}`).
- `r` — Resize (`"80x28"`).
- `a` — Optional AI decision trace (`{"choice": "...", "candidates": [...], "note": "..."}`).
- `s` — Stream state (`{"mask": "none"|"map"|"blackout", "delay_sec": 90}`).
- `p` — Panic purge notice (internal ingest control: wipes `[t_pub, t_now]` ring).
- `x` — End of stream (`{"reason": "stopped"|"disconnect"|"revoked"}`).

`.mcast` files store a JSON header line followed by delta-timestamped NDJSON frames (`asciicast v3` semantics) so clipping and trimming require zero timestamp rewriting.

### 6.5 `GMCP MUDcast 1` (Zero-Command Client ↔ Server Control)
Uses Telnet Option 201 (`IAC SB 201 ... IAC SE`), preserving Dark Pawns R1/R2:
- **Client → Server:** `MUDcast.Pair {}`, `MUDcast.Start {"delay_sec":90,"title":"...","allow_clips":true,"include_party_chat":false}`, `MUDcast.Clip {"seconds":60,"title":"..."}`, `MUDcast.Mask {"mode":"map"|"blackout"|"none"}`, `MUDcast.Panic {}`, `MUDcast.Stop {}`.
- **Server → Client:** `MUDcast.PairCode {"code":"K7P-9X2","verify_url":"https://mudcast.org/pair","expires_in":300}`, `MUDcast.Status {"state":"live"|"reconnecting"|"stopped","url":"...","effective_delay_sec":90}`, `MUDcast.ClipCreated {"url":"..."}`.

---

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

## 8. Milestone-Driven Roadmap (0.1 → 1.0)

| Milestone | Acceptance Criterion |
|---|---|
| **0.1 — First Light** | **Pippin (Pawn)** broadcasts over `MCSP v0.2` (`basic` profile) to a standalone browser viewer (`@mudcast/player`) through a self-hosted Go `mudcast-server`. |
| **0.2 — Human Broadcasting** | Zach pairs Mudlet on Dark Pawns via RFC 8628 server-to-hub flow (zero credentials over Telnet), goes live (`dp live`), tests `dp mask`, `dp blackout`, `dp panic`, and `dp stop` with zero R1/R2 regressions. |
| **0.3 — Replay & Delay Consistency** | A spectator joins late, sees exact `t_pub`-delayed scrollback + GMCP + AI state (zero future leak), rewinds DVR, and shares a `.mcast` clip with clean retention controls. |
| **0.4 — Independence** | A **second, unrelated MUD** broadcasts via `mudcast proxy` / `mudcast gateway` with zero changes to the central platform — validating that the protocol isn't Dark Pawns-specific. |
| **0.5 — Discovery (`mudcast.org`)** | Public directory (*Live Now*, *Clips*, *Supports MUDcast*), Google/Discord/GitHub OAuth, `/.well-known/mudcast.json` Ed25519 verification, homepage Watch → Play strip, and Haunted Paperback `darkpawns.org/live`. |
| **1.0 — Interoperability** | Published `MCSP v1` freeze + conformance test suite passed by independent producers, servers, and viewers; `evennia-mudcast`, C helper, Discord/OG clip preview cards, and signed hub federation. |
