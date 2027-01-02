// Drives the walkthrough page and the built app with real key presses in headless
// Chrome. This checks what reaches the live regions and the accessibility
// attributes. It does not check what a screen reader says: docs/AT-WALKTHROUGH.md.
import { after, before, describe, it } from "node:test";
import assert from "node:assert/strict";
import { chrome, launch, sleep } from "../../apps/web/tests/cdp.mjs";
import { LIVE } from "./live.mjs";
import { startServer } from "./server.mjs";

const skip = !chrome ? "no Chrome/Chromium" : typeof WebSocket === "undefined" && "needs Node 22";
let site, browser;
before(async () => {
  if (skip) return;
  site = await startServer();
  browser = await launch();
});
after(async () => {
  await browser?.close();
  site?.server.close();
});

// Page helpers. `heard` collects each announcement with the region it was made in.
const HELPERS = `
window.el = document.getElementById("player");
window.$ = (n) => el.shadowRoot.querySelector('[data-el="' + n + '"]');
window.focused = () => el.shadowRoot.activeElement?.dataset.el ?? null;
window.act = (name) => document.querySelector('[data-do="' + name + '"]').click();
window.wait = (ms) => new Promise((r) => setTimeout(r, ms));
window.heard = [];
for (const name of ["sr-polite", "sr-assertive", "sr-safety"]) new MutationObserver((ms) => {
  for (const m of ms) for (const n of m.addedNodes) if (n.textContent.trim()) heard.push(n.textContent);
}).observe($(name), { childList: true });
window.take = () => heard.splice(0);`;

async function player(options, fn) {
  const page = await browser.open(`${site.base}/at/`, { settle: 200, ...options });
  try {
    await page.evaluate(HELPERS);
    await fn(page, (expression) => page.evaluate(`(async () => { ${expression} })()`));
  } finally {
    await page.close();
  }
}
const live = `act("live"); await wait(250); take();`;

describe("player: speech", { skip, concurrency: 4 }, () => {
  for (const [mode, want] of [["off", ["Replay ended."]], ["highlights", ["Replay ended."]], ["all", ["one", "two", "Replay ended."]]]) {
    it(`says once that a replay ended, after its last lines (speech ${mode})`, () => player({}, async (_page, run) => {
      const out = await run(`el._applySpeechMode("${mode}", false);
        el.loadMcast(['{"mcast":"0.2"}', '[0,"o","one\\\\n"]', '[0,"o","two\\\\n"]', '[0,"x",{"reason":"eof"}]'].join("\\n"));
        await wait(300); return take();`);
      assert.deepEqual(out, want);
    }));
  }

  it("announces the replay buttons, including a restart from the end", () => player({}, async (page, run) => {
    await run(`el.loadMcast(testHub.replay(30), { autoplay: false }); $("replay-toggle").focus();`);
    const said = [];
    const press = async () => { await page.press("Enter"); said.push(...await run(`return take();`)); };
    await press(); await press(); await press(); await press();
    await run(`el._replayer.seek(999);`);
    await press();
    await run(`$("replay-stop").click(); await wait(60);`);
    said.push(...await run(`return take();`));
    assert.deepEqual(said, ["Replay playing from the start", "Replay paused", "Replay resumed", "Replay paused", "Replay playing from the start", "Replay reset to the start"]);
  }));

  it("Rooms & Highlights names each opponent once; Alt+V adds the condition", () => player({}, async (page, run) => {
    await run(`${live} el._applySpeechMode("highlights", false);`);
    const out = await run(`const r = {};
      testHub.fight("a goblin"); testHub.fight("a goblin", "is wounded"); await wait(50); r.start = take();
      testHub.fight("an orc", "looks angry"); await wait(50); r.next = take(); return r;`);
    await page.press("v", { alt: true });
    out.asked = await run(`return take();`);
    Object.assign(out, await run(`const r = {}; testHub.fight(null); testHub.fight(null); await wait(50); r.over = take();
      el._applySpeechMode("all", false); testHub.fight("a rat"); await wait(50); r.all = take(); return r;`));
    assert.deepEqual(out, {
      start: ["Fighting a goblin."], next: ["Fighting an orc."],
      asked: ["Hit points 88 of 100. Mana 34 of 40. Move 52 of 60. Fighting an orc, looks angry."],
      over: ["Combat over."], all: [],
    });
  }));

  it("never speaks a fight that is masked, blacked out or rewound past", () => player({}, async (_page, run) => {
    const out = await run(`${live} el._applySpeechMode("highlights", false); testHub.fight("a goblin"); await wait(50); take();
      const r = {}; const ask = async () => { el._speakVitals(); await wait(50); return take().join("|"); };
      testHub.mask("map"); await wait(60); take(); testHub.fight("SECRET"); testHub.fight(null); await wait(50); r.map = take(); r.mapAsk = await ask();
      testHub.mask("none"); await wait(60); testHub.fight("a goblin"); await wait(50); take(); el._seekDvr(0); r.rewound = await ask(); el._goLive();
      testHub.panic(); await wait(60); take(); testHub.fight("SECRET"); await wait(50); r.blackout = take(); r.blackoutAsk = await ask();
      return r;`);
    assert.deepEqual([out.map, out.blackout], [[], []]);
    for (const reply of [out.mapAsk, out.rewound, out.blackoutAsk]) assert.doesNotMatch(reply, /Fighting|SECRET/);
  }));

  it("says how much arrived while paused, and the LIVE button does not lose it", () => player({}, async (page, run) => {
    await run(live);
    await page.press("p", { alt: true });
    const out = { paused: await run(`const s = take(); testHub.lines(12); return s;`) };
    await page.press("c", { alt: true });
    out.resumed = await run(`return take();`);
    out.none = await run(`el._togglePause(); await wait(50); take(); el._catchUp(); await wait(50); return take();`);
    out.liveButton = await run(`el._togglePause(); await wait(50); take(); testHub.line("kept while paused");
      $("dvr-live-btn").click(); await wait(50); return [...take(), $("terminal").textContent.includes("kept while paused")];`);
    assert.deepEqual(out, {
      paused: ["Live feed paused"], resumed: ["Resumed live feed. 12 new lines while paused."],
      none: ["Resumed live feed. No new lines while paused."],
      liveButton: ["Resumed live feed. 1 new line while paused.", true],
    });
  }));
});

