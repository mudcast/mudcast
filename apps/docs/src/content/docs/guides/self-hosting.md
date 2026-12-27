---
title: Self-Hosting Guide
description: Run mudcast-server offline or independently as a single Go binary, distroless Docker container, or resource-capped systemd service — with an explicit outbound-network inventory and data-survival notes.
---

MUDcast is built to be **100% self-hostable** with zero lock-in and **zero hidden telemetry**: the hub collects no analytics and sends no telemetry anywhere. It is *not* automatically free of all outbound connections, though — the sections below list exactly when it reaches the network, so you can decide what to allow.

---

## Option 1: Single Go Binary

`mudcast-server` is a stdlib-first Go server that stores its directory in an atomic JSON file (`data/directory.json`) and clips as `.mcast` NDJSON files under `data/clips/`.

```bash
git clone https://github.com/mudcast/mudcast.git
cd mudcast
go build -trimpath -ldflags="-s -w" -o mudcast-server ./cmd/mudcast-server

./mudcast-server \
  -addr 127.0.0.1:8787 \
  -public-url https://live.example.com \
  -min-delay 30 \
  -data-dir ./data \
  -web-dir ./web \
  -packages-dir ./packages
```

The command above serves the zero-build viewer from `web/index.html`; open `http://127.0.0.1:8787` locally. Put it behind a TLS-terminating proxy (Caddy, Nginx, `cloudflared`) before exposing it beyond loopback — WebSocket upgrades must be forwarded for `/v1/ingest` and `/v1/watch/*`.

### Server Flags

| Flag | Default | Description |
|---|---|---|
| `-addr` | `127.0.0.1:8787` | HTTP listen address |
| `-public-url` | *(empty)* | Public base URL for `verification_uri`, watch links, and OAuth callbacks |
| `-min-delay` | `0` | Hub-wide minimum enforced publication delay floor (seconds). Use ≥ 30 for anything shared. |
| `-require-auth` | `false` | Require Bearer token authentication on `/v1/ingest` and `/v1/ingest/batch` |
| `-data-dir` | `data` | Persistent directory store (`directory.json`) and saved `.mcast` clips |
| `-web-dir` | `web` | Static web directory served at `/` |
| `-packages-dir` | `packages` | Zero-build ES Modules served at `/packages/` |
| `-mssp-interval` | `0` | Background Telnet MSSP crawl interval (`0` disables crawling) |
| `-webhooks-file` | *(empty)* | Optional JSON file of outbound webhook configurations |

### Production mode

Use `make release` to assemble and test the complete site. Serve `dist/web` and `dist/packages`. The `-production` flag requires a trusted proxy IP, an HTTPS public origin, `-require-auth`, a configured OAuth provider and a persistent random session secret of at least 32 bytes. Configure the proxy to overwrite X-Forwarded-For with one client IP and set X-Forwarded-Proto to https. The default limit is 12 resident streams including retained sessions. Test larger values against your own memory budget.

### Outbound Network Inventory

The hub makes **no** telemetry or analytics calls. It does, however, make these outbound connections — all operator-controllable:

| Outbound connection | Triggered by | How to disable |
|---|---|---|
| Telnet MSSP crawl (Option 70) of listed MUDs | `-mssp-interval` (default `0`) | `-mssp-interval 0` |
| `/.well-known/mudcast.json` fetch to a MUD's domain | `POST /v1/muds/verify` or a producer presenting an attestation | Don't call verify; don't accept attestations from untrusted producers |
| OAuth2 token/userinfo calls | Sign-in via configured providers | Don't configure OAuth providers |
| Outbound webhook deliveries | `-webhooks-file` configured | Don't pass `-webhooks-file` |

`-mssp-interval 0` **only** disables the MSSP crawler — verification fetches, OAuth, and webhooks are independent. For a genuinely air-gapped hub, run with `-mssp-interval 0`, no OAuth providers, no webhooks file, and don't trigger verification — and ideally verify with a network-denied environment (firewall egress for the service user) rather than trusting flags alone.

### Optional OAuth2+PKCE Login (Google / Discord / GitHub)

For public hubs that want persistent broadcaster accounts, set any combination of these environment variables (all optional — hubs run cleanly without OAuth for unlisted/private use):

```bash
export MUDCAST_SESSION_SECRET="$(openssl rand -hex 32)"

# Enable any provider(s) you want:
export MUDCAST_GOOGLE_CLIENT_ID="..."
export MUDCAST_GOOGLE_CLIENT_SECRET="..."
export MUDCAST_DISCORD_CLIENT_ID="..."
export MUDCAST_DISCORD_CLIENT_SECRET="..."
export MUDCAST_GITHUB_CLIENT_ID="..."
export MUDCAST_GITHUB_CLIENT_SECRET="..."
```

Callback URLs follow `<public-url>/auth/{google|discord|github}/callback`.

---

## Deploy the packaged service

Follow the [installation and recovery runbook](https://github.com/mudcast/mudcast/blob/main/deploy/README.md) for the production Docker image, systemd unit and Caddy proxy. The image expects the host network on Linux with a loopback reverse proxy. The systemd unit creates a dynamic service account and a private operator socket. Test `/readyz`, `/pair`, `/docs/` and a real pairing before opening ingest.

## What Survives a Restart

| State | Location | Survives restart? |
|---|---|---|
| MUD directory listings | `<data-dir>/directory.json` | Yes |
| Saved `.mcast` clips | `<data-dir>/clips/` | Yes |
| MSSP crawl results, player counts | `directory.json` | Yes |
| RFC 8628 pairing grants & Bearer ingest tokens | In memory only | **No — broadcasters must re-pair** after a restart |
| OAuth login sessions | Signed with `MUDCAST_SESSION_SECRET` | Yes **only if** the secret is set and stable; ephemeral secrets invalidate every session |
| Live delay rings and in-flight streams | In memory only | **No** — live streams end and unpublished frames are lost |

## Backup, Restore & Deletion

- **Backup:** stop the service (`systemctl stop mudcast-server`) for a consistent snapshot, then copy the whole `-data-dir` (directory + clips together). Test restoring on a second instance before relying on it.
- **Restore:** replace the data directory contents and restart. Directory rows and clips return exactly as saved.
- **Deletion:** in production, delete a clip through the private operator socket (see the [runbook](https://github.com/mudcast/mudcast/blob/main/deploy/README.md)). To remove a MUD listing, stop the service, back up, and edit `directory.json`. Note the limits of removal: `.mcast` files and clip cards that were already shared externally (Discord embeds, downloaded copies) cannot be recalled — treat any published clip as potentially retained by third parties.
- **Retention** — Clips default to 500 items, 1 GiB of media and 30 days. The service checks on save and hourly. Without VOD permission only the last 60 seconds are eligible. Use the private operator socket for immediate removal. Invalidate any CDN copies separately.
