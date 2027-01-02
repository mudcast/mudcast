#!/usr/bin/env node
// Route smoke check for the packaged MUDcast site.
//
// Boots the built hub with the production flag set against dist/web + dist/packages on a
// loopback port, then probes the public routes. Uses synthetic OAuth/session values; no
// network access beyond 127.0.0.1 is made.
//
//   node scripts/smoke.mjs --bin dist/bin/mudcast-server --web dist/web --packages dist/packages

import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { randomBytes } from 'node:crypto';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { checkDownloads } from './smoke-downloads.mjs';

function arg(name, fallback) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && process.argv[i + 1] ? process.argv[i + 1] : fallback;
}

const bin = resolve(arg('bin', 'dist/bin/mudcast-server'));
const web = resolve(arg('web', 'dist/web'));
const packages = resolve(arg('packages', 'dist/packages'));
const port = Number(arg('port', String(20000 + Math.floor(Math.random() * 20000))));
const base = `http://127.0.0.1:${port}`;

const failures = [];
const passes = [];
function check(name, ok, detail = '') {
  (ok ? passes : failures).push(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ` — ${detail}` : ''}`);
}

for (const p of [bin, web, packages]) {
  if (!existsSync(p)) {
    console.error(`smoke: missing ${p} (run make server site first)`);
    process.exit(1);
  }
}

const dataDir = mkdtempSync(join(tmpdir(), 'mudcast-smoke-'));
// Synthetic, non-secret values: the smoke test never completes an OAuth flow.
const env = {
  ...process.env,
  MUDCAST_SESSION_SECRET: randomBytes(32).toString('hex'),
  MUDCAST_IDENTITY_SECRET: randomBytes(32).toString('hex'),
  MUDCAST_GOOGLE_CLIENT_ID: 'smoke-client-id',
  MUDCAST_GOOGLE_CLIENT_SECRET: 'smoke-client-secret',
};
const serverArgs = [
  '-addr', `127.0.0.1:${port}`,
  '-data-dir', dataDir,
  '-web-dir', web,
  '-packages-dir', packages,
  '-production',
  '-require-auth',
  '-min-delay', '30',
  '-mssp-interval', '0',
  '-public-url', `https://127.0.0.1:${port}`,
  '-trusted-proxy', '127.0.0.1',
];

let stderr = '';
const child = spawn(bin, serverArgs, { env, stdio: ['ignore', 'ignore', 'pipe'] });
child.stderr.on('data', (chunk) => {
  stderr += chunk.toString();
  if (stderr.length > 8000) stderr = stderr.slice(-8000);
});
let exited = null;
child.on('exit', (code) => {
  exited = code;
});

async function waitForServer(timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (exited !== null) return false;
    try {
      const r = await fetch(`${base}/`, { redirect: 'manual' });
      await r.arrayBuffer();
      return true;
    } catch {
      await new Promise((r) => setTimeout(r, 150));
    }
  }
  return false;
}

async function get(path, opts = {}) {
  const r = await fetch(`${base}${path}`, { redirect: 'manual', ...opts, headers: {'X-Forwarded-For':'192.0.2.1','X-Forwarded-Proto':'https',...opts.headers} });
  const body = await r.text();
  return { status: r.status, headers: r.headers, body };
}

function cleanup() {
  if (exited === null) child.kill('SIGTERM');
  rmSync(dataDir, { recursive: true, force: true });
}

