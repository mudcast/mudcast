// Real-DOM regression tests in headless Chrome. Everything is synthetic: a
// loopback file server, a throwaway profile, and stubbed hub responses.
// Skips when no Chrome/Chromium binary is available.
import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { existsSync, readdirSync } from "node:fs";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { createServer } from "node:http";
import { homedir, tmpdir } from "node:os";
import { join, normalize, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { clipWindowRule } from "./mudcast-player.js";

const root = fileURLToPath(new URL("../../", import.meta.url));

// Candidate browsers, in order. The Playwright headless shell comes first: it
// needs no ProcessSingleton Unix socket, so it still launches where AF_UNIX is
// unavailable (sandboxed CI), unlike full Chrome. $CHROME_BIN overrides.
function playwrightBrowser(kind, rest) {
  const base = join(homedir(), ".cache", "ms-playwright");
  let dirs = [];
  try {
    dirs = readdirSync(base)
      .filter((d) => d.startsWith(kind))
      .sort((a, b) => Number(b.slice(kind.length)) - Number(a.slice(kind.length)));
  } catch {
    return null;
  }
  for (const d of dirs) {
    const p = join(base, d, ...rest);
    if (existsSync(p)) return p;
  }
  return null;
}
const chromeCandidates = [
  process.env.CHROME_BIN,
  playwrightBrowser("chromium_headless_shell-", ["chrome-headless-shell-linux64", "chrome-headless-shell"]),
  playwrightBrowser("chromium-", ["chrome-linux64", "chrome"]),
  "/usr/bin/google-chrome",
  "/usr/bin/google-chrome-stable",
  "/usr/bin/chromium",
  "/usr/bin/chromium-browser",
].filter((p, i, all) => p && existsSync(p) && all.indexOf(p) === i);
const chrome = chromeCandidates[0] ?? null;

const COMMON_FLAGS = [
  "--disable-gpu", "--no-sandbox", "--disable-setuid-sandbox", "--disable-dev-shm-usage",
  "--no-first-run", "--disable-background-networking",
];
const flagsFor = (bin) => (bin.includes("headless-shell") ? COMMON_FLAGS : ["--headless=new", ...COMMON_FLAGS]);

// Full Chrome aborts at startup where AF_UNIX sockets are blocked (its
// ProcessSingleton). Probe candidates once and keep the first that dumps a DOM.
let chromeProbe = null;
function resolveChrome() {
  if (!chromeProbe) {
    chromeProbe = (async () => {
      for (const bin of chromeCandidates) {
        const profile = await mkdtemp(join(tmpdir(), "mc-chrome-probe-"));
        try {
          const dom = await new Promise((resolve, reject) => {
            execFile(
              bin,
              [...flagsFor(bin), `--user-data-dir=${profile}`, "--dump-dom", "data:text/html,<p>probe-ok</p>"],
              { timeout: 20000, maxBuffer: 1024 * 1024 },
              (err, stdout) => (err ? reject(err) : resolve(stdout))
            );
          });
          if (dom.includes("probe-ok")) return bin;
        } catch {
          // Try the next candidate.
        } finally {
          await rm(profile, { recursive: true, force: true, maxRetries: 3 });
        }
      }
      return null;
    })();
  }
  return chromeProbe;
}

// Runs `script` (module source that must call done(obj)) and returns obj.
async function runPage({ path = "/", page, head = "", script, budgetMs = 10000 }) {
  // Results are UTF-8 bytes mapped to Latin-1 before btoa, so non-ASCII text
  // (status copy such as "Clip saved — link copied!") survives the round trip.
  const report = `<script>window.done=(o)=>{const p=document.createElement("pre");p.id="result";let bin="";for(const b of new TextEncoder().encode(JSON.stringify(o)))bin+=String.fromCharCode(b);p.textContent=btoa(bin);document.body.append(p)};
window.sleep=(ms)=>new Promise(r=>setTimeout(r,ms));
addEventListener("error",e=>done({error:String(e.error?.stack||e.message)+" @"+e.lineno}));
addEventListener("unhandledrejection",e=>done({error:String(e.reason)}));</script>`;
  const server = createServer(async (req, res) => {
    const { pathname } = new URL(req.url, "http://localhost");
    try {
      if (pathname === "/") {
        let html = page ?? (await readFile(join(root, "web/index.html"), "utf8"));
        html = html.replace("<head>", () => `<head>${report}${head}`);
        html = html.replace("</body>", () => `<script type="module">${script}</script></body>`);
        res.setHeader("content-type", "text/html");
        return res.end(html);
      }
      const file = normalize(join(root, pathname));
      if (!file.startsWith(join(root, "packages") + sep)) throw new Error("outside");
      const body = await readFile(file);
      res.setHeader("content-type", "text/javascript");
      res.end(body);
    } catch {
      res.statusCode = 404;
      res.end();
    }
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  const bin = await resolveChrome();
  assert.ok(bin, "no Chrome/Chromium candidate could dump a DOM");
  const profile = await mkdtemp(join(tmpdir(), "mc-chrome-"));
  try {
    const url = `http://127.0.0.1:${server.address().port}${path}`;
    const dom = await new Promise((resolve, reject) => {
      execFile(
        bin,
        [
          ...flagsFor(bin),
          "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
          `--user-data-dir=${profile}`, `--virtual-time-budget=${budgetMs}`, "--dump-dom", url,
        ],
        { timeout: 40000, maxBuffer: 8 * 1024 * 1024 },
        (err, stdout, stderr) =>
          err ? reject(new Error(`${err.message}\n${String(stderr).slice(-2000)}`)) : resolve(stdout)
      );
    });
    const match = dom.match(/<pre id="result">([^<]+)<\/pre>/);
    assert.ok(match, "page reported no result");
    const out = JSON.parse(Buffer.from(match[1], "base64").toString("utf8"));
    assert.equal(out.error, undefined);
    return out;
  } finally {
    server.close();
    await rm(profile, { recursive: true, force: true, maxRetries: 3 });
  }
}

const BLANK = "<!doctype html><html><head></head><body></body></html>";
const SETUP = `
await import("/packages/player/mudcast-player.js");
const make = (attrs = "") => {
  const box = document.createElement("div");
  box.innerHTML = "<mudcast-player " + attrs + "></mudcast-player>";
  document.body.append(box);
  return box.firstChild;
};`;

describe("player in a real DOM", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("panic with speech off: safety text, cleared speech, inert terminal, parked and restored focus", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make(); const $ = (n) => el.shadowRoot.querySelector('[data-el="' + n + '"]');
const active = () => el.shadowRoot.activeElement?.dataset.el ?? null;
el._applySpeechMode("off", false);
$("sr-polite").textContent = "pre-purge line";
$("sr-assertive").textContent = "pre-purge vitals";
el._announceAssertive("pending pre-purge room");
$("terminal").focus();
el._mask = "blackout"; el._updateBlackout();
el._updateBlackout(); // a repeat call must not cancel the pending notice
await sleep(100);
const during = { safety: $("sr-safety").textContent, polite: $("sr-polite").textContent,
  assertive: $("sr-assertive").textContent, inert: $("terminal").inert, focus: active() };
el._speakVitals(); el._updateBlackout(); await sleep(100);
const reply = $("sr-assertive").textContent;
el._mask = "none"; el._updateBlackout(); await sleep(100);
const after = { inert: $("terminal").inert, focus: active(), safety: $("sr-safety").textContent };
$("terminal").focus(); el._mask = "blackout"; el._updateBlackout();
el._mask = "none"; el._updateBlackout({ announce: false }); await sleep(50);
done({ during, reply, after, silentFocus: active() });`,
    });
    assert.match(out.during.safety, /blacked out/);
    assert.deepEqual(
      [out.during.polite, out.during.assertive, out.during.inert, out.during.focus],
      ["", "", true, "blackout"]
    );
    assert.match(out.reply, /currently blacked out/);
    assert.deepEqual([out.after.inert, out.after.focus], [false, "terminal"]);
    assert.match(out.after.safety, /lifted/);
    assert.equal(out.silentFocus, "terminal");
  });

  it("empty view exposes no enabled Save, Download or Play Now control", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make();
const shown = [...el.shadowRoot.querySelectorAll('[data-el="save-clip-btn"],[data-el="clip-link"],[data-el="play-cta"]')]
  .filter((n) => getComputedStyle(n).display !== "none" && !n.disabled && n.getAttribute("aria-disabled") !== "true");
const host = make("external-clip-controls");
const load = (p) => getComputedStyle(p.shadowRoot.querySelector('[data-el="load-file-btn"]')).display;
done({ shown: shown.length, own: load(el), external: load(host) });`,
    });
    assert.equal(out.shown, 0);
    assert.notEqual(out.own, "none");
    assert.equal(out.external, "none");
  });

  it("uses readable defaults and keeps the HUD and reading settings operable", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make('style="display:block;width:390px"');
const $ = (name) => el.shadowRoot.querySelector('[data-el="' + name + '"]');
const size = () => getComputedStyle($("terminal")).fontSize;
const initial = size();
$("reading-btn").click();
const opened = $("reading-dialog").open;
$("font-inc").click();
$("spacing-btn").click();
$("reading-close").click();
$("hud-btn").click();
const hidden = $("hud").hidden && $("hud-btn").getAttribute("aria-pressed") === "false";
$("hud-btn").click();
const restored = !$("hud").hidden && $("hud-btn").getAttribute("aria-pressed") === "true";
const second = make();
done({ initial, opened, closed: !$("reading-dialog").open, hidden, restored, size: size(),
  fraction: $("terminal").clientHeight / innerHeight,
  persisted: [second._fontSize, second._lineSpacing] });`,
    });
    assert.equal(out.initial, "16px");
    assert.ok(out.opened && out.closed && out.hidden && out.restored);
    assert.ok(out.fraction >= 0.5);
    assert.equal(out.size, "18px");
    assert.deepEqual(out.persisted, [18, "relaxed"]);
  });

  it("at 320px the HUD and trace feed are not scroll containers", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make('style="display:block;width:320px"');
const css = (s) => getComputedStyle(el.shadowRoot.querySelector(s));
done({ hud: [css(".hud").overflowY, css(".hud").maxHeight], trace: [css(".trace-feed").overflowY, css(".trace-feed").maxHeight],
  wrap: css(".terminal-wrap").minHeight, term: css(".terminal-scroll").maxHeight });`,
    });
    assert.deepEqual(out.hud, ["visible", "none"]);
    assert.deepEqual(out.trace, ["visible", "none"]);
    assert.equal(out.wrap, "220px");
    assert.notEqual(out.term, "none");
  });

  it("Escape leaves the terminal and trace scroll regions, which describe how", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make(); const q = (s) => el.shadowRoot.querySelector(s);
q(".agent-section").hidden = false;
const results = ['[data-el="terminal"]', '[data-el="trace-feed"]'].map((s) => {
  const region = q(s); region.focus();
  region.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
  const a = el.shadowRoot.activeElement;
  return { to: a.dataset.el || a.tagName, hint: q("#" + region.getAttribute("aria-describedby"))?.textContent };
});
done({ results });`,
    });
    assert.deepEqual(out.results.map((r) => r.to), ["pause-btn", "SUMMARY"]);
    for (const r of out.results) assert.match(r.hint, /Shift\+Tab.*Escape/);
  });
});

describe("hidden player", { skip: !chrome && "no Chrome/Chromium" }, () => {
  // Hosts keep the player mounted under `hidden` on other views.
  // Closing an already-open dialog needs real frames: see apps/web/tests.
  it("ignores shortcuts while hidden", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make(); const box = el.parentElement;
const $ = (n) => el.shadowRoot.querySelector('[data-el="' + n + '"]');
const press = (key) => { const e = new KeyboardEvent("keydown", { altKey: true, key, bubbles: true, cancelable: true });
  document.dispatchEvent(e); return e.defaultPrevented; };
const r = {};
box.hidden = true;
r.taken = ["/", "v", "r", "a", "p", "l", "c"].filter(press);
r.openedHidden = $("keys-dialog").open;
box.hidden = false;
r.visible = press("/") && $("keys-dialog").open;
press("/");
r.closed = !$("keys-dialog").open;
done(r);`,
    });
    assert.deepEqual(out, { taken: [], openedHidden: false, visible: true, closed: true });
  });
});

