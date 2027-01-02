# @mudcast/client

Broadcaster SDK for custom MUD clients (MCSP v0.2 over `POST /v1/ingest/batch`). Zero build, no runtime dependencies, TypeScript declarations included. No npm registry release is published yet. Import it from this repository checkout. Or install the hub tarball `mudcast-client-0.2.0.tgz` locally in your project. The [setup guide](../../apps/docs/src/content/docs/guides/setup.md) lists both routes. The [custom client guide](../../apps/docs/src/content/docs/guides/custom-client.md) walks through a viewer and a plain `fetch` producer.

Runs in Node 20.3+ and in browser pages served from the **same origin as the hub** (the hub rejects cross-origin ingest). For a first synthetic test, point `hubUrl` at a loopback hub such as `http://127.0.0.1:8787`.

## Usage

```js
import { MUDcastBroadcaster } from './packages/client/index.js';

const cast = new MUDcastBroadcaster({ hubUrl: 'https://hub.example', title: 'My run', mud: 'My MUD', delaySec: 90 });

// From a deliberate "Go live" action only. Pair only if your hub requires auth.
if (hubRequiresAuth) {
  const pairing = await cast.pair({ consent: true });
  show(pairing.verificationUri, pairing.userCode);      // the user approves in a browser
  await pairing.complete();
}
await cast.start({ consent: true });

cast.writeOutput(textYouChoseToShare);
cast.writeGMCP('Char.Vitals', { hp: 64, maxHp: 80 });   // public packages only
cast.setSensitive(true);    // password prompt: writes are dropped
cast.setSensitive(false);

await cast.stop();          // { confirmed }
await cast.panic();         // { confirmed }
cast.status();
```

Demo with synthetic text only. Start a local hub from the repository root with `go run ./cmd/mudcast-server`. Then run `node packages/client/example.mjs --go-live [--pair]`. Add `--pair` only for a hub that requires auth. Set `MUDCAST_HUB_URL` to use another hub origin. The demo prints the watch URL after `start()`. Type `status`, `stop` or `panic` to control it. Those typed commands never broadcast.

## Behaviour

- **Nothing is captured automatically.** Only what you pass to `writeOutput` / `writeGMCP` is sent. There is no filtering: never pass keystrokes, login or password text, private tells or party chat you do not have consent to share.
- `privacyMode` is `none` unless you declare `heuristic` for your own filter. `structural` and `verified_mud` cannot be claimed.
- **Pairing delay is a request, not a guarantee.** `pair()` discloses `delaySec` (including explicit `0`) on the approval page, which labels it as requested and shows the hub's minimum floor if it has one. The enforced delay is `status().effectiveDelaySec` from the ingest ack, which applies `max(delaySec, hub floor, game policy floor)`. Legacy hubs without delay disclosure may still display `0s` on their own lookup page.
- **HTTPS** is required except on loopback. Redirects are refused. The pairing token is held in memory only, never returned or stored.
- **Stop** ends capture, sends the queue, then ends the stream. Sent output still publishes after the delay. If `confirmed` is false, call `stop()` again: it resends the unconfirmed batch unchanged (the exit batch included) and finishes once the hub acknowledges it.
- **Panic** ends capture at once, discards the local queue, aborts the in-flight request and sends a purge ahead of everything else. The purge is **unconfirmed until `confirmed: true`**. Call `panic()` again to retry. It works after `stop()`. It cannot recall published content. A `delaySec: 0` stream has nothing left to purge.
- If delivery fails after four attempts, `state` becomes `error` and capture stops. `stop()` retries the same batch, byte for byte; when the failed batch was already the exit batch, the retry ends the stream by resending it alone.
- Call `status()` any time. It reports `effectiveDelaySec` from the hub ack. It also reports queued bytes and dropped writes. Call `flush()` to send queued output on demand. Call `forget()` after stop or a confirmed panic to drop the in-memory token.
- An instance is single use. After stop or panic, create a new one (and pair again).

## Limits

| Limit | Value |
|---|---|
| Encoded frame | 32,000 bytes. Long output is split. Oversized GMCP throws. |
| Batch | 64 frames, 256 KiB of frames, one ordinary batch in flight |
| Local queue | 1 MiB. A write that does not fit returns `false` and counts in `droppedWrites`. |
| Flush / heartbeat / request timeout | 250 ms / 10 s / 10 s (configurable) |

Not included: WebSocket ingest, mask or delay changes mid-stream, markers, AI traces, Ed25519 attestation, resume across restarts, hubs mounted under a path.

Building a Telnet bridge or TUI? Read the [`mudcast-integration` skill](../../skills/mudcast-integration/SKILL.md) in this repository first. It covers pairing, panic confirmation, mask rules and synthetic evidence. Follow the local checkout copy.

Read-only replay lives in `@mudcast/core`. Use the no-write `McastReplayer` snippet in [`docs/spec/README.md`](../../docs/spec/README.md). That snippet imports `parseMcast` and `McastReplayer` with a path relative to `docs/spec/`. It sends nothing to a hub.

Tests use synthetic text only. Run `node --test ./client.test.mjs` for the offline tests. They use a fake `fetch` and need no network. Run `npm test` for both test files. The hub test needs Go. It builds `cmd/mudcast-server` into a temporary directory and runs it on loopback.
