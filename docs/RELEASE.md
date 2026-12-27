# Release build

Nothing here publishes, uploads or deploys.

## Steps

```sh
make clean              # make cli does not empty dist/cli/ here, so start clean
make release            # all gates, site, hub binary, CLI builds, downloads, verify, route smoke
make docker             # optional container image
make rehearse           # optional local rehearsal of that image
```

`make release` requires `packages/client` and `scripts/build-cli.sh` or
`scripts/build-cli.mjs`. `make site` (and so `make smoke`) rebuilds `dist/web/`,
which removes staged downloads. To restage them afterwards, run
`make cli downloads verify-downloads`.

## Test tools

Mudlet tests need `redis-server`. The TinTin++ end-to-end test needs `tt++` and
util-linux `script`. Both skip when the tool is missing, so check the skip count
before calling a release tested.

## Downloads

A hub serving `dist/web/` offers them at `/downloads/`. None of them need Go.
Native binaries need no Node.js either. The npm tarballs need Node.js:

- Players install only the CLI tarball, globally:
  `npm install -g --offline ./mudcast-0.4.0-dev.tgz`
- Developers install only the client SDK tarball, locally in a development
  project (never globally):
  `npm install --offline ./mudcast-client-0.2.0.tgz`

Also offered: `mudcast.mpackage` for Mudlet, `mudcast.tin` for TinTin++,
`LICENSE.txt`, `THIRD-PARTY-LICENSES.txt` and `SHA256SUMS`.

The container image builds and includes them.

## Manual checks

- Install `mudcast.mpackage` in the Mudlet GUI and run `mc help`.
- Run each native binary on its target operating system.
- Run `make verify-downloads`: it checks `SHA256SUMS`, then installs the CLI
  tarball alone into a global prefix and the SDK tarball alone into a local
  project, offline.
- Open `/downloads/` and confirm the page shows the exact global CLI command
  and the exact local SDK command above, using the staged file names.
- `SHA256SUMS` detects corruption. It is not a signature.
