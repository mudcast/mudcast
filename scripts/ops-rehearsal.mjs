#!/usr/bin/env node
// Offline B5/B6 operations rehearsal for mudcast-server (docs/ACCEPTANCE.md).
//
// Exercises, against a locally built hub binary on loopback only and with
// synthetic data in fresh temp directories:
//   * seeded directory/clip state served publicly and on the operator socket
//   * operator directory review (list/hide effects), metrics snapshot, and
//     the guarantee that metrics are NOT on the public listener
//   * device pairing -> bearer token -> batch ingest, then operator stream
//     stop (204, then 404) and clip deletion (204, then media 404)
//   * session logout revocation persisted to revoked-sessions.json
//   * per-client rate limiting on POST /v1/device/code (429 + Retry-After)
//   * graceful SIGTERM stop (full stop), then a hashed backup snapshot
//   * corrupt directory.json / revoked-sessions.json refuse to start
//   * restore into a DIFFERENT clean data dir: listings, clip media and
//     revocations survive; in-memory pairing grants do not (re-pair needed)
//   * the documented restore caveat: omitting revoked-sessions.json revives
//     a signed-out session (reproduced on a scratch copy, synthetic cookie)
//   * -read-only hold: writes 503 read_only with no CORS grant, reads and
//     health keep serving, revocation routes pass the gate, operator socket
//     (metrics + directory review) keeps working
//   * -clip-saves=false: 403 clips_disabled, refusal counted in metrics;
//     read-only wins when both switches are set (503, counter untouched)
//   * operator blocks: seeded blocks.json retention sweep at startup
//     (expired recorded, overdue purged from memory and file), PUT/DELETE
//     blocks with ttl, invalid ttl/kind refused unrecorded, a blocked
//     broadcaster refused at pairing approval, blocks/blocks_retained in
//     metrics; corrupt blocks.json refuses to start
//   * daily declaration rechecks: the startup sweep flags a due listed
//     verified listing at its third failure (the seeded domain is a
//     single label, so the check fails locally with no fetch), never
//     delists, leaves not-due listings untouched, and
//     -declaration-interval=0 disables the sweep
//   * recovery: plain restart reopens writes and a fresh pairing works
//
// No container runtime, host service, mount, pull, publish or external
// destination is involved. The only socket besides loopback TCP is the
// hub's own operator Unix socket inside the temp data dir. Secrets are
// synthetic and random per run and are never printed (see redact()).
// Production mode needs that Unix socket; where the environment forbids
// listening on one (some sandboxes return EPERM), the script probes once
// and falls back to a non-production loopback hub with the same synthetic
// OAuth/session setup. Operator-socket checks then report SKIP (counted
// separately) instead of passing silently; every other check still runs.
// In-flight pairings, live streams and rate buckets are memory-only by
// design; where a check cannot cover a property (for example a WebSocket
// established before a -read-only restart, which is a startup-only flag)
// the script prints a NOTE instead of claiming coverage.
//
//   node scripts/ops-rehearsal.mjs --bin dist/bin/mudcast-server
//   node scripts/ops-rehearsal.mjs --bin <path> [--web web] [--packages packages] [--keep-workdir]
//
// Exit codes: 0 = every check passed, 1 = a check failed, 2 = missing
// prerequisite (binary or web/packages dir). See HANDOFF-LOCAL.md in a
// private snapshot, or docs/PREDEPLOY.md "Recovery and publication".

import { spawn, spawnSync } from 'node:child_process';
import { createHash, createHmac, randomBytes } from 'node:crypto';
import {
  cpSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync,
  rmSync, statSync, unlinkSync, writeFileSync,
} from 'node:fs';
import { createServer, request as httpRequest } from 'node:http';
import { tmpdir } from 'node:os';
import { join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

// Loopback rehearsals must never leave this machine. Inherited proxy
// settings (notably NODE_USE_ENV_PROXY with an empty no_proxy in some
// CI/sandbox shells) would route 127.0.0.1 through a forward proxy, so
// drop them for this process and pin loopback as bypassed. Hub children
// already get a hermetic env below.
const PROXY_ENV_KEYS = ['HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY', 'FTP_PROXY',
  'http_proxy', 'https_proxy', 'all_proxy', 'ftp_proxy', 'NODE_USE_ENV_PROXY'];
const proxyPresentAtLaunch = PROXY_ENV_KEYS.some((k) => process.env[k] !== undefined);
for (const k of PROXY_ENV_KEYS) {
  delete process.env[k];
}
process.env.NO_PROXY = '127.0.0.1,localhost';
process.env.no_proxy = '127.0.0.1,localhost';
// Node installs its env-proxy agent at process startup, so scrubbing the
// vars above is too late when they were present at launch: re-exec once
// with a cleaned environment (guard flag prevents any loop).
if (proxyPresentAtLaunch && process.env.MUDCAST_OPS_REHEARSAL_REEXEC !== '1') {
  const env = { ...process.env, MUDCAST_OPS_REHEARSAL_REEXEC: '1' };
  for (const k of PROXY_ENV_KEYS) delete env[k];
  env.NO_PROXY = '127.0.0.1,localhost';
  env.no_proxy = '127.0.0.1,localhost';
  const res = spawnSync(process.execPath,
    [fileURLToPath(import.meta.url), ...process.argv.slice(2)],
    { env, stdio: 'inherit' });
  process.exit(res.status ?? 1);
}

function arg(name, fallback) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && process.argv[i + 1] ? process.argv[i + 1] : fallback;
}
const keepWorkdir = process.argv.includes('--keep-workdir');