// Stubs the hub and captures the polling interval before the viewer script runs.
const HUB = `<script>
window.hub = { streams: [], calls: 0, intervals: [], hidden: false };
Object.defineProperty(document, "hidden", { get: () => hub.hidden });
window.setInterval = (fn, ms) => { hub.intervals.push({ fn, ms }); return 1; };
window.WebSocket = class { close() {} send() {} addEventListener() {} };
window.fetch = async (url) => {
  const path = String(url);
  const json = (o) => new Response(JSON.stringify(o), { headers: { "content-type": "application/json" } });
  if (path.endsWith("/v1/streams")) { hub.calls++; return json(hub.streams); }
  if (path.endsWith("/v1/clips") || path.endsWith("/v1/muds")) return json([]);
  return new Response("", { status: 404 });
};
</script>`;
const TICK = `const tick = async () => { hub.intervals[0].fn(); await sleep(100); };
const stream = () => new URLSearchParams(location.search).get("stream");
await sleep(300);`;
const ONE = `hub.streams = [{ stream_id: "synthetic-1", character: "Tester" }];`;

describe("standalone viewer", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("polls every 30s, skips hidden tabs, and auto-joins a bare landing page once", async () => {
    const out = await runPage({
      head: HUB,
      script: `${TICK}
const ms = hub.intervals.map((i) => i.ms);
hub.hidden = true; const before = hub.calls; await tick(); const hiddenCalls = hub.calls - before;
hub.hidden = false; ${ONE}
document.dispatchEvent(new Event("visibilitychange")); await sleep(100);
done({ ms, hiddenCalls, joined: stream() });`,
    });
    assert.deepEqual(out, { ms: [30000], hiddenCalls: 0, joined: "synthetic-1" });
  });

  it("does not auto-join once the visitor is browsing Clips", async () => {
    const out = await runPage({
      head: HUB,
      script: `${TICK}
document.querySelector('[data-tab="clips"]').click(); ${ONE} await tick();
done({ joined: stream() });`,
    });
    assert.equal(out.joined, null);
  });

  it("does not auto-join from a deep link", async () => {
    const out = await runPage({
      path: "/?mud=offline",
      head: HUB,
      script: `${TICK} ${ONE} await tick(); done({ joined: stream(), polled: hub.calls });`,
    });
    assert.equal(out.joined, null);
    assert.ok(out.polled >= 2);
  });

  it("times out a response whose body stalls after the headers", async () => {
    const html = await readFile(join(root, "web/index.html"), "utf8");
    const fn = html.match(/function fetchWithTimeout[\s\S]*?\n    }\n/)[0];
    const out = await runPage({
      page: BLANK,
      // Sleep past the timeout before reading: a pending body read freezes
      // Chrome's virtual time, so the abort timer would never fire. After the
      // abort errors the stream, text() rejects (name varies once errored).
      script: `const FETCH_TIMEOUT_MS = 8000; ${fn}
window.fetch = async (url, { signal }) => new Response(new ReadableStream({
  start(c) { signal.addEventListener("abort", () => c.error(new DOMException("aborted", "AbortError"))); } }));
const res = await fetchWithTimeout("/x", {}, 100);
await sleep(300);
const outcome = await Promise.race([res.text().then(() => "resolved", (e) => "rejected:" + e.name), sleep(1000).then(() => "hung")]);
done({ outcome });`,
    });
    assert.match(out.outcome, /^rejected:/);
  });
});

// Synthetic room, combat and prompt text, CRLF endings, with a color that spans
// lines and one wrapped description.
const TRANSCRIPT = [
  "\x1b[1;36mMarket Square\x1b[0m\r\n",
  "\x1b[33mStalls crowd the cobbles, and the smell of bread and tar drifts over from the quay.\r\n",
  "A fountain drips here.\x1b[0m\r\n",
  "\r\n",
  "  [ Exits: n e ]\r\n",
  "\x1b[0m\r\n",
  "\x1b[31mA city guard slashes you!\x1b[0m\r\n",
  "\r\n",
  "\x1b[32m<98hp 100m>\x1b[0m ",
].join("");
const LINES = `
const TEXT = ${JSON.stringify(TRANSCRIPT)};
const term = () => el.shadowRoot.querySelector('[data-el="terminal"]');
const lines = () => [...term().querySelectorAll(".term-line")];
// Text and color of every character, independent of how spans are nested.
const cells = () => lines().map((line) => {
  const out = []; const walk = document.createTreeWalker(line, NodeFilter.SHOW_TEXT);
  while (walk.nextNode()) for (const ch of walk.currentNode.data) out.push(ch + getComputedStyle(walk.currentNode.parentElement).color);
  return out;
});
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
const chunks = (n) => { const out = []; for (let i = 0; i < TEXT.length; i += n) out.push(TEXT.slice(i, i + n)); return out; };
// Selects a light-DOM copy: selection APIs differ inside shadow roots.
const copied = () => {
  const box = document.createElement("div"); box.style.whiteSpace = "pre-wrap";
  box.append(...lines().map((n) => n.cloneNode(true))); document.body.append(box);
  getSelection().selectAllChildren(box); const text = getSelection().toString(); box.remove(); return text;
};`;

describe("transcript lines", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("keeps blank lines at full height and in copied text, and indents only wrapped rows", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make('style="display:block;width:480px"'); ${LINES}
el._applySpeechMode("all", false);
el._appendOutput(TEXT);
await sleep(5000); // speech is paced
const h =lines().map((n) => n.getBoundingClientRect().height);
const lefts = (n) => { const r = document.createRange(); r.selectNodeContents(lines()[n]); return [...r.getClientRects()].map((b) => Math.round(b.left)); };
done({ text: lines().map((n) => n.textContent), h, wrapped: lefts(1), col0: [lefts(0)[0], lefts(2)[0]], copied: copied(),
  select: getComputedStyle(term()).userSelect, live: term().getAttribute("aria-live"),
  speech: [...el.shadowRoot.querySelector('[data-el="sr-polite"]').children].map((n) => n.textContent) });`,
    });
    assert.deepEqual(out.text.slice(2), ["A fountain drips here.", "", "  [ Exits: n e ]", "", "A city guard slashes you!", "", "<98hp 100m> "]);
    for (const blank of [3, 5, 7]) assert.ok(Math.abs(out.h[blank] - out.h[0]) < 1, `blank ${out.h[blank]} vs ${out.h[0]}`);
    assert.ok(out.h[1] > out.h[0] * 1.5, "description wraps");
    assert.deepEqual(out.col0, [out.wrapped[0], out.wrapped[0]]);
    assert.ok(Math.max(...out.wrapped) > out.wrapped[0], "wrapped row steps in");
    assert.match(out.copied, /drips here\.\n\n {2}\[ Exits: n e \]\n\nA city guard slashes you!\n\n<98hp/);
    assert.equal(out.select, "text");
    assert.equal(out.live, "off");
    assert.equal(out.speech.length, 6);
    assert.ok(out.speech.every(Boolean), "no blank speech");
  });

  it("renders the same text and color for any chunking, late join, DVR and replay", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make('style="display:block;width:480px"'); ${LINES}
const r = {};
el._appendOutput(TEXT); const whole = cells();
const color = (n) => whole[n][0].slice(1);
r.colorSpansLines = color(1) === color(2) && color(2) !== color(4);
for (const n of [1, 2, 3, 7, 50]) { el._clearTerminal(); chunks(n).forEach((c) => el._appendOutput(c)); r["chunk" + n] = same(cells(), whole); }
const entries = TEXT.split(/(?<=\\n)/);
el._renderScrollback(entries); r.lateJoin = same(cells(), whole);
el._renderScrollback(entries.slice(0, 2)); entries.slice(2).forEach((c) => el._appendOutput(c)); r.joinThenLive = same(cells(), whole);
el._renderDvrItems(entries.map((text) => ({ kind: "output", text }))); r.dvr = same(cells(), whole);
const frames = chunks(3).map((data, i) => ({ dt_ms: 0, seq: i + 1, code: "o", data }));
el.loadMcast([{ mcast: "0.2", title: "t" }, ...frames].map((f) => JSON.stringify(f)).join(String.fromCharCode(10)));
await sleep(1500); r.replay = same(cells(), whole);
el._replayer.seek(frames.length); r.seek = same(cells(), whole);
done(r);`,
    });
    for (const [name, ok] of Object.entries(out)) assert.equal(ok, true, name);
  });

  it("invents no line breaks at frame boundaries, and drops carried color and text on clear", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make(); ${LINES}
const text = () => lines().map((n) => n.textContent);
el._appendOutput("<98hp> "); el._appendOutput("You hit the rat.");
const joined = text();
const node = lines()[0].firstChild; el._appendOutput(" Again."); const kept = lines()[0].firstChild === node;
el._clearTerminal(); el._appendOutput("a\\n\\rb\\n\\r"); const lfcr = text();
el._clearTerminal(); el._appendOutput("\\x1b[31msecret \\x1b["); el._clearTerminal();
const state = [el._sgr.length, el._openLine];
el._appendOutput("<img src=x>after\\r\\n");
done({ joined, kept, lfcr, state, after: lines().map((n) => n.innerHTML) });`,
    });
    assert.deepEqual(out.joined, ["<98hp> You hit the rat."]);
    assert.equal(out.kept, true, "appending keeps existing nodes, so a selection survives");
    assert.deepEqual(out.lfcr.slice(0, 2), ["a", "b"]);
    assert.deepEqual(out.state, [0, null]);
    assert.deepEqual(out.after, ["&lt;img src=x&gt;after"]);
  });
});

// A synthetic hub socket: the test pushes envelopes into the real client.
const FAKE_WS = `<script>
window.sockets = [];
window.WebSocket = class extends EventTarget {
  constructor() { super(); sockets.push(this); }
  send() {} close() {}
};</script>`;
const LIVE = `
let now = 1000000; Date.now = () => now;
const el = make('style="display:block;width:320px"');
const $ = (n) => el.shadowRoot.querySelector('[data-el="' + n + '"]');
el.loadStream("synthetic", location.origin);
let seq = 0;
const sock = () => sockets.at(-1);
const msg = (o) => sock().dispatchEvent(new MessageEvent("message", { data: JSON.stringify(o) }));
const open = () => sock().dispatchEvent(new Event("open"));
const frame = (code, data) => msg({ type: "frame", frame: { seq: ++seq, code, data } });
const fight = (extra) => frame("g", { pkg: "Char.Combat", data: { fighting: true, target: "a goblin", condition: "has a few scratches.", ...extra } });
const init = () => msg({ type: "init", init: { meta: { title: "t" }, state: "live", mask: "none", effective_delay_sec: 30,
  scrollback: [], gmcp_latest: { "Char.Combat": { fighting: true, target: "SNAPSHOT" },
  "Room.Info": { name: "Hall", exits: { n: 2, s: 3 } } } } });
const combat = () => $("combat-section").hidden ? "" : $("combat-target").textContent + "|" + $("combat-condition").textContent;
const health = () => $("health").textContent;`;

describe("spectator status and combat", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("keeps room details on demand, narrates the action once and drops pending speech under a map mask", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE}
open(); init();
const place = $("location-section");
const altR = () => document.dispatchEvent(new KeyboardEvent("keydown", { altKey: true, key: "r" }));
const update = (extra) => frame("g", { pkg: "Room.Info", data: { name: "Market", num: 6, ...extra } });
el._applySpeechMode("all", false);
frame("o", "Market\\nYou hit the recruit.\\n");
update();
const all = $("sr-polite").textContent;
const browseOrder = Boolean($("terminal").compareDocumentPosition($("sr-polite")) & Node.DOCUMENT_POSITION_FOLLOWING);
const folded = !place.open && !$("room-content").checkVisibility({ contentVisibilityAuto: true });
el._clearPolite();
el._applySpeechMode("highlights", false);
frame("o", "Market\\nYou hit the recruit.\\n");
update({ num: null });
update({ zone: "City", exits: { n: 7 } });
const highlights = $("sr-polite").textContent;
update({ num: 7, zone: "City", exits: { n: 7 } });
const distinctRooms = $("sr-polite").childElementCount;
altR(); await sleep(80);
const detail = $("sr-assertive").textContent;
place.querySelector("summary").click();
const expanded = place.open && $("room-content").innerText.includes("Market");
altR(); frame("s", { mask: "map" }); await sleep(80);
const pending = $("sr-assertive").textContent + $("sr-polite").textContent;
altR(); await sleep(80);
done({ all, browseOrder, folded, highlights, distinctRooms, detail, expanded, pending,
  masked: $("room-content").innerText, maskedSpeech: $("sr-assertive").textContent });`,
    });
    assert.equal(out.all, "MarketYou hit the recruit.");
    assert.ok(out.browseOrder && out.folded && out.expanded, JSON.stringify(out));
    assert.equal(out.highlights, "Market");
    assert.equal(out.distinctRooms, 2);
    assert.equal(out.detail, "Market, in City. Exits: n.");
    assert.equal(out.pending, "");
    assert.match(out.masked, /Location masked/i);
    assert.match(out.maskedSpeech, /currently masked/);
  });

  it("shows the published scrollback as recent play and lists live delay once", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE}
