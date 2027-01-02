# MUDcast frontend deployment on the private Debian host

The operator installs the output of `sh ops/ui/assemble.sh` once, from root-owned `/root/mci` after comparing SHA-256 against a trusted local build. Requires Linux renameat2, Python 3, sudo, and a root-owned static tree. The installer converts web and packages to links through ui-live using exact copies of the originals. Retire the old directory-replacement installers.

The deploy key can publish arbitrary browser code on the MUDcast origin, including the sign-in and pairing pages. Treat it as a production credential. The helper does not authenticate the release author. Per-file hashes check transport integrity. Keep the deploy account out of general sudo groups.

After review and gates, from the repository root with a fresh dist:

```bash
set -o pipefail
python3 ops/ui/bundle.py | ssh -T darkpawns 'sudo -n /usr/local/sbin/mc-ui'
```

Verify the served homepage, pairing, docs, player and core hashes against dist and check downloads separately. The helper checks required files before and after activation. A browser or HTTP failure needs explicit rollback after checking no intervening release occurred:

```bash
printf 'rollback\n' | ssh -T darkpawns 'sudo -n /usr/local/sbin/mc-ui'
```

Rollback exchanges the current and previous versions. Repeating it reactivates the other version. The first rollback target becomes available after the first publish. Coordinate any separate root-managed downloads updates with both versions. To revoke future invocations, remove /etc/sudoers.d/mc-ui as root.
