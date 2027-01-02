// Offline tests for the web-bridge example: fake hub fetch, synthetic
// text only, loopback HTTP between the test and the bridge server.
// Run: node --test examples/web-bridge/bridge.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { request as httpRequest } from 'node:http';
import { createServer as createNetServer } from 'node:net';
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { Script } from 'node:vm';
import { createBridge, SYNTHETIC_LINES } from './bridge.mjs';

const reply = (body, status = 200) => new Response(JSON.stringify(body), { status });
const ackFor = (batch) => reply({ batch_id: batch.batch_id, accepted: batch.frames.length, deduplicated: 0, effective_delay_sec: 5 });
const tick = (ms = 5) => new Promise((r) => setTimeout(r, ms));

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function fakeHub(handler) {
  const calls = [];
  const fetch = async (url, init) => {
    const call = { url: String(url), init, body: JSON.parse(init.body), signal: init.signal };
    calls.push(call);
    return (await handler?.(call)) ?? ackFor(call.body);
  };
  return { calls, fetch };
}

async function serving(bridge) {
  await new Promise((resolve) => bridge.server.listen(0, '127.0.0.1', resolve));
  const origin = `http://127.0.0.1:${bridge.server.address().port}`;
  const port = bridge.server.address().port;
  return {
    origin,
    port,
    get: (path, headers = {}) => fetch(origin + path, { headers }),
    getJson: async (path) => (await fetch(origin + path)).json(),
    post: async (path, body, headers = {}) => {
      const res = await fetch(origin + path, {
        method: 'POST',
        headers: {
          Origin: origin,
          'Content-Type': 'application/json',
          'X-MUDcast-Capability': bridge.controlCapability,
          ...headers,
        },
        body: JSON.stringify(body ?? {}),
      });
      return { status: res.status, body: await res.json().catch(() => null), headers: res.headers };
    },
    raw: ({ method = 'POST', path = '/', headers = {}, body }) => new Promise((resolve, reject) => {
      const payload = body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body);
      const req = httpRequest({ host: '127.0.0.1', port, method, path, headers }, (res) => {
        const chunks = [];
        res.on('data', (c) => chunks.push(c));
        res.on('end', () => {
          const text = Buffer.concat(chunks).toString('utf8');
          let parsed = null;
          try { parsed = JSON.parse(text); } catch {}
          resolve({ status: res.statusCode, body: parsed, text, headers: res.headers });
        });
      });
      req.on('error', reject);
      if (payload !== undefined) req.write(payload);
      req.end();
    }),
    close: () => new Promise((resolve) => bridge.server.close(resolve)),
  };
}

async function waitFor(http, predicate, what) {
  for (let i = 0; i < 300; i++) {
    const status = await http.getJson('/status');
    if (predicate(status)) return status;
    await tick();
  }
  throw new Error(`timed out waiting for ${what}`);
}

async function goLive(http, sourceId = 'main') {
  let status = await http.getJson('/status');
  if (!status.source.reviewed || status.source.boundSourceId !== sourceId) {
    const reviewed = await http.post('/review', { sourceId });
    assert.equal(reviewed.status, 200, JSON.stringify(reviewed.body));
    status = reviewed.body.status ?? status;
  }
  const res = await http.post('/start');
  assert.ok([200, 202].includes(res.status), `start answered ${res.status}: ${JSON.stringify(res.body)}`);
  return waitFor(http, (s) => s.state === 'live', 'state live');
}

const ingestBatches = (calls) => calls.filter((c) => c.url.endsWith('/v1/ingest/batch'));
const outputFrames = (calls) => ingestBatches(calls).flatMap((c) => c.body.frames ?? []).filter((f) => f.code === 'o');
const helloCalls = (calls) => ingestBatches(calls).filter((c) => c.body.hello);

async function cleanupBridge(bridge, http) {
  await bridge.stop().catch(() => {});
  await http.close();
}

test('refuses non-loopback hubs before any hub contact', () => {
  const { calls, fetch } = fakeHub();
  for (const hubUrl of ['https://hub.example', 'http://127.0.0.1.example', 'http://127.0.0.1:8787/path', 'http://user@127.0.0.1:8787']) {
    assert.throws(() => createBridge({ hubUrl, fetch }), TypeError, hubUrl);
  }
  assert.equal(calls.length, 0);
});

test('page is an accessible control page and output before go-live sends nothing', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {} });
  const http = await serving(bridge);
  t.after(() => http.close());

  const page = await (await http.get('/')).text();
  assert.match(page, /<html lang="en">/);
  assert.match(page, /role="status"/);
  for (const label of ['Review source', 'Approve pairing', 'Go live', 'Send synthetic text', 'Panic', 'Stop', 'Copy URL', 'Drop writes']) {
    assert.match(page, new RegExp(label));
  }
  assert.doesNotMatch(page, /innerHTML\s*=/);

  const untaggedEarly = await http.post('/output', { text: 'too early untagged\r\n' });
  assert.equal(untaggedEarly.status, 400, 'sourceId is required even when output would not be live');
  const early = await http.post('/output', { text: 'too early\r\n', sourceId: 'main' });
  assert.equal(early.status, 409);
  assert.equal(early.body.queued, false);
  const earlySynthetic = await http.post('/synthetic');
  assert.equal(earlySynthetic.status, 409);
  assert.equal(earlySynthetic.body.line, SYNTHETIC_LINES[0], 'a refused press does not consume the next synthetic line');
  assert.equal(calls.length, 0);
});

test('explicit valid source selection is required before review, pair and start', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {} });
  assert.throws(() => bridge.review(), /sourceId/, 'review() never falls back to boundSourceId');
  assert.throws(() => bridge.review('   '), TypeError);
  assert.throws(() => bridge.review(''), TypeError);
  await assert.rejects(bridge.pair(), /review an explicit sourceId/);
  await assert.rejects(bridge.start(), /review an explicit sourceId/);
  assert.equal(calls.length, 0, 'unreviewed selection makes no hub calls');

  const http = await serving(bridge);
  t.after(() => http.close());
  assert.equal((await http.post('/start', { sourceId: 'main' })).status, 409, '/start cannot select an unreviewed source');
  assert.equal((await http.post('/pair', { sourceId: 'main' })).status, 409, '/pair cannot bypass review');
  assert.equal((await http.post('/review', {})).status, 400);
  assert.equal((await http.post('/review', { sourceId: 'alt' })).status, 200, 'explicit review may choose a non-default main');

  const fresh = createBridge({ fetch });
  assert.equal(fresh.sourceState().boundSourceId, null, 'library createBridge has no silent main default');
  await assert.rejects(fresh.start(), /review an explicit sourceId/);
  const reviewed = fresh.review('chosen-main');
  assert.equal(reviewed.sourceId, 'chosen-main');
  assert.equal(fresh.sourceState().reviewed, true);
});

test('go live, tagged synthetic text, then stop: frames reach the hub and no token leaks', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  const started = await goLive(http);
  assert.equal(started.effectiveDelaySec, 5);
  assert.ok(started.watchUrl.startsWith('http://127.0.0.1:8787/?stream=s-'));

  const sent = await http.post('/synthetic');
  assert.equal(sent.status, 200);
  assert.equal(sent.body.queued, true);
  assert.equal(sent.body.line, SYNTHETIC_LINES[0]);
  const custom = await http.post('/output', { text: 'a chosen public line\r\n', sourceId: 'main' });
  assert.equal(custom.body.queued, true);
  await http.post('/flush');
  assert.ok(outputFrames(calls).some((f) => f.data === SYNTHETIC_LINES[0]));
  assert.ok(outputFrames(calls).some((f) => f.data === 'a chosen public line\r\n'));
  assert.ok(helloCalls(calls)[0].body.hello.meta.character === 'main');

  const stopped = await http.post('/stop');
  assert.deepEqual({ confirmed: stopped.body.confirmed, state: bridge.status().state }, { confirmed: true, state: 'stopped' });
  assert.equal(calls.at(-1).body.frames[0].code, 'x');
  assert.ok(!JSON.stringify([started, sent, stopped.body]).includes('Bearer'));
});

test('tagged output is mandatory and /start or /output never select a source', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  await assert.rejects(bridge.output('untagged library line'), /sourceId/);
  await bridge.review('main');
  await assert.rejects(bridge.start('alt'), /does not match/);
  assert.equal(bridge.sourceState().boundSourceId, 'main');
  await bridge.start();
  await assert.rejects(bridge.start('alt'), /does not match/);
  await assert.rejects(bridge.output('no tag\r\n'), /sourceId/, 'missing tag rejects rather than falling back to bound main');
  assert.equal(outputFrames(calls).length, 0);
});

