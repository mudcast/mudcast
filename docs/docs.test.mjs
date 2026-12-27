import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const read = (p) => readFileSync(join(root, p), "utf8");
const content = "apps/docs/src/content/docs";
const pages = readdirSync(join(root, content), { recursive: true }).filter((p) => /\.mdx?$/.test(p)).map((p) => `${content}/${p}`);
const all = ["README.md", "ROADMAP.md", "SECURITY.md", "CONTRIBUTING.md", "CODE_OF_CONDUCT.md", "deploy/README.md", "docs/ACCESSIBILITY.md", "docs/COMPATIBILITY.md", "docs/PREDEPLOY.md", "docs/LAUNCH.md", "docs/spec/MCSP-v0.2.md", "apps/docs/public/llms.txt", ...pages];

test("relative Markdown links resolve", () => {
  for (const file of all)
    for (const [, link] of read(file).matchAll(/\]\((?!https?:|#|\/|mailto:)([^)#\s]+)/g))
      assert.ok(existsSync(join(root, dirname(file), link)), `${file}: ${link}`);
});

test("player embeds use observed attributes", () => {
  const observed = read("packages/player/mudcast-player.js").match(/observedAttributes = \[([^\]]*)\]/)[1];
  for (const file of all)
    for (const [, attrs] of read(file).matchAll(/<mudcast-player\s+([^<>]*=[^<>]*)>/g))
      for (const [, name] of attrs.matchAll(/([\w-]+)=/g)) assert.ok(observed.includes(`"${name}"`), `${file}: ${name}`);
});

test("proxy flags, defaults and pairing steps match the CLI", () => {
  const src = read("cmd/mudcast/main.go") + read("cmd/mudcast/proxy.go");
  const guide = read(`${content}/guides/go-live.md`);
  for (const [, flag] of guide.matchAll(/^\| `--([\w-]+)`/gm)) assert.ok(src.includes(`"${flag}"`), flag);
  for (const name of ["defaultListenAddr", "defaultHubURL", "defaultDelaySec", "defaultEncoding"]) {
    const value = src.match(new RegExp(`${name}\\s*=\\s*"?([^"\\n]+)`))[1].trim();
    assert.ok(guide.includes(`\`${value}\``), `${name}=${value}`);
  }
  assert.doesNotMatch(guide, /`##live`[^\n]*mc confirm/);
  assert.doesNotMatch(read(`${content}/reference/accessibility.md`), /127\.0\.0\.1:4000/);
});

const jsBlocks = (file) => [...read(file).matchAll(/^```js\n([\s\S]*?)^```/gm)].map((m) => m[1]);
const customClient = `${content}/guides/custom-client.md`;

test("custom client producer needs consent and stays on loopback", async () => {
  const code = jsBlocks(customClient).find((c) => c.includes("broadcastSample"));
  const { broadcastSample } = await import(`data:text/javascript,${encodeURIComponent(code)}`);
  const sent = [];
  const fetch = async (url, init) => (sent.push({ url, init }), { ok: true, json: async () => ({ accepted: 1 }) });
  await assert.rejects(broadcastSample("http://127.0.0.1:8787", { fetch }), /consent/);
  for (const hub of ["https://hub.example", "http://127.0.0.1.example"])
    await assert.rejects(broadcastSample(hub, { consent: true, fetch }), /loopback/);
  assert.equal(sent.length, 0);
  await broadcastSample("http://127.0.0.1:8787", { consent: true, fetch });
  assert.equal(sent[0].url.href, "http://127.0.0.1:8787/v1/ingest/batch");
  assert.equal(sent[0].init.redirect, "error");
  const batch = JSON.parse(sent[0].init.body);
  assert.equal(batch.hello.meta.session_id, batch.session_id);
  assert.equal(batch.hello.meta.capabilities.verified_mud, false);
  const tags = read("sdk/go/protocol.go");
  for (const key of [...Object.keys(batch), ...Object.keys(batch.hello.meta)]) assert.ok(tags.includes(`json:"${key}`), key);
});

test("custom client viewer imports real core exports", async () => {
  const code = jsBlocks(customClient).find((c) => c.includes("MUDcastClient"));
  const core = await import("../packages/core/index.js");
  for (const name of code.match(/import \{([^}]*)\}/)[1].split(",")) assert.equal(typeof core[name.trim()], "function", name);
  assert.doesNotMatch(code, /innerHTML\s*=/);
});

test("setup pages are linked and make no publication claim", () => {
  for (const file of ["README.md", `${content}/index.mdx`, "apps/docs/public/llms.txt"])
    for (const page of ["setup", "custom-client"]) assert.match(read(file), new RegExp(`guides/${page}(\\.md|/)`), `${file}: ${page}`);
  assert.match(read(`${content}/guides/setup.md`), /only once the project announces/);
  for (const file of all) assert.doesNotMatch(read(file), /--hub https:\/\/mudcast\.org|MCSP v1(\.0)? (is )?(released|stable|frozen)/i, file);
});

const slugify = (heading) => heading
  .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
  .replace(/[`*]/g, "")
  .trim()
  .toLowerCase()
  .replace(/[^\w\s-]/g, "")
  .replace(/\s+/g, "-");

test("anchor fragments resolve to headings", () => {
  const headings = (file) => new Set(
    read(file).split("\n").filter((l) => /^#{1,6}\s/.test(l)).map((l) => slugify(l.replace(/^#{1,6}\s*/, ""))),
  );
  for (const file of all)
    for (const [, link] of read(file).matchAll(/\]\(([^)\s]+)\)/g)) {
      if (/^(https?:|mailto:|\/)/.test(link)) continue;
      const [path, frag] = link.split("#");
      if (!frag) continue;
      const target = path ? join(dirname(file), path) : file;
      assert.ok(/\.mdx?$/.test(target), `${file}: anchor in non-Markdown target ${link}`);
      assert.ok(headings(target).has(frag), `${file}: #${frag} not a heading in ${target}`);
    }
});