let passed = 0, failed = 0, skipped = 0;
// Set in main() by probing whether this environment permits listening on
// a Unix socket. Production mode (and therefore the operator socket) is
// only used when the probe passes.
let OPERATOR_OK = false;
function check(name, ok, detail = '') {
  if (ok) passed++; else failed++;
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`);
}
function note(text) { console.log(`NOTE  ${text}`); }
function skip(text) { skipped++; console.log(`SKIP  ${text}`); }
async function probeOperatorSocket(workRoot) {
  const path = join(workRoot, 'probe.sock');
  const ok = await new Promise((resolveProbe) => {
    const srv = createServer();
    srv.once('error', () => resolveProbe(false));
    srv.listen(path, () => srv.close(() => resolveProbe(true)));
  });
  try { unlinkSync(path); } catch { /* never created */ }
  return ok;
}

// Values printed in failure details must never leak credentials. Every
// body excerpt routed through check() goes through redact() first.
const secretValues = [];
function redact(text) {
  let out = String(text);
  for (const s of secretValues) if (s) out = out.split(s).join('[redacted]');
  return out;
}
function excerpt(body, max = 300) {
  return redact(String(body))
    .replace(/"(device_code|user_code|access_token)":"[^"]*"/g, '"$1":"[redacted]"')
    // verification_uri_complete carries the user code as ?code=...; the field
    // redaction above cannot see values embedded in a URL.
    .replace(/([?&]code=)[^"\s&}]+/g, '$1[redacted]')
    .replace(/\s+/g, ' ').slice(0, max);
}

const bin = resolve(arg('bin', 'dist/bin/mudcast-server'));
const webDir = resolve(arg('web', 'web'));
const packagesDir = resolve(arg('packages', 'packages'));
for (const [label, p] of [['--bin', bin], ['--web', webDir], ['--packages', packagesDir]]) {
  if (!existsSync(p)) {
    console.error(`ops-rehearsal: missing ${label} ${p} (build the hub binary first, e.g. make server)`);
    process.exit(2);
  }
}

// Synthetic, disposable secrets. The hub reads MUDCAST_SESSION_SECRET as
// the literal env string bytes, so the HMAC key below is the hex text.
const SESSION_SECRET = randomBytes(32).toString('hex');
secretValues.push(SESSION_SECRET);
const bootEnv = {
  PATH: process.env.PATH,
  MUDCAST_SESSION_SECRET: SESSION_SECRET,
  MUDCAST_IDENTITY_SECRET: randomBytes(32).toString('hex'),
  MUDCAST_GOOGLE_CLIENT_ID: 'ops-rehearsal-fake-client',
  MUDCAST_GOOGLE_CLIENT_SECRET: 'ops-rehearsal-fake-secret',
};
secretValues.push(bootEnv.MUDCAST_IDENTITY_SECRET);
secretValues.push(bootEnv.MUDCAST_GOOGLE_CLIENT_SECRET);

function b64url(data) {
  return Buffer.from(data).toString('base64url');
}
// Mint a synthetic session cookie exactly as the hub verifies it:
// base64url(JSON payload) + '.' + base64url(HMAC-SHA256(secret, payload-b64)).
function mintSession(subject, handle = 'ops-rehearsal-op', provider = 'google') {
  const now = Math.floor(Date.now() / 1000);
  const payload = JSON.stringify({
    jti: randomBytes(8).toString('hex'),
    u: { provider, subject, handle, display_name: 'Ops Rehearsal' },
    iat: now, exp: now + 3600,
  });
  const encoded = b64url(payload);
  const sig = createHmac('sha256', Buffer.from(SESSION_SECRET, 'utf8')).update(encoded).digest();
  return `mudcast_session=${encoded}.${b64url(sig)}`;
}

function freeLoopbackPort() {
  return new Promise((resolvePort, reject) => {
    const srv = createServer();
    srv.once('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address();
      srv.close(() => resolvePort(port));
    });
  });
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// --- HTTP helpers -------------------------------------------------------------
// Plain http.request (not fetch) so no automatic Origin or other header is
// added: the production edge expects exactly the trusted-proxy headers set
// here, mirroring scripts/smoke.mjs.
function rawRequest({ port, socketPath, proxyHeaders = false, method, path, headers = {}, body }) {
  return new Promise((resolveReq, reject) => {
    const data = body === undefined ? undefined : (typeof body === 'string' ? body : JSON.stringify(body));
    const req = httpRequest({
      host: socketPath ? 'local' : '127.0.0.1',
      port: socketPath ? undefined : port,
      socketPath,
      method,
      path,
      headers: {
        ...(socketPath ? {} : { Host: `127.0.0.1:${port}` }),
        ...(proxyHeaders && !socketPath ? {
          'X-Forwarded-For': '192.0.2.1',
          'X-Forwarded-Proto': 'https',
        } : {}),
        ...headers,
        ...(data === undefined ? {} : { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(data) }),
      },
      timeout: 10000,
    }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        const text = Buffer.concat(chunks).toString('utf8');
        let json = null;
        try { json = JSON.parse(text); } catch { /* NDJSON / HTML / empty */ }
        resolveReq({ status: res.statusCode, headers: res.headers, text, json });
      });
    });
    req.once('timeout', () => req.destroy(new Error('request timeout')));
    req.once('error', reject);
    if (data !== undefined) req.write(data);
    req.end();
  });
}
const pub = (hub, method, path, opts = {}) => rawRequest({
  port: hub.port, method, path, proxyHeaders: hub.production,
  headers: {
    ...(opts.xff && hub.production ? { 'X-Forwarded-For': opts.xff } : {}),
    ...(opts.headers || {}),
  },
  body: opts.body,
});
// Unproxied request: production edge must deny it (403 before any handler).
const pubRaw = (hub, method, path) => rawRequest({
  port: hub.port, method, path, proxyHeaders: false,
  headers: { 'X-Forwarded-For': '', 'X-Forwarded-Proto': '' },
});
// Operator socket: HTTP over the hub's private Unix socket in the data dir.
const op = (dataDir, method, path, opts = {}) => rawRequest({
  socketPath: join(dataDir, 'operator', 'control.sock'),
  method, path, headers: opts.headers || {}, body: opts.body,
});

// --- Hub lifecycle -------------------------------------------------------------
// Production flag set when the operator socket is available; otherwise a
// non-production loopback hub (same auth/pairing/min-delay behaviour, no
// operator socket, no trusted-proxy edge). Extra flags (holds/gates) are
// orthogonal and apply in both modes.
function hubArgs(dataDir, port, extraFlags = []) {
  const origin = `${OPERATOR_OK ? 'https' : 'http'}://127.0.0.1:${port}`;
  const args = [
    '-addr', `127.0.0.1:${port}`,
    '-data-dir', dataDir,
    '-web-dir', webDir,
    '-packages-dir', packagesDir,
    '-require-auth', '-min-delay', '30',
    '-mssp-interval', '0',
    '-declaration-interval', '24h',
    '-public-url', origin,
  ];
  if (OPERATOR_OK) args.push('-production', '-trusted-proxy', '127.0.0.1');
  args.push(...extraFlags);
  return { args, origin, production: OPERATOR_OK };
}
async function startHub(dataDir, extraFlags = []) {
  for (let attempt = 0; attempt < 5; attempt++) {
    const port = await freeLoopbackPort();
    const { args, origin, production } = hubArgs(dataDir, port, extraFlags);
    const child = spawn(bin, args, { env: bootEnv, stdio: ['ignore', 'ignore', 'pipe'] });
    let stderr = '';
    child.stderr.on('data', (c) => { stderr = (stderr + c.toString()).slice(-16000); });
    let exitCode = null;
    const exited = new Promise((r) => child.once('exit', (code) => { exitCode = code; r(code); }));
    const hub = { port, origin, production, child, exited, dataDir, get exitCode() { return exitCode; }, stderrText: () => stderr };
    const deadline = Date.now() + 15000;
    while (Date.now() < deadline) {
      if (exitCode !== null) break;
      try {
        const r = await pub(hub, 'GET', '/readyz');
        if (r.status === 204) return hub;
      } catch { /* not up yet */ }
      await sleep(150);
    }
    child.kill('SIGKILL');
    await exited;
    if (attempt === 4) {
      console.error(`ops-rehearsal: hub failed to start on ${dataDir}: ${excerpt(stderr, 500)}`);
      console.error('ops-rehearsal: prerequisite failure');
      process.exit(2);
    }
  }
  throw new Error('unreachable');
}

// Graceful full stop: SIGTERM, expect exit 0 and the shutdown log line.
// This is the "stop the service" path, distinct from the -read-only hold.
async function stopHub(hub, label) {
  hub.child.kill('SIGTERM');
  const code = await Promise.race([
    hub.exited,
    sleep(10000).then(() => { hub.child.kill('SIGKILL'); return hub.exited; }),
  ]);
  const logged = /shutting down/.test(hub.stderrText());
  check(`${label}: SIGTERM -> graceful exit 0 with shutdown log`, code === 0 && logged,
    `exit=${code} shutdown_log=${logged}`);
}

// Boot that must refuse to start (corrupt persistent state fails closed).
async function expectBootFailure(dataDir, label, wantSubstrings) {
  const port = await freeLoopbackPort();
  const { args } = hubArgs(dataDir, port);
  const child = spawn(bin, args, { env: bootEnv, stdio: ['ignore', 'ignore', 'pipe'] });
  let stderr = '';
  child.stderr.on('data', (c) => { stderr = (stderr + c.toString()).slice(-8000); });
  const code = await Promise.race([
    new Promise((r) => child.once('exit', (c) => r(c))),
    sleep(10000).then(() => { child.kill('SIGKILL'); return 'timeout'; }),
  ]);
  const matched = wantSubstrings.some((s) => stderr.toLowerCase().includes(s));
  check(label, code !== 0 && code !== 'timeout' && matched,
    `exit=${code} matched=${matched} stderr=${excerpt(stderr, 240)}`);
}