test('HTTP output requires a tagged matching source; pair/start/output do not select sources', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  assert.equal((await http.post('/start', { sourceId: 'main' })).status, 409, 'preconfigured main is only a candidate until reviewed');
  assert.equal((await http.post('/review', { sourceId: 'main' })).status, 200);
  assert.equal((await http.post('/pair', { sourceId: 'alt' })).status, 409);
  assert.equal((await http.post('/start', { sourceId: 'alt' })).status, 409);
  assert.equal((await http.post('/start')).status, 200);

  assert.equal((await http.post('/output', { text: 'untagged secret\r\n' })).status, 400);
  assert.equal((await http.post('/output', { text: 'blank tag', sourceId: ' ' })).status, 400);
  const alt = await http.post('/output', { text: 'alt secret\r\n', sourceId: 'alt' });
  assert.equal(alt.status, 409);
  assert.equal(alt.body.reason, 'not-bound-source');
  const main = await http.post('/output', { text: 'tagged main\r\n', sourceId: 'main' });
  assert.equal(main.status, 200);
  assert.equal(main.body.queued, true);
  await http.post('/flush');
  const sent = outputFrames(calls).map((f) => f.data).join('');
  assert.match(sent, /tagged main/);
  assert.doesNotMatch(sent, /untagged|alt secret/);
  assert.equal(bridge.sourceState().boundSourceId, 'main');
});

test('ordinary lines are batched: nothing is sent per line, one flush sends one batch', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));
  await goLive(http);
  const before = ingestBatches(calls).length;

  assert.equal((await http.post('/output', { text: 'batch line one\r\n', sourceId: 'main' })).body.queued, true);
  assert.equal((await http.post('/output', { text: 'batch line two\r\n', sourceId: 'main' })).body.queued, true);
  assert.equal(ingestBatches(calls).length, before, 'queued lines wait for the batcher, no per-line flush');

  await http.post('/flush');
  const sent = ingestBatches(calls).slice(before);
  assert.equal(sent.length, 1);
  assert.deepEqual(sent[0].body.frames.map((f) => f.data), ['batch line one\r\n', 'batch line two\r\n']);
});

test('panic discards queued text, disables capture, and reports confirmed only on a matching ack', async (t) => {
  let goodAcks = true;
  const { calls, fetch: hubFetch } = fakeHub((call) => {
    if (!goodAcks && call.body.frames?.[0]?.code === 'p') {
      return reply({ batch_id: 'unrelated', accepted: 2, deduplicated: 0, effective_delay_sec: 5 });
    }
  });
  const bridge = createBridge({ sourceId: 'main', fetch: hubFetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));
  await goLive(http);

  await http.post('/output', { text: 'published synthetic line\r\n', sourceId: 'main' });
  await http.post('/flush');
  assert.equal((await bridge.output('queued synthetic secret\r\n', 'main')).queued, true);
  goodAcks = false;
  const unconfirmed = await http.post('/panic');
  assert.equal(unconfirmed.body.confirmed, false);
  assert.equal(unconfirmed.body.status.panic, 'unconfirmed');
  assert.equal(unconfirmed.body.status.state, 'panicked');
  assert.ok(!calls.some((c) => JSON.stringify(c.body).includes('queued synthetic secret')));
  assert.equal((await bridge.output('after panic main\r\n', 'main')).queued, false);
  assert.throws(() => bridge.changeSource('alt', { consent: true }), /locked/);
  assert.equal((await http.post('/source', { sourceId: 'alt', consent: true })).status, 409);
  const panicBody = calls.at(-1).init.body;
  assert.deepEqual(calls.at(-1).body.frames.map((f) => f.code), ['p', 'x']);

  goodAcks = true;
  const confirmed = await http.post('/panic');
  assert.equal(confirmed.body.confirmed, true);
  assert.equal(confirmed.body.status.panic, 'confirmed');
  assert.equal(calls.at(-1).init.body, panicBody, 'retry resends the identical panic batch');
});

test('pairing binds reviewed main through pairing and streaming; source change after pairing completes is refused', async (t) => {
  let polls = 0;
  let codes = 0;
  const { calls, fetch } = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      codes += 1;
      return reply({ device_code: `synthetic-device-code-${codes}`, user_code: `SYNTH-${codes}`, verification_uri: 'http://127.0.0.1:8787/pair', verification_uri_complete: 'http://127.0.0.1:8787/pair?code=SYNTH-123', expires_in: 60, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) {
      return polls++ ? reply({ access_token: 'synthetic-token', stream_id: 'granted-stream' }) : reply({ error: 'authorization_pending' }, 400);
    }
  });
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  await http.post('/review', { sourceId: 'main' });
  const pairing = await http.post('/pair');
  assert.equal(pairing.status, 200);
  assert.equal(pairing.body.userCode, 'SYNTH-1');
  assert.ok(!JSON.stringify(pairing.body).includes('synthetic-device-code'));
  assert.ok(!JSON.stringify(pairing.body).includes('synthetic-token'));
  await waitFor(http, (s) => s.pairingState === 'complete', 'pairing complete');

  const oldCodeCalls = codes;
  assert.equal((await http.post('/source', { sourceId: 'alt', consent: true })).status, 409, 'paired-but-not-started session stays locked (F3)');
  assert.throws(() => bridge.changeSource('alt', { consent: true }), /locked/);
  assert.throws(() => bridge.changeSource('alt', { consent: 'true' }), /fresh consent/);
  const again = await http.post('/pair');
  assert.equal(again.status, 200);
  assert.equal(again.body.userCode, 'SYNTH-1', 'complete pairing for the still-paired caster is reused');
  assert.equal(codes, oldCodeCalls, 'no second device code requested after refused rebind');
  assert.equal(bridge.status().paired, true);
  assert.equal(bridge.sourceState().boundSourceId, 'main');

  const started = await goLive(http);
  assert.equal(started.streamId, 'granted-stream');
  assert.equal(started.paired, true);
  assert.equal(helloCalls(calls).at(-1).body.hello.meta.character, 'main');
  assert.equal(ingestBatches(calls).at(-1).init.headers.Authorization, ['Bearer', 'synthetic-token'].join(' '));
  assert.ok(!JSON.stringify(started).includes('synthetic-token'));
  await http.post('/stop');
});

test('start does not hang while approval is pending; mismatched start during pending pairing is 409, not 202 (F4)', async (t) => {
  let approved = false;
  const { calls, fetch } = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      return reply({ device_code: 'synthetic-device-code', user_code: 'SYNTH-9', verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 600, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) {
      return approved ? reply({ access_token: 'synthetic-token', stream_id: 'granted-stream' }) : reply({ error: 'authorization_pending' }, 400);
    }
  });
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: (ms) => tick(Math.min(ms, 20)), flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  await http.post('/review', { sourceId: 'main' });
  await http.post('/pair');
  const mismatch = await http.post('/start', { sourceId: 'alt' });
  assert.equal(mismatch.status, 409, 'pending start validates source mismatch synchronously');
  assert.equal(mismatch.body.error.includes('does not match'), true);
  const res = await http.post('/start');
  assert.equal(res.status, 202, 'matching Go live answers while approval is outstanding instead of hanging');
  assert.equal(res.body.pending, true);
  assert.equal(res.body.pairingState, 'pending');

  approved = true;
  const live = await waitFor(http, (s) => s.state === 'live', 'state live after approval');
  assert.equal(live.paired, true);
  assert.equal(live.source.boundSourceId, 'main');
  assert.equal(helloCalls(calls).length, 1, 'only one caster start/hello was sent despite repeated Go live clicks');
  await http.post('/stop');
});

test('an expired device code is not cached: pairing again requests a fresh code for the still-reviewed source', async (t) => {
  let codes = 0;
  const { calls, fetch } = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      return reply({ device_code: `synthetic-device-${++codes}`, user_code: `SYNTH-${codes}`, verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 1, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) return reply({ error: 'authorization_pending' }, 400);
  });
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(http.close);

  await http.post('/review', { sourceId: 'main' });
  const first = await http.post('/pair');
  assert.equal(first.body.userCode, 'SYNTH-1');
  await waitFor(http, (s) => s.pairingState === 'expired', 'pairing to expire');

  const second = await http.post('/pair');
  assert.equal(second.status, 200, JSON.stringify(second.body));
  assert.equal(second.body.userCode, 'SYNTH-2');
  assert.equal(calls.filter((c) => c.url.endsWith('/v1/device/code')).length, 2);
});

