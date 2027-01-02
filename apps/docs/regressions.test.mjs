// Regression coverage for PRIOR.md findings 2, 3, 4 and the apps/docs parts
// of finding 6. Run from the repository root:
//   node --test apps/docs/regressions.test.mjs
// Synthetic data only: the viewer snippet is run against the real
// @mudcast/core with a fake socket. No network, hub or browser is involved.
import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const read = (p) => readFileSync(join(root, p), "utf8");
const content = "apps/docs/src/content/docs";

test("sidebar lists setup under Start Here and custom-client under a developer heading (PRIOR 2)", () => {
  const config = read("apps/docs/astro.config.mjs");
  const sidebar = config.slice(config.indexOf("sidebar:"));
  const groups = [...sidebar.matchAll(/\{\s*label:\s*'([^']+)',\s*items:\s*\[([\s\S]*?)\]/g)].map((m) => ({
    label: m[1],
    items: [...m[2].matchAll(/label:\s*'([^']+)',\s*slug:\s*'([^']+)'/g)].map((i) => ({ label: i[1], slug: i[2] })),
  }));
  assert.ok(groups.length >= 3, `expected sidebar groups, found ${groups.map((g) => g.label).join(", ")}`);
  const bySlug = new Map(groups.flatMap((g) => g.items.map((i) => [`${g.label}::${i.slug}`, i])));
  const groupOf = (slug) => groups.find((g) => g.items.some((i) => i.slug === slug))?.label;
  assert.equal(groupOf("guides/setup"), "Start Here");
  assert.equal(groupOf("guides/go-live"), "Start Here");
  assert.match(groupOf("guides/custom-client") ?? "", /developer/i, "custom-client sits under a developer heading");
  assert.ok(bySlug.size > 0);
  // Finding 6 (sidebar part): labels must not promise a duration.
  const labels = groups.flatMap((g) => [g.label, ...g.items.map((i) => i.label)]).join("\n");
  assert.doesNotMatch(labels, /under \d+ minutes|\(\d+\s*s\)/i, "no time-promising sidebar labels");
  assert.doesNotMatch(labels, /Go Live in Under 10 Minutes|Get Listed & Badges \(60s\)/);
});

