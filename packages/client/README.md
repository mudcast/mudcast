# @mudcast/client

Broadcaster SDK for custom MUD clients (MCSP v0.2 over `POST /v1/ingest/batch`). Zero build, no runtime dependencies, TypeScript declarations included. Not published to npm; import it from this repository.

Runs in Node 20.3+ and in browser pages served from the **same origin as the hub** (the hub rejects cross-origin ingest).

## Usage

```js
import { MUDcastBroadcaster } from './packages/client/index.js';

const cast = new MUDcastBroadcaster({ hubUrl: 'https://hub.example', title: 'My run', mud: 'My MUD', delaySec: 90 });

// From a deliberate "Go live" action only:
const pairing = await cast.pair({ consent: true });   // omit for hubs that accept anonymous ingest
show(pairing.verificationUri, pairing.userCode);      // the user approves in a browser
await pairing.complete();
await cast.start({ consent: true });

cast.writeOutput(textYouChoseToShare);
cast.setSensitive(true);    // password prompt: writes are dropped
cast.setSensitive(false);

await cast.stop();          // { confirmed }
await cast.panic();         // { confirmed }
cast.status();
```

Demo with synthetic text, against a local hub (`go run ./cmd/mudcast-server`): `node packages/client/example.mjs --go-live [--pair]`.

## Behaviour

- **Nothing is captured automatically.** Only what you pass to `writeOutput` / `writeGMCP` is sent. There is no filtering: never pass keystrokes, login or password text, private tells or party chat you do not have consent to share.
- `privacyMode` is `none` unless you declare `heuristic` for your own filter. `structural` and `verified_mud` cannot be claimed.
- **HTTPS** is required except on loopback. Redirects are refused. The pairing token is held in memory only, never returned or stored.
- **Stop** ends capture, sends the queue, then ends the stream. Sent output still publishes after the delay. If `confirmed` is false, call `stop()` again.
- **Panic** ends capture at once, discards the local queue, aborts the in-flight request and sends a purge ahead of everything else. The purge is **unconfirmed until `confirmed: true`**; call `panic()` again to retry. It works after `stop()`. It cannot recall published content, so `delaySec: 0` leaves nothing to purge.
- If delivery fails after four attempts, `state` becomes `error` and capture stops. `stop()` retries the same batch.
- An instance is single use. After stop or panic, create a new one (and pair again).

## Limits

| Limit | Value |
|---|---|
| Encoded frame | 32,000 bytes (long output is split; oversized GMCP throws) |
| Batch | 64 frames, 256 KiB of frames, one ordinary batch in flight |
| Local queue | 1 MiB; a write that does not fit returns `false` and counts in `droppedWrites` |
| Flush / heartbeat / request timeout | 250 ms / 10 s / 10 s (configurable) |

Not included: WebSocket ingest, mask or delay changes mid-stream, markers, AI traces, Ed25519 attestation, resume across restarts, hubs mounted under a path.

Read-only replay is not part of this package: use the documented no-write `McastReplayer` snippet in `docs/spec/README.md`.

Tests: `npm test` in this directory (the hub test needs Go and builds `cmd/mudcast-server` into a temporary directory).