test('recast after a confirmed stop uses a fresh session and requires fresh explicit review', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  const first = await goLive(http);
  assert.equal(first.session, 1);
  await http.post('/synthetic');
  await http.post('/flush');
  assert.equal((await http.post('/stop')).body.confirmed, true);
  assert.equal((await http.post('/start')).status, 409, 'previous broadcast consent does not carry into a new session');

  const reviewed = await http.post('/review', { sourceId: 'main' });
  assert.equal(reviewed.status, 200);
  const second = await http.post('/start');
  assert.equal(second.status, 200, JSON.stringify(second.body));
  assert.equal(second.body.session, 2);
  assert.notEqual(second.body.streamId, first.streamId);
  assert.equal(second.body.paired, false);
  await http.post('/synthetic');
  await http.post('/flush');
  assert.equal(outputFrames(calls).length, 2);
  assert.equal((await http.post('/stop')).body.confirmed, true);
});

test('sensitive suppression drops tagged writes locally while the stream stays live (not a mask)', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));
  await goLive(http);

  const on = await http.post('/sensitive', { on: true });
  assert.equal(on.body.status.sensitive, true);
  assert.equal(on.body.status.state, 'live');
  const dropped = await http.post('/output', { text: 'synthetic secret prompt\r\n', sourceId: 'main' });
  assert.equal(dropped.status, 409);
  assert.equal(dropped.body.queued, false);
  assert.equal(dropped.body.reason, 'sensitive');
  await http.post('/flush');
  assert.ok(!outputFrames(calls).some((f) => f.data.includes('secret prompt')));

  await http.post('/sensitive', { on: false });
  assert.equal((await http.post('/output', { text: 'public again\r\n', sourceId: 'main' })).body.queued, true);
  await http.post('/flush');
  assert.ok(outputFrames(calls).some((f) => f.data === 'public again\r\n'));
});

test('three-member source lock: main only, never leader/focus, loss invalidates consent without fallback', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  bridge.review('main'); // chosen main is not the party leader ('alt' leads)
  await bridge.start();
  assert.deepEqual(bridge.sourceState(), { boundSourceId: 'main', sourceLost: false, locked: true, reviewed: true });

  assert.equal((await bridge.output('main synthetic room\r\n', 'main')).queued, true);
  for (const other of ['alt', 'third']) {
    const refused = await bridge.output(`${other} private pane\r\n`, other);
    assert.equal(refused.queued, false);
    assert.equal(refused.reason, 'not-bound-source');
  }

  bridge.notePaneFocus('alt');
  bridge.noteLeaderChange('alt');
  assert.equal(bridge.sourceState().boundSourceId, 'main');
  assert.equal((await bridge.output('alt still refused\r\n', 'alt')).queued, false);
  assert.equal((await bridge.output('main after focus change\r\n', 'main')).queued, true);
  assert.equal((await bridge.output('Alt swings at a synthetic goblin\r\n', 'main')).queued, true);

  bridge.sourceLost('alt');
  assert.equal(bridge.sourceState().reviewed, true, 'losing another member does not invalidate main consent');
  assert.equal((await bridge.output('main still bound\r\n', 'main')).queued, true);
  bridge.sourceLost('main');
  assert.deepEqual({ lost: bridge.sourceState().sourceLost, reviewed: bridge.sourceState().reviewed }, { lost: true, reviewed: false }, 'bound loss invalidates review consent');
  const afterLoss = await bridge.output('main destination lost\r\n', 'main');
  assert.equal(afterLoss.queued, false);
  assert.equal(afterLoss.reason, 'source-lost');
  assert.equal((await bridge.output('no fallback to alt\r\n', 'alt')).reason, 'not-bound-source');

  assert.throws(() => bridge.changeSource('alt'), /fresh consent/);
  await assert.rejects(bridge.start('main'), /source|live|cancelled/);
  // Loss ends the session itself (auto-stop): no explicit Stop press is
  // needed, the exit frame goes out, and only then may consent be
  // refreshed — by changeSource/review, never by resuming the old stream.
  for (let i = 0; i < 300 && bridge.status().state !== 'stopped'; i++) await tick();
  assert.equal(bridge.status().state, 'stopped', 'bound source loss stops a live stream instead of leaving it idling');
  assert.ok(ingestBatches(calls).some((c) => c.body.frames?.some((f) => f.code === 'x')), 'auto-stop sent the exit frame');

  await bridge.flush();
  const sent = outputFrames(calls).map((f) => f.data).join('');
  assert.match(sent, /main synthetic room/);
  assert.match(sent, /Alt swings at a synthetic goblin/);
  assert.doesNotMatch(sent, /private pane|still refused|destination lost|fallback/);

  assert.equal((await bridge.stop()).confirmed, true);
  const changed = bridge.changeSource('alt', { consent: true });
  assert.deepEqual({ id: changed.boundSourceId, reviewed: changed.reviewed }, { id: 'alt', reviewed: false }, 'source change invalidates prior review');
  await assert.rejects(bridge.start(), /review an explicit sourceId/);
  bridge.review('alt');
  await bridge.start();
  assert.equal((await bridge.output('alt now bound\r\n', 'alt')).queued, true);
  assert.equal((await bridge.output('main now refused\r\n', 'main')).queued, false);
  await bridge.flush();
  const resent = outputFrames(calls).map((f) => f.data).join('');
  assert.match(resent, /alt now bound/);
  assert.doesNotMatch(resent, /main now refused/);
  assert.equal((await bridge.stop()).confirmed, true);
});

test('HTTP /source-lost lets a loopback integrator report loss explicitly and never falls back', async (t) => {
  const { fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));
  await goLive(http);

  assert.equal((await http.post('/source-lost', {})).status, 400, 'HTTP loss report must identify the feed');
  assert.equal((await http.post('/source-lost', { sourceId: 'alt' })).body.source.sourceLost, false);
  const lost = await http.post('/source-lost', { sourceId: 'main' });
  assert.equal(lost.body.source.sourceLost, true);
  assert.equal(lost.body.source.reviewed, false);
  assert.equal((await http.post('/output', { text: 'still main', sourceId: 'main' })).body.reason, 'source-lost');
  assert.equal((await http.post('/output', { text: 'fallback alt', sourceId: 'alt' })).body.reason, 'not-bound-source');
});

test('unknown routes and malformed JSON bodies are refused without hub contact', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {} });
  const http = await serving(bridge);
  t.after(http.close);
  assert.equal((await http.post('/nope')).status, 404);
  assert.equal((await http.get('/v1/ingest/batch')).status, 404);
  const bad = await http.post('/output', { sourceId: 'main' });
  assert.equal(bad.status, 400);
  assert.match(bad.body.error, /non-empty string/);
  const badJson = await http.raw({
    headers: { Host: `127.0.0.1:${http.port}`, Origin: http.origin, 'Content-Type': 'application/json', 'X-MUDcast-Capability': bridge.controlCapability },
    body: '{broken',
  });
  assert.equal(badJson.status, 400);
  assert.equal(calls.length, 0);
});

