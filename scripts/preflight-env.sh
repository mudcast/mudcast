#!/bin/sh
# Production preflight for mudcast-server. Run before the hub starts (systemd ExecStartPre).
#
# Refuses to start unless:
#   - MUDCAST_SESSION_SECRET and MUDCAST_IDENTITY_SECRET are each at least 32 bytes,
#     not documentation placeholders and not uniform/repeated short patterns
#   - MUDCAST_IDENTITY_SECRET differs from MUDCAST_SESSION_SECRET
#   - at least one OAuth provider has both a client ID and a client secret, and no
#     provider has only one half of a pair
#
# These structural checks match cmd/mudcast-server/secrets.go; they cannot prove
# entropy. Generate keys with `openssl rand -hex 32` and store 0600 root-owned.
# Exit 0 when the environment is acceptable, 1 with a message otherwise.
# Secret values are never printed.

set -eu
LC_ALL=C
export LC_ALL

fail() {
	echo "mudcast preflight: $*" >&2
	exit 1
}

check_secret_strength() {
	cs_val="$1"
	cs_name="$2"
	cs_len=$(printf '%s' "$cs_val" | wc -c | tr -d ' ')
	if [ "$cs_len" -lt 32 ]; then
		fail "$cs_name must be set to at least 32 bytes (got ${cs_len}); generate one with: openssl rand -hex 32"
	fi
	cs_lower=$(printf '%s' "$cs_val" | tr '[:upper:]' '[:lower:]')
	case "$cs_lower" in
		*replace*|*example*|*changeme*|*password*|*placeholder*|*letmein*)
			fail "$cs_name looks like a placeholder; set a real random value"
			;;
	esac
	# Short-period repeats (period 1, 2, 3, 4, 6 or 8) are not random keys.
	if printf '%s\n' "$cs_val" | grep -q \
		-e '^\(.\)\1*$' \
		-e '^\(..\)\1*$' \
		-e '^\(...\)\1*$' \
		-e '^\(....\)\1*$' \
		-e '^\(......\)\1*$' \
		-e '^\(........\)\1*$'; then
		fail "$cs_name has a repeated pattern and is not random"
	fi
}

session_secret="${MUDCAST_SESSION_SECRET:-}"
identity_secret="${MUDCAST_IDENTITY_SECRET:-}"

check_secret_strength "$session_secret" "MUDCAST_SESSION_SECRET"
check_secret_strength "$identity_secret" "MUDCAST_IDENTITY_SECRET"

if [ "$identity_secret" = "$session_secret" ]; then
	fail "MUDCAST_IDENTITY_SECRET must differ from MUDCAST_SESSION_SECRET"
fi

configured=0
for provider in GOOGLE DISCORD GITHUB; do
	eval "client_id=\${MUDCAST_${provider}_CLIENT_ID:-}"
	eval "client_secret=\${MUDCAST_${provider}_CLIENT_SECRET:-}"
	if [ -n "$client_id" ] || [ -n "$client_secret" ]; then
		if [ -z "$client_id" ] || [ -z "$client_secret" ]; then
			fail "incomplete OAuth credentials for ${provider}; set both MUDCAST_${provider}_CLIENT_ID and MUDCAST_${provider}_CLIENT_SECRET or neither"
		fi
		configured=1
	fi
done

if [ "$configured" -ne 1 ]; then
	fail "no OAuth provider configured; set MUDCAST_{GOOGLE,DISCORD,GITHUB}_CLIENT_ID and _CLIENT_SECRET in the environment file"
fi

echo "mudcast preflight: environment OK"
