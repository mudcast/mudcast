---
title: Set Up Without Go
description: What players and client developers can use today without a Go toolchain, and what is not published yet.
---

:::note[Release candidate]
`mudcast.org` is in private preview. The CLI is available from [Downloads](/downloads/). No public npm release is available yet. You need a hub URL from an operator you trust.
:::

:::caution[Consent first]
Check your MUD's rules and get consent before broadcasting. Start after login. Privacy filters are best-effort.
:::

A hub built with `make release` or from the container image serves the files below at [MUDcast downloads](/downloads/) on that hub.

## Players: pick a route

| Route | Go / Node needed? | File on your hub's `/downloads/` |
|---|---|---|
| Watch in a browser | No / No | None. Open the watch link you were given |
| Mudlet package | No / No | `mudcast.mpackage` |
| TinTin++ script | No / No | `mudcast.tin` |
| Native `mudcast` binary | No Go, no Node | Listed per system under **Native command line** |
| npm CLI tarball, installed globally (players) | No Go, Node 20+ | `mudcast-0.4.0-dev.tgz` under **npm CLI package (players)** |
| npm client SDK tarball, installed locally in a dev project (developers only) | No Go, Node needed | `mudcast-client-0.2.0.tgz` under **Client SDK package (developers)** |
| npm registry | No | Not published |

Downloads are only as trustworthy as the hub serving them. `SHA256SUMS` detects corruption. It is not a signature. Licenses are in `LICENSE.txt` and `THIRD-PARTY-LICENSES.txt`.

### Mudlet

Download `mudcast.mpackage`. In the Mudlet profile you play in, open **Toolbox → Package Manager → Install** and select the file. Type `mc help` in the Mudlet command bar. You should see the MUDcast help list. It lists `mc live` first.

`mc` commands are Mudlet commands. Type them in the Mudlet command bar. They work on any MUD. They are not in-game commands. Then run:

```text
mc hub https://your-hub.example
mc live 30
mc confirm
```

`mc live` only shows a preview. Nothing is sent until `mc confirm` and browser approval. Check the Hub line in the preview. It must name the hub you set. After `mc confirm`, Mudlet prints a pairing code and an approval link. Open the link and approve the code in your browser. Back in Mudlet you should see a PUBLIC or UNLISTED line and a Watch link.

### TinTin++

Download `mudcast.tin`. You use the file in two different ways. Pick the bullet that matches your MUD.

- Your MUD speaks native `GMCP MUDcast 1`. Run `#read mudcast.tin` before `#session`. You should see `[MUDcast] TinTin++ script loaded. Type dp help for commands.` Type `dp help` to see the `dp` commands. `dp` commands are TinTin++ script commands. Type them in TinTin++ input. They are not in-game commands.
- Your MUD does not speak native `GMCP MUDcast 1`. Start the local `mudcast proxy` first. Connect TinTin++ to `127.0.0.1:7777`. Type `##live` there. Or load `mudcast.tin` and type `mclive`. That one-word TinTin++ alias sends `##live` for you.

Players without Go use the native binary route or the npm tarball route below. See [Go live](/docs/guides/go-live/) for the full proxy and TinTin++ steps.

### Direct native binary

Needs no Go and no Node.js. Download the file for your system from [MUDcast downloads](/downloads/). File names include your system. Examples are `mudcast-linux-x64` and `mudcast-darwin-arm64`. The Windows file name ends in `.exe`.

On macOS and Linux, make the file executable first. Run `chmod +x FILENAME`. Use your downloaded file name in place of `FILENAME`. Check the file against `SHA256SUMS` on the downloads page. On Linux, run `sha256sum FILENAME`. On macOS, run `shasum -a 256 FILENAME`. On Windows, run `Get-FileHash FILENAME -Algorithm SHA256` in PowerShell. The hash for your file name must match the line in `SHA256SUMS`.

Run `./FILENAME --help` on macOS and Linux. On Windows, run `.\FILENAME --help`. You should see Usage lines. The first one is `mudcast proxy [flags] <host:port>`. Treat a binary from a source you do not trust as untrusted.

### npm CLI tarball: global install (players)

This needs Node.js 20 or later, but no Go. First check your Node version. Run `node --version`. It should show v20 or later. Download only the CLI tarball `mudcast-0.4.0-dev.tgz` from [MUDcast downloads](/downloads/). Players do not need the client SDK tarball. In the directory containing the downloaded file, run the command shown on the downloads page:

```bash
npm install -g --offline ./mudcast-0.4.0-dev.tgz
mudcast --help
```

You should see the same Usage lines as the native binary route. This provides the `mudcast` command. Installing a package runs code on your computer.

### npm registry (only once published)

`npm install -g mudcast` works **only once the project announces that the package is published**. Do not run it before then. A registry package with that name may not be from this project.

## Developers

Download `mudcast-client-0.2.0.tgz` from [MUDcast downloads](/downloads/) into your project directory. From that directory run `npm install --offline ./mudcast-client-0.2.0.tgz`. This installs `@mudcast/client` into your project.

Use `import { MUDcastBroadcaster } from "@mudcast/client"` in your JavaScript module. See [Build a Custom Client](/docs/guides/custom-client/) for viewer and broadcaster examples.

To run a hub yourself, build it with Go or use the container build. See the [self-hosting guide](/docs/guides/self-hosting/). The project has yet to publish a hub binary.
