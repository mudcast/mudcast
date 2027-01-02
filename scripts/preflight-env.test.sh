#!/bin/sh
# Offline synthetic test of scripts/preflight-env.sh (no network, values never printed).
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
preflight="$here/preflight-env.sh"

GOOD_SESSION="9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
GOOD_IDENTITY="afe51e4c3867d6509a722fde62d251b6a31b4aaa8082cd9bc3d178da97fbda89"
ok_env_session="MUDCAST_SESSION_SECRET=$GOOD_SESSION"
ok_env_identity="MUDCAST_IDENTITY_SECRET=$GOOD_IDENTITY"

run_case() {
	want_rc="$1"
	label="$2"
	shift 2
	if out=$(env -i PATH="$PATH" "$@" sh "$preflight" 2>&1); then
		rc=0
	else
		rc=$?
	fi
	if [ "$rc" -ne "$want_rc" ]; then
		echo "preflight test failed: $label (rc=$rc, want $want_rc): $out" >&2
		exit 1
	fi
	case "$out" in
		*canary_leak_marker*|*"$GOOD_SESSION"*|*"$GOOD_IDENTITY"*)
			echo "preflight test leaked a secret value: $label" >&2
			exit 1
			;;
	esac
}

run_case 1 "missing all"
run_case 1 "31-byte session" \
	MUDCAST_SESSION_SECRET="9f86d081884c7d659a2feaa0c55ad01" \
	"$ok_env_identity" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "uniform session" \
	MUDCAST_SESSION_SECRET="xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" \
	"$ok_env_identity" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "period-4 session" \
	MUDCAST_SESSION_SECRET="abcd1234abcd1234abcd1234abcd1234" \
	"$ok_env_identity" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "exact example session" \
	MUDCAST_SESSION_SECRET="replace-with-openssl-rand-hex-32" \
	"$ok_env_identity" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "placeholder with leak marker not printed" \
	MUDCAST_SESSION_SECRET="password-canary_leak_marker-9f86d081884c7d659a2feaa0c55ad015" \
	"$ok_env_identity" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "missing identity secret" \
	"$ok_env_session" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "exact example identity" \
	"$ok_env_session" MUDCAST_IDENTITY_SECRET="replace-with-openssl-rand-hex-32" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "period-4 identity" \
	"$ok_env_session" MUDCAST_IDENTITY_SECRET="1234abcd1234abcd1234abcd1234abcd" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "same identity and session secret" \
	"$ok_env_session" "MUDCAST_IDENTITY_SECRET=$GOOD_SESSION" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "uniform identity secret" \
	"$ok_env_session" MUDCAST_IDENTITY_SECRET="yyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyy" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 1 "partial github pair (id only)" \
	"$ok_env_session" "$ok_env_identity" MUDCAST_GITHUB_CLIENT_ID=id
run_case 1 "partial discord pair (secret only)" \
	"$ok_env_session" "$ok_env_identity" MUDCAST_DISCORD_CLIENT_SECRET=sec
run_case 1 "no oauth provider" \
	"$ok_env_session" "$ok_env_identity"
run_case 0 "valid single provider" \
	"$ok_env_session" "$ok_env_identity" MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec
run_case 0 "valid two providers" \
	"$ok_env_session" "$ok_env_identity" \
	MUDCAST_GITHUB_CLIENT_ID=id MUDCAST_GITHUB_CLIENT_SECRET=sec \
	MUDCAST_GOOGLE_CLIENT_ID=g-id MUDCAST_GOOGLE_CLIENT_SECRET=g-sec

echo "preflight-env tests: OK"
