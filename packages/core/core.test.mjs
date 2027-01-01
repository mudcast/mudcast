import { describe, it } from "node:test";
import assert from "node:assert/strict";

import {
  LiveDvrBuffer,
  MAX_LINES,
  MUDcastClient,
  McastReplayer,
  WATCH_PING_INTERVAL_MS,
  WATCH_PING_PAYLOAD,
  ansiToHtml,
  buildWatchWsUrl,
  formatAgentSpeech,
  formatCapabilities,
  formatClipDuration,
  formatRelativeOffset,
  formatRoomSpeech,
  formatVitalsSpeech,
  parseMcast,
  safeHttpUrl,
  sanitizeTerminalText,
  stripAnsi,
} from "./index.js";

describe("sanitizeTerminalText", () => {
  it("strips OSC 52 clipboard sequences terminated with BEL", () => {
    const input = "before\x1b]52;c;SGVsbG8gd29ybGQ=\x07after";
    assert.equal(sanitizeTerminalText(input), "beforeafter");
  });

  it("strips OSC title sequences terminated with ST (ESC \\)", () => {
    const input = "hi\x1b]0;Evil Title\x1b\\ there";
    assert.equal(sanitizeTerminalText(input), "hi there");
  });

  it("strips DCS, APC, and non-SGR CSI sequences while keeping SGR and whitespace", () => {
    const input =
      "\x1bP+q544e\x1b\\\x1b_app-cmd\x1b\\\x1b[2J\x1b[10;5H\x1b[1;31mHit!\x1b[0m\tline1\r\nline2";
    assert.equal(sanitizeTerminalText(input), "\x1b[1;31mHit!\x1b[0m\tline1\r\nline2");
  });

  it("strips unterminated OSC sequences and embedded NUL collisions", () => {
    const input = "safe\x00SGR0\x00\x1b[32mgreen\x1b[0m\x1b]52;c;QUJD";
    assert.equal(sanitizeTerminalText(input), "safeSGR0\x1b[32mgreen\x1b[0m");
  });
});

describe("ansiToHtml", () => {
  it("HTML-escapes untrusted XSS payloads before rendering", () => {
    const out = ansiToHtml(`<script>alert(1)</script><img src="x" onerror='y'> & stuff`);
    assert.equal(out.includes("<script>"), false);
    assert.equal(out.includes("<img"), false);
    assert.ok(out.includes("&lt;script&gt;alert(1)&lt;/script&gt;"));
    assert.ok(out.includes("&lt;img src=&quot;x&quot; onerror=&#39;y&#39;&gt; &amp; stuff"));
  });

  it("converts ANSI SGR bold and red color cleanly", () => {
    const out = ansiToHtml("\x1b[1;31mHit!\x1b[0m");
    assert.ok(out.startsWith("<span style="), `expected opening span, got: ${out}`);
    assert.ok(out.includes("font-weight:700"));
    assert.ok(out.includes("color:"));
    assert.ok(out.includes(">Hit!</span>"));
  });

  it("handles XSS inside colored ANSI runs safely", () => {
    const out = ansiToHtml("\x1b[31m<b>boom</b>\x1b[0m");
    assert.ok(out.includes("&lt;b&gt;boom&lt;/b&gt;"));
    assert.equal(out.includes("<b>"), false);
  });

  it("supports dim, italic, underline, bright, background, 256-color, and truecolor", () => {
    const out = ansiToHtml(
      "\x1b[2;3;4;93;44mFancy\x1b[0m \x1b[38;5;196mC256\x1b[0m \x1b[48;2;10;20;30mBG\x1b[0m"
    );
    assert.ok(out.includes("opacity:0.7"));
    assert.ok(out.includes("font-style:italic"));
    assert.ok(out.includes("text-decoration:underline"));
    assert.ok(out.includes("background-color:"));
    assert.ok(out.includes("rgb(255,0,0)"));
    assert.ok(out.includes("rgb(10,20,30)"));
  });

  it("gives backgrounds their own palette variable, falling back to the shared one", () => {
    assert.equal(
      ansiToHtml("\x1b[37;40mx"),
      '<span style="color:var(--mc-ansi-7, #dcd8cf);background-color:var(--mc-ansi-bg-0, var(--mc-ansi-0, #1a1d24))">x</span>'
    );
    assert.ok(ansiToHtml("\x1b[107mx").includes("var(--mc-ansi-bg-15, var(--mc-ansi-15, #eae6dc))"));
  });

  it("closes unclosed ANSI spans cleanly at end of chunk", () => {
    const out = ansiToHtml("\x1b[1;32mOpen forever");
    assert.ok(out.endsWith("Open forever</span>"));
  });
});