open();
msg({ type: "init", init: { meta: { title: "sample", capabilities: { privacy_mode: "structural" } },
  state: "live", mask: "none", effective_delay_sec: 30, scrollback: ["The Recruitment Center"] } });
done({ health: health(), caps: $("cap-pill").textContent });`,
    });
    assert.match(out.health, /^Delayed 30s .+ Connected; showing recent play$/);
    assert.equal(out.caps, "Structural filter");
  });

  it("shows delay, and tells a quiet game apart from a lost or broadcaster-side connection", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE}
const before = health();
open(); init();
const joined = health();
now += 90000; el._renderHealth(); const quiet = health();
frame("o", "a line"); const active = health();
const box = $("health").getBoundingClientRect(), host = el.getBoundingClientRect();
const visible = box.height > 0 && box.right <= host.right + 1 && $("health").scrollWidth <= $("health").clientWidth + 1;
frame("s", { state: "reconnecting" }); await sleep(100);
const producer = health(), said = $("sr-safety").textContent;
sock().dispatchEvent(new Event("close")); const dropped = health();
el.disconnect();
done({ before, joined, quiet, active, visible, producer, said, dropped, timer: el._healthTimer });`,
    });
    assert.equal(out.before, "Connecting to hub");
    // Not an exact match: the btoa report channel does not round-trip the separator dot.
    assert.match(out.joined, /^Delayed 30s .+ Connected; waiting for gameplay$/);
    assert.match(out.quiet, /Connected; game quiet, no new gameplay since you connected 1m ago/);
    assert.match(out.active, /Connected; receiving gameplay/);
    assert.equal(out.visible, true);
    assert.match(out.producer, /Connected to hub; broadcaster reconnecting/);
    assert.match(out.said, /still connected/);
    assert.match(out.dropped, /Disconnected from hub, reconnecting/);
    assert.equal(out.timer, null);
  });

  it("never revives combat from a snapshot, mask, blackout, reconnect or rewind", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE}
const r = {};
open(); init(); r.snapshot = combat();
r.exits = [...el.shadowRoot.querySelectorAll(".exit-chip")].map((n) => n.textContent);
fight({ target: "<img src=x onerror=1>", hp: "SECRET" }); r.hostile = combat(); r.img = !!el.shadowRoot.querySelector("img");
fight(); r.live = combat();
el._seekDvr(0); r.rewound = combat(); fight(); r.rewoundNew = combat();
frame("s", { mask: "map" }); r.rewoundMapRoom = $("room-content").textContent;
el._goLive(); r.afterMapRewind = combat();
fight(); r.underMap = combat();
frame("s", { mask: "none" }); r.mapLifted = combat();
fight(); frame("p", {}); r.panic = combat(); fight(); r.underBlackout = combat();
frame("s", { mask: "none" }); r.blackoutLifted = combat();
fight(); sock().dispatchEvent(new Event("close")); r.dropped = combat();
await sleep(1500); open(); init(); r.reconnected = combat();
fight(); fight({ fighting: false }); r.over = combat();
done(r);`,
    });
    assert.deepEqual(out.exits, ["n", "s"]);
    assert.equal(out.img, false);
    assert.equal(out.hostile.includes("SECRET"), false);
    assert.equal(out.live, "a goblin|has a few scratches.");
    for (const k of ["snapshot", "rewound", "rewoundNew", "afterMapRewind", "underMap", "mapLifted",
      "panic", "underBlackout", "blackoutLifted", "dropped", "reconnected", "over"]) {
      assert.equal(out[k], "", k);
    }
    assert.match(out.rewoundMapRoom, /Location masked/);
  });

  it("replay shows played combat and drops it on seek", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make();
const $ = (n) => el.shadowRoot.querySelector('[data-el="' + n + '"]');
const lines = [{ mcast: "0.2", title: "t" },
  { dt_ms: 0, seq: 1, code: "g", data: { pkg: "Char.Combat", data: { fighting: true, target: "a rat" } } },
  { dt_ms: 60000, seq: 2, code: "o", data: "later" }];
el.loadMcast(lines.map((l) => JSON.stringify(l)).join(String.fromCharCode(10)));
await sleep(100);
const played = $("combat-target").textContent;
el._replayer.seek(1);
done({ played, seeked: $("combat-section").hidden, health: $("health").hidden });`,
    });
    assert.deepEqual(out, { played: "a rat", seeked: true, health: true });
  });
});

describe("focus recovery when catching up", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("moves focus to the log when Catch up or Jump to live hides itself", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE}
open(); init();
const active = () => el.shadowRoot.activeElement?.dataset.el ?? null;
const output = () => { for (let i = 0; i < 100; i++) frame("o", "line " + i + "\\n"); };
const term = $("terminal");
const scrollUp = async () => { term.scrollTop = 0; term.dispatchEvent(new Event("scroll")); await sleep(50); };
const r = {};
output();
el._togglePause(); output(); $("catchup-btn").focus(); $("catchup-btn").click(); r.catchUp = active();
el._togglePause(); $("catchup-btn").focus();
document.dispatchEvent(new KeyboardEvent("keydown", { altKey: true, key: "c" })); r.altC = active();
await scrollUp(); $("jump-btn").focus(); r.jumpFocused = active(); $("jump-btn").click(); r.jump = active();
await scrollUp(); $("jump-btn").focus(); el._togglePause(); r.pauseOverJump = active(); el._togglePause();
await scrollUp(); $("jump-btn").focus(); term.scrollTop = term.scrollHeight; term.dispatchEvent(new Event("scroll")); r.scrolledDown = active();
$("keys-btn").focus(); el._togglePause(); el._catchUp(); r.elsewhere = active();
done(r);`,
    });
    assert.deepEqual(out, { catchUp: "terminal", altC: "terminal", jumpFocused: "jump-btn", jump: "terminal",
      pauseOverJump: "catchup-btn", scrolledDown: "terminal", elsewhere: "keys-btn" });
  });
});

const WATCH = `
const $ =(n) => el.shadowRoot.querySelector('[data-el="' + n + '"]');
const q = (s) => el.shadowRoot.querySelector(s);
const rect = (n) => n.getBoundingClientRect();
const shown = (n) => n.checkVisibility();
const play = (frames, header = {}) => { el.loadMcast([{ mcast: "0.2", title: "t", mud_name: "Test MUD", character: "Aidan", ...header },
  ...frames.map(([code, data], i) => ({ dt_ms: 0, seq: i + 1, code, data }))].map((l) => JSON.stringify(l)).join(String.fromCharCode(10)));
  return sleep(100); };
const g = (pkg, data) => ["g", { pkg, data }];
const FULL = [["o", "Market Square\\n"], g("Room.Info", { name: "Market Square", exits: { n: 1 } }),
  g("Char.Status", { level: 10, class: "thief" }),
  g("Char.Vitals", { hp: 98, maxhp: 122, mana: 100, maxmana: 100, mv: 102, maxmv: 110 }),
  g("Char.Combat", { fighting: true, target: "a city guard", condition: "is wounded." })];`;

describe("watch layout", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("wide: character and combat pane right of the transcript, vitals across the bottom", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make('style="display:block;width:1100px;height:600px"'); ${WATCH}
const full = () => Math.round(rect(q(".stage")).width - rect(q(".terminal-wrap")).width);
const empty = full();
await play(FULL);
const log = rect(q(".terminal-wrap")), hud = rect($("hud")), vit = rect($("vitals-section")), stage = rect(q(".stage"));
const r = { empty, right: hud.left >= log.right - 1 && Math.abs(hud.top - log.top) < 2, width: hud.width,
  below: vit.top >= log.bottom - 1 && vit.top >= hud.bottom - 1 && vit.width > hud.width + log.width - 3,
  inside: vit.bottom <= stage.bottom + 1,
  text: [$("character-name"), $("character-detail"), $("combat-target"), $("combat-condition"), $("hp-val")].map((n) => n.textContent),
  subtitle: $("subtitle").textContent, room: $("room-content").checkVisibility({ contentVisibilityAuto: true }),
  select: getComputedStyle($("terminal")).userSelect };
$("hud-btn").click();
r.off = [shown($("hud")), shown($("vitals-section")), full(), $("subtitle").textContent.startsWith("Aidan")];
$("hud-btn").click();
r.on = [shown($("character-name")), shown($("vitals-section"))];
done(r);`,
    });
    assert.ok(out.empty <= 2, "no empty column without data");
    assert.ok(out.right && out.below && out.inside, JSON.stringify(out));
    assert.ok(out.width >= 240 && out.width <= 288);
    assert.deepEqual(out.text, ["Aidan", "Level 10 thief", "a city guard", "is wounded.", "98/122"]);
    assert.equal(out.subtitle, "Test MUD");
    assert.equal(out.room, false);
    assert.equal(out.select, "text");
    assert.deepEqual([out.off[0], out.off[1], out.off[3]], [false, false, true]);
    assert.ok(out.off[2] <= 2);
    assert.deepEqual(out.on, [true, true]);
  });

  it("narrow: compact summary above the transcript and vitals below, without sideways overflow", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make('style="display:block;width:320px"'); ${WATCH}
await play(FULL);
const log = rect(q(".terminal-wrap")), sum = rect(q(".hud-summary")), vit = rect($("vitals-section"));
const rows = ["hp-row", "mana-row", "mv-row"].map((n) => rect($(n)));
done({ order: sum.bottom <= log.top + 1 && log.bottom <= vit.top + 1 && vit.bottom <= rect(q(".hud-details")).top + 1,
  columns: rect($("character-section")).top === rect($("combat-section")).top, summary: sum.height,
  oneRow: rows.every((r) => r.top === rows[0].top), overflow: q(".player").scrollWidth - q(".player").clientWidth });`,
    });
    assert.ok(out.order && out.columns && out.oneRow, JSON.stringify(out));
    assert.ok(out.summary <= 120, `summary ${out.summary}px`);
    assert.ok(out.overflow <= 0);
  });

  it("hides whatever the stream does not provide and follows masks", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make('style="display:block;width:1100px;height:600px"'); ${WATCH}
const state = () => ["character-section", "character-name", "character-detail", "combat-section", "vitals-section"].map((n) => shown($(n)));
const r = {};
await play([["o", "hi\\n"]], { character: "" }); r.none = [...state(), shown($("hud"))];
await play([g("Char.Vitals", { hp: 40 })], { character: "" });
r.partial = [shown($("hp-row")), shown($("hp-progress")), shown($("mana-row")), shown($("mv-row")), $("hp-val").textContent];
await play([g("Char.Vitals", { sp: 4 }), g("Char.Status", { level: null, class: 7 })], { character: "" }); r.unusable = state();
await play([g("Char.Status", { level: "3", class: "<img src=x>" })]); r.hostile = [$("character-detail").textContent, !!q("img")];
await play([...FULL, ["s", { mask: "blackout" }]]); r.blackout = state(); r.leak = $("hud").textContent.includes("thief");
done(r);`,
    });
    assert.deepEqual(out.none, [false, false, false, false, false, false]);
    assert.deepEqual(out.partial, [true, false, false, false, "40"]);
    assert.deepEqual(out.unusable, [false, false, false, false, false]);
    assert.deepEqual(out.hostile, ["Level 3 <img src=x>", false]);
    assert.deepEqual(out.blackout.slice(0, 4), [false, false, false, false]);
    assert.equal(out.leak, false);
  });
});

