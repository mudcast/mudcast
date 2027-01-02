// Accessibility of whole pages (Watch, demo, Clips, MUDs, Dev Kit, clip page and
// pairing) in headless Chrome: contrast, names, target size, focus that is visible
// and never lost, and what reaches the live regions. Docs parts run from their
// source files. It does not check what a screen reader says: docs/AT-WALKTHROUGH.md.
import { after, before, describe, it } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import * as nodeModule from "node:module";
import { renderNavStrip } from "../../apps/shared/chrome.mjs";
import { chrome, launch, sleep } from "../../apps/web/tests/cdp.mjs";
import { AUDIT } from "./audit.mjs";
import { LIVE } from "./live.mjs";
import { startServer } from "./server.mjs";

const skip = !chrome ? "no Chrome/Chromium" : typeof WebSocket === "undefined" && "needs Node 22";
let site, browser;
before(async () => {
  if (skip) return;
  site = await startServer();
  assert.ok(site.app, "build the app first: make web");
  browser = await launch();
});
after(async () => {
  await browser?.close();
  site?.server.close();
});

const SURFACES = {
  offline: "/?mud=nobody", watch: "/?stream=synthetic", replay: "/?sample=1", demo: "/demo", clips: "/?view=clips",
  muds: "/?view=muds", devkit: "/?view=devkit", "clip page": "/clip/clip1", pairing: "/pair", "pairing review": "/pair?code=SLOW30",
};
/** Page script run first: answers for some hub routes, `{ path: [status, body, ms] }`, changeable as `hub`. */
const hub = (answers) => `if (location.protocol === "http:") {
  window.hub = ${JSON.stringify(answers)}; const real = window.fetch.bind(window);
  window.fetch = async (url, o) => { const a = window.hub[new URL(String(url), location.href).pathname]; if (!a) return real(url, o);
    await new Promise((r) => setTimeout(r, a[2] ?? 0)); return new Response(JSON.stringify(a[1]), { status: a[0] }); }; }`;
const visit = async (path, options, fn) => {
  const page = await browser.open(site.base + path, { settle: 900, ...options });
  try {
    await page.evaluate(AUDIT + LIVE);
    return await fn(page);
  } finally {
    await page.close();
  }
};
const find = (text) => `[...document.querySelectorAll("button, a, summary")].find((b) => b.checkVisibility() && ${text}.test(b.textContent.trim()))`;
const focused = `(() => { const a = document.activeElement; return a === document.body ? "nothing" : a.id || a.textContent.trim().replace(/\\s+/g, " "); })()`;
const press = async (page, text, key = "Enter") => {
  await page.evaluate(`${find(text)}.focus()`);
  await page.press(key);
};

describe("every page", { skip, concurrency: 4 }, () => {
  for (const [name, path] of Object.entries(SURFACES)) {
    it(`${name}: text contrast in every theme, and a name for every control`, async () => {
      for (const [theme, min] of [["dark", 4.5], ["light", 4.5], ["high-contrast", 7]]) {
        const init = `try { localStorage.setItem("mudcast-theme", "${theme}"); } catch {}`;
        await visit(path, { init }, async (page) => {
          assert.deepEqual(await page.evaluate(`audit.contrast(${min})`), [], theme);
          assert.deepEqual(await page.evaluate("audit.fields()"), [], theme);
          if (theme === "dark") assert.deepEqual(await page.evaluate("audit.names()"), []);
        });
      }
    });

    it(`${name}: 44px targets on touch, 24px otherwise`, async () => {
      await visit(path, { width: 390, height: 800, touch: true }, async (page) => assert.deepEqual(await page.evaluate("audit.targets(44)"), []));
      await visit(path, {}, async (page) => assert.deepEqual(await page.evaluate("audit.targets(24)"), []));
    });

    for (const [width, height] of [[1280, 720], [390, 664]]) {
      it(`${name} at ${width}px: focus has a ring and is never covered, forwards or backwards`, () => visit(path, { width, height }, async (page) => {
        const bad = new Set();
        for (const shift of [false, true]) {
          let stops = 0;
          for (let i = 0; i < 80; i++) {
            await page.press("Tab", { shift });
            const now = await page.evaluate("audit.focus()");
            if (!now && stops) break; // off the end of the page
            if (!now) continue;
            stops++;
            for (const b of now.bad) bad.add(`${shift ? "Shift+Tab" : "Tab"} ${now.at}: ${b}`);
          }
          assert.ok(stops > 10, `only ${stops} stops`);
        }
        assert.deepEqual([...bad], []);
      }));
    }
  }
});

