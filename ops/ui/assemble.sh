#!/bin/sh
set -eu
cd "$(dirname "$0")"
digest=$(sha256sum mc-ui)
sed "s/@HASH@/${digest%% *}/" install
cat mc-ui
