import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { parseMcast, McastReplayer } from "../../../packages/core/index.js";
const read = (name) => readFileSync(new URL(name, import.meta.url), "utf8");

// Report the first differing event with protocol + transport (F1-04).
export function firstDifference(expected, actual) {
  const n = Math.max(expected.length, actual.length);
  for (let i = 0; i < n; i++) {
    if (JSON.stringify(expected[i]) !== JSON.stringify(actual[i])) {
      return { index: i, expected: expected[i], actual: actual[i] };
    }
  }
  return null;
}
function assertEvents(expected, actual, protocol, transport) {
  const diff = firstDifference(expected, actual);
  if (diff) {
    throw new Error(
      `protocol=${protocol} transport=${transport}: first difference at event ${diff.index}: ` +
      `expected ${JSON.stringify(diff.expected)}, actual ${JSON.stringify(diff.actual)}`);
  }
}

test("v0.2 batch and replay carry the same public events", () => {
  const batch = JSON.parse(read("batch.json"));
  const { frames, header } = parseMcast(read("replay.ndjson"));
  assert.equal(header.protocol, batch.hello.protocol);
  assertEvents(batch.frames,
    frames.map(({ seq, dt_ms, code, data }) => ({ seq, dt_ms, code, data })),
    header.protocol, "http-batch/mcast-replay");
});

test("first-difference reporting names protocol, transport and event index", () => {
  assert.throws(() => assertEvents([{ seq: 1 }, { seq: 2 }], [{ seq: 1 }, { seq: 9 }], "mcsp/0.2", "websocket"),
    /protocol=mcsp\/0\.2 transport=websocket: first difference at event 1/);
});

test("bundled scripted replay labels the agent and demonstrates the outcome", () => {
  const { frames, header } = parseMcast(read("../../../apps/web/public/sample.mcast"));
  assert.equal(header.agent.harness, "Scripted sample"); // legacy free text in apps/web sample (out of fixtures scope)
  assert.equal(header.capabilities.verified_mud, false);
  assert.ok(frames.some(f => f.code === "a" && f.data.choice === "buy bread"));
  assert.match(frames.at(-1).data, /Errand complete/);
});

test("golden envelopes agree across hello/welcome/ack/error/init/directory", () => {
  const env = JSON.parse(read("envelopes.json"));
  assert.equal(env.welcome.protocol, env.hello.protocol);
  assert.equal(env.welcome.last_seq, env.hello.resume_from_seq);
  assert.equal(env.ack.seq, 7);
  assert.equal(env.error.error.seq, 4);
  assert.equal(env.unsupported_protocol.error.code, "unsupported_protocol");
  assert.equal(env.batch_ack.accepted + env.batch_ack.deduplicated, 3);
  assert.deepEqual(Object.keys(env.watch_init.init.recent_agent[0]).sort(), ["choice", "step"]); // minimal a frame
  assert.ok(["scripted-demo", "autonomous", "human-intervention"].includes(env.directory_row.agent.harness));
  assert.equal(env.clip_refusal_http.body.code, "clips_disabled");
});

test("scenario fixtures: virtual clock, gaps, resume, delay, mask, panic, recovery, clip refusal, end", () => {
  const { protocol, scenarios } = JSON.parse(read("scenarios.json"));
  const env = JSON.parse(read("envelopes.json"));
  const byName = new Map();
  for (const s of scenarios) {
    byName.set(s.name, s);
    for (let i = 1; i < s.steps.length; i++) {
      assert.ok(s.steps[i].t_ms >= s.steps[i - 1].t_ms, `${s.name}: virtual clock regressed at step ${i}`);
    }
  }
  const split = byName.get("non-ascii-split-reads");
  assert.equal(split.steps.map(s => s.frame.data).join(""), split.expected.scrollback);

  const gaps = byName.get("sequence-gaps");
  const next = new Map(); const missing = [];
  for (const s of gaps.steps) {
    const { pane } = s.frame; const want = next.get(pane) ?? s.frame.seq;
    for (let q = want; q < s.frame.seq; q++) missing.push({ pane, missing: q });
    next.set(pane, s.frame.seq + 1);
  }
  assert.deepEqual(missing, gaps.expected.gaps.map(g => ({ pane: g.pane, missing: g.missing[0] })));

  const resume = byName.get("reconnect-resume");
  assert.equal(resume.steps[1].welcome.last_seq, resume.steps[0].hello.resume_from_seq);
  assert.equal(resume.steps[2].frame.seq, resume.expected.next_seq);

  const delay = byName.get("delay-change");
  const status = delay.steps[1].frame.data;
  assert.ok(Object.hasOwn(status, "delay_sec") && status.delay_sec === delay.expected.requested_delay_sec);
  assert.equal(delay.steps[0].t_ms + delay.expected.effective_delay_sec * 1000, 10_000); // hub minimum, not t+1000

  const masked = byName.get("masked-room-info");
  assert.equal(masked.steps[0].init.mask, "map");
  assert.ok(!("Room.Info" in masked.steps[0].init.gmcp_latest));
  assert.equal(masked.expected.room_info_present, false);

  const panic = byName.get("panic");
  assert.equal(panic.steps[1].ack.seq, panic.steps[0].frame.seq);
  assert.equal(panic.steps[1].ack.seq, panic.expected.ack_seq);
  assert.deepEqual(panic.steps[2].init.scrollback, []);
  assert.deepEqual(panic.steps[2].init.gmcp_latest, {});
  assert.deepEqual(panic.steps[2].init.recent_agent, []);

  const recovery = byName.get("blackout-recovery");
  assert.equal(recovery.steps.at(-1).init.gmcp_latest["Room.Info"].name, recovery.expected.room_name);

  const clip = byName.get("clip-refusal");
  assert.equal(clip.expected.status, env.clip_refusal_http.status);
  assert.equal(clip.expected.code, env.clip_refusal_http.body.code);

  const end = byName.get("end");
  assert.equal(end.steps[0].frame.data.reason, end.expected.reason);
  assert.equal(end.steps[1].init.state, end.expected.state);
  assert.equal(protocol, "mcsp/0.2");
});

test("no-write replay reader reconstructs state locally (McastReplayer snippet)", () => {
  const replay = new McastReplayer(parseMcast(read("replay.ndjson")));
  replay.seek(replay.frames.length);
  assert.equal(replay.frames.length, 3);
  assert.equal(replay.recentAgent.at(-1).choice, "east");
});

test("non-ASCII bytes split mid-codepoint decode without replacement", () => {
  const buf = Buffer.from(read("replay.ndjson"), "utf8");
  const i = buf.indexOf(0xc3); // first byte of "é"
  assert.ok(i > 0);
  const dec = new TextDecoder("utf-8");
  const text = dec.decode(buf.subarray(0, i + 1), { stream: true }) + dec.decode(buf.subarray(i + 1), { stream: false });
  assert.ok(text.includes("Café square"));
  assert.ok(!text.includes("\uFFFD"));
});
