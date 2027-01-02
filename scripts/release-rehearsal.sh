#!/usr/bin/env bash
# scripts/release-rehearsal.sh — disposable, fully local release rehearsal for the
# packaged mudcast-server image (default: mudcast/mudcast:local,
# as built by `make docker`).
#
# What it does, all against one uniquely named, throwaway local container:
#   * production-mode startup guardrails (missing secret / non-HTTPS origin / no OAuth)
#   * packaged production startup on loopback only, no host mounts, no pulls
#   * trusted-proxy header enforcement (HTTPS scheme, Host allowlist, XFF sanity)
#   * readiness endpoint
#   * protected device pairing (401 without session) and protected ingest (401 without bearer)
#   * full synthetic pairing -> token -> batch ingest -> directory flow using a
#     self-minted session cookie HMAC'd with the throwaway rehearsal secret
#   * delay-timeline spot check: unpublished frames must not appear in .mcast export
#   * graceful shutdown (SIGTERM) and rollback (container removal, image untouched)
#
# Safety properties: no image pulls, no host volume mounts, loopback-only publish,
# synthetic random session secret, fake OAuth client credentials, no external
# network destinations (MSSP crawler disabled, no webhooks, OAuth callback never
# exercised). Cleans up only containers it created (label rehearsal.id).
#
# Usage:  ./scripts/release-rehearsal.sh
# Env overrides: IMAGE, PORT, ORIGIN, KEEP_EVIDENCE=1

set -euo pipefail

IMAGE="${IMAGE:-mudcast/mudcast:local}"
PORT="${PORT:-18787}"
ORIGIN="${ORIGIN:-https://review.example}"
ORIGIN_HOST="${ORIGIN#https://}"
RID="$(date +%s)-$$"
NAME="mudcast-rehearsal-${RID}"
EVIDENCE="$(mktemp -d /tmp/mudcast-rehearsal.XXXXXX)"
BASE="http://127.0.0.1:${PORT}"

PASS=0; FAIL=0
log()  { printf '%s\n' "$*" | tee -a "$EVIDENCE/evidence.log"; }
ok()   { PASS=$((PASS+1)); log "PASS  $*"; }
bad()  { FAIL=$((FAIL+1)); log "FAIL  $*"; }
note() { log "NOTE  $*"; }

cleanup() {
	# Remove ONLY containers created by this script run (unique name + label).
	docker rm -f "$NAME" >/dev/null 2>&1 || true
	docker rm -f "${NAME}-neg" >/dev/null 2>&1 || true
	if [ "${KEEP_EVIDENCE:-0}" != "1" ]; then
		rm -rf "$EVIDENCE"
	else
		echo "evidence kept at: $EVIDENCE"
	fi
}
trap cleanup EXIT

# --- preconditions -----------------------------------------------------------
command -v docker >/dev/null || { echo "docker required"; exit 2; }
command -v curl >/dev/null   || { echo "curl required"; exit 2; }
command -v openssl >/dev/null || { echo "openssl required"; exit 2; }

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
	echo "image $IMAGE not present locally; refusing to pull" >&2
	exit 2
fi
IMAGE_ID_BEFORE="$(docker image inspect -f '{{.Id}}' "$IMAGE")"
note "image under test: $IMAGE ($IMAGE_ID_BEFORE)"

GATEWAY="$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')"
[ -n "$GATEWAY" ] || { echo "cannot determine bridge gateway"; exit 2; }
note "loopback publish 127.0.0.1:${PORT}; container trusted-proxy=${GATEWAY}"

# Synthetic, disposable secrets. Never printed in full.
SESSION_SECRET="$(openssl rand -hex 32)"
IDENTITY_SECRET="$(openssl rand -hex 32)"
FAKE_CID="fake-review-client-${RID}"
FAKE_CSECRET="fake-review-secret-${RID}"

FLAGS="-addr 0.0.0.0:8787 -data-dir /data -web-dir /app/web -packages-dir /app/packages -production -require-auth -min-delay 30 -mssp-interval 0 -public-url ${ORIGIN} -trusted-proxy ${GATEWAY}"

