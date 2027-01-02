---
title: Self-Hosting Guide
description: Run mudcast-server offline or independently as a single Go binary, distroless Docker container, or resource-capped systemd service — with an explicit outbound-network inventory and data-survival notes.
---

You can run your own hub. It collects no analytics. It sends no telemetry.

It can still make outbound connections. The list below shows when. Read it before you expose the hub to the internet. Then decide what to allow.

---

## Before you start

Pick the route first. Each route needs different tools.

- **Try the binary on your own machine.** You need Go. Use the version in `go.mod`. You also need `git` if you clone the repo.
- **Build the packaged site.** You need Go, Node 20 or later, `npm`, and `make`.
- **Run the full release check.** You need Python 3 and Chrome or Chromium as well. `make release` also runs browser checks. The Makefile notes Node 22 for those checks.
- **Run in Docker.** You need Docker on a Linux host. The build uses Node and Go builder images. See the [deploy runbook](https://github.com/mudcast/mudcast/blob/main/deploy/README.md).
- **Run on a server.** You need `systemd` and Caddy. Or you need Docker and Caddy. You also need `openssl` to make a session secret. You need `curl` to test the operator socket.

You do not need all of these for a local tryout. Start with Option 1 below.

---

## Option 1: Single Go Binary

This is the quick local tryout. The server stores its directory in `data/directory.json`. It stores clips as `.mcast` NDJSON files under `data/clips/`.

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

Run the commands from the repo root. The paths are relative.

The command above serves the viewer in `web/`. Open `http://127.0.0.1:8787` in your browser.

This local tryout is fine for one machine. It is not the packaged site.

Before you expose the hub beyond loopback, put it behind a TLS-terminating proxy. Caddy is one choice. Nginx is another. `cloudflared` is another.

Forward WebSocket upgrades. The paths are `/v1/ingest` and `/v1/watch/*`.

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
| `-declaration-interval` | `24h` | Recheck listed MUDs at `/.well-known/mudcast.json` (`0` disables). Three failures flag a listing for human review. |
| `-webhooks-file` | *(empty)* | Optional JSON file of outbound webhook configurations |
| `-max-streams` | `12` | Most resident streams at once. This count includes retained histories. |
| `-production` | `false` | Production mode. See the next section for what it requires. |
| `-trusted-proxy` | *(empty)* | One trusted proxy IP. The hub trusts forwarded client headers only from this IP. |
| `-read-only` | `false` | Close public writes with `503`. Reads and health checks keep working. |
| `-clip-saves` | `true` | Set to `false` to refuse new saved clips with `403 clips_disabled`. |

### Production mode

Use the packaged site for a public hub. The packaged site includes the docs and the pairing page.

1. Build and test the full site. Run `make release`. See the tool list above. A full release needs Python 3 and Chrome or Chromium.
2. Serve `dist/web` at `/`. Serve `dist/packages` at `/packages/`.
3. Set `-production` only when every item below is ready. The hub will not start without them.

Production mode requires all of these:

- `-trusted-proxy` with one proxy IP
- `-public-url` with an HTTPS origin
- `-require-auth`
- At least one OAuth provider. Both the client ID and the client secret must be set.
- `MUDCAST_SESSION_SECRET` with at least 32 bytes of randomness. Keep the same value across restarts.

Set up your proxy like this:

- Overwrite `X-Forwarded-For`. Send one client IP. Do not append to a client value.
- Set `X-Forwarded-Proto` to `https`.

The default stream limit is 12. The count includes retained histories. Test a larger value against your own memory budget first.

### Outbound Network Inventory

The hub makes **no** telemetry or analytics calls. It does, however, make these outbound connections — all operator-controllable:

| Outbound connection | Triggered by | How to disable |
|---|---|---|
| Telnet MSSP crawl (Option 70) of listed MUDs | `-mssp-interval` (default `0`) | `-mssp-interval 0` |
| Daily `/.well-known/mudcast.json` recheck of listed MUDs | `-declaration-interval` (default `24h`) | `-declaration-interval 0` |
| `/.well-known/mudcast.json` fetch to a MUD's domain | `POST /v1/muds/verify` or a producer presenting an attestation | Don't call verify. Don't accept attestations from untrusted producers. |
| OAuth2 token/userinfo calls | Sign-in via configured providers | Don't configure OAuth providers |
| Outbound webhook deliveries | `-webhooks-file` configured or `MUDCAST_DISCORD_WEBHOOK_URL` set | Don't pass `-webhooks-file`. Leave the Discord webhook variable unset. |

`-mssp-interval 0` disables only the MSSP crawler. Verification fetches are separate. OAuth is separate. Webhooks are separate.

For an air-gapped hub, do all of these:

- Run with `-mssp-interval 0`.
- Run with `-declaration-interval 0`.
- Configure no OAuth providers.
- Pass no webhooks file. Leave `MUDCAST_DISCORD_WEBHOOK_URL` unset.
- Do not trigger verification.

Then test the result. Block egress for the service user in your firewall. Check the logs. Do not trust the flags alone.

### Optional OAuth2+PKCE Login (Google / Discord / GitHub)

Use OAuth when your public hub needs broadcaster accounts. Set any combination of these variables. Both values are required for each provider you enable.

You can run a private or local hub without OAuth. It will have no sign-in step. A hub with no provider cannot offer unlisted streams on the hosted terms. Production mode will not start without a provider.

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

Use this route for a hub other people will use.

1. Build on a build machine. You need Go, Node 20 or later, `npm`, and `make`. Run `make release` for the full check. Or run `make site` and `make server` to build only.
2. Copy the result to the server. The site files are `dist/web` and `dist/packages`. The binary is `dist/bin/mudcast-server`.
3. Pick one server setup. Use `systemd` with Caddy. Or use Docker with Caddy on a Linux host. Follow the [installation and recovery runbook](https://github.com/mudcast/mudcast/blob/main/deploy/README.md) for the exact files.

The Docker image expects the host network on Linux. It also expects a loopback reverse proxy.

The systemd unit creates a dynamic service account. It also creates a private operator socket.

Test before you open ingest. Check `/readyz`. Check `/pair`. Check `/docs/`. Then run a real pairing.

## What Survives a Restart

| State | Location | Survives restart? |
|---|---|---|
| MUD directory listings | `<data-dir>/directory.json` | Yes |
| Saved `.mcast` clips | `<data-dir>/clips/` | Yes |
| MSSP crawl results, player counts | `directory.json` | Yes |
| RFC 8628 pairing grants & Bearer ingest tokens | In memory only | **No — broadcasters must re-pair** after a restart |
| OAuth login sessions | Signed with `MUDCAST_SESSION_SECRET` | Yes only if the secret is set and stable. A new secret ends every session. |
| Live delay rings and in-flight streams | In memory only | **No** — live streams end and unpublished frames are lost |

## Backup, Restore & Deletion

**Back up first.** Stop the service so you get a clean copy. With `systemd`, run `systemctl stop mudcast-server`. Then copy the whole `-data-dir`. Keep the directory file and the clips together. Test a restore on a second instance before you rely on the backup.

**Restore.** Replace the data directory contents. Restart the hub. Directory rows and clips return as saved.

**Hide a listing.** Use the private operator socket in production. Send `POST /muds/{slug}/hide`. See the [runbook](https://github.com/mudcast/mudcast/blob/main/deploy/README.md) for the full command. The record stays in `directory.json`. The MUD delay floor stays in force. The stop list stays in force. The client-stream switch stays in force.

**Delete a listing for good.** Use the operator socket in production. You can do this while `-read-only` is on. Send `DELETE /muds/{slug}?confirm=SLUG&by=NAME`. Pass `confirm` equal to the slug. This removes the record from `directory.json`. It clears the cached verification document. It releases the slug and the domain binding. It also releases the MUD policy. A later verification files a fresh `pending` record. Back up first if you need an offline copy. See the runbook for exact status codes.

**Delete a clip.** Use the private operator socket in production. See the runbook for the full command.

**Know the limit.** You cannot recall copies shared outside the hub. This includes Discord embeds. It includes downloaded `.mcast` files. Treat any published clip as kept by third parties.

**Retention.** Clips default to 500 items. They default to 1 GiB of media. They default to 30 days. The hub checks on save and hourly. Without VOD permission, only the last 60 seconds are eligible. Use the operator socket to remove a clip at once. Purge CDN copies yourself.
