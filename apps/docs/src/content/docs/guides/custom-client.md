---
title: Build a Custom Client
description: A same-origin JavaScript viewer using @mudcast/core and a consent-gated synthetic producer for a local hub.
---

Welcome in. This page gives you two small working pieces. You can try both with synthetic text on a local hub.

- **Watch a stream.** The viewer below loads `@mudcast/core` from the hub. It needs no Go code and no npm install.
- **Send synthetic text.** The producer sketch below uses a plain `fetch` call. It needs Node.js. It sends to a loopback hub only.

Players do not need the SDK. The player route is the globally installed CLI tarball in [Set Up Without Go](/docs/guides/setup/).

## What you need first

You need a running hub for both examples. For local work, run `mudcast-server` on `http://127.0.0.1:8787` **without** `-require-auth`. Build the hub with Go or run the container image. The [Self-Hosting guide](/docs/guides/self-hosting/) lists both routes. Downloads come from a hub you already run or trust. See [Set Up Without Go](/docs/guides/setup/).

## Packaged SDK route

If you are building a real bridge or TUI, use the packaged SDK. Download `mudcast-client-0.2.0.tgz` from your hub's [MUDcast downloads](/downloads/). Install it locally in your development project. Do not install it globally. Leave out `-g`:

```bash
npm install --offline ./mudcast-client-0.2.0.tgz
```

Then import it in your project with `import { MUDcastBroadcaster } from "@mudcast/client"`. The package README lives at `packages/client/README.md` in the repository. It lists consent, pairing, panic and limit rules.

## Consent and origin rules

- Publish only text you have permission to share. Never send logins, tells, party or staff chat, or tokens. These examples use synthetic text.
- Serve browser pages from the **same origin** as the hub. Pairing and ingest reject other origins.
- Do not work around that check: no CORS proxy, no rewriting or stripping of the `Origin` header.
- A non-browser program sends no `Origin`. That does not grant permission to publish. Hubs that require auth need RFC 8628 pairing approved by a person.

## Viewer with `MUDcastClient`

`MUDcastClient` from `@mudcast/core` (the hub serves it at `/packages/core/index.js`) is a read-only viewer. Put these two files in your hub's `-web-dir`. The default web directory is `web`. The default packages directory is `packages`. Start the hub from a directory where those defaults fit. Or pass `-web-dir` and `-packages-dir` yourself.

`custom-viewer.html`:

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Custom MUDcast viewer</title>
</head>
<body>
  <p id="status" role="status">Connecting</p>
  <pre id="log" role="log" aria-live="off" tabindex="0" aria-label="Stream text"></pre>
  <script type="module" src="./custom-viewer.js"></script>
</body>
</html>
```

`custom-viewer.js`:

```js
import { MUDcastClient, stripAnsi } from "/packages/core/index.js";

const streamId = new URLSearchParams(location.search).get("stream") || "custom-sample";
const client = new MUDcastClient(streamId, location.origin);
const log = document.querySelector("#log");
const status = document.querySelector("#status");

// textContent, never innerHTML: stream text is untrusted.
const render = () => { log.textContent = stripAnsi(client.lines.join("")); };
// `init` sets client.state (live, ended, ...) but emits no status event, and
// an exit frame emits `ended` only, so sync the status line on those too.
const syncStatus = () => { status.textContent = client.state; };
client.addEventListener("init", () => { render(); syncStatus(); });
client.addEventListener("output", render);
client.addEventListener("status", syncStatus);
client.addEventListener("ended", syncStatus);
client.addEventListener("error", (event) => { status.textContent = event.detail.message; });
client.connect();
```

For a complete accessible player, use the [`<mudcast-player>` embed](/docs/guides/mud-admins/) instead. The embed example shows the hub URL and stream ID attributes to set.

## Producer with a plain fetch sketch

This is a plain `fetch` sketch of `POST /v1/ingest/batch`, not a published SDK. It refuses to run without consent and refuses non-loopback hubs. Save it as `sample-producer.mjs`:

```js
export async function broadcastSample(hub, { consent = false, fetch: send = fetch } = {}) {
  if (consent !== true) throw new Error("consent required: nothing was sent");
  const url = new URL("/v1/ingest/batch", hub);
  if (url.protocol !== "http:" || !["127.0.0.1", "localhost", "[::1]"].includes(url.hostname)) {
    throw new Error("this sample only publishes to a loopback hub");
  }
  const sessionId = crypto.randomUUID();
  const body = JSON.stringify({
    batch_id: crypto.randomUUID(),
    stream_id: "custom-sample",
    session_id: sessionId,
    hello: {
      type: "hello",
      protocol: "mcsp/0.2",
      meta: {
        stream_id: "custom-sample",
        session_id: sessionId,
        title: "Synthetic sample",
        mud: "local.example",
        broadcaster: "sample",
        broadcaster_type: "human",
        capabilities: { verified_mud: false, privacy_mode: "none", delay_enforced: false, profiles: ["basic"] },
        retention: { allow_clips: false, allow_vod: false },
        delay_sec: 30,
      },
    },
    frames: [{ seq: 1, dt_ms: 0, code: "o", data: "You are standing in a synthetic room.\r\n" }],
  });
  const response = await send(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    redirect: "error",
    body,
  });
  if (!response.ok) throw new Error(`hub rejected the batch: HTTP ${response.status}`);
  return response.json();
}

if (globalThis.process?.argv[2] === "--consent") {
  console.log(await broadcastSample("http://127.0.0.1:8787", { consent: true }));
}
```

Try the full loop in this order:

1. Start the hub without `-require-auth`.
2. Run `node sample-producer.mjs --consent`. Leave out `--consent` and the sample sends nothing.
3. Open `http://127.0.0.1:8787/custom-viewer.html`. Add `?stream=custom-sample` only if you changed the stream ID.
4. Wait for the delay to pass. The sample asks for 30 seconds. A hub floor can make the wait longer. The line appears when it publishes.

The sample sends one batch and no exit frame. A real producer also needs increasing `seq`. It needs identical-body retries with the same `batch_id`. It needs panic confirmation and a clean stop. The packaged SDK handles those parts for you. See the [protocol reference](/docs/reference/protocol/).

To check this page without a hub, run `node --test docs/docs.test.mjs` from the repository root. The test imports the producer sketch with a fake `fetch`. It also checks the viewer imports against `@mudcast/core`. Run `node --test apps/docs/regressions.test.mjs` to run the printed viewer against `@mudcast/core` with a fake socket, including the late-join status line.

## Next steps for a bridge or TUI

- Building a server-side JavaScript bridge that your own browser page controls (browser → your bridge → hub → viewer), with pairing approval, synthetic text, panic, and stop? Read [Build a Web Bridge (JavaScript)](/docs/guides/web-bridge/). It uses the packaged SDK below from a local checkout and embeds a tested, zero-dependency example.
- Read the [protocol reference](/docs/reference/protocol/). It links the normative spec and the golden fixtures.
- Use the packaged SDK route above for JavaScript and TypeScript work.
- For a Go bridge, read the [Native Server SDK guide](/docs/guides/native-server/). The `sdk/go` directory in the repository holds the Go SDK.
- If you work from a repository checkout, read `skills/mudcast-integration/SKILL.md`. It covers bridge and TUI pairing, panic, mask and synthetic test rules. Follow the local checkout copy.