// F1 regression: strict loopback Host + exact same-origin Origin + JSON +
// random non-simple capability header on every mutation. No CORS headers.
test('F1: cross-site, DNS-rebinding, simple-content-type and uncredentialed mutations are all refused', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {} });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));
  const goodBase = {
    Host: `127.0.0.1:${http.port}`,
    Origin: http.origin,
    'Content-Type': 'application/json',
    'X-MUDcast-Capability': bridge.controlCapability,
  };

  const crossSiteSimple = await http.raw({
    headers: { Host: goodBase.Host, Origin: 'https://attacker.invalid', 'Content-Type': 'text/plain' },
    body: JSON.stringify({ sourceId: 'alt', consent: true }),
  });
  assert.equal(crossSiteSimple.status, 403);
  assert.equal(crossSiteSimple.headers['access-control-allow-origin'], undefined);

  const crossSiteJson = await http.post('/start', { sourceId: 'alt' }, { Origin: 'https://attacker.invalid' });
  assert.equal(crossSiteJson.status, 403);
  assert.equal(crossSiteJson.headers['access-control-allow-origin'], undefined);

  const missingOrigin = { ...goodBase };
  delete missingOrigin.Origin;
  assert.equal((await http.raw({ headers: missingOrigin, body: { sourceId: 'alt' }, path: '/source' })).status, 403);

  // Origin for a different loopback alias than Host is cross-origin.
  assert.equal((await http.post('/review', { sourceId: 'alt' }, { Origin: `http://localhost:${http.port}` })).status, 403);

  for (const badHost of ['evil.example', `evil.example:${http.port}`, `127.0.0.1:${http.port + 1}`, '127.0.0.1.evil.example']) {
    const res = await http.raw({
      path: '/review',
      headers: { ...goodBase, Host: badHost, Origin: `http://${badHost}` },
      body: { sourceId: 'alt' },
    });
    assert.equal(res.status, 403, `Host ${badHost} must be refused`);
    assert.equal(res.headers['access-control-allow-origin'], undefined);
  }
  const reboundGet = await http.raw({ method: 'GET', path: '/status', headers: { Host: 'evil.example' } });
  assert.equal(reboundGet.status, 403);

  const textPlainSameOrigin = await http.raw({
    path: '/source',
    headers: { ...goodBase, 'Content-Type': 'text/plain' },
    body: JSON.stringify({ sourceId: 'alt', consent: true }),
  });
  assert.equal(textPlainSameOrigin.status, 415, 'text/plain simple requests fail JSON media-type check even if Origin matched');

  const noCapability = { ...goodBase };
  delete noCapability['X-MUDcast-Capability'];
  assert.equal((await http.raw({ path: '/start', headers: noCapability, body: {} })).status, 403);
  assert.equal((await http.raw({ path: '/panic', headers: { ...goodBase, 'X-MUDcast-Capability': 'wrong' }, body: {} })).status, 403);

  const preflight = await http.raw({ method: 'OPTIONS', path: '/start', headers: { Host: goodBase.Host, Origin: 'https://attacker.invalid' } });
  assert.equal(preflight.status, 403);
  assert.equal(preflight.headers['access-control-allow-origin'], undefined);
  assert.equal(preflight.headers['access-control-allow-methods'], undefined);

  // Positive control: localhost Host + matching localhost Origin works with JSON + capability.
  const localhostOrigin = `http://localhost:${http.port}`;
  const viaLocalhost = await http.raw({
    path: '/review',
    headers: { ...goodBase, Host: `localhost:${http.port}`, Origin: localhostOrigin },
    body: { sourceId: 'main' },
  });
  assert.equal(viaLocalhost.status, 200);
  assert.equal(viaLocalhost.body.sourceId, 'main');

  assert.equal(bridge.sourceState().boundSourceId, 'main');
  assert.equal(bridge.status().state, 'idle', 'attacker chain never went live or changed binding');
  assert.equal(calls.length, 0, 'refused control requests never contacted the hub');
});

test('F1: cross-site CSRF chain cannot rebind from main to alt or broadcast alt output', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  // Legitimate operator session runs on main and stops.
  await goLive(http, 'main');
  assert.equal((await http.post('/stop')).body.confirmed, true);

  // Cross-site simple and preflighted-looking requests both fail.
  for (const [path, body] of [
    ['/source', { sourceId: 'alt', consent: true }],
    ['/start', { sourceId: 'alt' }],
    ['/output', { text: 'ALT PANE SECRET\r\n', sourceId: 'alt' }],
    ['/panic', {}],
  ]) {
    const simple = await http.raw({ path, headers: { Host: `127.0.0.1:${http.port}`, Origin: 'https://attacker.invalid', 'Content-Type': 'text/plain' }, body: JSON.stringify(body) });
    assert.ok([403, 415].includes(simple.status));
  }
  assert.equal(bridge.sourceState().boundSourceId, 'main');
  assert.equal(bridge.status().state, 'stopped');
  assert.ok(!outputFrames(calls).some((f) => f.data.includes('ALT PANE SECRET')));
});

// F4 regression: an initial start that never went live can retry with a fresh caster.
test('F4: failed initial start does not wedge source lock or Go live retries', async (t) => {
  let failIngest = true;
  const { calls, fetch } = fakeHub((call) => {
    if (failIngest && call.url.endsWith('/v1/ingest/batch')) return reply({ error: 'synthetic ingest outage' }, 500);
  });
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  const unreviewed = await http.post('/start');
  assert.equal(unreviewed.status, 409);
  await http.post('/review', { sourceId: 'main' });
  const failed = await http.post('/start');
  assert.equal(failed.status, 500);
  assert.equal(bridge.status().state, 'error');
  assert.equal(bridge.sourceState().locked, true);

  // Source change after an un-went-live start error is also safe with consent.
  failIngest = false;
  const retried = await http.post('/start');
  assert.equal(retried.status, 200, JSON.stringify(retried.body));
  assert.equal(retried.body.state, 'live');
  assert.equal(retried.body.source.boundSourceId, 'main');
  assert.ok(retried.body.session >= 2, 'retry minted a fresh single-use caster');

  assert.equal((await http.post('/output', { text: 'main after retry\r\n', sourceId: 'main' })).body.queued, true);
  assert.equal((await http.post('/output', { text: 'alt after retry\r\n', sourceId: 'alt' })).body.queued, false);
  await http.post('/flush');
  assert.match(outputFrames(calls).map((f) => f.data).join(''), /main after retry/);
  assert.doesNotMatch(outputFrames(calls).map((f) => f.data).join(''), /alt after retry/);
  assert.equal((await http.post('/stop')).body.confirmed, true);
});

test('F4: after a failed initial start on an auth hub, re-pairing uses the fresh caster and goes live paired', async (t) => {
  let failIngest = false;
  let codes = 0;
  let polls = 0;
  const { calls, fetch } = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      codes += 1;
      return reply({ device_code: `device-${codes}`, user_code: `AUTH-${codes}`, verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 60, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) {
      return polls++ % 2 === 0 ? reply({ error: 'authorization_pending' }, 400) : reply({ access_token: `token-${codes}`, stream_id: `granted-${codes}` });
    }
    if (failIngest && call.url.endsWith('/v1/ingest/batch')) return reply({ error: 'synthetic start outage' }, 500);
  });
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  await http.post('/review', { sourceId: 'main' });
  assert.equal((await http.post('/pair')).status, 200);
  await waitFor(http, (s) => s.pairingState === 'complete', 'first grant');
  failIngest = true;
  assert.equal((await http.post('/start')).status, 500);
  assert.equal(bridge.status().state, 'error');

  // Pairing before a new start must target a fresh caster, not the dead one.
  failIngest = false;
  const rePair = await http.post('/pair');
  assert.equal(rePair.status, 200, JSON.stringify(rePair.body));
  assert.equal(rePair.body.userCode, 'AUTH-2');
  await waitFor(http, (s) => s.pairingState === 'complete', 'second grant on fresh caster');
  const live = await http.post('/start');
  assert.equal(live.status, 200, JSON.stringify(live.body));
  assert.equal(live.body.paired, true);
  assert.equal(live.body.streamId, 'granted-2');
  assert.equal(helloCalls(calls).at(-1).body.hello.meta.character, 'main');
});

test('F4: failed initial start permits consented source change; unconfirmed stop refuses start/rebind with clear 409 until retried', async (t) => {
  let failIngest = true;
  const { fetch } = fakeHub((call) => {
    if (failIngest && call.url.endsWith('/v1/ingest/batch')) return reply({ error: 'synthetic outage' }, 500);
  });
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));

  await http.post('/review', { sourceId: 'main' });
  assert.equal((await http.post('/start')).status, 500);
  const changedAfterFailedStart = await http.post('/source', { sourceId: 'third', consent: true });
  assert.equal(changedAfterFailedStart.status, 200, 'pre-live failed start can be rebound with fresh consent');
  assert.equal(changedAfterFailedStart.body.source.reviewed, false);
  await http.post('/review', { sourceId: 'main' });

  failIngest = false;
  await http.post('/start');
  assert.equal(bridge.status().state, 'live');
  failIngest = true; // exit batch cannot be acknowledged
  const unconfirmedStop = await http.post('/stop');
  assert.equal(unconfirmedStop.body.confirmed, false);
  assert.equal(unconfirmedStop.body.status.state, 'error');

  const startAgain = await http.post('/start');
  assert.equal(startAgain.status, 409, 'unconfirmed stop is not auto-recast or retried on a single-use caster');
  assert.match(startAgain.body.error, /retry stop\(\) or panic\(\)/);
  assert.equal((await http.post('/source', { sourceId: 'alt', consent: true })).status, 409, 'source stays locked until stop/panic confirms');
  assert.equal((await bridge.output('during unconfirmed stop', 'main')).queued, false);

  failIngest = false;
  const retriedStop = await http.post('/stop');
  assert.equal(retriedStop.body.confirmed, true, 'retrying Stop after hub recovery finishes the stream');
});