describe("parseMcast", () => {
  it("parses header line and [dt_ms, code, data, pane?] NDJSON tuples", () => {
    const ndjson = [
      JSON.stringify({
        version: 1,
        format: "mcast",
        protocol: "mcsp/0.2",
        mud: "darkpawns.org",
        broadcaster: "pawn-harness",
        broadcaster_type: "ai",
        title: "Bread Quest",
        capabilities: { verified_mud: true, privacy_mode: "structural", delay_enforced: false, profiles: ["basic"] },
        term: { cols: 80, rows: 28 },
      }),
      "",
      JSON.stringify([120, "o", "Hello Midgaard!\r\n"]),
      JSON.stringify([250, "g", { pkg: "Room.Info", data: { name: "Market Square" } }, "hud"]),
      JSON.stringify([50, "a", { step: 1, choice: "west", note: "Head to bakery" }]),
    ].join("\r\n");

    const { header, frames } = parseMcast(ndjson);
    assert.equal(header.title, "Bread Quest");
    assert.equal(header.broadcaster_type, "ai");
    assert.equal(frames.length, 3);
    assert.deepEqual(frames[0], { seq: 1, dt_ms: 120, code: "o", data: "Hello Midgaard!\r\n", pane: "main" });
    assert.equal(frames[1].pane, "hud");
    assert.equal(frames[1].code, "g");
    assert.equal(frames[2].code, "a");
    assert.equal(frames[2].data.choice, "west");
  });

  it("supports 5-tuple [seq, dt_ms, code, data, pane?] format", () => {
    const ndjson = [
      JSON.stringify({ version: 1, format: "mcast", title: "Test" }),
      JSON.stringify([42, 100, "o", "Line\n", "main"]),
    ].join("\n");

    const { frames } = parseMcast(ndjson);
    assert.deepEqual(frames[0], { seq: 42, dt_ms: 100, code: "o", data: "Line\n", pane: "main" });
  });

  it("throws on empty input or invalid header JSON", () => {
    assert.throws(() => parseMcast("   \n  "), /empty/i);
    assert.throws(() => parseMcast("not-json"), /header/i);
  });
});

describe("safeHttpUrl, buildWatchWsUrl & formatCapabilities", () => {
  it("accepts http/https URLs and rejects javascript:, data:, and protocol-relative URLs", () => {
    assert.equal(safeHttpUrl("https://darkpawns.org/play"), "https://darkpawns.org/play");
    assert.equal(safeHttpUrl("http://127.0.0.1:8787"), "http://127.0.0.1:8787/");
    assert.equal(safeHttpUrl("javascript:alert(1)"), null);
    assert.equal(safeHttpUrl("data:text/html,<script>alert(1)</script>"), null);
    assert.equal(safeHttpUrl("//evil.example/phish"), null);
    assert.equal(safeHttpUrl("/relative"), null);
  });

  it("converts http/https origins to ws/wss watch URLs and rejects disallowed schemes", () => {
    assert.equal(buildWatchWsUrl("http://127.0.0.1:8787/", "pippin-bakery"), "ws://127.0.0.1:8787/v1/watch/pippin-bakery");
    assert.equal(buildWatchWsUrl("https://mudcast.org", "a b"), "wss://mudcast.org/v1/watch/a%20b");
    assert.throws(() => buildWatchWsUrl("javascript:alert(1)", "pippin"), /protocol/i);
    assert.throws(() => buildWatchWsUrl("data:text/html,hi", "pippin"), /protocol/i);
    assert.throws(() => buildWatchWsUrl("//evil.example", "pippin"), /invalid hub url/i);
  });

  it("formats composable capability pills accurately and prefers effectiveDelaySec", () => {
    const pill = formatCapabilities({
      broadcaster_type: "ai",
      delay_sec: 90,
      capabilities: { verified_mud: true, privacy_mode: "structural", delay_enforced: true },
    });
    assert.equal(pill.label, "✓ Verified MUD · AI Agent · Structural filter · 90s delay");

    const overridden = formatCapabilities(
      { delay_sec: 10, capabilities: { verified_mud: false, privacy_mode: "none" } },
      60
    );
    assert.equal(overridden.delaySec, 60);
    assert.equal(overridden.label, "No privacy filter · 60s delay");
    assert.equal(formatCapabilities({}).label, "Privacy unknown");
    assert.equal(formatCapabilities({ capabilities: { privacy_mode: "other" } }).label, "Privacy unknown");
    assert.ok(overridden.label.includes("60s delay"));

    const cleared = formatCapabilities(
      { delay_sec: 90, capabilities: { verified_mud: false, privacy_mode: "none" } },
      0
    );
    assert.equal(cleared.delaySec, 0);
    assert.equal(cleared.label.includes("delay"), false);
  });
});