describe("player: keyboard and sliders", { skip, concurrency: 4 }, () => {
  it("the replay slider speaks time, and arrows step five seconds", () => player({}, async (page, run) => {
    await run(`act("replay-long"); $("scrubber").focus();`);
    const read = () => run(`return $("scrubber").getAttribute("aria-valuetext");`);
    const got = [await read()];
    for (const key of ["ArrowRight", "ArrowRight", "ArrowLeft", "ArrowLeft", "ArrowLeft"]) { await page.press(key); got.push(await read()); }
    await run(`el._replayer.seek(67);`); // two frames at 0:00, then one a second
    got.push(await read());
    const total = " of 1 minute 30 seconds";
    assert.deepEqual(got, ["0 seconds", "5 seconds", "10 seconds", "5 seconds", "0 seconds", "0 seconds", "1 minute 5 seconds"].map((t) => t + total));
    assert.equal(await run(`return focused();`), "scrubber");
  }));

  it("a focused slider stays quiet while playing and is right again once paused", () => player({}, async (_page, run) => {
    const out = await run(`const texts = []; const s = $("scrubber");
      new MutationObserver(() => texts.push(s.getAttribute("aria-valuetext"))).observe(s, { attributeFilter: ["aria-valuetext"] });
      el.loadMcast(testHub.replay(20)); s.focus(); await wait(50); texts.length = 0;
      await wait(3300); const focus = focused(); const playing = texts.length; el._replayer.pause(); await wait(50);
      return { focus, playing, paused: s.getAttribute("aria-valuetext"), label: $("time-label").textContent };`);
    assert.deepEqual([out.focus, out.playing], ["scrubber", 0]);
    assert.deepEqual([out.paused, out.label], ["3 seconds of 20 seconds", "00:03 / 00:20"]);
  }));

  it("Escape in the replay transcript goes to Play or Pause", () => player({}, async (page, run) => {
    await run(`act("replay-long"); $("terminal").focus();`);
    await page.press("Escape");
    assert.equal(await run(`return focused();`), "replay-toggle");
  }));

  it("Alt+letter is left alone in text fields and still works elsewhere", () => player({}, async (page, run) => {
    await run(live);
    const out = {};
    for (const id of ["notes", "theme"]) {
      await run(`document.getElementById("${id}").focus();`);
      await page.press("v", { alt: true });
      out[id] = (await run(`return take();`)).length;
    }
    assert.deepEqual(out, { notes: 0, theme: 1 });
  }));

  it("font size buttons keep focus at their limits and say the size", () => player({}, async (page, run) => {
    await run(`$("reading-btn").click(); await wait(50); $("font-inc").focus();`);
    for (let i = 0; i < 8; i++) await page.press("Enter");
    const out = await run(`return { focus: focused(), size: el._fontSize, off: $("font-inc").getAttribute("aria-disabled"), last: take().at(-1) };`);
    assert.deepEqual(out, { focus: "font-inc", size: 28, off: "true", last: "Font size 28 pixels, largest" });
  }));
});

