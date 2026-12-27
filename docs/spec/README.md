# MUDcast Protocol Specifications

All specification documents in this directory are dedicated to the public domain under **CC0-1.0** so anyone can implement independent MUDcast producers, servers, directories, and viewers without restriction.

- [`MCSP-v0.2.md`](MCSP-v0.2.md) — MUDcast Streaming Protocol (v0.2 Draft), `.mcast` replay format, capability model, single publication timeline, and privacy rules.
- `fixtures/` — CC0 golden files: `batch.json`, `replay.ndjson`, `envelopes.json` (hello/welcome/ack/error/batch-ack/init/directory row), `scenarios.json` (virtual-clock scenarios), plus `conformance.test.mjs` and `standalone-consumer.test.mjs`.

## No-write replay reader

Replay a `.mcast` file locally; nothing is sent to any hub:

```js
import { parseMcast, McastReplayer } from "../../packages/core/index.js";
import { readFileSync } from "node:fs";
const replay = new McastReplayer(parseMcast(readFileSync("fixtures/replay.ndjson", "utf8")));
replay.seek(replay.frames.length); // reconstruct terminal/GMCP/agent state locally
console.log(replay.gmcpLatest, replay.recentAgent);
```