describe("MUDcastClient", () => {
  class MockWebSocket extends EventTarget {
    static instances = [];
    constructor(url) {
      super();
      this.url = url;
      this.closed = false;
      this.sent = [];
      MockWebSocket.instances.push(this);
    }
    emitOpen() {
      this.dispatchEvent(new Event("open"));
    }
    emitMessage(obj) {
      this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(obj) }));
    }
    send(data) {
      this.sent.push(data);
    }
    close() {
      this.closed = true;
      this.dispatchEvent(new Event("close"));
    }
  }

  it("processes init, frame, viewers, mask, and exit envelopes cleanly", () => {
    MockWebSocket.instances = [];
    const client = new MUDcastClient("pippin", "https://hub.example", {
      WebSocket: MockWebSocket,
      reconnectBaseMs: 50,
    });

    const events = [];
    for (const name of ["init", "output", "gmcp", "agent", "status", "viewers", "ended"]) {
      client.addEventListener(name, (e) => events.push({ name, detail: e.detail }));
    }

    client.connect();
    const ws = MockWebSocket.instances[0];
    assert.equal(ws.url, "wss://hub.example/v1/watch/pippin");
    ws.emitOpen();
    assert.equal(client.connected, true);

    ws.emitMessage({
      type: "init",
      init: {
        meta: { stream_id: "pippin", title: "Bread Run", broadcaster_type: "ai" },
        state: "live",
        mask: "none",
        last_seq: 1,
        viewer_count: 3,
        scrollback: ["Welcome!\n"],
        gmcp_latest: { "Room.Info": { name: "Temple" } },
        recent_agent: [{ step: 1, choice: "look" }],
      },
    });
    assert.equal(client.viewerCount, 3);
    assert.equal(client.gmcpLatest["Room.Info"].name, "Temple");

    ws.emitMessage({ type: "frame", frame: { seq: 2, dt_ms: 10, code: "o", data: "Line 2\n" } });
    ws.emitMessage({ type: "frame", frame: { seq: 3, dt_ms: 10, code: "g", data: { pkg: "Char.Vitals", data: { hp: 50 } } } });
    ws.emitMessage({ type: "frame", frame: { seq: 4, dt_ms: 10, code: "a", data: { step: 2, choice: "south" } } });
    ws.emitMessage({ type: "frame", frame: { seq: 5, dt_ms: 10, code: "s", data: { mask: "map" } } });
    ws.emitMessage({ type: "viewers", viewer_count: 7 });
    ws.emitMessage({ type: "frame", frame: { seq: 6, dt_ms: 10, code: "x", data: { reason: "stopped" } } });

    assert.equal(client.lines.length, 2);
    assert.equal(client.gmcpLatest["Char.Vitals"].hp, 50);
    assert.equal(client.recentAgent.length, 0); // map status clears agent history (S3-03)
    assert.equal(client.mask, "map");
    assert.equal(client.viewerCount, 7);
    assert.equal(client.state, "ended");
    assert.ok(events.some((e) => e.name === "ended" && e.detail.reason === "stopped"));
    assert.equal(MockWebSocket.instances.length, 1);
  });

  it("caps stored output lines at MAX_LINES", () => {
    MockWebSocket.instances = [];
    const client = new MUDcastClient("cap-test", "http://localhost:8787", { WebSocket: MockWebSocket });
    client.connect();
    const ws = MockWebSocket.instances[0];
    ws.emitOpen();
    for (let i = 0; i < MAX_LINES + 50; i++) {
      ws.emitMessage({ type: "frame", frame: { seq: i + 1, dt_ms: 1, code: "o", data: `line ${i}\n` } });
    }
    assert.equal(client.lines.length, MAX_LINES);
    assert.equal(client.lines[0], `line 50\n`);
    client.disconnect();
  });

  it("deduplicates frames with seq <= lastSeq per pane, clears Room.Info on mask, and tracks effectiveDelaySec", () => {
    MockWebSocket.instances = [];
    const client = new MUDcastClient("dedup-test", "https://hub.example", { WebSocket: MockWebSocket });
    const outputs = [];
    client.addEventListener("output", (e) => outputs.push(e.detail.text));
    client.connect();
    const ws = MockWebSocket.instances[0];
    ws.emitOpen();

    ws.emitMessage({
      type: "init",
      init: {
        meta: { stream_id: "dedup-test", delay_sec: 5 },
        effective_delay_sec: 45,
        state: "live",
        mask: "none",
        last_seq: 10,
        scrollback: [],
        gmcp_latest: { "Room.Info": { name: "Secret Vault" }, "Char.Vitals": { hp: 100 } },
      },
    });
    assert.equal(client.effectiveDelaySec, 45);
    assert.equal(client.lastSeqByPane.get("main"), 10);

    // Duplicates on "main" are ignored; new seq on another pane is accepted.
    ws.emitMessage({ type: "frame", frame: { seq: 9, dt_ms: 1, code: "o", data: "dup-9\n", pane: "main" } });
    ws.emitMessage({ type: "frame", frame: { seq: 10, dt_ms: 1, code: "o", data: "dup-10\n" } });
    ws.emitMessage({ type: "frame", frame: { seq: 11, dt_ms: 1, code: "o", data: "ok-11\n" } });
    ws.emitMessage({ type: "frame", frame: { seq: 1, dt_ms: 1, code: "o", data: "hud-1\n", pane: "hud" } });
    ws.emitMessage({ type: "frame", frame: { seq: 1, dt_ms: 1, code: "o", data: "hud-dup\n", pane: "hud" } });
    assert.deepEqual(outputs, ["ok-11\n", "hud-1\n"]);

    // Masking to "map" deletes stale Room.Info while preserving Char.Vitals.
    ws.emitMessage({ type: "frame", frame: { seq: 12, dt_ms: 1, code: "s", data: { mask: "map", delay_sec: 60 } } });
    assert.equal(client.mask, "map");
    assert.equal("Room.Info" in client.gmcpLatest, false);
    assert.equal(client.gmcpLatest["Char.Vitals"].hp, 100);
    assert.equal(client.effectiveDelaySec, 60);
    client.disconnect();
  });

  it("suppresses masked frames and events until blackout and map masks lift", () => {
    MockWebSocket.instances = [];
    const client = new MUDcastClient("privacy-test", "https://hub.example", { WebSocket: MockWebSocket });
    const seen = [];
    for (const name of ["output", "gmcp", "agent", "marker"]) {
      client.addEventListener(name, (e) => seen.push({ name, detail: e.detail }));
    }
    client.connect();
    const ws = MockWebSocket.instances[0];
    ws.emitMessage({
      type: "init",
      init: { state: "live", mask: "none", scrollback: ["Published\\n"], gmcp_latest: {}, recent_agent: [] },
    });
    ws.emitMessage({ type: "frame", frame: { seq: 1, code: "s", data: { mask: "blackout" } } });
    ws.emitMessage({ type: "frame", frame: { seq: 2, code: "o", data: "Secret output\\n" } });
    ws.emitMessage({ type: "frame", frame: { seq: 3, code: "g", data: { pkg: "Char.Vitals", data: { hp: 1 } } } });
    ws.emitMessage({ type: "frame", frame: { seq: 4, code: "a", data: { choice: "secret" } } });
    ws.emitMessage({ type: "frame", frame: { seq: 5, code: "m", data: { label: "secret" } } });
    assert.deepEqual(client.lines, ["Published\\n"]);
    assert.deepEqual(client.gmcpLatest, {});
    assert.deepEqual(client.recentAgent, []);
    assert.deepEqual(seen, []);
    assert.equal(client.lastSeq, 5);

    ws.emitMessage({ type: "frame", frame: { seq: 6, code: "s", data: { mask: "map" } } });
    ws.emitMessage({ type: "frame", frame: { seq: 7, code: "g", data: { pkg: "Room.Info", data: { name: "Hidden room" } } } });
    ws.emitMessage({ type: "frame", frame: { seq: 8, code: "s", data: { mask: "none" } } });
    assert.equal("Room.Info" in client.gmcpLatest, false);
    assert.deepEqual(seen, []);
    client.disconnect();
  });

  it("treats status state 'stopped' identically to 'ended' and does not reconnect", () => {
    MockWebSocket.instances = [];
    const client = new MUDcastClient("stop-test", "https://hub.example", {
      WebSocket: MockWebSocket,
      reconnectBaseMs: 10,
    });
    client.connect();
    const ws = MockWebSocket.instances[0];
    ws.emitOpen();
    ws.emitMessage({ type: "frame", frame: { seq: 1, dt_ms: 1, code: "s", data: { state: "stopped" } } });
    assert.equal(client.state, "ended");
    assert.equal(client._ended, true);
    ws.close();
    assert.equal(client.state, "ended");
    assert.equal(MockWebSocket.instances.length, 1);
  });

  // Regression: internal/hub/http.go handleWatchWS reads viewer messages with a 60s
  // timeout (wsReadTimeout) and drops sockets that never send {"type":"ping"}, which made
  // live viewers reconnect every minute. The keepalive must run only while a socket is
  // open, be scoped to that socket, and be cleared on every teardown path.
  describe("viewer keepalive", () => {
    const enableFakeTimers = (t) => t.mock.timers.enable({ apis: ["setInterval", "setTimeout"] });

    it("defaults to a 20s JSON ping that stays well inside the hub's 60s viewer read timeout", () => {
      assert.equal(WATCH_PING_INTERVAL_MS, 20_000);
      assert.equal(WATCH_PING_PAYLOAD, '{"type":"ping"}');
      // Two full intervals fit inside wsReadTimeout, so a single slow tick cannot breach it.
      assert.ok(WATCH_PING_INTERVAL_MS * 2 < 60_000);
      const client = new MUDcastClient("keepalive-default", "https://hub.example", { WebSocket: MockWebSocket });
      assert.equal(client._pingIntervalMs, 20_000);
      assert.equal(client._pingTimer, null);
    });

    it("sends {\"type\":\"ping\"} every 20s only once open, and stops on disconnect", (t) => {
      enableFakeTimers(t);
      MockWebSocket.instances = [];
      const client = new MUDcastClient("keepalive", "https://hub.example", {
        WebSocket: MockWebSocket,
        reconnectBaseMs: 10,
      });
      client.connect();
      const ws = MockWebSocket.instances[0];

      // Connecting socket: nothing is sent before "open" (browsers throw on send() while CONNECTING).
      t.mock.timers.tick(60_000);
      assert.deepEqual(ws.sent, []);
      assert.equal(client._pingTimer, null);

      ws.emitOpen();
      t.mock.timers.tick(19_999);
      assert.deepEqual(ws.sent, []);
      t.mock.timers.tick(1);
      assert.deepEqual(ws.sent, [WATCH_PING_PAYLOAD]);
      t.mock.timers.tick(20_000);
      t.mock.timers.tick(20_000);
      assert.deepEqual(ws.sent, [WATCH_PING_PAYLOAD, WATCH_PING_PAYLOAD, WATCH_PING_PAYLOAD]);
      assert.equal(MockWebSocket.instances.length, 1); // no reconnect churn

      client.disconnect();
      assert.equal(client._pingTimer, null);
      assert.equal(ws.closed, true);
      t.mock.timers.tick(10 * 60_000);
      assert.equal(ws.sent.length, 3);
    });

    it("stops pinging on remote close and scopes a fresh keepalive to the reconnecting socket", (t) => {
      enableFakeTimers(t);
      MockWebSocket.instances = [];
      const statuses = [];
      const client = new MUDcastClient("keepalive-reconnect", "https://hub.example", {
        WebSocket: MockWebSocket,
        reconnectBaseMs: 50,
      });
      client.addEventListener("status", (e) => statuses.push(e.detail.state));
      client.connect();
      const ws1 = MockWebSocket.instances[0];
      ws1.emitOpen();
      t.mock.timers.tick(20_000);
      assert.deepEqual(ws1.sent, [WATCH_PING_PAYLOAD]);

      ws1.close(); // hub drops the socket
      assert.equal(client._pingTimer, null);
      assert.equal(client.connected, false);

      // Backoff elapses: a new socket is created but must stay silent until it opens.
      t.mock.timers.tick(60_000);
      assert.equal(MockWebSocket.instances.length, 2);
      const ws2 = MockWebSocket.instances[1];
      assert.deepEqual(ws1.sent, [WATCH_PING_PAYLOAD]);
      assert.deepEqual(ws2.sent, []);
      assert.equal(client._pingTimer, null);

      ws2.emitOpen();
      assert.equal(client.connected, true);
      t.mock.timers.tick(19_999);
      assert.deepEqual(ws2.sent, []);
      t.mock.timers.tick(1);
      assert.deepEqual(ws2.sent, [WATCH_PING_PAYLOAD]);
      assert.deepEqual(ws1.sent, [WATCH_PING_PAYLOAD]); // stale socket is never pinged
      assert.ok(statuses.includes("reconnecting"));
      client.disconnect();
      assert.equal(client._pingTimer, null);
    });

    it("clears the keepalive on an exit frame without reconnecting", (t) => {
      enableFakeTimers(t);
      MockWebSocket.instances = [];
      const client = new MUDcastClient("keepalive-exit", "https://hub.example", {
        WebSocket: MockWebSocket,
        reconnectBaseMs: 10,
      });
      client.connect();
      const ws = MockWebSocket.instances[0];
      ws.emitOpen();
      t.mock.timers.tick(20_000);
      assert.deepEqual(ws.sent, [WATCH_PING_PAYLOAD]);

      ws.emitMessage({ type: "frame", frame: { seq: 1, code: "x", data: { reason: "stopped" } } });
      assert.equal(client.state, "ended");
      assert.equal(client._pingTimer, null);
      t.mock.timers.tick(10 * 60_000);
      assert.equal(ws.sent.length, 1);
      assert.equal(MockWebSocket.instances.length, 1);
    });

    it("keeps pinging an open socket after a 'stopped' status frame and goes quiet once the hub closes it", (t) => {
      enableFakeTimers(t);
      MockWebSocket.instances = [];
      const client = new MUDcastClient("keepalive-stopped", "https://hub.example", {
        WebSocket: MockWebSocket,
        reconnectBaseMs: 10,
      });
      client.connect();
      const ws = MockWebSocket.instances[0];
      ws.emitOpen();
      ws.emitMessage({ type: "frame", frame: { seq: 1, code: "s", data: { state: "stopped" } } });
      assert.equal(client.state, "ended");
      t.mock.timers.tick(40_000);
      assert.deepEqual(ws.sent, [WATCH_PING_PAYLOAD, WATCH_PING_PAYLOAD]);

      ws.close();
      assert.equal(client._pingTimer, null);
      t.mock.timers.tick(10 * 60_000);
      assert.equal(ws.sent.length, 2);
      assert.equal(MockWebSocket.instances.length, 1); // ended streams never reconnect
    });

    it("moves the keepalive when connect() replaces an open socket", (t) => {
      enableFakeTimers(t);
      MockWebSocket.instances = [];
      const client = new MUDcastClient("keepalive-swap", "https://hub.example", {
        WebSocket: MockWebSocket,
        reconnectBaseMs: 10,
      });
      client.connect();
      const ws1 = MockWebSocket.instances[0];
      ws1.emitOpen();
      client.connect();
      assert.equal(ws1.closed, true);
      assert.equal(client._pingTimer, null);

      const ws2 = MockWebSocket.instances[1];
      ws2.emitOpen();
      t.mock.timers.tick(40_000);
      assert.deepEqual(ws1.sent, []);
      assert.deepEqual(ws2.sent, [WATCH_PING_PAYLOAD, WATCH_PING_PAYLOAD]);
      client.disconnect();
      assert.equal(client._pingTimer, null);
    });

    it("clears the interval when send() throws instead of leaking a recurring timer", (t) => {
      enableFakeTimers(t);
      MockWebSocket.instances = [];
      const client = new MUDcastClient("keepalive-throw", "https://hub.example", { WebSocket: MockWebSocket });
      client.connect();
      const ws = MockWebSocket.instances[0];
      ws.emitOpen();
      assert.notEqual(client._pingTimer, null);
      ws.send = () => {
        throw new Error("InvalidStateError: socket is closed");
      };
      t.mock.timers.tick(20_000);
      assert.equal(client._pingTimer, null);
      t.mock.timers.tick(60_000); // no further attempts, no uncaught exception
      client.disconnect();
    });

    it("honours a valid pingIntervalMs and falls back to the 20s default for invalid values", (t) => {
      enableFakeTimers(t);
      for (const bad of [0, -5, Number.NaN, Number.POSITIVE_INFINITY, "soon", null]) {
        const probe = new MUDcastClient("keepalive-bad", "https://hub.example", {
          WebSocket: MockWebSocket,
          pingIntervalMs: bad,
        });
        assert.equal(probe._pingIntervalMs, 20_000, `expected fallback for ${String(bad)}`);
      }

      MockWebSocket.instances = [];
      const client = new MUDcastClient("keepalive-custom", "https://hub.example", {
        WebSocket: MockWebSocket,
        pingIntervalMs: 250,
      });
      client.connect();
      const ws = MockWebSocket.instances[0];
      ws.emitOpen();
      t.mock.timers.tick(249);
      assert.deepEqual(ws.sent, []);
      t.mock.timers.tick(1);
      assert.deepEqual(ws.sent, [WATCH_PING_PAYLOAD]);
      client.disconnect();
    });
  });
});