async function main() {
  const up = await waitForServer();
  check(
    'hub starts with the production flag set',
    up,
    up ? '' : `exit ${exited}: ${stderr.trim().split('\n').slice(-3).join(' | ')}`,
  );
  if (!up) return 1;

  // Homepage: Svelte app shell.
  const raw = await fetch(base + '/');
  check('unforwarded access denied', raw.status === 403);
  const home = await get('/');
  check('GET / serves the Svelte app shell', home.status === 200 && /text\/html/.test(home.headers.get('content-type') || ''), `status ${home.status}`);

  // /demo is the same staged shell, under one address.
  const demo = await get('/demo');
  check(
    'GET /demo serves the staged app shell',
    demo.status === 200 && /text\/html/.test(demo.headers.get('content-type') || '') && demo.body === readFileSync(join(web, 'index.html'), 'utf8'),
    `status ${demo.status}`,
  );
  const demoHead = await get('/demo', { method: 'HEAD' });
  check('HEAD /demo', demoHead.status === 200, `status ${demoHead.status}`);
  for (const [from, to] of [['/demo/', '/demo'], ['/demo/?a=1&b=2', '/demo?a=1&b=2']]) {
    const r = await get(from);
    check(`GET ${from} redirects to ${to}`, r.status === 308 && r.headers.get('location') === to, `status ${r.status}, location ${r.headers.get('location')}`);
  }
  const demoChild = await get('/demo/missing');
  check('GET /demo/missing is not found', demoChild.status === 404, `status ${demoChild.status}`);
  const assets = [...demo.body.matchAll(/(?:src|href)="(\/assets\/[^"]+)"/g)].map((m) => m[1]);
  check('/demo shell references root-absolute assets', assets.length > 0);
  for (const path of assets) {
    const r = await get(path);
    check(`GET ${path} (used by /demo)`, r.status === 200, `status ${r.status}`);
  }

  // /pair must serve web/pair.html (the Go route reads it from the web root).
  const pairSrc = readFileSync(resolve('web/pair.html'), 'utf8');
  const pairTitle = (pairSrc.match(/<title>([^<]+)<\/title>/) || [])[1];
  const pair = await get('/pair');
  check('GET /pair serves pair.html', pair.status === 200 && (!pairTitle || pair.body.includes(pairTitle)), `status ${pair.status}`);

  // Docs under /docs/ with trailing-slash directory indexes.
  for (const path of ['/docs/', '/docs/guides/go-live/', '/docs/reference/protocol/', '/docs/reference/accessibility/']) {
    const r = await get(path);
    check(`GET ${path} serves docs`, r.status === 200 && /<html/i.test(r.body), `status ${r.status}`);
  }
  const llms = await get('/docs/llms.txt');
  check('GET /docs/llms.txt', llms.status === 200, `status ${llms.status}`);

  // Packages are served separately from the web root.
  const player = await get('/packages/player/mudcast-player.js');
  check(
    'GET /packages/player/mudcast-player.js',
    player.status === 200 && /javascript/.test(player.headers.get('content-type') || ''),
    `status ${player.status}`,
  );
  const core = await get('/packages/core/index.js');
  check('GET /packages/core/index.js', core.status === 200, `status ${core.status}`);

  // Public consumer API: CORS allowed. Ingest: CORS must never be granted.
  const streams = await get('/v1/streams');
  check(
    'GET /v1/streams is a public JSON endpoint with ACAO *',
    streams.status === 200 && streams.headers.get('access-control-allow-origin') === '*',
    `status ${streams.status}, ACAO ${streams.headers.get('access-control-allow-origin')}`,
  );
  const ingest = await get('/v1/ingest', { method: 'OPTIONS', headers: { Origin: 'https://evil.example' } });
  check('OPTIONS /v1/ingest grants no CORS', ingest.headers.get('access-control-allow-origin') === null, `status ${ingest.status}`);

  const sample = await get('/sample.mcast');
  check('GET /sample.mcast', sample.status === 200 && sample.body.includes('Scripted sample'));
  const rejected = await get('/v1/ingest/batch',{method:'POST',body:'{}'});
  check('anonymous ingest denied', rejected.status === 401);
  const ready = await get('/readyz');
  check('GET /readyz',ready.status === 204);

  // Player downloads: mandatory for a release, checked whenever they are staged.
  if (process.argv.includes('--require-downloads') || existsSync(join(web, 'downloads'))) {
    const forwarded = { 'X-Forwarded-For': '192.0.2.1', 'X-Forwarded-Proto': 'https' };
    for (const [name, ok, detail] of await checkDownloads(base, forwarded)) check(name, ok, detail);
  }

  // Auth endpoint must answer (401 when signed out is correct under -require-auth).
  const me = await get('/auth/me');
  check('GET /auth/me answers without a server error', [200,401].includes(me.status), `status ${me.status}`);

  return failures.length === 0 ? 0 : 1;
}

try {
  await main();
} finally {
  cleanup();
}
for (const line of [...passes, ...failures]) console.log(line);
if (failures.length === 0) {
  console.log('smoke: all route checks passed');
  process.exit(0);
}
console.log(`smoke: ${failures.length} check(s) failed`);
if (stderr.trim()) console.log(`smoke: last hub stderr lines:\n${stderr.trim().split('\n').slice(-5).join('\n')}`);
process.exit(1);
