---
title: "Advanced: Native Server SDK & GMCP"
description: Optional server-side Ed25519 session attestation, Go SDK integration, structural privacy filtering, and GMCP MUDcast 1.
---

> **Optional:** You do **not** need this page to list your MUD, display live badges, or let players broadcast via Mudlet/`mudcast proxy`. Start with [Get Listed & Add Live Badges](/docs/guides/mud-admins/) first.

This guide is for MUD developers who want **server-side structural privacy** (only output your server classifies as public leaves the game server) and **cryptographic `verified_mud: true` attestation**. Worked classification example: [`examples/native/capture.go`](https://github.com/mudcast/mudcast/blob/main/examples/native/capture.go) — a fail-closed `Capture` dispatcher for one player's event loop that only emits `PublicRoom`/`PublicCombat` output (plus allowlisted vitals/decisions), never raw private text. [`examples/native/session.go`](https://github.com/mudcast/mudcast/blob/main/examples/native/session.go) is the lifecycle half. It holds pairing, reconnect, and attestation helpers for the same producer. Both files have tests in the same package.

## What a native port actually requires

There are two jobs. A **codebase maintainer** adds the server adapter once. An **operator running that build** configures a trusted hub and the local policy. Publishing a directory record cannot add missing server code.

Start with one signed-in test character and a hub on loopback. Keep chat, clips and announcements off. Aim to pass these checks before adding more event types. For a first pass, success is narrow. One room change reaches a second viewer. Nothing private reaches the wire.

| Hook | Implementation | Proof |
|---|---|---|
| Session | Accept a GMCP request only for the active playing character after consent. Keep device polling off the game loop. | A request at the login prompt never starts capture. A player can cancel pairing. |
| Output | Select a typed, viewer-visible room observation and a few numeric vitals. Never mirror the socket or parse arbitrary output to declare structural privacy. | A room change reaches a second viewer. A synthetic tell and an unknown output type do not. |
| Privacy | Enforce the delay, suppress location at the source while masked, and stop capture immediately on panic. | A fresh viewer cannot retrieve a pending marker. Require a hub acknowledgement before reporting a successful purge. |
| Cleanup | Bind the broadcaster to one character session. Stop on logout, character change or loss of the controlling connection. | A second character on the same connection cannot inherit the stream. |

For a custom client, a button can send the same GMCP request as a local alias. With a native adapter, **only the server** sends MCSP to the hub. Running a client broadcaster at the same time can produce a second stream with different privacy guarantees.

For a C or C++ game, one option is a local companion process that owns the hub connection. Give it a private, authenticated channel and send only typed events the game has already approved. The universal Telnet proxy cannot provide that classification. The bundled Go example runs in-process. A companion process is a design option, not a bundled example. No drop-in CircleMUD server adapter is bundled.

**Dark Pawns example.** The reference work uses an opt-in GMCP module and keeps streaming controls out of the game command parser. Its server integration is a development candidate. No Dark Pawns server module is included in this repository. The generic Mudlet package uses a different path and can work without the server module. No independent port is implied.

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

The snippet below is a fragment. It assumes your imports, `ctx`, `bearerToken`, `streamID`, `sessionID`, and `charName` already exist in your session code.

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

meta := mudcast.StreamMeta{
	StreamID: streamID, SessionID: sessionID, MUD: "yourmud", Character: charName,
	Capabilities: mudcast.Capabilities{PrivacyMode: mudcast.PrivacyStructural, Profiles: []string{mudcast.ProfileBasic}},
}
prod, err := mudcast.DialWSWithOptions(ctx, "wss://your-hub.example/v1/ingest", meta, mudcast.DialOptions{
	BearerToken: bearerToken,
	Attestation: &att,
})
```

Send bearer tokens only over `https`/`wss` (plaintext `http`/`ws` is loopback-only), never follow redirects with them, and derive the ingest URL from your configured hub base URL — do not hardcode a hosted hub. On disconnect, reconnect with the same `SessionID` and `DialOptions{ResumeFromSeq: prod.LastSeq(), ...}` so numbering continues above the hub's high-water mark. Declare `structural` only when your dispatcher really allowlists classified output. Attestation alone does not earn it.

## 3. Out-of-Band `GMCP MUDcast 1` Pairing

Never transmit Bearer tokens over Telnet. Your MUD server runs the RFC 8628 device flow over HTTPS against your hub.

1. Call `POST /v1/device/code`.
2. Send the player `MUDcast.PairCode {"code": <user_code>, "verify_url": <verification_uri from the hub response>, "expires_in": <seconds>}`. Use the hub's `verification_uri` exactly. Never substitute another hub's `/pair` URL. A client with no valid pair URL must not fall back.
3. Poll `POST /v1/device/token` at the hub-returned `interval`. Back off on `slow_down` and on `Retry-After`. Keep polling on `authorization_pending` until `expires_in`. An expired code means the player starts pairing again.
4. Connect to `wss://<your-hub>/v1/ingest` with the issued bearer token. Send it in the Authorization header only.

The player approves at the hub's pairing page. The page shows the client-reported delay, privacy, clips, and GMCP disclosure. It may require sign-in if the hub requires auth. Revoke a token hub-side with `POST /v1/device/revoke` (SDK: `mudcast.RevokeDeviceToken`). The hub stops its stream and disconnects the producer.

Players control streaming from the client via `GMCP MUDcast 1` (`MUDcast.Pair`, `MUDcast.Start`, `MUDcast.Mask {"mode":"map"|"blackout"|"none"}`, `MUDcast.Clip`, `MUDcast.Stop`). Native-mode `MUDcast.Panic` has **no acknowledgement** in GMCP MUDcast 1. It is a request only. Show `MUDcast.Status` as it is. A `stopped` status does not confirm a purge. A quiet watch page does not confirm one either. The watch page only shows published output. Report panic as requested, not confirmed, unless your native producer got the hub's `p` acknowledgement.
