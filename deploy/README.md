# Deploying MUDcast

Use this runbook to run your own hub. You can use `systemd` with Caddy. Or you can use Docker with Caddy.

The examples use `mudcast.org` as the domain. Replace it with your own domain. The example files do this in three places. The files are `deploy/Caddyfile`, the `-public-url` flag, and the OAuth callback URLs.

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

## 0. Build and verify the release

Build on a build machine first. You do not build on the server host unless the host has every tool below.

| You need | Why |
|---|---|
| Go | Use the version in `go.mod`. The Docker build uses Go 1.26. |
| Node 20 or later, plus `npm` | The site build installs and builds the web app and the docs. The browser checks note Node 22. |
| `make` | The Makefile drives every build step. |
| Python 3 | The full check runs the compatibility kit. |
| Chrome or Chromium | The full release runs browser checks. A missing browser fails those checks. |
| `git` | Only if you clone the repo on the build machine. |

Then run the full release:

```bash
make release        # check + site + server + smoke
```

`make release` does more than build. It runs checks first. It builds the site and the server. It runs smoke tests last.

If you only need the files, build only. Run `make site` for `dist/web` and `dist/packages`. Run `make server` for `dist/bin/mudcast-server`. You still need Go, Node, `npm`, and `make` for those two targets.

`make smoke` boots the built binary with the production flag set and probes `/`, `/pair`, `/docs/`, `/packages/…`, `/v1/streams` (with CORS), `/v1/ingest` (no CORS) and `/sample.mcast`.

---

## 1. Production deployment with systemd and Caddy

The server host needs `systemd` and Caddy. It also needs `sudo` access. It needs `openssl` to make the session secret. It needs `curl` for the checks in §3.

You copy the built files to the host. You do not need Go or Node on the host for this route.

### Install the release

```bash
make release
sudo install -m 0755 dist/bin/mudcast-server /usr/local/bin/mudcast-server
sudo install -d -m 0755 /opt/mudcast /opt/mudcast/scripts /etc/mudcast
sudo cp -r dist/web dist/packages /opt/mudcast/
sudo install -m 0755 scripts/preflight-env.sh /opt/mudcast/scripts/preflight-env.sh
sudo install -m 0755 scripts/ops-retention.py /opt/mudcast/scripts/ops-retention.py   # ops-backup/diagnostic retention checks (see below)
```

