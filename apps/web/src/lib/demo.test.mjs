import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  DEMO_DURATION_MS, DEMO_HUB_URL, HOLD_FROM_MS, HOLD_UNTIL_MS, REPLY_MS,
  demoFrames, demoInit, demoSocket, isDemoPath, isDemoQuery, isDemoRoute, playDemo,
} from "./demo.ts";
import { formatCapabilities, parseMcast, stripAnsi } from "../../../../packages/core/index.js";

const frames = demoFrames();
const gmcp = (pkg) => frames.filter((f) => f.code === "g" && f.data.pkg === pkg);

describe("demo script", () => {
  it("is ordered, with the sequence numbers a player requires", () => {
    frames.forEach((f, i) => {
      assert.equal(f.seq, i + 1);
      if (i) assert.ok(f.at >= frames[i - 1].at, `frame ${i} goes back in time`);
    });
    assert.deepEqual([frames.at(-1).code, frames.at(-1).at], ["x", DEMO_DURATION_MS]);
  });

  it("changes room by 3s, finishes a fight by 10s and then holds still for 3s", () => {
    assert.ok(gmcp("Room.Info")[0].at < 3000);
    const combat = gmcp("Char.Combat").filter((f) => f.at < HOLD_FROM_MS);
    assert.ok(combat.length >= 4);
    assert.ok(combat[0].at >= 3000);
    assert.equal(combat.at(-1).data.data.fighting, false);
    assert.ok(new Set(gmcp("Char.Vitals").filter((f) => f.at < HOLD_FROM_MS).map((f) => f.data.data.hp)).size >= 3);
    assert.ok(HOLD_UNTIL_MS - HOLD_FROM_MS >= 3000);
    assert.deepEqual(frames.filter((f) => f.at >= HOLD_FROM_MS && f.at < HOLD_UNTIL_MS), []);
  });

  it("keeps the prompt, vitals and exits consistent", () => {
    let vitals = demoInit().gmcp_latest["Char.Vitals"];
    let room = demoInit().gmcp_latest["Room.Info"];
    let typed = "";
    for (const at of new Set(frames.map((f) => f.at))) {
      const now = frames.filter((f) => f.at === at);
      vitals = now.find((f) => f.data?.pkg === "Char.Vitals")?.data.data ?? vitals;
      const text = stripAnsi(now.find((f) => f.code === "o").data);
      if (!text.includes("\n")) {
        typed = text;
        continue;
      }
      const next = now.find((f) => f.data?.pkg === "Room.Info")?.data.data;
      if (next) {
        assert.equal(room.exits[typed[0]], next.num, `${room.name} has no way to ${next.name}`);
        assert.ok(text.includes(next.name));
        room = next;
      }
      if (at === DEMO_DURATION_MS) continue;
      assert.ok(text.endsWith(`\n${vitals.hp}H ${vitals.mana}M ${vitals.mv}V > `), text);
      for (const [cur, max] of [["hp", "maxhp"], ["mana", "maxmana"], ["mv", "maxmv"]])
        assert.ok(vitals[cur] > 0 && vitals[cur] <= vitals[max]);
    }
  });

  it("shows each command typed alone, then its answer before anything else happens", () => {
    const typed = frames.filter((f) => f.code === "o" && !f.data.includes("\n"));
    assert.deepEqual(typed.slice(0, 4).map((f) => f.data), ["east", "kill troll", "cast flame", "say Is anyone there?"]);
    for (const f of typed) {
      const answer = frames[f.seq]; // seq counts from 1, so this is the next frame
      assert.equal(answer.at, f.at + REPLY_MS);
      assert.ok(answer.code === "o" && answer.data.startsWith("\n"), f.data);
    }
  });

  it("claims nothing it is not", () => {
    const { meta } = demoInit();
    assert.match(meta.title, /^Synthetic demo/);
    assert.equal(meta.play_url, undefined);
    assert.equal(formatCapabilities(meta, 0).verified, false);
    assert.equal(meta.retention.allow_clips, false);
  });
});

