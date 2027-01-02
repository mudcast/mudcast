// The staged site in a real browser: one shell, theme and keyboard contract across
// Watch, replay, Clips, the clip page, MUDs, Dev Kit, pairing and docs. Synthetic
// data only; everything is served from disk or stubbed on loopback.
// Build first: both app builds, then `node scripts/stage-site.mjs --dist dist`.
// MUDCAST_SHOTS=<dir> also writes a screenshot of every surface. For those alone:
// node --test-name-pattern="captures every" apps/web/tests/site.browser.test.mjs <dir>
import { after, before, describe, it } from "node:test";
import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { extname, join, normalize, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { clipPage } from "../../../tests/at/clip-page.mjs";
import { BRAND_SVG } from "../../shared/chrome.mjs";
import { chrome, launch, sleep } from "./cdp.mjs";

const root = fileURLToPath(new URL("../../../", import.meta.url));
const dist = resolve(root, process.env.MUDCAST_DIST || "dist");
const skip = !chrome ? "no Chrome/Chromium"
  : typeof WebSocket === "undefined" ? "needs Node 22"
  : !existsSync(join(dist, "web/docs/index.html")) && "site not staged";
const TYPES = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2" };

const STREAM = { stream_id: "synth-1", title: "Synthetic", mud: "synthetic.example", mud_name: "Synth MUD", character: "Tester", state: "live" };
const STREAM2 = { ...STREAM, stream_id: "synth-2", title: "Synthetic Two", mud: "synthetic2.example", mud_name: "Synth Two", character: "Other" };
// An unlisted broadcast: never in /v1/streams, reachable only through its link, and honest about it by id.
const HIDDEN = { ...STREAM, stream_id: "hidden-1", title: "Hidden Practice", visibility: "unlisted", retention: { allow_clips: true } };
// Streams whose first publication lands after the watch link is opened: the
// stub hub serves them (in the list, and by id) only once "published".
const LATE = { ...STREAM, stream_id: "late-1", title: "Late Synthetic", mud_name: "Synth Late", character: "Late Tester" };
const LATE_HIDDEN = { ...STREAM, stream_id: "late-hidden-1", title: "Late Hidden Practice", visibility: "unlisted", retention: { allow_clips: true } };
const LATE_DELAY_MS = 2_500;
const lateFirstRequestAt = new Map();
const lateListRequests = [];
const logoutRequests = [];
// A synthetic signed-in identity carrying every provider profile field the UI
// must ignore: an external avatar URL, a provider display name, the provider
// id and subject, and an email. Only the public handle may be shown, and the
// avatar URL must never be requested.
const SYNTH_USER = {
  handle: "synthetic-tester",
  display_name: "Synthetic Real Name",
  avatar_url: "https://avatar.invalid/synthetic-avatar.png",
  provider: "github",
  subject: "synthetic-subject-123",
  email: "synthetic-real@example.invalid",
};
const lateMode = (cookie) => (cookie.includes("latepub=1") ? "public" : cookie.includes("lateunlisted=1") ? "unlisted" : null);
const latePublished = (mode) => {
  const first = lateFirstRequestAt.get(mode);
  return first !== undefined && Date.now() - first > LATE_DELAY_MS;
};
// What the hub's clip window holds for synth-1 when the viewer reviews it: one minute.
const CLIP_WINDOW = [
  { version: 3, format: "mcast", protocol: "0.2", title: "Synthetic", started_at: "2026-01-01T12:00:00Z" },
  [0, "o", "first\n"],
  [30000, "o", "second\n"],
  [30000, "o", "third\n"],
].map((l) => JSON.stringify(l)).join("\n");
const CLIP = { clip_id: "clip1", title: "Synthetic clip", mud_name: "Synth MUD", duration_ms: 1000, frame_count: 1 };
const MUD = { slug: "synth", name: "Synth MUD", domain: "synth.example", verified: true };
const SCENE = ["\x1b[1;36mMarket Square\x1b[0m\r\n", "Stalls crowd the cobbles.\r\n", "\r\n", "\x1b[33mYou hit the straw target hard.\x1b[0m\r\n", "\r\n",
  "\x1b[32m98\x1b[0mH \x1b[33m50\x1b[0mM \x1b[31m10\x1b[0mV > \r\n"];
const GMCP = {
  "Char.Status": { level: 10, class: "thief" },
  "Char.Vitals": { hp: 98, maxhp: 122, mana: 50, maxmana: 100, mv: 10, maxmv: 110 },
  "Room.Info": { name: "Market Square", exits: { n: 1 } },
};
const MCAST = [{ mcast: "0.2", title: "Synthetic clip", mud_name: "Synth MUD", character: "Tester" },
  ...SCENE.map((data, i) => ({ dt_ms: 0, seq: i + 1, code: "o", data })),
  ...Object.entries(GMCP).map(([pkg, data], i) => ({ dt_ms: 0, seq: SCENE.length + i + 1, code: "g", data: { pkg, data } })),
].map((l) => JSON.stringify(l)).join("\n");
const INIT = { type: "init", init: { meta: { title: "Synthetic", mud_name: "Synth MUD", character: "Tester" }, state: "live", mask: "none",
  effective_delay_sec: 30, scrollback: SCENE, gmcp_latest: GMCP } };

let server, browser, base;
before(async () => {
  if (skip) return;
  server = createServer(async (req, res) => {
    const { pathname } = new URL(req.url, "http://localhost");
    const json = (o) => { res.setHeader("content-type", "application/json"); res.end(JSON.stringify(o)); };
    try {
      // The synthetic signed-in identity, offered only behind its harness cookie.
      if (pathname === "/auth/me" && (req.headers.cookie ?? "").includes("synthauth=1")) {
        return json({ authenticated: true, providers: ["github"], dev_fallback: false, user: SYNTH_USER });
      }
      if (pathname === "/auth/logout") {
        logoutRequests.push({ method: req.method, at: Date.now() });
        req.resume();
        return json({ ok: true });
      }
      // The cookie asks for a hub with nobody live, for the standby screen, or a second channel.
      if (pathname === "/v1/streams") {
        const cookie = req.headers.cookie ?? "";
        const mode = lateMode(cookie);
        if (mode) {
          if (!lateFirstRequestAt.has(mode)) lateFirstRequestAt.set(mode, Date.now());
          lateListRequests.push({ mode, at: Date.now() });
          return json(mode === "public" && latePublished(mode) ? [LATE] : []);
        }
        return json(cookie.includes("empty=1") ? [] : cookie.includes("two=1") ? [STREAM, STREAM2] : [STREAM]);
      }
      // Before first publication a stream is not a consumer fact yet: no list
      // entry above, and the by-id summary is a 404, exactly like the real hub.
      if (pathname === "/v1/streams/late-1" || pathname === "/v1/streams/late-hidden-1") {
        const mode = pathname === "/v1/streams/late-1" ? "public" : "unlisted";
        if (!latePublished(mode)) { res.statusCode = 404; return json({ error: "stream_not_found" }); }
        return json(mode === "public" ? LATE : LATE_HIDDEN);
      }
      // The by-id summary a share link resolves to (an unlisted stream is never in the list above).
      if (pathname === "/v1/streams/hidden-1") return json(HIDDEN);
      if (pathname === "/v1/streams/synth-1" || pathname === "/v1/streams/synth-2") return json(STREAM);
      // The hub's clip window for the review, and the save itself. With "hang=1"
      // the hub never answers, as a slow one would not.
      if (pathname === "/v1/streams/synth-1/clip.mcast" || pathname === "/v1/streams/hidden-1/clip.mcast") {
        res.setHeader("content-type", "application/x-ndjson");
        return res.end(CLIP_WINDOW);
      }
      if (req.method === "POST" && pathname === "/v1/streams/synth-1/clips") {
        req.resume();
        if ((req.headers.cookie ?? "").includes("hang=1")) return;
        res.statusCode = 201;
        return json({ clip_id: "clip9", clip_url: "/clip/clip9", trimmed: true, visibility: "public", record: { clip_id: "clip9", duration_ms: 60000, frame_count: 3 } });
      }
      // A clip cut from the unlisted stream inherits its visibility.
      if (req.method === "POST" && pathname === "/v1/streams/hidden-1/clips") {
        req.resume();
        res.statusCode = 201;
        return json({ clip_id: "clip7", clip_url: "/clip/clip7", trimmed: false, visibility: "unlisted", record: { clip_id: "clip7", duration_ms: 60000, frame_count: 3, unlisted: true } });
      }
      if (pathname === "/v1/clips") return json([CLIP]);
      if (pathname === "/v1/muds") return json([MUD]);
      if (pathname.startsWith("/v1/clips/")) return res.end(MCAST);
      res.setHeader("content-type", "text/html");
      if (pathname === "/clip/clip1") return res.end(await clipPage());
      if (/^\/demo\/?$/.test(pathname)) return res.end(await readFile(join(dist, "web/index.html")));
      if (pathname === "/pair") return res.end(await readFile(join(dist, "web/pair.html")));
      // The legacy standalone watch page, served from source beside the staged packages.
      if (pathname === "/legacy-watch") return res.end(await readFile(join(root, "web/index.html")));
      const dir = pathname.startsWith("/packages/") ? dist : join(dist, "web");
      const file = normalize(join(dir, pathname.endsWith("/") ? `${pathname}index.html` : pathname));
      if (!file.startsWith(join(dir, sep))) throw new Error("outside");
      const body = await readFile(file);
      res.setHeader("content-type", TYPES[extname(file)] ?? "application/octet-stream");
      res.end(body);
    } catch {
      res.statusCode = 404;
      res.end();
    }
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  base = `http://127.0.0.1:${server.address().port}`;
  browser = await launch();
});
after(async () => {
  await browser?.close();
  server?.close();
});

const open = (path, { theme, scheme, contrast, reduced, empty, two, hang, latePub, lateUnlisted, synthauth, ...rest } = {}) => browser.open(base + path, {
  ...rest,
  media: { "prefers-color-scheme": scheme ?? "dark", ...(contrast && { "prefers-contrast": contrast }),
    ...(reduced && { "prefers-reduced-motion": "reduce" }) },
  init: `if (location.protocol === "http:") {
    ${theme ? `if (!localStorage.getItem("mudcast-theme")) localStorage.setItem("mudcast-theme", ${JSON.stringify(theme)});` : ""}
    ${empty ? `document.cookie = "empty=1";` : ""}
    ${two ? `document.cookie = "two=1";` : ""}
    ${hang ? `document.cookie = "hang=1";` : ""}
    ${latePub ? `document.cookie = "latepub=1";` : ""}
    ${lateUnlisted ? `document.cookie = "lateunlisted=1";` : ""}
    ${synthauth ? `document.cookie = "synthauth=1";` : ""}
  }
  window.WebSocket = class extends EventTarget {
    constructor() { super(); setTimeout(() => { this.dispatchEvent(new Event("open"));
      this.dispatchEvent(new MessageEvent("message", { data: ${JSON.stringify(JSON.stringify(INIT))} })); }, 20); }
    send() {} close() {}
  };`,
});

const SURFACES = {
  standby: ["/", { empty: true }],
  watch: ["/?stream=synth-1"],
  replay: ["/?sample=1"],
  demo: ["/demo"],
  clips: ["/?view=clips"],
  muds: ["/?view=muds"],
  devkit: ["/?view=devkit"],
  "clip-page": ["/clip/clip1"],
  pair: ["/pair"],
  docs: ["/docs/"],
  "docs-guide": ["/docs/guides/go-live/"],
};
// Visits every surface, a few pages at a time.
const each = async (fn) => {
  const queue = Object.entries(SURFACES);
  await Promise.all(Array.from({ length: 5 }, async () => {
    for (let next; (next = queue.shift());) await fn(next[0], ...next[1]);
  }));
};
const active = `(() => { const a = document.activeElement; return a.id || (a === document.body ? "body" : a.textContent.trim().replace(/\\s+/g, " ")); })()`;
const button = (text) => `[...document.querySelectorAll("button")].find((b) => b.checkVisibility() && ${text}.test((b.getAttribute("aria-label") || b.textContent).trim()))`;

describe("one shell on every surface", { skip }, () => {
  const paths = [...BRAND_SVG.matchAll(/ d="([^"]+)"/g)].map((m) => m[1]);
  for (const theme of ["dark", "light", "high-contrast"]) {
    it(`${theme}: same wordmark, header colors and page theme`, async () => {
      const seen = {};
      await each(async (name, path, options) => {
        const page = await open(path, { ...options, theme, scheme: theme === "light" ? "dark" : "light" });
        seen[name] = await page.evaluate(`(() => {
          const svg = [...document.querySelectorAll("header svg")].find((s) => s.checkVisibility() && s.querySelectorAll("path").length === 3 && s.innerHTML.includes("M54.4 19.0"));
          if (!svg) return null;
          const fill = [...svg.querySelectorAll("path")].map((p) => getComputedStyle(p).fill);
          let n = svg, bg = "rgba(0, 0, 0, 0)";
          while (n && bg === "rgba(0, 0, 0, 0)") { bg = getComputedStyle(n).backgroundColor; n = n.parentElement; }
          return { d: [...svg.querySelectorAll("path")].map((p) => p.getAttribute("d")), fill, bg, width: Math.round(svg.getBoundingClientRect().width) };
        })()`);
        await page.close();
      });
      for (const [name, got] of Object.entries(seen)) {
        assert.ok(got, `${name}: no wordmark`);
        assert.deepEqual(got.d, paths, `${name}: wordmark outline`);
        assert.deepEqual({ fill: got.fill, bg: got.bg }, { fill: seen.watch.fill, bg: seen.watch.bg }, `${name} differs from watch`);
        assert.ok(Math.abs(got.width - seen.watch.width) <= 2, `${name}: wordmark is ${got.width}px wide, watch ${seen.watch.width}px`);
      }
    });
  }

  for (const width of [320, 390, 768, 1280]) {
    it(`${width}px: no sideways scrolling`, async () => {
      const wide = [];
      await each(async (name, path, options) => {
        const page = await open(path, { ...options, width, height: 740 });
        const over = await page.evaluate(`(() => { const over = document.documentElement.scrollWidth - ${width};
          if (over <= 0) return null;
          return over + "px: " + [...document.querySelectorAll("body *")].filter((n) => n.checkVisibility() && n.getBoundingClientRect().right > ${width} + 1)
            .slice(0, 4).map((n) => n.tagName + "." + n.className).join(", "); })()`);
        if (over) wide.push(`${name} ${over}`);
        await page.close();
      });
      assert.deepEqual(wide, []);
    });
  }

  it("the first Tab reaches a visible skip link", async () => {
    const got = {};
    await each(async (name, path, options) => {
      const page = await open(path, options);
      await page.press("Tab");
      got[name] = await page.evaluate(`(() => { const a = document.activeElement, r = a.getBoundingClientRect();
        return /^skip to/i.test(a.textContent.trim()) && r.top >= 0 && r.height > 0 && a.checkVisibility({ opacityProperty: true }); })()`);
      await page.close();
    });
    assert.deepEqual(got, Object.fromEntries(Object.keys(SURFACES).map((n) => [n, true])));
  });

  it("the character HUD toggles by keyboard on live, replay and clip pages", async () => {
    await Promise.all(["watch", "replay", "clip-page"].map(async (name) => {
      for (const width of [390, 1280]) {
        const page = await open(SURFACES[name][0], { width });
        const q = (n) => `document.querySelector("mudcast-player").shadowRoot.querySelector('[data-el="${n}"]')`;
        const shown = `[${q("character-section")}.checkVisibility(), ${q("vitals-section")}.checkVisibility(), ${q("hud-btn")}.getAttribute("aria-pressed")]`;
        assert.deepEqual(await page.evaluate(shown), [true, true, "true"], `${name} ${width}`);
        await page.evaluate(`${q("hud-btn")}.focus()`);
        await page.press("Enter");
        assert.deepEqual(await page.evaluate(shown), [false, false, "false"], `${name} ${width} off`);
        await page.close();
      }
    }));
  });
});

describe("focus follows the view", { skip }, () => {
  const cases = [
    ["Play Clip", "/?view=clips", "/Play Clip/", "terminal-stage"],
    ["watching a MUD", "/?view=muds", "/streams (for|from) Synth/", "terminal-stage"],
    ["All clips", "/?stream=synth-1", "/All clips/", "clips-heading"],
  ];
  for (const [name, path, text, want] of cases) {
    it(`${name} does not drop focus`, async () => {
      const page = await open(path);
      await page.evaluate(`${button(text)}.focus()`);
      await page.press("Enter");
      await sleep(600);
      assert.equal(await page.evaluate(active), want);
      await page.close();
    });
  }

  it("leaves focus on a header nav button that stays on screen", async () => {
    const page = await open("/?stream=synth-1");
    await page.evaluate(`document.querySelector('button[data-view="clips"]').focus()`);
    await page.press("Enter");
    await sleep(400);
    assert.match(await page.evaluate(active), /^Clips/);
    await page.close();
  });
});

// The script and the player are covered in demo.browser.test.mjs; this is the page around them.
describe("the synthetic demo page", { skip }, () => {
  const term = `document.querySelector("mudcast-player").shadowRoot.querySelector('[data-el="terminal"]').textContent`;
  const action = `document.querySelector(".demo-actions button")`;

  it("is one press away from an empty Watch page", async () => {
    const page = await open("/", { empty: true });
    await page.evaluate(`document.querySelector('a[href="/demo"]').focus()`);
    await page.press("Enter");
    await sleep(1200);
    assert.equal(await page.evaluate("location.pathname"), "/demo");
    assert.equal(await page.evaluate("document.title"), "Synthetic demo — MUDcast");
    await page.close();
  });

  it("starts by itself, says what it is, and asks the hub for nothing but the page and player", async () => {
    const page = await open("/demo", { network: true, settle: 2500 });
    assert.equal(await page.evaluate(`document.querySelector("h1").textContent`), "Synthetic demo");
    assert.match(await page.evaluate(`document.querySelector(".demo-label").textContent`), /No real player, game or live stream\..*\/demo.*Open source/s);
    assert.match(await page.evaluate(term), /The Old Bridge/);
    assert.deepEqual(page.requests.filter((u) => !/^data:|\/demo$|\/assets\/|\/packages\//.test(u)), []);
    await page.close();
  });

  // Both demo addresses, campaign parameters included: a shared link that
  // gains tracking parameters must still open the demo, never Watch.
  for (const path of ["/demo?utm_source=discord", "/?demo=1&utm_source=discord", "/?fbclid=1&demo=1&utm_source=x"]) {
    it(`${path} opens the synthetic demo, not Watch`, async () => {
      const page = await open(path, { network: true, settle: 2500 });
      assert.equal(await page.evaluate(`document.querySelector("h1").textContent`), "Synthetic demo");
      assert.match(await page.evaluate(term), /The Old Bridge/);
      assert.doesNotMatch(await page.evaluate(term), /Market Square/);
      assert.equal(await page.evaluate(`document.querySelector("mudcast-player").shadowRoot.querySelector('[data-el="status-text"]').textContent`), "Demo");
      assert.equal(page.requests.some((u) => /\/v1\//.test(u)), false);
      await page.close();
    });
  }

  it("restarts from the keyboard and keeps focus on the button", async () => {
    const page = await open("/demo", { settle: 2500 });
    await page.evaluate(`${action}.focus()`);
    await page.press("Enter");
    assert.doesNotMatch(await page.evaluate(term), /The Old Bridge/);
    assert.equal(await page.evaluate(active), "Restart demo");
    await page.close();
  });

  it("waits to be started when the system asks for reduced motion", async () => {
    const page = await open("/demo", { settle: 2500, reduced: true });
    assert.match(await page.evaluate(term), /The Lantern Gate/);
    assert.doesNotMatch(await page.evaluate(term), /The Old Bridge/);
    assert.equal(await page.evaluate(`${action}.textContent.trim()`), "Start demo");
    await page.click(action);
    await sleep(1200);
    assert.match(await page.evaluate(term), /The Old Bridge/);
    await page.close();
  });

  it("answers the skip link, pause and catch up from the keyboard", async () => {
    const page = await open("/demo", { settle: 2500 });
    const player = `document.querySelector("mudcast-player")`;
    const el = (name) => `${player}.shadowRoot.querySelector('[data-el="${name}"]')`;
    await page.press("Tab");
    await page.press("Enter");
    assert.equal(await page.evaluate(`${player}.shadowRoot.activeElement?.dataset.el`), "terminal");
    await page.press("p", { alt: true });
    assert.equal(await page.evaluate(`${el("pause-btn")}.getAttribute("aria-pressed")`), "true");
    await page.press("c", { alt: true });
    assert.equal(await page.evaluate(`${el("pause-btn")}.getAttribute("aria-pressed")`), "false");
    assert.equal(await page.evaluate(`${el("status-text")}.textContent`), "Demo");
    await page.close();
  });

  for (const width of [390, 1280]) {
    it(`${width}px: leaving by keyboard for Watch shows the real broadcast as live, not as the demo`, async () => {
      const page = await open("/demo", { width, settle: 2500 });
      // Narrow headers keep the navigation behind the Menu button.
      if (width <= 1180) {
        await page.evaluate(`document.querySelector(".nav-menu-toggle").focus()`);
        await page.press("Enter");
      }
      await page.evaluate(`document.querySelector('button[data-view="live"]').focus()`);
      await page.press("Enter");
      await sleep(1500);
      const part = (name) => `document.querySelector("mudcast-player").shadowRoot.querySelector('[data-el="${name}"]')`;
      assert.equal(await page.evaluate("location.pathname"), "/");
      assert.equal(await page.evaluate("document.title"), "Watch: Synthetic — MUDcast");
      assert.equal(await page.evaluate(`${part("status-text")}.textContent`), "Live");
      assert.equal(await page.evaluate(`${part("dvr-live-label")}.textContent`), "LIVE");
      assert.equal(await page.evaluate(`${part("terminal")}.getAttribute("aria-label")`), "Live MUD terminal output");
      assert.equal(await page.evaluate(`${part("viewers")}.hidden`), false);
      assert.match(await page.evaluate(`${part("terminal")}.textContent`), /Market Square/);
      assert.doesNotMatch(await page.evaluate(`${part("terminal")}.textContent`), /Lantern Gate|Old Bridge/);
      await page.close();
    });
  }

  it("keeps the label, player and restart button on the first desktop screen", async () => {
    const page = await open("/demo", { width: 1280, height: 720 });
    assert.ok((await page.evaluate(`${action}.getBoundingClientRect().bottom`)) <= 720);
    await page.close();
  });

  it("gives a phone's first screen to the transcript, with the vitals under it and no live badge", async () => {
    const part = (name) => `document.querySelector("mudcast-player").shadowRoot.querySelector('[part="${name}"]').getBoundingClientRect()`;
    for (const [width, height] of [[390, 844], [390, 664], [360, 740]]) {
      const page = await open("/demo", { width, height, settle: 1500 });
      const at = `${width}x${height}`;
      assert.ok((await page.evaluate(`${part("vitals")}.bottom`)) <= height, `${at}: vitals below the fold`);
      if (height === 844) assert.ok((await page.evaluate(`${part("terminal")}.height`)) >= 400, `${at}: transcript is cramped`);
      assert.equal(await page.evaluate(`document.querySelector("mudcast-player").shadowRoot.querySelector('[data-el="status-text"]').textContent`), "Demo");
      await page.close();
    }
  });
});

describe("Watch clip review", { skip }, () => {
  const waitFor = async (page, expression) => {
    for (let i = 0; i < 60 && !(await page.evaluate(expression)); i++) await sleep(50);
    return page.evaluate(expression);
  };
  const facts = `(() => {
    const tidy = (n) => (n?.textContent ?? "").replace(/\\s+/g, " ").trim();
    const dd = Object.fromEntries([...document.querySelectorAll("#clip-review .clip-range > div")]
      .map((d) => [tidy(d.querySelector("dt")), tidy(d.querySelector("dd"))]));
    const times = Object.fromEntries([...document.querySelectorAll("#clip-review .clip-range > div")].filter((d) => d.querySelector("time"))
      .map((d) => [tidy(d.querySelector("dt")), d.querySelector("time").getAttribute("datetime")]));
    return { dd, times,
      heading: [...document.querySelectorAll("#clip-review .review-heading p")].map(tidy),
      terms: tidy(document.querySelector("#clip-review .privacy-terms")) };
  })()`;
  const feedback = `(() => { const f = document.querySelector(".clip-feedback");
    const own = f ? [...f.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent).join("") : "";
    return { text: own.replace(/\\s+/g, " ").trim(), href: f?.querySelector("a")?.getAttribute("href") ?? null,
      linkText: f?.querySelector("a")?.textContent ?? null,
      role: f?.getAttribute("role") ?? null, error: f?.classList.contains("is-error") ?? null,
      reviewOpen: !!document.querySelector("#clip-review") }; })()`;

  it("reviews the hub's clip window as read just now, then says what the hub actually published", async () => {
    const page = await open("/?stream=synth-1");
    await page.click(button(/Review clip/));
    await waitFor(page, `!!document.querySelector("#clip-review .privacy-terms")`);
    const reviewed = await page.evaluate(facts);
    const readAt = Date.parse(reviewed.times["Read at"]);
    assert.equal(reviewed.dd["Broadcast time range"], "0:00–1:00", "the range is the hub's window, from the hub's own clip");
    assert.equal(reviewed.times.Started, "2026-01-01T12:00:00.000Z");
    assert.equal(reviewed.times.Ends, "2026-01-01T12:01:00.000Z");
    assert.ok(Number.isFinite(readAt) && Math.abs(Date.now() - readAt) < 60_000, "when the window was read is shown");
    assert.match(reviewed.heading.join(" "), /Only output already published to viewers is included/);
    assert.match(reviewed.heading.join(" "), /moves forward with the live stream and may be longer than the range reviewed here/);
    assert.match(reviewed.terms, /^Public on this hub\./);
    assert.match(reviewed.terms, /anyone can view and download/);
    assert.match(reviewed.terms, /contact the hub operator for removal/);

    await page.click(button(/^Save Clip$/));
    const saved = await waitFor(page, feedback);
    await page.close();
    // The duration is the hub's record, not the reviewed range, and the link is to the public clip.
    assert.match(saved.text, /^Public clip saved \(1:00 published\)( — share link copied)?\.$/);
    assert.equal(saved.href, `${base}/clip/clip9`);
    assert.equal(saved.linkText, "Open public clip");
    assert.equal(saved.role, "status");
    assert.equal(saved.reviewOpen, true);
  });

  it("a save the hub has not answered when the viewer switches channels is reported as unknown, and stays visible", async () => {
    const page = await open("/?stream=synth-1", { two: true, hang: true });
    await page.click(button(/Review clip/));
    await waitFor(page, `!!document.querySelector("#clip-review .privacy-terms")`);
    await page.click(button(/^Save Clip$/));
    await waitFor(page, `${button(/^Saving…/)} !== undefined`);
    // The viewer moves to the other channel while the hub still has not answered.
    await page.click(`[...document.querySelectorAll("#live-channels button.channel-row")].find((b) => !b.getAttribute("aria-current"))`);
    const out = await waitFor(page, feedback);
    await page.close();
    assert.equal(out.text, "Clip save interrupted: you switched streams before the hub answered. Check Recent Clips to see whether it was saved.");
    assert.equal(out.href, null, "no link is invented for a clip that may not exist");
    assert.equal(out.linkText, null);
    assert.equal(out.role, "status");
    assert.equal(out.error, true);
    assert.equal(out.reviewOpen, false, "the panel closed on the switch; the outcome is still on screen");
  });
});

describe("unlisted broadcast by link", { skip }, () => {
  const waitFor = async (page, expression) => {
    for (let i = 0; i < 100 && !(await page.evaluate(expression)); i++) await sleep(50);
    return page.evaluate(expression);
  };
  const pill = `[...document.querySelectorAll(".meta-row .pill")].find((p) => p.textContent.trim() === "Unlisted")`;
  const channels = `[...document.querySelectorAll("#live-channels button.channel-row")].map((b) => b.getAttribute("aria-label") || b.textContent.trim().replace(/\\s+/g, " "))`;

  it("plays from its link, says it is unlisted, stays off the channel list, and never calls its clip public", async () => {
    const page = await open("/?stream=hidden-1");
    try {
      // The live list (synth-1) is unchanged; the unlisted stream is not added to it.
      assert.ok(await waitFor(page, `${channels}.some((t) => /Synth/.test(t))`), "listed channels still render");
      assert.deepEqual(await page.evaluate(`${channels}.filter((t) => /Hidden/.test(t))`), [], "the unlisted stream is not in the live channels");
      // Its own summary arrived by id, so the stage names it and says it is unlisted.
      assert.ok(await waitFor(page, `!!(${pill})`), "the Unlisted pill is shown");
      assert.equal(await page.evaluate(`document.title`), "Watch: Hidden Practice — MUDcast");
      assert.equal(await page.evaluate(`(${pill})?.title`), "Only people with this link can watch. It is not listed on Watch or the stream list.");
      assert.equal(await page.evaluate(`(${pill})?.textContent.trim()`), "Unlisted");
      assert.equal(await page.evaluate(`[...document.querySelectorAll(".meta-row .pill")].map((p) => p.textContent.trim()).join("|")`), "Unlisted");

      // The clip review promises no listing, and the saved clip is not called public.
      await page.click(button(/Review clip/));
      await waitFor(page, `!!document.querySelector("#clip-review .privacy-terms")`);
      const terms = await page.evaluate(`document.querySelector("#clip-review .privacy-terms").textContent.replace(/\\s+/g, " ").trim()`);
      assert.match(terms, /^Unlisted, like the stream\. Saving creates a share link that anyone with it can view and download; it is not listed in Recent Clips\./);
      assert.match(terms, /contact the hub operator for removal/);
      await page.click(button(/^Save Clip$/));
      const feedback = `(() => { const f = document.querySelector(".clip-feedback"); const own = f ? [...f.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent).join("") : "";
        return { text: own.replace(/\\s+/g, " ").trim(), linkText: f?.querySelector("a")?.textContent ?? null, href: f?.querySelector("a")?.getAttribute("href") ?? null }; })()`;
      const saved = await waitFor(page, feedback);
      assert.match(saved.text, /^Unlisted clip saved \(1:00 published\)( — share link copied)?\.$/);
      assert.equal(saved.linkText, "Open clip", "no 'public clip' promise for an unlisted clip");
      assert.equal(saved.href, `${base}/clip/clip7`);
      // Recent clips (the public list) does not gain the unlisted clip.
      assert.equal(await page.evaluate(`[...document.querySelectorAll("main")].flatMap((m) => [...m.querySelectorAll("[data-focus-key^='clip:']")]).filter((n) => n.dataset.focusKey.startsWith("clip:clip7")).length`), 0);
    } finally {
      await page.close();
    }
  });

  it("a listed stream watched by link reads public, with the public clip terms", async () => {
    const page = await open("/?stream=synth-1");
    try {
      await waitFor(page, `!!document.querySelector("#live-channels button.channel-row")`);
      await sleep(300);
      assert.equal(await page.evaluate(`!!(${pill})`), false, "no Unlisted pill on a listed stream");
      await page.click(button(/Review clip/));
      await waitFor(page, `!!document.querySelector("#clip-review .privacy-terms")`);
      const terms = await page.evaluate(`document.querySelector("#clip-review .privacy-terms").textContent.replace(/\\s+/g, " ").trim()`);
      assert.match(terms, /^Public on this hub\./);
    } finally {
      await page.close();
    }
  });
});

describe("a watch link opened before first publication", { skip }, () => {
  const waitFor = async (page, expression, tries = 240) => {
    for (let i = 0; i < tries && !(await page.evaluate(expression)); i++) await sleep(50);
    return page.evaluate(expression);
  };
  const count = `document.querySelector(".count-badge [aria-hidden='true']")?.textContent.trim()`;
  const rows = `[...document.querySelectorAll("#live-channels .channel-row")]`;
  const refreshed = `[...document.querySelectorAll(".directory-status .status-copy")].some((n) => /Last refreshed/.test(n.textContent))`;
  const listRequests = (mode) => lateListRequests.filter((r) => r.mode === mode);
  const pill = `[...document.querySelectorAll(".meta-row .pill")].find((p) => p.textContent.trim() === "Unlisted")`;

  it("corrects the channel count and title from the public list soon after publication, with no optimistic counting", async () => {
    const page = await open("/?stream=late-1", { latePub: true });
    try {
      // The first directory answer is in, but nothing has published yet:
      // the count stays at the listed truth and no title is invented.
      assert.ok(await waitFor(page, refreshed), "the first directory poll answered");
      assert.equal(await page.evaluate(count), "0", "no optimistic counting before publication");
      assert.equal(await page.evaluate("document.title"), "MUDcast — Live ANSI Streaming for MUDs");
      assert.equal(await page.evaluate(`${rows}.length`), 0);

      const publishedAt = lateFirstRequestAt.get("public") + LATE_DELAY_MS;
      assert.ok(
        await waitFor(page, `document.title === "Watch: Late Synthetic — MUDcast"`),
        "the title corrects without waiting for the 30s directory poll"
      );
      const correctedAt = Date.now();
      assert.ok(correctedAt - publishedAt < 10_000, `corrected ${correctedAt - publishedAt}ms after publication`);
      assert.equal(await page.evaluate(count), "1", "the count is the actual public listing");
      assert.equal(await page.evaluate(`${rows}.filter((b) => b.getAttribute("aria-current") === "true").length`), 1);
      // The current row leads with the MUD name (its title is the document title).
      assert.match(await page.evaluate(`${rows}[0].textContent`), /Synth Late/);

      // The sooner rechecks are bounded, and stop once the stream is listed.
      const seen = listRequests("public").length;
      assert.ok(seen <= 6, `${seen} directory polls to correction`);
      await sleep(5_000);
      assert.deepEqual(listRequests("public").filter((r) => r.at > correctedAt), [], "no rapid rechecks continue after listing");
    } finally {
      await page.close();
    }
  });

  it("an unlisted stream publishing after its link opened gets its title by id, and is still never counted or listed", async () => {
    const page = await open("/?stream=late-hidden-1", { lateUnlisted: true });
    try {
      assert.ok(await waitFor(page, refreshed), "the first directory poll answered");
      assert.equal(await page.evaluate(count), "0");
      assert.equal(await page.evaluate("document.title"), "MUDcast — Live ANSI Streaming for MUDs");
      assert.equal(await page.evaluate(`${rows}.length`), 0);

      const publishedAt = lateFirstRequestAt.get("unlisted") + LATE_DELAY_MS;
      assert.ok(
        await waitFor(page, `document.title === "Watch: Late Hidden Practice — MUDcast"`),
        "the title corrects without waiting for the 30s directory poll"
      );
      const correctedAt = Date.now();
      assert.ok(correctedAt - publishedAt < 10_000, `corrected ${correctedAt - publishedAt}ms after publication`);
      // Publication does not promote it: the listing and count stay public-only.
      assert.equal(await page.evaluate(count), "0", "an unlisted stream never enters the channel count");
      assert.equal(await page.evaluate(`${rows}.length`), 0, "an unlisted stream never enters the channel list");
      assert.ok(await page.evaluate(`!!(${pill})`), "the stage still says it is unlisted");

      const seen = listRequests("unlisted").length;
      assert.ok(seen <= 6, `${seen} directory polls to correction`);
      await sleep(5_000);
      assert.deepEqual(listRequests("unlisted").filter((r) => r.at > correctedAt), [], "no rapid rechecks continue after the by-id summary arrives");
    } finally {
      await page.close();
    }
  });
});

describe("just visiting (privacy notice: hosted pages)", { skip }, () => {
  // The notice's "Just visiting" paragraph: files load only from the site
  // itself, a visitor receives no cookie, and only the documented settings
  // are stored. Checked against the staged build, so a later font, beacon or
  // tag cannot slip in unnoticed.
  const DOCUMENTED_STORAGE = new Set([
    "mudcast-theme", "starlight-theme", "sl-sidebar-state",
    "mudcast.speechMode", "mudcast.fontSize", "mudcast.lineSpacing",
  ]);
  // Cookies the harness itself sets to steer the synthetic hub (see open()).
  const HARNESS_COOKIES = new Set(["empty", "two", "hang", "latepub", "lateunlisted", "synthauth"]);
  it("every surface loads only same-host resources, sets no cookie and stores only documented settings", async () => {
    const got = {};
    await each(async (name, path, options) => {
      const page = await open(path, { ...options, network: true, settle: 1500 });
      const storage = await page.evaluate(`({ local: Object.keys(localStorage), session: Object.keys(sessionStorage), cookie: document.cookie })`);
      const cookies = (await page.cookies()).filter((c) => !HARNESS_COOKIES.has(c.name));
      await page.close();
      const hosts = [...new Set(page.requests
        .filter((u) => /^(https?|wss?):/.test(u))
        .map((u) => new URL(u).host))];
      got[name] = { hosts, cookies: cookies.map((c) => c.name), storage };
    });
    for (const [name, g] of Object.entries(got)) {
      assert.deepEqual(g.hosts, [new URL(base).host], `${name}: only the site itself`);
      assert.deepEqual(g.cookies, [], `${name}: no cookie for a visitor`);
      assert.equal(
        g.storage.cookie.split(";").map((c) => c.trim().split("=")[0]).filter((n) => n && !HARNESS_COOKIES.has(n)).length,
        0,
        `${name}: document.cookie carries nothing of the site's`
      );
      for (const key of [...g.storage.local, ...g.storage.session]) {
        assert.ok(DOCUMENTED_STORAGE.has(key), `${name}: undocumented storage key ${key}`);
      }
    }
  });
});

describe("hosted privacy: identity minimization", { skip }, () => {
  // The synthetic identity above carries an external avatar URL and provider
  // profile fields. No surface may request that URL, show the display name,
  // provider, subject or email, or offer anything but the public handle with
  // a local initials avatar. Anonymous watching must not call sign-out (which
  // would set a cookie) or receive cookies of its own.
  const waitFor = async (page, expression, tries = 120) => {
    for (let i = 0; i < tries && !(await page.evaluate(expression)); i++) await sleep(50);
    return page.evaluate(expression);
  };
  const FORBIDDEN_TEXT = /Synthetic Real Name|synthetic-subject-123|synthetic-real|avatar\.invalid/i;
  const sameHostOnly = (page) => [...new Set(page.requests
    .filter((u) => /^(https?|wss?):/.test(u)).map((u) => new URL(u).host))];

  it("signed-in watch shows only the public handle and never requests the external avatar", async () => {
    const page = await open("/?stream=synth-1", { network: true, synthauth: true, settle: 800 });
    try {
      assert.ok(await waitFor(page, `document.querySelector(".user-handle")?.textContent.trim() === "synthetic-tester"`), "the public handle is shown");
      const pill = await page.evaluate(`document.querySelector(".user-pill").textContent.replace(/\\s+/g, " ").trim()`);
      assert.match(pill, /synthetic-tester/);
      assert.doesNotMatch(pill, FORBIDDEN_TEXT, "no provider profile fields in the identity pill");
      assert.doesNotMatch(pill, /github/i, "no provider tag beside the handle");
      const avatar = await page.evaluate(`(() => { const a = document.querySelector(".user-avatar");
        return a ? { tag: a.tagName, hidden: a.getAttribute("aria-hidden"), text: a.textContent.trim() } : null; })()`);
      assert.deepEqual(avatar, { tag: "SPAN", hidden: "true", text: "SY" }, "a local initials avatar, decorative only");
      assert.equal(await page.evaluate(`[...document.images].some((i) => (i.getAttribute("src") || "").includes("avatar.invalid"))`), false, "no image element points at the external avatar");
      assert.equal(page.requests.some((u) => u.includes("avatar.invalid")), false, "the external avatar URL is never requested");
      assert.deepEqual(sameHostOnly(page), [new URL(base).host], "every request stays on this host");
      assert.ok(await page.evaluate(`[...document.querySelectorAll("button")].some((b) => b.textContent.trim() === "Sign out")`), "intentional sign-out stays available when signed in");
    } finally {
      await page.close();
    }
  });

  it("signed-in pairing shows only the public handle and never requests the external avatar", async () => {
    const page = await open("/pair", { network: true, synthauth: true, settle: 800 });
    try {
      assert.ok(await waitFor(page, `document.querySelector(".auth-handle")?.textContent.trim() === "synthetic-tester"`), "the public handle is shown");
      const panel = await page.evaluate(`document.getElementById("auth-panel").textContent.replace(/\\s+/g, " ").trim()`);
      assert.match(panel, /synthetic-tester/);
      assert.doesNotMatch(panel, FORBIDDEN_TEXT, "no provider profile fields in the account panel");
      assert.doesNotMatch(panel, /github/i, "no provider tag beside the handle");
      const avatar = await page.evaluate(`(() => { const a = document.querySelector("#auth-panel .auth-avatar");
        return a ? { tag: a.tagName, hidden: a.getAttribute("aria-hidden"), text: a.textContent.trim() } : null; })()`);
      assert.deepEqual(avatar, { tag: "SPAN", hidden: "true", text: "SY" }, "a local initials avatar, decorative only");
      assert.equal(page.requests.some((u) => u.includes("avatar.invalid")), false, "the external avatar URL is never requested");
      assert.deepEqual(sameHostOnly(page), [new URL(base).host], "every request stays on this host");
    } finally {
      await page.close();
    }
  });

  it("signed-in legacy watch shows only the public handle and never requests the external avatar", async () => {
    const page = await open("/legacy-watch", { network: true, synthauth: true, settle: 800 });
    try {
      assert.ok(await waitFor(page, `document.querySelector(".auth-user-pill")?.textContent.includes("synthetic-tester")`), "the public handle is shown");
      const pill = await page.evaluate(`document.querySelector(".auth-user-pill").textContent.replace(/\\s+/g, " ").trim()`);
      assert.doesNotMatch(pill, FORBIDDEN_TEXT, "no provider profile fields in the identity pill");
      const avatar = await page.evaluate(`(() => { const a = document.querySelector(".auth-user-pill .auth-avatar");
        return a ? { tag: a.tagName, hidden: a.getAttribute("aria-hidden"), text: a.textContent.trim() } : null; })()`);
      assert.deepEqual(avatar, { tag: "SPAN", hidden: "true", text: "SY" }, "a local initials avatar, decorative only");
      assert.equal(page.requests.some((u) => u.includes("avatar.invalid")), false, "the external avatar URL is never requested");
      assert.deepEqual(sameHostOnly(page), [new URL(base).host], "every request stays on this host");
    } finally {
      await page.close();
    }
  });

  it("anonymous watch offers no sign-out, calls no logout and receives no cookie", async () => {
    const logoutsBefore = logoutRequests.length;
    const page = await open("/?stream=synth-1", { network: true, settle: 1500 });
    try {
      assert.ok(await waitFor(page, `document.readyState === "complete"`));
      assert.equal(await page.evaluate(`[...document.querySelectorAll("button, a")].some((b) => /sign out/i.test(b.textContent))`), false, "no sign-out affordance for a visitor");
      assert.equal(page.requests.some((u) => u.includes("/auth/logout")), false, "anonymous watch never calls sign-out");
      assert.equal(logoutRequests.length, logoutsBefore, "the hub saw no logout from this visit");
      assert.deepEqual((await page.cookies()).filter((c) => c.name !== "synthauth"), [], "no cookie is set for a visitor");
    } finally {
      await page.close();
    }
  });
});

describe("hidden player dialogs", { skip }, () => {
  const dialogs = `[...document.querySelector("mudcast-player").shadowRoot.querySelectorAll("dialog[open]")].map((d) => d.dataset.el)`;
  const nav = (view) => `document.querySelector('button[data-view="${view}"]')`;
  const view = `new URLSearchParams(location.search).get("view")`;

  it("Alt+/ on Clips opens nothing and leaves the page usable", async () => {
    const page = await open("/?stream=synth-1");
    await page.click(nav("clips"));
    await page.press("/", { alt: true });
    assert.deepEqual(await page.evaluate(dialogs), []);
    await page.click(nav("muds"));
    assert.equal(await page.evaluate(view), "muds");
    await page.close();
  });

  for (const name of ["keys", "reading"]) {
    it(`browser Back closes the ${name} dialog instead of leaving it invisible`, async () => {
      const page = await open("/?stream=synth-1");
      await page.click(nav("clips"));
      await page.click(nav("live"));
      await page.evaluate(`document.querySelector("mudcast-player").shadowRoot.querySelector('[data-el="${name}-btn"]').click()`);
      assert.deepEqual(await page.evaluate(dialogs), [`${name}-dialog`]);
      await page.evaluate("history.back()");
      await sleep(500);
      assert.equal(await page.evaluate(view), "clips");
      assert.deepEqual(await page.evaluate(dialogs), []);
      await page.click(nav("muds"));
      assert.equal(await page.evaluate(view), "muds");
      await page.close();
    });
  }
});

describe("shared clip page theme", { skip }, () => {
  for (const [theme, scheme, want] of [["high-contrast", "light", "high-contrast"], ["dark", "light", "dark"], ["light", "dark", "light"], [undefined, "light", "light"]]) {
    it(`saved ${theme ?? "nothing"} on a ${scheme} system gives the player ${want}`, async () => {
      const page = await open("/clip/clip1", { theme, scheme });
      assert.equal(await page.evaluate(`document.querySelector("mudcast-player").getAttribute("theme")`), want);
      await page.close();
    });
  }
});

const shots = process.env.MUDCAST_SHOTS ?? process.argv[2];
// Not registered otherwise: browser-gate counts any skip as a missing browser.
if (shots) describe("screenshots", { skip }, () => {
  it("captures every surface", async () => {
    const dir = shots;
    await mkdir(dir, { recursive: true });
    await each(async (name, path, options) => {
      for (const [suffix, shot] of [["desktop-dark", { theme: "dark" }], ["desktop-light", { theme: "light" }],
        ["desktop-contrast", { theme: "high-contrast" }], ["mobile-dark", { theme: "dark", width: 390, height: 844 }]]) {
        const page = await open(path, { ...options, ...shot, settle: 1200 });
        await writeFile(join(dir, `${name}-${suffix}.png`), await page.screenshot());
        await page.close();
      }
    });
  });
});
