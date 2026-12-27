# mudcast CLI

One package containing the native `mudcast` binary for Linux, macOS and Windows on x64 and arm64.
It needs Node 20 or newer. It needs no Go toolchain, runs no install scripts and downloads nothing.

## Build (maintainers, needs Go and npm)

```bash
node scripts/build-cli.mjs
```

Output in `dist/cli/`:

- `mudcast-<version>.tgz`: the self-contained npm package
- `release/mudcast-<platform>-<arch>[.exe]`: standalone binaries
- `release/LICENSE`, `release/THIRD_PARTY_LICENSES.txt`: ship these with any standalone binary
- `SHA256SUMS`: checksums for all of these (`cd dist/cli && sha256sum -c SHA256SUMS`)

The tarball carries the same two license files. The third-party notices are read from the Go
toolchain and module sources used for the build, and the build fails if a license file is missing.

Package on Linux or macOS. Windows filesystems do not keep the executable bit.

## Install

```bash
npm install -g ./mudcast-<version>.tgz
mudcast version
```

The package is marked `private`, so `npm publish` refuses it.

## Verify

```bash
node --test packages/cli/test/launcher.test.mjs   # launcher only; no build needed
node --test scripts/build-cli-install-check.mjs   # offline global install of the built tarball
```
