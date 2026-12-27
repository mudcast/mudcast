---
title: Set Up Without Go
description: What players and client developers can use today without a Go toolchain, and what is not published yet.
---

:::note[Release candidate]
`mudcast.org` is not launched, and this project has not published anything to a package registry. You need a hub URL from an operator you trust.
:::

:::caution[Consent first]
Check your MUD's rules and get consent before broadcasting. Start after login. Privacy filters are best-effort.
:::

A hub built with `make release` or from the container image serves the files below at [MUDcast downloads](/downloads/) on that hub.

## Players: pick a route

| Route | Go / Node needed? | File on your hub's `/downloads/` |
|---|---|---|
| Watch in a browser | No / No | None |
| Mudlet package | No / No | `mudcast.mpackage` |
| TinTin++ script (MUDs with `GMCP MUDcast 1`) | No / No | `mudcast.tin` |
| Native `mudcast` binary | No Go, no Node | Listed per system under **Native command line** |
| npm CLI tarball, installed globally (players) | No Go; Node 20+ | `mudcast-0.4.0-dev.tgz` under **npm CLI package (players)** |
| npm client SDK tarball, installed locally in a dev project (developers only) | No Go; Node needed | `mudcast-client-0.2.0.tgz` under **Client SDK package (developers)** |
| npm registry | No | Not published |

Downloads are only as trustworthy as the hub serving them. `SHA256SUMS` detects corruption; it is not a signature. Licenses are in `LICENSE.txt` and `THIRD-PARTY-LICENSES.txt`.

### Mudlet

Download `mudcast.mpackage`, then install it with **Toolbox → Package Manager → Install**. Then:

```text
mc hub https://your-hub.example
mc live 30
mc confirm
```

`mc live` only shows a preview. Nothing is sent until `mc confirm` and browser approval.

### TinTin++

Download `mudcast.tin`. On a MUD with native `GMCP MUDcast 1`, run `#read mudcast.tin` before `#session`. On other MUDs TinTin++ needs the local `mudcast proxy`, so you need a CLI route below (the native binary route needs no Go and no Node.js), or a [source build with Go](/docs/guides/go-live/).

### Direct native binary

Needs no Go and no Node.js. Download the file for your system from [MUDcast downloads](/downloads/) and check it against `SHA256SUMS`. Run it with `--help` for its flags. Treat a binary from a source you do not trust as untrusted.

### npm CLI tarball: global install (players)

This needs Node.js 20 or later, but no Go. Download only the CLI tarball `mudcast-0.4.0-dev.tgz` from [MUDcast downloads](/downloads/) — players do not need the client SDK tarball — then, in the directory containing the downloaded file, run the exact command shown on the downloads page:

```bash
npm install -g --offline ./mudcast-0.4.0-dev.tgz
mudcast --help
```

The `-g` flag installs the `mudcast` command globally for your user. Installing a package runs code on your computer.

### npm registry (only once published)

`npm install -g mudcast` will apply **only once the project announces that the package is published**. Do not run it before then: a registry package with that name may not be from this project.

## Developers

Download `mudcast-client-0.2.0.tgz` from [MUDcast downloads](/downloads/) into your project directory. From that directory run `npm install --offline ./mudcast-client-0.2.0.tgz`. This installs the SDK locally.

Use `import { MUDcastBroadcaster } from "@mudcast/client"` in your JavaScript module. See [Build a Custom Client](/docs/guides/custom-client/) for viewer and broadcaster examples.

To run a hub yourself, build it with Go or use the container build. The project has yet to publish a hub binary.