test('cancellation and stale completions: late device code after stop and late token after source loss never go live', async (t) => {
  const codeDeferred = deferred();
  let tokenPolls = 0;
  const hub1 = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) return codeDeferred.promise;
    if (call.url.endsWith('/v1/device/token')) { tokenPolls += 1; return reply({ access_token: 'late-token', stream_id: 'late-stream' }); }
  });
  const bridge1 = createBridge({ fetch: hub1.fetch, sleep: async () => {}, flushMs: 60_000 });
  bridge1.review('main');
  const pairing1 = bridge1.pair();
  while (!hub1.calls.some((c) => c.url.endsWith('/v1/device/code'))) await tick();
  await bridge1.stop();
  codeDeferred.resolve(reply({ device_code: 'stale-device', user_code: 'LATE-1', verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 60, interval: 1 }));
  await assert.rejects(pairing1, /cancelled|superseded/i);
  assert.equal(bridge1.status().pairingState, 'idle');
  assert.equal(bridge1.status().pairing, null);
  assert.equal(bridge1.status().paired, false);
  assert.equal(tokenPolls, 0, 'stale device code never starts a token poll');
  await assert.rejects(bridge1.start(), /review/);
  assert.equal(bridge1.status().state, 'stopped');

  // Second race: code arrives, start waits on poll, then a delayed token
  // response resolves after sourceLost cancelled pairing and consent.
  const tokenDeferred = deferred();
  let tokenRequested = 0;
  const hub2 = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      return reply({ device_code: 'dev-2', user_code: 'LATE-2', verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 600, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) {
      tokenRequested += 1;
      return tokenDeferred.promise;
    }
  });
  const bridge2 = createBridge({ fetch: hub2.fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge2.stop().catch(() => {}));
  bridge2.review('main');
  await bridge2.pair();
  const starting = bridge2.start();
  while (tokenRequested === 0) await tick();
  bridge2.sourceLost('main');
  tokenDeferred.resolve(reply({ access_token: 'late-token-2', stream_id: 'late-stream-2' }));
  await assert.rejects(starting, /cancelled|interrupted|aborted/i);
  await tick(20);
  assert.equal(bridge2.status().paired, false, 'token resolved after abort was not stored');
  assert.notEqual(bridge2.status().state, 'live');
  assert.equal(bridge2.sourceState().reviewed, false);
  assert.equal((await bridge2.output('never published', 'main')).queued, false);
});

test('concurrent pair() calls during device-code request coalesce into one hub request', async () => {
  const codeGate = deferred();
  let codeCalls = 0;
  const { fetch } = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      codeCalls += 1;
      return codeGate.promise;
    }
  });
  const bridge = createBridge({ fetch, sleep: async () => {} });
  bridge.review('main');
  const p1 = bridge.pair();
  const p2 = bridge.pair();
  codeGate.resolve(reply({ device_code: 'coalesced', user_code: 'COAL-1', verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 60, interval: 1 }));
  const [a, b] = await Promise.all([p1, p2]);
  assert.equal(a.userCode, 'COAL-1');
  assert.equal(b.userCode, 'COAL-1');
  assert.equal(codeCalls, 1);
  await bridge.stop();
});

async function freeLoopbackPort() {
  return new Promise((resolve, reject) => {
    const srv = createNetServer().listen(0, '127.0.0.1', () => {
      const port = srv.address().port;
      srv.close(() => resolve(port));
    });
    srv.on('error', reject);
  });
}

test('documented CLI use still starts on loopback and its served page carries working browser controls', async (t) => {
  const port = await freeLoopbackPort();
  const child = spawn(process.execPath, ['examples/web-bridge/bridge.mjs'], {
    env: { PATH: process.env.PATH, MUDCAST_BRIDGE_PORT: String(port), MUDCAST_HUB_URL: 'http://127.0.0.1:8787', MUDCAST_SOURCE_ID: 'main' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let stdout = '';
  child.stdout.on('data', (d) => { stdout += d.toString(); });
  t.after(() => { if (child.exitCode === null) child.kill('SIGKILL'); });
  for (let i = 0; i < 100 && !stdout.includes(`Bridge page: http://127.0.0.1:${port}/`); i++) await tick(20);
  assert.ok(stdout.includes(`Bridge page: http://127.0.0.1:${port}/`), `CLI did not print bridge URL: ${stdout}`);

  const origin = `http://127.0.0.1:${port}`;
  const pageRes = await fetch(origin + '/');
  assert.equal(pageRes.status, 200);
  const page = await pageRes.text();
  assert.match(page, /Review source/);
  const capability = JSON.parse(page.match(/const controlCapability = (.*);\n/)?.[1] ?? 'null');
  assert.match(capability ?? '', /^[0-9a-f]{64}$/, 'served page embeds its session capability');

  const reviewRes = await fetch(origin + '/review', {
    method: 'POST',
    headers: { Origin: origin, 'Content-Type': 'application/json', 'X-MUDcast-Capability': capability },
    body: JSON.stringify({ sourceId: 'main' }),
  });
  assert.equal(reviewRes.status, 200);
  assert.equal((await reviewRes.json()).sourceId, 'main');

  const exited = new Promise((resolve) => child.once('exit', (code, signal) => resolve({ code, signal })));
  child.kill('SIGTERM');
  const result = await Promise.race([exited, tick(5000).then(() => null)]);
  assert.ok(result, 'CLI exited cleanly on SIGTERM');
  assert.equal(result.code, 0);
});

// --- Ember round: disconnect auto-stop, pairing visibility, PAGE and CLI. ---

async function waitForStatus(bridge, predicate, what) {
  for (let i = 0; i < 300; i++) {
    if (predicate(bridge.status())) return bridge.status();
    await tick();
  }
  throw new Error(`timed out waiting for ${what}`);
}

test('bound source loss auto-stops a live stream over HTTP; reconnect needs fresh review, never fallback', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));
  await goLive(http, 'main');
  assert.equal((await http.post('/output', { text: 'queued before loss\r\n', sourceId: 'main' })).body.queued, true);

  const lost = await http.post('/source-lost', { sourceId: 'main' });
  assert.equal(lost.status, 200);
  assert.equal(lost.body.source.sourceLost, true);
  assert.equal(lost.body.source.reviewed, false);

  const stopped = await waitFor(http, (s) => s.state === 'stopped', 'auto-stop after source loss');
  assert.equal(stopped.source.sourceLost, true);
  assert.ok(ingestBatches(calls).some((c) => c.body.frames?.some((f) => f.code === 'x')), 'exit frame sent without an explicit Stop press');
  assert.match(outputFrames(calls).map((f) => f.data).join(''), /queued before loss/, 'only pre-loss main output drains on the auto-stop');

  assert.equal((await http.post('/output', { text: 'after loss main\r\n', sourceId: 'main' })).body.reason, 'source-lost');
  assert.equal((await http.post('/output', { text: 'fallback alt\r\n', sourceId: 'alt' })).body.reason, 'not-bound-source');
  assert.equal((await http.post('/start')).status, 409, 'the ended session does not resume silently');

  // The feed "reconnects": fresh explicit review is the fresh consent.
  assert.equal((await http.post('/review', { sourceId: 'main' })).status, 200);
  assert.equal(bridge.sourceState().sourceLost, false);
  await goLive(http, 'main');
  assert.equal((await http.post('/output', { text: 'main after reconnect\r\n', sourceId: 'main' })).body.queued, true);
  assert.equal((await http.post('/output', { text: 'alt after reconnect\r\n', sourceId: 'alt' })).body.queued, false);
  await http.post('/flush');
  const sent = outputFrames(calls).map((f) => f.data).join('');
  assert.match(sent, /main after reconnect/);
  assert.doesNotMatch(sent, /after loss main|fallback alt|alt after reconnect/);
  assert.equal((await http.post('/stop')).body.confirmed, true);
});

test('source loss while idle ends the idle session; the same source needs change/review consent, then works', async (t) => {
  const { fetch } = fakeHub();
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  bridge.review('main');
  bridge.sourceLost('main');
  assert.deepEqual({ lost: bridge.sourceState().sourceLost, reviewed: bridge.sourceState().reviewed }, { lost: true, reviewed: false });
  await waitForStatus(bridge, (s) => s.state === 'stopped', 'idle session stopped after loss');
  await assert.rejects(bridge.start(), /review an explicit sourceId/, 'loss invalidated the earlier review');
  // Same-id changeSource with fresh consent is the explicit reconnect path.
  bridge.changeSource('main', { consent: true });
  assert.deepEqual({ lost: bridge.sourceState().sourceLost, reviewed: bridge.sourceState().reviewed }, { lost: false, reviewed: false });
  await assert.rejects(bridge.start(), /review an explicit sourceId/);
  bridge.review('main');
  await bridge.start();
  assert.equal((await bridge.output('main reconnected\r\n', 'main')).queued, true);
  assert.equal((await bridge.stop()).confirmed, true);
});