// reference/pairs.json: invented scenes with the exact text and the color of every run.
const PAIRS = new URL("../../reference/pairs.json", import.meta.url);

describe("paired reference screens", { skip: !chrome ? "no Chrome/Chromium" : !existsSync(PAIRS) && "no reference/pairs.json" }, () => {
  it("shows both sides of every pair with the text, blank rows and colors it was sent, and no others", async () => {
    const { pairs } = JSON.parse(await readFile(PAIRS, "utf8"));
    const screens = pairs.flatMap((p) => ["reference", "candidate"].map((side) => ({ name: `${p.id} ${side}`, ...p[side] })));
    const themes = ["dark", "light", "paperback", "high-contrast"];
    const run = async (theme) => {
      const out = await runPage({
        page: BLANK,
        budgetMs: 60000,
        script: `${SETUP}
const screens = ${JSON.stringify(screens)};
const el = make('theme="${theme}" style="display:block;width:1200px"');
const term = el.shadowRoot.querySelector('[data-el="terminal"]');
const names = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"];
const css = (c) => { const s = document.createElement("span"); s.style.color = c; term.append(s); const v = getComputedStyle(s).color; s.remove(); return v; };
const fallback = "#4b5263 #e06c75 #73c991 #e5c07b #61afef #c678dd #56b6c2 #dcd8cf".split(" ");
const palette = Object.fromEntries(names.map((n, i) => [n, css("var(--mc-ansi-" + i + ", " + fallback[i] + ")")]));
palette.default = getComputedStyle(term).color;
const seen = () => [...term.querySelectorAll(".term-line")].map((line) => {
  const cells = []; const walk = document.createTreeWalker(line, NodeFilter.SHOW_TEXT);
  while (walk.nextNode()) { const s = getComputedStyle(walk.currentNode.parentElement);
    for (const ch of walk.currentNode.data) cells.push(ch === " " ? ch : ch + s.color + s.backgroundColor); }
  return cells;
});
const want = (rows) => rows.map((runs) => runs.flatMap((r) => [...r.text].map((ch) => ch === " " ? ch : ch + palette[r.color] + "rgba(0, 0, 0, 0)")));
const bad = []; let checked = 0;
const check = (s, how) => { checked++; if (JSON.stringify(seen()) !== JSON.stringify(want(s.rows))) bad.push(s.name + " " + how); };
const cut = (t, n) => { const o = []; for (let i = 0; i < t.length; i += n) o.push(t.slice(i, i + n)); return o; };
for (const s of screens) {
  el._clearTerminal(); el._appendOutput(s.text); check(s, "live");
  const h = [...term.querySelectorAll(".term-line")].map((n) => n.getBoundingClientRect().height);
  if (h.some((x) => Math.abs(x - h[0]) > 1)) bad.push(s.name + " row heights");
  el._clearTerminal(); cut(s.text, 3).forEach((c) => el._appendOutput(c)); check(s, "chunked");
  el._renderScrollback(s.text.split(/(?<=\\n)/)); check(s, "late join");
  el.loadMcast([{ mcast: "0.2", title: "t" }, ...cut(s.text, 40).map((data, i) => ({ dt_ms: 0, seq: i + 1, code: "o", data }))]
    .map((l) => JSON.stringify(l)).join(String.fromCharCode(10)));
  await sleep(200); check(s, "replay"); el.disconnect();
}
done({ bad, checked, distinct: new Set(Object.values(palette)).size });`,
      });
      assert.deepEqual(out.bad, [], theme);
      assert.equal(out.checked, screens.length * 4);
      // Paperback and High Contrast may draw white and default text alike.
      assert.ok(out.distinct >= 8, `${theme}: ${out.distinct} distinct colors`);
    };
    await Promise.all(themes.map(run));
  });
});

// Records every announcement (a text insertion) in the player's live regions.
const HEARD = `
const heard = [];
for (const name of ["sr-polite", "sr-assertive", "sr-safety"]) {
  new MutationObserver((ms) => { for (const m of ms) for (const n of m.addedNodes) if (n.textContent.trim())
    heard.push({ region: name, text: n.textContent, t: performance.now() }); }).observe($(name), { childList: true });
}
const take = (region = "sr-polite") => heard.splice(0).filter((h) => h.region === region).map((h) => h.text);
const key = (k) => document.dispatchEvent(new KeyboardEvent("keydown", { altKey: true, key: k }));`;

describe("B1: replies are exposed while a modal dialog is open", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("speaks each reply once inside the open modal, then returns home without repeating it", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE} ${HEARD}
open(); init(); frame("g", { pkg: "Char.Vitals", data: { hp: 80, maxhp: 100 } }); await sleep(100); heard.length = 0;
const inside = (dialog, region) => $(dialog).open && $(dialog).contains($(region)) && $(region).checkVisibility();
const r = {};
$("keys-btn").click(); await sleep(50);
$("speak-vitals-btn").click(); await sleep(80);
r.vitals = [inside("keys-dialog", "sr-assertive"), take("sr-assertive")];
key("r"); await sleep(80); r.room = [inside("keys-dialog", "sr-assertive"), take("sr-assertive")];
$("speak-agent-btn").click(); await sleep(80); r.agent = [inside("keys-dialog", "sr-assertive"), take("sr-assertive").length];
$("keys-close").click(); await sleep(80);
r.closed = [heard.length, $("sr-assertive").textContent, !$("sr-assertive").closest("dialog"), !$("sr-safety").closest("dialog")];
key("v"); await sleep(80); r.home = take("sr-assertive");
// A reply still pending when the dialog closes is spoken once, outside it.
$("keys-btn").click(); await sleep(50); $("speak-vitals-btn").click(); $("keys-close").click(); await sleep(80);
r.pendingClose = [take("sr-assertive").length, !$("sr-assertive").closest("dialog")];
done(r);`,
    });
    assert.equal(out.vitals[0], true, "vitals reply is inside the modal");
    assert.deepEqual(out.vitals[1], ["Hit points 80 of 100."]);
    assert.equal(out.room[0], true, "Alt+R reply is inside the modal");
    assert.deepEqual(out.room[1], ["Hall. Exits: n, s."]);
    assert.deepEqual(out.agent, [true, 1]);
    assert.deepEqual(out.closed, [0, "", true, true]);
    assert.deepEqual(out.home, ["Hit points 80 of 100."]);
    assert.deepEqual(out.pendingClose, [1, true]);
  });

  it("exposes blackout and connection notices in every dialog, topmost first", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE} ${HEARD}
open(); init(); await sleep(100); heard.length = 0;
const where = () => $("sr-safety").closest("dialog")?.dataset.el ?? "home";
const r = {};
$("reading-btn").click(); await sleep(50);
frame("p", {}); await sleep(80); r.reading = [where(), take("sr-safety")];
key("/"); await sleep(50); frame("s", { mask: "none" }); await sleep(80); r.stacked = [where(), take("sr-safety")];
$("keys-close").click(); await sleep(50); r.unstacked = where();
$("reading-close").click(); await sleep(50);
$("clip-dialog").showModal(); await sleep(50);
sock().dispatchEvent(new Event("close")); await sleep(80); r.clip = [where(), take("sr-safety").map((t) => t.replace("\\u2026", "..."))];
$("clip-dialog").close(); await sleep(50); r.end = where();
done(r);`,
    });
    assert.equal(out.reading[0], "reading-dialog");
    assert.match(out.reading[1].join("|"), /^Broadcast blacked out[^|]*$/);
    assert.equal(out.stacked[0], "keys-dialog");
    assert.match(out.stacked[1].join("|"), /^Blackout lifted[^|]*$/);
    assert.equal(out.unstacked, "reading-dialog");
    assert.equal(out.clip[0], "clip-dialog");
    assert.match(out.clip[1].join("|"), /^Connection lost[^|]*$/);
    assert.equal(out.end, "home");
  });
});

