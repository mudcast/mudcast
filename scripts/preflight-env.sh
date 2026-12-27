#!/bin/sh
# Production preflight for mudcast-server. Run before the hub starts (systemd ExecStartPre).
#
# Refuses to start unless:
#   - MUDCAST_SESSION_SECRET is at least 32 bytes and not a documentation placeholder
#   - at least one OAuth provider has both a client ID and a client secret
#
# Exit 0 when the environment is acceptable, 1 with a message otherwise.
# Secrets are never printed.

set -eu
LC_ALL=C
export LC_ALL

fail() {
	echo "mudcast preflight: $*" >&2
	exit 1
}

secret="${MUDCAST_SESSION_SECRET:-}"
secret_len=$(printf '%s' "$secret" | wc -c | tr -d ' ')

if [ "$secret_len" -lt 32 ]; then
	fail "MUDCAST_SESSION_SECRET must be set to at least 32 bytes (got ${secret_len}); generate one with: openssl rand -hex 32"
fi

case "$secret" in
	*replace*|*REPLACE*|*example*|*EXAMPLE*|*changeme*|*CHANGEME*)
		fail "MUDCAST_SESSION_SECRET looks like a placeholder; set a real random value"
		;;
esac

configured=0
for provider in GOOGLE DISCORD GITHUB; do
	eval "client_id=\${MUDCAST_${provider}_CLIENT_ID:-}"
	eval "client_secret=\${MUDCAST_${provider}_CLIENT_SECRET:-}"
	if [ -n "$client_id" ] && [ -n "$client_secret" ]; then
		configured=1
	fi
done

if [ "$configured" -ne 1 ]; then
	fail "no OAuth provider configured; set MUDCAST_{GOOGLE,DISCORD,GITHUB}_CLIENT_ID and _CLIENT_SECRET in the environment file"
fi

echo "mudcast preflight: environment OK"