describe("McastReplayer", () => {
  it("rebuilds state accurately on seek and stops cleanly", () => {
    const parsed = {
      header: { title: "Demo", broadcaster_type: "ai" },
      frames: [
        { seq: 1, dt_ms: 10, code: "o", data: "First\n", pane: "main" },
        { seq: 2, dt_ms: 20, code: "g", data: { pkg: "Char.Vitals", data: { hp: 80, maxhp: 100 } }, pane: "main" },
        { seq: 3, dt_ms: 30, code: "a", data: { step: 1, choice: "east" }, pane: "main" },
      ],
    };

    const replayer = new McastReplayer(parsed);
    let initEvent = null;
    replayer.addEventListener("init", (e) => {
      initEvent = e.detail;
    });

    replayer.seek(2);
    assert.equal(replayer.currentIndex, 2);
    assert.equal(replayer.elapsedMs, 30);
    assert.deepEqual(initEvent.scrollback, ["First\n"]);
    assert.equal(initEvent.gmcp_latest["Char.Vitals"].hp, 80);
    assert.equal(initEvent.recent_agent.length, 0);

    replayer.seek(3);
    assert.equal(initEvent.recent_agent[0].choice, "east");

    replayer.stop();
    assert.equal(replayer.currentIndex, 0);
    assert.equal(replayer.lines.length, 0);
  });

  it("plays frames to completion and respects speed multiplier", async () => {
    const parsed = {
      header: { title: "Fast" },
      frames: [
        { seq: 1, dt_ms: 10, code: "o", data: "A\n", pane: "main" },
        { seq: 2, dt_ms: 10, code: "o", data: "B\n", pane: "main" },
      ],
    };
    const replayer = new McastReplayer(parsed);
    const outputs = [];
    replayer.addEventListener("output", (e) => outputs.push(e.detail.text));
    replayer.setSpeed(4);

    await new Promise((resolve) => {
      replayer.addEventListener("ended", resolve, { once: true });
      replayer.play();
    });

    assert.deepEqual(outputs, ["A\n", "B\n"]);
    assert.equal(replayer.playing, false);
  });

  it("preserves header.play_url and enforces blackout and map masks", () => {
    const parsed = {
      header: { title: "Masked Replay", play_url: "https://darkpawns.org/play" },
      frames: [
        { seq: 1, dt_ms: 10, code: "o", data: "Before\n", pane: "main" },
        { seq: 2, dt_ms: 10, code: "g", data: { pkg: "Room.Info", data: { name: "Town" } }, pane: "main" },
        { seq: 3, dt_ms: 10, code: "s", data: { mask: "map" }, pane: "main" },
        { seq: 4, dt_ms: 10, code: "g", data: { pkg: "Room.Info", data: { name: "Secret" } }, pane: "main" },
        { seq: 5, dt_ms: 10, code: "g", data: { pkg: "Char.Vitals", data: { hp: 70 } }, pane: "main" },
        { seq: 6, dt_ms: 10, code: "s", data: { mask: "blackout" }, pane: "main" },
        { seq: 7, dt_ms: 10, code: "o", data: "Hidden\n", pane: "main" },
        { seq: 8, dt_ms: 10, code: "g", data: { pkg: "Char.Vitals", data: { hp: 1 } }, pane: "main" },
        { seq: 9, dt_ms: 10, code: "a", data: { step: 1, choice: "secret" }, pane: "main" },
        { seq: 10, dt_ms: 10, code: "m", data: { label: "hidden marker" }, pane: "main" },
        { seq: 11, dt_ms: 10, code: "s", data: { mask: "none" }, pane: "main" },
        { seq: 12, dt_ms: 10, code: "o", data: "After\n", pane: "main" },
      ],
    };

    const replayer = new McastReplayer(parsed);
    assert.equal(replayer.meta.play_url, "https://darkpawns.org/play");

    replayer.seek(3);
    assert.equal("Room.Info" in replayer.gmcpLatest, false);

    replayer.seek(5);
    assert.equal("Room.Info" in replayer.gmcpLatest, false);
    assert.equal(replayer.gmcpLatest["Char.Vitals"].hp, 70);

    replayer.seek(10);
    assert.deepEqual(replayer.lines, ["Before\n"]);
    assert.equal(replayer.gmcpLatest["Char.Vitals"].hp, 70);
    assert.equal(replayer.recentAgent.length, 0);

    replayer.seek(12);
    assert.deepEqual(replayer.lines, ["Before\n", "After\n"]);
    assert.equal("Room.Info" in replayer.gmcpLatest, false);

    // Also verify emitEvents=true path suppresses emitted events.
    const live = new McastReplayer(parsed);
    const seen = [];
    for (const ev of ["output", "gmcp", "agent", "marker"]) {
      live.addEventListener(ev, (e) => seen.push({ ev, detail: e.detail }));
    }
    for (const f of parsed.frames) {
      live._applyFrame(f, true);
    }
    assert.deepEqual(
      seen.filter((s) => s.ev === "output").map((s) => s.detail.text),
      ["Before\n", "After\n"]
    );
    assert.deepEqual(
      seen.filter((s) => s.ev === "gmcp").map((s) => `${s.detail.pkg}:${s.detail.data.hp ?? s.detail.data.name}`),
      ["Room.Info:Town", "Char.Vitals:70"]
    );
    assert.equal(seen.filter((s) => s.ev === "agent").length, 0);
    assert.equal(seen.filter((s) => s.ev === "marker").length, 0);
  });
});

