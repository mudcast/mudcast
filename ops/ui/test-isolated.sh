# Run only inside the disposable namespace created by rehearse.sh.
test "${MC_DISPOSABLE:-}" = yes || exit 1
set -eu
cd /opt/mudcast
install -m700 /test/install-ui /root/mci
reject_install() {
  if sh /root/mci; then exit 1; fi
  test ! -e ui-live && test ! -e /etc/sudoers.d/mc-ui && test ! -e /usr/local/sbin/mc-ui || exit 1
}
chmod g+w /opt/mudcast
reject_install
chmod g-w /opt/mudcast
chmod o-r web/pair.html
reject_install
chmod o+r web/pair.html
echo corrupted >>/root/mci
reject_install
install -m700 /test/install-ui /root/mci
sh /root/mci
cmp /usr/local/sbin/mc-ui /test/mc-ui
/usr/sbin/visudo -cf /etc/sudoers.d/mc-ui
ui=/usr/local/sbin/mc-ui
cp web/index.html /tmp/before
for file in .ui-lock ui-incoming ui-previous; do
  ln -s /tmp "$file"
  if $ui </test/bundle 2>/dev/null; then exit 1; fi
  rm "$file"
done
for bad in 'web/docs/../../oops' 'web/downloads/x' 'web/assets/.hidden' '/tmp/foo' 'packages/bad'; do
 if printf 'publish\n%s 1 %s\nxend\n' "$bad" "$(printf x|sha256sum|cut -d' ' -f1)" | $ui;then exit 1;fi
done
if head -c 100 /test/bundle | $ui;then exit 1;fi
if $ui extra </test/bundle;then exit 1;fi
cmp /tmp/before web/index.html
echo 'original' >web/index.html
$ui </test/bundle
cmp /tmp/before web/index.html
cmp web/downloads/SHA256SUMS ui-previous/web/downloads/SHA256SUMS
printf 'rollback\n'|$ui
grep -qx original web/index.html
printf 'rollback\n'|$ui
cmp /tmp/before web/index.html
echo PASS
