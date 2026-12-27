# Deploying MUDcast

MUDcast is protocol-independent and single-binary friendly. You can run the official `mudcast.org` production stack or self-host a hub for your own MUD community using either systemd + Caddy or Docker.

Everything the hub serves comes from one static release tree built by `make site`:

| Path on the hub | Source | Built by |
|---|---|---|
| `/`, `/v1/*`, `/auth/*` | Svelte app (`apps/web`) plus the Go API | `make web` |
| `/pair` | `web/pair.html` (RFC 8628 pairing) | `make stage` |
| `/docs/…` | Astro + Starlight (`apps/docs`, base `/docs/`) | `make docs` |
| `/packages/…` | `@mudcast/core`, `@mudcast/player` (zero-build ES modules) | `make stage` |
| `/sample.mcast` | Operator-supplied replay (`apps/web/public/sample.mcast`) | Vite copies `public/` |

`make stage` writes `dist/web/` and `dist/packages/` separately and fails if any `/docs/` link does not resolve.

---

## 0. Build and verify the release (any machine with Go and Node 20+)

```bash
make release        # check + site + server + smoke
```

`make smoke` boots the built binary with the production flag set and probes `/`, `/pair`, `/docs/`, `/packages/…`, `/v1/streams` (with CORS), `/v1/ingest` (no CORS) and `/sample.mcast`.

---

## 1. Production Deployment (`mudcast.org`: systemd + Caddy)

### Install the release

```bash
make release
sudo install -m 0755 dist/bin/mudcast-server /usr/local/bin/mudcast-server
sudo install -d -m 0755 /opt/mudcast /opt/mudcast/scripts /etc/mudcast
sudo cp -r dist/web dist/packages /opt/mudcast/
sudo install -m 0755 scripts/preflight-env.sh /opt/mudcast/scripts/preflight-env.sh
```

Keep the previous `/usr/local/bin/mudcast-server` and `/opt/mudcast/{web,packages}` until the new release passes `make smoke` on the host. Rollback is copying them back.

### Configure secrets and OAuth

```bash
sudo cp deploy/mudcast.env.example /etc/mudcast/mudcast.env
sudo chmod 0600 /etc/mudcast/mudcast.env
sudo $EDITOR /etc/mudcast/mudcast.env
```

- `MUDCAST_SESSION_SECRET` must be at least 32 bytes. Generate it with `openssl rand -hex 32`.
- Configure at least one OAuth provider, with both client ID and secret set.
- Register callback URLs that match `-public-url https://mudcast.org`: `/auth/{google,discord,github}/callback`.
- Google sign-in requests only `openid profile`. The public broadcaster name is a pseudonym (`google_` plus 24 hex characters) derived from the account ID with `MUDCAST_SESSION_SECRET`. Keep the secret stable and private: rotating it ends sessions and renames every Google broadcaster.

The unit's `ExecStartPre` runs `scripts/preflight-env.sh`. The hub refuses to start with a blank, short or placeholder secret, or with no OAuth provider.

Pairing grants are held in memory. Restarting the hub invalidates in-flight device pairings, so broadcasters must re-pair. Login sessions survive a restart because they are signed with the persistent secret.

### Sign-out, session revocation and avatars

- Signing out revokes that session on the server, so a copied cookie stops working too. Other sessions for the same account stay signed in until they expire, at most 24 hours after sign-in.
- Revocations are stored in `revoked-sessions.json` in the data directory (`/var/lib/mudcast`, or `/data` in Docker). Keep it with the data when you move or restore the hub. Restoring an older copy, or deleting the file, revives signed-out sessions until they expire. A release without revocation ignores the file, so a rollback does too.
- The hub refuses to start if the file is unreadable or corrupt. If a logout cannot be saved, it returns HTTP 500 and logs `logout:`. Fix the data directory, then have the user sign out again; until then a restart would revive that session.
- Run one hub process per data directory. Revocations are not shared between replicas.
- To end **all** sessions, for example after suspected cookie theft, set a new `MUDCAST_SESSION_SECRET` and restart. This also renames every Google broadcaster.
- Signing out does not revoke broadcaster tokens issued by device pairing, or stop a live stream. Use the emergency stop below.
- Only `https:` avatar URLs of at most 2048 bytes, without embedded credentials, are used. Others are dropped and sign-in still succeeds. Viewers' own browsers load the avatar directly from that URL.

### Enable the service and Caddy

```bash
sudo cp deploy/mudcast-server.service /etc/systemd/system/mudcast-server.service
sudo systemctl daemon-reload
sudo systemctl enable --now mudcast-server
sudo systemctl status mudcast-server
sudo cp deploy/Caddyfile /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

The unit's flags are written out in `ExecStart`:

`-production -require-auth -min-delay 30 -mssp-interval 0 -max-streams 12 -public-url https://mudcast.org -trusted-proxy 127.0.0.1`

