// Focused /pair UX tests in headless Chrome against a loopback stub hub: no
// real hub, account or credential. Skips when no Chrome/Chromium is found.
// Run: node --test scripts/pair-page.test.mjs
import { after, before, describe, it } from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { existsSync, readdirSync } from "node:fs";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { createServer } from "node:http";
import { homedir, tmpdir } from "node:os";
import { join } from "node:path";

const read = (p) => readFile(new URL(`../${p}`, import.meta.url), "utf8");

function findChrome() {
  const cache = join(homedir(), ".cache", "ms-playwright");
  const bundled = (prefix, ...rest) =>
    (existsSync(cache) ? readdirSync(cache) : [])
      .filter((d) => d.startsWith(prefix))
      .map((d) => join(cache, d, ...rest));
  return [
    process.env.CHROME_BIN,
    ...bundled("chromium_headless_shell-", "chrome-headless-shell-linux64", "chrome-headless-shell"),
    ...bundled("chromium-", "chrome-linux64", "chrome"),
    "/usr/bin/google-chrome",
    "/usr/bin/google-chrome-stable",
    "/usr/bin/chromium",
    "/usr/bin/chromium-browser",
  ].find((p) => p && existsSync(p));
}
const chrome = findChrome();

const USER = { handle: "tester", provider: "github" };
let auth; // stubbed /auth/me body
let approvals = []; // bodies POSTed to the stubbed approve route
let lookupVisibility; // "visibility" the stubbed lookup reports (the client's hint)
let lookupExtra = {}; // extra/overriding fields for the stubbed lookup body (e.g. delay_sec: null or undefined)
let approveVisibility; // "visibility" the stubbed approve answers (default: echo the request)
let server, origin, browser, profile, send;

