import { test } from 'node:test';
import assert from 'node:assert/strict';
import { MUDcastBroadcaster } from './index.js';

const reply = (body, status = 200) => new Response(JSON.stringify(body), { status });
const ackFor = (batch) => reply({ batch_id: batch.batch_id, accepted: batch.frames.length, deduplicated: 0, effective_delay_sec: 30 });

function make(handler, extra = {}) {
  const calls = [];
  const cast = new MUDcastBroadcaster({
    hubUrl: 'http://127.0.0.1:1',
    flushMs: 60_000,
    sleep: async () => {},
    fetch: async (url, init) => {
      const call = { url, init, raw: init.body, body: JSON.parse(init.body) };
      calls.push(call);
      return (await handler?.(call)) ?? ackFor(call.body);
    },
    ...extra,
  });
  return { cast, calls };
}

test('URL, privacy and consent rules', async () => {
  for (const hubUrl of ['http://example.test', 'http://127.example.test', '//127.0.0.1', 'javascript:1', 'https://u:p@example.test', 'https://example.test/x']) {
    assert.throws(() => new MUDcastBroadcaster({ hubUrl }), TypeError, hubUrl);
  }
  for (const hubUrl of ['https://example.test', 'http://localhost:2', 'http://[::1]:2']) new MUDcastBroadcaster({ hubUrl });
  assert.throws(() => new MUDcastBroadcaster({ hubUrl: 'https://a.test', privacyMode: 'structural' }), TypeError);
  const { cast, calls } = make();
  await assert.rejects(cast.start(), /consent/);
  await assert.rejects(cast.pair({}), /consent/);
  assert.equal(cast.writeOutput('before start'), false);
  assert.equal(calls.length, 0);
});

test('browser use is same-origin only', (t) => {
  globalThis.location = { origin: 'https://a.test' };
  t.after(() => delete globalThis.location);
  new MUDcastBroadcaster({ hubUrl: 'https://a.test' });
  assert.throws(() => new MUDcastBroadcaster({ hubUrl: 'https://b.test' }), /same-origin/);
});

test('retries resend the identical batch; sensitive writes are dropped', async () => {
  let fail = 0;
  const { cast, calls } = make(() => (fail-- > 0 ? reply({ code: 'capacity' }, 429) : undefined));
  await cast.start({ consent: true });
  cast.setSensitive(true);
  assert.equal(cast.writeOutput('password'), false);
  cast.setSensitive(false);
  cast.writeOutput('hello');
  fail = 2;
  await cast.flush();
  const sent = calls.slice(1);
  assert.equal(sent.length, 3);
  assert.equal(new Set(sent.map((c) => c.raw)).size, 1);
  assert.ok(!calls.some((c) => c.raw.includes('password')));
  assert.equal(sent[0].body.hello, undefined);
  assert.equal(sent[0].init.redirect, 'error');
  await cast.stop();
  assert.equal(calls.at(-1).body.frames[0].code, 'x');
});

test('large output is split into bounded frames and batches, and the queue is bounded', async () => {
  const { cast, calls } = make();
  await cast.start({ consent: true });
  const text = '\x1b[1m"é😀'.repeat(40_000);
  assert.equal(cast.writeOutput(text), true);
  assert.equal(cast.writeOutput('x'.repeat(2_000_000)), false);
  assert.equal(cast.status().droppedWrites, 1);
  await cast.flush();
  const frames = calls.flatMap((c) => c.body.frames);
  assert.equal(frames.map((f) => f.data).join(''), text);
  assert.ok(frames.every((f) => Buffer.byteLength(JSON.stringify(f.data)) <= 32 * 1024));
  assert.ok(calls.every((c) => Buffer.byteLength(c.raw) < 300 * 1024));
  await cast.stop();
});

test('failed delivery stops capture and stop() retries the same batch', async () => {
  let down = false;
  const { cast, calls } = make(() => { if (down) throw new Error('offline'); });
  await cast.start({ consent: true });
  cast.writeOutput('one');
  down = true;
  await assert.rejects(cast.flush());
  assert.equal(cast.status().state, 'error');
  assert.equal(cast.writeOutput('two'), false);
  assert.deepEqual(await cast.stop(), { confirmed: false });
  down = false;
  const lost = calls.at(-1).raw;
  assert.deepEqual(await cast.stop(), { confirmed: true });
  assert.equal(calls.at(-2).raw, lost);
  assert.equal(calls.at(-1).body.frames[0].code, 'x');
});

test('stop() retry after an unconfirmed exit batch resends only that batch, byte-identical', async () => {
  let exitDown = true;
  const { cast, calls } = make((call) => {
    if (exitDown && call.body.frames?.[0]?.code === 'x') throw new Error('offline');
  });
  await cast.start({ consent: true });
  cast.writeOutput('one');
  assert.deepEqual(await cast.stop(), { confirmed: false });
  const exitAttempts = calls.filter((c) => c.body.frames?.[0]?.code === 'x');
  assert.ok(exitAttempts.length >= 2, 'first stop retried the exit batch within its attempts');
  assert.equal(new Set(exitAttempts.map((c) => c.raw)).size, 1, 'every attempt resent the identical exit batch');
  const lostExit = exitAttempts.at(-1).raw;
  const before = calls.length;
  exitDown = false;
  assert.deepEqual(await cast.stop(), { confirmed: true });
  assert.equal(calls.length, before + 1, 'retry sends the kept exit batch once and mints no second exit frame');
  assert.equal(calls.at(-1).raw, lostExit);
});