describe("B2: All lines speech is whole and paced", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("joins split lines and escapes, and speaks an idle prompt once", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make(); const $ = (n) => el.shadowRoot.querySelector('[data-el="' + n + '"]'); ${HEARD}
el._applySpeechMode("all", false);
const r = {};
for (const c of ["You sl", "ash the gob", "lin.\\n"]) { el._appendOutput(c); await sleep(30); }
r.split = take(); await sleep(1500);
el._appendOutput("\\x1b[3"); el._appendOutput("1mRed\\x1b[0m rat.\\r"); el._appendOutput("\\n"); await sleep(50); r.escape = take(); await sleep(1500);
el._appendOutput("<98hp> "); await sleep(50); r.early = take(); await sleep(1500); r.prompt = take();
await sleep(1500); r.again = take();
el._appendOutput("You hit the rat.\\n"); await sleep(50); r.rest = take();
r.transcript = [...$("terminal").querySelectorAll(".term-line")].map((n) => n.textContent);
done(r);`,
    });
    assert.deepEqual(out.split, ["You slash the goblin."]);
    assert.deepEqual(out.escape, ["Red rat."]);
    assert.deepEqual(out.early, [], "an unfinished line waits");
    assert.deepEqual(out.prompt, ["<98hp>"]);
    assert.deepEqual(out.again, []);
    assert.deepEqual(out.rest, ["You hit the rat."], "the spoken prompt is not repeated");
    assert.deepEqual(out.transcript, ["You slash the goblin.", "Red rat.", "<98hp> You hit the rat."]);
  });

  it("collapses repeats, caps each batch and accounts for every skipped line", async () => {
    const out = await runPage({
      page: BLANK,
      budgetMs: 40000, // virtual time, not real time
      script: `${SETUP}
const el = make(); const $ = (n) => el.shadowRoot.querySelector('[data-el="' + n + '"]'); ${HEARD}
el._applySpeechMode("all", false);
for (let i = 0; i < 200; i++) { el._appendOutput(i % 2 ? "You slash the grue.\\n" : "Round " + i + ": the grue misses you.\\n"); await sleep(10); }
await sleep(20000);
const batches = [];
for (const h of heard) { const b = batches.at(-1); if (b && h.t - b.t < 5) b.lines.push(h.text); else batches.push({ t: h.t, lines: [h.text] }); }
done({ batches, lines: $("terminal").querySelectorAll(".term-line").length });`,
    });
    const lines = out.batches.flatMap((b) => b.lines);
    assert.ok(out.batches.length <= 5, `${out.batches.length} batches`);
    for (const [i, b] of out.batches.entries()) {
      assert.ok(b.lines.length <= 11, `${b.lines.length} lines in one batch`);
      assert.equal(new Set(b.lines).size, b.lines.length, "no repeats in a batch");
      if (i) assert.ok(b.t - out.batches[i - 1].t >= 990, "batches are at least a second apart");
    }
    const count = (line) => Number(line.match(/^(\d+) lines? skipped/)?.[1] ?? line.match(/, (\d+) times$/)?.[1] ?? 1);
    assert.equal(lines.reduce((sum, line) => sum + count(line), 0), 200, "spoken plus skipped covers every line");
    assert.ok(lines.some((l) => /^You slash the grue, \d+ times$/.test(l)), lines.join("|"));
    assert.ok(lines.some((l) => l.includes("Round 198")), "the newest line is kept");
    assert.equal(out.lines, 200, "the transcript keeps every line");
  });

  it("pause drops pending speech, and catch-up shows but does not read the backlog", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE} ${HEARD}
open(); init(); el._applySpeechMode("all", false); const r = {};
frame("o", "first\\n"); frame("o", "pending\\n"); frame("o", "<unfinished> "); await sleep(50); r.before = take();
key("p"); await sleep(2000); r.paused = take();
frame("o", "hidden one\\nhidden two\\n"); await sleep(1500); r.hidden = take();
key("c"); await sleep(2000); r.caughtUp = take();
r.transcript = $("terminal").textContent;
frame("o", "fresh\\n"); await sleep(50); r.fresh = take();
await sleep(1500); r.later = take();
done(r);`,
    });
    assert.deepEqual(out.before, ["first"]);
    assert.deepEqual([out.paused, out.hidden, out.caughtUp], [[], [], []]);
    assert.equal(out.transcript, "firstpending<unfinished> hidden onehidden two");
    assert.deepEqual([out.fresh, out.later], [["fresh"], []]);
  });

  // Each step runs with "stale" waiting for its batch and "prompt" for its idle flush.
  const transitions = {
    blackout: `frame("p", {})`,
    "map mask": `frame("s", { mask: "map" })`,
    "speech mode": `el._applySpeechMode("highlights", false)`,
    rewind: `el._seekDvr(0)`,
    "lost connection": `sock().dispatchEvent(new Event("close"))`,
    "broadcaster reconnecting": `frame("s", { state: "reconnecting" })`,
    "new snapshot": `init()`,
    "stream switch": `el.loadStream("other", location.origin)`,
    // Not an empty replay: that ends at once and says so.
    "replay load": `el.loadMcast('{"mcast":"0.2","title":"t"}\\n[60000,"o","later"]')`,
    disconnect: `el.disconnect()`,
    removal: `el.remove()`,
    "dialog open": `$("keys-btn").click()`,
  };
  it("drops pending speech on every lifecycle transition", async () => {
    const run = async ([name, step]) => {
      const out = await runPage({
        page: BLANK,
        head: FAKE_WS,
        script: `${SETUP} ${LIVE} ${HEARD}
open(); init(); el._applySpeechMode("all", false);
frame("o", "first\\n"); frame("o", "stale\\n"); frame("o", "prompt> "); await sleep(20);
const before = take(); ${step}; await sleep(3000);
done({ before, after: take() });`,
      });
      assert.deepEqual(out, { before: ["first"], after: [] }, name);
    };
    const all = Object.entries(transitions);
    for (let i = 0; i < all.length; i += 4) await Promise.all(all.slice(i, i + 4).map(run));
  });

  it("speaks the last lines at once when a stream or replay ends, and drops them on replay pause or seek", async () => {
    const out = await runPage({
      page: BLANK,
      head: FAKE_WS,
      script: `${SETUP} ${LIVE} ${HEARD}
open(); init(); el._applySpeechMode("all", false); const r = {};
frame("o", "first\\n"); frame("o", "last\\n"); frame("o", "bye"); frame("x", { reason: "stopped" }); await sleep(20);
r.live = take(); await sleep(2000); r.liveLater = take();
const load = (dt) => el.loadMcast([{ mcast: "0.2", title: "t" }, { dt_ms: 0, seq: 1, code: "o", data: "one\\n" },
  { dt_ms: 0, seq: 2, code: "o", data: "two\\n" }, { dt_ms: dt, seq: 3, code: "o", data: "three\\n" }].map((l) => JSON.stringify(l)).join("\\n"));
load(0); await sleep(100); r.replay = take(); await sleep(1500); r.replayLater = take();
load(60000); await sleep(100); r.playing = take(); el._replayer.pause(); await sleep(1500); r.paused = take();
load(60000); await sleep(100); take(); el._replayer.seek(2); await sleep(1500); r.seeked = take();
done(r);`,
    });
    assert.deepEqual([out.live, out.liveLater], [["first", "last", "bye"], []]);
    assert.deepEqual([out.replay, out.replayLater], [["one", "two", "three", "Replay ended."], []]);
    assert.deepEqual([out.playing, out.paused, out.seeked], [["one"], [], []]);
  });

  it("keeps a marker in order with the lines around it", async () => {
    const out = await runPage({
      page: BLANK,
      script: `${SETUP}
const el = make(); const $ = (n) => el.shadowRoot.querySelector('[data-el="' + n + '"]'); ${HEARD}
el._applySpeechMode("all", false);
el._appendOutput("a\\n"); el._appendOutput("b\\nask> "); el._appendMarker("Boss"); el._appendOutput("c\\n"); await sleep(2500);
done({ said: take() });`,
    });
    assert.deepEqual(out.said, ["a", "b", "ask>", "Marker: Boss", "c"]);
  });
});

describe("Save Clip dialog", { skip: !chrome && "no Chrome/Chromium" }, () => {
  const CLIP = `
const posts = []; let answer;
// The real clipboard answers in real time, which virtual time does not wait for.
const copies = []; let canCopy = true;
Object.defineProperty(navigator, "clipboard", { value: { writeText: async (t) => { if (!canCopy) throw new Error("refused"); copies.push(t); } } });
window.fetch = (url, o) => { posts.push([String(url), o.method, o.body]); return new Promise((ok, no) => { answer = { ok, no }; }); };
const reply = (status, body) => answer.ok(new Response(JSON.stringify(body), { status }));
const allow = (allow_clips = true) => msg({ type: "init", init: { meta: { title: "t", retention: { allow_clips } }, state: "live", mask: "none", scrollback: [], gmcp_latest: {} } });
const active = () => el.shadowRoot.activeElement?.dataset.el ?? null;
const ask = () => { $("save-clip-btn").focus(); $("save-clip-btn").click(); return $("clip-dialog").open; };
open(); allow(); await sleep(100);`;
  const page = (script) => runPage({ page: BLANK, head: FAKE_WS, script: `${SETUP} ${LIVE} ${HEARD} ${CLIP} ${script}` });

  it("Cancel and Escape close it, save nothing and return focus, every time", async () => {
    const out = await page(`
const r = [];
for (const how of ["cancel", "escape", "cancel", "escape"]) {
  const opened = ask(), first = active();
  if (how === "cancel") $("clip-cancel").click();
  else $("clip-dialog").dispatchEvent(new Event("cancel", { cancelable: true })); // what Escape fires
  await sleep(50); r.push([opened, first, $("clip-dialog").open, active()]);
}
done({ r, posts: posts.length });`);
    assert.equal(out.r.length, 4);
    for (const round of out.r) assert.deepEqual(round, [true, "clip-cancel", false, "save-clip-btn"]);
    assert.equal(out.posts, 0);
  });

  it("Save closes it, parks focus on the terminal while saving, sends one request and announces the result once", async () => {
    const out = await page(`
const r = {}; ask(); heard.length = 0;
$("clip-confirm").click(); await sleep(50);
const b = $("save-clip-btn");
r.saving = [$("clip-dialog").open, active(), b.textContent, b.disabled, b.getAttribute("aria-disabled")];
r.reopened = ask(); r.posts = posts;
reply(201, { clip_url: "/clip/c1" }); await sleep(100);
r.saved = [active(), b.textContent, b.disabled, b.getAttribute("aria-disabled")];
r.said = heard.map((h) => h.text); r.link = $("clip-feedback").querySelector("a")?.pathname;
r.copies = copies.map((u) => new URL(u).pathname);
canCopy = false; r.again = ask(); heard.length = 0; $("clip-confirm").click(); await sleep(50);
reply(201, { clip_url: "/clip/c2" }); await sleep(100);
r.uncopied = [active(), heard.map((h) => h.text)];
r.saving[2] = r.saving[2].replace("\\u2026", "...");
r.said = r.said.map((t) => t.replace("\\u2014", "-"));
r.posts = posts.slice(0, 1); r.count = posts.length;
done(r);`);
    assert.deepEqual(out.saving, [false, "terminal", "Saving...", true, null]);
    assert.equal(out.reopened, false, "a save in progress blocks a second one");
    assert.equal(out.count, 2, "one request per confirmed save");
    assert.match(out.posts[0][0], /\/v1\/streams\/synthetic\/clips$/);
    assert.deepEqual(out.posts[0].slice(1), ["POST", '{"title":"t"}']);
    assert.deepEqual(out.saved, ["save-clip-btn", "Save Clip", false, null]);
    assert.deepEqual(out.said, ["Clip saved - link copied! Open"]);
    assert.deepEqual([out.copies, out.link], [["/clip/c1"], "/clip/c1"]);
    assert.equal(out.again, true);
    assert.deepEqual(out.uncopied, ["save-clip-btn", ["Clip saved: Open clip"]]);
  });

  it("announces each error once, keeps focus and allows a retry", async () => {
    const out = await page(`
const r = [];
for (const fail of [() => reply(429, { message: "Too many clips." }), () => reply(500, {}), () => answer.no(new TypeError("offline"))]) {
  const opened = ask(); heard.length = 0; $("clip-confirm").click(); await sleep(50); fail(); await sleep(100);
  const f = $("clip-feedback"); r.push([opened, heard.map((h) => h.text), f.textContent, f.dataset.error, f.hidden, active()]);
}
done({ r });`);
    const errors = ["Too many clips.", "Could not save clip.", "Network error saving clip."];
    assert.deepEqual(out.r, errors.map((e) => [true, [e], e, "true", false, "save-clip-btn"]));
  });

  it("does not steal focus after a save, and never strands it when Save Clip is gone", async () => {
    const out = await page(`
const r = {};
ask(); $("clip-confirm").click(); await sleep(50); $("keys-btn").focus(); // moved on from the parked terminal
reply(201, { clip_id: "c1" }); await sleep(100); r.moved = active();
r.opened = [ask()]; allow(false); await sleep(20); $("clip-cancel").click();
r.gone = [$("save-clip-btn").hidden, $("clip-dialog").open, active()]; // at once, before any close event
allow(); r.opened.push(ask()); $("clip-confirm").click(); await sleep(50);
r.saving = [active(), $("save-clip-btn").disabled, $("save-clip-btn").getAttribute("aria-disabled")]; allow(false); await sleep(20);
r.hiddenWhileSaving = [active(), $("save-clip-btn").textContent]; // cancellation restores the label, parked focus is forgotten
done(r);`);
    assert.equal(out.moved, "keys-btn");
    assert.deepEqual([out.opened, out.saving], [[true, true], ["terminal", true, null]]);
    assert.deepEqual(out.gone, [true, false, "keys-btn"]);
    assert.deepEqual(out.hiddenWhileSaving, ["terminal", "Save Clip"]);
  });
});

