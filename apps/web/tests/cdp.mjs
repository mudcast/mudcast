// A minimal Chrome DevTools Protocol client: real input, real viewports and real
// frames without a browser-automation dependency. Needs Node 22 (global WebSocket).
import { spawn } from "node:child_process";
import { existsSync, readdirSync } from "node:fs";
import { mkdtemp, rm } from "node:fs/promises";
import { homedir, tmpdir } from "node:os";
import { join } from "node:path";

// Same candidates as packages/player/browser.test.mjs; $CHROME_BIN overrides.
function cached(kind, rest) {
  const base = join(homedir(), ".cache", "ms-playwright");
  if (!existsSync(base)) return [];
  return readdirSync(base).filter((d) => d.startsWith(kind))
    .sort((a, b) => Number(b.slice(kind.length)) - Number(a.slice(kind.length)))
    .map((d) => join(base, d, ...rest));
}
export const chrome = [
  process.env.CHROME_BIN,
  ...cached("chromium_headless_shell-", ["chrome-headless-shell-linux64", "chrome-headless-shell"]),
  ...cached("chromium-", ["chrome-linux64", "chrome"]),
  "/usr/bin/google-chrome", "/usr/bin/google-chrome-stable", "/usr/bin/chromium", "/usr/bin/chromium-browser",
].find((p) => p && existsSync(p)) ?? null;

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const KEYS = {
  Enter: { code: "Enter", windowsVirtualKeyCode: 13, text: "\r" },
  Tab: { code: "Tab", windowsVirtualKeyCode: 9 },
  Escape: { code: "Escape", windowsVirtualKeyCode: 27 },
  "/": { code: "Slash", windowsVirtualKeyCode: 191 },
  ArrowLeft: { code: "ArrowLeft", windowsVirtualKeyCode: 37 },
  ArrowRight: { code: "ArrowRight", windowsVirtualKeyCode: 39 },
  ArrowUp: { code: "ArrowUp", windowsVirtualKeyCode: 38 },
  ArrowDown: { code: "ArrowDown", windowsVirtualKeyCode: 40 },
  Space: { code: "Space", windowsVirtualKeyCode: 32, text: " " },
};
const letter = (key) => ({ code: `Key${key.toUpperCase()}`, windowsVirtualKeyCode: key.toUpperCase().charCodeAt(0), text: key });

export async function launch() {
  const profile = await mkdtemp(join(tmpdir(), "mc-cdp-"));
  const child = spawn(chrome, [
    ...(chrome.includes("headless-shell") ? [] : ["--headless=new"]),
    "--disable-gpu", "--no-sandbox", "--disable-dev-shm-usage", "--no-first-run", "--disable-background-networking",
    "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1", // nothing leaves loopback
    "--remote-debugging-port=0", `--user-data-dir=${profile}`, "about:blank",
  ], { stdio: ["ignore", "ignore", "pipe"] });
  const exited = new Promise((r) => child.once("exit", r));
  const url = await new Promise((resolve, reject) => {
    let log = "";
    const timer = setTimeout(() => reject(new Error(`Chrome did not start\n${log}`)), 20000);
    child.once("error", reject);
    child.stderr.on("data", (d) => {
      log += d;
      const m = log.match(/DevTools listening on (ws:\S+)/);
      if (m) { clearTimeout(timer); resolve(m[1]); }
    });
  });

  const ws = new WebSocket(url);
  await new Promise((ok, no) => { ws.onopen = ok; ws.onerror = no; });
  let nextId = 0;
  const pending = new Map();
  // Per-page event listeners (sessionId -> handler), for tests that need to
  // observe what a page actually loaded or received.
  const listeners = new Map();
  ws.onmessage = ({ data }) => {
    const msg = JSON.parse(data);
    const hear = listeners.get(msg.sessionId);
    if (hear && msg.method) hear(msg);
    const call = pending.get(msg.id);
    if (!call) return;
    pending.delete(msg.id);
    if (msg.error) call.no(new Error(`${call.method}: ${msg.error.message}`));
    else call.ok(msg.result);
  };
  const send = (method, params = {}, sessionId) => new Promise((ok, no) => {
    const id = ++nextId;
    pending.set(id, { ok, no, method });
    ws.send(JSON.stringify({ id, method, params, sessionId }));
  });

  /** Opens `address` in a fresh profile. `init` is source run before any page script.
   *  With `network`, the page also records every request URL it makes (`requests`)
   *  and can list its cookies (`cookies()`), as a privacy check would need. */
  async function open(address, { width = 1280, height = 800, media = {}, init = "", settle = 600, network = false, touch = false } = {}) {
    const { browserContextId } = await send("Target.createBrowserContext");
    const { targetId } = await send("Target.createTarget", { url: "about:blank", browserContextId });
    const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
    const call = (method, params) => send(method, params, sessionId);
    const requests = [];
    if (network) {
      listeners.set(sessionId, (msg) => {
        if (msg.method === "Network.requestWillBeSent") requests.push(msg.params.request.url);
      });
      await call("Network.enable");
    }
    await call("Page.enable");
    await call("Emulation.setFocusEmulationEnabled", { enabled: true }); // pages run side by side
    await call("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width < 600 });
    await call("Emulation.setEmulatedMedia", { features: Object.entries(media).map(([name, value]) => ({ name, value })) });
    if (touch) await call("Emulation.setTouchEmulationEnabled", { enabled: true });
    if (init) await call("Page.addScriptToEvaluateOnNewDocument", { source: init });
    await call("Page.navigate", { url: address });
    const evaluate = async (expression) => {
      const r = await call("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true, userGesture: true });
      if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text);
      return r.result.value;
    };
    for (let i = 0; i < 100 && (await evaluate("location.href === 'about:blank' || document.readyState !== 'complete'")); i++) await sleep(50);
    await sleep(settle);
    return {
      evaluate,
      requests,
      cookies: async () => (await call("Network.getCookies", { urls: [address] })).cookies.map(({ name, domain, path }) => ({ name, domain, path })),
      async press(key, { alt = false, shift = false } = {}) {
        const event = { key, ...(KEYS[key] ?? letter(key)), modifiers: (alt ? 1 : 0) | (shift ? 8 : 0) };
        await call("Input.dispatchKeyEvent", { type: event.text && !alt ? "keyDown" : "rawKeyDown", ...event });
        await call("Input.dispatchKeyEvent", { type: "keyUp", ...event, text: undefined });
        await sleep(60);
      },
      /** Clicks with the mouse, so an inert or covered element is really unreachable. */
      async click(expression) {
        const { x, y } = await evaluate(`(() => { const n = ${expression}; n.scrollIntoView({ block: "center" });
          const r = n.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 }; })()`);
        const at = { x, y, button: "left", clickCount: 1 };
        await call("Input.dispatchMouseEvent", { type: "mousePressed", ...at });
        await call("Input.dispatchMouseEvent", { type: "mouseReleased", ...at });
        await sleep(400);
      },
      async screenshot({ full = false } = {}) {
        const { data } = await call("Page.captureScreenshot", { format: "png", captureBeyondViewport: full });
        return Buffer.from(data, "base64");
      },
      close: () => {
        listeners.delete(sessionId);
        return send("Target.disposeBrowserContext", { browserContextId });
      },
    };
  }

  return {
    open,
    async close() {
      ws.close();
      child.kill();
      await exited;
      await rm(profile, { recursive: true, force: true, maxRetries: 3 });
    },
  };
}