// --- Synthetic persistent state (exactly what a backup contains) --------------
// Persistent state is the hub data dir: directory.json (listings + clip
// records, clip file_path absolute), clips/<id>.mcast media, and
// revoked-sessions.json. The operator/ dir (0700, control.sock) is runtime
// state and is recreated at startup; it is never part of a backup below.
const DAY_MS = 24 * 60 * 60 * 1000;
// BlockRetention (internal/hub/blocks.go): lifted/expired records are
// kept this long, then the sweep purges them.
const BLOCK_RETENTION_MS = 90 * DAY_MS;
const CLIPS = [
  { id: 'opskeep00001', marker: 'OPS-REHEARSAL-KEEP' },
  { id: 'opsdel000001', marker: 'OPS-REHEARSAL-DELETE-A' },
  { id: 'opsdel000002', marker: 'OPS-REHEARSAL-DELETE-B' },
];
function seedDataDir(dataDir) {
  const clipsDir = join(dataDir, 'clips');
  mkdirSync(clipsDir, { recursive: true, mode: 0o755 });
  const now = new Date().toISOString();
  const clips = {};
  for (const c of CLIPS) {
    const media = `${JSON.stringify({ format: 'mcast', stream_id: 'seeded-stream', title: 'Ops rehearsal clip' })}\n[0,"o","${c.marker} synthetic line"]\n`;
    writeFileSync(join(clipsDir, `${c.id}.mcast`), media, { mode: 0o600 });
    clips[c.id] = {
      clip_id: c.id, stream_id: 'seeded-stream', mud: 'ops-listed',
      broadcaster: 'ops-rehearsal-op', broadcaster_type: 'human', character: 'Puppet',
      title: `Ops rehearsal ${c.id}`, duration_ms: 1000, frame_count: 1,
      file_path: join(dataDir, 'clips', `${c.id}.mcast`), created_at: now,
    };
  }
  const mud = (slug, status, extra = {}) => ({
    slug, domain: `${slug}.example`, name: `Ops ${slug}`, status,
    created_at: now, updated_at: now, ...extra,
  });
  // Declaration rechecks (listed + verified + domain, due 24h after the
  // last attempt): ops-decl-due is due with two failures already recorded,
  // so the startup sweep's third failure must flag it for human review.
  // Its domain is a single label ('opsdecl'): canonicalisation rejects it
  // locally, so the check fails WITHOUT any network fetch (the real
  // fetcher only dials public addresses; this rehearsal is loopback-only
  // by contract). The other two are not due (checked just now) and must
  // be left untouched, flagged record included.
  const nowMs = Date.now();
  const iso = (ms) => new Date(ms).toISOString();
  const dueCheckedAtMs = nowMs - 25 * 60 * 60 * 1000;
  const snapshot = {
    version: 1,
    muds: {
      'ops-listed': mud('ops-listed', 'listed', { reviewed_by: 'seed-reviewer', reviewed_at: now }),
      'ops-pending': mud('ops-pending', 'pending'),
      'ops-hidden': mud('ops-hidden', 'hidden', { reviewed_by: 'seed-reviewer', reviewed_at: now }),
      'ops-decl-due': mud('ops-decl-due', 'listed', {
        domain: 'opsdecl', verified: true, supports_mudcast: true, min_delay_sec: 90,
        declaration_failures: 2, declaration_checked_at: iso(dueCheckedAtMs),
      }),
      'ops-decl-fresh': mud('ops-decl-fresh', 'listed', {
        verified: true, supports_mudcast: true, declaration_checked_at: iso(nowMs),
      }),
      'ops-decl-flagged': mud('ops-decl-flagged', 'listed', {
        verified: true, supports_mudcast: true,
        declaration_failures: 3, declaration_needs_review: true, declaration_checked_at: iso(nowMs),
      }),
    },
    clips,
  };
  writeFileSync(join(dataDir, 'directory.json'), JSON.stringify(snapshot, null, 2), { mode: 0o600 });
  // Operator blocks and the retention sweep (the hub sweeps at startup;
  // the server re-sweeps hourly): a permanent block that must survive,
  // one that expired an hour ago (recorded expired, retained 90 days),
  // one lifted yesterday (retained), and two past their purge date —
  // lifted 91 days ago and expired 91 days ago — that the startup sweep
  // must purge from memory and from this file before any request.
  const blocksFile = {
    version: 1,
    blocks: [
      { kind: 'broadcaster', target: 'opsblocked', reason: 'ops rehearsal seeded block', by: 'seed-reviewer', at: iso(nowMs - 2 * DAY_MS), state: 'active' },
      { kind: 'stream', target: 'ops-expired-stream', reason: 'ops rehearsal expired block', by: 'seed-reviewer', at: iso(nowMs - 8 * DAY_MS), state: 'active', expires_at: iso(nowMs - 60 * 60 * 1000) },
      { kind: 'stream', target: 'ops-expired-purged', reason: 'ops rehearsal purged block', by: 'seed-reviewer', at: iso(nowMs - 100 * DAY_MS), state: 'active', expires_at: iso(nowMs - 91 * DAY_MS) },
    ],
    lifted: [
      { kind: 'broadcaster', target: 'opsliftedkeep', reason: 'ops rehearsal lifted keep', by: 'seed-reviewer', at: iso(nowMs - 3 * DAY_MS), state: 'lifted', lifted_at: iso(nowMs - DAY_MS), lifted_by: 'seed-reviewer' },
      { kind: 'broadcaster', target: 'opspurged', reason: 'ops rehearsal purged block', by: 'seed-reviewer', at: iso(nowMs - 100 * DAY_MS), state: 'lifted', lifted_at: iso(nowMs - 91 * DAY_MS), lifted_by: 'seed-reviewer' },
    ],
  };
  writeFileSync(join(dataDir, 'blocks.json'), JSON.stringify(blocksFile, null, 2), { mode: 0o600 });
  return { dueCheckedAtMs, freshCheckedAtMs: nowMs };
}

// Relative file list of a data dir, excluding the runtime operator/ subtree.
function dataFiles(dir) {
  const out = [];
  const walk = (d) => {
    for (const name of readdirSync(d).sort()) {
      if (d === dir && name === 'operator') continue;
      const p = join(d, name);
      const st = statSync(p);
      if (st.isDirectory()) walk(p);
      else if (st.isFile()) out.push(relative(dir, p));
    }
  };
  walk(dir);
  return out.sort();
}
function manifest(dir) {
  return dataFiles(dir).map((rel) => {
    const buf = readFileSync(join(dir, rel));
    const hash = createHash('sha256').update(buf).digest('hex');
    return `${rel} ${buf.length} ${hash}`;
  });
}
// Copy persistent files only. The destination must be a clean dir; the
// operator/ dir and its 0700 requirement are recreated by the hub at boot.
function copyPersistent(src, dst) {
  mkdirSync(dst, { recursive: true });
  for (const rel of dataFiles(src)) {
    const to = join(dst, rel);
    mkdirSync(join(to, '..'), { recursive: true });
    cpSync(join(src, rel), to);
  }
}
function sameManifest(a, b) {
  return a.length === b.length && a.every((line, i) => line === b[i]);
}