test("scoped docs make no withdrawn claims", () => {
  assert.doesNotMatch(read("CONTRIBUTING.md"), /Both commands above serve/, "demo is a producer only");
  assert.match(read("CONTRIBUTING.md"), /producer only/, "CONTRIBUTING.md");
  assert.match(read("README.md"), /mudcast\.org` is not launched/, "README.md");
  assert.match(read("ROADMAP.md"), /mudcast\.org` is not launched/, "ROADMAP.md");
  assert.match(read("SECURITY.md"), /repository owners/, "SECURITY.md triage ownership");
  assert.match(read("docs/COMPATIBILITY.md"), /not re-verified/, "docs/COMPATIBILITY.md");
  assert.match(read("docs/COMPATIBILITY.md"), /Do not cite/, "docs/COMPATIBILITY.md");
  assert.match(read("docs/ACCESSIBILITY.md"), /sign-off has not been completed/, "docs/ACCESSIBILITY.md");
  assert.match(read("docs/PREDEPLOY.md"), /exactly one value/, "docs/PREDEPLOY.md X-Forwarded-For");
  assert.match(read("docs/PREDEPLOY.md"), /cannot be recalled/, "docs/PREDEPLOY.md rollback");
  assert.match(read("docs/LAUNCH.md"), /not launched/, "docs/LAUNCH.md");
});

test("scoped guides match actual commands, defaults and links", () => {
  const scoped = [`${content}/guides/go-live.md`, `${content}/guides/mud-admins.md`, `${content}/guides/native-server.md`, "integrations/mudlet/README.md", "integrations/tintin/README.md"];
  const proxyHelp = read("cmd/mudcast/proxy.go");
  const proxyCmds = [...new Set([...proxyHelp.matchAll(/"  ##(\w+)/g)].map((m) => m[1]))];
  const goLive = read(scoped[0]), mudlet = read(scoped[3]), tintin = read(scoped[4]);
  for (const c of proxyCmds) {
    assert.ok(goLive.includes(`##${c}`), `go-live ##${c}`);
    assert.ok(tintin.includes(`##${c}`), `tintin ##${c}`);
  }
  const lua = read("integrations/mudlet/src/mudcast.lua");
  for (const [, c] of lua.matchAll(/^\s+mc (\w+)\b/gm)) assert.ok(mudlet.includes(`mc ${c}`), `mudlet mc ${c}`);
  for (const c of ["live", "confirm", "preview", "stop", "revoke", "panic", "clip"]) assert.ok(goLive.includes(`mc ${c}`), `go-live mc ${c}`);
  assert.match(goLive, /mudcast rehearsal/); assert.match(goLive, /SAFE|safe preview|Safe preview/i); assert.match(tintin, /mudcast rehearsal/);
  assert.doesNotMatch(goLive, /go build -o mudcast/); assert.doesNotMatch(tintin, /go run \.\/cmd\/mudcast/);
  for (const f of [goLive, tintin]) assert.doesNotMatch(f, /--?hub https:\/\/mudcast\.org/);
  assert.doesNotMatch(read(scoped[1]), /https:\/\/mudcast\.org\//);
  assert.match(read(scoped[2]), /examples\/native\/capture\.go/); assert.match(tintin, /mcrehearsal/); assert.match(tintin, /no `mcrevoke` alias/);
  const headingsOf = (p) => new Set(read(p).split("\n").filter((l) => /^#{1,6}\s/.test(l)).map((l) => slugify(l.replace(/^#{1,6}\s*/, ""))));
  for (const file of scoped.slice(0, 3))
    for (const [, link] of read(file).matchAll(/\]\((\/docs\/[^)\s]+)\)/g)) {
    const [path, frag] = link.split("#");
      const base = `${content}/${path.slice("/docs/".length)}`.replace(/\/$/, "");
      const target = existsSync(`${base}.md`) ? `${base}.md` : `${base}.mdx`;
      assert.ok(existsSync(join(root, target)), `${file}: ${link}`);
      if (frag) assert.ok(headingsOf(target).has(frag), `${file}: #${frag} in ${target}`);
    }
});

test("wire field and CORS claims match the hub", () => {
  assert.ok(read("sdk/go/protocol.go").includes('json:"gmcp_latest"'));
  for (const file of all) assert.doesNotMatch(read(file), /gmcp_published/, file);
  assert.doesNotMatch(read(`${content}/dev-kit/badges.mdx`), /with `Access-Control-Allow-Origin: \*`/);
});