async function startHub() {
  server = createServer(async (req, res) => {
    const { pathname, searchParams } = new URL(req.url, "http://localhost");
    const json = (status, body) => {
      res.writeHead(status, { "content-type": "application/json" });
      res.end(JSON.stringify(body));
    };
    if (pathname === "/pair") {
      res.writeHead(200, { "content-type": "text/html; charset=utf-8" });
      return res.end(await read("web/pair.html"));
    }
    if (pathname === "/packages/core/index.js") {
      res.writeHead(200, { "content-type": "text/javascript" });
      return res.end(await read("packages/core/index.js"));
    }
    if (pathname === "/auth/me") return json(200, auth);
    if (pathname === "/v1/device/lookup") {
      if (searchParams.get("code") !== "ABC-234") return json(404, { code: "not_found" });
      // Like the hub, the lookup always names the pre-selected choice and
      // normalises the client's hint (only an exact "unlisted" counts).
      const hint = typeof lookupVisibility === "string" ? lookupVisibility.trim().toLowerCase() : "";
      return json(200, { mud_name: "Test MUD", character: "Tester", expires_in: 300, delay_sec: 30,
        visibility: hint === "unlisted" ? "unlisted" : "public", ...lookupExtra });
    }
    if (pathname === "/v1/device/approve" && req.method === "POST") {
      let body = "";
      for await (const chunk of req) body += chunk;
      const parsed = JSON.parse(body);
      approvals.push(parsed);
      const visibility = approveVisibility ?? (parsed.visibility === "unlisted" ? "unlisted" : "public");
      return json(200, { ok: true, stream_id: visibility === "unlisted" ? "tester-unlisted-0123456789abcdef0123" : "test-stream",
        watch_url: "/?stream=" + (visibility === "unlisted" ? "tester-unlisted-0123456789abcdef0123" : "test-stream"), visibility });
    }
    json(404, {});
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  origin = `http://127.0.0.1:${server.address().port}`;
}

// Minimal DevTools-protocol client over the browser's --remote-debugging-pipe.
async function startBrowser() {
  profile = await mkdtemp(join(tmpdir(), "mc-pair-"));
  browser = spawn(
    chrome,
    [
      ...(chrome.includes("headless-shell") ? [] : ["--headless=new"]),
      "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage", "--no-first-run",
      "--disable-background-networking", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
      `--user-data-dir=${profile}`, "--remote-debugging-pipe", "about:blank",
    ],
    { stdio: ["ignore", "ignore", "ignore", "pipe", "pipe"] },
  );
  const pending = new Map();
  let id = 0;
  let buffer = "";
  browser.stdio[4].setEncoding("utf8").on("data", (chunk) => {
    const parts = (buffer + chunk).split("\0");
    buffer = parts.pop();
    for (const part of parts) {
      const msg = JSON.parse(part);
      const wait = pending.get(msg.id);
      if (!wait) continue;
      pending.delete(msg.id);
      if (msg.error) wait.reject(new Error(msg.error.message));
      else wait.resolve(msg.result);
    }
  });
  const call = (method, params = {}, sessionId) =>
    new Promise((resolve, reject) => {
      pending.set(++id, { resolve, reject });
      browser.stdio[3].write(JSON.stringify({ id, method, params, sessionId }) + "\0");
    });
  const { targetId } = await call("Target.createTarget", { url: "about:blank" });
  const { sessionId } = await call("Target.attachToTarget", { targetId, flatten: true });
  send = (method, params) => call(method, params, sessionId);
}

async function evaluate(expression) {
  const { result, exceptionDetails } = await send("Runtime.evaluate", { expression, returnByValue: true });
  if (exceptionDetails) throw new Error(exceptionDetails.text);
  return result.value;
}

async function waitFor(expression) {
  for (let i = 0; i < 200; i++) {
    if (await evaluate(expression).catch(() => false)) return;
    await new Promise((r) => setTimeout(r, 25));
  }
  assert.fail(`timed out waiting for ${expression}`);
}

async function open(path, { signedIn = false, providers = ["github"], width = 390, hint, approvedAs, lookup } = {}) {
  lookupExtra = lookup ?? {};
  auth = {
    authenticated: signedIn,
    providers,
    dev_fallback: providers.length === 0,
    ...(signedIn && { user: USER }),
  };
  approvals = [];
  // hint: the client's visibility hint in the stubbed lookup; approvedAs:
  // what the stubbed approve answers regardless of the request.
  lookupVisibility = hint;
  approveVisibility = approvedAs;
  await send("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: width < 600 });
  await send("Page.navigate", { url: origin + path });
  // The auth panel is filled once /auth/me has been applied.
  await waitFor(`location.href === ${JSON.stringify(origin + path)} && document.getElementById("auth-panel")?.childElementCount > 0`);
}

// Visible state of the page, as a user would see it.
const snapshot = () =>
  evaluate(`(() => {
    const shown = (el) => el.getClientRects().length > 0;
    const main = document.querySelector("main");
    return {
      next: document.getElementById("next-step").textContent,
      primary: [...main.querySelectorAll(".btn-primary")].filter(shown).map((el) => el.textContent.trim()),
      codeForm: shown(document.getElementById("user-code")),
      consent: shown(document.getElementById("consent-checkbox")),
      alerts: [...main.querySelectorAll(".alert")].filter(shown).map((el) => el.textContent.trim()),
      focus: document.activeElement.id,
      overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      // Radios are sized for their row: the whole labelled row is the target.
      smallTargets: [...main.querySelectorAll(".btn, input:not([type=checkbox]):not([type=radio]), .visibility-option")]
        .filter((el) => shown(el) && el.getBoundingClientRect().height < 44).length,
    };
  })()`);

const click = (id) => evaluate(`document.getElementById("${id}").click()`);
const enterCode = async (code) => {
  await evaluate(`document.getElementById("user-code").value = "${code}"`);
  await click("lookup-btn");
};
const reviewing = `document.activeElement.id === "confirm-heading"`;
// What the review says about who can find the broadcast, and what is chosen.
const visibilityState = () =>
  evaluate(`(() => {
    const tidy = (el) => (el?.textContent ?? "").replace(/\\s+/g, " ").trim();
    const shown = (el) => el.getClientRects().length > 0;
    return {
      public: document.getElementById("visibility-public").checked,
      unlisted: document.getElementById("visibility-unlisted").checked,
      fieldShown: shown(document.getElementById("visibility-field")),
      legend: tidy(document.querySelector("#visibility-field legend")),
      publicDesc: tidy(document.querySelector("label[for=visibility-public]")),
      unlistedDesc: tidy(document.querySelector("label[for=visibility-unlisted]")),
      // The choice must not add its own live region: the rows carry their text,
      // and a screen reader reads the selected row as the selection moves.
      liveRegionsInChoice: document.querySelectorAll('#visibility-field [aria-live], #visibility-field [role="status"], #visibility-field [role="alert"], #visibility-summary').length,
      // Each whole row is the click/touch target, not the 22px radio alone.
      shortRows: [...document.querySelectorAll(".visibility-option")].filter((el) => shown(el) && el.getBoundingClientRect().height < 44).length,
    };
  })()`);

describe("/pair page", { skip: !chrome && "no Chrome/Chromium" }, () => {
  before(async () => {
    await startHub();
    await startBrowser();
  });
  after(async () => {
    browser?.kill();
    server?.close();
    if (browser && browser.exitCode === null) await new Promise((r) => browser.once("exit", r));
    if (profile) await rm(profile, { recursive: true, force: true, maxRetries: 3 });
  });

  it("signed out: one action, no sample values, sign-in explained but not competing", async () => {
    for (const width of [320, 390, 1280]) {
      await open("/pair", { width });
      const s = await snapshot();
      assert.deepEqual(s.primary, ["Continue"]);
      assert.match(s.next, /type the code/);
      assert.equal(s.codeForm, true);
      assert.deepEqual(s.alerts, []);
      assert.equal(s.overflow, 0, `no horizontal scroll at ${width}px`);
      assert.equal(s.smallTargets, 0);
      assert.equal(await evaluate(`document.querySelectorAll("input[placeholder]").length`), 0);
    }
  });

  it("unknown code: stays on code entry with a clear error", async () => {
    await open("/pair");
    await enterCode("zzz999");
    await waitFor(`document.getElementById("user-code").getAttribute("aria-invalid") === "true"`);
    const s = await snapshot();
    assert.equal(s.codeForm, true);
    assert.equal(s.focus, "user-code");
    assert.match(s.alerts[0], /not found/);
  });

  it("review before sign-in: sign-in is the only action and keeps the code", async () => {
    await open("/pair", { width: 320 });
    await enterCode("abc234");
    await waitFor(reviewing);
    const s = await snapshot();
    assert.deepEqual(s.primary, ["Sign in with GitHub"]);
    assert.match(s.next, /then sign in/);
    assert.equal(s.codeForm, false);
    assert.equal(s.consent, false);
    assert.deepEqual(s.alerts, []);
    assert.equal(s.overflow, 0);
    const href = await evaluate(`document.querySelector("#confirm-signin-actions a").getAttribute("href")`);
    assert.equal(new URL(href, origin).searchParams.get("return_to"), "/pair?code=ABC-234");
    assert.equal(approvals.length, 0);
  });

  it("back from sign-in: restores the code and waits for explicit approval", async () => {
    await open("/pair?code=ABC-234", { signedIn: true });
    await waitFor(reviewing);
    let s = await snapshot();
    assert.deepEqual(s.primary, ["Approve & go live"]);
    assert.match(s.next, /tick the box/);
    assert.equal(await evaluate(`document.getElementById("approve-btn").disabled`), true);
    assert.equal(approvals.length, 0, "loading a code never approves it");
    assert.match(await evaluate(`document.getElementById("consent-hint").textContent`), /Approve only a code currently shown by the client you started on this hub\./);
    assert.match(await evaluate(`document.querySelector("#confirm-panel > p.hint").textContent.replace(/\\s+/g, " ")`), /unverified claims reported by whoever requested the code/);

    await click("consent-checkbox");
    s = await snapshot();
    assert.match(s.next, /press Approve/);
    assert.equal(approvals.length, 0, "ticking the box never approves");

    await click("approve-btn");
    await waitFor(`document.activeElement.id === "watch-link"`);
    assert.deepEqual(approvals, [{ user_code: "ABC-234", broadcaster: "tester", visibility: "public" }]);
    s = await snapshot();
    assert.match(s.next, /Done/);
    assert.equal(s.codeForm, false);
    assert.equal(await evaluate(`document.getElementById("copy-link-btn").classList.contains("hidden")`), true, "public: no share-link copy button");
    assert.match(await evaluate(`document.getElementById("approved-visibility-note").textContent`), /^Public: anyone can watch/);

    await click("pair-another-btn");
    s = await snapshot();
    assert.equal(s.codeForm, true);
    assert.equal(s.focus, "user-code");
  });

  it("use a different code: returns to code entry without approving", async () => {
    await open("/pair?code=ABC-234", { signedIn: true });
    await waitFor(reviewing);
    await click("cancel-btn");
    const s = await snapshot();
    assert.equal(s.codeForm, true);
    assert.equal(s.focus, "user-code");
    assert.deepEqual(s.primary, ["Continue"]);
    assert.equal(approvals.length, 0);
  });

  it("the review defaults to public and says so, with unlisted as a visible choice, before anything is approved", async () => {
    for (const width of [320, 390, 1280]) {
      await open("/pair?code=ABC-234", { signedIn: true, width });
      await waitFor(reviewing);
      const hint = await evaluate(`document.querySelector("#confirm-panel > p.hint").textContent.replace(/\\s+/g, " ").trim()`);
      assert.match(hint, /Only approve if you started this yourself/);
      assert.match(hint, /choose who can find the broadcast/);
      const links = await evaluate(`[...document.querySelectorAll("#confirm-panel > p.hint a")].map((a) => a.getAttribute("href"))`);
      assert.deepEqual(links, ["/docs/privacy/"]);

      const v = await visibilityState();
      assert.equal(v.fieldShown, true, `the choice is on screen at ${width}px`);
      assert.equal(v.public, true, "public is the default");
      assert.equal(v.unlisted, false);
      assert.equal(v.legend, "Who can find this broadcast");
      assert.match(v.publicDesc, /^Public ·? ?Anyone can watch\. While it is live, it is listed on this hub's Watch page and public stream list\.$/);
      assert.match(v.unlistedDesc, /^Unlisted ·? ?Anyone with the link can watch\. It stays off the Watch page, the stream list, clips and channel announcements\. Anyone you share the link with can pass it on\.$/);
      // No third copy of the choice in a status region: the rows say it.
      assert.equal(v.liveRegionsInChoice, 0);
      assert.equal(v.shortRows, 0, "each choice row is at least a 44px target");
      const s = await snapshot();
      assert.equal(s.overflow, 0, `no horizontal scroll at ${width}px with the choice shown`);
      assert.equal(s.smallTargets, 0);
      assert.equal(await evaluate(`document.getElementById("approve-btn").disabled`), true, "nothing is approved without consent");
      assert.equal(approvals.length, 0);
    }
  });

  it("unlisted is a deliberate choice: it is explained, sent as chosen, and the share link is handed over", async () => {
    await open("/pair?code=ABC-234", { signedIn: true });
    await waitFor(reviewing);
    assert.equal((await visibilityState()).public, true, "still the default");
    await click("visibility-unlisted");
    await click("consent-checkbox");
    const v = await visibilityState();
    assert.equal(v.unlisted, true);
    assert.equal(v.public, false);
    assert.equal(v.liveRegionsInChoice, 0, "choosing adds nothing to a live region");
    assert.match(await evaluate(`document.getElementById("next-step").textContent`), /press Approve/);

    await click("approve-btn");
    await waitFor(`document.activeElement.id === "watch-link"`);
    assert.deepEqual(approvals, [{ user_code: "ABC-234", broadcaster: "tester", visibility: "unlisted" }]);
    assert.equal(await evaluate(`document.getElementById("watch-link").getAttribute("href")`), "/?stream=tester-unlisted-0123456789abcdef0123");
    assert.equal(await evaluate(`document.getElementById("copy-link-btn").classList.contains("hidden")`), false, "unlisted: a copy button for the share link");
    assert.match(await evaluate(`document.getElementById("approved-visibility-note").textContent`), /^Unlisted: only people with this link can watch\. It is not on Watch/);
    // Copy reports the outcome in words; the link is the one the hub returned.
    await evaluate(`navigator.clipboard.writeText = async (t) => { window.__copied = t; }`);
    await click("copy-link-btn");
    await waitFor(`!document.getElementById("copy-link-status").classList.contains("hidden")`);
    assert.match(await evaluate(`document.getElementById("copy-link-status").textContent`), /Share link copied/);
    assert.equal(await evaluate(`window.__copied`), `${origin}/?stream=tester-unlisted-0123456789abcdef0123`);

    // Starting over resets the choice to the public default.
    await click("pair-another-btn");
    assert.equal((await visibilityState()).public, true);
  });

  it("a client may pre-select unlisted only by asking for it exactly; the person approving can still choose either", async () => {
    for (const [hint, wantUnlisted] of [["unlisted", true], ["public", false], [" Unlisted ", true], ["bogus", false], [undefined, false]]) {
      await open("/pair?code=ABC-234", { signedIn: true, hint });
      await waitFor(reviewing);
      const v = await visibilityState();
      assert.equal(v.unlisted, wantUnlisted, `hint ${JSON.stringify(hint)}`);
      assert.equal(v.public, !wantUnlisted, `hint ${JSON.stringify(hint)}`);
      // Switching away from the pre-selection is what gets approved.
      await click(wantUnlisted ? "visibility-public" : "visibility-unlisted");
      await click("consent-checkbox");
      await click("approve-btn");
      await waitFor(`document.activeElement.id === "watch-link"`);
      assert.equal(approvals[0].visibility, wantUnlisted ? "public" : "unlisted");
    }
  });

  it("what the hub approved is what the success panel says, not what was asked for", async () => {
    // An older hub, or an operator policy, that listed it anyway.
    await open("/pair?code=ABC-234", { signedIn: true, approvedAs: "public" });
    await waitFor(reviewing);
    await click("visibility-unlisted");
    await click("consent-checkbox");
    await click("approve-btn");
    await waitFor(`document.activeElement.id === "watch-link"`);
    assert.equal(approvals[0].visibility, "unlisted");
    assert.match(await evaluate(`document.getElementById("approved-visibility-note").textContent`), /^Public: anyone can watch/);
    assert.equal(await evaluate(`document.getElementById("copy-link-btn").classList.contains("hidden")`), true);
  });

  it("viewer delay distinguishes absent, requested 0s, requested positive, and a higher hub floor", async () => {
    const cases = [
      { name: "requested 5s", lookup: { delay_sec: 5, hub_min_delay_sec: 0 }, match: /^5s requested .*client-reported.*not guaranteed/, absent: false },
      { name: "explicit requested 0s", lookup: { delay_sec: 0, hub_min_delay_sec: 0 }, match: /^0s requested /, absent: false },
      { name: "explicit requested 0s under 30s hub floor", lookup: { delay_sec: 0, hub_min_delay_sec: 30 }, match: /^0s requested .*hub minimum 30s applies/, absent: false },
      { name: "requested 5s under 30s hub floor", lookup: { delay_sec: 5, hub_min_delay_sec: 30 }, match: /^5s requested .*hub minimum 30s applies/, absent: false },
      { name: "explicit null delay from hub (undisclosed)", lookup: { delay_sec: null, hub_min_delay_sec: 30 }, match: /^Not disclosed by client \(hub minimum 30s applies/, absent: true },
      { name: "omitted delay key (legacy client)", lookup: { delay_sec: undefined }, match: /^Not disclosed by client \(/, absent: true },
      { name: "older hub omits hub_min_delay_sec too", lookup: { delay_sec: 12, hub_min_delay_sec: undefined }, match: /^12s requested /, absent: false },
    ];
    for (const tc of cases) {
      await open("/pair?code=ABC-234", { signedIn: true, width: 320, lookup: tc.lookup });
      await waitFor(reviewing);
      const text = await evaluate(`document.getElementById("detail-delay").textContent`);
      assert.match(text, tc.match, tc.name);
      if (tc.absent) assert.doesNotMatch(text, /\d+s requested/, tc.name);
      // Never present a bare guaranteed viewer delay (e.g. "5s (client-reported)" or "5s").
      assert.doesNotMatch(text, /^\d+s \(client-reported\)$/, tc.name);
      const overflow = await evaluate(`document.documentElement.scrollWidth - document.documentElement.clientWidth`);
      assert.equal(overflow, 0, `${tc.name} overflows at 320px`);
    }
  });

  it("hub without sign-in: asks for a public name before approval", async () => {
    await open("/pair?code=ABC-234", { providers: [] });
    await waitFor(reviewing);
    const s = await snapshot();
    assert.equal(s.consent, true);
    assert.deepEqual(s.primary, ["Approve & go live"]);
    assert.equal(await evaluate(`document.getElementById("broadcaster-handle").getClientRects().length > 0`), true);
    assert.equal(approvals.length, 0);
  });
});