test("ultrawide docs shell is centered as one group, article measure preserved", () => {
  const css = read("apps/docs/src/styles/custom.css");
  // Readable measure and sidebar width are part of the contract: centering the
  // shell must not stretch or shrink the article column.
  assert.match(css, /--sl-content-width:\s*42rem;/, "article measure stays 42rem");
  assert.match(css, /--sl-sidebar-width:\s*17rem;/, "sidebar width stays 17rem");
  const shell = css.match(/--mc-docs-shell-width:\s*([0-9.]+)rem;/);
  assert.ok(shell, "a shell width token caps the fluid layout");
  const shellRem = Number(shell[1]);
  // The shell freezes the layout at the widest fluid geometry, so nothing may
  // move at or below that width: the centering media query starts there.
  const mediaIdx = css.indexOf(`@media (min-width: ${shellRem}rem)`);
  assert.ok(mediaIdx >= 0, `centering starts at the ${shellRem}rem shell width`);
  const block = css.slice(mediaIdx);
  const inset = block.match(/--mc-docs-shell-inset:\s*([^;]+);/)?.[1] ?? "";
  assert.match(inset, /100vw/, "inset derives from the viewport width");
  assert.match(inset, /var\(--mc-docs-shell-width\)/, "inset derives from the shell width");
  assert.match(inset, /max\(0/, "inset never goes negative (no overflow at the threshold)");
  assert.match(block, /\.sidebar-pane\s*\{[^}]*inset-inline-start:\s*var\(--mc-docs-shell-inset\)/,
    "left sidebar moves in with the shell instead of hugging the viewport edge");
  const frame = block.match(/\[data-has-sidebar\][^{]*\.main-frame\s*\{([^}]*)\}/);
  assert.ok(frame, "main frame offset is scoped to pages with a sidebar (splash stays centered)");
  assert.match(frame[1], /padding-inline-start:\s*calc\(var\(--sl-sidebar-width\) \+ var\(--mc-docs-shell-inset\)\)/,
    "article column shifts by sidebar width plus the shell inset");
  assert.match(frame[1], /padding-inline-end:\s*var\(--mc-docs-shell-inset\)/,
    "right TOC column ends the shell, inset from the viewport edge by the same amount");
  // The mobile drawer keeps inset-inline-start: 0 from Starlight: the shell
  // inset may only apply inside the wide media query.
  const sidebarRuleIdx = css.indexOf(".sidebar-pane", mediaIdx);
  assert.ok(sidebarRuleIdx >= mediaIdx, "sidebar inset rule lives inside the wide media query");
  assert.doesNotMatch(css.slice(0, mediaIdx), /\.sidebar-pane\s*\{[^}]*inset-inline-start:\s*var\(--mc-docs-shell-inset\)/,
    "no shell inset below the shell width (responsive collapse unchanged)");
});

test("native-server example links point at GitHub, not outside the docs (PRIOR 3)", () => {
  const guide = read(`${content}/guides/native-server.md`);
  for (const file of ["capture.go", "session.go"]) {
    assert.ok(
      guide.includes(`https://github.com/mudcast/mudcast/blob/main/examples/native/${file}`),
      `${file} links to its GitHub path`,
    );
    assert.ok(existsSync(join(root, "examples/native", file)), `${file} exists at the linked repo path`);
  }
  assert.doesNotMatch(guide, /\]\(\.\.\//, "native-server guide has no relative links");
  // The whole apps/docs tree: a `../` link resolves against the built page
  // URL, not the repo, so none may point at repo files.
  for (const p of readdirSync(join(root, content), { recursive: true }).filter((f) => /\.mdx?$/.test(f))) {
    assert.doesNotMatch(read(`${content}/${p}`), /\]\((?:\.\.\/)+/, `${p}: no ../ links`);
  }
});

test("community AT section points volunteers at the no-install demo (PRIOR 6, docs part)", () => {
  const page = read(`${content}/community.md`);
  const section = page.slice(page.indexOf("### Assistive-technology users & testers"));
  const end = section.indexOf("\n### ", "###".length);
  const at = (end === -1 ? section : section.slice(0, end)).replace(/\s+/g, " ");
  assert.match(at, /\[scripted demo\]\(\/demo\)/);
  assert.match(at, /no-install/i);
  assert.match(at, /Node\.js 22/, "the local fallback is still described");
  assert.match(at, /When hosted volunteer testing opens/, "volunteer testing is not claimed open ahead of its gates");
});

// --- PRIOR 4: the printed viewer must not say "connecting" over live text. ---
const customClient = `${content}/guides/custom-client.md`;
const jsBlocks = (file) => [...read(file).matchAll(/^```js\n([\s\S]*?)^```/gm)].map((m) => m[1]);
const viewerSnippet = () => {
  const code = jsBlocks(customClient).find((c) => c.includes("MUDcastClient"));
  assert.ok(code, "custom-client guide has a viewer snippet");
  const coreUrl = pathToFileURL(join(root, "packages/core/index.js")).href;
  assert.ok(code.includes('"/packages/core/index.js"'), "snippet imports the hub-served core path");
  return code.replace('"/packages/core/index.js"', `"${coreUrl}"`);
};

let runNo = 0;
async function runViewer() {
  runNo += 1;
  const statusEl = { textContent: "Connecting" };
  const logEl = { textContent: "" };
  const els = { "#status": statusEl, "#log": logEl };
  let socket;
  class FakeWebSocket {
    constructor(url) {
      this.url = url;
      this.listeners = {};
      socket = this;
    }
    addEventListener(type, fn) {
      (this.listeners[type] ??= []).push(fn);
    }
    send() {}
    close() {}
    message(obj) {
      for (const fn of this.listeners.message ?? []) fn({ data: JSON.stringify(obj) });
    }
  }
  const prev = { document: globalThis.document, location: globalThis.location, WebSocket: globalThis.WebSocket };
  const restore = (name, value) => {
    if (value === undefined) delete globalThis[name];
    else globalThis[name] = value;
  };
  globalThis.document = { querySelector: (sel) => els[sel] };
  globalThis.location = { search: "", origin: "http://127.0.0.1:8787" };
  globalThis.WebSocket = FakeWebSocket;
  try {
    await import(`data:text/javascript,${encodeURIComponent(`${viewerSnippet()}\n// regression run ${runNo}\n`)}`);
  } finally {
    restore("document", prev.document);
    restore("location", prev.location);
    restore("WebSocket", prev.WebSocket);
  }
  assert.ok(socket, "viewer snippet opened a socket");
  return { statusEl, logEl, socket };
}

const initMsg = (state, scrollback = ["Synthetic room\r\n"]) => ({
  type: "init",
  init: { state, mask: "none", scrollback, last_seq: 1, meta: {}, gmcp_latest: {}, recent_agent: [] },
});

test("custom viewer shows live (not connecting) for a late joiner, then keeps it on output (PRIOR 4)", async () => {
  const v = await runViewer();
  assert.equal(v.statusEl.textContent, "connecting");
  v.socket.message(initMsg("live"));
  assert.equal(v.statusEl.textContent, "live");
  assert.match(v.logEl.textContent, /Synthetic room/);
  v.socket.message({ type: "frame", frame: { seq: 2, code: "o", data: "More synthetic\r\n" } });
  assert.match(v.logEl.textContent, /More synthetic/);
  assert.equal(v.statusEl.textContent, "live");
});

test("custom viewer shows ended (not connecting) when joining an ended stream (PRIOR 4)", async () => {
  const v = await runViewer();
  v.socket.message(initMsg("ended"));
  assert.equal(v.statusEl.textContent, "ended");
  assert.match(v.logEl.textContent, /Synthetic room/);
});

test("custom viewer shows ended after an exit frame (PRIOR 4, same state path)", async () => {
  const v = await runViewer();
  v.socket.message(initMsg("live"));
  assert.equal(v.statusEl.textContent, "live");
  v.socket.message({ type: "frame", frame: { seq: 2, code: "x", data: { reason: "stopped" } } });
  assert.equal(v.statusEl.textContent, "ended");
});