describe("focus is not lost with the control that had it", { skip, concurrency: 4 }, () => {
  for (const [view, route, want] of [["clips", "/v1/clips", "clips-heading"], ["muds", "/v1/muds", "muds-heading"]]) {
    it(`Retry on ${view}: a repeated failure is announced, success moves to the heading`, () =>
      visit(`/?view=${view}`, { init: hub({ [route]: [500, {}] }) }, async (page) => {
        await page.evaluate("heard.length = 0");
        await press(page, "/^Retry$/");
        await sleep(300);
        assert.equal(await page.evaluate(focused), "Retry");
        const again = (await page.evaluate("heard.splice(0)")).filter((t) => !t.startsWith("Loading"));
        assert.equal(again.length, 1, again.join(" | "));
        assert.match(again[0], /^Could not refresh .*HTTP 500/);
        await page.evaluate(`delete hub["${route}"]`);
        await page.press("Enter");
        await sleep(300);
        assert.equal(await page.evaluate(focused), want);
        assert.match((await page.evaluate("heard")).join(" | "), /refreshed\. 1 listed\.$/);
      }));
  }

  it("Retry live directory answers every time and then keeps to the stage", () =>
    visit("/", { init: hub({ "/v1/streams": [500, {}] }) }, async (page) => {
      await page.evaluate("heard.length = 0");
      await press(page, "/^Retry live directory$/");
      await sleep(300);
      assert.equal(await page.evaluate(focused), "Retry live directory");
      assert.deepEqual(await page.evaluate("heard.splice(0)"), ["Live directory disconnected. Directory returned HTTP 500."]);
      await page.evaluate(`hub["/v1/streams"] = [200, []]`);
      await page.press("Enter");
      await sleep(300);
      assert.equal(await page.evaluate(focused), "terminal-stage");
      assert.deepEqual(await page.evaluate("heard"), ["Live channels refreshed. 0 live."], "one answer, not two");
    }));

  for (const [text, want] of [["/^Show all live channels$/", "terminal-stage"], ["/^Clear$/", "live-channels"]]) {
    it(`${text} on a filtered Watch page moves to ${want}`, () => visit("/?mud=nobody", {}, async (page) => {
      await press(page, text);
      await sleep(200);
      assert.equal(await page.evaluate(focused), want);
    }));
  }

  it("Play sample keeps focus while loading and when it fails", () =>
    visit("/?mud=nobody", { init: hub({ "/sample.mcast": [503, {}, 500] }) }, async (page) => {
      await press(page, "/^Play sample$/");
      assert.deepEqual(await page.evaluate(`[${focused}, document.activeElement.getAttribute("aria-disabled")]`), ["Loading sample…", "true"]);
      await sleep(700);
      assert.equal(await page.evaluate(focused), "Play sample");
      assert.deepEqual(await page.evaluate("heard.slice(-1)"), ["The sample adventure is unavailable. Try again."]);
    }));

  it("Sign out keeps focus in the header", () => {
    const user = { handle: "tester", provider: "github" };
    return visit("/?view=clips", { init: hub({ "/auth/me": [200, { authenticated: true, user, providers: ["github"] }], "/auth/logout": [200, {}, 300] }) }, async (page) => {
      await press(page, "/^Sign out$/");
      assert.equal(await page.evaluate(focused), "Signing out…");
      await page.evaluate(`hub["/auth/me"] = [200, { authenticated: false, providers: ["github"] }]`);
      await sleep(600);
      assert.equal(await page.evaluate(focused), "Sign in");
    });
  });
});

