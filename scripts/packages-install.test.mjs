// Run with: node --test scripts/packages-install.test.mjs  (synthetic, offline)
//
// Q2-05: @mudcast/core and @mudcast/player tarballs pack and install offline
// with an empty npm cache/userconfig, and the installed packages import by
// their bare specifiers. Complements (does not duplicate) the CLI/client
// tarball installs in scripts/stage-downloads.mjs `verifyInstall`, which
// never imports what it installs and never covers these two packages.
//
// Bare-import fallback: packages/player/mudcast-player.js first tries the
// sibling ../core/index.js, then the bare "@mudcast/core" specifier. Only the
// sibling path was exercised before; here an isolated copy with no sibling
// must load through the bare specifier, and a copy with no core anywhere
// must fail naming "@mudcast/core" (proving the fallback branch ran).
//
// Q5-03/Q2-06: the installed player, loaded cross-origin in a real browser
// through an import map (page on one loopback origin, packages on another),
// upgrades <mudcast-player>. Skips without a browser unless
// REQUIRE_BROWSER=1, in which case it fails instead (see browser-gate.mjs).
//
// Zero-build is asserted, not assumed: tarballs must contain the plain
// source files the package.json exports point at, and no dist/ build output.
import { describe, it, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync, execFile } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync, copyFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { homedir, tmpdir } from 'node:os';
import { join, normalize, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const execFileP = promisify(execFile);
const repo = fileURLToPath(new URL('../', import.meta.url));
const requireBrowser = process.env.REQUIRE_BROWSER === '1';

function childEnv() {
  const env = { ...process.env };
  delete env.NODE_TEST_CONTEXT; // probes are plain scripts, not test files
  return env;
}

function run(bin, args, cwd, label) {
  const r = spawnSync(bin, args, {
    cwd,
    encoding: 'utf8',
    timeout: 300000,
    env: childEnv(),
  });
  assert.equal(r.status, 0, `${label ?? `${bin} ${args[0]}`} failed:\n${r.stdout ?? ''}\n${r.stderr ?? r.error?.message ?? ''}`);
  return r;
}

function tarballName(pkgDir) {
  const pkg = JSON.parse(readFileSync(join(repo, pkgDir, 'package.json'), 'utf8'));
  return { pkg, file: `${pkg.name.replace('@', '').replace('/', '-')}-${pkg.version}.tgz` };
}

let tmp;
let packs; // { core: {pkg,file,path}, player: {...} }
let project;

before(() => {
  tmp = mkdtempSync(join(tmpdir(), 'mc-pkg-install-'));
  const cache = join(tmp, 'cache');
  mkdirSync(cache, { recursive: true });
  packs = {};
  for (const [key, dir] of [['core', 'packages/core'], ['player', 'packages/player']]) {
    const { pkg, file } = tarballName(dir);
    run('npm', ['pack', '--offline', '--ignore-scripts', '--cache', cache, '--pack-destination', tmp], join(repo, dir), `npm pack ${dir}`);
    packs[key] = { pkg, file, path: join(tmp, file) };
    assert.ok(existsSync(packs[key].path), `${file} was packed`);
  }
  project = join(tmp, 'project');
  mkdirSync(project);
  writeFileSync(join(project, 'package.json'), '{"name":"synthetic-project","private":true,"type":"module"}\n');
  const emptyUserconfig = join(tmp, 'npmrc');
  writeFileSync(emptyUserconfig, '');
  run(
    'npm',
    ['install', '--offline', '--ignore-scripts', '--no-audit', '--no-fund',
      '--userconfig', emptyUserconfig, '--cache', join(tmp, 'install-cache'),
      packs.core.path, packs.player.path],
    project,
    'offline npm install of core+player tarballs',
  );
}, { timeout: 300000 });

after(() => {
  if (tmp) rmSync(tmp, { recursive: true, force: true });
});

describe('offline tarballs for @mudcast/core and @mudcast/player (Q2-05)', () => {
  it('tarballs are the zero-build sources: entry points present, no dist/ or node_modules/', () => {
    const expected = { core: 'package/index.js', player: 'package/mudcast-player.js' };
    for (const key of ['core', 'player']) {
      const listing = run('tar', ['-tzf', packs[key].path], tmp, `tar listing ${packs[key].file}`).stdout;
      const entries = listing.split('\n').filter(Boolean);
      assert.ok(entries.includes(expected[key]), `${packs[key].file} contains ${expected[key]}:\n${listing}`);
      assert.ok(entries.includes('package/package.json'), `${packs[key].file} contains package.json`);
      assert.ok(!entries.some((e) => e.includes('/dist/') || e.startsWith('package/node_modules/')), `${packs[key].file} has no build output:\n${listing}`);
      // The exports map must point at a file that is actually in the tarball.
      const target = packs[key].pkg.exports['.'].replace('./', 'package/');
      assert.ok(entries.includes(target), `${packs[key].pkg.name} exports target ${target} is packed`);
    }
  });

  it('offline install co-installs player against the packed core and both import by bare specifier', () => {
    const playerPkg = JSON.parse(readFileSync(join(project, 'node_modules/@mudcast/player/package.json'), 'utf8'));
    assert.equal(playerPkg.dependencies['@mudcast/core'], packs.core.pkg.version, 'player depends on the packed core version');
    assert.ok(existsSync(join(project, 'node_modules/@mudcast/core/index.js')), 'core installed beside player');
    writeFileSync(join(project, 'probe-imports.mjs'), `
const core = await import("@mudcast/core");
const player = await import("@mudcast/player");
console.log(JSON.stringify({
  client: typeof core.MUDcastClient,
  ansiToHtml: typeof core.ansiToHtml,
  formatAgentSpeech: typeof core.formatAgentSpeech,
  playerClass: typeof player.MUDcastPlayer,
  styles: typeof player.STYLES === "string" && player.STYLES.includes(":host"),
}));
`);
    const out = run(process.execPath, ['probe-imports.mjs'], project, 'bare imports of installed packages').stdout;
    const got = JSON.parse(out.trim().split('\n').pop());
    assert.deepEqual(got, { client: 'function', ansiToHtml: 'function', formatAgentSpeech: 'function', playerClass: 'function', styles: true });
  });

  it('bare @mudcast/core fallback loads a player copy that has no sibling core', () => {
    const isolatedDir = join(project, 'isolated-player');
    mkdirSync(isolatedDir, { recursive: true });
    copyFileSync(join(project, 'node_modules/@mudcast/player/mudcast-player.js'), join(isolatedDir, 'mudcast-player.js'));
    // The sibling the player tries first would be <project>/core/index.js.
    assert.ok(!existsSync(join(project, 'core/index.js')), 'precondition: no sibling core/index.js for the isolated copy');
    writeFileSync(join(project, 'probe-bare.mjs'), `
const m = await import("./isolated-player/mudcast-player.js");
console.log(JSON.stringify({ playerClass: typeof m.MUDcastPlayer }));
`);
    const out = run(process.execPath, ['probe-bare.mjs'], project, 'isolated player via bare fallback').stdout;
    assert.deepEqual(JSON.parse(out.trim().split('\n').pop()), { playerClass: 'function' });
  });

  it('negative control: with no core resolvable at all, the fallback fails naming @mudcast/core', () => {
    const stranded = join(tmp, 'stranded');
    mkdirSync(stranded, { recursive: true });
    copyFileSync(join(project, 'node_modules/@mudcast/player/mudcast-player.js'), join(stranded, 'mudcast-player.js'));
    writeFileSync(join(stranded, 'probe.mjs'), 'await import("./mudcast-player.js");\nconsole.log("unexpected success");\n');
    const r = spawnSync(process.execPath, ['probe.mjs'], { cwd: stranded, encoding: 'utf8', timeout: 120000, env: childEnv() });
    assert.notEqual(r.status, 0, 'player without any resolvable core must not load');
    assert.match(r.stderr, /@mudcast\/core/, 'error names the bare specifier, proving the fallback branch ran');
    assert.doesNotMatch(r.stdout, /unexpected success/);
  });
});

// --- Browser smoke on the installed packages (Q5-03/Q2-06) ------------------
// Compact browser discovery mirroring packages/player/browser.test.mjs
// (Playwright headless shell first; $CHROME_BIN overrides; probe each
// candidate because full Chrome aborts where AF_UNIX sockets are blocked).
// Test cases are not duplicated: this asserts only that the packaged,
// cross-origin, import-map-loaded player upgrades in a real DOM.
function chromeCandidates() {
  const candidates = [];
  if (process.env.CHROME_BIN) candidates.push(process.env.CHROME_BIN);
  const base = join(homedir(), '.cache', 'ms-playwright');
  let dirs = [];
  try { dirs = readdirSync(base); } catch { /* no Playwright cache */ }
  const byVersionDesc = (prefix, rest) => dirs
    .filter((d) => d.startsWith(prefix))
    .sort((a, b) => Number(b.slice(prefix.length)) - Number(a.slice(prefix.length)))
    .map((d) => join(base, d, ...rest));
  candidates.push(...byVersionDesc('chromium_headless_shell-', ['chrome-headless-shell-linux64', 'chrome-headless-shell']));
  candidates.push(...byVersionDesc('chromium-', ['chrome-linux64', 'chrome']));
  candidates.push('/usr/bin/google-chrome', '/usr/bin/google-chrome-stable', '/usr/bin/chromium', '/usr/bin/chromium-browser');
  return candidates.filter((p, i, all) => existsSync(p) && all.indexOf(p) === i);
}
const candidates = chromeCandidates();
const COMMON_FLAGS = ['--disable-gpu', '--no-sandbox', '--disable-setuid-sandbox', '--disable-dev-shm-usage', '--no-first-run', '--disable-background-networking'];
const flagsFor = (bin) => (bin.includes('headless-shell') ? COMMON_FLAGS : ['--headless=new', ...COMMON_FLAGS]);
let chromeProbe = null;
function resolveChrome() {
  if (!chromeProbe) {
    chromeProbe = (async () => {
      for (const bin of candidates) {
        const profile = mkdtempSync(join(tmpdir(), 'mc-pkg-chrome-probe-'));
        try {
          const { stdout } = await execFileP(bin, [...flagsFor(bin), `--user-data-dir=${profile}`, '--dump-dom', 'data:text/html,<p>probe-ok</p>'], { timeout: 20000, maxBuffer: 1024 * 1024 });
          if (stdout.includes('probe-ok')) return bin;
        } catch { /* try the next candidate */ } finally {
          rmSync(profile, { recursive: true, force: true, maxRetries: 3 });
        }
      }
      return null;
    })();
  }
  return chromeProbe;
}

describe('packaged player cross-origin in a browser (Q5-03/Q2-06)', {
  skip: candidates.length === 0 && !requireBrowser && 'no Chrome/Chromium (set REQUIRE_BROWSER=1 to require it)',
}, () => {
  it('import-map-loaded installed player upgrades <mudcast-player> from another origin', { timeout: 180000 }, async () => {
    const chrome = await resolveChrome();
    assert.ok(chrome, 'no Chrome/Chromium candidate could dump a DOM (CI installs headless Chromium; REQUIRE_BROWSER=1 forbids skipping)');
    // Isolated copy: no sibling core at its served location, so the browser
    // must fall back to the import-mapped bare "@mudcast/core".
    const isolatedDir = join(project, 'isolated-player');
    mkdirSync(isolatedDir, { recursive: true });
    copyFileSync(join(project, 'node_modules/@mudcast/player/mudcast-player.js'), join(isolatedDir, 'mudcast-player.js'));
    const plantedCore = join(isolatedDir, '..', 'core', 'index.js');
    assert.ok(!existsSync(plantedCore), 'precondition: no sibling core for the served isolated copy');

    const modulesRoot = join(project, 'node_modules');
    const pkgServer = createServer((req, res) => {
      try {
        const { pathname } = new URL(req.url, 'http://localhost');
        const routes = [
          ['/node_modules/@mudcast/core/', join(modulesRoot, '@mudcast/core')],
          ['/node_modules/@mudcast/player/', join(modulesRoot, '@mudcast/player')],
          ['/isolated/', isolatedDir],
        ];
        for (const [prefix, rootDir] of routes) {
          if (!pathname.startsWith(prefix)) continue;
          const file = normalize(join(rootDir, pathname.slice(prefix.length)));
          if (!file.startsWith(rootDir + sep) || !existsSync(file)) throw new Error('outside');
          res.setHeader('content-type', 'text/javascript');
          res.setHeader('access-control-allow-origin', '*'); // cross-origin module load
          return res.end(readFileSync(file));
        }
        throw new Error('no route');
      } catch {
        res.statusCode = 404;
        res.end();
      }
    });
    await new Promise((r) => pkgServer.listen(0, '127.0.0.1', r));
    const pkgOrigin = `http://127.0.0.1:${pkgServer.address().port}`;

    const pageServer = createServer((req, res) => {
      const importmap = JSON.stringify({
        imports: {
          '@mudcast/core': `${pkgOrigin}/node_modules/@mudcast/core/index.js`,
          '@mudcast/player': `${pkgOrigin}/isolated/mudcast-player.js`,
        },
      });
      res.setHeader('content-type', 'text/html');
      res.end(`<!doctype html><html><head>
<script>window.done=(o)=>{const p=document.createElement("pre");p.id="result";p.textContent=btoa(JSON.stringify(o));document.body.append(p)};</script>
<script type="importmap">${importmap}</script>
</head><body>
<script type="module">
try {
  const m = await import("@mudcast/player");
  const el = document.createElement("mudcast-player");
  document.body.append(el);
  await customElements.whenDefined("mudcast-player");
  await new Promise((r) => setTimeout(r, 50));
  done({
    playerClass: typeof m.MUDcastPlayer,
    defined: !!customElements.get("mudcast-player"),
    shadow: !!el.shadowRoot,
    terminal: !!el.shadowRoot?.querySelector('[data-el="terminal"]'),
    styles: typeof m.STYLES === "string" && m.STYLES.includes(":host"),
  });
} catch (e) { done({ error: String((e && e.message) || e) }); }
</script>
</body></html>`);
    });
    await new Promise((r) => pageServer.listen(0, '127.0.0.1', r));
    const pageOrigin = `http://127.0.0.1:${pageServer.address().port}`;
    assert.notEqual(pageOrigin, pkgOrigin, 'page and packages are different origins');

    const profile = mkdtempSync(join(tmpdir(), 'mc-pkg-chrome-'));
    try {
      const { stdout, stderr } = await execFileP(chrome, [
        ...flagsFor(chrome),
        '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1',
        `--user-data-dir=${profile}`, '--virtual-time-budget=15000', '--dump-dom', pageOrigin,
      ], { timeout: 120000, maxBuffer: 8 * 1024 * 1024 });
      const match = stdout.match(/<pre id="result">([^<]+)<\/pre>/);
      assert.ok(match, `page reported no result:\n${String(stderr).slice(-2000)}`);
      const out = JSON.parse(Buffer.from(match[1], 'base64').toString());
      assert.deepEqual(out, { playerClass: 'function', defined: true, shadow: true, terminal: true, styles: true });
    } finally {
      pageServer.close();
      pkgServer.close();
      rmSync(profile, { recursive: true, force: true, maxRetries: 3 });
    }
  });
});