describe("B5: ANSI text on ANSI backgrounds", { skip: !chrome && "no Chrome/Chromium" }, () => {
  const FG = [39, 30, 31, 32, 33, 34, 35, 36, 37, 90, 91, 92, 93, 94, 95, 96, 97];
  const BG = [40, 41, 42, 43, 44, 45, 46, 47, 100, 101, 102, 103, 104, 105, 106, 107];
  const sample = (theme) => runPage({
    page: BLANK,
    script: `${SETUP}
const el = make('theme="${theme}"'); const out = {};
for (const bg of ${JSON.stringify(BG)}) for (const fg of ${JSON.stringify(FG)}) el._appendOutput("\\x1b[" + fg + ";" + bg + "m" + fg + ";" + bg + "\\x1b[0m\\n");
for (const s of el.shadowRoot.querySelectorAll(".term-line span")) { const c = getComputedStyle(s); out[s.textContent] = [c.color, c.backgroundColor]; }
done(out);`,
  });
  const luminance = (css) => {
    const [r, g, b] = css.match(/[\d.]+/g).map((v) => (v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const contrast = ([a, b]) => {
    const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
    return (hi + 0.05) / (lo + 0.05);
  };

  it("High Contrast keeps every foreground and background pair at 7:1 or better", async () => {
    const out = await sample("high-contrast");
    assert.equal(Object.keys(out).length, FG.length * BG.length);
    const bad = Object.entries(out).filter(([, pair]) => contrast(pair) < 7).map(([k, pair]) => `${k}=${contrast(pair).toFixed(2)}`);
    assert.deepEqual(bad, []);
  });

  it("other themes keep their colors", async () => {
    const hex = (h) => `rgb(${[1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16)).join(", ")})`;
    const fgs = "#4b5263 #e06c75 #73c991 #e5c07b #61afef #c678dd #56b6c2 #dcd8cf #7f848e #ff7b86 #8ce0a8 #f5d68a #79c4ff #df8ef7 #70d6e3 #f8f5ee".split(" ");
    const bgs = "#1a1d24 #8f2d36 #2a6a3f #7c6021 #26547c #693678 #21636b #c8c4bc #4b5263 #b83b46 #3a8a55 #a8822e #3774aa #8f4ba3 #2f8a94 #eae6dc".split(" ");
    await Promise.all(["dark", "light", "paperback"].map(async (theme) => {
      const out = await sample(theme);
      BG.forEach((bg, i) => assert.deepEqual(out[`${FG[i + 1]};${bg}`], [hex(fgs[i]), hex(bgs[i])], `${theme} ${bg}`));
    }));
  });
});

// Synthetic hub for the player's own Save Clip dialog: injectable watch
// sockets, a scripted clip POST that waits for the test to answer it (and
// rejects on abort as fetch does), and a recording clipboard.
const CLIP_HUB = `<script>
window.sockets = []; window.posts = []; window.clipboard = [];
window.WebSocket = class {
  constructor(url) { this.url = String(url); this.l = {}; sockets.push(this); }
  addEventListener(t, f) { (this.l[t] ||= []).push(f); }
  receive(msg) { (this.l.message || []).forEach((f) => f({ data: JSON.stringify(msg) })); }
  send() {} close() {}
};
window.fetch = async (url, init = {}) => {
  const u = String(url);
  if (init.method === "POST" && u.endsWith("/clips")) {
    const post = { url: u, body: JSON.parse(init.body), aborted: false };
    posts.push(post);
    return new Promise((resolve, reject) => {
      post.answer = (data) => resolve(new Response(JSON.stringify(data), { status: 201, headers: { "content-type": "application/json" } }));
      init.signal?.addEventListener("abort", () => { post.aborted = true; reject(new DOMException("aborted", "AbortError")); });
    });
  }
  return new Response("{}", { headers: { "content-type": "application/json" } });
};
Object.defineProperty(navigator, "clipboard", { value: { writeText: async (t) => { clipboard.push(t); } }, configurable: true });
</script>`;
const CLIP_SETUP = `
await import("/packages/player/mudcast-player.js");
const make = () => { const box = document.createElement("div"); box.innerHTML = "<mudcast-player></mudcast-player>"; document.body.append(box); return box.firstChild; };
const $ = (el, n) => el.shadowRoot.querySelector('[data-el="' + n + '"]');
const init = (title) => ({ type: "init", init: { state: "live", mask: "none", last_seq: 0, viewer_count: 1,
  meta: { title, character: title, broadcaster: title, mud: "synthetic", retention: { allow_clips: true } },
  scrollback: ["scrollback line from " + title] } });
// The newest socket for a stream: loadStream() leaves torn-down ones behind.
const latest = (id) => sockets.findLast((s) => s.url.endsWith("/" + id));
const join = async (el, id, title) => {
  el.loadStream(id, location.origin);
  latest(id).receive(init(title));
  await sleep(30);
};
const watch = (el) => { const log = []; for (const t of ["clip-consent-requested", "clip-save-cancelled", "clip-saved"]) el.addEventListener(t, (e) => log.push([t, e.detail])); return log; };
const focusIn = (el) => el.shadowRoot.activeElement?.dataset.el ?? null;
const saveBtn = (el) => $(el, "save-clip-btn");`;

describe("Save Clip dialog", { skip: !chrome && "no Chrome/Chromium" }, () => {
  it("saves the reviewed stream from Confirm, then releases the page and reports the clip", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = {};
r.before = { open: $(el, "clip-dialog").open, focus: focusIn(el) };
saveBtn(el).click(); await sleep(30);
r.shown = { open: $(el, "clip-dialog").open, modal: $(el, "clip-dialog").matches(":modal"),
  stream: $(el, "clip-fact-stream").textContent, focus: focusIn(el) };
$(el, "clip-confirm").click(); await sleep(30);
r.saving = { open: $(el, "clip-dialog").open, text: saveBtn(el).textContent, disabled: saveBtn(el).disabled };
posts[0].answer({ clip_id: "abc123", clip_url: "/clip/abc123" }); await sleep(60);
r.after = { posts: posts.map((p) => [p.url.split("/v1/")[1], p.body]), text: saveBtn(el).textContent, disabled: saveBtn(el).disabled, focus: focusIn(el),
  feedback: $(el, "clip-feedback").textContent, link: $(el, "clip-feedback").querySelector("a")?.getAttribute("href"), hidden: $(el, "clip-feedback").hidden,
  clipboard, events, origin: location.origin };
done(r);`,
    });
    assert.equal(out.before.open, false);
    assert.equal(out.shown.open, true);
    assert.ok(out.shown.modal, "dialog is modal while the decision is pending");
    assert.equal(out.shown.stream, "Broadcast A");
    assert.deepEqual(out.saving, { open: false, text: "Saving…", disabled: true });
    assert.deepEqual(out.after.posts, [["streams/stream-a/clips", { title: "Broadcast A" }]]);
    assert.equal(out.after.text, "Save Clip");
    assert.equal(out.after.disabled, false);
    assert.equal(out.after.focus, "save-clip-btn");
    assert.match(out.after.feedback, /Clip saved — link copied!/);
    const clip = `${out.after.origin}/clip/abc123`;
    assert.equal(out.after.link, clip);
    assert.deepEqual(out.after.clipboard, [clip]);
    assert.deepEqual(out.after.events, [
      ["clip-consent-requested", { stream_id: "stream-a" }],
      ["clip-saved", { clip_id: "abc123", clip_url: "/clip/abc123", abs_clip_url: clip, stream_id: "stream-a" }],
    ]);
  });

  it("an unlisted stream says so, and its clip dialog never promises a listing (public streams keep the public promise)", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const initFor = (title, visibility) => ({ type: "init", init: { state: "live", mask: "none", last_seq: 0, viewer_count: 1, visibility,
  meta: { title, character: title, broadcaster: title, mud: "synthetic", retention: { allow_clips: true }, capabilities: { privacy_mode: "heuristic" } },
  effective_delay_sec: 30, scrollback: ["line from " + title] } });
const joinWith = async (el, id, title, visibility) => { el.loadStream(id, location.origin); latest(id).receive(initFor(title, visibility)); await sleep(30); };
const el = make(); await joinWith(el, "hidden-a", "Hidden A", "unlisted");
const r = {};
r.caps = $(el, "cap-pill").textContent;
saveBtn(el).click(); await sleep(30);
r.unlistedFact = $(el, "clip-fact-visibility").textContent;
r.consentVisibility = el._clipConsent.visibility;
$(el, "clip-cancel").click(); await sleep(30);
// A public stream on the same player afterwards reads public again.
await joinWith(el, "listed-b", "Listed B", "public");
r.capsPublic = $(el, "cap-pill").textContent;
saveBtn(el).click(); await sleep(30);
r.publicFact = $(el, "clip-fact-visibility").textContent;
$(el, "clip-cancel").click(); await sleep(30);
// An older hub that names no visibility is public.
await joinWith(el, "legacy-c", "Legacy C", undefined);
saveBtn(el).click(); await sleep(30);
r.legacyFact = $(el, "clip-fact-visibility").textContent;
done(r);`,
    });
    assert.match(out.caps, /^Unlisted · /, "the capability pill leads with the stream's visibility");
    // Live delay is presented in the connection line, so the pill omits it.
    assert.equal(out.caps, "Unlisted · Heuristic filter");
    assert.match(out.unlistedFact, /^Unlisted, like the stream: anyone with the clip's link can watch or download it, but it is not listed on the hub's Clips page\. Anyone you share the link with can pass it on\.$/);
    assert.equal(out.consentVisibility, "unlisted");
    assert.doesNotMatch(out.capsPublic, /Unlisted/);
    assert.match(out.publicFact, /^Saved clips are public: they are listed on the hub's Clips page, and anyone can watch or download them\.$/);
    assert.match(out.legacyFact, /^Saved clips are public: they are listed on the hub's Clips page/);
  });

  it("a clip_url that leaves the consented hub never becomes the link: the hub's own clip page is used instead", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
saveBtn(el).click(); await sleep(30); $(el, "clip-confirm").click(); await sleep(30);
posts[0].answer({ clip_id: "abc123", clip_url: "https://evil.example/clip/abc123" }); await sleep(60);
const a = $(el, "clip-feedback").querySelector("a");
done({ href: a?.getAttribute("href"), rel: a?.getAttribute("rel"), target: a?.getAttribute("target"), text: a?.textContent,
  clipboard, abs: events.find(([t]) => t === "clip-saved")?.[1].abs_clip_url, origin: location.origin });`,
    });
    const onHub = `${out.origin}/clip/abc123`;
    assert.equal(out.href, onHub);
    assert.deepEqual(out.clipboard, [onHub]);
    assert.equal(out.abs, onHub);
    assert.equal(out.rel, "noopener noreferrer");
    assert.equal(out.target, "_blank");
    assert.equal(out.text, "Open");
  });

  it("a stream change while the dialog is open withdraws it: nothing is published to the new stream", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = {};
saveBtn(el).click(); await sleep(30);
r.reviewed = $(el, "clip-fact-stream").textContent;
await join(el, "stream-b", "Broadcast B"); // the host switches streams under the open dialog
await sleep(30);
r.afterSwitch = { open: $(el, "clip-dialog").open, feedback: $(el, "clip-feedback").textContent, save: [saveBtn(el).hidden, saveBtn(el).disabled] };
$(el, "clip-confirm").click(); $(el, "clip-cancel").click(); await sleep(30); // stale clicks reach nothing
r.staleClicks = posts.length;
saveBtn(el).click(); await sleep(30);
r.reviewedB = { stream: $(el, "clip-fact-stream").textContent, open: $(el, "clip-dialog").open };
$(el, "clip-confirm").click(); await sleep(30);
posts[0].answer({ clip_id: "def456" }); await sleep(60);
r.posts = posts.map((p) => [p.url.split("/v1/")[1], p.body]);
r.events = events.map(([t, d]) => [t, d.stream_id, d.reason ?? d.clip_id]);
done(r);`,
    });
    assert.equal(out.reviewed, "Broadcast A");
    assert.equal(out.afterSwitch.open, false, "dialog closed by the switch");
    assert.match(out.afterSwitch.feedback, /Clip not saved: the stream changed/);
    assert.equal(out.staleClicks, 0, "no POST from the stale confirm or cancel");
    assert.deepEqual(out.reviewedB, { stream: "Broadcast B", open: true });
    assert.deepEqual(out.posts, [["streams/stream-b/clips", { title: "Broadcast B" }]], "only the re-reviewed stream is published");
    assert.deepEqual(out.events, [
      ["clip-consent-requested", "stream-a", null],
      ["clip-save-cancelled", "stream-a", "stream-changed"],
      ["clip-consent-requested", "stream-b", null],
      ["clip-saved", "stream-b", "def456"],
    ]);
  });

  it("a stream change during the save aborts it and its late answer lands on nothing", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = {};
saveBtn(el).click(); await sleep(30); $(el, "clip-confirm").click(); await sleep(30);
r.inFlight = { text: saveBtn(el).textContent, disabled: saveBtn(el).disabled };
await join(el, "stream-b", "Broadcast B");
await sleep(30);
r.afterSwitch = { aborted: posts[0].aborted, text: saveBtn(el).textContent, disabled: saveBtn(el).disabled,
  feedback: $(el, "clip-feedback").textContent, hidden: $(el, "clip-feedback").hidden };
posts[0].answer({ clip_id: "abc123" }); await sleep(60);
r.late = { clipboard, events: events.map(([t, d]) => [t, d.stream_id, d.stage ?? d.clip_id, d.outcome]),
  feedback: $(el, "clip-feedback").textContent, link: $(el, "clip-feedback").querySelector("a")?.getAttribute("href") ?? null };
done(r);`,
    });
    assert.deepEqual(out.inFlight, { text: "Saving…", disabled: true });
    assert.equal(out.afterSwitch.aborted, true, "request aborted");
    assert.equal(out.afterSwitch.text, "Save Clip");
    assert.equal(out.afterSwitch.disabled, false, "the new stream's Save control is usable");
    assert.match(out.afterSwitch.feedback, /Clip save interrupted: the stream changed before the hub answered/);
    assert.deepEqual(out.late.clipboard, []);
    assert.equal(out.late.link, null, "no link to the old clip on the new stream");
    assert.match(out.late.feedback, /Clip save interrupted/);
    assert.deepEqual(out.late.events, [
      ["clip-consent-requested", "stream-a", null, null],
      ["clip-save-cancelled", "stream-a", "request", "unknown"],
    ]);
  });

  it("Cancel and Escape close the modal, return focus and publish nothing", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = {};
saveBtn(el).focus(); saveBtn(el).click(); await sleep(30);
const dialog = $(el, "clip-dialog");
r.modal = dialog.matches(":modal");
$(el, "clip-cancel").click(); await sleep(30);
r.cancel = { open: dialog.open, focus: focusIn(el), consent: el._clipConsent };
saveBtn(el).click(); await sleep(30);
dialog.dispatchEvent(new Event("cancel", { bubbles: true, cancelable: true })); await sleep(30);
r.escape = { open: dialog.open, defaultPrevented: true, focus: focusIn(el) };
r.posts = posts.length; r.events = events.map(([t, d]) => [t, d.stream_id, d.reason]);
done(r);`,
    });
    assert.equal(out.modal, true);
    assert.deepEqual([out.cancel.open, out.cancel.consent], [false, null]);
    assert.equal(out.cancel.focus, "save-clip-btn");
    assert.deepEqual([out.escape.open, out.escape.focus], [false, "save-clip-btn"]);
    assert.equal(out.posts, 0);
    assert.deepEqual(out.events, [
      ["clip-consent-requested", "stream-a", null],
      ["clip-save-cancelled", "stream-a", "user"],
      ["clip-consent-requested", "stream-a", null],
      ["clip-save-cancelled", "stream-a", "user"],
    ]);
  });

  it("a stale close event from an earlier cancel does not withdraw a dialog opened again", async () => {
    // Chrome queues a dialog's close event for the next frame; a dialog opened
    // again before then would receive it while open. Delivered directly here,
    // since headless virtual time produces frames only when something else moves.
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = {};
const dialog = $(el, "clip-dialog");
saveBtn(el).click(); await sleep(30);
$(el, "clip-cancel").click();
saveBtn(el).click(); // reopened before the browser can deliver the queued close event
r.sync = { open: dialog.open, consent: el._clipConsent?.streamId ?? null };
dialog.dispatchEvent(new Event("close"));
r.stale = { open: dialog.open, consent: el._clipConsent?.streamId ?? null, focus: focusIn(el) };
$(el, "clip-confirm").click(); await sleep(30);
posts[0]?.answer({ clip_id: "abc123" }); await sleep(60);
r.posts = posts.map((p) => [p.url.split("/v1/")[1], p.body]);
r.events = events.map(([t, d]) => [t, d.stream_id, d.reason ?? d.clip_id ?? null]);
done(r);`,
    });
    assert.deepEqual(out.sync, { open: true, consent: "stream-a" });
    assert.deepEqual(out.stale, { open: true, consent: "stream-a", focus: "clip-cancel" });
    assert.deepEqual(out.posts, [["streams/stream-a/clips", { title: "Broadcast A" }]]);
    assert.deepEqual(out.events, [
      ["clip-consent-requested", "stream-a", null],
      ["clip-save-cancelled", "stream-a", "user"],
      ["clip-consent-requested", "stream-a", null],
      ["clip-saved", "stream-a", "abc123"],
    ]);
  });

  it("replay, reconnect and blackout each withdraw the open consent", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = { reasons: [] };
const open = async () => { saveBtn(el).click(); await sleep(30); return $(el, "clip-dialog").open; };
const closed = () => !$(el, "clip-dialog").open;
r.open = await open();
el.loadMcast(JSON.stringify({ v: 1, title: "replay" }) + "\\n" + JSON.stringify([0, 0, "o", "x"]) + "\\n", { autoplay: false }); await sleep(30);
r.replay = { closed: closed(), saveHidden: saveBtn(el).hidden, canSave: (el._saveClip(), el._clipConsent !== null) };
await join(el, "stream-a", "Broadcast A"); r.open2 = await open();
latest("stream-a").receive(init("Broadcast A")); await sleep(30); // reconnect: new InitSnapshot
r.reconnect = closed();
await sleep(30); saveBtn(el).click(); await sleep(30); r.open3 = $(el, "clip-dialog").open;
latest("stream-a").receive({ type: "frame", frame: { seq: 1, code: "p" } }); await sleep(30);
r.blackout = { closed: closed(), overlay: !$(el, "blackout").hidden };
saveBtn(el).click(); await sleep(30); // no consent is asked for while blacked out
r.blackoutClick = { open: $(el, "clip-dialog").open, feedback: $(el, "clip-feedback").textContent, consent: el._clipConsent };
$(el, "clip-confirm").click(); await sleep(30);
r.posts = posts.length; r.reasons = events.filter(([t]) => t === "clip-save-cancelled").map(([, d]) => d.reason);
done(r);`,
    });
    assert.deepEqual([out.open, out.open2, out.open3], [true, true, true]);
    assert.equal(out.replay.closed, true);
    assert.equal(out.replay.saveHidden, true);
    assert.equal(out.replay.canSave, false, "no dialog in replay mode");
    assert.equal(out.reconnect, true, "a new InitSnapshot replaces the reviewed buffer");
    assert.deepEqual(out.blackout, { closed: true, overlay: true });
    assert.equal(out.blackoutClick.open, false);
    assert.equal(out.blackoutClick.consent, null);
    assert.match(out.blackoutClick.feedback, /Clips cannot be saved during a blackout\./);
    assert.equal(out.posts, 0);
    assert.deepEqual(out.reasons, ["stream-changed", "stream-reset", "blackout"]);
  });

  it("blackout during a save aborts it, leaves Save usable, and saving works again once the blackout lifts", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = {};
saveBtn(el).click(); await sleep(30); $(el, "clip-confirm").click(); await sleep(30);
latest("stream-a").receive({ type: "frame", frame: { seq: 1, code: "p" } }); await sleep(30);
r.during = { aborted: posts[0].aborted, text: saveBtn(el).textContent, disabled: saveBtn(el).disabled, hidden: saveBtn(el).hidden,
  feedback: $(el, "clip-feedback").textContent,
  events: events.map(([t, d]) => [t, d.stream_id, d.stage ?? null, d.reason ?? null, d.outcome ?? null]) };
posts[0].answer({ clip_id: "abc123" }); await sleep(60);
r.late = { saved: events.filter(([t]) => t === "clip-saved").length, clipboard, focus: focusIn(el) };
latest("stream-a").receive({ type: "frame", frame: { seq: 2, code: "s", data: { mask: "none" } } }); await sleep(30);
saveBtn(el).click(); await sleep(30);
r.lifted = { open: $(el, "clip-dialog").open, stream: $(el, "clip-fact-stream").textContent, focus: focusIn(el) };
done(r);`,
    });
    assert.equal(out.during.aborted, true);
    assert.equal(out.during.text, "Save Clip");
    assert.equal(out.during.disabled, false, "not left disabled by the skipped cleanup");
    assert.equal(out.during.hidden, false);
    assert.match(out.during.feedback, /Clip save interrupted: the stream blacked out/);
    assert.deepEqual(out.during.events, [
      ["clip-consent-requested", "stream-a", null, null, null],
      ["clip-save-cancelled", "stream-a", "request", "blackout", "unknown"],
    ]);
    // Focus parked on the blackout notice, not stranded in the closed dialog.
    assert.deepEqual(out.late, { saved: 0, clipboard: [], focus: "blackout" });
    assert.deepEqual(out.lifted, { open: true, stream: "Broadcast A", focus: "clip-cancel" });
  });

  it("blackout with the dialog open: focus reaches the visible notice at once, and the withdrawn clip is spoken after the blackout (F2, F3)", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = {};
saveBtn(el).click(); await sleep(30); // opened without focusing Save first
r.before = { open: $(el, "clip-dialog").open, overlayHidden: $(el, "blackout").hidden };
latest("stream-a").receive({ type: "frame", frame: { seq: 1, code: "p" } });
// Nothing awaited: the state right after the panic handler returned.
r.atOnce = { open: $(el, "clip-dialog").open, overlayHidden: $(el, "blackout").hidden, focus: focusIn(el),
  stolen: el._blackoutFocusStolen, consent: el._clipConsent, feedback: $(el, "clip-feedback").textContent,
  inert: $(el, "terminal").inert };
await sleep(120);
r.spoken = { safety: $(el, "sr-safety").textContent, reply: $(el, "sr-assertive").textContent, focus: focusIn(el) };
const safety = r.spoken.safety;
r.order = [safety.indexOf("Broadcast blacked out."), safety.indexOf("Clip not saved: the stream blacked out.")];
r.events = events.map(([t, d]) => [t, d.stream_id, d.reason ?? d.clip_id, d.stage ?? null]);
latest("stream-a").receive({ type: "frame", frame: { seq: 2, code: "s", data: { mask: "none" } } }); await sleep(60);
r.lifted = { overlayHidden: $(el, "blackout").hidden, focus: focusIn(el), inert: $(el, "terminal").inert, stolen: el._blackoutFocusStolen };
r.posts = posts.length;
done(r);`,
    });
    assert.deepEqual(out.before, { open: true, overlayHidden: true });
    assert.deepEqual(out.atOnce, {
      open: false,
      overlayHidden: false, // shown before the withdrawal settled focus (F2)
      focus: "blackout", // the notice can take it now that it is visible
      stolen: true,
      consent: null,
      feedback: "Clip not saved: the stream blacked out. Review the clip again before saving.",
      inert: true,
    });
    // Spoken once, in one safety announcement, blackout first (F3); nothing left to repeat it.
    assert.deepEqual(out.order.filter((i) => i >= 0), out.order, "both sentences present");
    assert.ok(out.order[0] >= 0 && out.order[0] < out.order[1], `blackout before the clip notice: ${JSON.stringify(out.spoken)}`);
    assert.equal(out.spoken.reply, "");
    assert.equal(out.spoken.focus, "blackout");
    assert.deepEqual(out.events, [["clip-consent-requested", "stream-a", null, null], ["clip-save-cancelled", "stream-a", "blackout", "consent"]]);
    assert.deepEqual(out.lifted, { overlayHidden: true, focus: "terminal", inert: false, stolen: false });
    assert.equal(out.posts, 0);
  });

  it("a consent retained past a reconnect or a blackout publishes nothing, even once everything looks the same (F4)", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); await join(el, "stream-a", "Broadcast A");
