// The words the two volunteer guides promise, checked against the real player running
// the real demo script. It checks text only: what a screen reader says is for people
// to report. The page around the player is covered by apps/web/tests/site.browser.test.mjs.
import { after, before, describe, it } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { stripTypeScriptTypes } from "node:module";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chrome, launch, sleep } from "../apps/web/tests/cdp.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const skip = !chrome ? "no Chrome/Chromium" : typeof stripTypeScriptTypes !== "function" ? "needs Node 22.13" : false;
const PAGE = `<!doctype html><meta name="viewport" content="width=device-width">
<mudcast-player theme="dark" external-clip-controls></mudcast-player>
<script type="module">import "/packages/player/mudcast-player.js"; import * as demo from "/demo.js";
window.player = document.querySelector("mudcast-player"); window.said = [];
for (const n of player.shadowRoot.querySelectorAll(".sr-only[aria-live]"))
  new MutationObserver((records) => { for (const r of records) for (const a of r.addedNodes) if (a.textContent.trim()) said.push(a.textContent.trim()); })
    .observe(n, { childList: true });
window.start = () => demo.playDemo(player); window.ready = true;</script>`;
// The demo's clock can be moved forward, so 74 seconds are tested in a few.
const CLOCK = `(() => { const now = performance.now.bind(performance), later = window.setTimeout.bind(window); let skew = 0;
  performance.now = () => now() + skew; window.skip = (ms) => { skew += ms; };
  window.setTimeout = (fn, ms, ...a) => later(fn, Math.min(ms ?? 0, 100), ...a); })()`;

let server, browser, base, guides;
before(async () => {
  if (skip) return;
  // Joined lines, so a quoted phrase may wrap.
  guides = await Promise.all(["AT-WALKTHROUGH.md", "SCREEN-READER-FEEDBACK.md"]
    .map(async (f) => (await readFile(join(root, "docs", f), "utf8")).replace(/\s+/g, " ")));
  const files = { "/": ["text/html", PAGE],
    "/demo.js": ["text/javascript", stripTypeScriptTypes(await readFile(join(root, "apps/web/src/lib/demo.ts"), "utf8"))] };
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
const open = async () => {
  const page = await browser.open(base, { init: CLOCK });
  for (let i = 0; i < 60 && !(await page.evaluate("window.ready === true")); i++) await sleep(50);
  return {
    ...page,
    /** What was offered to speech since the last call. */
    async said() { await sleep(300); return page.evaluate("said.splice(0)"); },
    start: () => page.evaluate("start()"),
    skip: (ms) => page.evaluate(`skip(${ms})`),
    tap: (name) => page.evaluate(`${el(name)}.click()`),
    text: (name) => page.evaluate(`${el(name)}.textContent.trim()`),
    speech: (mode) => page.evaluate(`(() => { const s = ${el("speech-mode")}; s.value = "${mode}"; s.dispatchEvent(new Event("change")); })()`),
  };
};
/** Every phrase is really offered by the player, and really quoted by the guides (both, unless told otherwise). */
const promised = (said, phrases, where = guides) => {
  const all = said.join(" | ");
  for (const phrase of phrases) {
    assert.ok(all.includes(phrase), `player never offers "${phrase}": ${all}`);
    for (const guide of where) assert.ok(guide.includes(phrase), `guide does not quote "${phrase}"`);
  }
};

describe("the volunteer guides and the demo player agree", { skip, concurrency: true }, () => {
  it("Rooms & Highlights: set first, start again, hear the whole story once", async () => {
    const page = await open();
    await page.start();
    await page.said();
    await page.speech("highlights");
    promised(await page.said(), ["Speech mode: rooms and highlights"]);
    await page.start();
    const said = [];
    for (let at = 0; at < 76_000; at += 4000) { await page.skip(4000); said.push(...(await page.said())); }
    assert.deepEqual(said, ["Demo ready.", "The Old Bridge", "Fighting a marsh troll.", "Combat over.", "Ferry Landing",
      "The Drowned Chapel", "Fighting a bone sentinel.", "Combat over.", "Ferry Landing", "Demo ended."]);
    promised(said, ["The Old Bridge", "Ferry Landing", "The Drowned Chapel", "Fighting a marsh troll.", "Combat over.", "Demo ended."]);
    // The transcript outlives the story, for reading back.
    assert.match(await page.text("terminal"), /64H 42M 87V[^]*The demo is over/);
    await page.close();
  });

  it("Keys: room, vitals, opponent, and no AI", async () => {
    const page = await open();
    await page.start();
    await page.skip(12_000);
    await page.said();
    await page.tap("keys-btn");
    await page.tap("speak-room-btn");
    promised(await page.said(), ["The Old Bridge, in Fenwick. Exits: e, w."]);
    await page.tap("speak-vitals-btn");
    const calm = await page.said();
    promised(calm, ["Hit points 64 of 120. Mana 42 of 60. Move 87 of 90."], [guides[1]]);
    assert.doesNotMatch(calm.join(), /Fighting/);
    await page.tap("speak-agent-btn");
    promised(await page.said(), ["No AI decision trace available."]);
    await page.skip(33_500);
    await page.said();
    await page.tap("speak-vitals-btn");
    promised(await page.said(), ["Fighting a bone sentinel, has some cracks."], [guides[0]]);
    await page.tap("keys-close");
    assert.deepEqual(await page.said(), [], "closing repeats nothing");
    await page.close();
  });

  it("Pause and Catch up work, even when the demo ends in between", async () => {
    const page = await open();
    await page.start();
    await page.said();
    assert.equal(await page.text("pause-btn"), "Pause");
    await page.tap("pause-btn");
    promised(await page.said(), ["Demo paused"]);
    assert.equal(await page.text("pause-btn"), "Catch up");
    await page.skip(20_000);
    assert.deepEqual(await page.said(), [], "quiet while paused");
    await page.skip(60_000);
    promised(await page.said(), ["Demo ended."]);
    await page.tap("pause-btn");
    const said = await page.said();
    promised(said, ["Resumed demo."]);
    assert.match(said.join(), /\d+ new lines while paused/);
    // Starting again clears a pause.
    await page.tap("pause-btn");
    await page.start();
    assert.equal(await page.text("pause-btn"), "Pause");
    await page.close();
  });
});
