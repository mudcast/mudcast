import { describe, it } from "node:test";
import assert from "node:assert/strict";

import { LiveDvrBuffer, MUDcastClient, McastReplayer, formatAgentSpeech } from "./index.js";

const dirty = {
  scrollback: ["secret\n"],
  gmcp_latest: { "Char.Vitals": { hp: 1 }, "Room.Info": { name: "Hidden" } },
  recent_agent: [{ choice: "north" }],
};

describe("masked content never reaches consumers", () => {
  for (const mask of ["blackout", "map"]) {
    it(`scrubs the ${mask} init snapshot before storing and emitting it`, () => {
      const client = new MUDcastClient("s", "http://localhost");
      let emitted;
      client.addEventListener("init", (e) => (emitted = e.detail));
      client._handleMessage(JSON.stringify({ type: "init", init: { ...dirty, mask } }));
      assert.equal(emitted.gmcp_latest["Room.Info"], undefined);
      assert.equal(client.gmcpLatest["Room.Info"], undefined);
      if (mask === "blackout") {
        assert.deepEqual(emitted.scrollback, []);
        assert.deepEqual(emitted.recent_agent, []);
        assert.deepEqual(client.gmcpLatest, {});
      }
    });
  }

  it("live panic purges vitals and agent trace", () => {
    const client = new MUDcastClient("s", "http://localhost");
    client._applyInit(dirty);
    client._applyFrame({ code: "p" });
    assert.deepEqual([client.lines, client.gmcpLatest, client.recentAgent], [[], {}, []]);
  });

  it("replay panic purges state and stays silent while seeking past it", () => {
    const replay = new McastReplayer({
      header: {},
      frames: [
        { code: "o", data: "secret\n" },
        { code: "g", data: { pkg: "Char.Vitals", data: { hp: 1 } } },
        { code: "a", data: { choice: "north" } },
        { code: "p" },
      ],
    });
    let panics = 0;
    replay.addEventListener("panic", () => panics++);
    replay.seek(4);
    assert.equal(panics, 0);
    assert.deepEqual([replay.lines, replay.gmcpLatest, replay.recentAgent], [[], {}, []]);
  });
});

describe("map mask suppresses agent frames (S3-03)", () => {
  const secret = "SENTINEL-HIDDEN-ROOM";
  const trace = { step: 1, choice: secret, candidates: [secret], goal: secret, note: secret };

  it("scrubs recent_agent and meta goal from a map init before storing/emitting", () => {
    const client = new MUDcastClient("s", "http://localhost");
    let emitted;
    client.addEventListener("init", (e) => (emitted = e.detail));
    client._handleMessage(JSON.stringify({ type: "init", init: {
      mask: "map", state: "live", scrollback: ["ok\n"],
      gmcp_latest: { "Char.Vitals": { hp: 3 }, "Room.Info": { name: secret } },
      recent_agent: [trace], meta: { agent: { goal: secret } },
    } }));
    assert.deepEqual(emitted.recent_agent, []);
    assert.deepEqual(client.recentAgent, []);
    assert.equal(emitted.meta.agent.goal, "");
    assert.equal(emitted.gmcp_latest["Char.Vitals"].hp, 3);
    assert.equal(JSON.stringify(emitted).includes(secret), false);
  });

  it("drops live a frames and clears history when the mask becomes map", () => {
    const client = new MUDcastClient("s", "http://localhost");
    const seen = [];
    client.addEventListener("agent", (e) => seen.push(e.detail.trace));
    client._applyInit({ mask: "none", scrollback: [], gmcp_latest: {}, recent_agent: [{ choice: "east" }] });
    client._applyFrame({ seq: 1, code: "s", data: { mask: "map" } });
    assert.deepEqual(client.recentAgent, []);
    client._applyFrame({ seq: 2, code: "a", data: trace });
    assert.deepEqual([client.recentAgent, seen], [[], []]);
    client._applyFrame({ seq: 3, code: "s", data: { mask: "none" } });
    client._applyFrame({ seq: 4, code: "a", data: { choice: "west" } });
    assert.equal(client.recentAgent.length, 1);
  });

  it("never speaks trace text under map", () => {
    const spoken = formatAgentSpeech([trace], "map");
    assert.equal(spoken.includes(secret), false);
    assert.equal(formatAgentSpeech([trace], "none").includes(secret), true);
  });

  it("replay and DVR suppress a frames while map is in force", () => {
    const frames = [
      { code: "s", data: { mask: "map" } },
      { code: "a", data: trace },
      { code: "s", data: { mask: "none" } },
      { code: "a", data: { choice: "west" } },
    ];
    const replay = new McastReplayer({ header: { agent: { goal: secret } }, frames });
    const seen = [];
    replay.addEventListener("agent", (e) => seen.push(e.detail.trace.choice));
    replay.seek(2);
    assert.equal(replay._makeInitSnapshot().meta.agent.goal, "");
    replay.seek(4);
    assert.deepEqual(seen, []);
    assert.deepEqual(replay.recentAgent.map((t) => t.choice), ["west"]);
    const dvr = new LiveDvrBuffer();
    dvr.reset({ mask: "map", scrollback: [], gmcp_latest: {}, recent_agent: [trace] });
    assert.deepEqual(dvr.snapshotAt(0).recentAgent, []);
    for (const f of frames) dvr.push(f);
    assert.deepEqual(dvr.snapshotAt(4).recentAgent.map((t) => t.choice), ["west"]);
  });
});
