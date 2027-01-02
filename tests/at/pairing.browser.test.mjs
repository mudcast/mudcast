// What the pairing page's countdowns write to its live regions, and where focus
// goes, against the synthetic loopback server. Not a check of real speech:
// docs/AT-WALKTHROUGH.md.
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

describe("pairing countdowns", { skip, concurrency: 4 }, () => {
  const pair = async (fn) => {
    const page = await browser.open(`${site.base}/pair`);
    try {
      await page.evaluate(LIVE);
      await fn(page);
    } finally {
      await page.close();
    }
  };
  const enter = async (page, code) => {
    await page.evaluate(`document.getElementById("user-code").value = "${code}"; document.getElementById("lookup-btn").focus()`);
    await page.press("Enter");
    await sleep(300);
  };
  const consent = `document.getElementById("broadcaster-handle").value = "tester"; document.getElementById("consent-checkbox").click();`;
  const state = `(() => { const note = document.getElementById("rate-limit-note"); return {
    note: note.checkVisibility() ? note.textContent : "", focus: document.activeElement.id,
    off: document.getElementById("lookup-btn").disabled }; })()`;

  it("a rate limit is announced at the start and the end, while the visible text counts down", () => pair(async (page) => {
    await enter(page, "WAIT04");
    const start = await page.evaluate(state);
    await sleep(1500);
    const later = await page.evaluate(state);
    await sleep(3200);
    const end = await page.evaluate(state);
    assert.match(start.note, /^Too many pairing attempts\. Try again in [34] seconds\.$/);
    assert.match(later.note, /Try again in [23] seconds/);
    assert.notEqual(later.note, start.note);
    assert.deepEqual([start.off, later.off, end.off, end.note], [true, true, false, ""]);
    assert.deepEqual([start.focus, later.focus, end.focus], ["user-code", "user-code", "user-code"], "focus is not lost with the button");
    assert.deepEqual(await page.evaluate("heard"),
      ["Looking up pairing code…", "Too many pairing attempts. Try again in 4 seconds.", "You can try pairing again now."]);
  }));

  it("a rate limit on approval is as quiet, and approval stays blocked until it ends", () => pair(async (page) => {
    await enter(page, "SLOW03");
    await page.evaluate(`${consent} heard.length = 0; document.getElementById("approve-btn").focus()`);
    await page.press("Enter");
    await sleep(300);
    const now = `[document.activeElement.id, document.getElementById("approve-btn").disabled]`;
    assert.deepEqual(await page.evaluate(now), ["confirm-heading", true]);
    await sleep(3300);
    assert.deepEqual(await page.evaluate(now), ["confirm-heading", false]);
    assert.deepEqual(await page.evaluate("heard"),
      ["Approving broadcast…", "Too many pairing attempts. Try again in 3 seconds.", "You can try pairing again now."]);
  }));

  it("Use a different code removes the countdown", () => pair(async (page) => {
    await enter(page, "SLOW09");
    await page.evaluate(`${consent} document.getElementById("approve-btn").click()`);
    await sleep(300);
    assert.match((await page.evaluate(state)).note, /Too many/);
    await page.evaluate(`document.getElementById("cancel-btn").click()`);
    await sleep(1200);
    const { note, focus } = await page.evaluate(state);
    assert.deepEqual([note, focus], ["", "user-code"]);
  }));

  it("the code's own expiry is announced once near the end and once when it runs out", () => pair(async (page) => {
    await enter(page, "LEFT03");
    await sleep(3500);
    assert.deepEqual(await page.evaluate("heard"),
      ["Looking up pairing code…", "Pairing code expires in 3 seconds.", "This pairing code has expired. Start a new pairing flow in your client."]);
  }));

  it("who can find the broadcast adds nothing to the live regions: the radio rows carry their own text", () => pair(async (page) => {
    // Looking a code up reads the heading and then the controls in turn. The
    // default (public) is stated by the radio group itself, and moving the
    // selection reads the newly selected row, so the page stays silent.
    await enter(page, "SLOW30"); // a valid code that does not expire soon (its approve is rate-limited, unused here)
    assert.deepEqual(await page.evaluate("heard"), ["Looking up pairing code…"]);
    await page.evaluate(`document.getElementById("visibility-public").focus()`);
    await page.press("ArrowDown");
    await sleep(200);
    assert.equal(await page.evaluate(`document.getElementById("visibility-unlisted").checked`), true);
    assert.equal(await page.evaluate(`document.activeElement.id`), "visibility-unlisted");
    assert.deepEqual(await page.evaluate("heard"), ["Looking up pairing code…"]);
    const row = await page.evaluate(`document.querySelector("label[for=visibility-unlisted]").textContent.replace(/\\s+/g, " ").trim()`);
    assert.match(row, /^Unlisted Anyone with the link can watch\. It stays off the Watch page/);
    await page.press("ArrowUp");
    await sleep(200);
    assert.equal(await page.evaluate(`document.getElementById("visibility-public").checked`), true);
    assert.deepEqual(await page.evaluate("heard"), ["Looking up pairing code…"]);
  }));
});