const LUMINANCE = `
const canvas = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
const lum = (color) => { canvas.clearRect(0, 0, 1, 1); canvas.fillStyle = color; canvas.fillRect(0, 0, 1, 1);
  const [r, g, b] = [...canvas.getImageData(0, 0, 1, 1).data].map((v) => (v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
const ratio = (a, b) => { const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x); return (hi + 0.05) / (lo + 0.05); };`;

describe("player: contrast, forced colors and touch", { skip, concurrency: 4 }, () => {
  it("High Contrast keeps dim, 256-color and truecolor text at 7:1 or better", () => player({}, async (_page, run) => {
    const out = await run(`${LUMINANCE}
      el.setAttribute("theme", "high-contrast");
      const T = (r, g, b) => "2;" + [r, g, b].join(";");
      const steps = [0, 64, 128, 192, 255]; const colors = Array.from({ length: 256 }, (_, i) => "5;" + i);
      for (const r of steps) for (const g of steps) for (const b of steps) colors.push(T(r, g, b));
      const grounds = [null, ...colors.filter((_, i) => i % 7 === 0)];
      const seen = new Map(); const bad = []; let checked = 0;
      const check = (codes, name) => { el._clearTerminal(); el._appendOutput("\\x1b[" + codes + "mx\\x1b[0m\\n");
        const s = getComputedStyle(el.shadowRoot.querySelector(".term-line span"));
        if (s.opacity !== "1") bad.push(name + " opacity");
        return [s.color, s.backgroundColor === "rgba(0, 0, 0, 0)" ? "#000" : s.backgroundColor]; };
      // Text and background are adjusted separately, so measure each once and compare every pair.
      const fg = [["default", "#fff"], ...colors.map((c) => [c, check("2;38;" + c, c)[0]]), ...[30,31,32,33,34,35,36,37,90,91,92,93,94,95,96,97].map((c) => [c, check("2;" + c, c)[0]])];
      const bg = [["none", "#000"], ...colors.map((c) => [c, check("48;" + c, c)[1]])];
      const L = (list) => list.map(([n, c]) => [n, lum(c)]);
      const F = L(fg), B = L(bg); let worst = 99;
      for (const [f, x] of F) for (const [b, y] of B) { checked++; const v = (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); worst = Math.min(worst, v); if (v < 7 && bad.length < 9) bad.push(f + " on " + b + " " + v.toFixed(2)); }
      return { bad, checked, worst, distinct: new Set(fg.map(([, c]) => c)).size };`);
    assert.deepEqual(out.bad, []);
    assert.ok(out.checked > 100000 && out.distinct > 100, JSON.stringify(out));
  }));

  it("other themes keep the exact 256-color, truecolor and dim styles they were sent", () => player({}, async (_page, run) => {
    for (const theme of ["dark", "light", "paperback"]) {
      const out = await run(`el.setAttribute("theme", "${theme}"); el._clearTerminal(); el._appendOutput("\\x1b[2;38;2;10;20;30;48;5;17mx\\n");
        const s = getComputedStyle(el.shadowRoot.querySelector(".term-line span")); return [s.color, s.backgroundColor, s.opacity];`);
      assert.deepEqual(out, ["rgb(10, 20, 30)", "rgb(0, 0, 95)", "0.7"], theme);
    }
  }));

  it("the blackout panel is 7:1 in High Contrast", () => player({}, async (_page, run) => {
    const out = await run(`${LUMINANCE} el.setAttribute("theme", "high-contrast"); ${live} testHub.panic(); await wait(50);
      const bg = getComputedStyle($("blackout")).backgroundColor;
      return [...$("blackout").children].map((n) => ratio(getComputedStyle(n).color, bg));`);
    assert.equal(out.length, 3);
    for (const r of out) assert.ok(r >= 7, out.join());
  }));

  it("forced colors keep the meters, sliders and pressed buttons visible", () => player({ media: { "forced-colors": "active" } }, async (_page, run) => {
    const out = await run(`${LUMINANCE} ${live}
      const css = (n, pseudo) => getComputedStyle(n, pseudo);
      const sys = (name) => { const s = document.createElement("i"); s.style.cssText = "forced-color-adjust:none;color:" + name; document.body.append(s); const c = css(s).color; s.remove(); return c; };
      const track = $("hp-progress"), hud = $("hud-btn"), pause = $("pause-btn");
      return { active: matchMedia("(forced-colors: active)").matches, highlight: sys("Highlight"), canvas: sys("Canvas"),
        fill: css($("hp-bar")).backgroundColor, track: css(track).backgroundColor, border: css(track).borderTopStyle,
        pressed: css(hud).backgroundColor, unpressed: css(pause).backgroundColor,
        slider: [css($("dvr-scrubber")).forcedColorAdjust, css($("dvr-scrubber")).getPropertyValue("--slider-fill-color").trim()] };`);
    assert.equal(out.active, true);
    assert.deepEqual([out.fill, out.track, out.border, out.pressed], [out.highlight, out.canvas, "solid", out.highlight]);
    assert.notEqual(out.unpressed, out.pressed);
    assert.deepEqual(out.slider, ["none", "Highlight"]);
  }));

  it("touch targets are at least 44px high on a coarse pointer", () => player({ width: 390, height: 800, touch: true }, async (_page, run) => {
    const out = await run(`${live} const coarse = matchMedia("(pointer: coarse)").matches; const small = [];
      const measure = () => { for (const n of el.shadowRoot.querySelectorAll("button, a, select, summary, input[type=range]")) {
        const r = n.getBoundingClientRect(); if (n.checkVisibility() && r.height > 0 && r.height < 43.5) small.push((n.dataset.el || n.className || n.localName) + " " + r.height); } };
      $("play-cta").hidden = false; $("jump-btn").hidden = false; measure();
      el._togglePause(); measure(); el._catchUp();
      $("keys-btn").click(); measure(); $("keys-close").click(); act("replay-long"); measure();
      return { coarse, small };`);
    assert.deepEqual(out, { coarse: true, small: [] });
  }));

  it("markers can be selected, and a saved clip's link stays", () => player({}, async (_page, run) => {
    const out = await run(`${live} testHub.marker(); const r = { select: getComputedStyle(el.shadowRoot.querySelector(".term-marker")).userSelect };
      const real = setTimeout; const delays = []; window.setTimeout = (fn, ms, ...a) => { delays.push(ms); return real(fn, ms, ...a); };
      el._setClipFeedback("Clip saved: ", { linkHref: location.origin + "/clip/clip1", linkLabel: "Open clip" }); r.link = delays.includes(8000);
      el._setClipFeedback("Clip saved!"); r.plain = delays.includes(8000); window.setTimeout = real; return r;`);
    assert.deepEqual(out, { select: "text", link: false, plain: true });
  }));
});

