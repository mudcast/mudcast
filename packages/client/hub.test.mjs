// Real loopback hub, synthetic data, temporary data directory.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { MUDcastBroadcaster } from './index.js';

const root = fileURLToPath(new URL('../..', import.meta.url));
let dir, hub, origin;

const wait = (ms) => new Promise((r) => setTimeout(r, ms));

before(async () => {
  dir = mkdtempSync(join(tmpdir(), 'mudcast-client-'));
  const binary = join(dir, 'hub');
  execFileSync('go', ['build', '-o', binary, './cmd/mudcast-server'], { cwd: root });
  const port = await new Promise((resolve) => {
    const server = createServer().listen(0, '127.0.0.1', () => {
      const { port: free } = server.address();
      server.close(() => resolve(free));
    });
  });
  origin = `http://127.0.0.1:${port}`;
  hub = spawn(binary, ['-addr', `127.0.0.1:${port}`, '-data-dir', join(dir, 'data'), '-require-auth'], {
    cwd: root,
    env: { PATH: process.env.PATH },
    stdio: 'ignore',
  });
  for (let i = 0; i < 100; i++) {
    try {
      if ((await fetch(`${origin}/v1/streams`)).ok) return;
    } catch {
      await wait(50);
    }
  }
  throw new Error('hub did not start');
}, { timeout: 120_000 });

after(() => {
  hub?.kill();
  rmSync(dir, { recursive: true, force: true });
});

async function paired(options) {
  const cast = new MUDcastBroadcaster({ hubUrl: origin, mud: 'Synthetic', title: 'test', ...options });
  const pairing = await cast.pair({ consent: true });
  const approved = await fetch(`${origin}/v1/device/approve`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Origin: origin },
    body: JSON.stringify({ user_code: pairing.userCode, broadcaster: 'tester' }),
  });
  assert.equal(approved.status, 200);
  await pairing.complete();
  return cast;
}

async function watch(streamId) {
  const messages = [];
  const socket = new WebSocket(`${origin.replace('http', 'ws')}/v1/watch/${encodeURIComponent(streamId)}`);
  socket.onmessage = (event) => messages.push(JSON.parse(event.data));
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
  return { messages, socket, text: () => JSON.stringify(messages) };
}

test('unpaired ingest is refused when the hub requires auth', async () => {
  const cast = new MUDcastBroadcaster({ hubUrl: origin });
  await assert.rejects(cast.start({ consent: true }), /401/);
  assert.equal(cast.status().state, 'error');
});

test('pairing lookup shows the requested delay (5s and explicit 0s), never a synthetic 0s', async () => {
  for (const [requested, wantEffective] of [[5, 5], [0, 0]]) {
    const cast = new MUDcastBroadcaster({ hubUrl: origin, mud: 'Synthetic', title: 'pair delay', delaySec: requested });
    const pairing = await cast.pair({ consent: true });
    const lookup = await (await fetch(`${origin}/v1/device/lookup?code=${encodeURIComponent(pairing.userCode)}`)).json();
    assert.equal(lookup.delay_sec, requested);
    assert.equal(typeof lookup.hub_min_delay_sec, 'number');
    const approved = await fetch(`${origin}/v1/device/approve`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Origin: origin },
      body: JSON.stringify({ user_code: pairing.userCode, broadcaster: 'tester' }),
    });
    assert.equal(approved.status, 200);
    await pairing.complete();
    await cast.start({ consent: true });
    // status().effectiveDelaySec comes from the hub ack at ingest, not the pairing claim.
    assert.equal(cast.status().effectiveDelaySec, wantEffective);
    assert.deepEqual(await cast.stop(), { confirmed: true });
  }
}, { timeout: 30_000 });

test('pair, publish and stop against the real hub', async () => {
  const cast = await paired({ delaySec: 0 });
  await cast.start({ consent: true });
  const viewer = await watch(cast.status().streamId);
  cast.writeOutput('visible synthetic line\r\n');
  cast.writeGMCP('Char.Vitals', { hp: 10 });
  await cast.flush();
  await wait(500);
  assert.match(viewer.text(), /visible synthetic line/);
  assert.match(viewer.text(), /Char\.Vitals/);
  assert.deepEqual(await cast.stop(), { confirmed: true });
  viewer.socket.close();
});

test('panic after stop still purges the delayed ring', async () => {
  const cast = await paired({ delaySec: 1, character: 'late' });
  await cast.start({ consent: true });
  const viewer = await watch(cast.status().streamId);
  cast.writeOutput('synthetic late secret\r\n');
  assert.deepEqual(await cast.stop(), { confirmed: true });
  assert.deepEqual(await cast.panic(), { confirmed: true });
  await wait(2000);
  assert.doesNotMatch(viewer.text(), /late secret/);
  viewer.socket.close();
}, { timeout: 30_000 });

test('panic purges delayed output before it publishes', async () => {
  const cast = await paired({ delaySec: 1, character: 'panicker' });
  await cast.start({ consent: true });
  const viewer = await watch(cast.status().streamId);
  cast.writeOutput('synthetic secret\r\n');
  await cast.flush();
  assert.deepEqual(await cast.panic(), { confirmed: true });
  await wait(2000);
  assert.doesNotMatch(viewer.text(), /synthetic secret/);
  assert.match(viewer.text(), /blackout/);
  viewer.socket.close();
}, { timeout: 30_000 });