// --- Pairing + ingest flow (synthetic session, same shape as the paired
// release rehearsal) -----------------------------------------------------------
async function pairingFlow(hub, label, sessionCookie) {
  const claims = { mud: 'OpsRehearsalMUD', character: 'Puppet', title: 'Ops rehearsal', broadcaster_type: 'human' };
  let r = await pub(hub, 'POST', '/v1/device/code', { body: claims });
  const deviceCode = r.json?.device_code, userCode = r.json?.user_code;
  if (deviceCode) secretValues.push(deviceCode);
  if (userCode) secretValues.push(userCode);
  check(`${label}: pairing code issued`, r.status === 200 && deviceCode && userCode,
    `status=${r.status} body=${excerpt(r.text)}`);
  r = await pub(hub, 'POST', '/v1/device/token', { body: { device_code: deviceCode } });
  check(`${label}: token poll before approval -> authorization_pending`,
    String(r.json?.error || r.text).includes('authorization_pending'), `status=${r.status}`);
  r = await pub(hub, 'POST', '/v1/device/approve', {
    headers: { Origin: hub.origin }, body: { user_code: userCode },
  });
  check(`${label}: approve without session -> 401`, r.status === 401, `status=${r.status}`);
  r = await pub(hub, 'POST', '/v1/device/approve', {
    headers: { Origin: hub.origin, Cookie: sessionCookie }, body: { user_code: userCode },
  });
  const streamId = r.json?.stream_id;
  check(`${label}: approve with synthetic session -> stream_id`, r.status === 200 && !!streamId,
    `status=${r.status} body=${excerpt(r.text)}`);
  r = await pub(hub, 'POST', '/v1/device/token', { body: { device_code: deviceCode } });
  const token = r.json?.access_token;
  if (token) secretValues.push(token);
  check(`${label}: token after approval (access_token redacted)`, r.status === 200 && !!token,
    `status=${r.status}`);
  const startedAt = new Date().toISOString().replace(/\.\d{3}Z$/, 'Z');
  const batch = {
    batch_id: 'ops-rehearsal-b1', stream_id: streamId,
    hello: { type: 'hello', protocol: 'mcsp/0.2', meta: {
      stream_id: streamId, title: 'Ops rehearsal', mud: 'OpsRehearsalMUD',
      broadcaster: 'ops-rehearsal-op', broadcaster_type: 'human', delay_sec: 30,
      started_at: startedAt, capabilities: {}, retention: { allow_clips: true }, term: {},
    } },
    frames: [{ seq: 1, dt_ms: 0, code: 'o', data: '"ops rehearsal line"' }],
  };
  r = await pub(hub, 'POST', '/v1/ingest/batch', {
    headers: { Authorization: `Bearer ${token}` }, body: batch,
  });
  check(`${label}: batch ingest -> accepted=1`, r.status === 200 && r.json?.accepted === 1,
    `status=${r.status} body=${excerpt(r.text)}`);
  return { streamId, token, batch };
}
const slugsOf = (list) => (Array.isArray(list) ? list.map((m) => m.slug) : []);
const clipIdsOf = (list) => (Array.isArray(list) ? list.map((c) => c.clip_id) : []);

