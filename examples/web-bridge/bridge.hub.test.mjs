// Real loopback hub integration for the web-bridge example. Builds
// cmd/mudcast-server into a temporary directory (needs Go), runs it on
// 127.0.0.1 with a temporary data directory, and drives the bridge only
// through its HTTP control endpoints. Synthetic text only.
// Run: node --test examples/web-bridge/bridge.hub.test.mjs
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createBridge, SYNTHETIC_LINES } from './bridge.mjs';

const root = fileURLToPath(new URL('../..', import.meta.url));
let dir, binary, hub, origin;
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const fastSleep = (ms) => new Promise((r) => setTimeout(r, Math.min(ms, 100)));

async function freePort() {
  return new Promise((resolve) => {
    const server = createServer().listen(0, '127.0.0.1', () => {
      const { port } = server.address();
      server.close(() => resolve(port));
    });
  });
}

async function startHub(args) {
  const port = await freePort();
  const proc = spawn(binary, ['-addr', `127.0.0.1:${port}`, '-data-dir', join(dir, `data-${port}`), ...args], {
    cwd: root,
    env: { PATH: process.env.PATH },
    stdio: 'ignore',
  });
  const hubOrigin = `http://127.0.0.1:${port}`;
  for (let i = 0; i < 100; i++) {
    try {
      if ((await fetch(`${hubOrigin}/v1/streams`)).ok) return { proc, hubOrigin };
    } catch {}
    await wait(50);
  }
  proc.kill();
  throw new Error('hub did not start');
}

before(async () => {
  dir = mkdtempSync(join(tmpdir(), 'mudcast-web-bridge-'));
  binary = join(dir, 'hub');
  execFileSync('go', ['build', '-o', binary, './cmd/mudcast-server'], { cwd: root });
  ({ proc: hub, hubOrigin: origin } = await startHub(['-require-auth']));
}, { timeout: 120_000 });

after(() => {
  hub?.kill();
  rmSync(dir, { recursive: true, force: true });
});

async function serving(bridge, t) {
  await new Promise((resolve) => bridge.server.listen(0, '127.0.0.1', resolve));
  const base = `http://127.0.0.1:${bridge.server.address().port}`;
  t.after(async () => {
    await bridge.stop().catch(() => {});
    await new Promise((r) => bridge.server.close(r));
  });
  return {
    post: async (path, body) => {
      const res = await fetch(base + path, {
        method: 'POST',
        headers: {
          Origin: base,
          'Content-Type': 'application/json',
          'X-MUDcast-Capability': bridge.controlCapability,
        },
        body: JSON.stringify(body ?? {}),
      });
      return { status: res.status, body: await res.json().catch(() => null) };
    },
    status: async () => (await fetch(base + '/status')).json(),
  };
}

async function goLive(http, sourceId = 'main') {
  const status = await http.status();
  if (!status.source.reviewed || status.source.boundSourceId !== sourceId) {
    const reviewed = await http.post('/review', { sourceId });
    assert.equal(reviewed.status, 200, JSON.stringify(reviewed.body));
  }
  const res = await http.post('/start');
  assert.ok([200, 202].includes(res.status), `start answered ${res.status}: ${JSON.stringify(res.body)}`);
  for (let i = 0; i < 100; i++) {
    const status = await http.status();
    if (status.state === 'live') return status;
    await wait(50);
  }
  throw new Error('bridge never went live');
}

// The test harness plays the human operator for its own synthetic code:
// it approves in a browser-equivalent POST, exactly as a person would.
// A real bridge must never do this for a real user.
async function approveSyntheticPairing(hubOrigin, pairing) {
  const approved = await fetch(`${hubOrigin}/v1/device/approve`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Origin: hubOrigin },
    body: JSON.stringify({ user_code: pairing.userCode, broadcaster: 'tester' }),
  });
  assert.equal(approved.status, 200);
}

async function watch(hubOrigin, streamId) {
  const messages = [];
  const socket = new WebSocket(`${hubOrigin.replace('http', 'ws')}/v1/watch/${encodeURIComponent(streamId)}`);
  socket.onmessage = (event) => messages.push(JSON.parse(event.data));
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
  return { socket, text: () => JSON.stringify(messages) };
}

async function waitFor(predicate, what) {
  for (let i = 0; i < 100; i++) {
    if (predicate()) return;
    await wait(50);
  }
  throw new Error(`timed out waiting for ${what}`);
}

test('approval, synthetic text and stop against a hub that requires auth', async (t) => {
  const bridge = createBridge({ hubUrl: origin, delaySec: 0, sleep: fastSleep, flushMs: 60_000 });
  const http = await serving(bridge, t);

  assert.equal((await http.post('/review', { sourceId: 'main' })).status, 200);
  const pairing = await http.post('/pair');
  assert.equal(pairing.status, 200);
  assert.ok(pairing.body.userCode);
  assert.ok(pairing.body.verificationUri.startsWith('http'));
  await approveSyntheticPairing(origin, pairing.body);

  const started = await goLive(http);
  assert.equal(started.paired, true);
  assert.equal(started.effectiveDelaySec, 0);

  const viewer = await watch(origin, started.streamId);
  t.after(() => viewer.socket.close());
  const sent = await http.post('/synthetic');
  assert.equal(sent.body.queued, true);
  await http.post('/flush');
  await waitFor(() => viewer.text().includes('synthetic room'), 'viewer to see the synthetic line');

  const stopped = await http.post('/stop');
  assert.equal(stopped.body.confirmed, true);
  assert.equal(stopped.body.status.state, 'stopped');
});

test('panic purges delayed synthetic text before it publishes', async (t) => {
  const bridge = createBridge({ hubUrl: origin, delaySec: 1, sleep: fastSleep, flushMs: 60_000 });
  const http = await serving(bridge, t);
  assert.equal((await http.post('/review', { sourceId: 'main' })).status, 200);
  const pairing = await http.post('/pair');
  await approveSyntheticPairing(origin, pairing.body);
  const started = await goLive(http);

  const viewer = await watch(origin, started.streamId);
  t.after(() => viewer.socket.close());
  const sent = await http.post('/output', { text: 'synthetic bridge secret\r\n', sourceId: 'main' });
  assert.equal(sent.body.queued, true);
  await http.post('/flush'); // hub now holds the line in its delay ring

  const panicked = await http.post('/panic');
  assert.equal(panicked.body.confirmed, true, JSON.stringify(panicked.body));
  await wait(1800);
  assert.doesNotMatch(viewer.text(), /bridge secret/);
  assert.match(viewer.text(), /blackout/);
}, { timeout: 30_000 });

test('the no-auth loopback path from the guide needs no pairing', async (t) => {
  const { proc, hubOrigin } = await startHub([]);
  t.after(() => proc.kill());
  const bridge = createBridge({ hubUrl: hubOrigin, delaySec: 0, flushMs: 60_000 });
  const http = await serving(bridge, t);

  const started = await goLive(http);
  assert.equal(started.paired, false);

  const viewer = await watch(hubOrigin, started.streamId);
  t.after(() => viewer.socket.close());
  await http.post('/synthetic');
  await http.post('/flush');
  await waitFor(() => viewer.text().includes(SYNTHETIC_LINES[0].trim()), 'viewer to see synthetic text without pairing');
  assert.equal((await http.post('/stop')).body.confirmed, true);
});