# --- negative startup guardrails ---------------------------------------------
neg() { # neg <name> <expected-log-substring> <env...> -- <extra flags or 'KEEP'>
	local desc="$1" want="$2"; shift 2
	local out rc
	set +e
	out="$(docker run --rm --name "${NAME}-neg" \
		-e MUDCAST_GOOGLE_CLIENT_ID="$FAKE_CID" -e MUDCAST_GOOGLE_CLIENT_SECRET="$FAKE_CSECRET" \
		-e MUDCAST_IDENTITY_SECRET="$IDENTITY_SECRET" \
		"$@" "$IMAGE" $FLAGS 2>&1)"
	rc=$?
	set -e
	docker rm -f "${NAME}-neg" >/dev/null 2>&1 || true
	printf '%s\n' "$out" >> "$EVIDENCE/evidence.log"
	if [ "$rc" -ne 0 ] && printf '%s' "$out" | grep -qi "$want"; then
		ok "startup guardrail: $desc (exit=$rc, matched '$want')"
	else
		bad "startup guardrail: $desc (exit=$rc, wanted '$want')"
	fi
}

neg "refuses start without MUDCAST_SESSION_SECRET" "MUDCAST_SESSION_SECRET"
neg "refuses start with placeholder session secret" "MUDCAST_SESSION_SECRET" \
	-e MUDCAST_SESSION_SECRET="replace-with-openssl-rand-hex-32"
set +e
out="$(docker run --rm --name "${NAME}-neg" \
	-e MUDCAST_SESSION_SECRET="$SESSION_SECRET" \
	-e MUDCAST_IDENTITY_SECRET="$IDENTITY_SECRET" \
	"$IMAGE" $FLAGS 2>&1)"; rc=$?
set -e
docker rm -f "${NAME}-neg" >/dev/null 2>&1 || true
printf '%s\n' "$out" >> "$EVIDENCE/evidence.log"
if [ "$rc" -ne 0 ] && printf '%s' "$out" | grep -qi "OAuth provider"; then
	ok "startup guardrail: refuses production start without OAuth provider"
else
	bad "startup guardrail: production without OAuth provider (exit=$rc)"
fi

# --- main rehearsal container ------------------------------------------------
docker run -d --name "$NAME" --label "rehearsal.id=${RID}" \
	-p "127.0.0.1:${PORT}:8787" \
	-e MUDCAST_SESSION_SECRET="$SESSION_SECRET" \
	-e MUDCAST_IDENTITY_SECRET="$IDENTITY_SECRET" \
	-e MUDCAST_GOOGLE_CLIENT_ID="$FAKE_CID" \
	-e MUDCAST_GOOGLE_CLIENT_SECRET="$FAKE_CSECRET" \
	"$IMAGE" $FLAGS >/dev/null
note "started container $NAME (no mounts, loopback-only publish)"

# curl helper: present requests exactly as the trusted proxy would (scheme, host, client IP).
hdr=(-H "Host: ${ORIGIN_HOST}" -H "X-Forwarded-Proto: https" -H "X-Forwarded-For: 203.0.113.9")
code() { # code <method> <path> [extra curl args...] ; body -> $EVIDENCE/last.body
	local m="$1" p="$2"; shift 2
	curl -sS -o "$EVIDENCE/last.body" -w '%{http_code}' -X "$m" "${hdr[@]}" "$@" "${BASE}${p}"
}

ready=""
for _ in $(seq 1 50); do
	rc="$(code GET /readyz || true)"
	[ "$rc" = "204" ] && { ready=1; break; }
	sleep 0.2
done
[ -n "$ready" ] && ok "readiness: GET /readyz -> 204 via trusted proxy headers" \
	|| { bad "readiness: /readyz never became ready"; docker logs "$NAME" 2>&1 | tail -20; exit 1; }

