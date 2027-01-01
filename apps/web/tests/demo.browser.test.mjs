// The demo script in the real <mudcast-player>, in a real browser. Needs no app
// build: src/lib/demo.ts is type-stripped and served beside packages/ on
// loopback, on a bare page. The built /demo page is covered by site.browser.test.mjs.
// DEMO_SHOTS=<dir>, or <dir> as an argument, also writes frames of the opening.
import { after, before, describe, it } from "node:test";
import assert from "node:assert/strict";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { stripTypeScriptTypes } from "node:module";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chrome, launch, sleep } from "./cdp.mjs";

const root = fileURLToPath(new URL("../../../", import.meta.url));
const skip = !chrome ? "no Chrome/Chromium" : typeof stripTypeScriptTypes !== "function" ? "needs Node 22.13" : false;
const PAGE = `<!doctype html><meta name="viewport" content="width=device-width"><style>body{margin:0;background:#090e13}
mudcast-player{height:560px}@media(max-width:780px){mudcast-player{height:auto}}</style><mudcast-player theme="dark" external-clip-controls></mudcast-player>
<script type="module">import "/packages/player/mudcast-player.js"; import * as demo from "/demo.js";
window.demo = demo; window.player = document.querySelector("mudcast-player"); window.ended = 0;
window.native = WebSocket; window.start = (o) => demo.playDemo(player, { onEnd: () => ended++, ...o }); window.ready = true;</script>`;