describe("submitting a MUD", { skip, concurrency: 4 }, () => {
  const field = `(() => { const n = document.getElementById("verify-mud-domain"); return [n.getAttribute("aria-invalid"), n.getAttribute("aria-describedby")]; })()`;

  it("an empty domain is announced once, marked and focused, until it is edited", () => visit("/?view=muds", {}, async (page) => {
    await page.evaluate("heard.length = 0");
    await press(page, "/^Check and list domain$/");
    await sleep(100);
    assert.equal(await page.evaluate(focused), "verify-mud-domain");
    assert.deepEqual(await page.evaluate("heard"), ["Enter a MUD domain (for example, darkpawns.org)."]);
    assert.deepEqual(await page.evaluate(field), ["true", "verify-mud-help verify-mud-status"]);
    await page.press("a");
    assert.deepEqual(await page.evaluate(field), [null, "verify-mud-help"]);
  }));

  for (const [what, answer, want] of [
    ["a pass", [200, { name: "Synth MUD" }, 200], "Domain check passed for Synth MUD. New listings need approval before they appear in the directory."],
    ["a failure", [422, { message: "No declaration was found." }, 200], "No declaration was found."],
  ]) {
    it(`${what} is announced once`, () => visit("/?view=muds", { init: hub({ "/v1/muds/verify": answer }) }, async (page) => {
      await page.evaluate(`document.getElementById("verify-mud-domain").focus(); heard.length = 0`);
      await page.press("a");
      await press(page, "/^Check and list domain$/");
      await sleep(700);
      assert.deepEqual(await page.evaluate("heard"), ["Verifying /.well-known/mudcast.json…", want]);
    }));
  }
});

describe("forced colors", { skip, concurrency: 4 }, () => {
  const media = { "forced-colors": "active" };
  const SYS = `const sys = (name) => { const s = document.createElement("i"); s.style.cssText = "forced-color-adjust:none;color:" + name; document.body.append(s); const c = getComputedStyle(s).color; s.remove(); return c; };`;

  it("only the current tab is underlined", () => visit("/?view=clips", { media }, async (page) => {
    const out = await page.evaluate(`(() => { ${SYS} return { hl: sys("Highlight"), bg: sys("Canvas"),
      tabs: [...document.querySelectorAll(".nav-tab")].map((n) => [n.getAttribute("aria-current"), getComputedStyle(n).borderBottomColor]) }; })()`);
    assert.notEqual(out.hl, out.bg);
    assert.equal(out.tabs.filter(([current]) => current).length, 1);
    for (const [current, color] of out.tabs) assert.equal(color, current ? out.hl : out.bg);
  }));

  it("only the chosen channel filter is underlined", () => {
    const stream = (id, type) => ({ stream_id: id, title: id, mud_name: "Synth MUD", state: "live", broadcaster_type: type });
    const init = hub({ "/v1/streams": [200, [stream("synthetic", "ai"), stream("other", "human")]] });
    return visit("/?stream=synthetic", { media, init }, async (page) => {
      const out = await page.evaluate(`(() => { ${SYS} return { hl: sys("Highlight"), bg: sys("Canvas"),
        filters: [...document.querySelectorAll(".filter-btn")].map((n) => [n.getAttribute("aria-pressed"), getComputedStyle(n).borderBottomColor]) }; })()`);
      assert.deepEqual(out.filters, [["true", out.hl], ["false", out.bg], ["false", out.bg]]);
    });
  });

  it("the chosen badge style is marked", () => visit("/?view=devkit", { media }, async (page) => {
    const widths = await page.evaluate(`[...document.querySelectorAll(".radio-card")].map((n) => getComputedStyle(n).borderTopWidth)`);
    assert.deepEqual(widths, ["3px", "1px"]);
  }));
});

