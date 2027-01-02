#!/bin/bash
# Run from repository root after make site. No network or host root access.
set -eu
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
mkdir -p "$d/uit" "$d/sample"
cp -r dist/{web,packages} "$d/sample/"
mkdir -p "$d/sample/web/downloads"
echo fixture >"$d/sample/web/downloads/SHA256SUMS"
sh ops/ui/assemble.sh >"$d/uit/install-ui"
cp ops/ui/mc-ui ops/ui/test-isolated.sh "$d/uit/"
python3 ops/ui/bundle.py >"$d/uit/bundle"
bwrap --unshare-all --uid 0 --gid 0 --ro-bind /usr /usr \
  --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
  --ro-bind /etc /etc --tmpfs /etc/sudoers.d --tmpfs /usr/local/sbin \
  --tmpfs /root --tmpfs /tmp --dev /dev --proc /proc --ro-bind "$d/uit" /test \
  --ro-bind "$d/sample" /sample --dir /opt/mudcast --chdir /opt/mudcast \
  /bin/sh -ec 'cp -r /sample/web /sample/packages .; chmod -R go-w .; chmod -R a+r .; MC_DISPOSABLE=yes sh /test/test-isolated.sh'