test('panic jumps a hung batch and is unconfirmed until a matching ack', async () => {
  let mode = 'ok';
  const { cast, calls } = make((call) => {
    if (mode === 'hang' && call.body.frames[0]?.code === 'o') {
      return new Promise((_, rejected) => call.init.signal.addEventListener('abort', () => rejected(call.init.signal.reason)));
    }
    if (mode === 'bad') return reply({ batch_id: 'unrelated', accepted: 2, deduplicated: 0 });
  });
  await cast.start({ consent: true });
  cast.writeOutput('secret');
  mode = 'hang';
  const flushing = cast.flush().catch(() => {});
  await new Promise((r) => setImmediate(r));
  cast.writeOutput('queued secret');
  mode = 'bad';
  const first = cast.panic();
  assert.equal(cast.status().panic, 'pending');
  assert.equal(cast.writeOutput('after'), false);
  assert.deepEqual(await first, { confirmed: false });
  assert.equal(cast.status().panic, 'unconfirmed');
  assert.throws(() => cast.forget());
  const body = calls.at(-1).raw;
  mode = 'ok';
  assert.deepEqual(await cast.stop(), { confirmed: true }); // stop retries the panic
  assert.equal(calls.at(-1).raw, body);
  assert.deepEqual(calls.at(-1).body.frames.map((f) => f.code), ['p', 'x']);
  assert.equal(calls.filter((c) => c.raw.includes('queued secret')).length, 0);
  await flushing;
});

test('panic during the opening batch carries hello and cannot go live', async () => {
  let release;
  let first = true;
  const { cast, calls } = make(() => {
    if (first) { first = false; return new Promise((r) => { release = r; }); }
  });
  const starting = assert.rejects(cast.start({ consent: true }));
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(await cast.panic(), { confirmed: true });
  assert.ok(calls.at(-1).body.hello);
  release(ackFor(calls[0].body));
  await starting;
  assert.equal(cast.status().state, 'panicked');
});

test('pairing keeps the token private and binds the granted stream', async () => {
  let polls = 0;
  const { cast, calls } = make((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      return reply({ device_code: 'd', user_code: 'ABC-123', verification_uri: 'http://127.0.0.1:1/pair', expires_in: 60, interval: 1 });
    }
    if (call.url.endsWith('/v1/device/token')) {
      return polls++ ? reply({ access_token: 'synthetic-token', stream_id: 'granted', broadcaster: 'tester' }) : reply({ error: 'authorization_pending' }, 400);
    }
  });
  const pairing = await cast.pair({ consent: true });
  await assert.rejects(cast.start({ consent: true }), /pairing/);
  await pairing.complete();
  await cast.start({ consent: true });
  assert.equal(calls.at(-1).body.stream_id, 'granted');
  assert.equal(calls.at(-1).init.headers.Authorization, 'Bearer synthetic-token');
  assert.ok(!JSON.stringify([cast, cast.status(), pairing]).includes('synthetic-token'));
  await cast.stop();
  cast.forget();
  assert.equal(cast.status().paired, false);
});

test('regression: queued GMCP is a snapshot of the object at write time', async () => {
  const { cast, calls } = make();
  await cast.start({ consent: true });
  const data = { note: 'public' };
  cast.writeGMCP('Char.Vitals', data);
  data.note = 'private';
  await cast.flush();
  assert.equal(calls.at(-1).body.frames[0].data.data.note, 'public');
  await cast.stop();
});

test('regression: a transient poll failure does not abandon pairing', async () => {
  let polls = 0;
  const { cast } = make((call) => {
    if (call.url.endsWith('/v1/device/code')) {
      return reply({ device_code: 'd', user_code: 'u', verification_uri: 'https://a.test/pair', expires_in: 60, interval: 1 });
    }
    if (!polls++) throw new Error('offline');
    return reply({ access_token: 'synthetic-token', stream_id: 'granted' });
  });
  await (await cast.pair({ consent: true })).complete();
  assert.equal(cast.status().paired, true);
});

test('regression: explicit delaySec 0 is sent on the wire (hub minimum still applies)', async () => {
  const { cast, calls } = make(undefined, { delaySec: 0 });
  await cast.start({ consent: true });
  assert.equal(calls[0].body.hello.meta.delay_sec, 0);
  await cast.stop();
});

test('pairing discloses requested delay (explicit 0, default, custom) and privacy metadata', async () => {
  for (const [options, want] of [
    [{ delaySec: 5, privacyMode: 'heuristic', allowClips: true }, { delay_sec: 5, privacy_mode: 'heuristic', allow_clips: true, allow_vod: false }],
    [{ delaySec: 0 }, { delay_sec: 0, privacy_mode: 'none', allow_clips: false, allow_vod: false }],
    [{}, { delay_sec: 30, privacy_mode: 'none', allow_clips: false, allow_vod: false }],
  ]) {
    const { cast, calls } = make((call) => {
      if (call.url.endsWith('/v1/device/code')) {
        return reply({ device_code: 'd', user_code: 'ABC-123', verification_uri: 'http://127.0.0.1:1/pair', expires_in: 60, interval: 1 });
      }
    }, options);
    await cast.pair({ consent: true }); // resolves after POST /v1/device/code, before any polling
    const body = calls[0].body;
    for (const [k, v] of Object.entries(want)) assert.equal(body[k], v, `${k} for ${JSON.stringify(options)}`);
    assert.ok(Object.hasOwn(body, 'delay_sec'), 'delay_sec always present on pairing request');
    assert.equal(body.verified_mud, undefined);
    await cast.panic();
  }
});

test('unsafe verification URL is rejected', async () => {
  const { cast } = make(() => reply({ device_code: 'd', user_code: 'u', verification_uri: 'javascript:alert(1)' }));
  await assert.rejects(cast.pair({ consent: true }), TypeError);
});