// Both docs parts are plain markup and script, so they run without the Astro build.
describe("site menu and docs parts", { skip, concurrency: 4 }, () => {
  const source = (f) => readFile(new URL(`../../apps/docs/src/components/${f}`, import.meta.url), "utf8");
  const script = (src) => nodeModule.stripTypeScriptTypes(src.match(/<script>([\s\S]*?)<\/script>/)[1]);
  const serve = async (body, fn, options) => {
    const server = createServer((_req, res) => { res.setHeader("content-type", "text/html; charset=utf-8"); res.end(`<!doctype html><title>t</title>${body}`); });
    await new Promise((r) => server.listen(0, "127.0.0.1", r));
    const page = await browser.open(`http://127.0.0.1:${server.address().port}/`, { width: 390, settle: 200, ...options });
    try { await page.evaluate(LIVE); await fn(page); } finally { await page.close(); server.close(); }
  };
  const menu = async (page) => {
    const open = `document.querySelector(".mc-nav-menu").open`;
    await page.evaluate(`document.querySelector(".mc-nav-menu summary").focus()`);
    await page.press("Enter");
    await page.press("Tab");
    assert.equal(await page.evaluate(open), true);
    await page.press("Escape");
    assert.deepEqual(await page.evaluate(`[${open}, document.activeElement.textContent]`), [false, "Menu"]);
    await page.press("Enter");
    for (let i = 0; i < 4; i++) await page.press("Tab");
    assert.deepEqual(await page.evaluate(`[${open}, document.activeElement.textContent]`), [true, "Docs"]);
    await page.press("Tab");
    assert.equal(await page.evaluate(open), false, "closes when Tab leaves it");
    assert.equal(await page.evaluate(`document.activeElement.closest(".mc-nav-menu")`), null);
  };

  it("clip page: the menu closes on Escape and when Tab leaves it", () => visit("/clip/clip1", { width: 390 }, menu));
  it("pairing: the menu closes on Escape and when Tab leaves it", () => visit("/pair", { width: 390 }, menu));
  it("docs: the menu closes on Escape and when Tab leaves it", async () => {
    const css = await readFile(new URL("../../apps/shared/chrome.css", import.meta.url), "utf8");
    await serve(`<style>${css}</style><div class="mc-docs-header">${renderNavStrip({ current: "docs" })}</div><button>After</button>
      <script type="module">${script(await source("Header.astro"))}</script>`, menu);
  });

  it("docs badge builder: text, names and field borders are clear in every theme, with 44px targets on touch", async () => {
    const src = await source("BadgeBuilder.astro");
    const css = await readFile(new URL("../../apps/docs/src/styles/custom.css", import.meta.url), "utf8");
    const styles = `<style>${css}body{background:var(--sl-color-bg);color:var(--sl-color-white)}</style>${src.slice(src.lastIndexOf("<style>"))}`;
    const markup = src.slice(src.indexOf("<section"), src.indexOf("<script>"));
    await serve(`${styles}${markup}<script type="module">${script(src)}</script>`, async (page) => {
      await page.evaluate(AUDIT);
      assert.deepEqual(await page.evaluate("audit.names()"), []);
      assert.deepEqual(await page.evaluate("audit.targets(44)"), []);
      for (const [theme, min] of [["dark", 4.5], ["light", 4.5], ["high-contrast", 7]]) {
        await page.evaluate(`document.documentElement.dataset.theme = "${theme}"`);
        assert.deepEqual(await page.evaluate(`audit.contrast(${min})`), [], theme);
        assert.deepEqual(await page.evaluate("audit.fields()"), [], theme);
      }
    }, { touch: true });
  });

  it("docs badge builder: typing stays quiet, a bad hub URL is announced once and marked, copying is announced every time", async () => {
    const src = await source("BadgeBuilder.astro");
    const markup = src.slice(src.indexOf("<section"), src.indexOf("<script>"));
    await serve(`${markup}<script>navigator.clipboard.writeText = async () => {};</script><script type="module">${script(src)}</script>`, async (page) => {
      const type = (id, value) => page.evaluate(`(() => { const n = document.getElementById("${id}"); n.value = ${JSON.stringify(value)}; n.dispatchEvent(new Event("input", { bubbles: true })); })()`);
      const hubField = `["aria-invalid", "aria-describedby"].map((a) => document.getElementById("mc-hub").getAttribute(a))`;
      for (const slug of ["s", "sy", "syn"]) await type("mc-slug", slug);
      assert.deepEqual(await page.evaluate("heard"), []);
      assert.equal(await page.evaluate(`!!document.querySelector("#mc-preview-stage svg[role=img][aria-label]")`), true);

      for (const url of ["nope", "nope!", "nope?"]) await type("mc-hub", url);
      assert.deepEqual(await page.evaluate("heard.splice(0)"), ["Hub URL must be a valid http:// or https:// URL."]);
      assert.deepEqual(await page.evaluate(hubField), ["true", "mc-hub-hint mc-url-error"]);
      await type("mc-hub", "https://hub.example");
      assert.deepEqual(await page.evaluate(hubField), [null, "mc-hub-hint"]);

      const copy = `document.querySelector(".mc-copy-btn")`;
      await page.evaluate(`${copy}.click()`);
      await page.evaluate(`${copy}.click()`);
      await sleep(1800);
      assert.equal(await page.evaluate(`${copy}.textContent`), "Copy Markdown", "the name comes back after a double press");
      await page.evaluate("heard.length = 0");
      await page.evaluate(`${copy}.click()`);
      await sleep(50);
      assert.deepEqual(await page.evaluate("heard"), ["Snippet copied to clipboard."]);
    });
  });
});
