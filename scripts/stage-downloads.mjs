#!/usr/bin/env node
// Stages downloads that need no Go (native files need no Node either). Publishes nothing.
//
//   dist/cli/            native binaries + npm tarballs (from `make cli`)
//   integrations/        Mudlet package and TinTin++ script, offered directly
//   packages/client/     client SDK, packed here unless dist/cli already has it
//   LICENSE, Go modules  license and third-party notices
//     -> dist/web/downloads/  files, index.html, SHA256SUMS
//
//   node scripts/stage-downloads.mjs [--dist dist]
//   node scripts/stage-downloads.mjs [--dist dist] --verify   checksums, then separate offline
//                                                             CLI-global and SDK-local installs

import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { renderFooter, renderHeader, FAVICON_URL } from '../apps/shared/chrome.mjs';

const chromeCss = () => readFileSync(new URL('../apps/shared/chrome.css', import.meta.url), 'utf8');

const SUMS = 'SHA256SUMS';
export const DIRECT = {
  'mudcast.mpackage': 'integrations/mudlet/mudcast.mpackage',
  'mudcast.tin': 'integrations/tintin/mudcast.tin',
  'LICENSE.txt': 'LICENSE',
};
export const NOTICES = 'THIRD-PARTY-LICENSES.txt';
const CLIENT_TGZ = /(^|\/)mudcast-client-[^/]+\.tgz$/;
const LICENSES = /(^|\/)(licen[sc]es?|notice|copying|third[-_]party)[^/]*$/i;
const RESERVED = new Set(['index.html', SUMS, NOTICES, ...Object.keys(DIRECT)]);
const METADATA = /(\.(json|txt|md|sig|asc|sha256)|SUMS)$/i;

const sha256 = (file) => createHash('sha256').update(readFileSync(file)).digest('hex');

/** Relative paths of regular files under root. Symlinks and odd names are refused. */
function listFiles(root, prefix = '') {
  const out = [];
  for (const entry of readdirSync(join(root, prefix), { withFileTypes: true })) {
    const name = prefix + entry.name;
    if (!/^[A-Za-z0-9_@][A-Za-z0-9._+@-]*$/.test(entry.name)) throw new Error(`unsafe file name: ${name}`);
    if (entry.isDirectory()) out.push(...listFiles(root, `${name}/`));
    else if (entry.isFile()) out.push(name);
    else throw new Error(`not a regular file: ${name}`);
  }
  return out.sort();
}

/** Checks every SHA256SUMS entry under dir. With `complete`, unlisted files are errors too. */
export function verifySums(dir, { complete = true } = {}) {
  const listed = new Set();
  for (const line of readFileSync(join(dir, SUMS), 'utf8').split('\n').filter(Boolean)) {
    const m = line.match(/^([0-9a-f]{64}) [ *](?:\.\/)?(.+)$/);
    if (!m || m[2].split('/').includes('..') || m[2].startsWith('/')) throw new Error(`bad ${SUMS} line: ${line}`);
    if (!existsSync(join(dir, m[2]))) throw new Error(`missing file: ${m[2]}`);
    if (sha256(join(dir, m[2])) !== m[1]) throw new Error(`checksum mismatch: ${m[2]}`);
    listed.add(m[2]);
  }
  if (listed.size === 0) throw new Error(`${SUMS} is empty`);
  if (complete) {
    const extra = listFiles(dir).filter((f) => f !== SUMS && !listed.has(f));
    if (extra.length) throw new Error(`files missing from ${SUMS}: ${extra.join(', ')}`);
  }
  return [...listed];
}

function run(bin, args, cwd) {
  const r = spawnSync(bin, args, { cwd, encoding: 'utf8', timeout: 120000 });
  if (r.status !== 0) throw new Error(`${bin} ${args[0]} failed: ${r.stderr || r.error?.message}`);
  return r.stdout;
}

