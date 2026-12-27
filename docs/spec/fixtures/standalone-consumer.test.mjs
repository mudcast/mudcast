// A viewer written from the spec alone: Node built-ins only, no MUDcast packages.
import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";

const read = (name) => readFileSync(new URL(name, import.meta.url), "utf8");

test("a standalone consumer replays the fixture and matches the batch", () => {
  const batch = JSON.parse(read("batch.json"));
  const [first, ...rest] = read("replay.ndjson").split("\n").filter(Boolean);
  const header = JSON.parse(first);
  assert.equal(header.format, "mcast");
  assert.equal(header.version, 3);
  assert.equal(header.protocol, batch.hello.protocol);
  const events = rest.map((line) => {
    const [dt_ms, code, data] = JSON.parse(line);
    return { dt_ms, code, data };
  });
  assert.deepEqual(events, batch.frames.map(({ dt_ms, code, data }) => ({ dt_ms, code, data })));
});
