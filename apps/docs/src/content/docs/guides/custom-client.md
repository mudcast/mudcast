---
title: Build a Custom Client
description: A same-origin JavaScript viewer using @mudcast/core and a consent-gated synthetic producer for a local hub.
---

These examples use no Go code and no npm install: the viewer loads `@mudcast/core` from the hub, and the producer sketch is a plain `fetch` call. Players do not need the SDK — the player route is the globally installed CLI tarball in [Set Up Without Go](/docs/guides/setup/).

For a packaged producer SDK instead (developers only), download `mudcast-client-0.2.0.tgz` from your hub's [MUDcast downloads](/downloads/) and install it locally in your development project — not globally, without `-g`:

```bash
npm install --offline ./mudcast-client-0.2.0.tgz
```

Then import it in your project as `import { MUDcastBroadcaster } from "@mudcast/client";`. The examples need a running hub. For local work that is `mudcast-server` on `http://127.0.0.1:8787` **without** `-require-auth`. See [Set Up Without Go](/docs/guides/setup/).

## Consent and origin rules

- Publish only text you have permission to share. Never send logins, tells, party or staff chat, or tokens. These examples use synthetic text.
- Serve browser pages from the **same origin** as the hub. Pairing and ingest reject other origins.
- Do not work around that check: no CORS proxy, no rewriting or stripping of the `Origin` header.
- A non-browser program sends no `Origin`. That does not grant permission to publish. Hubs that require auth need RFC 8628 pairing approved by a person.

## Viewer with `MUDcastClient`

`MUDcastClient` from `@mudcast/core` (the hub serves it at `/packages/core/index.js`) is a read-only viewer. Put these two files in your hub's `-web-dir`.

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
client.addEventListener("init", render);
client.addEventListener("output", render);
client.addEventListener("status", () => { status.textContent = client.state; });
client.addEventListener("error", (event) => { status.textContent = event.detail.message; });
client.connect();
```

For a complete accessible player, use `<mudcast-player>` instead.

## Producer over HTTPS micro-batch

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

Run `node sample-producer.mjs --consent`, then open `http://127.0.0.1:8787/custom-viewer.html`. The line appears after the 30-second delay (longer if the hub sets a higher floor).

The sample sends one batch and no exit frame. A real producer also needs increasing `seq`, identical-body retries with the same `batch_id`, panic confirmation and a clean stop. See the [protocol reference](/docs/reference/protocol/).