test('source loss after pairing completes ends that session; re-review + re-pair goes live paired', async (t) => {
  let codes = 0;
  let polls = 0;
  const { calls, fetch } = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      codes += 1;
      return reply({ device_code: `device-${codes}`, user_code: `LOSS-${codes}`, verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 60, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) {
      return polls++ % 2 === 0 ? reply({ error: 'authorization_pending' }, 400) : reply({ access_token: `token-${codes}`, stream_id: `granted-${codes}` });
    }
  });
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  bridge.review('main');
  await bridge.pair();
  await waitForStatus(bridge, (s) => s.pairingState === 'complete', 'first grant');
  assert.equal(bridge.status().pairing, null, 'status no longer advertises the completed code');

  bridge.sourceLost('main');
  await waitForStatus(bridge, (s) => s.state === 'stopped', 'paired idle session stopped after loss');
  await assert.rejects(bridge.pair(), /review an explicit sourceId/, 'the lost grant session cannot be reused');
  bridge.review('main');
  assert.equal(bridge.status().paired, false, 'fresh caster holds no token from the lost session');
  const again = await bridge.pair();
  assert.equal(again.userCode, 'LOSS-2');
  await waitForStatus(bridge, (s) => s.pairingState === 'complete', 'second grant');
  assert.equal(bridge.status().pairing, null);
  await bridge.start();
  assert.equal(bridge.status().paired, true);
  assert.equal(helloCalls(calls).at(-1).body.hello.meta.character, 'main');
  assert.equal((await bridge.stop()).confirmed, true);
});

test('status exposes pairing code/URLs only while approval is pending', async (t) => {
  let approved = false;
  const { fetch } = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      return reply({ device_code: 'device-mask', user_code: 'MASK-1', verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 600, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) {
      return approved ? reply({ access_token: 'token-mask', stream_id: 'granted-mask' }) : reply({ error: 'authorization_pending' }, 400);
    }
  });
  const bridge = createBridge({ fetch, sleep: (ms) => tick(Math.min(ms, 10)), flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));
  await http.post('/review', { sourceId: 'main' });
  await http.post('/pair');
  const pending = await http.getJson('/status');
  assert.equal(pending.pairingState, 'pending');
  assert.equal(pending.pairing.userCode, 'MASK-1', 'pending status carries the actionable code');
  approved = true;
  const complete = await waitFor(http, (s) => s.pairingState === 'complete', 'pairing complete');
  assert.equal(complete.pairing, null, 'completed status hides the dead code and URL');
  assert.ok(!JSON.stringify(complete).includes('device-mask'));
});

test('PAGE has clickable pairing/watch links, separate Copy URL + code, feedback region and sensitive sync', async (t) => {
  const { fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {} });
  const http = await serving(bridge);
  t.after(() => http.close());
  const page = await (await http.get('/')).text();
  assert.match(page, /id="pairingLink"[^>]*target="_blank"[^>]*rel="noopener noreferrer"/);
  assert.match(page, /id="watchLink"[^>]*target="_blank"[^>]*rel="noopener noreferrer"/);
  assert.match(page, /id="copyUrl"[^>]*>Copy URL</);
  assert.doesNotMatch(page, />Copy URL and code</, 'copy carries the raw URL only, navigable in an address bar');
  assert.match(page, /id="pairingCode"/, 'the user code is displayed separately from the URL');
  assert.match(page, /id="feedback" role="status"/, 'action feedback lives outside the polled summary');
  assert.doesNotMatch(page, /statusEl\.textContent = JSON\.stringify/, 'polling renders a summary, not raw JSON');
  assert.match(page, /sensitiveEl\.checked = s\.sensitive === true/, 'polling mirrors the real sensitive state across recasts');
  assert.match(page, /list="sourceSuggestions"/, 'source input offers suggestions without restricting the choice');
});

test('fixed character label is dropped on rebind; privacyMode heuristic is explicit and structural refused', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', character: 'FixedLabel', fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  assert.equal(bridge.review('main').character, 'FixedLabel');
  await bridge.start();
  await bridge.flush();
  assert.equal(helloCalls(calls).at(-1).body.hello.meta.character, 'FixedLabel');
  await bridge.stop();
  assert.equal(bridge.review('alt').character, 'alt', 'rebinding drops the fixed label instead of mislabelling the new main');
  await bridge.start();
  await bridge.flush();
  assert.equal(helloCalls(calls).at(-1).body.hello.meta.character, 'alt');
  await bridge.stop();

  assert.throws(() => createBridge({ privacyMode: 'structural', fetch }), /privacyMode/);
  const hub2 = fakeHub();
  const heuristic = createBridge({ sourceId: 'main', privacyMode: 'heuristic', fetch: hub2.fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => heuristic.stop().catch(() => {}));
  assert.equal(heuristic.review('main').privacyMode, 'heuristic');
  await heuristic.start();
  await heuristic.flush();
  assert.equal(helloCalls(hub2.calls).at(-1).body.hello.meta.capabilities.privacy_mode, 'heuristic');
  await heuristic.stop();
});

test('output after panic reports reason panicked, queued false, until a confirmed panic recasts', async (t) => {
  let goodAcks = true;
  const { fetch } = fakeHub((call) => {
    if (!goodAcks && call.body.frames?.[0]?.code === 'p') {
      return reply({ batch_id: 'unrelated', accepted: 2, deduplicated: 0, effective_delay_sec: 5 });
    }
  });
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  bridge.review('main');
  await bridge.start();
  goodAcks = false;
  assert.equal((await bridge.panic()).confirmed, false);
  const during = await bridge.output('during unconfirmed panic\r\n', 'main');
  assert.deepEqual({ queued: during.queued, reason: during.reason }, { queued: false, reason: 'panicked' });
  goodAcks = true;
  assert.equal((await bridge.panic()).confirmed, true, 'retry resends the identical panic batch');
  const after = await bridge.output('after confirmed panic\r\n', 'main');
  assert.deepEqual({ queued: after.queued, reason: after.reason }, { queued: false, reason: 'panicked' });
});

