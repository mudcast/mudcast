// Static safety checks for scripts/ops-rehearsal.mjs (B5/B6 offline
// rehearsal). Run with: node --test scripts/ops-rehearsal.test.mjs
// Offline, stdlib only. These assert the script's boundaries (loopback
// only, synthetic secrets, temp-dir cleanup, no host services, no
// external destinations); running the rehearsal itself is the evidence.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const src = readFileSync(join(root, 'scripts/ops-rehearsal.mjs'), 'utf8');

test('loopback only: binds 127.0.0.1, never a wildcard address', () => {
  assert.match(src, /'-addr', `127\.0\.0\.1:\$\{port\}`/, 'hub addr is loopback');
  assert.doesNotMatch(src, /0\.0\.0\.0/, 'no wildcard bind');
  assert.match(src, /freeLoopbackPort/, 'port chosen on loopback');
});

test('no external destinations: only a loopback https/http origin template', () => {
  const urls = src.match(/https?:\/\/[^\s"'`]+/g) || [];
  for (const u of urls) {
    assert.ok(u.includes('127.0.0.1'), `outbound URL must be loopback: ${u}`);
  }
  assert.doesNotMatch(src, /-webhooks-file|MUDCAST_DISCORD_WEBHOOK/, 'no webhook egress configured');
  assert.match(src, /'-mssp-interval', '0'/, 'MSSP crawler disabled');
});

test('no host services, containers, or publishing', () => {
  for (const banned of ['systemctl', 'docker ', 'sudo ', 'npm publish', 'gh release']) {
    assert.ok(!src.includes(banned), `no host command: ${banned.trim()}`);
  }
  // The one re-exec spawns this same script under node with a scrubbed env.
  assert.match(src, /spawnSync\(process\.execPath,\s*\n?\s*\[fileURLToPath\(import\.meta\.url\)/, 're-exec is self-only');
});

test('synthetic secrets, never printed', () => {
  assert.match(src, /randomBytes\(32\)\.toString\('hex'\)/, 'random synthetic session secret');
  assert.match(src, /ops-rehearsal-fake-client/, 'fake OAuth client id');
  assert.match(src, /'\[redacted\]'/, 'excerpt redaction present');
  assert.match(src, /device_code\|user_code/, 'pairing codes scrubbed from excerpts');
  assert.match(src, /access_token/, 'access token field scrubbed from excerpts');
  assert.ok(src.includes('([?&]code=)'), 'pairing code in verification_uri_complete scrubbed from excerpts');
  assert.match(src, /access_token redacted/, 'access token never printed');
  assert.doesNotMatch(src, /console\.log\([^)]*\)\s*`[^`]*\$\{(token|session\d|SESSION_SECRET)/, 'no secret interpolation in logs');
});

test('cleanup limited to its own temp workdir, graceful stop before kill', () => {
  assert.match(src, /mkdtempSync\(join\(tmpdir\(\), 'mudcast-ops-rehearsal-'\)\)/, 'unique temp workdir');
  assert.match(src, /rmSync\(workRoot, \{ recursive: true, force: true \}\)/, 'removes only its workdir');
  assert.match(src, /kill\('SIGTERM'\)/, 'SIGTERM first');
  assert.match(src, /kill\('SIGKILL'\)/, 'SIGKILL fallback only');
});

test('operator socket only under the data dir; production gated on probe', () => {
  assert.match(src, /join\(dataDir, 'operator', 'control\.sock'\)/, 'operator socket path under data dir');
  assert.match(src, /probeOperatorSocket/, 'unix-socket probe gates production mode');
  assert.match(src, /OPERATOR_OK \? 'https' : 'http'/, 'degraded mode drops production origin');
  assert.match(src, /skip\(/, 'unavailable operator checks SKIP loudly');
});

test('proxy env cannot route loopback off-host', () => {
  assert.match(src, /NODE_USE_ENV_PROXY/, 'env-proxy scrub present');
  assert.match(src, /MUDCAST_OPS_REHEARSAL_REEXEC/, 'one-shot re-exec guard present');
});

test('covers the B5/B6 surfaces it claims', () => {
  for (const needle of ['-read-only', '-clip-saves=false', 'read_only', 'clips_disabled',
    '/debug/metrics', 'revoked-sessions.json', 'directory.json', 'shutting down',
    'restore caveat', 'rate limit']) {
    assert.ok(src.includes(needle), `mentions ${needle}`);
  }
});

test('block retention sweep exercised via seeded blocks.json, not just live PUTs', () => {
  for (const needle of ['blocks.json', 'opsblocked', 'ops-expired-stream', 'opspurged',
    'ops-expired-purged', 'blocks: expired stream', 'purged 2 lifted or expired',
    '/blocks/stream/ops-live-stream', 'state=expired', 'state=lifted', 'blocks_retained',
    'BLOCK_RETENTION_MS']) {
    assert.ok(src.includes(needle), `mentions ${needle}`);
  }
});

test('declaration rechecks wired, with the due check failing locally (no fetch)', () => {
  for (const needle of ["'-declaration-interval', '24h'", "'-declaration-interval', '0'",
    'ops-decl-due', 'ops-decl-fresh', 'declaration_needs_review', 'declaration_failures']) {
    assert.ok(src.includes(needle), `mentions ${needle}`);
  }
  // The due listing's domain is a single label: canonicalisation rejects
  // it before any dial, keeping the rehearsal loopback-only. A dotted
  // domain on the DUE record would attempt a public fetch instead.
  assert.match(src, /domain: 'opsdecl'/, 'due record uses a single-label domain');
  assert.doesNotMatch(src, /'ops-decl-due':[^}]*\.example/, 'due domain is not a fetched .example name');
});
