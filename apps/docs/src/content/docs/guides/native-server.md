---
title: "Advanced: Native Server SDK & GMCP"
description: Optional server-side Ed25519 session attestation, Go SDK integration, structural privacy filtering, and GMCP MUDcast 1.
---

> **Optional:** You do **not** need this page to list your MUD, display live badges, or let players broadcast via Mudlet/`mudcast proxy`. Start with [Get Listed & Add Badges (60 Seconds)](/guides/mud-admins/) first.

This guide is for MUD developers who want **server-side structural privacy** (guaranteed suppression of tells, passwords, and staff channels before text leaves the game server) and **cryptographic `verified_mud: true` attestation**.

## The Capability Ladder (Authentication &ne; Privacy)

Every stream reports three independent capabilities:

| Capability | What It Proves | How It Is Earned |
|---|---|---|
| `verified_mud` | Stream genuinely originates from your MUD server | `/.well-known/mudcast.json` + Ed25519 session attestation |
| `privacy_mode` | `structural` (allowlist) vs `heuristic` (regex/ECHO) vs `none` | Native server output classification vs proxy/client capture |
| `delay_enforced` | A server/policy delay floor cannot be bypassed by the player | Hub enforces `max(policy.min_delay_sec, attestation.min_delay_sec)` |

## 1. Generate an Ed25519 Signing Key (`mudcast keygen`)

```bash
mudcast keygen --kid mudcast-2026-01
```

- **stdout** prints the `signing_keys` JSON array to paste into `/.well-known/mudcast.json`.
- **stderr** prints `MUDCAST_SIGNING_KEY=<base64url-32-byte-seed>` — store this in your server's environment or secrets manager (never commit it).

## 2. Sign Sessions with the Go SDK (`sdk/go`)

```go
priv, err := mudcast.ParseSigningKey(os.Getenv("MUDCAST_SIGNING_KEY"))
if err != nil {
	return nil, err
}

att := mudcast.SessionAttestation{
	Domain:          "yourmud.example",
	MUD:             "yourmud",
	Character:       charName,
	BroadcasterType: "human",
	MinDelaySec:     90,
	IssuedAt:        time.Now().UTC(),
	KeyID:           "mudcast-2026-01",
}
if err := mudcast.SignAttestation(priv, &att); err != nil {
	return nil, err
}

prod, err := mudcast.DialWSWithOptions(ctx, "wss://mudcast.org/v1/ingest", meta, mudcast.DialOptions{
	BearerToken: bearerToken,
	Attestation: &att,
})
```

## 3. Out-of-Band `GMCP MUDcast 1` Pairing

Never transmit Bearer tokens over Telnet. Instead, your MUD server runs the RFC 8628 device flow over HTTPS (`POST /v1/device/code` → show the player their short `user_code` and `https://mudcast.org/pair` link → poll `POST /v1/device/token` → connect to `wss://mudcast.org/v1/ingest`). Players control masking (`map`, `blackout`), `panic`, `clip`, and `stop` via `GMCP MUDcast 1` commands.