describe("app", { skip, concurrency: 4 }, () => {
  const app = async (path, fn, options = {}) => {
    assert.ok(site.app, "build the app first: make web");
    const page = await browser.open(site.base + path, options);
    try { await fn(page); } finally { await page.close(); }
  };
  const find = (text) => `[...document.querySelectorAll("button, summary")].find((b) => b.checkVisibility() && ${text}.test(b.textContent.trim()))`;

  it("gives every view its own page title", async () => {
    const titles = {};
    for (const path of ["/?stream=synthetic", "/?sample=1", "/?view=clips", "/?view=muds", "/?view=devkit"]) {
      await app(path, async (page) => { titles[path] = await page.evaluate("document.title"); });
    }
    assert.deepEqual(Object.values(titles), ["Watch: Synthetic broadcast — MUDcast", "Replay — MUDcast", "Clips — MUDcast", "MUDs — MUDcast", "Dev Kit — MUDcast"]);
  });

  it("skips no heading level on any view", async () => {
    for (const path of ["/?stream=synthetic", "/?view=clips", "/?view=muds", "/?view=devkit"]) {
      await app(path, async (page) => {
        const levels = await page.evaluate(`[...document.querySelectorAll("main :is(h1,h2,h3,h4)")].filter((h) => h.checkVisibility()).map((h) => Number(h.localName[1]))`);
        assert.equal(levels[0], 1, path);
        levels.forEach((n, i) => assert.ok(!i || n - levels[i - 1] <= 1, `${path}: ${levels}`));
      });
    }
  });

  for (const [path, said] of [["/?stream=synthetic", "Live channels refreshed. 1 live."], ["/?view=clips", "Clips refreshed. 1 listed."], ["/?view=muds", "MUDs refreshed. 1 listed."]]) {
    it(`Refresh on ${path} keeps focus while loading and reports the result`, () => app(path, async (page) => {
      const button = "document.activeElement";
      await page.evaluate(`(() => { const real = fetch; window.calls = 0; window.fetch = async (...a) => { calls++; await new Promise((r) => setTimeout(r, 500)); return real(...a); };
        ${find("/^Refresh$/")}.focus(); })()`);
      await page.press("Enter");
      const during = await page.evaluate(`[${button}.textContent.trim(), ${button}.getAttribute("aria-disabled"), calls]`);
      await page.press("Enter");
      assert.deepEqual(during, ["Refreshing…", "true", 1]);
      assert.equal(await page.evaluate("calls"), 1, "a second press does nothing");
      await sleep(700);
      assert.deepEqual(await page.evaluate(`[${button}.textContent.trim(), document.querySelector('.sr-only[aria-live="polite"]').textContent]`), ["Refresh", said]);
    }));
  }

  // Opens the clip review by keyboard and leaves focus on Save Clip. `reply` is the
  // hub's answer to the save, as Response arguments; by default the clip is saved.
  const review = async (page, reply = `['{"clip_id":"clip1"}', { status: 201 }]`) => {
    await page.evaluate(`${LIVE} (() => { const real = fetch; window.posts = 0;
      window.fetch = async (url, o = {}) => { if (o.method !== "POST") return real(url, o);
        posts++; await new Promise((r) => setTimeout(r, 600)); return new Response(...${reply}); }; })();
      ${find("/^Review clip$/")}.focus()`);
    await page.press("Enter");
    await sleep(500);
    await page.evaluate(`${find("/^Save Clip$/")}.focus(); heard.length = 0`);
  };
  const button = `[document.activeElement.textContent.trim(), document.activeElement.getAttribute("aria-disabled"), posts]`;

  it("Watch Save Clip keeps focus while saving, sends one save and announces the result once", () => app("/?stream=synthetic", async (page) => {
    await review(page);
    assert.deepEqual(await page.evaluate(button), ["Save Clip", "false", 0], "reviewing saves nothing");
    await page.press("Enter");
    assert.deepEqual(await page.evaluate(button), ["Saving…", "true", 1]);
    await page.press("Enter");
    await sleep(900);
    assert.deepEqual(await page.evaluate(button), ["Save Clip", "false", 1], "a second press while saving does nothing");
    const heard = await page.evaluate("heard");
    assert.equal(heard.length, 1, heard.join(" | "));
    assert.match(heard[0], /^Public clip saved/);
    await page.press("Tab");
    await page.press("Tab");
    assert.equal(await page.evaluate("document.activeElement.textContent"), "Open public clip");
  }));

  it("a failed Watch save keeps focus on Save Clip and announces why once", () => app("/?stream=synthetic", async (page) => {
    await review(page, `['{"message":"The hub is full."}', { status: 507 }]`);
    await page.press("Enter");
    await sleep(900);
    assert.deepEqual(await page.evaluate(`[document.activeElement.textContent.trim(), heard]`), ["Save Clip", ["The hub is full."]]);
  }));

  it("focus moves to the stage when the clip controls go away under it", () => app("/?stream=synthetic", async (page) => {
    await review(page, `['{"code":"clips_disabled"}', { status: 403 }]`);
    await page.press("Enter");
    await sleep(900);
    assert.deepEqual(await page.evaluate(`[document.activeElement.id, !!document.querySelector("#clip-review"), heard]`),
      ["terminal-stage", false, ["Clips are disabled by this broadcaster. This stream cannot be saved as a clip."]]);
  }));

  it("the Go live menu closes when Tab leaves it, and not before", () => app("/?view=clips", async (page) => {
    await page.evaluate(`${find("/^Go live$/i")}.focus()`);
    await page.press("Enter");
    const state = `[document.querySelector(".broadcast-menu").open, document.querySelector(".broadcast-menu").contains(document.activeElement)]`;
    const seen = [];
    for (let i = 0; i < 3; i++) { await page.press("Tab"); seen.push(await page.evaluate(state)); }
    assert.deepEqual(seen, [[true, true], [true, true], [false, false]]);
  }));
});
