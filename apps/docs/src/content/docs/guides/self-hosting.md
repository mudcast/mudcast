---
title: Self-Hosting Guide
description: Run mudcast-server offline or independently as a single Go binary, distroless Docker container, or resource-capped systemd service behind Cloudflare.
---

MUDcast is built to be **100% self-hostable** with zero lock-in, **zero hidden telemetry**, and **zero mandatory phoning home** to `mudcast.org`. You can run a private LAN hub offline or a public hub for your MUD community.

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

### Server Flags

| Flag | Default | Description |
|---|---|---|
| `-addr` | `127.0.0.1:8787` | HTTP listen address |
| `-public-url` | `""` | Public base URL for `verification_uri`, `WatchURL`, and OAuth callbacks |
| `-min-delay` | `0` | Hub-wide minimum enforced publication delay floor (seconds) |
| `-require-auth` | `false` | Require Bearer token authentication on `/v1/ingest` and `/v1/ingest/batch` |
| `-data-dir` | `data` | Persistent directory store (`directory.json`) and saved `.mcast` clips |
| `-web-dir` | `web` | Static web directory served at `/` |
| `-packages-dir` | `packages` | Zero-build ES Modules served at `/packages/` |
| `-mssp-interval` | `15m` | Background Telnet MSSP crawl interval (`0` disables for fully offline operation) |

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

## Option 2: Distroless Docker Container

The repository ships a multi-stage `Dockerfile` producing a minimal, non-root `gcr.io/distroless/static-debian12:nonroot` image exposing port `8787` and volume `/data`:

```bash
docker build -t mudcast-server .

docker run -d \
  --name mudcast-server \
  --restart unless-stopped \
  -p 127.0.0.1:8787:8787 \
  -v mudcast_data:/data \
  -e MUDCAST_SESSION_SECRET="$(openssl rand -hex 32)" \
  mudcast-server \
  -addr 0.0.0.0:8787 \
  -public-url https://live.example.com \
  -require-auth \
  -data-dir /data \
  -web-dir /app/web \
  -packages-dir /app/packages
```

For completely air-gapped or offline deployments, pass `-mssp-interval 0` so the server makes zero outbound network connections.

---

## Option 3: Isolated VPS Service Behind Cloudflare

If you co-host `mudcast-server` on the same VPS as your MUD game server, run it as a **strictly resource-capped `systemd` service** bound to `127.0.0.1:8787` so web traffic or WebSocket spikes can never jeopardize game server uptime:

```ini
# /etc/systemd/system/mudcast-server.service
[Unit]
Description=MUDcast Streaming Hub
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=mudcast
Group=mudcast
WorkingDirectory=/opt/mudcast
EnvironmentFile=-/etc/mudcast/env
ExecStart=/usr/local/bin/mudcast-server \
  -addr 127.0.0.1:8787 \
  -public-url https://live.example.com \
  -require-auth \
  -min-delay 30 \
  -data-dir /var/lib/mudcast \
  -web-dir /opt/mudcast/web \
  -packages-dir /opt/mudcast/packages
Restart=on-failure
RestartSec=3s

# Strict isolation so the hub never competes with your MUD server
MemoryMax=256M
CPUQuota=50%
TasksMax=128
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/mudcast

[Install]
WantedBy=multi-user.target
```

Proxy `https://live.example.com` to `http://127.0.0.1:8787` using Caddy, Nginx, or a `cloudflared` tunnel with WebSocket upgrades enabled for `/v1/ingest` and `/v1/watch/*`. Point broadcasters at your hub with:

- **Mudlet:** `mc hub https://live.example.com`
- **CLI proxy:** `mudcast proxy --hub https://live.example.com mud.example.com:4000`