/** License texts for the Go toolchain and every module linked into the native CLI. */
export function goNotices(repo, goBin = process.env.GO || 'go') {
  const roots = new Map([['Go standard library', run(goBin, ['env', 'GOROOT'], repo).trim()]]);
  const format = '{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Dir}}{{end}}{{end}}';
  for (const line of run(goBin, ['list', '-deps', '-f', format, './cmd/mudcast'], repo).split('\n')) {
    const [path, dir] = line.split('\t');
    if (dir && !path.startsWith('github.com/mudcast/')) roots.set(path, dir);
  }
  return [...roots]
    .map(([name, dir]) => {
      const files = readdirSync(dir).filter((f) => /^(licen[sc]e|notice|copying)/i.test(f)).sort();
      if (!files.length) throw new Error(`no license file for ${name} in ${dir}`);
      return `==== ${name} ====\n\n${files.map((f) => readFileSync(join(dir, f), 'utf8')).join('\n')}`;
    })
    .join('\n');
}

function packClient(repo, out) {
  const cache = mkdtempSync(join(tmpdir(), 'mudcast-pack-'));
  try {
    run('npm', ['pack', '--offline', '--ignore-scripts', '--cache', cache, '--pack-destination', out],
      join(repo, 'packages/client'));
  } finally {
    rmSync(cache, { recursive: true, force: true });
  }
}

const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

/** Plain-English platform label from a binary file name; '' when unknown. */
function platformLabel(name) {
  const n = name.toLowerCase();
  const os = /(^|[-_.])darwin([\-_.]|$)/.test(n) ? 'macOS'
    : /(^|[-_.])(win32|windows)([\-_.]|$)/.test(n) ? 'Windows'
      : /(^|[-_.])linux([\-_.]|$)/.test(n) ? 'Linux' : '';
  const arm = /(^|[-_.])arm64([\-_.]|$)/.test(n);
  const x64 = /(^|[-_.])(x64|amd64)([\-_.]|$)/.test(n);
  const arch = arm ? (os === 'macOS' ? 'Apple silicon, ARM64' : 'ARM64') : x64 ? '64-bit Intel/AMD' : '';
  if (os && arch) return `${os} (${arch})`;
  return os || arch;
}

// Most common systems first: Apple-silicon Macs, Windows PCs, then Linux PCs.
const NATIVE_PRIORITY = [
  (n) => /darwin-arm64/.test(n),
  (n) => /(win32|windows).*?(x64|amd64)/.test(n),
  (n) => /linux-(x64|amd64)/.test(n),
  (n) => /darwin-(x64|amd64)/.test(n),
  (n) => /linux-arm64/.test(n),
  (n) => /(win32|windows).*?arm64/.test(n),
];

function prioritizeNative(names) {
  const rank = (n) => {
    const i = NATIVE_PRIORITY.findIndex((f) => f(n.toLowerCase()));
    return i < 0 ? NATIVE_PRIORITY.length : i;
  };
  return [...names].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b));
}

function nativeList(names) {
  return prioritizeNative(names).map((n) => {
    const label = platformLabel(n);
    const text = label
      ? `<span class="dl-platform">${esc(label)}</span> <span class="dl-name">${esc(n)}</span>`
      : `<span class="dl-name">${esc(n)}</span>`;
    return `<li><a href="./${esc(n)}" download>${text}</a></li>`;
  }).join('\n');
}

