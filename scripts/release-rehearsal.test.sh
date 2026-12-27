#!/usr/bin/env bash
# scripts/release-rehearsal.test.sh — static regression checks for the release
# rehearsal script's safety invariants. Runs offline; no docker required.
set -euo pipefail
cd "$(dirname "$0")"
SCRIPT=release-rehearsal.sh
fail=0
t() { # t <desc> <grep-pattern> (pattern must MATCH)
	if grep -qE -- "$2" "$SCRIPT"; then echo "PASS  $1"; else echo "FAIL  $1"; fail=1; fi
}
nt() { # nt <desc> <grep-pattern> (pattern must NOT match)
	if grep -qE -- "$2" "$SCRIPT"; then echo "FAIL  $1"; fail=1; else echo "PASS  $1"; fi
}

bash -n "$SCRIPT" && echo "PASS  bash syntax"

t  "no image pulls"                 'refusing to pull'
nt "no docker pull command"         'docker (pull|build)'
# Join backslash continuations first: mount flags usually sit on their own line.
if sed -e ':a' -e '/\\$/{N;s/\\\n/ /;ba' -e '}' "$SCRIPT" | grep -E 'docker (run|create) ' \
	| grep -qE -- '[[:space:]](-v|--volume|--mount)([[:space:]=]|$)'; then
	echo "FAIL  no host volume mounts"; fail=1
else
	echo "PASS  no host volume mounts"
fi
t  "default image matches make docker" 'IMAGE:-mudcast/mudcast:local\}'
grep -qF 'docker build -t mudcast/mudcast:local ' ../Makefile || { echo "FAIL  Makefile image tag drifted"; fail=1; }
t  "loopback-only publish"          '-p "127\.0\.0\.1:\$\{PORT\}:8787"'
t  "unique container name per run"  'NAME="mudcast-rehearsal-\$\{RID\}"'
t  "synthetic session secret"       'SESSION_SECRET="\$\(openssl rand -hex 32\)"'
t  "fake oauth credentials"         'FAKE_CID="fake-review-client-'
nt "no real secret material"        '(AIza|ghp_[A-Za-z0-9]|ya29\.)'
t  "cleanup limited to own container" 'docker rm -f "\$NAME"'
t  "trap on exit"                   'trap cleanup EXIT'
t  "mssp crawler disabled"          '-mssp-interval 0'
# The only https URL the script may reference is the synthetic rehearsal origin.
if grep -oE 'https://[a-z0-9.-]+' "$SCRIPT" | grep -qv 'https://review.example'; then
	echo "FAIL  no outbound destinations"; fail=1
else
	echo "PASS  no outbound destinations"
fi
t  "token redacted in output"       'access_token \(redacted\)'
t  "image digest verified unchanged" 'IMAGE_ID_BEFORE.*IMAGE_ID_AFTER|image_before=\$IMAGE_ID_BEFORE'

nt "no webhook env/file flags"      '(-webhooks-file|MUDCAST_DISCORD_WEBHOOK)='

if [ "$fail" -eq 0 ]; then echo "release-rehearsal.test: all static checks passed"; else echo "release-rehearsal.test: FAILURES"; exit 1; fi