describe("accessibility speech helpers", () => {
  it("stripAnsi strips SGR codes, dangerous sequences, and carriage returns", () => {
    const input = "\x1b]0;Title\x07\x1b[1;36mThe Bakery\x1b[0m\r\n\x1b[32m[ Exits: s ]\x1b[0m\r\n";
    assert.equal(stripAnsi(input), "The Bakery\n[ Exits: s ]\n");
    assert.equal(stripAnsi("\x1b[38;5;196mHit!\x1b[0m\x1b[2J"), "Hit!");
    assert.equal(stripAnsi(null), "");
    assert.equal(stripAnsi(undefined), "");
  });

  it("formatVitalsSpeech returns natural spoken prose and handles aliases and zero values", () => {
    assert.equal(
      formatVitalsSpeech({
        "Char.Vitals": { hp: 108, maxhp: 120, mana: 96, maxmana: 100, mv: 82, maxmv: 100 },
      }),
      "Hit points 108 of 120. Mana 96 of 100. Move 82 of 100."
    );
    assert.equal(
      formatVitalsSpeech({
        "Char.Vitals": { hp: 0, max_hp: 50, move: 40, maxmove: 100 },
      }),
      "Hit points 0 of 50. Move 40 of 100."
    );
    assert.equal(formatVitalsSpeech({ "Char.Vitals": { hp: 42 } }), "Hit points 42.");
    assert.equal(formatVitalsSpeech({}), "No vitals available yet.");
    assert.equal(formatVitalsSpeech(null), "No vitals available yet.");
    assert.equal(formatVitalsSpeech({ "Char.Vitals": { hp: "", mana: null } }), "No vitals available yet.");
  });

  it("formatRoomSpeech formats room info and never leaks room data when masked", () => {
    const gmcp = {
      "Room.Info": { name: "The Bakery", zone: "Midgaard", exits: ["south"] },
    };
    assert.equal(formatRoomSpeech(gmcp, "none"), "The Bakery, in Midgaard. Exits: south.");
    assert.equal(
      formatRoomSpeech({ "Room.Info": { name: "Secret Vault", exits: { north: 1, west: 2 } } }),
      "Secret Vault. Exits: north, west."
    );
    assert.equal(formatRoomSpeech(gmcp, "map"), "Location is currently masked.");
    assert.equal(formatRoomSpeech(gmcp, "blackout"), "Location is currently masked.");
    assert.equal(formatRoomSpeech({}, "none"), "No room information available yet.");
  });

  it("formatAgentSpeech summarizes latest trace entry and respects blackout mask and empty state", () => {
    const trace = [
      { step: 1, agent: "Pippin", choice: "look", note: "Check exits." },
      { step: 2, agent: "Pippin", choice: "buy bread", note: "Now holding 22 gold." },
    ];
    assert.equal(formatAgentSpeech(trace, "none"), "Pippin chose buy bread. Now holding 22 gold.");
    assert.equal(
      formatAgentSpeech([{ step: 3, choice: "south", note: "Return to square" }], "none", "Pippin"),
      "Pippin chose south. Return to square."
    );
    assert.equal(formatAgentSpeech(trace, "blackout"), "Stream is currently blacked out.");
    assert.equal(formatAgentSpeech([], "none"), "No AI decision trace available.");
    assert.equal(formatAgentSpeech(null, "none"), "No AI decision trace available.");
  });
});