- `-mssp-interval 0` disables background Telnet MSSP crawling only. It does not stop outbound requests made for `/.well-known/mudcast.json` verification or webhooks, so do not describe the hub as making no outbound connections.
- `-trusted-proxy 127.0.0.1` makes the hub trust `X-Forwarded-For` only from the loopback Caddy. The `Caddyfile` overwrites that header with the real remote address.
- Prelaunch hold (`-read-only`, default off; the shipped unit and image do not pass it): add `-read-only` to `ExecStart` (repeat the full flag set above, `systemctl daemon-reload`, restart) or to the Docker arguments to close public writes with one switch. New ingest (`GET /v1/ingest`, `POST /v1/ingest/batch`), clip creation (`POST /v1/streams/{id}/clips`), MUD verification (`POST /v1/muds/verify`), and device pairing (`POST /v1/device/*`, `GET /v1/device/lookup`) then answer `503` with no CORS grant, while reads (`GET /v1/streams*`, `/v1/watch/*`, `/packages/*`, static preview), health (`GET /readyz`), revocation (`POST /v1/device/revoke`, `POST /auth/logout`), and the operator socket below keep working. Restart without `-read-only` to reopen writes. It gates new requests only — already-established WebSocket connections, MSSP crawling (`-mssp-interval`), and webhooks for existing streams are unaffected; stop the service or the stream (below) for a full shutdown.
- Clip saves off (`-clip-saves`, default on; the shipped unit and image do not pass it): add `-clip-saves=false` as above to refuse new saved clips while everything else keeps working. `POST /v1/streams/{id}/clips` then answers `403` with code `clips_disabled` (non-retryable, no CORS grant) and persists nothing — the same refusal a player already understands when a stream forbids clips. Existing saved clips, clip reads/cards/downloads, the published export (`GET /v1/streams/{id}/clip.mcast`), ingest and pairing are unaffected: this switch closes persistence of new clips only. Restart without `-clip-saves=false` to reopen saves. If both `-read-only` and `-clip-saves=false` are set, the read-only hold is checked first and clip creation answers `503 read_only`. Prefer `-clip-saves=false` over `MUDCAST_CLIP_MAX_COUNT=0`, which the hub reports as a misleading `413 clip_too_large`. Keep saves off until public clip saves are ready (for example throughout rehearsal), even while ingest is open.

Persistent directory data and saved clips live in `/var/lib/mudcast` (managed by `StateDirectory=mudcast`).

### Resource isolation

The unit runs under cgroup v2 limits (`MemoryMax=512M`, `CPUQuota=50%`, `Nice=10`) so a burst of viewers cannot starve co-located MUD servers.

### Cloudflare Tunnel or proxied DNS

1. Keep the hub on loopback (`-addr 127.0.0.1:8787`). In production, do not point `cloudflared` straight at it: Cloudflare appends to a visitor's `X-Forwarded-For`, and the hub rejects address chains (HTTP 400). Put a local reverse proxy between them that derives the client IP from the authenticated hop and **overwrites** the header with that single address.
2. Keep WebSockets enabled in the Cloudflare zone. That proxy must also preserve the public `Host` and send `X-Forwarded-Proto: https`, or the hub rejects the request (HTTP 403). The sample `Caddyfile` sends `{scheme}`, which is `http` behind a plain-HTTP tunnel.
3. Set `-public-url` to your public HTTPS origin, so clip cards and pairing URLs advertise it.
4. Webhooks are optional. Configure `-webhooks-file` or `MUDCAST_DISCORD_WEBHOOK_URL` in the env file. They fire only at `t_pub`.

---

## 2. Container Deployment (Docker / OCI)

Build the image from the repository root. The build runs `make site` in a Node stage and `go build` in a Go stage, then copies both into a distroless nonroot runtime.

```bash
make docker          # or: docker build -t mudcast/mudcast:local .
```

On the Docker host, create the env file and fill it in as described in "Configure secrets and OAuth" above (no systemd install is needed). Install Caddy with `deploy/Caddyfile`, as in section 1.

```bash
sudo install -d -m 0755 /etc/mudcast
sudo install -m 0600 deploy/mudcast.env.example /etc/mudcast/mudcast.env   # first install only
sudo $EDITOR /etc/mudcast/mudcast.env
```

Docker reads `--env-file` values literally, so do not quote them. Run on the host network (Linux) so Caddy's loopback connection reaches the hub with a `127.0.0.1` source address, which `-trusted-proxy` requires:

```bash
sudo docker run -d \
  --name mudcast \
  --restart unless-stopped \
  --network host \
  -v mudcast-data:/data \
  --env-file /etc/mudcast/mudcast.env \
  mudcast/mudcast:local
```

The image's `CMD` carries the same production flag set as the unit. The image contains no secret; `MUDCAST_SESSION_SECRET` must come from `--env-file` at run time.

Arguments after the image name **replace the whole `CMD`**; they are not merged. To change one flag, repeat all of them, or you will silently lose `-production` and the data and web paths. For your own domain:

```bash
sudo docker run -d --name mudcast --restart unless-stopped --network host \
  -v mudcast-data:/data --env-file /etc/mudcast/mudcast.env \
  mudcast/mudcast:local \
  -addr 127.0.0.1:8787 -data-dir /data -web-dir /app/web -packages-dir /app/packages \
  -production -require-auth -min-delay 30 -mssp-interval 0 -max-streams 12 \
  -public-url https://live.examplemud.org -trusted-proxy 127.0.0.1
```

To upgrade, rebuild the image, then `sudo docker stop mudcast && sudo docker rm mudcast` and run it again with the same volume and env file.

Without `--network host`, the proxy's packets arrive from the Docker bridge address, not from `127.0.0.1`, so the production hub rejects every request with HTTP 403.

---

## 3. Self-Hosting a Hub for Your Own MUD

Any MUD can run its own standalone hub without relying on `mudcast.org`:

1. Replace `mudcast.org` in `deploy/Caddyfile`, the unit's `-public-url` (or the Docker arguments above), and the OAuth callback URLs with your own domain (e.g. `https://live.examplemud.org`).
2. Set `-min-delay` to your MUD's anti-sniping floor (for example `60`) if the hub should enforce a minimum delay on all streams.
3. OAuth is optional. Without it, the hub accepts a user-entered broadcaster name for pairing, so the `-production` preflight will refuse to start. For a private hub without OAuth, run without `-production` and document that trade-off for your community. The operator controls below are then unavailable.
4. Set `-mssp-interval 0` if you do not need Telnet MSSP directory crawling.

### Verified MUD Attestation (`/.well-known/mudcast.json`)

To let any MUDcast hub cryptographically verify streams from your MUD server:

1. Generate an Ed25519 keypair:
   ```bash
   mudcast keygen --kid mymud-2026-01
   ```
2. Paste the JSON printed to **stdout** into `https://your-mud-domain/.well-known/mudcast.json` (with `"spec": "mudcast-wellknown/1"`).
3. Store the `MUDCAST_SIGNING_KEY=...` printed to **stderr** in your MUD server's environment/secrets manager (never commit it to git).
4. In your Go MUD server, load the key with `mudcast.ParseSigningKey(os.Getenv("MUDCAST_SIGNING_KEY"))` and sign session attestations with `mudcast.SignAttestation(priv, att)`.

### Emergency stop and deletion

In production the hub creates a local Unix socket inside the service's private state directory. Only a trusted operator with access to that directory should use it. Substitute the actual stream ID or saved clip ID. The socket is not on the public listener, so `-read-only` never closes it: an operator can still stop a stream or delete a clip while public writes are held. The same applies to `-clip-saves=false`: saves are refused publicly, but operator deletion (and the metrics snapshot below) keep working.

For systemd:

```sh
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X DELETE http://local/streams/STREAM_ID
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X DELETE http://local/clips/CLIP_ID
```

For Docker, the image has no shell or `curl`, so run `curl` on the host against the socket in the data volume (this assumes rootful Docker):

```sh
SOCK="$(sudo docker volume inspect -f '{{.Mountpoint}}' mudcast-data)/operator/control.sock"
sudo curl --fail --unix-socket "$SOCK" -X DELETE http://local/streams/STREAM_ID
sudo curl --fail --unix-socket "$SOCK" -X DELETE http://local/clips/CLIP_ID
```

A successful operation returns HTTP 204; an unknown stream or clip ID returns HTTP 404 (a clip that exists but cannot be removed returns HTTP 409). Successful stops and deletions are logged by the hub as `operator: stopped stream …` / `operator: deleted clip …` (IDs only, no secrets). Stopping a stream revokes its grant and drops queued and in-memory history. Separately delete any affected saved clips. Purge your CDN cache for the clip, card, page and listing. Check the public site from a fresh session. Already delivered messages, downloads and third-party caches may persist.

Private counters are also served only on this socket — `GET /debug/metrics` returns a JSON snapshot and is never routed on the public listener (do not add a public route or proxy for it):

```sh
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock http://local/debug/metrics
```

Fields: `read_only` / `clip_saves` (switch states), `clip_save_refusals` (saves refused by `-clip-saves=false` since startup), `streams` / `viewers` (gauges over currently public streams), `dropped_frames` (refused-frame count per public stream), `webhooks` (delivered / failed_transport / failed_status / dropped_queue_full / expired / skipped), `clips` (files and bytes retained under `data/clips`, including cached preview cards), and `disk` (`free_bytes` / `total_bytes` on the data filesystem; omitted where unsupported). Publish lag, viewer resyncs, admission refusals by cause and in-memory buffer sizes are not included: the hub does not expose them to the server binary yet, so they are not approximated here.

A domain owner can set `policy.stop_streams` to a list of stream IDs in the well-known file and submit the domain for verification again. Only the verified slug or domain qualifies. For an urgent incident, contact the hub operator as well. Removing a rule does not restore a revoked grant.

The sample Caddyfile assumes direct traffic. With a CDN in front, configure its authenticated proxy address ranges and derive the real client IP there before overwriting X-Forwarded-For. Verify that two distinct clients have independent limits and that direct origin traffic cannot supply its own forwarding headers.