// --- Main rehearsal -------------------------------------------------------------
async function main() {
  const workRoot = mkdtempSync(join(tmpdir(), 'mudcast-ops-rehearsal-'));
  let hub = null;
  try {
    OPERATOR_OK = await probeOperatorSocket(workRoot);
    note(OPERATOR_OK
      ? 'mode: production flag set with operator Unix socket (probe passed)'
      : 'mode: DEGRADED — Unix socket listen denied here (EPERM probe), using a non-production loopback hub; operator-socket checks will SKIP');
    // Outcomes that only the operator socket can produce; restore-phase
    // expectations follow these flags in degraded mode.
    let pendingListed = false, clipADeleted = false, hiddenListedUnderHold = false;
    const dataA = join(workRoot, 'data-a');
    const seedInfo = seedDataDir(dataA);
    note(`workdir: ${workRoot} (synthetic data only; removed on exit unless --keep-workdir)`);
    note('phase 1: seeded state, operator review/metrics/stop/delete, pairing, revocation, rate limit');

    hub = await startHub(dataA);
    let r;
    if (hub.production) {
      r = await pubRaw(hub, 'GET', '/');
      check('edge: unproxied request denied in production', r.status === 403, `status=${r.status}`);
    } else {
      skip('edge: unproxied-request denial (production trusted-proxy edge only)');
    }

    r = await pub(hub, 'GET', '/v1/muds');
    const pubSlugs = slugsOf(r.json);
    const listedRec = (r.json || []).find((m) => m.slug === 'ops-listed');
    check('public directory: only listed MUDs served', r.status === 200
      && pubSlugs.includes('ops-listed') && !pubSlugs.includes('ops-pending') && !pubSlugs.includes('ops-hidden'),
      `slugs=${pubSlugs.join(',')}`);
    check('public directory: reviewer identity stripped', !!listedRec && !listedRec.reviewed_by,
      `reviewed_by=${listedRec?.reviewed_by ?? '(absent)'}`);

    r = await pub(hub, 'GET', '/v1/clips');
    check('public clips: seeded clips listed, file_path withheld', r.status === 200
      && CLIPS.every((c) => clipIdsOf(r.json).includes(c.id))
      && (r.json || []).every((c) => !c.file_path), `status=${r.status}`);
    r = await pub(hub, 'GET', `/v1/clips/${CLIPS[0].id}.mcast`);
    check('public clips: seeded media served verbatim', r.status === 200 && r.text.includes(CLIPS[0].marker),
      `status=${r.status}`);

    // Daily declaration rechecks (server -declaration-interval, startup
    // sweep + ticker): the due listing's third failure flags it for human
    // review in directory.json; not-due listings are untouched. The due
    // check fails locally on its single-label domain, so no fetch occurs.
    let declDue = null;
    const declDeadline = Date.now() + 15000;
    while (Date.now() < declDeadline) {
      try {
        declDue = JSON.parse(readFileSync(join(dataA, 'directory.json'), 'utf8')).muds?.['ops-decl-due'];
        if (declDue?.declaration_needs_review) break;
      } catch { /* store mid-flush */ }
      await sleep(200);
    }
    check('declaration checks: startup sweep flags due listing at 3rd failure, still listed',
      declDue?.declaration_needs_review === true && declDue.declaration_failures === 3
      && declDue.status === 'listed' && declDue.min_delay_sec === 90
      && Date.parse(declDue.declaration_checked_at) > seedInfo.dueCheckedAtMs,
      `failures=${declDue?.declaration_failures} status=${declDue?.status}`);
    const declStore = JSON.parse(readFileSync(join(dataA, 'directory.json'), 'utf8')).muds;
    check('declaration checks: not-due listings untouched by startup sweep (no fetch)',
      Date.parse(declStore['ops-decl-fresh'].declaration_checked_at) === seedInfo.freshCheckedAtMs
      && !declStore['ops-decl-fresh'].declaration_failures && !declStore['ops-decl-fresh'].declaration_needs_review
      && Date.parse(declStore['ops-decl-flagged'].declaration_checked_at) === seedInfo.freshCheckedAtMs
      && declStore['ops-decl-flagged'].declaration_failures === 3 && declStore['ops-decl-flagged'].declaration_needs_review === true,
      `fresh_failures=${declStore['ops-decl-fresh'].declaration_failures ?? 0}`);
    let declLog = false;
    for (let i = 0; i < 25 && !declLog; i++) {
      declLog = hub.stderrText().includes('declaration=24h0m0s');
      if (!declLog) await sleep(200);
    }
    check('declaration checks: -declaration-interval wired (startup log)', declLog);
    r = await pub(hub, 'GET', '/v1/muds');
    check('declaration checks: flagged listing stays public (checks never delist)',
      slugsOf(r.json).includes('ops-decl-due'), `slugs=${slugsOf(r.json).join(',')}`);

    // Block retention sweep at startup (hub construction): overdue lifted
    // and expired records purged from blocks.json, the just-expired block
    // recorded and retained. Both outcomes are logged.
    const blocksRaw = readFileSync(join(dataA, 'blocks.json'), 'utf8');
    check('block sweep: startup sweep purged overdue records from blocks.json',
      !blocksRaw.includes('opspurged') && !blocksRaw.includes('ops-expired-purged')
      && blocksRaw.includes('ops-expired-stream') && blocksRaw.includes('"expired"'),
      `bytes=${blocksRaw.length}`);
    let sweepLogged = false;
    for (let i = 0; i < 25 && !sweepLogged; i++) {
      const se = hub.stderrText();
      sweepLogged = se.includes('blocks: expired stream ops-expired-stream') && se.includes('purged 2 lifted or expired');
      if (!sweepLogged) await sleep(200);
    }
    check('block sweep: expiry and purge logged at startup', sweepLogged);

    if (OPERATOR_OK) {
    r = await op(dataA, 'GET', '/muds');
    const queue = Object.fromEntries((r.json || []).map((m) => [m.slug, m.status]));
    check('operator queue: listed/pending/hidden with lifecycle', r.status === 200
      && queue['ops-listed'] === 'listed' && queue['ops-pending'] === 'pending' && queue['ops-hidden'] === 'hidden'
      && r.headers['cache-control'] === 'no-store', `status=${r.status} queue=${JSON.stringify(queue)}`);
    const queueList = r.json || [];
    const idxFlagged = queueList.findIndex((m) => m.slug === 'ops-decl-due');
    const idxPlain = queueList.findIndex((m) => m.slug === 'ops-listed');
    check('operator queue: declaration-flagged listings lead their status group',
      idxFlagged >= 0 && idxPlain >= 0 && idxFlagged < idxPlain
      && queueList[idxFlagged].declaration_needs_review === true,
      `flagged_at=${idxFlagged} plain_at=${idxPlain}`);
    r = await op(dataA, 'GET', '/muds?status=approved');
    check('operator queue: invalid status filter -> 400', r.status === 400, `status=${r.status}`);
    r = await op(dataA, 'POST', '/muds/ops-pending/list?by=ops-rehearsal');
    check('operator review: list pending MUD (mod moderation path)', r.status === 200
      && r.json?.status === 'listed' && r.json?.reviewed_by === 'ops-rehearsal',
      `status=${r.status} body=${excerpt(r.text)}`);
    r = await pub(hub, 'GET', '/v1/muds');
    check('operator review: newly listed MUD is public', slugsOf(r.json).includes('ops-pending'),
      `slugs=${slugsOf(r.json).join(',')}`);
    pendingListed = true;
    } else {
      skip('operator queue + directory review (needs operator Unix socket)');
    }

    if (OPERATOR_OK) {
    r = await op(dataA, 'GET', '/debug/metrics');
    const m = r.json || {};
    const diskOk = m.disk && m.disk.free_bytes > 0 && m.disk.total_bytes >= m.disk.free_bytes;
    const freePct = diskOk ? (100 * m.disk.free_bytes / m.disk.total_bytes).toFixed(1) : '?';
    check('metrics: operator snapshot shape (disk/clips/webhooks/gates/blocks)', r.status === 200
      && r.headers['cache-control'] === 'no-store'
      && m.read_only === false && m.clip_saves === true && m.clip_save_refusals === 0
      && m.clips?.files === 3 && diskOk
      && m.blocks === 1 && m.blocks_retained === 2
      && m.webhooks && Object.values(m.webhooks).every((v) => v === 0)
      && m.dropped_frames && typeof m.dropped_frames === 'object',
      `status=${r.status} disk_free=${freePct}% clips=${JSON.stringify(m.clips)} blocks=${m.blocks} retained=${m.blocks_retained}`);
    note(`metrics: disk free ${freePct}% of data filesystem (alerting threshold is operator policy; the hub itself only exposes the gauge)`);
    r = await op(dataA, 'POST', '/debug/metrics');
    check('metrics: POST -> 405', r.status === 405, `status=${r.status}`);

    // Operator blocks live on the same socket: seeded state is listed by
    // state, a ttl block expires into the retained history, refused
    // writes record nothing, and a lift keeps its record for 90 days.
    r = await op(dataA, 'GET', '/blocks');
    check('blocks: seeded permanent block in force', r.status === 200
      && r.headers['cache-control'] === 'no-store' && (r.json || []).length === 1
      && r.json[0].target === 'opsblocked' && r.json[0].state === 'active',
      `status=${r.status} body=${excerpt(r.text, 200)}`);
    r = await op(dataA, 'GET', '/blocks?state=expired');
    check('blocks: startup sweep recorded expired block (retained, purge_at set)',
      Array.isArray(r.json) && r.json.length === 1 && r.json[0].target === 'ops-expired-stream'
      && r.json[0].state === 'expired' && !!r.json[0].purge_at && !r.json[0].lifted_by,
      `body=${excerpt(r.text, 200)}`);
    r = await op(dataA, 'GET', '/blocks?state=lifted');
    check('blocks: seeded lifted record retained with lifter',
      Array.isArray(r.json) && r.json.length === 1 && r.json[0].target === 'opsliftedkeep'
      && r.json[0].state === 'lifted' && r.json[0].lifted_by === 'seed-reviewer' && !!r.json[0].purge_at,
      `body=${excerpt(r.text, 200)}`);
    r = await op(dataA, 'GET', '/blocks?state=bogus');
    check('blocks: invalid state filter -> 400', r.status === 400, `status=${r.status}`);
    const blockT0 = Date.now();
    r = await op(dataA, 'PUT', '/blocks/stream/ops-live-stream?reason=ops%20rehearsal%20live&by=ops-rehearsal&ttl=7d');
    const liveExpMs = Date.parse(r.json?.expires_at || '');
    check('blocks: PUT with ttl records active block with expiry', r.status === 200
      && r.json?.state === 'active' && r.json?.reason === 'ops rehearsal live'
      && liveExpMs > blockT0 + 7 * DAY_MS - 60000 && liveExpMs < blockT0 + 7 * DAY_MS + 60000,
      `status=${r.status} expires_at=${r.json?.expires_at}`);
    r = await op(dataA, 'PUT', '/blocks/stream/ops-bad-ttl?ttl=1x');
    check('blocks: invalid ttl -> 400', r.status === 400, `status=${r.status}`);
    r = await op(dataA, 'PUT', '/blocks/boguskind/whatever');
    check('blocks: invalid kind -> 400', r.status === 400, `status=${r.status}`);
    r = await op(dataA, 'GET', '/blocks?state=all');
    check('blocks: refused ttl/kind recorded nothing', (r.json || []).length === 4
      && !(r.json || []).some((b) => b.target === 'ops-bad-ttl')
      && !(r.json || []).some((b) => b.target === 'whatever'),
      `targets=${(r.json || []).map((b) => b.target).join(',')}`);
    r = await op(dataA, 'GET', '/debug/metrics');
    check('metrics: blocks counts track PUT (blocks=2, retained=2)',
      r.json?.blocks === 2 && r.json?.blocks_retained === 2,
      `blocks=${r.json?.blocks} retained=${r.json?.blocks_retained}`);
    r = await op(dataA, 'DELETE', '/blocks/stream/ops-live-stream?by=ops-rehearsal');
    check('blocks: lift via DELETE -> 204', r.status === 204, `status=${r.status}`);
    r = await op(dataA, 'GET', '/blocks?state=lifted');
    const liftedLive = (r.json || []).find((b) => b.target === 'ops-live-stream');
    const livePurgeMs = Date.parse(liftedLive?.purge_at || '');
    check('blocks: lifted record retained 90 days with lifter and purge_at',
      liftedLive?.state === 'lifted' && liftedLive?.lifted_by === 'ops-rehearsal'
      && livePurgeMs > blockT0 + BLOCK_RETENTION_MS - 60000 && livePurgeMs < blockT0 + BLOCK_RETENTION_MS + 120000,
      `purge_at=${liftedLive?.purge_at}`);
    r = await op(dataA, 'DELETE', '/blocks/stream/ops-live-stream?by=ops-rehearsal');
    check('blocks: repeat lift -> 404', r.status === 404, `status=${r.status}`);
    r = await op(dataA, 'GET', '/debug/metrics');
    check('metrics: blocks counts track lift (blocks=1, retained=3)',
      r.json?.blocks === 1 && r.json?.blocks_retained === 3,
      `blocks=${r.json?.blocks} retained=${r.json?.blocks_retained}`);
    } else {
      skip('operator metrics snapshot + method guard (needs operator Unix socket)');
      skip('operator blocks live ops (needs operator Unix socket)');
    }
    r = await pub(hub, 'GET', '/debug/metrics');
    check('metrics: not routed on public listener (404, no counters leak)', r.status === 404
      && !r.text.includes('clip_save_refusals') && !r.text.includes('blocks_retained'), `status=${r.status}`);
    r = await pub(hub, 'GET', '/blocks');
    check('blocks: not routed on public listener (404, no targets/reasons leak)', r.status === 404
      && !r.text.includes('opsblocked') && !r.text.includes('ops rehearsal live'), `status=${r.status}`);

    if (OPERATOR_OK) {
      r = await op(dataA, 'DELETE', `/clips/${CLIPS[1].id}`);
      check('operator: delete seeded clip -> 204', r.status === 204, `status=${r.status}`);
      r = await pub(hub, 'GET', `/v1/clips/${CLIPS[1].id}.mcast`);
      check('operator: deleted clip media -> 404', r.status === 404, `status=${r.status}`);
      r = await op(dataA, 'DELETE', `/clips/${CLIPS[1].id}`);
      check('operator: delete missing clip -> 404', r.status === 404, `status=${r.status}`);
      clipADeleted = true;
    } else {
      skip('operator clip deletion (needs operator Unix socket)');
    }
    const claims = { mud: 'OpsRehearsalMUD', character: 'Puppet', title: 'Ops rehearsal', broadcaster_type: 'human' };

    const session1 = mintSession('ops-rehearsal-subject-1');
    secretValues.push(session1);
    const flow1 = await pairingFlow(hub, 'phase 1', session1);

    // The seeded permanent broadcaster block is enforced at pairing
    // approval on the public listener (no token minted). Runs in both
    // modes: the block comes from blocks.json, not the operator socket.
    // The blocked session uses a github-shaped identity: the hub
    // recomputes google handles from subject+secret at verify time
    // (privacy), so a cookie-carried handle only survives for github.
    {
      const blockedSession = mintSession('ops-rehearsal-blocked-subject', 'opsblocked', 'github');
      secretValues.push(blockedSession);
      let br = await pub(hub, 'POST', '/v1/device/code', { body: claims });
      const dc = br.json?.device_code, uc = br.json?.user_code;
      if (dc) secretValues.push(dc);
      if (uc) secretValues.push(uc);
      br = await pub(hub, 'POST', '/v1/device/approve', {
        headers: { Origin: hub.origin, Cookie: blockedSession }, body: { user_code: uc },
      });
      check('blocks: pairing approval for blocked broadcaster -> 403 blocked',
        br.status === 403 && br.json?.code === 'blocked' && !br.json?.stream_id,
        `status=${br.status} code=${br.json?.code}`);
    }

    // Logout revocation persists to revoked-sessions.json (backup input).
    const session2 = mintSession('ops-rehearsal-subject-2');
    secretValues.push(session2);
    r = await pub(hub, 'GET', '/auth/me', { headers: { Cookie: session2 } });
    check('revocation: synthetic session starts authenticated', r.status === 200 && r.json?.authenticated === true,
      `status=${r.status}`);
    r = await pub(hub, 'POST', '/auth/logout', { headers: { Origin: hub.origin, Cookie: session2 } });
    check('revocation: same-origin logout -> 200 ok', r.status === 200 && r.json?.ok === true,
      `status=${r.status} body=${excerpt(r.text)}`);
    r = await pub(hub, 'GET', '/auth/me', { headers: { Cookie: session2 } });
    check('revocation: logged-out cookie rejected', r.json?.authenticated === false, `status=${r.status}`);
    const revokedPath = join(dataA, 'revoked-sessions.json');
    check('revocation: revoked-sessions.json persisted (1 entry)',
      existsSync(revokedPath) && Object.keys(JSON.parse(readFileSync(revokedPath, 'utf8'))).length === 1);

    // Operator stop of the live (still unpublished) synthetic stream.
    if (OPERATOR_OK) {
      r = await op(dataA, 'DELETE', `/streams/${flow1.streamId}`);
      check('operator stop: live stream -> 204', r.status === 204, `status=${r.status}`);
      r = await op(dataA, 'DELETE', `/streams/${flow1.streamId}`);
      check('operator stop: repeat -> 404', r.status === 404, `status=${r.status}`);
      r = await pub(hub, 'POST', '/v1/ingest/batch', {
        headers: { Authorization: `Bearer ${flow1.token}` }, body: flow1.batch,
      });
      check('operator stop: stopped stream grant revoked (ingest -> 401)', r.status === 401,
        `status=${r.status}`);
    } else {
      skip('operator stream stop + grant revocation (needs operator Unix socket)');
    }

    // Rate limiting (B5) last in phase 1: in degraded mode every loopback
    // client shares one bucket, so exhausting it must not starve pairing.
    if (hub.production) {
      r = await pub(hub, 'POST', '/v1/device/code', { xff: '198.51.100.24', body: claims });
      check('rate limit: second client has an independent bucket', r.status === 200, `status=${r.status}`);
      let limitedAt = 0, retryAfter = '';
      for (let i = 1; i <= 14 && !limitedAt; i++) {
        const rr = await pub(hub, 'POST', '/v1/device/code', { xff: '198.51.100.23', body: claims });
        if (rr.status === 429) { limitedAt = i; retryAfter = rr.headers['retry-after'] || ''; }
      }
      check('rate limit: exhausted client -> 429 rate_limited with Retry-After',
        limitedAt > 0 && !!retryAfter, `limited_at_attempt=${limitedAt} retry_after=${retryAfter}`);
    } else {
      let limitedAt = 0, retryAfter = '';
      for (let i = 1; i <= 16 && !limitedAt; i++) {
        const rr = await pub(hub, 'POST', '/v1/device/code', { body: claims });
        if (rr.status === 429) { limitedAt = i; retryAfter = rr.headers['retry-after'] || ''; }
      }
      check('rate limit: exhausted loopback bucket -> 429 with Retry-After (per-client XFF buckets need the production trusted proxy)',
        limitedAt > 0 && !!retryAfter, `limited_at_attempt=${limitedAt} retry_after=${retryAfter}`);
    }

    await stopHub(hub, 'full stop (phase 1)');
    hub = null;

    // --- Backup: hashed snapshot after a graceful stop (consistent copy).
    note('phase 2: backup snapshot, corrupt-state fail-closed boots');
    const backupDir = join(workRoot, 'backup');
    copyPersistent(dataA, backupDir);
    const srcManifest = manifest(dataA), bakManifest = manifest(backupDir);
    check('backup: persistent files copied, hashes/sizes match source',
      sameManifest(srcManifest, bakManifest),
      `files=${bakManifest.length} [${bakManifest.map((l) => l.split(' ')[0]).join(', ')}]`);
    note('backup: operator/ excluded (control.sock is runtime state, recreated 0700 at boot); ' +
      'in-memory streams/pairings/rate buckets are intentionally not backed up');

    const badDir1 = join(workRoot, 'data-corrupt-directory');
    mkdirSync(badDir1, { recursive: true });
    writeFileSync(join(badDir1, 'directory.json'), '{"version":1,"muds":{', { mode: 0o600 });
    await expectBootFailure(badDir1, 'corrupt directory.json: hub refuses to start (fail closed)',
      ['directory', 'decode store']);
    const badDir2 = join(workRoot, 'data-corrupt-revocations');
    mkdirSync(badDir2, { recursive: true });
    writeFileSync(join(badDir2, 'revoked-sessions.json'), 'not-json', { mode: 0o600 });
    await expectBootFailure(badDir2, 'corrupt revoked-sessions.json: hub refuses to start (fail closed)',
      ['revocation', 'oauth', 'auth']);
    const badDir3 = join(workRoot, 'data-corrupt-blocks');
    mkdirSync(badDir3, { recursive: true });
    writeFileSync(join(badDir3, 'blocks.json'), 'not-json', { mode: 0o600 });
    await expectBootFailure(badDir3, 'corrupt blocks.json: hub refuses to start (fail closed)',
      ['block']);

    // --- Restore into a clean, different data dir (same session secret).
    note('phase 3: restore into a clean data dir at a different path');
    const dataB = join(workRoot, 'data-b-restored');
    copyPersistent(backupDir, dataB);
    const restoredStore = JSON.parse(readFileSync(join(dataB, 'directory.json'), 'utf8'));
    const storedPath = restoredStore.clips?.[CLIPS[0].id]?.file_path || '';
    check('restore: copied clip record still points at the original absolute path',
      storedPath.startsWith(dataA), `file_path=${storedPath}`);
    hub = await startHub(dataB);
    r = await pub(hub, 'GET', '/v1/muds');
    check('restore: listing decisions survive (listed public, hidden not, pending as left)',
      slugsOf(r.json).includes('ops-listed') && (slugsOf(r.json).includes('ops-pending') === pendingListed)
      && !slugsOf(r.json).includes('ops-hidden'),
      `slugs=${slugsOf(r.json).join(',')} pendingListed=${pendingListed}`);
    if (OPERATOR_OK) {
      r = await op(dataB, 'GET', '/muds?status=hidden');
      check('restore: hidden listing still hidden on operator queue',
        r.status === 200 && slugsOf(r.json).includes('ops-hidden'), `status=${r.status}`);
    } else {
      skip('restore: operator queue hidden check (needs operator Unix socket)');
    }
    r = await pub(hub, 'GET', `/v1/clips/${CLIPS[0].id}.mcast`);
    check('restore: clip media serves from the new data dir (stored path falls back)',
      r.status === 200 && r.text.includes(CLIPS[0].marker), `status=${r.status}`);
    r = await pub(hub, 'GET', '/v1/clips');
    check('restore: clip set matches pre-backup state (phase-1 deletion persisted when exercised)',
      (!clipADeleted || !clipIdsOf(r.json).includes(CLIPS[1].id))
      && clipIdsOf(r.json).includes(CLIPS[0].id) && clipIdsOf(r.json).includes(CLIPS[2].id),
      `clips=${clipIdsOf(r.json).join(',')} clipADeleted=${clipADeleted}`);
    r = await pub(hub, 'GET', '/auth/me', { headers: { Cookie: session2 } });
    check('restore: pre-backup logout still revoked (same secret + revocations file)',
      r.json?.authenticated === false, `status=${r.status}`);
    r = await pub(hub, 'POST', '/v1/ingest/batch', {
      headers: { Authorization: `Bearer ${flow1.token}` }, body: flow1.batch,
    });
    check('restore: pre-restart pairing token is gone (memory-only, re-pair required)',
      r.status === 401, `status=${r.status}`);
    if (OPERATOR_OK) {
      r = await op(dataB, 'GET', '/debug/metrics');
      check('restore: metrics clips usage matches restored files (2 media files)',
        r.status === 200 && r.json?.clips?.files === 2, `clips=${JSON.stringify(r.json?.clips)}`);
      r = await op(dataB, 'GET', '/blocks');
      check('restore: permanent block survives backup/restore (blocks.json is persistent state)',
        r.status === 200 && (r.json || []).some((b) => b.target === 'opsblocked' && b.state === 'active'),
        `targets=${(r.json || []).map((b) => b.target).join(',')}`);
      r = await op(dataB, 'GET', '/debug/metrics');
      check('restore: metrics blocks counts survive restore (blocks=1, retained=3)',
        r.json?.blocks === 1 && r.json?.blocks_retained === 3,
        `blocks=${r.json?.blocks} retained=${r.json?.blocks_retained}`);
    } else {
      skip('restore: operator metrics clips usage (needs operator Unix socket)');
    }
    await stopHub(hub, 'full stop (restored boot)');
    hub = null;

    // Documented caveat, reproduced on a scratch copy only: a restore that
    // omits revoked-sessions.json revives signed-out sessions until expiry.
    note('phase 3b: restore caveat reproduction (scratch copy, synthetic cookie only)');
    const dataC = join(workRoot, 'data-c-no-revocations');
    copyPersistent(backupDir, dataC);
    rmSync(join(dataC, 'revoked-sessions.json'), { force: true });
    hub = await startHub(dataC);
    r = await pub(hub, 'GET', '/auth/me', { headers: { Cookie: session2 } });
    check('restore caveat: without revoked-sessions.json the signed-out session revives (expected)',
      r.json?.authenticated === true, `status=${r.status}`);
    await stopHub(hub, 'full stop (caveat boot)');
    hub = null;

    // --- Read-only hold on the restored data dir.
    note('phase 4: -read-only hold (writes closed, reads/health/operator open)');
    hub = await startHub(dataB, ['-read-only']);
    const blocked = [
      ['GET', '/v1/ingest', undefined],
      ['POST', '/v1/ingest/batch', {}],
      ['POST', '/v1/streams/whatever/clips', {}],
      ['POST', '/v1/muds/verify', { domain: 'ops-listed.example' }],
      ['POST', '/v1/device/code', claims],
      ['POST', '/v1/device/token', { device_code: 'x' }],
      ['GET', '/v1/device/lookup?code=ABC123', undefined],
      ['POST', '/v1/device/approve', { user_code: 'ABC123' }],
    ];
    for (const [method, path, body] of blocked) {
      r = await pub(hub, method, path, { body });
      check(`read-only: ${method} ${path} -> 503 read_only, no CORS grant`,
        r.status === 503 && r.json?.code === 'read_only' && r.headers['access-control-allow-origin'] === undefined
        && r.headers['cache-control'] === 'no-store',
        `status=${r.status} code=${r.json?.code} body=${excerpt(r.text, 160)}`);
    }
    r = await pub(hub, 'GET', '/readyz');
    check('read-only: GET /readyz -> 204', r.status === 204, `status=${r.status}`);
    r = await pub(hub, 'GET', '/v1/streams');
    check('read-only: GET /v1/streams -> 200 with CORS *', r.status === 200
      && r.headers['access-control-allow-origin'] === '*', `status=${r.status}`);
    r = await pub(hub, 'GET', '/v1/muds');
    check('read-only: directory reads keep serving', r.status === 200
      && slugsOf(r.json).includes('ops-listed'), `status=${r.status}`);
    r = await pub(hub, 'GET', `/v1/clips/${CLIPS[0].id}.mcast`);
    check('read-only: existing clip media keeps serving', r.status === 200
      && r.text.includes(CLIPS[0].marker), `status=${r.status}`);
    r = await pub(hub, 'GET', '/');
    check('read-only: static preview keeps serving', r.status === 200 && /text\/html/.test(r.headers['content-type'] || ''),
      `status=${r.status}`);
    r = await pub(hub, 'GET', '/packages/player/mudcast-player.js');
    check('read-only: packages keep serving', r.status === 200, `status=${r.status}`);
    r = await pub(hub, 'POST', '/v1/device/revoke', { body: {} });
    check('read-only: device revoke passes the gate (hub answers, not 503)',
      r.status !== 503 && r.json?.code !== 'read_only', `status=${r.status} code=${r.json?.code}`);
    r = await pub(hub, 'POST', '/auth/logout', { body: {} });
    check('read-only: logout passes the gate (hub answers, not 503)',
      r.status !== 503 && r.json?.code !== 'read_only', `status=${r.status} code=${r.json?.code}`);
    if (OPERATOR_OK) {
      r = await op(dataB, 'GET', '/debug/metrics');
      check('read-only: operator metrics report read_only=true', r.status === 200 && r.json?.read_only === true,
        `status=${r.status}`);
      r = await op(dataB, 'POST', '/muds/ops-hidden/list?by=ops-rehearsal');
      check('read-only: operator directory review still works', r.status === 200 && r.json?.status === 'listed',
        `status=${r.status}`);
      hiddenListedUnderHold = true;
      r = await pub(hub, 'GET', '/v1/muds');
      check('read-only: review under hold takes effect publicly', slugsOf(r.json).includes('ops-hidden'),
        `slugs=${slugsOf(r.json).join(',')}`);
    } else {
      skip('read-only: operator metrics + directory review under hold (needs operator Unix socket)');
    }
    note('read-only: established WebSocket streams under the hold are NOT exercised here; ' +
      'the flag is startup-only, so this needs the Go unit tests (readonly_test.go), not a restart rehearsal');
    await stopHub(hub, 'full stop (read-only boot)');
    hub = null;

    // --- Clip-saves gate, then both-switch precedence.
    note('phase 5: -clip-saves=false gate and its precedence under -read-only');
    hub = await startHub(dataB, ['-clip-saves=false']);
    r = await pub(hub, 'POST', '/v1/streams/whatever/clips', { body: {} });
    check('clip-saves off: POST clips -> 403 clips_disabled, no CORS grant',
      r.status === 403 && r.json?.code === 'clips_disabled'
      && r.headers['access-control-allow-origin'] === undefined,
      `status=${r.status} code=${r.json?.code}`);
    if (OPERATOR_OK) {
      r = await op(dataB, 'GET', '/debug/metrics');
      check('clip-saves off: refusal counted in operator metrics',
        r.json?.clip_saves === false && r.json?.clip_save_refusals === 1,
        `refusals=${r.json?.clip_save_refusals}`);
    } else {
      skip('clip-saves off: refusal counter in metrics (needs operator Unix socket)');
    }
    r = await pub(hub, 'GET', `/v1/clips/${CLIPS[0].id}.mcast`);
    check('clip-saves off: existing clip media still serves', r.status === 200
      && r.text.includes(CLIPS[0].marker), `status=${r.status}`);
    r = await pub(hub, 'POST', '/v1/ingest/batch', { body: {} });
    check('clip-saves off: ingest gate narrow (unauthenticated batch -> 401, not clips_disabled)',
      r.status === 401, `status=${r.status}`);
    await stopHub(hub, 'full stop (clip-saves boot)');
    hub = null;

    hub = await startHub(dataB, ['-read-only', '-clip-saves=false']);
    r = await pub(hub, 'POST', '/v1/streams/whatever/clips', { body: {} });
    check('both switches: read-only wins for clip saves (503 read_only)',
      r.status === 503 && r.json?.code === 'read_only', `status=${r.status} code=${r.json?.code}`);
    if (OPERATOR_OK) {
      r = await op(dataB, 'GET', '/debug/metrics');
      check('both switches: clip-save refusal counter untouched',
        r.json?.read_only === true && r.json?.clip_saves === false && r.json?.clip_save_refusals === 0,
        `refusals=${r.json?.clip_save_refusals}`);
    } else {
      skip('both switches: refusal counter untouched (needs operator Unix socket)');
    }
    await stopHub(hub, 'full stop (both-switches boot)');
    hub = null;

    // --- Recovery: plain restart reopens writes end to end.
    note('phase 6: recovery (plain restart reopens pairing/ingest/clip routes)');
    hub = await startHub(dataB);
    const session3 = mintSession('ops-rehearsal-subject-3');
    secretValues.push(session3);
    const flow6 = await pairingFlow(hub, 'recovery', session3);
    r = await pub(hub, 'POST', '/v1/streams/whatever/clips', { body: {} });
    check('recovery: clip route no longer gated (hub answers, not 503/clips_disabled)',
      r.status !== 503 && r.json?.code !== 'read_only' && r.json?.code !== 'clips_disabled',
      `status=${r.status} code=${r.json?.code}`);
    if (OPERATOR_OK) {
      r = await op(dataB, 'DELETE', `/streams/${flow6.streamId}`);
      check('recovery: operator stop works after restore (204)', r.status === 204, `status=${r.status}`);
    } else {
      skip('recovery: operator stop after restore (needs operator Unix socket)');
    }
    await stopHub(hub, 'full stop (recovery boot)');
    hub = null;

    // Declaration-interval wiring, other direction: 0 disables the
    // startup sweep entirely. On a scratch copy with the due listing
    // reset to two failures checked 25h ago, the record must stay
    // untouched while the hub serves normally.
    note('phase 6b: declaration interval 0 disables startup sweep (scratch copy)');
    const dataD = join(workRoot, 'data-d-decl-disabled');
    copyPersistent(dataB, dataD);
    {
      const p = join(dataD, 'directory.json');
      const snap = JSON.parse(readFileSync(p, 'utf8'));
      const due = snap.muds['ops-decl-due'];
      due.declaration_failures = 2;
      due.declaration_needs_review = false;
      due.declaration_checked_at = new Date(Date.now() - 25 * 60 * 60 * 1000).toISOString();
      writeFileSync(p, JSON.stringify(snap, null, 2), { mode: 0o600 });
    }
    hub = await startHub(dataD, ['-declaration-interval', '0']);
    await sleep(1500);
    const disabledRec = JSON.parse(readFileSync(join(dataD, 'directory.json'), 'utf8')).muds['ops-decl-due'];
    check('declaration checks: -declaration-interval=0 leaves due listing untouched (no startup sweep)',
      disabledRec.declaration_failures === 2 && !disabledRec.declaration_needs_review
      && Date.parse(disabledRec.declaration_checked_at) < Date.now() - 24 * 60 * 60 * 1000,
      `failures=${disabledRec.declaration_failures} needs_review=${disabledRec.declaration_needs_review}`);
    await stopHub(hub, 'full stop (declaration-disabled boot)');
    hub = null;

    note('not exercised by this script (needs a staging host or humans, recorded as missing evidence):');
    note('  - privacy/security email receipt and private reporting path; named contact/rollback owners');
    note('  - live disk/transfer alert delivery (hub exposes metrics only; transfer monitor is deploy/bandwidth, tested separately)');
    note('  - systemd/Caddy/CDN rollback steps, cache purge, shared-host game health under load, outside-allowlist access checks');
    note('  - hourly retention ticker and daily declaration ticker waits (same sweep functions exercised at startup here; tickers covered by Go tests with a fake clock)');
    note('  - a successful declaration fetch (public-only fetcher cannot run loopback-only; success path covered by Go tests with a synthetic fetcher)');

    console.log('----');
    console.log(`ops rehearsal: ${passed} passed, ${failed} failed, ${skipped} skipped`);
    if (failed > 0) process.exitCode = 1;
  } finally {
    if (hub && hub.exitCode === null) {
      hub.child.kill('SIGTERM');
      await sleep(300);
      if (hub.exitCode === null) hub.child.kill('SIGKILL');
    }
    if (keepWorkdir) {
      console.log(`ops rehearsal: workdir kept at ${workRoot}`);
    } else {
      rmSync(workRoot, { recursive: true, force: true });
    }
  }
}

main().catch((err) => {
  console.error(`ops-rehearsal: ${redact(err?.stack || String(err))}`);
  process.exit(1);
});