const r = {};
saveBtn(el).click(); await sleep(30);
const afterReconnect = el._clipConsent; // a host that kept the object it was shown
latest("stream-a").receive(init("Broadcast A")); await sleep(30); // same stream, same snapshot
await el._performClipSave(afterReconnect);
r.reconnect = { open: $(el, "clip-dialog").open, posted: posts.length, looksSame:
  el._activeStreamId === afterReconnect.streamId && el._activeHubUrl === afterReconnect.hubUrl && el._mode === "live" && el._mask !== "blackout" };
saveBtn(el).click(); await sleep(30);
const afterPanic = el._clipConsent;
latest("stream-a").receive({ type: "frame", frame: { seq: 1, code: "p" } }); await sleep(30);
latest("stream-a").receive({ type: "frame", frame: { seq: 2, code: "s", data: { mask: "none" } } }); await sleep(30); // lifted
await el._performClipSave(afterPanic);
r.panic = { posted: posts.length, looksSame: el._activeStreamId === afterPanic.streamId && el._mask !== "blackout" };
// A fresh review is fine: it carries the current generation.
saveBtn(el).click(); await sleep(30); $(el, "clip-confirm").click(); await sleep(30);
r.fresh = posts.map((p) => p.url.split("/v1/")[1]);
done(r);`,
    });
    assert.deepEqual(out.reconnect, { open: false, posted: 0, looksSame: true });
    assert.deepEqual(out.panic, { posted: 0, looksSame: true });
    assert.deepEqual(out.fresh, ["streams/stream-a/clips"]);
  });

  it("the host taking over the clip controls closes the open dialog, says why, and does not blame the broadcaster (F5)", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); const events = watch(el); await join(el, "stream-a", "Broadcast A");
const r = {};
saveBtn(el).click(); await sleep(30);
r.before = { open: $(el, "clip-dialog").open, save: saveBtn(el).hidden, load: $(el, "load-file-btn").hidden };
el.setAttribute("external-clip-controls", ""); await sleep(30);
r.taken = { open: $(el, "clip-dialog").open, consent: el._clipConsent, save: saveBtn(el).hidden, saveTitle: saveBtn(el).title,
  load: $(el, "load-file-btn").hidden, link: $(el, "clip-link").hidden, linkTitle: $(el, "clip-link").title,
  feedback: $(el, "clip-feedback").textContent, focus: focusIn(el) };
$(el, "clip-confirm").click(); await sleep(30);
r.staleConfirm = posts.length;
saveBtn(el).click(); await sleep(30);
r.whileExternal = { open: $(el, "clip-dialog").open, consent: el._clipConsent };
el.removeAttribute("external-clip-controls"); await sleep(30);
r.released = { save: saveBtn(el).hidden, saveTitle: saveBtn(el).title, load: $(el, "load-file-btn").hidden, linkTitle: $(el, "clip-link").title };
r.events = events.map(([t, d]) => [t, d.stream_id, d.reason ?? null]);
done(r);`,
    });
    assert.deepEqual(out.before, { open: true, save: false, load: false });
    assert.equal(out.taken.open, false, "dialog withdrawn by the attribute change");
    assert.equal(out.taken.consent, null);
    // The player's own Save, Download and replay picker all go to the host.
    assert.deepEqual([out.taken.save, out.taken.load, out.taken.link], [true, true, true]);
    assert.equal(out.taken.saveTitle, "Clip controls are provided by this page");
    assert.equal(out.taken.linkTitle, "Clip controls are provided by this page");
    assert.match(out.taken.feedback, /Clip not saved: this page took over the clip controls\. Review the clip again before saving\./);
    assert.doesNotMatch(out.taken.feedback, /no longer allowed|disabled by broadcaster/);
    assert.equal(out.staleConfirm, 0, "the stale Confirm publishes nothing");
    assert.deepEqual(out.whileExternal, { open: false, consent: null }, "no dialog while the host has the controls");
    assert.deepEqual(out.released, { save: false, saveTitle: "Save a shareable clip on this hub", load: false, linkTitle: "Download recent .mcast clip" });
    assert.deepEqual(out.events, [["clip-consent-requested", "stream-a", null], ["clip-save-cancelled", "stream-a", "host-controls"]]);
  });

  it("the dialog names the storing hub and states the hub's window rule for either retention choice, then reports what was published (F6)", async () => {
    const out = await runPage({
      page: BLANK,
      head: CLIP_HUB,
      script: `${CLIP_SETUP}
const el = make(); await join(el, "stream-a", "Broadcast A");
const r = {};
saveBtn(el).click(); await sleep(30);
r.recent = { host: $(el, "clip-fact-host").textContent, window: $(el, "clip-fact-window").textContent, range: $(el, "clip-fact-range").textContent,
  origin: location.origin, hubHost: location.host };
$(el, "clip-cancel").click(); await sleep(30);
// The broadcaster allows full retention: everything the hub holds goes into the clip.
const vodInit = init("Broadcast A"); vodInit.init.meta.retention = { allow_clips: true, allow_vod: true };
latest("stream-a").receive(vodInit); await sleep(30);
saveBtn(el).click(); await sleep(30);
r.full = { host: $(el, "clip-fact-host").textContent, window: $(el, "clip-fact-window").textContent, range: $(el, "clip-fact-range").textContent };
$(el, "clip-confirm").click(); await sleep(30);
posts[0].answer({ clip_id: "abc123", clip_url: "/clip/abc123", trimmed: false, record: { duration_ms: 4323000, frame_count: 900 } }); await sleep(80);
r.saved = { feedback: $(el, "clip-feedback").textContent, link: $(el, "clip-feedback").querySelector("a")?.textContent, clipboard, hidden: $(el, "clip-feedback").hidden };
done(r);`,
    });
    const removal = " — the hub operator stores the clip and handles removal; contact them to delete it.";
    // The hub is named by host: the viewer origin and the hub can differ (protocol independence).
    assert.equal(out.recent.host, `${out.recent.hubHost}${removal}`);
    assert.equal(out.recent.window, clipWindowRule(false));
    assert.match(out.recent.range, /Only the live edge is available/, "a just-joined viewer has no buffer, and the dialog does not pretend otherwise");
    assert.equal(out.full.host, out.recent.host);
    assert.equal(out.full.window, clipWindowRule(true));
    // Over an hour of output was published, far beyond anything this player showed: said so.
    assert.deepEqual(out.saved, {
      feedback: "Clip saved (1:12:03 published) — link copied! Open",
      link: "Open",
      clipboard: [`${out.recent.origin}/clip/abc123`],
      hidden: false,
    });
  });
});