function indexHtml(native, npm, licenses) {
  const list = (names) => names.map((n) => `<li><a href="./${esc(n)}" download>${esc(n)}</a></li>`).join('\n');
  // Players install only the CLI tarball globally; developers install the SDK
  // tarball locally in a project. Never present the SDK as a global install.
  const cli = npm.filter((n) => !CLIENT_TGZ.test(n));
  const client = npm.filter((n) => CLIENT_TGZ.test(n));
  const installCmd = (names, global) =>
    `npm install ${global ? '-g ' : ''}--offline ${names.map((n) => `./${n}`).join(' ')}`;
  const command = (text) => `<pre><code>${text}</code></pre>`;
  const sections = [];
  if (cli.length) sections.push(`<h2>npm CLI package (players)</h2>
<p>Needs Node.js 20 or later. No Go needed. Download the CLI tarball only — players do not need the client SDK tarball below — then install it globally:</p>
${command(installCmd(cli, true))}
<p>This provides the <code>mudcast</code> command.</p>
<ul>
${list(cli)}
</ul>`);
  if (client.length) sections.push(`<h2>Client SDK package (developers)</h2>
<p>Needs Node.js. No Go needed. Developers only: download the client SDK tarball and install it locally in your development project (not globally, no <code>-g</code> flag):</p>
${command(installCmd(client, false))}
<p>This installs <code>@mudcast/client</code> into your project's <code>node_modules</code>.</p>
<ul>
${list(client)}
</ul>`);
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="icon" href="${FAVICON_URL}">
<title>MUDcast downloads</title>
<style>
:root{color-scheme:dark;--bg:#090e13;--surface:#101c26;--surface-elevated:#263348;--border:#334b60;--border-strong:#475569;--ink:#f8fafc;--ink-muted:#94a3b8;--link:#65afff;--link-hover:#93c5fd;--accent-action:#ffc461;--accent-ink:#161309;--focus:#93c5fd;--terminal-bg:#080d18;--terminal-ink:#e2e8f0;--radius:3px;font:100%/1.6 "Fira Sans",system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
:root[data-theme="light"]{color-scheme:light;--bg:#f8fafc;--surface:#fff;--surface-elevated:#f1f5f9;--border:#cbd5e1;--border-strong:#94a3b8;--ink:#0f172a;--ink-muted:#475569;--link:#1d4ed8;--link-hover:#1e40af;--focus:#2563eb;--terminal-bg:#0f172a;--terminal-ink:#e2e8f0}
@media (prefers-color-scheme:light){:root:not([data-theme]){color-scheme:light;--bg:#f8fafc;--surface:#fff;--surface-elevated:#f1f5f9;--border:#cbd5e1;--border-strong:#94a3b8;--ink:#0f172a;--ink-muted:#475569;--link:#1d4ed8;--link-hover:#1e40af;--focus:#2563eb;--terminal-bg:#0f172a;--terminal-ink:#e2e8f0}}
:root[data-theme="high-contrast"]{color-scheme:dark;--bg:#000;--surface:#000;--surface-elevated:#141414;--border:#00ffff;--border-strong:#ffff00;--ink:#fff;--ink-muted:#e5e5e5;--link:#ffff00;--link-hover:#00ffff;--focus:#ffff00;--terminal-bg:#000;--terminal-ink:#fff;--radius:2px}
@media (prefers-contrast:more){:root:not([data-theme]){color-scheme:dark;--bg:#000;--surface:#000;--surface-elevated:#141414;--border:#00ffff;--border-strong:#ffff00;--ink:#fff;--ink-muted:#e5e5e5;--link:#ffff00;--link-hover:#00ffff;--focus:#ffff00;--terminal-bg:#000;--terminal-ink:#fff;--radius:2px}}
body{margin:0;overflow-wrap:anywhere;background:var(--bg);color:var(--ink)}
main{max-width:48rem;margin:auto;padding:clamp(1rem,4vw,3rem)}
h1,h2{line-height:1.2;letter-spacing:-.025em}
h1{font-size:clamp(1.7rem,6vw,2.6rem)}
h2{margin-top:2.25rem;border-top:1px solid var(--border);padding-top:1.25rem;font-size:1.35rem}
p{max-width:70ch;color:var(--ink)}
pre{white-space:pre-wrap;overflow-wrap:anywhere;background:var(--terminal-bg);color:var(--terminal-ink);border:1px solid var(--border);border-radius:var(--radius);padding:1rem;font-size:.92rem}
code{font-family:"Fira Mono",ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
ul{padding-inline-start:1.2rem}
a{color:var(--link);text-underline-offset:.2em}
a:hover{color:var(--link-hover)}
li a{display:inline-flex;align-items:center;min-height:44px;padding:.35rem 0}
ul.dl{list-style:none;padding:0;display:grid;gap:.6rem}
ul.dl li a{box-sizing:border-box;display:flex;flex-wrap:wrap;gap:.2rem .8rem;width:100%;min-height:44px;padding:.8rem 1rem;background:var(--surface);border:1px solid var(--border);border-radius:var(--radius);color:var(--ink);text-decoration:none}
ul.dl li a:hover{border-color:var(--border-strong);background:var(--surface-elevated)}
.dl-platform{font-weight:700}
.dl-name{font-family:"Fira Mono",ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:var(--link);overflow-wrap:anywhere}
ul.dl li a:hover .dl-name{text-decoration:underline}
::selection{background:var(--accent-action);color:var(--accent-ink)}
main a:focus-visible,.skip:focus-visible{outline:3px solid var(--focus);outline-offset:2px}
.skip{position:absolute;top:-10rem}
.skip:focus{top:.5rem;left:.5rem;display:inline-flex;align-items:center;min-height:44px;background:var(--surface);color:var(--ink);padding:.5rem 1rem;border:2px solid var(--border-strong);border-radius:var(--radius)}
@media (prefers-reduced-motion:reduce){*,*::before,*::after{transition:none!important;animation:none!important;scroll-behavior:auto!important}}
${chromeCss()}</style>
</head>
<body>
<a class="skip" href="#main">Skip to downloads</a>
${renderHeader()}
<main id="main">
<h1>MUDcast downloads</h1>
<p><a href="/docs/guides/setup/">Setup guide</a></p>
<p>Native files need no Go and no Node.js. npm tarballs need Node.js but no Go. Check files against <a href="./${SUMS}">${SUMS}</a> (detects corruption; it is not a signature).</p>
<h2>Native command line</h2>
<p>Needs no Go and no Node.js. Start with the download for your system — macOS Apple silicon, Windows, and Linux 64-bit builds come first. Pick <strong>Apple silicon (ARM64)</strong> for M1/M2/M3/M4 Macs and <strong>64-bit Intel/AMD</strong> for other PCs. On macOS and Linux, make the file executable with <code>chmod +x FILENAME</code>. Run it with <code>--help</code> for its flags.</p>
<ul class="dl">
${nativeList(native)}
</ul>
${sections.join('\n')}
<h2>Mudlet</h2>
<p>Package Manager, Install, then select the file. Type <code>mc help</code>.</p>
<ul>
${list(['mudcast.mpackage'])}
</ul>
<h2>TinTin++</h2>
<p>Run <code>#read mudcast.tin</code>. Direct mode needs a MUD with native MUDcast support; for other MUDs use the command line proxy above.</p>
<ul>
${list(['mudcast.tin'])}
</ul>
<h2>Licenses</h2>
<ul>
${list(licenses)}
</ul>
</main>
${renderFooter()}
</body>
</html>
`;
}

export function stageDownloads({ repo, dist = 'dist', log = console.log, notices = goNotices }) {
  const src = resolve(repo, dist, 'cli');
  const web = resolve(repo, dist, 'web');
  const out = join(web, 'downloads');

  // Remove any earlier staging first so a failed run never leaves stale downloads behind.
  rmSync(out, { recursive: true, force: true });
  if (!existsSync(join(web, 'index.html'))) throw new Error(`${dist}/web missing: run \`make site\` first`);
  if (!existsSync(src)) throw new Error(`${dist}/cli missing: run \`make cli\` first`);

  let files = listFiles(src);
  if (files.includes(SUMS)) verifySums(src, { complete: false });
  files = files.filter((f) => f !== SUMS);
  const clash = files.filter((f) => RESERVED.has(f));
  if (clash.length) throw new Error(`${dist}/cli uses reserved names: ${clash.join(', ')}`);

  const npm = files.filter((f) => f.endsWith('.tgz'));
  const licenses = files.filter((f) => LICENSES.test(f));
  const native = files.filter((f) => !f.endsWith('.tgz') && !METADATA.test(f) && !licenses.includes(f));
  if (!native.length) throw new Error(`no native artifacts in ${dist}/cli`);
  if (!npm.length) throw new Error(`no npm tarballs (*.tgz) in ${dist}/cli`);
  // A client SDK tarball alone is not a player CLI download.
  const cliTgz = npm.filter((f) => !CLIENT_TGZ.test(f));
  if (!cliTgz.length) throw new Error(`no CLI npm tarball in ${dist}/cli: need a non-client *.tgz`);
  for (const source of Object.values(DIRECT)) {
    if (!existsSync(join(repo, source))) throw new Error(`${source} missing`);
  }
  const hasClient = npm.some((f) => CLIENT_TGZ.test(f));
  if (!hasClient && !existsSync(join(repo, 'packages/client/package.json'))) {
    throw new Error('client SDK missing: need packages/client or mudcast-client-*.tgz');
  }
  const thirdParty = existsSync(join(repo, 'go.mod')) ? notices(repo) : null;

  try {
    for (const f of files) {
      mkdirSync(dirname(join(out, f)), { recursive: true });
      copyFileSync(join(src, f), join(out, f));
    }
    for (const [name, source] of Object.entries(DIRECT)) copyFileSync(join(repo, source), join(out, name));
    if (thirdParty) writeFileSync(join(out, NOTICES), thirdParty);
    if (!hasClient) {
      packClient(repo, out);
      npm.push(...listFiles(out).filter((f) => CLIENT_TGZ.test(f)));
    }
    const allLicenses = ['LICENSE.txt', ...(thirdParty ? [NOTICES] : []), ...licenses];
    writeFileSync(join(out, 'index.html'), indexHtml(native, npm, allLicenses));
    const sums = listFiles(out).map((f) => `${sha256(join(out, f))}  ${f}\n`);
    writeFileSync(join(out, SUMS), sums.join(''));
  } catch (err) {
    rmSync(out, { recursive: true, force: true });
    throw err;
  }
  log(`downloads: ${native.length} native, ${npm.length} npm, ${Object.keys(DIRECT).length} direct files staged`);
  return { native, npm, cli: cliTgz, client: npm.filter((f) => CLIENT_TGZ.test(f)) };
}

/**
 * Verifies the two documented install routes separately, offline, with an
 * empty cache and no user npmrc: CLI tarballs alone into a throwaway global
 * prefix (the player route), then client SDK tarballs alone into a
 * throwaway project (the developer route). Installing them together would
 * mask a tarball that cannot stand alone.
 */
export function verifyInstall(dir, { npmBin = 'npm' } = {}) {
  const tarballs = verifySums(dir).filter((f) => f.endsWith('.tgz'));
  const cli = tarballs.filter((f) => !CLIENT_TGZ.test(f));
  const client = tarballs.filter((f) => CLIENT_TGZ.test(f));
  if (!cli.length) throw new Error('no CLI npm tarball to install');
  if (!client.length) throw new Error('no client SDK tarball to install');
  const tmp = mkdtempSync(join(tmpdir(), 'mudcast-install-'));
  try {
    writeFileSync(join(tmp, 'npmrc'), '');
    const install = (label, cwd, extra, files) => {
      const r = spawnSync(
        npmBin,
        ['install', '--offline', '--ignore-scripts', '--no-audit', '--no-fund',
          '--userconfig', join(tmp, 'npmrc'), '--cache', join(tmp, 'cache'), ...extra,
          ...files.map((f) => resolve(dir, f))],
        { cwd, encoding: 'utf8', timeout: 120000 },
      );
      if (r.status !== 0) throw new Error(`offline npm install failed (${label}): ${r.stderr || r.error?.message}`);
    };
    install('CLI tarball, global prefix', tmp, ['--prefix', join(tmp, 'prefix')], cli);
    const project = join(tmp, 'project');
    mkdirSync(project);
    writeFileSync(join(project, 'package.json'), '{"name":"synthetic-project","private":true}\n');
    install('client SDK tarball, local project', project, [], client);
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
}

const isMain = process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href;
if (isMain) {
  const args = process.argv.slice(2);
  const i = args.indexOf('--dist');
  const dist = i >= 0 ? args[i + 1] : 'dist';
  const repo = resolve(dirname(fileURLToPath(import.meta.url)), '..');
  try {
    if (args.includes('--verify')) {
      verifyInstall(resolve(repo, dist, 'web/downloads'));
      console.log('downloads: checksums and separate offline CLI/SDK installs verified');
    } else {
      stageDownloads({ repo, dist });
    }
  } catch (err) {
    console.error(`stage-downloads: ${err.message}`);
    process.exit(1);
  }
}