describe("LiveDvrBuffer & duration formatters", () => {
  it("formats relative DVR offsets and clip durations cleanly", () => {
    assert.equal(formatRelativeOffset(0), "LIVE");
    assert.equal(formatRelativeOffset(900), "LIVE");
    assert.equal(formatRelativeOffset(12400), "-12s");
    assert.equal(formatRelativeOffset(60000), "-1m");
    assert.equal(formatRelativeOffset(95000), "-1m 35s");

    assert.equal(formatClipDuration(0), "0:00");
    assert.equal(formatClipDuration(45000), "0:45");
    assert.equal(formatClipDuration(125000), "2:05");
    assert.equal(formatClipDuration(3661000), "1:01:01");
  });

  it("reconstructs live stream state at any buffered index and folds evicted frames", () => {
    const dvr = new LiveDvrBuffer({ maxFrames: 3, maxLines: 100 });
    dvr.reset(
      {
        mask: "none",
        scrollback: ["Init line\n"],
        gmcp_latest: { "Char.Vitals": { hp: 100 } },
        recent_agent: [{ step: 1, choice: "look" }],
      },
      1000
    );

    dvr.push({ code: "o", data: "Line 1\n" }, 2000);
    dvr.push({ code: "g", data: { pkg: "Char.Vitals", data: { hp: 80 } } }, 5000);
    dvr.push({ code: "a", data: { step: 2, choice: "north" } }, 7000);

    const mid = dvr.snapshotAt(1);
    assert.equal(mid.items.length, 2);
    assert.equal(mid.items[1].text, "Line 1\n");
    assert.equal(mid.gmcpLatest["Char.Vitals"].hp, 100);
    assert.equal(mid.recentAgent.length, 1);
    assert.equal(mid.offsetMs, 5000);

    const end = dvr.snapshotAt(3);
    assert.equal(end.gmcpLatest["Char.Vitals"].hp, 80);
    assert.equal(end.recentAgent.length, 2);
    assert.equal(end.offsetMs, 0);

    // Pushing a 4th frame folds frame 1 into base without losing continuity.
    dvr.push({ code: "m", data: { label: "Boss fight" } }, 12000);
    assert.equal(dvr.length, 3);
    const atBase = dvr.snapshotAt(0);
    assert.equal(atBase.items.length, 2);
    assert.equal(atBase.items[1].text, "Line 1\n");
    assert.equal(atBase.offsetMs, 10000);
    const atLatest = dvr.snapshotAt(3);
    assert.equal(atLatest.items[2].kind, "marker");
    assert.equal(atLatest.items[2].label, "Boss fight");
  });

  it("wipes DVR buffer on panic purge and suppresses frames during blackout/map masks", () => {
    const dvr = new LiveDvrBuffer({ maxFrames: 20 });
    dvr.reset({ mask: "none", scrollback: ["Secret?\n"], gmcp_latest: { "Room.Info": { name: "Vault" } } }, 1000);
    dvr.push({ code: "s", data: { mask: "map" } }, 2000);
    dvr.push({ code: "g", data: { pkg: "Room.Info", data: { name: "Hidden" } } }, 3000);
    dvr.push({ code: "s", data: { mask: "blackout" } }, 4000);
    dvr.push({ code: "o", data: "Blocked\n" }, 5000);

    const duringMap = dvr.snapshotAt(2);
    assert.equal("Room.Info" in duringMap.gmcpLatest, false);

    const duringBlackout = dvr.snapshotAt(4);
    assert.equal(duringBlackout.mask, "blackout");
    assert.equal(duringBlackout.items.length, 1); // "Blocked\n" suppressed

    // Panic purge wipes the entire DVR buffer.
    const res = dvr.push({ code: "p" }, 6000);
    assert.equal(res.wiped, true);
    assert.equal(dvr.length, 0);
    const afterPanic = dvr.snapshotAt(0);
    assert.equal(afterPanic.mask, "blackout");
    assert.equal(afterPanic.items.length, 0);
    assert.equal(Object.keys(afterPanic.gmcpLatest).length, 0);
  });

  it("timeRange reports buffered wall-clock span, null when empty or wiped", () => {
    const dvr = new LiveDvrBuffer({ maxFrames: 10 });
    assert.equal(dvr.timeRange(), null);
    dvr.push({ code: "o", data: "a\n" }, 1000);
    dvr.push({ code: "o", data: "b\n" }, 3500);
    assert.deepEqual(dvr.timeRange(), { startMs: 1000, endMs: 3500 });
    // Panic purge wipes buffered history, so no time range can be disclosed.
    dvr.push({ code: "p" }, 9000);
    assert.equal(dvr.timeRange(), null);
  });
});
