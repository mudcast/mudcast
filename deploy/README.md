# Deploying MUDcast

MUDcast is protocol-independent and single-binary friendly. You can run the official `mudcast.org` production stack or self-host a hub for your own MUD community using either systemd + Caddy or Docker.

---

## 1. Production Deployment (`mudcast.org` — systemd + Caddy)

### Build & install the binary and static assets

```bash
go build -trimpath -ldflags="-s -w" -o /usr/local/bin/mudcast-server ./cmd/mudcast-server
sudo mkdir -p /opt/mudcast /etc/mudcast
sudo cp -r web packages /opt/mudcast/
```

### Configure environment & OAuth secrets

```bash
sudo cp deploy/.env.example /etc/mudcast/mudcast.env
sudo chmod 0600 /etc/mudcast/mudcast.env
sudo $EDITOR /etc/mudcast/mudcast.env
```

Generate a strong session secret with `openssl rand -hex 32` and register OAuth callback URLs matching your `-public-url`:

- Google: `https://mudcast.org/auth/google/callback`
- Discord: `https://mudcast.org/auth/discord/callback`
- GitHub: `https://mudcast.org/auth/github/callback`

### Enable systemd service and Caddy

```bash
sudo cp deploy/mudcast-server.service /etc/systemd/system/mudcast-server.service
sudo systemctl daemon-reload
sudo systemctl enable --now mudcast-server
sudo systemctl status mudcast-server
```

Install `deploy/Caddyfile` (e.g. `/etc/caddy/Caddyfile`) and reload Caddy:

```bash
sudo cp deploy/Caddyfile /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

Persistent directory data (`directory.json`) and saved `.mcast` clips live in `/var/lib/mudcast` (managed automatically by systemd `StateDirectory=mudcast`).

### Resource Isolation & Cloudflare Tunnel / Proxy

`deploy/mudcast-server.service` runs under systemd cgroup v2 resource limits (`MemoryMax=512M`, `CPUQuota=50%`, `Nice=10`) so a burst of viewers or clip renders cannot starve co-located MUD servers on the same VPS.

When placing `mudcast-server` behind **Cloudflare Tunnel (`cloudflared`)** or a **Cloudflare proxied (orange-cloud) DNS record**:

1. Keep `mudcast-server` bound to loopback (`-addr 127.0.0.1:8787`) and point `cloudflared` (or Caddy) at `http://127.0.0.1:8787`.
2. Ensure WebSockets are enabled in your Cloudflare zone (enabled by default) and that `X-Forwarded-Proto: https` is forwarded so OAuth cookies and redirect URIs resolve to `https://`.
3. Set `-public-url https://your-domain.example` so `/clip/{id}` OpenGraph PNG cards (`/v1/clips/{id}/card.png`) and RFC 8628 device pairing URLs always advertise your public HTTPS origin.
4. Optionally configure outbound `stream.live` and `clip.created` webhooks (fired strictly at `t_pub`) via `-webhooks-file /etc/mudcast/webhooks.json` or `MUDCAST_DISCORD_WEBHOOK_URL` (plus optional `MUDCAST_DISCORD_LIVE_URL_TEMPLATE`) in `/etc/mudcast/mudcast.env`.

---

## 2. Container Deployment (Docker / OCI)

Build the multi-stage static image from the repository root:

```bash
docker build -t mudcast-server:latest .
```

Run with a persistent `/data` volume and environment file:

```bash
docker run -d \
  --name mudcast-server \
  --restart unless-stopped \
  -p 127.0.0.1:8787:8787 \
  -v mudcast-data:/data \
  --env-file /etc/mudcast/mudcast.env \
  mudcast-server:latest \
    -addr 0.0.0.0:8787 \
    -data-dir /data \
    -web-dir /app/web \
    -packages-dir /app/packages \
    -public-url https://mudcast.org \
    -require-auth \
    -min-delay 0 \
    -mssp-interval 15m
```

Place Caddy (or another TLS-terminating reverse proxy that supports WebSockets and forwards `X-Forwarded-Proto`) in front of `127.0.0.1:8787`.

---

## 3. Self-Hosting a Hub for Your Own MUD

Any MUD can run its own standalone hub without relying on `mudcast.org`:

1. Replace `mudcast.org` in `deploy/Caddyfile` and `-public-url` with your own domain (e.g. `https://live.examplemud.org`).
2. Set `-min-delay 60` (or your MUD's anti-sniping floor) if you want the hub itself to enforce a minimum delay on all streams.
3. OAuth is optional: omit all OAuth env vars if you only need open or token-based pairing, or enable `-require-auth` with your chosen OAuth provider(s) for RFC 8628 device pairing.
4. Set `-mssp-interval 0` if you do not need background Telnet MSSP directory crawling.

### Verified MUD Attestation (`/.well-known/mudcast.json`)

To let any MUDcast hub cryptographically verify streams from your MUD server:

1. Generate an Ed25519 keypair:
   ```bash
   mudcast keygen --kid mymud-2026-01
   ```
2. Paste the JSON printed to **stdout** into `https://your-mud-domain/.well-known/mudcast.json` (with `"spec": "mudcast-wellknown/1"`).
3. Store the `MUDCAST_SIGNING_KEY=...` printed to **stderr** in your MUD server's environment/secrets manager (never commit it to git).
4. In your Go MUD server, load the key with `mudcast.ParseSigningKey(os.Getenv("MUDCAST_SIGNING_KEY"))` and sign session attestations with `mudcast.SignAttestation(priv, att)`.
