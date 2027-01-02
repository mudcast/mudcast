import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const read = (p) => readFileSync(join(root, p), "utf8");
const content = "apps/docs/src/content/docs";
const pages = readdirSync(join(root, content), { recursive: true }).filter((p) => /\.mdx?$/.test(p)).map((p) => `${content}/${p}`);
const all = ["README.md", "ROADMAP.md", "docs/ACCEPTANCE.md", "docs/PUBLIC-OPENING.md", "SECURITY.md", "CONTRIBUTING.md", "CODE_OF_CONDUCT.md", "deploy/README.md", "docs/ACCESSIBILITY.md", "docs/AT-WALKTHROUGH.md", "docs/SCREEN-READER-FEEDBACK.md", "docs/COMPATIBILITY.md", "docs/PREDEPLOY.md", "docs/LAUNCH.md", "docs/spec/MCSP-v0.2.md", "apps/docs/public/llms.txt", ...pages];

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

test("web bridge guide embeds the tested example verbatim and stays linked", async () => {
  const guideFile = `${content}/guides/web-bridge.md`;
  const guide = read(guideFile);
  const code = jsBlocks(guideFile).find((c) => c.includes("createBridge"));
  assert.ok(code, "guide has a bridge example");
  assert.equal(code.trimEnd(), read("examples/web-bridge/bridge.mjs").trimEnd(), "guide example matches the tested file");
  const bridge = await import("../examples/web-bridge/bridge.mjs");
  assert.equal(typeof bridge.createBridge, "function");
  assert.throws(() => bridge.createBridge({ hubUrl: "https://hub.example" }), /loopback/);
  for (const surface of [
    "node examples/web-bridge/bridge.mjs",
    "node --test examples/web-bridge/bridge.test.mjs",
    "node --test examples/web-bridge/bridge.hub.test.mjs",
    "npm install --offline",
    "effectiveDelaySec",
    "confirmed: false",
  ]) assert.ok(guide.includes(surface), surface);
  assert.match(guide, /Do not run `npm install @mudcast\/client`/, "bare registry install is warned against (private package)");
  // Final-cleanup regressions: review must never be described as starting,
  // Route B runs its own saved copy, and the Unbound production path is
  // documented as SDK-over-HTTPS with upstream filtering while the
  // example itself stays loopback-only (asserted above via createBridge).
  assert.doesNotMatch(guide, /Review performs no hub request and goes live on its own/, "review does NOT start streaming");
  assert.match(guide, /Review performs no hub request and does \*\*not\*\* go live on its own/);
  assert.match(guide, /node bridge\.mjs/, "Route B runs the saved copy from the project folder");
  for (const surface of ["Real deployment path: Dark Pawns Unbound over HTTPS", "filtering upstream", "One chosen main only", "`MUDcastBroadcaster`", "Electron main process", "never listen on `bridge.server`"]) assert.ok(guide.includes(surface), surface);
  assert.doesNotMatch(guide, /\n3\. \*\*The hub holds/, "picture list has no duplicate step 3");
  assert.doesNotMatch(guide, /bridge\.cast/, "guide and example never expose a raw caster bypass");
  assert.match(code, /JSON\.stringify\(controlCapability\)/, "custom capability is JSON-encoded for the page script");
  assert.match(code, /replace\('__CONTROL_CAPABILITY__', \(\) => safeCapability\)/, "capability placeholder uses a function replacer");
  assert.match(read(`${content}/guides/custom-client.md`), /guides\/web-bridge\//);
  assert.match(read("README.md"), /guides\/web-bridge\.md/);
  assert.match(read("skills/mudcast-integration/SKILL.md"), /web-bridge\.md/);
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

// The spoken replies the guides quote are checked in guides.browser.test.mjs.
test("volunteer guides match the demo's length, controls and lack of AI", () => {
  const script = read("apps/web/src/lib/demo.ts");
  const view = read("apps/web/src/lib/components/DemoView.svelte");
  const player = read("packages/player/mudcast-player.js");
  const seconds = Number(script.match(/DEMO_DURATION_MS = ([\d_]+)/)[1].replaceAll("_", "")) / 1000;
  assert.match(script, /recent_agent: \[\]/);
  assert.doesNotMatch(script, /push\([^\n]*"a"/, "the script sends no AI decisions");
  const hosted = read("docs/AT-WALKTHROUGH.md").split("## Local developer fallback")[0];
  for (const [name, text] of [["walkthrough", hosted], ["feedback", read("docs/SCREEN-READER-FEEDBACK.md")]]) {
    const guide = text.replace(/\s+/g, " ");
    assert.ok(guide.includes(`lasts ${seconds} seconds`), `${name}: demo length`);
    assert.match(guide, /does not repeat by itself/, name);
    assert.doesNotMatch(guide, /\bloops?\b|rejoin|latest decision/i, `${name}: the demo neither loops nor has AI`);
    assert.match(guide, /this demo has no AI/i, name);
    for (const label of ["Start demo", "Restart demo", "Replay demo"]) {
      assert.ok(view.includes(`"${label}"`), `page: ${label}`);
      assert.ok(guide.includes(`**${label}**`), `${name}: ${label}`);
    }
    for (const label of ["Demo MUD terminal output", "Screen-reader speech mode", "Close shortcuts dialog", "Speak Room", "Speak Vitals", "Speak AI", "Catch up", "All lines", "Rooms & Highlights"]) {
      assert.ok(player.replaceAll("&amp;", "&").includes(label), `player: ${label}`);
      assert.ok(guide.includes(`**${label}**`), `${name}: ${label}`);
    }
  }
});

test("listing guide states the operator review gate (B4)", () => {
  const guide = read(`${content}/guides/mud-admins.md`);
  assert.match(guide, /pending/, "submission is filed pending");
  assert.match(guide, /only after a hub operator lists it/, "operator listing publishes");
  assert.doesNotMatch(guide, /once the check passes, your MUD appears in the directory/, "verify alone must not promise publication");
});

test("wire field and CORS claims match the hub", () => {
  assert.ok(read("sdk/go/protocol.go").includes('json:"gmcp_latest"'));
  for (const file of all) assert.doesNotMatch(read(file), /gmcp_published/, file);
  assert.doesNotMatch(read(`${content}/dev-kit/badges.mdx`), /with `Access-Control-Allow-Origin: \*`/);
});

test("block retention in the notices and the runbook matches the hub", () => {
  const [, days] = read("internal/hub/blocks.go").match(/BlockRetention\s*=\s*(\d+)\s*\*\s*24\s*\*\s*time\.Hour/);
  assert.equal(Number(days) * 24 * 3600_000, 90 * 24 * 3600_000, "the launch decision fixes 90 days");
  const readme = read("deploy/README.md");
  assert.ok(readme.includes(`**${days} days after**`), "runbook states the retention");
  for (const surface of ["ttl=", "state=lifted", "state=expired", "purge_at", "blocks_retained"]) assert.ok(readme.includes(surface), surface);
  assert.match(read(`${content}/privacy.md`), new RegExp(`kept for ${days} days and deleted automatically`), "privacy notice states the retention");
  assert.match(read(`${content}/terms.md`), new RegExp(`ended block for ${days} days and then deletes it automatically`), "terms state the retention");
  // A block in force is never purged, and nothing may promise a record outlives the retention.
  for (const file of [`${content}/privacy.md`, `${content}/terms.md`])
    assert.doesNotMatch(read(file), /Until lifted\|/ , `${file}: no unbounded block retention`);
});

test("rollback guard: runbook, hub format version and tool agree", () => {
  const readme = read("deploy/README.md");
  assert.match(readme, /^### Rollback guard: returning to an older release$/m, "runbook section");
  for (const surface of ["rollback_guard.py plan", "rollback_guard.py apply", "rollback_guard.py restore", "rollback_guard.py verify", "--accept-ttl-blocks", "--on-conflict", "LIFT BY HAND"])
    assert.ok(readme.includes(surface), surface);
  // The hub writes version 2 and still reads 1; the runbook states both, and the tool knows the same numbers.
  const blocks = read("internal/hub/blocks.go");
  assert.match(blocks, /blockStoreVersion\s*=\s*2\b/, "hub writes blocks.json version 2");
  assert.match(blocks, /legacyBlockStoreVersion\s*=\s*1\b/, "hub still loads version 1");
  assert.ok(readme.includes('`{"version":2,"blocks":[…],"lifted":[…]}`'), "runbook shows the version 2 shape");
  assert.ok(readme.includes('`{"version":1,"blocks":[…]}`'), "runbook names the version 1 shape");
  const tool = read("deploy/rollback/rollback_guard.py");
  assert.match(tool, /BLOCKS_VERSION = 2\b/);
  assert.match(tool, /LEGACY_BLOCKS_VERSION = 1\b/);
  for (const command of ["plan", "apply", "restore", "verify"]) assert.match(tool, new RegExp(`def cmd_${command}\\(`), command);
  // Every rollback procedure points at the guard before an older binary starts.
  for (const file of ["docs/PREDEPLOY.md", "docs/RELEASE.md"]) assert.ok(read(file).includes("rollback_guard.py"), `${file} names the tool`);
  assert.match(read("docs/PREDEPLOY.md"), /An older binary is started on this release's data directory only through the rollback launcher/);
  // The quarantine is an operator-held copy: the runbook says the hub never purges it.
  assert.ok(readme.includes("**not purged by the hub**"));
  assert.ok(read("docs/DATA-INVENTORY.md").includes("rollback-guard/<stamp>/"), "inventory lists the quarantine directory");
});

test("rollback guard: pending and hidden listings are quarantined, never published, never a decision", () => {
  const readme = read("deploy/README.md");
  const tool = read("deploy/rollback/rollback_guard.py");
  // Fail closed: the tool takes every not-listed record out and has no flag to leave one in place.
  assert.match(tool, /if rec\.get\("status"\) != "listed":\s*self\.not_listed_records\.append/, "every record but an explicit listed one is quarantined");
  assert.match(tool, /manifest\["listings"\]\.append\(\{"slug": slug, "record": rec\}\)/, "verbatim with its slug");
  assert.doesNotMatch(tool, /accept[-_]listing[-_]status/, "no flag accepts publication");
  assert.match(tool, /if slug in new_muds:\s*continue\s+new_muds\[slug\] = record/, "restore puts a listing back verbatim only where the slug is absent");
  assert.match(tool, /rehearsal with the real previous binary/i, "the tool's docstring points at the real-binary rehearsal");
  for (const surface of ["--accept-ttl-blocks"]) assert.ok(readme.includes(surface), surface);
  assert.doesNotMatch(readme.split("#### Rehearsal with the real previous binary")[0], /--accept-listing-status\b(?!`? is refused)/,
    "the runbook no longer offers a flag to accept publication (only says the old one is refused)");
  assert.match(readme, /^\| Pending or hidden listing[^\n]*\| Moved to the quarantine, verbatim[^\n]*\*\*No decision: fail closed\.\*\*/m, "runbook table row");
  assert.match(readme, /^#### Rehearsal with the real previous binary$/m, "runbook has the real-binary rehearsal");
  assert.match(readme, /\*\*actual previous `mudcast-server` binary\*\*/, "the runbook names the real binary as the signoff requirement");
  assert.match(readme, /What the real run adds over the model, and what it still does not prove/);
  assert.match(read("docs/PREDEPLOY.md"), /no pending or hidden listing is in its directory, badge or `\/m\/<slug>`\*\*\s*\(they are quarantined, not decided on\)/);
  assert.match(read("docs/PREDEPLOY.md"), /Rehearsal with the real previous binary/);
});

test("clip retention: unlisted clips are swept and counted, never named", () => {
  const ops = read("internal/hub/clip_ops.go");
  const store = read("internal/directory/store.go");
  const inventory = read("docs/DATA-INVENTORY.md");
  // The sweep reads the inventory (every record), not the public list; the inventory is never a listing.
  assert.match(ops, /clips, err := h\.directory\.ListAllClips\(\)/, "enforceClipLimits runs over ListAllClips");
  assert.doesNotMatch(ops, /ListClips\("", 0\)/, "the public list is not what retention reads");
  assert.match(store, /func \(s \*FileStore\) ListAllClips\(\)/);
  assert.match(store, /ListAllClips returns every clip record, unlisted included/);
  // The journal never carries an unlisted clip's id or path.
  assert.match(ops, /could not delete an unlisted clip: %v", pathFreeError\(err\)\)/);
  assert.match(ops, /could not delete an unlisted orphan clip file: %v", pathFreeError\(err\)\)/);
  assert.match(ops, /func pathFreeError\(err error\) error/);
  assert.doesNotMatch(ops, /retention evicted[^\n]*unlisted\)/, "no visibility breakdown in the eviction line");
  assert.match(inventory, /\*\*Unlisted clips are swept and counted the same way\*\*/);
});

test("rollback launcher: the older binary starts only through it, -read-only is required for the previous release, and no doc claims a refusal that binary does not make", () => {
  const launcher = read("deploy/rollback/rollback_launch.py");
  const policy = JSON.parse(read("deploy/rollback/older-releases.json"));
  const readme = read("deploy/README.md");
  const rollbackReadme = read("deploy/rollback/README.md");
  const guard = read("deploy/rollback/rollback_guard.py");
  // The policy pins the rehearsed previous binary (NOTES/HANDOFF-LOCAL.md §29) with -read-only required.
  const previous = "d665a32573929a2be41024d7b9b671a608056e163b38377d34dece32ffcd92f1";
  assert.equal(policy.format, 1);
  assert.ok(policy.releases[previous], "the rehearsed previous binary is in the policy");
  assert.equal(policy.releases[previous].read_only, true);
  assert.equal(policy.releases[previous].full_stop, false);
  assert.ok(policy.releases[previous].evidence, "the policy entry points at its rehearsal evidence");
  assert.ok(policy.releases[previous].rehearsed);
  // The launcher: the policy beside it (no flag to look elsewhere), -read-only in effect under Go's last-one-wins
  // parsing, the quarantine, the live shape, then exec in place of itself.
  assert.match(launcher, /POLICY_FILENAME = "older-releases\.json"/);
  assert.doesNotMatch(launcher, /--policy|--now/, "no flag points the launcher at another policy or another clock");
  assert.match(launcher, /def read_only_in_effect\(server_args\)/);
  assert.match(launcher, /READ_ONLY_FLAG \+ "=false"/, "a negated -read-only counts as off");
  assert.match(launcher, /os\.execv\(binary, \[binary\] \+ server_args\)/, "the launcher replaces itself with the binary");
  for (const fn of ["check_binary", "check_policy", "check_data_dir_arg", "pick_quarantine", "check_live_data"])
    assert.match(launcher, new RegExp(`def ${fn}\\(`), fn);
  for (const refusal of ["not a rehearsed older release", "an unfinished apply exists", "restored already", "not in the shape apply leaves it", "-read-only is not in effect", "never started"])
    assert.ok(launcher.includes(refusal), refusal);
  assert.match(launcher, /basename\(path\) != "mudcast-server"/, "the binary must carry the name the guard's running-hub check knows");
  // The guard: a status-less record is in shape after apply (the older release strips the key), and apply records
  // a manifest even when there is nothing to take out, so the launcher's rule has no exception.
  assert.match(guard, /def launch_hazards\(/);
  assert.match(guard, /"status" in rec and rec\.get\("status"\) != "listed"/);
  assert.match(guard, /def standing_quarantines\(/);
  assert.match(guard, /"nothing_held": True/);
  assert.match(guard, /rollback_launch\.py/, "the guard's docstring names the launcher as the gate");
  // Runbooks: the launcher is how the older binary starts; the drop-in ships; exit codes agree (F3: 3, not 2).
  assert.match(readme, /^#### Rollback launcher$/m, "runbook has the launcher section");
  assert.match(readme, /rollback_launch\.py --data-dir \/var\/lib\/mudcast \\\n    --binary \/opt\/mudcast\/previous\/mudcast-server --check/);
  for (const surface of ["older-releases.json", "deploy/rollback/rollback.conf", "refuses nothing", "systemd-analyze verify"])
    assert.ok(readme.includes(surface), surface);
  for (const file of ["docs/PREDEPLOY.md", "docs/RELEASE.md", "docs/DATA-INVENTORY.md"]) assert.ok(read(file).includes("rollback_launch.py"), `${file} names the launcher`);
  assert.match(read("docs/PREDEPLOY.md"), /a blocked broadcaster can publish nothing and announce nothing/);
  assert.match(read("docs/PREDEPLOY.md"), /An older binary is started on this release's data directory only through the rollback launcher/);
  const conf = read("deploy/rollback/rollback.conf");
  assert.match(conf, /^ExecStart=$/m, "the drop-in clears the direct ExecStart first");
  assert.match(conf, /^ExecStart=\/usr\/bin\/python3 -I \/opt\/mudcast\/deploy\/rollback\/rollback_launch\.py/m);
  assert.match(conf, /\n\s+-read-only\n/m, "the drop-in passes -read-only");
  assert.match(conf, /^StartLimitBurst=3$/m, "a refused launch is not retried forever");
  for (const [file, name] of [[readme, "deploy/README.md"], [rollbackReadme, "deploy/rollback/README.md"], [guard, "rollback_guard.py"]])
    assert.match(file, /3\*{0,2} apply needed or a\s+decision\s+outstanding/, `${name}: exit 3 for a decision`);
  // F1/F2: nowhere is the previous binary said to refuse version 2, to enforce blocks, or to be the reminder.
  for (const file of ["docs/PREDEPLOY.md", "docs/RELEASE.md", "docs/DATA-INVENTORY.md", "deploy/README.md", "deploy/rollback/README.md", "deploy/rollback/rollback_guard.py"]) {
    const text = read(file);
    assert.doesNotMatch(text, /refuses to start`?\s+on this file/i, `${file}: no "refuses to start" claim`);
    assert.doesNotMatch(text, /not the operator's memory/i, `${file}: the refusal is not "what must trigger apply"`);
    assert.doesNotMatch(text, /which is what stops an older binary from starting/i, file);
    assert.doesNotMatch(text, /refuses the version 2 `blocks\.json` outright, which is the reminder/i, file);
    assert.doesNotMatch(text, /That refusal is the reminder/i, file);
  }
  // The rehearsal script performs the launcher's refusals and the blocked-actor matrix on the real binary.
  const rehearsal = read("NOTES/rollback_rehearsal.py");
  for (const phase of ["P4d", "P4e", "P6a"]) assert.ok(rehearsal.includes(phase), phase);
  assert.match(rehearsal, /via_launcher=/, "the previous binary is started through the launcher in the rehearsal");
  assert.match(rehearsal, /blocked_actor_matrix/, "the blocked actor's every path is probed");
  assert.match(rehearsal, /def ws_ingest\(/, "the WebSocket ingest path is probed, not just batch");
});

test("hosted privacy retention and identity claims match measured code defaults", () => {
  const minutes = (file, name) => {
    const m = read(file).match(new RegExp(`${name}\\s*=\\s*(\\d+(?:\\s*\\*\\s*\\d+)?)\\s*\\*\\s*(time\\.(?:Second|Minute|Hour))`));
    assert.ok(m, `${file}: ${name} found`);
    const n = m[1].split("*").reduce((a, b) => a * Number(b), 1);
    return m[2].endsWith("Second") ? n / 60 : m[2].endsWith("Hour") ? n * 60 : n;
  };
  assert.equal(minutes("internal/hub/hub.go", "DefaultEndedStreamTTL"), 15, "ended viewerless streams: 15 min");
  assert.equal(minutes("internal/hub/http.go", "ipRateIdleTTL"), 15, "idle IP eviction: 15 min, both maps");
  assert.equal(minutes("internal/hub/pairing.go", "deviceCodeTTL"), 5, "pairing: 5 min");
  assert.equal(minutes("internal/hub/pairing.go", "ingestTokenTTL"), 24 * 60, "ingest token: 24 h");
  assert.equal(minutes("internal/auth/oauth.go", "DefaultSessionTTL"), 24 * 60, "session: 24 h");
  assert.equal(minutes("internal/hub/clip_ops.go", "defaultClipTTL"), 30 * 24 * 60, "opt-in clips: 30 days");

  const privacy = read(`${content}/privacy.md`);
  for (const stale of [/Code default is 1 hour/, /prunes >5 min only/, /pending change/, /`openid profile`/, /`read:user`/, /avatar kept only as/, /signed-in user's avatar \*\*directly from/])
    assert.doesNotMatch(privacy, stale, `privacy.md stale claim: ${stale}`);
  assert.match(privacy, /evicted after\s+\*\*15 minutes\*\* in both limiter maps/, "privacy states 15-min idle eviction");
  assert.match(privacy, /Dropped after \*\*15 minutes\*\*/, "privacy states 15-min ended-stream retention");

  const inventory = read("docs/DATA-INVENTORY.md");
  for (const stale of [/Pending change/, /pruned \*\*only\*\* when/, /until ended \+ 1 h/, /scopes are `openid profile`/])
    assert.doesNotMatch(inventory, stale, `DATA-INVENTORY stale claim: ${stale}`);
  assert.match(inventory, /ipRateIdleTTL.*15 min.*both maps/, "inventory states the 15-min idle sweep");

  for (const [file, stale] of [
    ["docs/PREDEPLOY.md", /dropped after 1 h in code|pruned only past 5 idle minutes/],
    ["deploy/README.md", /requests only `openid profile`|dropped after 1 h in code|pruned only past 5 idle minutes/],
  ])
    assert.doesNotMatch(read(file), stale, `${file} stale measured-default claim`);

  // The shipped env example must not disable clip ageing (0 = no TTL expiry).
  for (const line of read("deploy/mudcast.env.example").split("\n")) {
    const active = line.trim();
    if (active && !active.startsWith("#")) assert.doesNotMatch(active, /^MUDCAST_CLIP_TTL_HOURS=0$/, "env example must not disable clip expiry");
  }

  // After-deploy verification: served-page injection counts + DNS-only Search Console.
  const predeploy = read("docs/PREDEPLOY.md");
  assert.match(predeploy, /After deploy: no provider-injected scripts/, "predeploy names the after-deploy check");
  assert.match(predeploy, /dig \+short TXT/, "Search Console verified by DNS TXT only");
  assert.match(predeploy, /google-site-verification/, "no HTML verification tag");
  assert.match(read("deploy/README.md"), /After deploy: no provider-injected scripts/, "runbook points at the after-deploy check");
});

test("data inventory body matches measured identity, avatar and log-redaction code (REVIEW-LOCAL D1)", () => {
  const inventory = read("docs/DATA-INVENTORY.md");
  // Case-insensitive stale variants that the earlier capital-P-only check missed.
  for (const stale of [
    /pending code change/i,
    /dropped after \*\*1 h\*\*/,
    /as `subject` in `GET \/auth\/me`/,
    /user: \{provider, subject, handle/,
    /browser fetches their avatar/i,
    /fetches their avatar/i,
    /print `Target` verbatim/,
    /which is why provider avatars/,
    /reveals provider, provider account id \(`subject`\), handle, display name and avatar URL/,
    /operator socket, block log lines\)/,
    /incl\. operator notes and principal block targets/,
    /\(include principal target\/note\/reviewer/,
  ])
    assert.doesNotMatch(inventory, stale, `DATA-INVENTORY stale claim: ${stale}`);
  // Positive claims must match internal/auth and internal/hub code.
  assert.match(inventory, /dropped after \*\*15 min\*\* \(`DefaultEndedStreamTTL = 15 min`/, "inventory §4.2 states 15-min ended retention");
  assert.match(inventory, /`GET \/auth\/me` returns only .*`user` = `\{provider, handle\}`/, "§2 /auth/me shape");
  assert.match(inventory, /user: \{provider, handle\}\}.*only — no `subject`/, "§11 /auth/me shape");
  assert.match(inventory, /RedactLogTarget/, "block logs use RedactLogTarget");
  assert.match(inventory, /principal:<12 hex>/, "redacted principal digest in logs");
  assert.match(inventory, /account:<12 hex>/, "redacted account digest in logs");
  assert.match(inventory, /\*\*None\*\* — no remote profile image is requested/, "no Provider CDN avatar fetch");
  assert.match(inventory, /local initials/, "local initials avatar");
  assert.match(inventory, /`\{provider, subject, handle\}` on minted cookies/, "minted cookie schema");
  assert.match(inventory, /always empty and `omitempty`-omitted/, "minted cookies omit display_name/avatar_url");
});

test("hosted privacy decisions: email subtask complete, operator/age/appeals aligned, B5 stays open", () => {
  const decisions = read("docs/LAUNCH-DECISIONS.md");
  const privacy = read(`${content}/privacy.md`);
  const terms = read(`${content}/terms.md`);
  for (const [name, text] of [["LAUNCH-DECISIONS.md", decisions], ["privacy.md", privacy], ["terms.md", terms]]) {
    assert.match(text, /Zach Greene/, `${name}: Zach Greene`);
    assert.match(text, /South Carolina/, `${name}: South Carolina`);
    assert.match(text, /13\+|13 or older/, `${name}: 13+ (or higher local age)`);
    assert.match(text, /7 days/, `${name}: acknowledge in 7 days`);
    assert.match(text, /30 days/, `${name}: resolve in 30 days`);
  }
  assert.match(privacy, /decided by a human|handled by a human|human appeals|Appeals are by email and decided by a human/, "privacy: human appeals");
  assert.match(terms, /appeals are decided by a\s+human/, "terms: human appeals");
  assert.match(decisions, /human appeals by email/, "decisions: human appeals");
  // Proposed hosted configuration must stay distinguished from measured hub-code defaults.
  assert.match(decisions, /operations items below remain proposed hosted configuration/, "decisions distinguish proposed ops from measured defaults");
  assert.match(read("docs/DATA-INVENTORY.md"), /proposed hosted operations, not in repo code/, "inventory distinguishes proposed ops");
  // B5 email-delivery subtask: operator-confirmed 2027-01-01, complete; stale "still pending" claims are gone from current-status prose.
  const delivered = /operator confirmed on\s+2027-01-01 that a test message[\s\S]{0,80}?reached the intended inbox/;
  for (const [name, text] of [["LAUNCH-DECISIONS.md", decisions], ["privacy.md", privacy], ["docs/DATA-INVENTORY.md", read("docs/DATA-INVENTORY.md")], ["docs/LAUNCH.md", read("docs/LAUNCH.md")], ["docs/PREDEPLOY.md", read("docs/PREDEPLOY.md")], ["docs/PUBLIC-OPENING.md", read("docs/PUBLIC-OPENING.md")]])
    assert.match(text, delivered, `${name}: delivery subtask complete (2027-01-01)`);
  for (const [name, text] of [["LAUNCH-DECISIONS.md", decisions], ["privacy.md", privacy], ["docs/DATA-INVENTORY.md", read("docs/DATA-INVENTORY.md")]])
    assert.doesNotMatch(text, /end-to-end delivery test still pending|still needs an external test message|Forwarding end-to-end delivery untested|has not been tested in this review/, `${name}: no stale pending-delivery claim`);
  assert.doesNotMatch(privacy, /never outlives that window in memory/, "privacy: idle-sweep wording is exact");
  assert.match(privacy, /removed at the next sweep after that\s+threshold/, "privacy: sweep-after-threshold wording");
  // ACCEPTANCE current-status B5 prose (scoped, so the annotated historical evidence row does not trip this).
  const acceptance = read("docs/ACCEPTANCE.md");
  const lines = acceptance.split("\n");
  const b5 = lines.find((l) => l.startsWith("- **B5 (trust and operations):**")) ?? "";
  const b5Checklist = lines.find((l) => l.startsWith("- [ ] **B5 · Trust and operations.**")) ?? "";
  const nextAction1 = lines.find((l) => l.startsWith("1. Pin the combined candidate:")) ?? "";
  assert.ok(b5 && b5Checklist && nextAction1, "ACCEPTANCE B5 bullet, checklist and Next action 1 found");
  for (const [name, text] of [["B5 bullet", b5], ["B5 checklist", b5Checklist], ["Next action 1", nextAction1]]) {
    assert.match(text, /Zach Greene, South Carolina, USA/, `${name}: approved operator`);
    assert.match(text, /test message to `privacy@mudcast\.org` reached the intended inbox/, `${name}: delivery complete`);
    assert.doesNotMatch(text, /currently pending confirmation|operator name is pending|notice name\/DRAFT alignment|operator public\/legal name, aligning/, `${name}: no stale operator-name claim`);
  }
  assert.match(b5, /B5 stays open/, "B5 itself stays open");
  assert.match(b5, /private reporting.*separate gate|separate gate.*private reporting/, "B5: private reporting kept separate");
  assert.match(nextAction1, /private reporting remains a separate B5 item/, "Next action: private reporting separate");
  assert.doesNotMatch(b5 + nextAction1, /external email receipt test, log-retention/, "Next action: no stale email-test item");
  // Historical evidence row is annotated superseded, not silently rewritten.
  assert.match(acceptance, /Superseded in part \(historical row/, "historical row 213 annotated");
  assert.match(acceptance, /operator-name sub-clause is superseded/, "historical operator-name annotation");
  assert.match(acceptance, /external-email sub-clause is superseded/, "historical email annotation");
});