Keep the previous `/usr/local/bin/mudcast-server` and `/opt/mudcast/{web,packages}` until the new release passes `make smoke` on the host. Rollback is copying them back — after the [rollback guard](#rollback-guard-returning-to-an-older-release) has prepared the data directory, because an older release misreads what this one writes (unlisted clips, block history and expiries, listing states) and enforces no moderation block, and **through the [rollback launcher](#rollback-launcher)**, which refuses to start the older binary unless the guard ran, the data is unchanged since, the binary is a rehearsed one and `-read-only` is in effect.

### Configure secrets and OAuth

```bash
sudo cp deploy/mudcast.env.example /etc/mudcast/mudcast.env
sudo chmod 0600 /etc/mudcast/mudcast.env
sudo $EDITOR /etc/mudcast/mudcast.env
```

- `MUDCAST_SESSION_SECRET` must be at least 32 bytes. Generate it with `openssl rand -hex 32`.
- `MUDCAST_IDENTITY_SECRET` must also be at least 32 bytes, **different from `MUDCAST_SESSION_SECRET`** and kept stable. Generate a separate value with `openssl rand -hex 32`. It keys Google pseudonymous handles and account identity independently of the session-signing key. Outside `-production` only, leaving it unset falls back to `MUDCAST_SESSION_SECRET` (so session-key rotation there also renames Google handles).
- Configure at least one OAuth provider, with both client ID and secret set. A partial pair (ID without secret or secret without ID) refuses startup and fails preflight.
- Register callback URLs that match `-public-url https://mudcast.org`: `/auth/{google,discord,github}/callback`.
- Google sign-in requests only `openid` (Discord `identify`; GitHub requests no scope). No provider requests an email scope, and no name, email or avatar field is read or stored for display. The public broadcaster name is a pseudonym (`google_` plus 24 hex characters) derived from the account ID with `MUDCAST_IDENTITY_SECRET`. Keep both secrets private. Keep `MUDCAST_IDENTITY_SECRET` stable: rotating it (not session-key rotation) changes Google handles. Principal-scoped moderation blocks and token quotas use the canonical `provider:subject` principal, so they survive either secret rotation.

The unit's `ExecStartPre` runs `scripts/preflight-env.sh`, and the binary itself enforces the same secret floor (so Docker gets it too without the script). Both refuse a session or identity secret under 32 bytes, the example value, common placeholder words (case-insensitive `replace`, `example`, `changeme`, `password`, `placeholder`, `letmein`) or a short repeated pattern (period 1, 2, 3, 4, 6 or 8), an identity secret equal to the session secret, or partial OAuth pairs. Preflight also refuses zero complete OAuth pairs. These checks reduce accidents; they cannot prove entropy. On refusal, messages name the variable and never print its value.

Pairing grants are held in memory. Restarting the hub invalidates in-flight device pairings, so broadcasters must re-pair. Login sessions survive a restart because they are signed with the persistent secret.

### OAuth rate limits, transient cookies and private auth metrics

- Public OAuth routes have their own per-client token buckets (separate from device-pairing buckets and from each other), keyed by edge-normalised client IP (`RemoteAddr` after `edge.wrap` overwrites single-IP `X-Forwarded-For` from `-trusted-proxy` and strips it otherwise; IPv6 collapsed to `/64`; `X-Forwarded-For` never read directly by the limiter):
  - `GET /auth/{provider}/login`: burst 20, refill 20/min.
  - `GET /auth/{provider}/callback`: burst 10, refill 10/min — applied **before** state validation or token exchange, so excess callbacks never reach the provider's token endpoint.
  - `POST /auth/logout`: burst 30, refill 30/min — applied after the strict same-origin check (cross-origin `403` does not consume logout tokens), so retries fit while abusive valid-session `fsync` loops are capped. A `429` logout neither revokes the cookie nor writes `revoked-sessions.json`.
- `429` responses carry `Cache-Control: no-store` (already set on every `/auth/*` response, inside or outside edge), `Retry-After` seconds, and `retry_after_sec` in the JSON body, and never set `Access-Control-Allow-Origin`. IP buckets are in memory and reset on restart; idle entries in both maps are evicted after 15 minutes (periodic sweep plus rate-check entry points; capacity eviction uses the same idle age, and a map full of non-idle buckets still refuses new keys fail-closed), independent of pairing's 16,384-key map.
- Outbound OAuth work is globally bounded per hub process: at most **8** concurrent token-exchange + userinfo sequences (`DefaultMaxConcurrentExchanges` in `internal/auth/oauth.go`), using a fixed-size non-blocking semaphore. When saturated, a callback fails immediately with **503 `oauth_busy`**, `Retry-After: 2`, `retry_after_sec: 2` and `Cache-Control: no-store` instead of queueing goroutines or outbound sockets. A busy refusal clears that flow's matched state cookie (like any matched callback), so recovery is a fresh sign-in, whereas a `429` refusal happens before state handling and leaves the pending state cookie in place for a retry after refill. Provider HTTP calls keep their 10-second timeout and redirect refusal.
- Transient OAuth state: `mudcast_oauth_state` (signed, 10 min, `HttpOnly`, `SameSite=Lax`, `Secure` when request is HTTPS or `SecureCookies` is set) now binds the sanitized `return_to` path (≤2048 bytes, local `/...` only) inside the signed state payload (`rt`). `mudcast_return_to` is **no longer set** on login; any legacy `mudcast_return_to` cookie present is cleared on login/matched callback. A callback whose `state` does **not** match the cookie's signed state returns `400 invalid_oauth_state` **without clearing the browser's pending state cookie** (a cross-site bogus callback or an older parallel tab cannot destroy a newer login in progress). A matching provider denial (`error=...` with matching `state`) or a successful login clears transient state cookies. Starting a second login tab replaces the single `mudcast_oauth_state` cookie: the first tab's callback then fails state match harmlessly and the second tab still completes.
- Aggregate OAuth counters are served **only** on the private Unix socket under `GET /debug/metrics` in `"auth"`: `login_starts`, `login_rate_limited`, `callback_state_failures`, `callback_denials`, `callback_token_failures`, `callback_rate_limited`, `callback_exchange_busy`, `logout_rate_limited` (from hub) and `logout_persistence_failures` (from the server logout wrapper, which also logs `logout:`). They have no labels for IPs, handles, subjects, URLs, codes or provider error text, and request/access logging stays off in Caddy (`deploy/README.md` tests assert no active `log` directive).

- Signing out revokes that session on the server, so a copied cookie stops working too. Other sessions for the same account stay signed in until they expire, at most 24 hours after sign-in.
- Revocations are stored in `revoked-sessions.json` in the data directory (`/var/lib/mudcast`, or `/data` in Docker). Keep it with the data when you move or restore the hub. Restoring an older copy, or deleting the file, revives signed-out sessions until they expire. A release without revocation ignores the file, so a rollback does too.
- The hub refuses to start if the file is unreadable or corrupt — malformed JSON, a non-object JSON value, and a literal `null` all refuse startup rather than starting with an empty revocation list. Expired entries are dropped on load and on each save. If a logout cannot be saved, it returns HTTP 500 and logs `logout:`. Fix the data directory, then have the user sign out again; until then a restart would revive that session.
- Run one hub process per data directory. Revocations are not shared between replicas.
- To end **all** sessions, for example after suspected cookie theft, set a new `MUDCAST_SESSION_SECRET` and restart (keep `MUDCAST_IDENTITY_SECRET` unchanged). That invalidates every session cookie **without** renaming Google broadcasters and without changing any `principal:google:…` block or token quota. Google handles only change if you also rotate `MUDCAST_IDENTITY_SECRET` — do not rotate that key for a cookie-theft incident; legacy handle-keyed blocks on old `google_…` names would then need re-issuing against principals via `GET /principals`.
- Signing out does not revoke broadcaster tokens issued by device pairing, or stop a live stream. Use the emergency stop below.
- No avatar URL is stored or rendered: issuance and session verification strip display name and avatar fields (including from legacy cookies), `/auth/me` returns only `{provider, handle}`, and the sign-in UI shows a local initials avatar derived from the public handle — browsers make no routine request to a provider CDN.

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
- `-min-delay 30` is the floor `-production` enforces in code: with `-production` the hub refuses to start when `-min-delay` is below 30 seconds, so the "at least 30 seconds" delay promise does not depend on the unit file or image. Higher values are fine (your MUD's anti-sniping floor).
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

Build the image from the repository root. You need Docker on the build machine.

The build runs `make site` in a Node stage. It also builds the downloadable files. A second stage builds the Go binary. The final stage copies both into a distroless nonroot runtime.

The Docker host needs Docker and Caddy. It runs on Linux. Section 1 explains why the host network matters.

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

The image's `CMD` carries the same production flag set as the unit (including explicit `-max-streams 12`; path roots `/data`, `/app/web`, `/app/packages` differ as documented). The image contains no secret; `MUDCAST_SESSION_SECRET` and `MUDCAST_IDENTITY_SECRET` (plus OAuth credentials) must come from `--env-file` at run time.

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
3. OAuth is optional. Without it, the hub accepts a user-entered broadcaster name for pairing, so the `-production` preflight will refuse to start. For a private hub without OAuth, run without `-production` and document that trade-off for your community. The operator controls below are then unavailable, which includes directory review: submissions stay `pending` until you set `"status": "listed"` in `directory.json` by hand (see *Directory review*).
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

In production the hub creates a local Unix socket inside the service's private state directory. Only a trusted operator with access to that directory should use it. Substitute the actual stream ID or saved clip ID. The socket is not on the public listener, so `-read-only` never closes it: an operator can still stop a stream or delete a clip while public writes are held. The same applies to `-clip-saves=false`: saves are refused publicly, but operator deletion (and the metrics snapshot below) keep working. The socket exists only under `-production`: a hub started without it (a loopback demo, a private hub without OAuth) has no operator controls, so rehearse these procedures on staging with the full production flag set.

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

A successful operation returns HTTP 204; an unknown stream or clip ID returns HTTP 404 (a clip that exists but cannot be removed returns HTTP 409). Successful stops and deletions are logged by the hub as `operator: stopped stream …` / `operator: deleted clip …` (IDs only, no secrets). Stopping a stream revokes its grant and drops queued and in-memory history. Separately delete any affected saved clips. Purge your CDN cache for the clip page and listing; the clip lists, `.mcast` media and the directory are served `Cache-Control: no-store`, and both preview cards (`card.svg` and `card.png`) are `max-age=300`, so nothing outlives a takedown by more than five minutes. Check the public site from a fresh session. Already delivered messages, downloads and third-party caches may persist.

Private counters are also served only on this socket — `GET /debug/metrics` returns a JSON snapshot and is never routed on the public listener (do not add a public route or proxy for it):

```sh
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock http://local/debug/metrics
```

Fields: `read_only` / `clip_saves` (switch states), `clip_save_refusals` (saves refused by `-clip-saves=false` since startup), `streams` / `viewers` (gauges over currently public streams), `dropped_frames` (refused-frame count per public stream), `webhooks` (delivered / failed_transport / failed_status / dropped_queue_full / expired / skipped), `clips` (files and bytes retained under `data/clips`, including cached preview cards), and `disk` (`free_bytes` / `total_bytes` on the data filesystem; omitted where unsupported). Publish lag, viewer resyncs, admission refusals by cause and in-memory buffer sizes are not included: the hub does not expose them to the server binary yet, so they are not approximated here.

A domain owner can set `policy.stop_streams` to a list of stream IDs in the well-known file and submit the domain for verification again. Only the verified slug or domain qualifies. For an urgent incident, contact the hub operator as well. Removing a rule does not restore a revoked grant.

### Directory review: approving and removing listings

Every directory record has a lifecycle, persisted in `directory.json` as `status`:

| State | How it gets there | Public surfaces (`GET /v1/muds`, badges, `/m/{slug}`, the UI) | Policy on streams |
|---|---|---|---|
| `pending` | Default for every submission through `POST /v1/muds/verify`, and for every record written before the lifecycle existed (an upgrade or an old backup loads them as pending) | Not shown; the badge reads `unlisted`, `/m/{slug}` redirects to `/` | Enforced |
| `listed` | Operator: `POST /muds/{slug}/list` | Shown | Enforced |
| `hidden` | Operator: `POST /muds/{slug}/hide` | Not shown; identical to `pending` from outside | Enforced |

Verification can only create or refresh a record; it never changes its state. A listed MUD stays listed across re-verification, a hidden MUD stays hidden, and a new submission cannot publish itself. Hiding is the prompt, reversible removal path: it keeps the record's slug bound to its domain and its `min_delay_sec`, `stop_streams` and `client_streams_disabled` in force, so a hidden MUD cannot be re-listed anonymously (another domain claiming its slug is refused with `409 ownership_conflict`) and its unattested client streams still get its delay floor, stop list and client-stream refusal. Neither hiding nor deleting stops streams, deletes clips or lifts moderation blocks: those are the separate stream, clip and block actions above (a hidden MUD's badge stays `unlisted` either way, even while its streams run).

Permanent deletion (`DELETE /muds/{slug}?confirm=SLUG`) is the **separate deliberate action** for requests that require the record itself gone rather than hidden. It refuses without `confirm` matching the slug (`400`), then atomically deletes the record from `directory.json` and clears the hub's cached `/.well-known/mudcast.json` document for that domain (an in-flight verification started before the deletion is refused as superseded and cannot recreate the record). It releases the slug and domain binding and drops the MUD's delay floor, stop list and client-stream switch. A later public `POST /v1/muds/verify` for the domain files a fresh `pending` submission — it never becomes public without `POST /muds/{slug}/list`. Backups and externally cached pages are outside the hub's reach; purge CDN copies as above. Decide per request whether hiding suffices or permanent deletion was requested, and say in the request's reply which of the two was done.

The interface, on the same socket as the other operator controls (all answers carry `Cache-Control: no-store` and work while `-read-only` is on):

| Request | Result |
|---|---|
| `GET /muds` | `200` JSON array of every record with its `status`, `created_at` (first submitted), `reviewed_by` and `reviewed_at`, ordered pending, then listed, then hidden, by name. `?status=pending`, `?status=listed` or `?status=hidden` narrows it; any other value is `400`. |
| `POST /muds/{slug}/list?by=NAME` | `200` with the record as stored (`status: "listed"`). `404` when no record owns the slug, `409` when the store could not be written, `503` without a directory store. |
| `POST /muds/{slug}/hide?by=NAME` | Same, with `status: "hidden"`. Record, ownership and policy are kept. |
| `DELETE /muds/{slug}?confirm=SLUG&by=NAME` | `200` with the deleted record once removed from `directory.json` and the cached verification document cleared. `400` if `confirm` is missing or does not match `SLUG` (case-insensitive); `404` if no record owns the slug (including a repeat delete); `409` when the store flush failed (nothing deleted, in-memory record kept); `503` without a directory store. |

`{slug}` is the record's `slug` (the one its well-known document claims), matched case-insensitively — not its domain. `by` records who decided: optional, up to 64 characters, control characters replaced by spaces, default `operator`. Decisions are logged as `operator: listed mud SLUG (by NAME)` and `operator: hid mud SLUG (by NAME)`, deletions as `operator: deleted mud SLUG (by NAME)` and failed deletion writes as `operator: failed to delete mud SLUG (by NAME): …` (the same log line is never emitted as a success on a `400`, `404` or `409`). The reviewer's name is served only on this socket; public responses carry the status and `reviewed_at` but not `reviewed_by`.

For systemd:

```sh
# The review queue, pending submissions first.
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock http://local/muds
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock 'http://local/muds?status=pending'
# Publish a reviewed submission.
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X POST 'http://local/muds/SLUG/list?by=NAME'
# Remove a listing from every public surface promptly; ownership and policy stay in force.
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X POST 'http://local/muds/SLUG/hide?by=NAME'
# Deliberate permanent deletion of the record and its cached verification state:
# ownership, policy and domain binding are released. Pass confirm= equal to SLUG.
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X DELETE 'http://local/muds/SLUG?confirm=SLUG&by=NAME'
```

For Docker, run the same commands against `"$SOCK"` as above.

After an upgrade from a release without the lifecycle, or after restoring a backup taken before it, every listing is pending: review `GET /muds?status=pending` and list the ones you have reviewed before opening to the public. Backups taken after it keep their states. `POST /v1/muds/verify` is a public write like the others: a cross-origin request is refused with `403 origin_forbidden` before any fetch, and its response (like the directory and clip listings) is served `Cache-Control: no-store`.

Two boundaries to keep in mind. Rolling back to a release without the lifecycle re-publishes everything that is still in `directory.json`: that release ignores `status` and serves every record it has, pending and hidden included. The [rollback guard](#rollback-guard-returning-to-an-older-release) therefore takes every pending and hidden record out of the file for the duration (the listing vanishes from the older release's directory and badge) and puts it back in its state on roll-forward; there is no flag to leave one in place. And a hub started without `-production` has no operator socket, so its submissions stay pending; to list one there, stop the hub, set `"status": "listed"` on that record in `directory.json` (optionally `"reviewed_by"` and `"reviewed_at"`) and start it again — the hub re-reads the file at startup.

### Blocks: refusing a broadcaster or stream

Stopping a stream lasts as long as it takes the broadcaster to pair again. A block is the refusal that stays: the hub refuses the blocked broadcast at every entry point until the operator lifts it or, for a block recorded with a `ttl`, until it expires on its own. Two kinds, matched as the hub matches them:

| Kind | Target | Effect |
|---|---|---|
| `stream` | one stream ID, exactly as the producer sends it (case-sensitive) | That stream is stopped as `DELETE /streams/{id}` would stop it and cannot be registered again by any path. |
| `broadcaster` (principal target, preferred) | `principal:<provider>:<subject>` (e.g. `principal:github:424242`, `principal:discord:9988`, `principal:google:1017…`), taken from `GET /principals` on this socket | Keyed on the immutable provider-scoped principal, never the display name. Stops that account's live streams and revokes its grants, refuses new pairing approval and hello ingest for that principal **even after a username rename, across shared handles on other providers, and across session or handle-key rotation**. Subjects of other principals with the same public handle are unaffected. |
| `broadcaster` (legacy handle target) | one public broadcaster handle (case-insensitive; targets starting with `principal:` are always parsed strictly as principal targets, never handles) | Legacy compatibility: still enforced by handle so pre-existing `blocks.json` entries are never silently dropped. Stops matching handle streams, revokes matching-handle grants and refuses approval for that handle. Because Discord/GitHub usernames are mutable/reassignable and handles can collide across providers, re-issue durable blocks as `principal:…` targets via `GET /principals`. |

A block removes nothing else: saved clips and directory listings are the separate clip and listing actions. The blocked party is told only that the hub operator blocked the broadcast; the operator's reason is served on this socket and in the hub's log, never to them.

| Request | Result |
|---|---|
| `GET /blocks` | `200` JSON array of every block in force, newest first: `kind`, `target`, `reason`, `by`, `at`, `state` (`active`) and `expires_at` for a time-limited block. `?state=lifted` or `?state=expired` lists instead the records no longer in force that are still retained, newest first, each with `state`, `lifted_at`, `lifted_by` (empty for an expired block) and `purge_at`, the date the retention sweep deletes it; `?state=all` is both. Any other `state` is `400`. |
| `GET /principals` | `200` JSON array of distinct `{stream_id, broadcaster, principal, block_target}` for active/paired principal-bound streams and live ingest grants. This is the private way to copy an account's canonical block target (`block_target`) without guessing from a mutable or colliding public handle. Served **only** on this Unix socket; `/principals` on the public HTTP handler is 404. The `principal` and `block_target` values (and provider subject inside them) never appear in public stream summaries, clip headers, `/auth/me`-independent public endpoints or public block errors. |
| `PUT /blocks/{kind}/{target}?reason=NOTE&by=NAME&ttl=7d` | `200` with the block as stored, and enforced at once. Repeating it replaces the note, reviewer, time and expiry. `400` for an invalid target (stream ID: 1–256 ASCII chars from letters, digits and `. _ : @ -`, not starting with `principal:`; legacy handle: 1–64 of those chars; principal target: `principal:` + canonical `provider:subject` with provider `google`/`discord`/`github` and subject 1–128 printable non-space/non-colon ASCII chars, total ≤160 chars — any `principal:` prefix that fails this strict check is refused `400`, never treated as a handle), `400` for a bad `ttl`, `409` when the file could not be written. |
| `DELETE /blocks/{kind}/{target}?by=NAME` | `204` once lifted, `404` when it was not blocked (a block that has already expired is not), `400` for an invalid target. Nothing restarts by itself: the former broadcaster may pair again, a stopped stream stays stopped. |

`reason` is optional, one line of up to 200 characters (control characters and bidi overrides are replaced); `by` defaults to `operator`. `ttl` is optional: a duration such as `30m`, `12h`, `1h30m`, or whole days or weeks such as `7d` or `2w`, at most ten years; `0` or no `ttl` is a block without expiry. A time-limited block stops being enforced at the moment it expires — pairing and ingest are allowed again from then on, nothing restarts — and the sweep then records it as `expired`. Decisions are logged as `operator: blocked broadcaster HANDLE (by NAME): NOTE`, `operator: blocked stream ID (by NAME, until TIME): NOTE` for a time-limited block, and `operator: unblocked … (by NAME)`. Expiry and purge are logged by the hub as `blocks: expired KIND TARGET (blocked by NAME): NOTE; record kept until TIME` and `blocks: purged N lifted or expired record(s) past 2160h0m0s`; the purge line counts and never names the purged targets. Blocks work with `-read-only` and `-clip-saves=false`, like stop and delete. `GET /debug/metrics` counts `blocks` in force and `blocks_retained`, the lifted and expired records still kept.

**Retention.** A block in force is kept for as long as it is in force. Once a block stops being in force — lifted, or expired — its record (the handle or stream ID, the note, who blocked and who lifted, both times) is kept for **90 days after** that moment and then deleted automatically from memory and from `blocks.json` by the retention sweep, which runs at start, hourly and before every block or lift. The sweep is what deletes: a record can stay on disk up to about an hour past its 90 days, and `GET /blocks?state=lifted` shows it with its `purge_at` until then. A re-block of the same target is a new record; the earlier lifted or expired record is kept until its own `purge_at`. Re-blocking does not bring an older record back.

Blocks are kept in `blocks.json` in the data directory (mode 0600, written atomically) and read once, at startup, so they are in force from the first request and survive a restart; keep the file with the data when you move or restore the hub. The legacy file is `{"version":2,"blocks":[…],"lifted":[…]}`: `blocks` are the blocks in force, `lifted` the retained records, each as the socket serves it. A file from a release with blocks but before retention (`{"version":1,"blocks":[…]}`) still loads. When the store holds **no** principal target (in force or retained) a write stores version 2, as before. When at least one `principal:` broadcaster target exists in force or in `lifted`, a write stores **`version: 3`** (`principalBlockStoreVersion`): a release with legacy handle-only block code refuses version 3 at startup instead of treating `"principal:github:…"` as a literal handle that matches nobody and silently dropping the block. Version 3 loads cleanly in this release; once the last principal target (including retained history) is gone, a write returns to version 2. A file that cannot be decoded, whose version is not 1, 2 or 3, or containing any malformed/reserved `principal:` target (on either `broadcaster` or `stream` kind) stops the server from starting rather than dropping or misreading blocks; overdue records are purged when the hub starts. OAuth pairing grants and their bound principals are memory-only and never written to `blocks.json` or any other file, so a binary upgrade starts with zero pre-existing grants to migrate. A hub started without `-production` has no operator socket: edit the file while the hub is stopped and start it again. To lift a block there, delete its entry (no record is kept) or move it to `lifted` with `"state":"lifted"`, `"lifted_at"` and `"lifted_by"` (kept for 90 days from `lifted_at`, which is recomputed on load — a `purge_at` written by hand is ignored). A release with blocks but without retention accepts only version 1 and refuses this file. **The release actually in production before this one has no block code at all**: it never reads `blocks.json`, so it neither refuses it nor enforces anything in it — during a rollback window every block is off, and the only control is `-read-only` on the older release, which the [rollback launcher](#rollback-launcher) makes mandatory. The [rollback guard](#rollback-guard-returning-to-an-older-release) below writes a version 1 file for such a release and keeps the rest for the roll-forward.

```sh
# What is in force, newest first; add ?state=lifted (or expired, or all) for the records still retained.
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock http://local/blocks
# Refuse one stream for good.
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X PUT 'http://local/blocks/stream/STREAM_ID?by=NAME&reason=harassment%20in%20title'
# Refuse a broadcaster for a week (every current and future pairing of theirs).
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X PUT 'http://local/blocks/broadcaster/HANDLE?by=NAME&reason=repeat%20spam&ttl=7d'
# Preferred durable account block: look up the canonical target first, then PUT it
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock 'http://local/principals'
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X PUT 'http://local/blocks/broadcaster/principal:github:424242?by=NAME&reason=repeat%20spam'
# Lift it; the record is kept for 90 days, then purged.
sudo curl --fail --unix-socket /var/lib/mudcast/operator/control.sock -X DELETE 'http://local/blocks/broadcaster/HANDLE?by=NAME'
```

### Ops privacy retention: scoped diagnostics, encrypted backups, quarantine cleanup

This section is the **proposed hosted configuration** under the owner-approved privacy policy (no Google Analytics, advertising, third-party analytics JS, beacons, fingerprinting, unique-visitor counts or viewer history; anonymous watching; private metrics stay on the operator socket). It is not a description of measured hub defaults: the hub-code values measure the policy exactly (ended viewerless streams dropped after 15 minutes; idle rate-limit buckets in both maps evicted after 15 minutes — integrator-verified in code), while the diagnostics/backup/quarantine operations below remain proposed hosted configuration until rehearsed on staging. Nothing here changes the hub binary, and no new dependency is forced by the normal build: the tool is Python 3 standard library, and encryption for backups is an operator-chosen external tool.

`scripts/ops-retention.py` is fail-closed and scoped. It only ever touches roots passed explicitly on the command line, it never reads or writes the global journal configuration (`/etc/systemd/journald.conf` is out of scope), never touches the live data files (`blocks.json`, `revoked-sessions.json`, `directory.json`, `clips/`), and never deletes anything without an explicit confirmed `expire` run. There is no automatic destructive cleanup: the shipped timer (`deploy/mudcast-ops-retention-check.timer`) runs `check` only and fails as the alert.

Proposed hosted layout (adjust paths before installing the check unit; the tool takes flags, nothing is hard-coded):

| Root | Proposed path | Contents |
|---|---|---|
| Diagnostics | `/var/log/mudcast-diagnostics` (operator dir, files mode 0600) | Flat `mudcast-diag-<UTC stamp>.log[.gz]` exports only, kept 7 days |
| Encrypted backups | operator-chosen root, e.g. `/var/backups/mudcast` | `mudcast-backup-<UTC stamp>.age` (+ `.manifest.json` sidecar), kept 7 days, gameplay/clips excluded |
| Quarantine | `<data-dir>/rollback-guard/<stamp>/` (existing rollback guard) | Removed only after a verified `restore` (below) |

**Check (read-only, one command).** Exit 0 = no failures, 1 = findings, 2 = refused (missing/symlinked/overlapping roots). Findings name files and pattern classes only — never matched secret, email, IP or subject text.

```sh
sudo python3 /opt/mudcast/scripts/ops-retention.py check \
  --diagnostics-dir /var/log/mudcast-diagnostics \
  --backup-dir /var/backups/mudcast \
  --data-dir /var/lib/mudcast \
  --caddyfile /etc/caddy/Caddyfile \
  --unit-file /etc/systemd/system/mudcast-server.service
```

It verifies: the installed Caddyfile has no active `log` directive and names no analytics/beacon; every diagnostic file matches the naming contract, is readable, mode-checked and free of unredacted secret/webhook/email/principal-subject/private-key/pairing-code/non-loopback-IP patterns; every backup is encrypted by magic (`.age` header verified; `.gpg`/`.enc` are suffix-only warnings — prefer `.age`), inside its 7 days by both mtime and manifest `created_at`, carries a manifest whose `excludes` lists `clips`, whose `includes` lists `blocks.json` and `revoked-sessions.json` and no clip/gameplay data, and whose recorded SHA-256 (if present) matches the ciphertext; and every rollback quarantine is intact when checked through `rollback_guard.py`'s own verifier. The shipped unit having no `LogRateLimit` is a warning pointing at `deploy/mudcast-diagnostics.conf`, not a failure.

**Per-service journal bound (optional).** systemd has no per-service journal retention age, so the 7-day rule is enforced on the scoped exports above, never on the host journal. `deploy/mudcast-diagnostics.conf` is a drop-in for `mudcast-server.service` only (`SyslogIdentifier` plus `LogRateLimitIntervalSec`/`LogRateLimitBurst`); install it on staging and `systemd-analyze verify` it. The host journal's own retention and disk usage are host facts to measure and record separately (`journalctl --disk-usage`); the repository makes no claim about them.

**Redacted diagnostic export (manual, minimal friction).** Export this service only, redact into the scoped directory, delete the scratch export promptly (it is unredacted):

```sh
sudo install -d -m 0750 /var/log/mudcast-diagnostics
sudo journalctl -u mudcast-server --since "-7 days" --no-pager -o short-iso > /tmp/mudcast-journal-export.log
sudo python3 /opt/mudcast/scripts/ops-retention.py redact \
  --input /tmp/mudcast-journal-export.log --output /var/log/mudcast-diagnostics
sudo rm /tmp/mudcast-journal-export.log
```

`redact` writes a new `mudcast-diag-<UTC stamp>.log` at mode 0600, refuses to overwrite, replaces emails, webhook URLs, principal subjects, non-loopback IPs, secret/bearer values, pairing codes and private-key blocks, and refuses to write if any pattern survives. Hub log lines already avoid IPs and secret values; the patterns that do occur in practice are principal block targets and any operator `?by=`/note text, which the redactor strips to placeholders.

**Encrypted backups (manual recipe; the repository ships no encryptor).** Stop the hub first (or take a filesystem snapshot) so `directory.json`, `blocks.json` and `revoked-sessions.json` are mutually consistent; exclude `clips/` (gameplay and clip media, including `.card.png` caches) and the operator socket/rollback quarantine from the archive. Replace `age` with your managed encryptor if you do not use age — the checker verifies the `age` magic and treats other suffixes as unverified warnings:

```sh
sudo systemctl stop mudcast-server
stamp=$(date -u +%Y%m%dT%H%M%SZ)
sudo tar -C /var/lib/mudcast --exclude=./clips --exclude=./rollback-guard --exclude=./operator -cf - . \
  | age -r YOUR-AGE-RECIPIENT -o /var/backups/mudcast/mudcast-backup-$stamp.age
sudo python3 - "$stamp" <<'PY'
import hashlib, json, sys, pathlib
stamp, root = sys.argv[1], pathlib.Path("/var/backups/mudcast")
name = f"mudcast-backup-{stamp}.age"
doc = {"format": 1, "created_at": f"{stamp[:4]}-{stamp[4:6]}-{stamp[6:8]}T{stamp[9:11]}:{stamp[11:13]}:{stamp[13:15]}Z",
       "encryption": "age", "excludes": ["clips", "rollback-guard"],
       "includes": ["directory.json", "blocks.json", "revoked-sessions.json"],
       "sha256": hashlib.sha256((root / name).read_bytes()).hexdigest()}
(root / (name + ".manifest.json")).write_text(json.dumps(doc, indent=1), encoding="utf-8")
PY
sudo systemctl start mudcast-server
```

Restoring a backup restores revocation and block state as of the backup: a revocation written after the backup is lost (the session revives until its 24 h expiry) and listings return as the states in the backup. That is the pre-existing restore contract; the 7-day expiry never deletes the newest backup, so an expired newest backup fails `check` (make a current backup) instead of being silently removed. On staging, prove the newest backup decrypts and restores into a clean directory before relying on it — the checker verifies ciphertext headers and hashes, not that you still hold the key.

**Expiry (manual, confirmed, scoped).** `plan-expire` prints exactly what would go and deletes nothing. `expire` requires `--yes` and `--confirm-expire expire-scoped-retention`, refuses symlinked/`clips/`/overlapping roots, refuses while unresolved findings exist, and never expires the newest backup:

```sh
sudo python3 /opt/mudcast/scripts/ops-retention.py plan-expire --diagnostics-dir /var/log/mudcast-diagnostics --backup-dir /var/backups/mudcast --data-dir /var/lib/mudcast
sudo python3 /opt/mudcast/scripts/ops-retention.py expire --diagnostics-dir /var/log/mudcast-diagnostics --backup-dir /var/backups/mudcast --yes --confirm-expire expire-scoped-retention
```

**Quarantine cleanup (only after confirmed recovery).** An unrestored quarantine is held by design and is never a candidate; an incomplete one fails `check` and is cleared by hand per *Rollback guard* below. After `rollback_guard.py restore` has put the data back and `verify` reports the quarantine intact and restored, cleanup additionally requires `--confirm-quarantine-recovered`:

```sh
sudo python3 /opt/mudcast/scripts/ops-retention.py expire --data-dir /var/lib/mudcast \
  --yes --confirm-expire expire-scoped-retention --confirm-quarantine-recovered
```

The tool re-verifies each restored quarantine through the guard's verifier immediately before removal, and reports the latest retained-block `purge_at` it holds so a copy is never silently kept past its 90 days unnoticed. This never weakens rollback: until `restore`, the launcher/guard contract above is unchanged, and `-read-only` remains the control during a rollback window.

**External provider limits (not configured by this repository).** Search Console, if used, is DNS-verified only (a TXT record at the provider); no verification tag, analytics JS or beacon ships in the web/Caddy configuration and none should be added. Cloudflare, if used for proxying, keeps only provider-side aggregate network counts as configured in the zone; the hub takes no per-user export from it and the optional Web Analytics beacon must stay off. The repository cannot verify provider-console settings: record them as operator/host facts at predeploy (`docs/PREDEPLOY.md`), distinct from the proposed configuration above. Private operational metrics remain on the operator Unix socket only (`GET /debug/metrics`), with no public dashboard. After any deployment or proxy/CDN change, run the counts-only served-page check in `docs/PREDEPLOY.md` (*After deploy: no provider-injected scripts*) — it proves no provider injected a tag or beacon into the live pages and that Search Console, if used, is DNS/TXT-only; record counts only, never full HTML, cookies or pairing URLs.

Synthetic tests (temp dirs only, fixed clock, canary values must never leak): `python3 -I -B -m unittest discover -s deploy/retention -p 'test_*.py'`.


### Rollback guard: returning to an older release

An older `mudcast-server` reads the data directory with older structs: JSON it does not know is dropped at load and gone at its next write, and nothing in it looks at the newer fields. Started on data this release wrote, the previous release (the one actually in production before this one) would

- list every clip in `directory.json`, **including clips saved from unlisted streams**, and serve `/clip/{id}`, the `.mcast` download and the preview cards for any file under `clips/` by id alone; its next write of `directory.json` strips `unlisted` from every record for good;
- **enforce no moderation block at all** — it has no block code, never reads `blocks.json`, and its operator socket has `/debug/metrics` only, so nothing can be blocked or lifted during the window either: a blocked broadcaster pairs, ingests and is announced (`stream.live`), and the only control is `-read-only`, which closes every public write with `503`. (A release with blocks but without retention would instead enforce every record in `blocks.json` as a permanent block — lifted and expired ones too — and drop the retained history; `apply` still writes the version 1 file that release expects.) It **refuses nothing**: it starts on the version 2 `blocks.json` and on unreviewed listings without a word;
- **publish every MUD listing again**, pending and hidden included, and drop `last_broadcast_at` and the declaration-check fields.

Do not rely on an older release honouring `unlisted`, `expires_at`, `state` or `status`: it has none of them. `deploy/rollback/rollback_guard.py` (Python 3, standard library only; nothing it does touches the network or starts a binary) moves what an older release would misread out of its reach and puts it back afterwards. Everything it removes is copied and hashed first; files are replaced atomically with the hub's file mode and owner; it refuses to run while a `mudcast-server` uses the data directory; nothing unlisted, not listed or retained is ever deleted. Streams, pairing grants and tokens are memory-only and end at the restart any rollback needs; there is nothing persisted to neutralise for them. **The older binary is then started only through `deploy/rollback/rollback_launch.py`** ([below](#rollback-launcher)): because nothing in it refuses unprepared data, a remembered step is not a safeguard, and the launcher is.

```sh
# 0. Stop the hub. Nothing below may run while it runs: it rewrites these files from memory.
sudo systemctl stop mudcast-server
sudo cp -a /var/lib/mudcast /var/lib/mudcast.backup-$(date -u +%Y%m%dT%H%M%SZ)   # a whole copy, as for any rollback

# 1. Look before leaping: what an older release would do with this data, and what apply would change.
sudo python3 /opt/mudcast/deploy/rollback/rollback_guard.py plan --data-dir /var/lib/mudcast

# 2. Take unlisted clips (records and media), pending and hidden listings, and retained block records out of the live files;
#    write blocks.json as version 1 with only the blocks in force.
sudo python3 /opt/mudcast/deploy/rollback/rollback_guard.py apply --data-dir /var/lib/mudcast --yes [--accept-ttl-blocks] [--accept-principal-blocks]

# 3. Copy the previous binary and web tree back, then start the older release THROUGH THE LAUNCHER
#    (rollback.conf makes that the service's ExecStart; see "Rollback launcher" below). By hand:
sudo python3 /opt/mudcast/deploy/rollback/rollback_launch.py --data-dir /var/lib/mudcast \
    --binary /opt/mudcast/previous/mudcast-server --check -- -addr 127.0.0.1:8787 -data-dir /var/lib/mudcast \
    -web-dir /opt/mudcast/previous/web -packages-dir /opt/mudcast/previous/packages -production -require-auth \
    -min-delay 30 -mssp-interval 0 -max-streams 12 -public-url https://mudcast.org -trusted-proxy 127.0.0.1 -read-only
#    (the same without --check starts it; without -read-only, without apply, or with another binary it refuses)

# 4. Before starting THIS release again (stop the older one first; remove the drop-in and daemon-reload):
sudo python3 /opt/mudcast/deploy/rollback/rollback_guard.py restore --data-dir /var/lib/mudcast --yes
sudo python3 /opt/mudcast/deploy/rollback/rollback_guard.py verify --from /var/lib/mudcast/rollback-guard/<stamp>
```

`plan` exits 0 when an older release may start as is, 3 when `apply` is needed or a decision is outstanding. `apply` without `--yes` prints what it would do and changes nothing. `restore` picks the quarantine when there is exactly one, otherwise pass `--from`. Exit codes: **0** done, **1** failed, **2** refused (a prerequisite is missing: a running hub, an unfinished apply, an unknown argument), **3** apply needed or a decision outstanding — `apply` with a time-limited block in force and no `--accept-ttl-blocks`, or with a principal-scoped block in force and no `--accept-principal-blocks`, exits **3**, writes nothing, and prints `DECISION NEEDED`. `apply` asks for at most two decisions: a time-limited block still in force (`--accept-ttl-blocks`) and a principal-scoped block still in force (`--accept-principal-blocks`, acknowledging that principal blocks cannot be enforced by an older binary and must ride in quarantine while the older release runs `-read-only`); pending and hidden listings are never a decision — they are quarantined, so the older release cannot publish them (there is no flag to keep one in place; the former `--accept-listing-status` is refused as an unknown argument). A malformed `principal:` target anywhere in `blocks.json` is refused outright (exit **2**, `refusing ambiguous migration`), never rewritten as a handle.

What `apply` does, exactly:

| Data | `apply` | The older release then | `restore` |
|---|---|---|---|
| Unlisted clip (record `unlisted: true`, or a `.mcast` whose header says `visibility: "unlisted"`, or such a file without any record) | Record, `.mcast` and `.card.png` moved to `<data-dir>/rollback-guard/<stamp>/`; verbatim copies, SHA-256 in `manifest.json` | Not listed, not served by id (the media is gone from `clips/`) | Put back verbatim next to anything saved meanwhile; an id collision is refused unless `--on-conflict keep-new` or `keep-quarantined` |
| Public clip, listed MUD records, `revoked-sessions.json` | Untouched (`directory.json` is rewritten without the unlisted clip records and the not-listed MUD records only) | Served as before | Listing `status`, reviewer, `created_at`, `last_broadcast_at` and declaration fields the older release dropped are put back from the pre-rollback copy where absent — a new submission stays pending |
| Block in force without a `ttl` | Kept, as a version 1 record (`kind, target, reason, by, at`) | **Not enforced by the previous release** (no block code; the file is never read). `-read-only`, which the launcher requires, closes the writes a block would have stopped | Kept; if it was lifted meanwhile — impossible under `-read-only`, which has no operator socket on the previous release either — it is recorded as lifted (`lifted_by: rollback-guard`: the older release kept no record of who or when) |
| Block in force with a `ttl` still to run | **Decision needed.** Lift it on the operator socket first, or wait for it to expire, or pass `--accept-ttl-blocks` | Kept as a **permanent** record: `apply` prints `LIFT BY HAND at <expiry>` for each — for a release with blocks but without retention; the previous release neither reads it nor enforces it, and under `-read-only` nobody can pair anyway | The original expiry is re-attached to the same decision; if it has passed meanwhile this release records the block as expired at start. If it was lifted by hand **after** its expiry, it is recorded as expired at that expiry either way — purge 90 days after the **expiry**, whatever day the lift happened; lifted **before** its expiry, as lifted at restore (`lifted_by: rollback-guard`: the older release kept no record of when) |
| Lifted or expired record (in `lifted`, or left in `blocks` by a hand edit), and an active record whose expiry has passed | Moved to the quarantine (as the expired record the sweep would have written, for the latter) | Not enforced, not dropped | Put back verbatim; a record past its `purge_at` is purged by the hub at start, as it would have been |
| Principal-scoped broadcaster block in force (`target` `principal:<provider>:<subject>`) | **Decision needed** (`--accept-principal-blocks`). Recorded in `manifest.json` `blocks_principal` and **excluded** from the legacy version 1 `blocks.json` (never written as a fake handle) | Not enforced by an older binary (handle-only releases either refuse a v3 file or cannot match a `principal:` handle; the previous release has no block code). Mandatory `-read-only` via `rollback_launch.py` closes pairing and ingest (`503`) for the whole window | Put back as an active block with its original expiry re-attached (or recorded `expired` at its original expiry with 90-day purge from that expiry if it expired meanwhile). `blocks.json` is restored as version 3 whenever any principal target exists in `blocks` or `lifted` |
| Pending or hidden listing (any record whose `status` is not exactly `listed`: empty and unknown read as pending) | Moved to the quarantine, verbatim with its slug, in `manifest.json` (`directory.json.orig` has it too). **No decision: fail closed.** The older release publishes every record it has, and nothing it can do serves a record it does not have | Absent: not in the directory, the badge or `/m/<slug>` — the listing vanishes for the duration, which is the honest alternative to being published | Put back verbatim where the slug is absent meanwhile. A slug the older release filed again meanwhile (its public `POST /v1/muds/verify` has no review step, so it was published until now) keeps the record filed meanwhile and gets its lifecycle back from the pre-rollback copy: hidden again, pending again — never public under this release |

What no tool can undo: **unlisted share links die at the restart** — streams do not survive it, so `/?stream=<id>` answers 404 under the older release and under this one afterwards; broadcasters pair again and receive a fresh link. Through the launcher **nobody pairs during the window** (`-read-only`: pairing answers `503`), so no broadcaster gets a listed link by accident; an older release started by hand would pair everyone as public with a listed, short-suffix id and fire `stream.live` for it — which is why the launcher refuses that start. Likewise a listing the older release verifies again meanwhile would be published by it until `restore` (it has no review step); under `-read-only` its `POST /v1/muds/verify` answers `503`, so that cannot happen either. `clip.created` and `stream.live` are never emitted for quarantined or restored data (announcements happen at creation and at publication only), and never for anything during a launcher-gated window.

Keep the quarantine with the data (backups, moves) while a roll-forward is possible: it is the only copy of the retained block records and the record of what was taken. It is **not purged by the hub** — it is an operator-held copy, like a backup — so delete the quarantine directory once no roll-forward is planned, or once `verify` reports that every `purge_at` in it has passed, so moderation records do not outlive their 90 days. The repository's own rehearsal is `python3 -I -B -m unittest discover -s deploy/rollback -p 'test_*.py'` (the guard's file transforms are checked against a model of a release with blocks but without retention; the launcher's every refusal and recovery against a stand-in binary) and `go test ./internal/hub -run TestRollbackGuard` (this release reading what the tools write); the real one is below.

#### Rollback launcher

`deploy/rollback/rollback_launch.py` is the only supported way to start an older `mudcast-server` on a data directory this release wrote. It exists because nothing in an older binary refuses unprepared data: the previous release starts on a version 2 `blocks.json`, with unlisted clips and unreviewed listings in the file, without a word; it enforces no moderation block (it has none); and the runbook step that should have preceded it is exactly the step an operator forgets under pressure. The launcher **is** that step, mechanically:

```sh
sudo python3 /opt/mudcast/deploy/rollback/rollback_launch.py --data-dir /var/lib/mudcast \
    --binary /opt/mudcast/previous/mudcast-server --check -- <the older release's full flag set> -read-only
#   the same without --check starts it (the launcher replaces itself with the binary: exec)
```

It starts the binary only when **all** of these hold, and each refusal names its fix:

| Check | Refusal (exit code) | What to do |
|---|---|---|
| The binary is a regular executable **named `mudcast-server`** | 2 — *not named mudcast-server* | Copy or link it under that name: the guard's running-hub check, `restore` included, recognises a hub by it |
| Its SHA-256 is in `deploy/rollback/older-releases.json` — a **rehearsed** older release | 2 — *not a rehearsed older release* | Serve the static site with the hub stopped. A binary may be added only with its rehearsal evidence (*Rehearsal with the real previous binary*); never add an unmeasured one |
| That release's rehearsed policy: `-read-only` **in effect** in the arguments (last-one-wins, so `-read-only -read-only=false` is off); a release marked `full_stop` is never started | 2 — *-read-only is not in effect* / *never started* | Add `-read-only`. There is no override: the previous release enforces no block, and the hold is the only thing standing between a blocked broadcaster and a listed, announced stream. A `full_stop` binary means `-read-only` did not suffice in its rehearsal: the rollback is static-only |
| The arguments name this `-data-dir`; no hub runs on it | 2 — *do not name this data directory* / *is running … stop it first* | Pass `-data-dir` among the server arguments; stop the hub |
| A **complete, intact, unrestored** quarantine for this data directory exists (exactly one, or `--from`) | 3 — *no rollback-guard quarantine … apply has not run* · 2 — *an unfinished apply exists* / *not intact* / *was restored at …* / *taken from another data directory* | Run `apply`; inspect an unfinished one by hand; after a `restore` the data is this release's again — apply again for a new rollback |
| The live data is **still in the shape apply leaves it**: no unlisted clip, no record with a status other than `listed`, no version 2 `blocks.json`, no retained record | 3 — *not in the shape apply leaves it* (lists what an older release would do, as counts) | This release ran there meanwhile. To roll forward: `restore`. To roll back again: `restore`, then `apply`, then launch |

Two things the launcher deliberately does **not** treat as stale: a listing the older release rewrote **without a `status` key** (it strips the key from every record, listed ones included; `apply` leaves only records with `status` exactly `listed`, and this release always writes the key — so an absent status after `apply` means the older release wrote it, and a restart of the older release is legitimate); and anything the older release itself wrote meanwhile (a public clip, a re-verified listing filed without a status — the latter cannot happen under `-read-only`). `restore` puts the lifecycle back in both cases.

`apply --yes` on a data directory with nothing to take out still records a manifest holding nothing, so the launcher's "apply ran" rule has no exception. The launcher never names an unlisted clip id (counts only). Its exit codes are the guard's: 0 started (or, with `--check`, would start), 1 failed (not intact, policy file broken, could not start), 2 refused, 3 apply needed.

**Systemd.** `deploy/rollback/rollback.conf` is a drop-in for `mudcast-server.service` that replaces `ExecStart` with the launcher and the previous release's flag set plus `-read-only`, and caps restarts (three attempts, then the unit is failed rather than retried every `RestartSec` while the reason sits in the journal). Install it for the window, remove it before starting this release again:

```sh
mkdir -p /etc/systemd/system/mudcast-server.service.d
cp /opt/mudcast/deploy/rollback/rollback.conf /etc/systemd/system/mudcast-server.service.d/rollback.conf
systemctl daemon-reload && systemctl start mudcast-server        # refused? journalctl -u mudcast-server names why
rm /etc/systemd/system/mudcast-server.service.d/rollback.conf && systemctl daemon-reload   # before the roll-forward
```

Requirements: `python3` on the host; `/opt/mudcast/deploy/rollback/` and `/opt/mudcast/previous/` readable by the service's dynamic user; the previous binary named exactly `mudcast-server`. The service's `ExecStartPre` preflight still runs (the previous release needs the same env file in production mode). The launcher replaces itself with the binary, so the main PID, `SIGTERM` and the journal belong to the hub exactly as with a direct `ExecStart`. The drop-in is not exercised on a host in this repository (no systemd here): `systemd-analyze verify` it on the staging host during the rehearsal.

**What the launcher is for, in one line.** Without it, the older binary started by hand does measurable damage in seconds: `NOTES/rollback-rehearsal-receipt.md` records the same blocked broadcaster pairing, ingesting over batch **and WebSocket**, and being announced (`stream.live` delivered) when the previous binary was started by hand, and every one of those paths answering `503 read_only`, `/v1/streams` staying `[]` and the webhook sink staying silent — in dev mode and in production mode behind the synthetic edge, over four rounds — when it was started through the launcher with `-read-only`. That is the proof that `-read-only` suffices for this binary; a binary for which it did not would be `full_stop` in the policy file.

#### Rehearsal with the real previous binary

The repository cannot run this: it holds no checkout of the previous release, so its tests model the older release's reading of the files (`LegacyHub` in `deploy/rollback/test_rollback_guard.py` — a release with blocks but without retention, which is **not** what the previous binary turned out to be — and a hand-written version 1 shape in `internal/hub/rollback_guard_test.go`). A signoff on the downgrade window needs one run against the **actual previous `mudcast-server` binary** on a copy of a real data directory, offline, on loopback. `NOTES/rollback_rehearsal.py` performs exactly these steps, plus the launcher's refusals and the blocked-actor matrix, and writes a receipt; by hand they are:

1. Get the previous binary from a known source: the release archive's `mudcast-server` (verify its `SHA256SUMS`) or `go build ./cmd/mudcast-server` at the previous tag. Not a copy of unknown provenance from a build cache. Record its version and checksum beside the rehearsal result.
2. Stop nothing. Copy the data directory: `cp -a /var/lib/mudcast /tmp/rehearsal`. Use only the copy below. Synthetic data is fine for a first pass (`cp -a` of a dev hub's `-data-dir` with an unlisted clip, a hidden listing and a lifted block in it); a copy of real data only if the rehearsal host is as protected as the production host, and delete the copy afterwards.
3. `python3 rollback_guard.py plan --data-dir /tmp/rehearsal` — read the hazards list; it names the unlisted clip ids, the not-listed slugs and the retained records it will take out.
4. `python3 rollback_guard.py apply --data-dir /tmp/rehearsal --yes` (add `--accept-ttl-blocks` only if a time-limited block is in force and you accept lifting it by hand). Note the quarantine directory it prints.
5. Start the **previous** binary on the copy, on a loopback port nothing else uses, **through the launcher** (after adding its SHA-256 to `older-releases.json` with this rehearsal as the evidence): `rollback_launch.py --data-dir /tmp/rehearsal --binary /path/to/previous/mudcast-server -- -addr 127.0.0.1:8799 -data-dir /tmp/rehearsal -web-dir <previous web/> -packages-dir <previous packages/> -read-only`. Check `mudcast-server -h` of that release first: its flags may differ from this release's. Run `--check` first: it must pass; then start. The previous binary **never refuses to start** on unprepared data (a version 2 `blocks.json`, unlisted clips and unreviewed listings present): that is why the launcher, not the binary, is the gate — and the rehearsal script measures the damage a by-hand start does, as the negative control.
6. Against the older release, with `curl`, confirm every public surface: `GET /v1/clips` lacks the unlisted clip; `/clip/<id>`, `/v1/clips/<id>.mcast`, `/card.svg` and `/card.png` for it answer 404; `GET /v1/muds` lacks the hidden and pending slugs; `/v1/muds/<slug>/badge.svg` and `/m/<slug>` read as for an unknown MUD; `GET /v1/muds` still lists the listed ones. Then the blocked actor, with the hub started through the launcher: `POST /v1/device/code`, `/v1/device/approve`, `/v1/device/token`, `GET /v1/device/lookup`, `POST /v1/ingest/batch`, the `GET /v1/ingest` WebSocket handshake, `POST /v1/streams/{id}/clips` and `POST /v1/muds/verify` must **all** answer `503 read_only`; `GET /v1/streams` must stay `[]`; a loopback webhook sink must receive nothing. Expect **no** `403 blocked` anywhere: the previous release has no block code, so a by-hand start would accept every handle — that is the measured negative control, not a failure of the rehearsal. Nothing here needs a real account; the previous release's operator socket serves `/debug/metrics` only.
7. Stop the older binary. `python3 rollback_guard.py restore --data-dir /tmp/rehearsal --yes`, then `verify --from /tmp/rehearsal/rollback-guard/<stamp>`: intact, marked restored.
8. Start **this** release on the copy, same flags plus its own `web/` and `packages/`, with a loopback webhook sink configured (`-webhooks-file`) so announcements can be counted. Confirm: the unlisted clip is back by its link only (`/clip/<id>` 200 with the *Unlisted clip* note, `.mcast` header `visibility: unlisted`, `GET /v1/clips` still without it); the hidden listing is on no public surface (`/v1/muds`, badge, `/m/<slug>`) and `GET /muds?status=hidden` on the operator socket shows it; the pending one likewise under `status=pending`; `GET /blocks?state=lifted|expired` shows the retained records with `purge_at` 90 days out; the sink received nothing on start. `plan` on the copy now answers *apply needed* again (this release's data), which is correct.
9. Delete the copy and the quarantine in it. Record the binaries' versions, checksums, the data directory's provenance (synthetic or real) and the result in `docs/ACCEPTANCE.md`.

What the real run adds over the model, and what it still does not prove. It adds: the previous release's **actual** struct shapes (what it really drops and keeps), its actual directory, badge and MSSP code paths on a `directory.json` without the quarantined records, its actual start-up flags, the certainty that it did start at all, and — through the launcher — the measured answer to *does `-read-only` suffice for this binary*: for `d665a325…` yes, every publish and announce path is `503` in dev and production mode (the receipt). It does not prove: anything about the hosted hub (nothing here touches it); anything about data written *after* the rehearsal (rehearse again on a fresh copy before relying on it); that the systemd drop-in works on the host (verify it on staging); or that an operator will follow the runbook under pressure — which is why the runbook's critical step is no longer a step but the service's `ExecStart`. Known limits of the window itself: a listing the older release verifies again meanwhile would be published by it until `restore`, but under `-read-only` its verification answers `503`, so through the launcher it cannot happen; unlisted share links die at both restarts; and the older release's MSSP crawler, like this release's, only updates records it already has, so it cannot re-file a quarantined listing — only a public verification can. **Any other older binary** is refused by the launcher until it has been rehearsed and added to `older-releases.json`; for such a binary the rollback is static-only (hub stopped, previous `web/` served).

The sample Caddyfile assumes direct traffic. With a CDN in front, configure its authenticated proxy address ranges and derive the real client IP there before overwriting X-Forwarded-For. Verify that two distinct clients have independent limits and that direct origin traffic cannot supply its own forwarding headers.