let server, browser, base;
before(async () => {
  if (skip) return;
  const script = stripTypeScriptTypes(await readFile(join(root, "apps/web/src/lib/demo.ts"), "utf8"));
  const files = { "/": ["text/html", PAGE], "/demo.js": ["text/javascript", script] };
  for (const f of ["core/index.js", "player/mudcast-player.js"])
    files[`/packages/${f}`] = ["text/javascript", await readFile(join(root, "packages", f), "utf8")];
  server = createServer((req, res) => {
    const [type, body] = files[req.url] ?? [];
    res.writeHead(body ? 200 : 404, { "content-type": `${type ?? "text/plain"}; charset=utf-8` });
    res.end(body);
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  base = `http://127.0.0.1:${server.address().port}/`;
  browser = await launch();
});
after(async () => {
  await browser?.close();
  server?.close();
});

const el = (name) => `player.shadowRoot.querySelector('[data-el="${name}"]')`;
const text = (name) => `${el(name)}.textContent.trim()`;
// The demo's clock can be moved forward, so a 74 second broadcast is tested in a few.
const CLOCK = `(() => { const now = performance.now.bind(performance), later = window.setTimeout.bind(window); let skew = 0;
  performance.now = () => now() + skew; window.skip = (ms) => { skew += ms; };
  window.setTimeout = (fn, ms, ...a) => later(fn, Math.min(ms ?? 0, 100), ...a); })()`;
const open = async (options = {}) => {
  const page = await browser.open(base, { network: true, ...options });
  for (let i = 0; i < 60 && !(await page.evaluate("window.ready === true")); i++) await sleep(50);
  return page;
};

describe("the demo in the real player", { skip }, () => {
  it("plays movement, combat and changing vitals through to the end, without a connection", async () => {
    const page = await open({ init: CLOCK });
    await page.evaluate("start()");
    assert.equal(await page.evaluate("WebSocket === native"), true);
    assert.equal(await page.evaluate(text("title")), "Synthetic demo: Ferry Bell");
    assert.match(await page.evaluate(text("terminal")), /The Lantern Gate/);
    assert.equal(await page.evaluate(text("hp-val")), "120/120");
    await page.evaluate("skip(5000)");
    await sleep(400);
    assert.match(await page.evaluate(text("terminal")), /> east\s*The Old Bridge/);
    assert.equal(await page.evaluate(text("combat-target")), "a marsh troll");
    assert.equal(await page.evaluate(text("hp-val")), "97/120");
    await page.evaluate("skip(70000)");
    await sleep(500);
    assert.match(await page.evaluate(text("status-text")), /^Ended/);
    assert.equal(await page.evaluate("ended"), 1);
    // Restart begins a clean broadcast.
    await page.evaluate("start()");
    await sleep(100);
    assert.doesNotMatch(await page.evaluate(text("terminal")), /The demo is over/);
    assert.equal(await page.evaluate(text("hp-val")), "120/120");
    assert.deepEqual([...new Set(page.requests.map((u) => new URL(u).host))], [new URL(base).host]);
    assert.equal(page.requests.some((u) => /\/v1\/|\/auth\/|demo\.invalid/.test(u)), false);
    await page.close();
  });

  it("pauses and catches up from the keyboard", async () => {
    const page = await open({ init: CLOCK });
    await page.evaluate("start()");
    await page.press("p", { alt: true });
    const before = await page.evaluate(text("terminal"));
    await page.evaluate("skip(9500)");
    await sleep(400);
    assert.equal(await page.evaluate(text("terminal")), before);
    assert.match(await page.evaluate(text("catchup-btn")), /^\d+ unread lines — Catch up/);
    await page.press("c", { alt: true });
    assert.match(await page.evaluate(text("terminal")), /topples into the river/);
    assert.equal(await page.evaluate(`${el("catchup-btn")}.hidden`), true);
    await page.press("v", { alt: true });
    assert.match(await page.evaluate(text("sr-assertive")), /64/);
    await page.close();
  });

  it("speaks rooms and the fight in Rooms & Highlights", async () => {
    const page = await open({ init: `localStorage.setItem("mudcast.speechMode", "highlights"); ${CLOCK}` });
    await page.evaluate("start()");
    await page.evaluate("skip(9500)");
    await sleep(400);
    const said = await page.evaluate(text("sr-polite"));
    assert.match(said, /The Old Bridge/);
    assert.match(said, /Fighting a marsh troll/);
    assert.match(said, /Combat over/);
    await page.close();
  });

  // What the player's own chrome shows or names. The transcript is the script's, and is left out.
  const WORDS = `(() => {
    const r = player.shadowRoot, out = [];
    for (const n of r.querySelectorAll("[aria-label], [title], [aria-valuetext]"))
      if (!n.closest("[hidden]")) out.push(n.getAttribute("aria-label"), n.getAttribute("title"), n.getAttribute("aria-valuetext"));
    for (const n of r.querySelectorAll(".topbar *, .controls *, .jump-btn, .catchup-btn, .shortcuts-table td"))
      if (!n.childElementCount && (!n.closest("[hidden]") || n.matches(".jump-btn"))) out.push(n.textContent);
    return out.filter(Boolean).join(" | ");
  })()`;
  const LIVE = /\blive\b|receiving gameplay|\d+ watching/i;

  it("never says it is live, on screen or in speech, from opening to end", async () => {
    const page = await open({ init: CLOCK });
    // Speech is recorded as it is written: each region is cleared soon after.
    await page.evaluate(`window.said = [];
      for (const n of player.shadowRoot.querySelectorAll(".sr-only[aria-live]"))
        new MutationObserver(() => n.textContent.trim() && said.push(n.textContent.trim())).observe(n, { childList: true, subtree: true, characterData: true });
      start()`);
    await sleep(400);
    assert.equal(await page.evaluate(text("status-text")), "Demo");
    assert.equal(await page.evaluate(`${el("viewers")}.hidden && ${el("health")}.hidden`), true);
    assert.equal(await page.evaluate(text("dvr-live-label")), "Latest");
    assert.doesNotMatch(await page.evaluate(WORDS), LIVE);
    await page.evaluate("skip(5000)");
    await sleep(300);
    await page.press("p", { alt: true });
    await sleep(200);
    await page.press("c", { alt: true });
    await sleep(200);
    // Rewind with the slider, then return with the button beside it.
    await page.evaluate(`(() => { const s = ${el("dvr-scrubber")}; s.value = "2"; s.dispatchEvent(new Event("input")); })()`);
    assert.doesNotMatch(await page.evaluate(WORDS), LIVE);
    assert.equal(await page.evaluate(text("dvr-live-label")), "Jump to latest");
    await page.evaluate(`${el("dvr-live-btn")}.click()`);
    await sleep(200);
    assert.equal(await page.evaluate(text("status-text")), "Demo");
    await page.evaluate("skip(70000)");
    await sleep(500);
    assert.doesNotMatch(await page.evaluate(WORDS), LIVE);
    const said = (await page.evaluate("said")).join(" | ");
    for (const line of [/Demo ready\./, /Demo paused/, /Resumed demo\. .* while paused/, /Returned to the latest line/, /Demo ended\./])
      assert.match(said, line);
    assert.doesNotMatch(said, LIVE);
    await page.close();
  });

  it("leaves a real broadcast live, even in a player that just showed the demo", async () => {
    const page = await open({ init: CLOCK });
    const names = ["Live MUD terminal output", "Jump to live edge", "Live DVR timeline", "Live edge", "↓ Jump to live",
      "Pause / resume live feed (buffers unread lines)", "Catch up and jump to live"];
    await page.evaluate("start()");
    await sleep(200);
    // An ordinary load whose hub claims to be synthetic: only the host page can say that.
    await page.evaluate(`(() => {
      const Socket = demo.demoSocket({ hold: true });
      window.WebSocket = class extends Socket {
        dispatchEvent(e) {
          if (!e.data) return super.dispatchEvent(e);
          const m = JSON.parse(e.data);
          m.init.synthetic = m.init.meta.synthetic = true;
          m.init.viewer_count = 3;
          return super.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(m) }));
        }
      };
      player.loadStream("real", location.origin);
      window.WebSocket = native;
    })()`);
    await sleep(400);
    assert.equal(await page.evaluate(text("status-text")), "Live");
    assert.equal(await page.evaluate(`${el("status-badge")}.dataset.state`), "live");
    assert.equal(await page.evaluate(text("dvr-live-label")), "LIVE");
    assert.equal(await page.evaluate(`${el("viewers")}.hidden`), false);
    assert.equal(await page.evaluate(text("viewers")), "3 watching");
    assert.match(await page.evaluate(text("health")), /^No added delay · Connected; /);
    assert.equal(await page.evaluate(text("sr-safety")), "Connected. Live feed resumed.");
    const words = await page.evaluate(WORDS);
    for (const name of names) assert.ok(words.includes(name), name);
    await page.close();
  });

  // A synthetic "real broadcast" the test can keep publishing to: an ordinary load, no synthetic option.
  const GO_REAL = `(() => {
    window.WebSocket = class extends EventTarget {
      constructor() { super(); window.sock = this; this.seq = 0; queueMicrotask(() => {
        this.dispatchEvent(new Event("open"));
        this.emit({ type: "init", init: { meta: { title: "Real broadcast" }, state: "live", mask: "none", last_seq: 0,
          effective_delay_sec: 0, viewer_count: 3, scrollback: ["Real square\\n"] } });
      }); }
      emit(m) { this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(m) })); }
      line(text) { this.emit({ type: "frame", frame: { seq: ++this.seq, code: "o", data: text + "\\n" } }); }
      send() {} close() {}
    };
    player.loadStream("real", location.origin);
    window.WebSocket = native;
  })()`;
  const DEMO_LINES = /Lantern Gate|Old Bridge|marsh troll|The demo is over/;
  const focused = "player.shadowRoot.activeElement?.dataset.el";

  it("gives a real broadcast that replaces a running demo its own frames and live keyboard controls", async () => {
    const page = await open({ init: CLOCK });
    await page.evaluate("start()");
    await page.evaluate("skip(5000)");
    await sleep(300);
    await page.evaluate(GO_REAL);
    // Everything the demo still had scheduled is now due, and none of it may arrive.
    await page.evaluate("skip(70000)");
    await sleep(500);
    assert.doesNotMatch(await page.evaluate(text("terminal")), DEMO_LINES);
    assert.equal(await page.evaluate("ended"), 0);
    assert.equal(await page.evaluate(text("status-text")), "Live");

    await page.press("p", { alt: true });
    await sleep(100);
    assert.equal(await page.evaluate(text("sr-assertive")), "Live feed paused");
    await page.evaluate(`sock.line("first new line"); sock.line("second new line")`);
    assert.doesNotMatch(await page.evaluate(text("terminal")), /new line/);
    assert.match(await page.evaluate(text("catchup-btn")), /^2 unread lines — Catch up/);
    await page.press("c", { alt: true });
    await sleep(100);
    assert.match(await page.evaluate(text("terminal")), /first new line\s*second new line/);
    assert.equal(await page.evaluate(text("sr-assertive")), "Resumed live feed. 2 new lines while paused.");

    // Rewind on the slider, then Shift+Tab to the button beside it to return.
    await page.evaluate(`${el("dvr-scrubber")}.focus()`);
    await page.press("ArrowLeft");
    assert.match(await page.evaluate(text("status-text")), /^DVR/);
    assert.equal(await page.evaluate(text("dvr-live-label")), "Go Live");
    assert.doesNotMatch(await page.evaluate(text("terminal")), /second new line/);
    await page.press("Tab", { shift: true });
    assert.equal(await page.evaluate(focused), "dvr-live-btn");
    await page.press("Enter");
    await sleep(100);
    assert.equal(await page.evaluate(text("status-text")), "Live");
    assert.equal(await page.evaluate(text("dvr-live-label")), "LIVE");
    assert.equal(await page.evaluate(text("sr-assertive")), "Returned to live edge");
    assert.match(await page.evaluate(text("terminal")), /second new line/);
    await page.close();
  });

  it("goes from a running demo to a replay and then a real broadcast without carrying anything over", async () => {
    const page = await open({ init: CLOCK });
    await page.evaluate("start()");
    await page.evaluate(`player.loadReplay([{ mcast: "0.2", title: "Saved walk" }, { dt_ms: 600000, seq: 1, code: "o", data: "later\\n" }]
      .map((l) => JSON.stringify(l)).join("\\n"), { autoplay: false })`);
    await page.evaluate("skip(70000)");
    await sleep(400);
    assert.equal(await page.evaluate(text("status-text")), "Replay");
    assert.doesNotMatch(await page.evaluate(text("terminal")), DEMO_LINES);
    assert.equal(await page.evaluate("ended"), 0);
    assert.equal(await page.evaluate(`${el("dvr-bar")}.hidden && ${el("viewers")}.hidden`), true);
    await page.press("p", { alt: true });
    assert.equal(await page.evaluate(text("sr-assertive")), "Replay playing from the start");

    await page.evaluate(GO_REAL);
    await sleep(300);
    assert.equal(await page.evaluate(text("status-text")), "Live");
    assert.equal(await page.evaluate(`${el("replay-bar")}.hidden && !${el("dvr-bar")}.hidden && !${el("pause-btn")}.hidden`), true);
    assert.deepEqual(await page.evaluate(`[${text("pause-btn")}, ${el("pause-btn")}.getAttribute("aria-pressed"), ${text("viewers")}]`),
      ["Pause", "false", "3 watching"]);
    await page.close();
  });

  it("holds the opening scene until started, and fits a 320px phone", async () => {
    const page = await open({ width: 320, height: 640, media: { "prefers-reduced-motion": "reduce" }, init: CLOCK });
    await page.evaluate("start({ hold: true })");
    await page.evaluate("skip(9500)");
    await sleep(400);
    assert.match(await page.evaluate(text("terminal")), /The Lantern Gate/);
    assert.doesNotMatch(await page.evaluate(text("terminal")), /The Old Bridge/);
    assert.ok((await page.evaluate("document.documentElement.scrollWidth")) <= 320);
    await page.close();
  });
});

const shots = process.env.DEMO_SHOTS ?? process.argv[2];
// Not registered otherwise: browser-gate counts any skip as a missing browser.
if (shots) it("captures the opening in real time", { skip }, async () => {
  await mkdir(shots, { recursive: true });
  // Real time, so both sizes are recorded side by side.
  await Promise.all([["desktop", { width: 1280, height: 720 }], ["phone", { width: 390, height: 844 }]].map(async ([name, size]) => {
    const page = await open(size);
    await page.evaluate("start()");
    const from = Date.now();
    for (const at of [300, 1500, 7000, 11_500]) {
      await sleep(Math.max(0, from + at - Date.now()));
      await writeFile(join(shots, `${name}-${at}.png`), await page.screenshot());
    }
    await page.close();
  }));
});