# --- proxy header enforcement -------------------------------------------------
rc="$(curl -sS -o /dev/null -w '%{http_code}' -H "Host: ${ORIGIN_HOST}" -H 'X-Forwarded-For: 203.0.113.9' "${BASE}/readyz")"
[ "$rc" = "403" ] && ok "proxy headers: missing X-Forwarded-Proto -> 403" || bad "missing XFP -> $rc (want 403)"
rc="$(curl -sS -o /dev/null -w '%{http_code}' -H "Host: evil.example" -H 'X-Forwarded-Proto: https' -H 'X-Forwarded-For: 203.0.113.9' "${BASE}/readyz")"
[ "$rc" = "403" ] && ok "proxy headers: wrong Host -> 403" || bad "wrong Host -> $rc (want 403)"
rc="$(code GET /readyz -H 'X-Forwarded-Proto: https' -H 'X-Forwarded-For: 1.2.3.4' -H 'X-Forwarded-For: 5.6.7.8')"
[ "$rc" = "400" ] && ok "proxy headers: multi-valued X-Forwarded-For -> 400" || bad "multi XFF -> $rc (want 400)"

# --- public surface ------------------------------------------------------------
rc="$(code GET /v1/streams -D "$EVIDENCE/streams.hdrs")"
grep -qi '^Access-Control-Allow-Origin: \*' "$EVIDENCE/streams.hdrs" && cors=yes || cors=no
[ "$rc" = "200" ] && [ "$cors" = "yes" ] && ok "public API: GET /v1/streams -> 200 with CORS *" \
	|| bad "GET /v1/streams -> $rc cors=$cors"

rc="$(code POST /v1/ingest/batch -D "$EVIDENCE/ingest401.hdrs" -H 'Content-Type: application/json' -d '{}')"
grep -qi '^WWW-Authenticate: Bearer' "$EVIDENCE/ingest401.hdrs" && wwa=yes || wwa=no
grep -qi '^Access-Control-Allow-Origin: \*' "$EVIDENCE/ingest401.hdrs" && cors=LEAK || cors=none
[ "$rc" = "401" ] && [ "$wwa" = "yes" ] && [ "$cors" = "none" ] \
	&& ok "ingest protected: no bearer -> 401 + WWW-Authenticate, no CORS *" \
	|| bad "ingest no-bearer -> $rc wwa=$wwa cors=$cors"

rc="$(code POST /v1/ingest/batch -H 'Content-Type: application/json' -H 'Authorization: Bearer bogus-rehearsal-token' -d '{}')"
grep -q 'invalid_token\|unauthorized' "$EVIDENCE/last.body" && m=yes || m=no
[ "$rc" = "401" ] && [ "$m" = "yes" ] && ok "ingest protected: bogus bearer -> 401 invalid_token" \
	|| bad "bogus bearer -> $rc $(cat "$EVIDENCE/last.body")"

# --- device pairing -------------------------------------------------------------
rc="$(code POST /v1/device/code -H 'Content-Type: application/json' \
	-d '{"mud":"RehearsalMUD","character":"Puppet","title":"Release rehearsal","broadcaster_type":"ai"}')"