test('CLI starts through a symlink on an ephemeral port and names a bad MUDCAST_DELAY_SEC', async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'mudcast-bridge-link-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const link = join(dir, 'bridge-link.mjs');
  symlinkSync(fileURLToPath(new URL('./bridge.mjs', import.meta.url)), link);

  const child = spawn(process.execPath, [link], {
    env: { PATH: process.env.PATH, MUDCAST_BRIDGE_PORT: '0', MUDCAST_HUB_URL: 'http://127.0.0.1:8787' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let stdout = '';
  child.stdout.on('data', (d) => { stdout += d.toString(); });
  t.after(() => { if (child.exitCode === null) child.kill('SIGKILL'); });
  let printedPort = null;
  for (let i = 0; i < 100 && !printedPort; i++) {
    printedPort = stdout.match(/Bridge page: http:\/\/127\.0\.0\.1:(\d+)\//)?.[1] ?? null;
    if (!printedPort) await tick(20);
  }
  assert.ok(printedPort, `symlinked CLI did not print its page URL: ${stdout}`);
  assert.notEqual(printedPort, '0', 'port 0 prints the actual bound port');
  const pageRes = await fetch(`http://127.0.0.1:${printedPort}/`);
  assert.equal(pageRes.status, 200);
  const exited = new Promise((resolve) => child.once('exit', (code) => resolve(code)));
  child.kill('SIGTERM');
  assert.equal(await Promise.race([exited, tick(5000).then(() => null)]), 0, 'symlinked CLI exited cleanly on SIGTERM');

  const bad = spawn(process.execPath, ['examples/web-bridge/bridge.mjs'], {
    env: { PATH: process.env.PATH, MUDCAST_DELAY_SEC: 'abc' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let stderr = '';
  bad.stderr.on('data', (d) => { stderr += d.toString(); });
  const badExit = new Promise((resolve) => bad.once('exit', (code) => resolve(code)));
  const badCode = await Promise.race([badExit, tick(5000).then(() => null)]);
  assert.ok(badCode !== null && badCode !== 0, `bad delay must fail fast, got ${badCode}: ${stderr}`);
  assert.match(stderr, /MUDCAST_DELAY_SEC must be an integer/, 'the error names the env var, not an SDK-internal default');
});

// --- Final cleanup regressions: Neon vs Kimi lifecycle conflicts. ---
// Kimi's safety holds (completed pairing and unconfirmed exits stay
// locked); Neon's unlock/display defects are fixed and pinned here.

test('confirmed stop releases source lock in status before re-review; unconfirmed panic stays locked, confirmed panic releases', async (t) => {
  let goodAcks = true;
  const { fetch } = fakeHub((call) => {
    if (!goodAcks && call.body.frames?.[0]?.code === 'p') {
      return reply({ batch_id: 'unrelated', accepted: 2, deduplicated: 0, effective_delay_sec: 5 });
    }
  });
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  bridge.review('main');
  await bridge.start();
  assert.equal(bridge.sourceState().locked, true);

  const stopped = await bridge.stop();
  assert.equal(stopped.confirmed, true);
  assert.equal(stopped.status.state, 'stopped');
  assert.equal(stopped.status.source.locked, false, 'status after confirmed Stop must not claim locked (Neon PAGE bug)');
  assert.equal(bridge.sourceState().locked, false, 'lock is released before any fresh review recasts');

  bridge.review('main');
  await bridge.start();
  goodAcks = false;
  const unconfirmed = await bridge.panic();
  assert.equal(unconfirmed.confirmed, false);
  assert.equal(unconfirmed.status.panic, 'unconfirmed');
  assert.equal(bridge.sourceState().locked, true, 'unconfirmed panic stays locked until a retry confirms');
  assert.throws(() => bridge.review('alt'), /locked/);

  goodAcks = true;
  const confirmed = await bridge.panic();
  assert.equal(confirmed.confirmed, true);
  assert.equal(confirmed.status.panic, 'confirmed');
  assert.equal(confirmed.status.source.locked, false, 'status after confirmed Panic must not claim locked');
  assert.equal(bridge.review('alt').sourceId, 'alt');
});

test('pairing expiry/failure releases lock without an idle Stop; source change still needs fresh consent', async (t) => {
  let codes = 0;
  const expHub = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      codes += 1;
      return reply({ device_code: `exp-device-${codes}`, user_code: `EXP-${codes}`, verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 600, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) return reply({ error: 'expired_token' }, 400);
  });
  const expired = createBridge({ fetch: expHub.fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => expired.stop().catch(() => {}));
  expired.review('main');
  await expired.pair();
  await waitForStatus(expired, (s) => s.pairingState === 'expired', 'pairing to expire');
  assert.equal(expired.sourceState().locked, false, 'expired code holds no grant, so the lock releases');
  assert.equal(expired.sourceState().reviewed, true, 'same-source review consent survives expiry for re-pairing');
  assert.equal(expired.status().pairing, null, 'dead code is not advertised');
  assert.throws(() => expired.changeSource('alt'), /fresh consent/, 'unlock does not waive explicit consent');
  assert.throws(() => expired.changeSource('alt', { consent: 'true' }), /fresh consent/);
  assert.equal(expired.review('alt').sourceId, 'alt', 'reviewing a new main needs no idle Stop after expiry');
  assert.equal(expired.sourceState().boundSourceId, 'alt');
  assert.equal((await expired.pair()).userCode, 'EXP-2', 're-pairing after expiry requests a fresh code');

  let failCodes = 0;
  const failHub = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      failCodes += 1;
      return reply({ device_code: `fail-device-${failCodes}`, user_code: `FAIL-${failCodes}`, verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 600, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) return reply({ error: 'access_denied' }, 400);
  });
  const failed = createBridge({ fetch: failHub.fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => failed.stop().catch(() => {}));
  failed.review('main');
  await failed.pair();
  await waitForStatus(failed, (s) => s.pairingState === 'failed', 'pairing to fail');
  assert.equal(failed.sourceState().locked, false, 'failed pairing releases the lock');
  assert.equal(failed.changeSource('alt', { consent: true }).boundSourceId, 'alt', 'consented change needs no idle Stop after failure');
  assert.equal(failed.sourceState().reviewed, false, 'source change clears review consent');
  await assert.rejects(failed.start(), /review an explicit sourceId/);
  failed.review('alt');
  assert.equal((await failed.pair()).userCode, 'FAIL-2');
});

test('review() recovers a failed initial start for same and new source, without accepting output pre-live', async (t) => {
  let failIngest = true;
  const sameHub = fakeHub((call) => {
    if (failIngest && call.url.endsWith('/v1/ingest/batch')) return reply({ error: 'synthetic outage' }, 500);
  });
  const same = createBridge({ fetch: sameHub.fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => same.stop().catch(() => {}));
  same.review('main');
  await assert.rejects(same.start());
  assert.equal(same.status().state, 'error');
  assert.equal(same.sourceState().locked, true, 'pre-live error stays locked until a recovery action');
  failIngest = false;
  assert.equal(same.review('main').sourceId, 'main', 're-review of the same main recasts the dead pre-live caster');
  assert.equal(same.sourceState().locked, false);
  await same.start();
  assert.equal(same.status().state, 'live');
  assert.equal((await same.output('main after review retry\r\n', 'main')).queued, true);
  await same.stop();

  failIngest = true;
  const altHub = fakeHub((call) => {
    if (failIngest && call.url.endsWith('/v1/ingest/batch')) return reply({ error: 'synthetic outage' }, 500);
  });
  const alt = createBridge({ fetch: altHub.fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => alt.stop().catch(() => {}));
  alt.review('main');
  await assert.rejects(alt.start());
  assert.equal(alt.review('alt').sourceId, 'alt', 'explicit review of a new main also recasts after a failed initial start');
  failIngest = false;
  await alt.start();
  assert.equal((await alt.output('alt after review switch\r\n', 'alt')).queued, true);
  assert.equal((await alt.output('main after review switch\r\n', 'main')).reason, 'not-bound-source');
  await alt.flush();
  const sent = outputFrames(altHub.calls).map((f) => f.data).join('');
  assert.match(sent, /alt after review switch/);
  assert.doesNotMatch(sent, /main after review switch/);
  await alt.stop();
});

test('sourceLost requires an explicit tag, invalidates synchronously, and resolves only after auto-stop completes', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  bridge.review('main');
  await bridge.start();
  assert.throws(() => bridge.sourceLost(), TypeError, 'missing tag throws instead of silently killing the bound stream');
  assert.throws(() => bridge.sourceLost(undefined), TypeError);
  assert.equal(bridge.status().state, 'live', 'refused loss reports leave the stream untouched');
  assert.equal((await bridge.output('still live main\r\n', 'main')).queued, true);

  const pending = bridge.sourceLost('main');
  assert.equal(typeof pending?.then, 'function', 'sourceLost is awaitable');
  assert.deepEqual(
    { lost: bridge.sourceState().sourceLost, reviewed: bridge.sourceState().reviewed },
    { lost: true, reviewed: false },
    'consent invalidation is synchronous, before the stop settles',
  );
  const lost = await pending;
  assert.equal(lost.confirmed, true, 'awaited loss reports the completed auto-stop');
  assert.equal(lost.sourceLost, true);
  assert.equal(lost.locked, false, 'completed loss stop releases the lock');
  assert.equal(lost.status.state, 'stopped');
  assert.ok(ingestBatches(calls).some((c) => c.body.frames?.some((f) => f.code === 'x')), 'exit frame sent');
  await assert.rejects(bridge.start(), /review/);

  const noop = await bridge.sourceLost('alt');
  assert.equal(noop.confirmed, true, 'losing a non-bound feed is a completed no-op');

  const idleHub = fakeHub();
  const idle = createBridge({ fetch: idleHub.fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => idle.stop().catch(() => {}));
  idle.review('main');
  const idleLost = await idle.sourceLost('main');
  assert.deepEqual(
    { confirmed: idleLost.confirmed, state: idleLost.status.state, locked: idleLost.locked },
    { confirmed: true, state: 'stopped', locked: false },
  );

  const liveHub = fakeHub();
  const live = createBridge({ fetch: liveHub.fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => live.stop().catch(() => {}));
  live.review('main');
  await live.start();
  const other = await live.sourceLost('alt');
  assert.equal(other.confirmed, true);
  assert.equal(live.sourceState().reviewed, true, 'non-bound loss preserves main consent');
  assert.equal(live.status().state, 'live');
  assert.equal((await live.output('main still bound\r\n', 'main')).queued, true);
  await live.stop();
});

test('HTTP /source-lost answers only after the auto-stop completes', async (t) => {
  const { fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  const http = await serving(bridge);
  t.after(() => cleanupBridge(bridge, http));
  await goLive(http, 'main');
  const lost = await http.post('/source-lost', { sourceId: 'main' });
  assert.equal(lost.status, 200);
  assert.equal(lost.body.confirmed, true);
  assert.equal(lost.body.status.state, 'stopped', 'HTTP completion, not a fire-and-forget void stop');
  assert.equal(lost.body.source.sourceLost, true);
  assert.equal(lost.body.source.locked, false);
});

test('late device code after source loss is stale: no token poll, no grant, no live', async (t) => {
  const codeDeferred = deferred();
  let tokenPolls = 0;
  const { calls, fetch } = fakeHub((call) => {
    if (call.url.endsWith('/v1/device/code')) return codeDeferred.promise;
    if (call.url.endsWith('/v1/device/token')) { tokenPolls += 1; return reply({ access_token: 'late-token', stream_id: 'late-stream' }); }
  });
  const bridge = createBridge({ fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));
  bridge.review('main');
  const pairing = bridge.pair();
  while (!calls.some((c) => c.url.endsWith('/v1/device/code'))) await tick();
  const lost = await bridge.sourceLost('main');
  assert.equal(lost.confirmed, true);
  assert.equal(bridge.status().state, 'stopped');
  codeDeferred.resolve(reply({ device_code: 'stale-device', user_code: 'LATE-LOSS', verification_uri: 'http://127.0.0.1:8787/pair', expires_in: 600, interval: 1 }));
  await assert.rejects(pairing, /cancelled|superseded/i);
  await tick(20);
  assert.equal(tokenPolls, 0, 'stale code never starts a token poll');
  assert.equal(bridge.status().paired, false);
  assert.equal(bridge.status().pairingState, 'idle');
  assert.equal(bridge.sourceState().locked, false);
  await assert.rejects(bridge.start(), /review/);
});

test('PAGE summary renders panic state and act() reports confirmed/unconfirmed plus every successful action', async (t) => {
  const { fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {} });
  const http = await serving(bridge);
  t.after(() => http.close());
  const page = await (await http.get('/')).text();
  assert.match(page, /s\.panic/, 'summary reads the panic field instead of omitting it');
  assert.match(page, /'Panic: ' \+ s\.panic/, 'summary shows Panic: unconfirmed/confirmed when not none');
  assert.match(page, /droppedWrites/, 'summary surfaces dropped writes');
  assert.match(page, /path === '\/panic'[\s\S]*?Panic confirmed/);
  assert.match(page, /path === '\/panic'[\s\S]*?Panic UNCONFIRMED/);
  assert.match(page, /path === '\/stop'[\s\S]*?Stream stopped \(confirmed\)/);
  assert.match(page, /path === '\/stop'[\s\S]*?Stop UNCONFIRMED/);
  assert.match(page, /path === '\/start'\) \{\s+feedback\('Go live accepted/, 'successful Go live clears stale feedback');
  assert.match(page, /path === '\/synthetic'[\s\S]*?Synthetic line queued/, 'successful synthetic press clears stale feedback');
  assert.match(page, /path === '\/sensitive'/, 'sensitive toggle reports its outcome');
  assert.match(page, /feedback\(path \+ ' succeeded\.'\)/, 'any other success clears stale feedback generically');
});

// --- Kimi final defensive privacy round: capability escaping + no raw caster bypass. ---

test('custom controlCapability and initial candidate interpolate into PAGE safely and still authenticate', async (t) => {
  const capabilities = [
    `cap'quote"double-back\\slash`,
    `</script><script>globalThis.__injected = true</script><!--`,
    `$& $' $\` $$ replacement-patterns`,
    `line-break\n\r\t-and-unicode-☃-end`,
  ];
  for (const [index, controlCapability] of capabilities.entries()) {
    const { fetch } = fakeHub();
    const candidate = `$&-candidate-'-</script>-${index}`;
    const bridge = createBridge({ controlCapability, sourceId: candidate, fetch, sleep: async () => {} });
    const http = await serving(bridge);
    t.after(() => http.close());

    const page = await (await http.get('/')).text();
    assert.equal((page.match(/<\/script>/g) ?? []).length, 1, 'capability/candidate cannot inject a second script close tag');
    const scriptBody = page.match(/<script type="module">\n([\s\S]*?)\n  <\/script>/)?.[1];
    assert.ok(scriptBody, 'module script block present');
    assert.doesNotMatch(scriptBody, /<\/script/i, 'no literal closing tag inside module script');
    // Syntax-check the full module script (wrapped for top-level await); never execute page side effects.
    new Script(`(async () => {\n${scriptBody}\n})()`, { filename: 'page-module.mjs' });

    const capabilityLiteral = scriptBody.match(/const controlCapability = (.*);/)?.[1];
    const initialLiteral = scriptBody.match(/const initialSourceId = (.*);/)?.[1];
    assert.equal(JSON.parse(capabilityLiteral), controlCapability, 'page recovers the exact capability string');
    assert.equal(JSON.parse(initialLiteral), candidate, 'page recovers the exact initial candidate string');
    if (controlCapability.includes('<')) assert.ok(capabilityLiteral.includes('\\u003c'), 'angle brackets are HTML-escaped inside the JS literal');

    if (!/[\r\n]/.test(controlCapability)) {
      // Header-safe custom strings (quotes, angle brackets, $ patterns) must work verbatim over HTTP.
      const reviewed = await http.post('/review', { sourceId: 'main' }, { 'X-MUDcast-Capability': controlCapability });
      assert.equal(reviewed.status, 200, JSON.stringify(reviewed.body));
      assert.equal(reviewed.body.sourceId, 'main');
      const wrong = await http.post('/review', { sourceId: 'alt' }, { 'X-MUDcast-Capability': `${controlCapability}x` });
      assert.equal(wrong.status, 403);
    }
  }
});

test('default random controlCapability still serves a working script with exact match', async (t) => {
  const { fetch } = fakeHub();
  const bridge = createBridge({ fetch, sleep: async () => {} });
  const http = await serving(bridge);
  t.after(() => http.close());
  const page = await (await http.get('/')).text();
  const scriptBody = page.match(/<script type="module">\n([\s\S]*?)\n  <\/script>/)[1];
  new Script(`(async () => {\n${scriptBody}\n})()`);
  const embedded = JSON.parse(scriptBody.match(/const controlCapability = (.*);/)[1]);
  assert.equal(embedded, bridge.controlCapability);
  assert.match(embedded, /^[0-9a-f]{64}$/);
});

test('bridge exposes no raw caster getter while injected-fetch testability keeps source checks enforced', async (t) => {
  const { calls, fetch } = fakeHub();
  const bridge = createBridge({ sourceId: 'main', fetch, sleep: async () => {}, flushMs: 60_000 });
  t.after(() => bridge.stop().catch(() => {}));

  for (let obj = bridge; obj && obj !== Object.prototype; obj = Object.getPrototypeOf(obj)) {
    assert.equal(Object.prototype.hasOwnProperty.call(obj, 'cast'), false, 'raw caster is not exposed directly or on a prototype');
  }
  assert.equal(bridge.cast, undefined);

  // Explicit review + start through the source-checked API only.
  assert.throws(() => bridge.review(), TypeError);
  bridge.review('main');
  bridge.notePaneFocus('alt');
  bridge.noteLeaderChange('leader');
  await bridge.start('main');
  assert.equal(bridge.sourceState().boundSourceId, 'main');

  await assert.rejects(bridge.output('untagged line\r\n'), TypeError);
  assert.deepEqual(
    { queued: (await bridge.output('alt line\r\n', 'alt')).queued, reason: (await bridge.output('leader line\r\n', 'leader')).reason },
    { queued: false, reason: 'not-bound-source' },
  );
  assert.equal((await bridge.output('main line\r\n', 'main')).queued, true);
  await bridge.flush();

  // Source loss: no silent fallback to alt/leader, fresh review required, output stays tagged.
  const lost = await bridge.sourceLost('main');
  assert.equal(lost.confirmed, true);
  assert.equal(lost.status.state, 'stopped');
  assert.equal((await bridge.output('main after loss\r\n', 'main')).reason, 'source-lost');
  assert.equal((await bridge.output('alt fallback\r\n', 'alt')).reason, 'not-bound-source');
  await assert.rejects(bridge.start(), /review an explicit sourceId/);

  bridge.review('main'); // deliberate fresh review of the explicitly chosen main (not focus/leader)
  await bridge.start();
  assert.equal((await bridge.output('main fresh consent\r\n', 'main')).queued, true);
  await bridge.flush();
  const sent = outputFrames(calls).map((f) => f.data).join('');
  assert.match(sent, /main line/);
  assert.match(sent, /main fresh consent/);
  assert.doesNotMatch(sent, /untagged line|alt line|leader line|after loss|fallback/);
  assert.equal((await bridge.stop()).confirmed, true);
});
