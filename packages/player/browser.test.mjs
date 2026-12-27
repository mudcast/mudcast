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
async function runPage({ path = "/", page, head = "", script }) {
  const report = `<script>window.done=(o)=>{const p=document.createElement("pre");p.id="result";p.textContent=btoa(JSON.stringify(o));document.body.append(p)};
window.sleep=(ms)=>new Promise(r=>setTimeout(r,ms));
addEventListener("error",e=>done({error:String(e.message)}));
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
          `--user-data-dir=${profile}`, "--virtual-time-budget=10000", "--dump-dom", url,
        ],
        { timeout: 40000, maxBuffer: 8 * 1024 * 1024 },
        (err, stdout, stderr) =>
          err ? reject(new Error(`${err.message}\n${String(stderr).slice(-2000)}`)) : resolve(stdout)
      );
    });
    const match = dom.match(/<pre id="result">([^<]+)<\/pre>/);
    assert.ok(match, "page reported no result");
    const out = JSON.parse(Buffer.from(match[1], "base64").toString());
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