describe("demo transport", () => {
  const player = (seen) => ({ loadStream: (id, hub, options) => seen.push([id, hub, globalThis.WebSocket, options]) });

  it("lends the player an in-page socket for one call, even when that call throws", () => {
    const original = globalThis.WebSocket;
    const seen = [];
    playDemo(player(seen));
    assert.equal(globalThis.WebSocket, original);
    assert.notEqual(seen[0][2], original);
    assert.equal(new URL(DEMO_HUB_URL).hostname, "demo.invalid");
    assert.equal(seen[0][1], DEMO_HUB_URL);
    assert.deepEqual(seen[0][3], { synthetic: true });
    assert.throws(() => playDemo({ loadStream() { throw new Error("no"); } }), /no/);
    assert.equal(globalThis.WebSocket, original);
  });

  // Runs the whole broadcast on a mocked clock.
  const run = (t, options) => {
    t.mock.timers.enable({ apis: ["setTimeout"] });
    let now = 0;
    t.mock.method(performance, "now", () => now);
    const got = [];
    const socket = new (demoSocket(options))();
    socket.addEventListener("message", (e) => got.push(JSON.parse(e.data)));
    return { got, socket, to: (ms) => { const step = ms - now; now = ms; t.mock.timers.tick(step); } };
  };

  it("sends the snapshot at once, then every frame in order, then ends once", async (t) => {
    let ended = 0;
    const { got, to } = run(t, { onEnd: () => ended++ });
    await Promise.resolve();
    assert.deepEqual(got.map((m) => m.type), ["init"]);
    to(HOLD_FROM_MS);
    assert.equal(got.length - 1, frames.filter((f) => f.at < HOLD_FROM_MS).length);
    to(DEMO_DURATION_MS);
    assert.deepEqual(got.slice(1).map((m) => m.frame.seq), frames.map((f) => f.seq));
    assert.equal(ended, 1);
  });

  it("sends only the snapshot while held, and nothing after close", async (t) => {
    const held = run(t, { hold: true });
    await Promise.resolve();
    held.to(DEMO_DURATION_MS);
    assert.deepEqual(held.got.map((m) => m.type), ["init"]);
  });

  it("stops when the player lets go of it", async (t) => {
    let ended = 0;
    const { got, socket, to } = run(t, { onEnd: () => ended++ });
    await Promise.resolve();
    to(1000);
    const count = got.length;
    socket.close();
    to(DEMO_DURATION_MS);
    assert.deepEqual([got.length, ended], [count, 0]);
  });
});

describe("demo route", () => {
  it("matches only /demo", () => {
    for (const path of ["/demo", "/demo/"]) assert.ok(isDemoPath(path));
    for (const path of ["/", "/demos", "/demo/x", "/docs/demo"]) assert.ok(!isDemoPath(path));
  });

  it("keeps both demo URLs working when a link gains campaign parameters", () => {
    // Canonical /demo: any query, the path alone decides.
    for (const [path, search] of [
      ["/demo", ""], ["/demo/", ""], ["/demo", "?utm_source=discord"],
      ["/demo", "?stream=synth"], ["/demo", "?fbclid=1&utm_source=x&demo=0"],
    ]) assert.ok(isDemoRoute(path, search), `${path}${search}`);
    // Legacy /?demo=1: the flag may sit anywhere among other parameters.
    for (const [path, search] of [
      ["/", "?demo=1"], ["/", "?demo=1&utm_source=discord"],
      ["/", "?fbclid=1&demo=1"], ["/", "?utm_source=x&demo=1&fbclid=y"],
      ["/", "demo=1"],
    ]) assert.ok(isDemoRoute(path, search), `${path}${search}`);
  });

  it("opens nothing else as the demo", () => {
    for (const [path, search] of [
      ["/", ""], ["/", "?utm_source=discord"], ["/", "?stream=synth"],
      ["/", "?demo=0"], ["/", "?demo="], ["/", "?demo=true"], ["/", "?demo=01"],
      ["/", "?Demo=1"], ["/", "?demo=0&demo=1"],
      ["/demo/x", "?demo=1"], ["/demos", "?demo=1"], ["/docs/demo", ""],
    ]) assert.ok(!isDemoRoute(path, search), `${path}${search}`);
    assert.ok(isDemoQuery("?demo=1&utm_source=x"));
    assert.ok(!isDemoQuery("?demo=1".replace("1", "0")));
  });

  it("makes no requests of its own and loads no app that does", () => {
    const view = readFileSync(new URL("./components/DemoView.svelte", import.meta.url), "utf8");
    const script = readFileSync(new URL("./demo.ts", import.meta.url), "utf8");
    for (const src of [view, script]) {
      assert.doesNotMatch(src, /fetch\(|sendBeacon|XMLHttpRequest|EventSource|\/v1\/|\/auth\//);
      assert.doesNotMatch(src, /import .*App\.svelte/);
    }
  });
});
