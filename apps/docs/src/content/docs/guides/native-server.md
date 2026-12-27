---
title: "Advanced: Native Server SDK & GMCP"
description: Optional server-side Ed25519 session attestation, Go SDK integration, structural privacy filtering, and GMCP MUDcast 1.
---

> **Optional:** You do **not** need this page to list your MUD, display live badges, or let players broadcast via Mudlet/`mudcast proxy`. Start with [Get Listed & Add Live Badges](/docs/guides/mud-admins/) first.

This guide is for MUD developers who want **server-side structural privacy** (only output your server classifies as public leaves the game server) and **cryptographic `verified_mud: true` attestation**. Worked classification example: [`examples/native/capture.go`](../../../../../../examples/native/capture.go) — a fail-closed `Capture` dispatcher for one player's event loop that only emits `PublicRoom`/`PublicCombat` output (plus allowlisted vitals/decisions), never raw private text.

## The Capability Ladder (Authentication &ne; Privacy)

Every stream reports three independent capabilities:

| Capability | What It Proves | How It Is Earned |
|---|---|---|
| `verified_mud` | Stream genuinely originates from your MUD server | `/.well-known/mudcast.json` + Ed25519 session attestation verified by the hub |
| `privacy_mode` | `structural` (allowlist) vs `heuristic` (regex/ECHO) vs `none` | Native server output classification vs proxy/client capture |
| `delay_enforced` | A server/policy delay floor cannot be bypassed by the player | Hub enforces the highest applicable floor: well-known `policy.min_delay_sec`, attested `min_delay_sec`, listed policy, and the hub's own setting |

## 1. Generate an Ed25519 Signing Key (`mudcast keygen`)

Get `mudcast` from your hub's `/downloads/` page (see [Set Up Without Go](/docs/guides/setup/)) — players and MUD operators do not build it with Go. Then:

```bash
mudcast keygen --kid mudcast-2026-01
```

- **stdout** prints the `signing_keys` JSON array to paste into `/.well-known/mudcast.json`.
- **stderr** prints `MUDCAST_SIGNING_KEY=<base64url-32-byte-seed>` — store this in your server's environment or secrets manager (never commit it).

**Rotation:** generate a new key, publish the new `kid`+public key in `signing_keys` *alongside* the old one, deploy it, wait out the hub's well-known cache (5 minutes) and attestation clock-skew window (5 minutes), sign new sessions with the new `kid`, then remove the old key.

## 2. Sign Sessions with the Go SDK (`sdk/go`)

```go
priv, err := mudcast.ParseSigningKey(os.Getenv("MUDCAST_SIGNING_KEY"))
if err != nil {
	return nil, err
}

att := mudcast.SessionAttestation{
	Domain:          "yourmud.example",
	MUD:             "yourmud", // must match your well-known slug
	Character:       charName,
	BroadcasterType: "human",
	MinDelaySec:     90,
	IssuedAt:        time.Now().UTC(),
	KeyID:           "mudcast-2026-01",
}
if err := mudcast.SignAttestation(priv, &att); err != nil {
	return nil, err
}

meta := mudcast.StreamMeta{StreamID: streamID, SessionID: sessionID, MUD: "yourmud", Character: charName}
prod, err := mudcast.DialWSWithOptions(ctx, "wss://your-hub.example/v1/ingest", meta, mudcast.DialOptions{
	BearerToken: bearerToken,
	Attestation: &att,
})
```

Send bearer tokens only over `https`/`wss` (plaintext `http`/`ws` is loopback-only), never follow redirects with them, and derive the ingest URL from your configured hub base URL — do not hardcode a hosted hub. On disconnect, reconnect with the same `SessionID` and `DialOptions{ResumeFromSeq: prod.LastSeq(), ...}` so numbering continues above the hub's high-water mark.

## 3. Out-of-Band `GMCP MUDcast 1` Pairing

Never transmit Bearer tokens over Telnet. Instead, your MUD server runs the RFC 8628 device flow over HTTPS against your hub: `POST /v1/device/code` → send the player `MUDcast.PairCode {"code": <user_code>, "verify_url": <verification_uri from the hub response>, "expires_in": <seconds>}` (never substitute another hub's `/pair` URL; a client with no valid pair URL must not fall back) → poll `POST /v1/device/token` at the hub-returned `interval`, backing off on `slow_down`/`Retry-After` (`authorization_pending` keeps polling until `expires_in`; an expired code means the player starts pairing again) → connect to `wss://<your-hub>/v1/ingest` with the issued bearer token (Authorization header only). The player approves at the hub's pairing page, which shows the client-reported delay/privacy/clips/GMCP disclosure and may require sign-in if the hub requires auth. Revoke a token hub-side with `POST /v1/device/revoke` (SDK: `mudcast.RevokeDeviceToken`) — the hub stops its stream and disconnects the producer.

Players control streaming from the client via `GMCP MUDcast 1` (`MUDcast.Pair`, `MUDcast.Start`, `MUDcast.Mask {"mode":"map"|"blackout"|"none"}`, `MUDcast.Clip`, `MUDcast.Stop`). Native-mode `MUDcast.Panic` has **no acknowledgement** in GMCP MUDcast 1: it is a request only. Surface `MUDcast.Status` honestly (a `stopped` status does not confirm a purge) and check the watch page before resuming.