cp "$EVIDENCE/last.body" "$EVIDENCE/device_code.json"
DEVICE_CODE="$(sed -n 's/.*"device_code":"\([^"]*\)".*/\1/p' "$EVIDENCE/last.body")"
USER_CODE="$(sed -n 's/.*"user_code":"\([^"]*\)".*/\1/p' "$EVIDENCE/last.body")"
VURI="$(sed -n 's/.*"verification_uri":"\([^"]*\)".*/\1/p' "$EVIDENCE/last.body")"
if [ "$rc" = "200" ] && [ -n "$DEVICE_CODE" ] && [ -n "$USER_CODE" ] && [ "${VURI#"$ORIGIN"}" != "$VURI" ]; then
	ok "pairing: device code issued, verification_uri under $ORIGIN"
else
	bad "pairing: device code -> $rc $(cat "$EVIDENCE/last.body")"
fi

rc="$(code POST /v1/device/token -H 'Content-Type: application/json' -d "{\"device_code\":\"${DEVICE_CODE}\"}")"
grep -q 'authorization_pending' "$EVIDENCE/last.body" && pend=yes || pend=no
[ "$pend" = "yes" ] && ok "pairing: token poll before approval -> authorization_pending ($rc)" \
	|| bad "token poll -> $rc $(cat "$EVIDENCE/last.body")"

rc="$(code POST /v1/device/approve -H 'Content-Type: application/json' -H "Origin: ${ORIGIN}" \
	-d "{\"user_code\":\"${USER_CODE}\"}")"
[ "$rc" = "401" ] && ok "pairing protected: approve without session -> 401" \
	|| bad "approve without session -> $rc (want 401)"

# Mint a synthetic operator session cookie (HMAC-SHA256 with the throwaway secret).
b64url() { openssl enc -base64 -A | tr '+/' '-_' | tr -d '='; }
NOW="$(date +%s)"
PAYLOAD="{\"u\":{\"provider\":\"google\",\"subject\":\"rehearsal-sub-${RID}\",\"handle\":\"rehearsal-op\",\"display_name\":\"Rehearsal Operator\"},\"iat\":${NOW},\"exp\":$((NOW+1800))}"
PB64="$(printf '%s' "$PAYLOAD" | b64url)"
SIG="$(printf '%s' "$PB64" | openssl dgst -sha256 -hmac "$SESSION_SECRET" -binary | b64url)"
COOKIE="mudcast_session=${PB64}.${SIG}"

rc="$(code POST /v1/device/approve -H 'Content-Type: application/json' -H "Origin: ${ORIGIN}" \
	-H "Cookie: ${COOKIE}" -d "{\"user_code\":\"${USER_CODE}\"}")"
STREAM_ID="$(sed -n 's/.*"stream_id":"\([^"]*\)".*/\1/p' "$EVIDENCE/last.body")"
[ "$rc" = "200" ] && [ -n "$STREAM_ID" ] && ok "pairing: signed-in approve -> 200 stream_id=${STREAM_ID}" \
	|| bad "approve with session -> $rc $(cat "$EVIDENCE/last.body")"

rc="$(code POST /v1/device/token -H 'Content-Type: application/json' -d "{\"device_code\":\"${DEVICE_CODE}\"}")"
TOKEN="$(sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p' "$EVIDENCE/last.body")"
[ "$rc" = "200" ] && [ -n "$TOKEN" ] && ok "pairing: token poll after approval -> access_token (redacted)" \
	|| bad "token poll after approval -> $rc $(cat "$EVIDENCE/last.body")"

# --- authenticated ingest + delay timeline --------------------------------------
NOWISO="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
BATCH="$(sed -e "s/@SID@/${STREAM_ID}/g" -e "s/@NOW@/${NOWISO}/" <<'JSON'
{"batch_id":"rehearsal-b1","stream_id":"@SID@","hello":{"type":"hello","protocol":"mcsp/0.2","meta":{"stream_id":"@SID@","title":"Release rehearsal","mud":"RehearsalMUD","broadcaster":"rehearsal-op","broadcaster_type":"human","delay_sec":30,"started_at":"@NOW@","capabilities":{},"retention":{"allow_clips":true},"term":{}}},"frames":[{"seq":1,"dt_ms":0,"code":"o","data":"\"rehearsal line one\""}]}
JSON
)"
rc="$(code POST /v1/ingest/batch -H 'Content-Type: application/json' -H "Authorization: Bearer ${TOKEN}" -d "$BATCH")"
cp "$EVIDENCE/last.body" "$EVIDENCE/batch_ack.json"
grep -q '"accepted":1' "$EVIDENCE/last.body" && acc=yes || acc=no
[ "$rc" = "200" ] && [ "$acc" = "yes" ] && ok "ingest: batch with valid bearer -> 200 accepted=1" \
	|| bad "batch ingest -> $rc $(cat "$EVIDENCE/last.body")"

# t_pub invariant: a stream inside its delay window must be invisible to every
# consumer surface (directory listing AND clip export).
rc="$(code GET /v1/streams)"
cp "$EVIDENCE/last.body" "$EVIDENCE/streams_pre.json"
if [ "$rc" = "200" ] && ! grep -q "$STREAM_ID" "$EVIDENCE/last.body"; then
	ok "delay timeline: stream hidden from /v1/streams before t_pub"
else
	bad "delay timeline: stream visible pre-t_pub ($rc) $(cat "$EVIDENCE/last.body")"
fi
rc="$(code GET "/v1/streams/${STREAM_ID}/clip.mcast")"
[ "$rc" = "404" ] && ok "delay timeline: clip export 404 before t_pub" \
	|| bad "delay timeline: pre-t_pub export rc=$rc body=$(cat "$EVIDENCE/last.body")"

# Wait out the enforced 30s delay; the publication timeline must then advance.
listed=no
for _ in $(seq 1 24); do
	sleep 2
	rc="$(code GET /v1/streams)"
	grep -q "$STREAM_ID" "$EVIDENCE/last.body" && { listed=yes; break; }
done
cp "$EVIDENCE/last.body" "$EVIDENCE/streams_post.json"
if [ "$listed" = "yes" ] && grep -q '"effective_delay_sec":30' "$EVIDENCE/last.body"; then
	ok "delay timeline: stream listed after t_pub with effective_delay_sec=30"
else
	bad "delay timeline: post-t_pub listing listed=$listed body=$(cat "$EVIDENCE/last.body")"
fi
rc="$(code GET "/v1/streams/${STREAM_ID}/clip.mcast")"
cp "$EVIDENCE/last.body" "$EVIDENCE/clip.mcast"
if [ "$rc" = "200" ] && grep -q '"format":"mcast"' "$EVIDENCE/last.body" && grep -q '^\[0,"o",' "$EVIDENCE/last.body"; then
	ok "delay timeline: published frame present in .mcast export after t_pub"
else
	bad "delay timeline: post-t_pub export rc=$rc body=$(cat "$EVIDENCE/last.body")"
fi

# --- operator surface ------------------------------------------------------------
if docker exec "$NAME" true 2>/dev/null; then
	note "operator: unexpected shell in image"
else
	note "operator: distroless image has no shell; unix-socket operator API not reachable in this rehearsal (authorization boundary = /data/operator dir perms, verified by cmd/mudcast-server/operator.go and operator_test.go)"
fi

# --- graceful shutdown ------------------------------------------------------------
docker stop -t 10 "$NAME" >/dev/null
sleep 0.5
EXIT_CODE="$(docker inspect -f '{{.State.ExitCode}}' "$NAME")"
docker logs "$NAME" > "$EVIDENCE/server.log" 2>&1
grep -q 'shutting down' "$EVIDENCE/server.log" && sd=yes || sd=no
[ "$EXIT_CODE" = "0" ] && [ "$sd" = "yes" ] && ok "shutdown: SIGTERM -> graceful exit 0 with shutdown log" \
	|| bad "shutdown: exit=$EXIT_CODE log_marker=$sd"

# --- rollback ---------------------------------------------------------------------
docker rm "$NAME" >/dev/null
docker ps -a --filter "label=rehearsal.id=${RID}" -q | grep -q . && left=yes || left=no
IMAGE_ID_AFTER="$(docker image inspect -f '{{.Id}}' "$IMAGE")"
[ "$left" = "no" ] && [ "$IMAGE_ID_BEFORE" = "$IMAGE_ID_AFTER" ] \
	&& ok "rollback: container removed, image unchanged ($IMAGE_ID_AFTER)" \
	|| bad "rollback: leftover=$left image_before=$IMAGE_ID_BEFORE after=$IMAGE_ID_AFTER"

log "----"
log "result: ${PASS} passed, ${FAIL} failed"
[ "$FAIL" -eq 0 ]
