import { describe, it } from "node:test";
import assert from "node:assert/strict";

import { MUDcastPlayer } from "./mudcast-player.js";

// No DOM here: drive the methods against a minimal stand-in.
describe("player mask handling", () => {
  it("re-renders the agent trace when the mask changes", () => {
    let agentRenders = 0;
    MUDcastPlayer.prototype._applyMaskUpdate.call(
      {
        _mask: "none",
        _gmcp: {},
        _updateBlackout() {},
        _renderVitals() {},
        _renderLocation() {},
        _renderAgent: () => agentRenders++,
      },
      "blackout"
    );
    assert.equal(agentRenders, 1);
  });

  it("keeps a live-edge blackout while scrubbing back", () => {
    let rendered;
    const player = {
      _mode: "live",
      _client: { mask: "blackout" },
      _dvr: {
        length: 3,
        snapshotAt: () => ({ mask: "none", items: [{ kind: "output", text: "old" }], gmcpLatest: { x: 1 }, recentAgent: [1] }),
      },
      _els: { "dvr-offset": { textContent: "" } },
      _renderDvrItems: (items) => (rendered = items),
      _renderVitals() {},
      _renderLocation() {},
      _renderAgent() {},
      _updateBlackout() {},
      _updateDvrUi() {},
      _updateStatus() {},
    };
    MUDcastPlayer.prototype._seekDvr.call(player, 1);
    assert.equal(player._mask, "blackout");
    assert.deepEqual([rendered, player._gmcp, player._agentTrace], [[], {}, []]);
  });
});

describe("player map mask clears agent trace (S3-03)", () => {
  it("clears _agentTrace when the mask becomes map", () => {
    const player = {
      _mask: "none",
      _gmcp: {},
      _agentTrace: [{ choice: "SENTINEL-HIDDEN-ROOM" }],
      _updateBlackout() {},
      _renderVitals() {},
      _renderLocation() {},
      _renderAgent() {},
      _announceSafety() {},
      _clearAssertive() {},
      _clearPolite() {},
    };
    MUDcastPlayer.prototype._applyMaskUpdate.call(player, "map");
    assert.equal(player._mask, "map");
    assert.deepEqual(player._agentTrace, []);
  });
});
