// Web bridge quickstart example: your browser control page -> this bridge
// server -> a MUDcast hub -> viewers. Synthetic text only.
//
// Run it (from a MUDcast checkout, after starting a loopback hub):
//   node examples/web-bridge/bridge.mjs
// Then open http://127.0.0.1:8899/, enter and Review source for the chosen
// main, then use Approve pairing (only when your hub requires auth), Go live,
// Send synthetic text, Panic and Stop.
//
// Copying it out of the checkout: the SDK has zero dependencies. Either
// keep the relative import below pointing at a checkout's packages/client,
// install the checkout folder locally (no network, no new dependency):
//   npm install --offline --no-audit --no-fund /path/to/mudcast/packages/client
// or, when you have the hub tarball, install it the same way:
//   npm install --offline --no-audit --no-fund ./mudcast-client-0.2.0.tgz
// and change the import to:  from '@mudcast/client'
//
// This example is deliberately loopback-only, single-operator and
// in-memory (see the guide for what a production bridge must add). It
// never returns the ingest token to the browser: the page only ever
// sees status. One SDK caster is single-use, so each broadcast session
// gets its own MUDcastBroadcaster; after a confirmed stop or panic the
// next review/pair/start recasts with a fresh one (re-pair if your hub
// requires auth). Ordinary lines are queued for the SDK's batcher;
// call flush() only to drain on demand, never per line.
//
// Multi-character clients publish ONE stream for the explicitly reviewed
// main character (the main need not be the party leader). An explicit,
// valid sourceId must be reviewed with review(sourceId) / POST /review
// before pairing or starting. The source is locked from pairing through
// broadcast: pair/start never reselect it, pane focus and leader changes
// never switch it, and output(text, sourceId) requires a matching tag.
// Losing the bound source invalidates review consent, ends the session
// (a live stream is stopped, not left idling), and requires a fresh
// review before the next Go live; there is never automatic fallback to
// another feed. This is a bridge-local choice, not an MCSP restriction.
import { createServer } from 'node:http';
import { randomBytes, timingSafeEqual } from 'node:crypto';
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { MUDcastBroadcaster } from '../../packages/client/index.js';

export const SYNTHETIC_LINES = [
  'You are standing in a synthetic room.\r\n',
  'A synthetic lantern flickers.\r\n',
  'Synthetic line three.\r\n',
];

function loopbackHubUrl(raw = 'http://127.0.0.1:8787') {
  const url = new URL(raw);
  const loopback = url.hostname === 'localhost' || url.hostname === '[::1]' || /^127\.\d+\.\d+\.\d+$/.test(url.hostname);
  if (url.protocol !== 'http:' || !loopback || url.username || url.password || url.pathname !== '/' || url.search || url.hash) {
    throw new TypeError('this example only publishes to a loopback http hub origin, for example http://127.0.0.1:8787');
  }
  return url.origin;
}

function validSourceId(id) {
  if (typeof id !== 'string' || id.trim() === '' || id.length > 128 || /[\u0000-\u001f\u007f]/.test(id)) {
    throw new TypeError('sourceId must be a non-empty string (1..128 characters, no control characters)');
  }
  return id;
}

function httpError(message, status) {
  const error = new Error(message);
  error.status = status;
  return error;
}

function conflict(message) {
  return httpError(message, 409);
}

export function createBridge(options = {}) {
  const hubUrl = loopbackHubUrl(options.hubUrl);
  // Library callers must choose explicitly; the CLI below explicitly passes
  // MUDCAST_SOURCE_ID ?? 'main'. Even a preconfigured candidate is not
  // reviewed until review(sourceId) is called with an explicit sourceId.
  const initialSource = options.sourceId ?? options.mainCharacter;
  let boundSourceId = initialSource === undefined ? null : validSourceId(initialSource);
  // A fixed character label is a single-source convenience only: it is
  // dropped whenever the bound source changes (review/changeSource), so a
  // new feed is never labelled with the previous character. Empty or
  // non-string labels fall back to the bound source id.
  if (options.character !== undefined && options.character !== null && typeof options.character !== 'string') {
    throw new TypeError('character must be a string when provided');
  }
  let characterOverride = typeof options.character === 'string' && options.character.trim() ? options.character : null;
  const delaySec = options.delaySec ?? 5;
  if (!Number.isInteger(delaySec) || delaySec < 0 || delaySec > 86400) {
    throw new TypeError('delaySec must be an integer between 0 and 86400');
  }
  // The example itself filters nothing and declares 'none'. An integrator
  // who runs their own filter may declare 'heuristic' (the SDK refuses
  // 'structural' for a client); never claim either without running it.
  const privacyMode = options.privacyMode ?? 'none';
  if (privacyMode !== 'none' && privacyMode !== 'heuristic') {
    throw new TypeError("privacyMode must be 'none' or 'heuristic'; this example runs no filter, so 'none' is the honest default");
  }
  const controlCapability = typeof options.controlCapability === 'string' && options.controlCapability
    ? options.controlCapability
    : randomBytes(32).toString('hex');

  let cast = null;
  let session = 0;
  let pairingInfo = null;
  let pairingPromise = null;
  let pairingState = 'idle'; // idle | pending | complete | failed | expired
  let pairInFlight = null; // coalesces device-code requests as well as pending state
  let pairAttempt = 0;
  let lifecycleEpoch = 0;
  let sessionLocked = false; // locked from device-code grant through end of session; released on confirmed stop/panic and on pairing expiry/failure (no grant)
  let sourceLostFlag = false;
  let reviewedSourceId = null; // explicit review/consent bound to this exact sourceId
  let startPromise = null;
  let wentLive = false;
  let stopAttempted = false;
  let lastError = '';
  let syntheticIndex = 0;

  function makeCast() {
    session += 1;
    return new MUDcastBroadcaster({
      hubUrl,
      title: options.title ?? 'Web bridge synthetic sample',
      mud: options.mud ?? 'local.example',
      character: characterOverride ?? boundSourceId ?? '',
      broadcaster: options.broadcaster,
      delaySec,
      privacyMode,
      fetch: options.fetch,
      sleep: options.sleep,
      flushMs: options.flushMs,
    });
  }
  cast = makeCast();

  function sourceState() {
    const status = cast.status();
    // Displayed lock never outlives a terminal session: after a confirmed
    // stop/panic the flag is cleared too, and this guard keeps /status
    // honest on any path that reaches stopped/confirmed-panic first.
    const terminal = status.state === 'stopped' || status.panic === 'confirmed';
    return {
      boundSourceId,
      sourceLost: sourceLostFlag,
      locked: sessionLocked && !terminal,
      reviewed: reviewedSourceId !== null && reviewedSourceId === boundSourceId,
    };
  }

  function bridgeStatus() {
    const casterStatus = cast.status();
    return {
      ...casterStatus,
      lastError: lastError || casterStatus.lastError,
      session,
      source: sourceState(),
      reviewedSourceId,
      pairingState,
      // Public code/URLs are only actionable while approval is pending.
      // Once pairing completes, expires or fails, status no longer
      // advertises the dead code (the object is kept internally so a
      // repeat pair() on a completed grant stays consistent, and
      // device_code/access_token are never exposed anywhere).
      pairing: pairingState === 'pending' ? pairingInfo : null,
    };
  }

  // Replace only a finished, unlocked or provably pre-live failed caster.
  // Every replacement invalidates prior review consent and bumps the epoch
  // so late async completions from the old caster cannot mutate this one.
  function replaceCaster({ forget = false } = {}) {
    lifecycleEpoch += 1;
    pairAttempt += 1;
    const old = cast;
    if (forget && old) {
      try { old.forget(); } catch { /* not in a forgettable state */ }
    }
    pairInFlight = null;
    pairingInfo = null;
    pairingPromise = null;
    pairingState = 'idle';
    startPromise = null;
    sessionLocked = false;
    sourceLostFlag = false;
    reviewedSourceId = null;
    wentLive = false;
    stopAttempted = false;
    lastError = '';
    cast = makeCast();
  }

  function maybeRecast() {
    const status = cast.status();
    if (status.state === 'stopped' || status.panic === 'confirmed') {
      replaceCaster({ forget: true });
    }
  }

  function reviewSummary() {
    return {
      sourceId: reviewedSourceId,
      character: characterOverride ?? reviewedSourceId,
      hubUrl,
      delaySec,
      privacyMode,
    };
  }

  // Explicit selection before review: review() never defaults to boundSourceId.
  // Review is an unlocked pre-pairing confirmation; pair/start lock that exact
  // reviewed source and never accept a different one as a selector.
  function review(sourceId) {
    const id = validSourceId(sourceId);
    maybeRecast();
    const status = cast.status();
    if (pairInFlight || pairingState === 'pending' || ['starting', 'live', 'stopping'].includes(status.state)) {
      throw conflict('source/session is locked while pairing or broadcasting; stop first before reviewing');
    }
    // A failed initial start never went live and accepted no output, so
    // review() recasts it exactly like start()/changeSource() already do:
    // the same source can be re-reviewed for a retry, or a new source
    // explicitly reviewed, without an idle Stop first. Post-live errors
    // (wentLive or a stop attempt) stay locked below.
    const failedInitialStart = status.state === 'error' && !wentLive && !stopAttempted;
    if (!failedInitialStart && sessionLocked) {
      throw conflict('session is locked; stop or confirm panic before reviewing a source again');
    }
    if (boundSourceId !== id) {
      characterOverride = null;
      boundSourceId = id;
      if (!failedInitialStart) replaceCaster({ forget: status.state === 'idle' }); // rebuild hello.meta.character for the new source
    }
    if (failedInitialStart) recastInitialStartError();
    boundSourceId = id;
    reviewedSourceId = id;
    sourceLostFlag = false; // fresh explicit review of an unlocked idle feed
    lastError = '';
    return reviewSummary();
  }

  function assertReviewedSource(requestedSource) {
    if (requestedSource !== undefined) {
      const requested = validSourceId(requestedSource);
      if (requested !== boundSourceId) {
        throw conflict(`requested source ${requested} does not match reviewed/bound source ${boundSourceId ?? 'none'}`);
      }
    }
    if (!reviewedSourceId || reviewedSourceId !== boundSourceId) {
      throw conflict('review an explicit sourceId first with bridge.review(sourceId) or POST /review');
    }
    if (sourceLostFlag) {
      throw conflict('bound source was lost and review consent was invalidated; stop and review explicitly again');
    }
  }

  function recastInitialStartError() {
    // Only a caster that never went live and never had stop() attempted can
    // be dropped without stranding uncertain queued output or exit frames.
    if (cast.status().state !== 'error' || wentLive || stopAttempted) return false;
    const keepReview = reviewedSourceId;
    replaceCaster({ forget: false });
    reviewedSourceId = keepReview;
    return true;
  }

  // Ask the hub for a device code only after an explicit review of the bound
  // source. A person approves it in a browser at verificationUriComplete;
  // this bridge only polls (SDK complete()) and never approves for them.
  // Expired/failed codes are never cached. Concurrent calls before the code
  // arrives share one request; stale completions after stop/source loss are
  // ignored and never attach their token or status to the current session.
  async function pair(requestedSource) {
    assertReviewedSource(requestedSource);
    recastInitialStartError(); // allow re-pairing on the fresh caster after a failed initial start
    if (pairingState === 'complete' && cast.status().paired) return pairingInfo;
    if (pairingState === 'complete' && !cast.status().paired) {
      return Promise.reject(conflict('pairing marked complete without a grant; stop and review again before re-pairing'));
    }
    if (pairingState === 'pending' && pairingInfo) return Promise.resolve(pairingInfo);
    if (pairInFlight) return pairInFlight;

    const epoch = lifecycleEpoch;
    const attempt = ++pairAttempt;
    const castRef = cast;
    pairingInfo = null;
    pairingState = 'idle';

    const run = (async () => {
      try {
        const pairing = await castRef.pair({ consent: true });
        if (epoch !== lifecycleEpoch || castRef !== cast || attempt !== pairAttempt) {
          throw conflict('pairing was cancelled or superseded by a stop or source change');
        }
        sessionLocked = true;
        pairingInfo = {
          userCode: pairing.userCode,
          verificationUri: pairing.verificationUri,
          verificationUriComplete: pairing.verificationUriComplete ?? pairing.verificationUri,
          expiresInSec: pairing.expiresInSec,
        };
        pairingState = 'pending';
        pairingPromise = pairing.complete().then(
          () => {
            if (attempt === pairAttempt && epoch === lifecycleEpoch && castRef === cast) pairingState = 'complete';
          },
          (error) => {
            if (attempt !== pairAttempt || epoch !== lifecycleEpoch || castRef !== cast) return;
            pairingState = error?.code === 'expired_token' ? 'expired' : 'failed';
            sessionLocked = false; // a dead code holds no grant: review/changeSource/re-pair need no idle Stop first
            lastError = error?.message ?? 'pairing failed';
          },
        );
        return pairingInfo;
      } catch (error) {
        if (attempt !== pairAttempt || epoch !== lifecycleEpoch || castRef !== cast) {
          // Stale completion (Stop/source loss superseded this attempt):
          // report a clean cancellation, never the raw abort/offline error
          // a late hub response produced, and touch no current state.
          throw conflict('pairing was cancelled or superseded by a stop or source change');
        }
        pairingState = 'idle';
        pairingInfo = null;
        sessionLocked = false;
        lastError = error?.message ?? 'pairing failed';
        throw error;
      }
    })();
    const trackedPair = run.finally(() => { if (pairInFlight === trackedPair) pairInFlight = null; });
    pairInFlight = trackedPair;
    return trackedPair;
  }

  // Synchronous preparation shared by library start() and POST /start so
  // validation errors are never hidden behind a 202 pending response.
  function beginStart(requestedSource) {
    // Failed preconditions below have no side effects (no recast on refusal).
    if (requestedSource !== undefined && validSourceId(requestedSource) !== boundSourceId) {
      throw conflict(`requested source ${requestedSource} does not match reviewed/bound source ${boundSourceId ?? 'none'}`);
    }
    const initialStatus = cast.status();
    if (initialStatus.panic === 'unconfirmed') {
      throw conflict('panic is unconfirmed; retry panic() until confirmed before starting again');
    }
    if (initialStatus.state === 'error' && (wentLive || stopAttempted)) {
      throw conflict('session entered error after start/stop; retry stop() or panic() until confirmed before starting again');
    }
    assertReviewedSource(requestedSource);
    if (cast.status().state === 'live') return { pending: false, promise: Promise.resolve(bridgeStatus()) };
    if (startPromise) return { pending: pairingState === 'pending', promise: startPromise };

    const status = cast.status();
    if (status.state === 'error') {
      // A hub-granted token is not copied, so auth hubs pair() again.
      if (!recastInitialStartError()) {
        throw conflict('session entered error after start/stop; retry stop() or panic() until confirmed before starting again');
      }
    } else if (status.state !== 'idle') {
      throw conflict(`cannot start from state ${status.state}; retry stop() or panic() to finish the current session`);
    }

    const epoch = lifecycleEpoch;
    const castRef = cast;
    sessionLocked = true;
    lastError = '';
    const operation = (async () => {
      if (pairingState === 'pending' && pairingPromise) await pairingPromise;
      if (epoch !== lifecycleEpoch || castRef !== cast || reviewedSourceId !== boundSourceId || sourceLostFlag) {
        throw conflict('start cancelled because source review or consent was invalidated');
      }
      if (pairingState === 'failed' || pairingState === 'expired') {
        sessionLocked = false; // this start never reached the caster and holds no grant
        throw conflict(`pairing ${pairingState}; choose Approve pairing for a fresh code, then Go live`);
      }
      if (pairingState === 'complete' && !castRef.status().paired) {
        throw conflict('pairing is marked complete without a grant; stop and pair again');
      }
      await castRef.start({ consent: true });
      if (epoch !== lifecycleEpoch || castRef !== cast) {
        throw conflict('start was superseded by stop or a source change');
      }
      wentLive = true;
      return bridgeStatus();
    })().catch((error) => {
      if (castRef === cast) lastError = error?.message ?? String(error);
      throw error;
    });
    const tracked = operation.finally(() => { if (startPromise === tracked) startPromise = null; });
    startPromise = tracked;
    return { pending: pairingState === 'pending', promise: tracked };
  }

  async function start(requestedSource) {
    return beginStart(requestedSource).promise;
  }

  // Queue one explicitly tagged feed's text for the bound source only.
  // fromSource is mandatory (never defaults to the bound source). Lines
  // are batched by the SDK (250 ms / 64 frames); text from another member's
  // feed is dropped here, while ordinary party activity visible on the
  // bound feed flows because identity is matched by feed, not by names.
  async function output(text, fromSource) {
    if (typeof text !== 'string' || text === '') throw new TypeError('output text must be a non-empty string');
    const sourceId = validSourceId(fromSource);
    if (sourceId !== boundSourceId) return { queued: false, reason: 'not-bound-source', sourceId, status: bridgeStatus() };
    if (sourceLostFlag) return { queued: false, reason: 'source-lost', sourceId, status: bridgeStatus() };
    const queued = cast.writeOutput(text);
    const state = cast.status();
    // Every refusal carries an explicit reason so callers can tell an
    // expected local pause (sensitive) from not-live, panicked and
    // queue-full without treating any of them as a successful queue.
    const reason = queued ? null
      : state.sensitive ? 'sensitive'
      : state.panic && state.panic !== 'none' ? 'panicked'
      : state.state === 'panicked' ? 'panicked'
      : state.state !== 'live' ? 'not-live'
      : 'queue-full';
    return { queued, sourceId, ...(reason ? { reason } : {}), status: bridgeStatus() };
  }

  async function synthetic() {
    const line = SYNTHETIC_LINES[syntheticIndex % SYNTHETIC_LINES.length];
    const result = boundSourceId === null
      ? { queued: false, reason: 'no-reviewed-source', sourceId: null, status: bridgeStatus() }
      : await output(line, boundSourceId);
    if (result.queued) syntheticIndex += 1;
    return { line, ...result };
  }

  async function flush() {
    await cast.flush();
    return cast.status();
  }

  // Sensitive suppression is local only: while on, writes are dropped
  // and nothing is queued, but the stream stays live. It is not a
  // protocol mask (masks need the Go WebSocket SDK).
  function setSensitive(on) {
    cast.setSensitive(on === true);
    return cast.status();
  }

  // Focus and leader are observations only: they never switch the
  // bound source. A silently switched feed would publish a character
  // nobody consented to stream.
  function notePaneFocus() { return sourceState(); }
  function noteLeaderChange() { return sourceState(); }

  // Loss requires the explicit tag in-process as well as over HTTP: a
  // missing/invalid sourceId throws synchronously (TypeError) and can
  // never silently kill the bound stream. Invalidation (loss flag,
  // cleared review, epoch bump) is synchronous; the returned promise
  // settles only after any auto-stop completes, resolving
  // { ...sourceState, confirmed, status } so callers inspect the stop
  // outcome instead of polling. confirmed:false on a post-live error /
  // unconfirmed panic means the operator's retry Stop/Panic path owns
  // completion (the 409 recovery messages describe it); a non-bound
  // loss is a no-op resolving confirmed:true.
  function sourceLost(sourceId) {
    validSourceId(sourceId);
    if (sourceId !== boundSourceId) {
      return Promise.resolve({ ...sourceState(), confirmed: true, status: bridgeStatus() });
    }
    const castRef = cast;
    const before = cast.status();
    const preLiveStartError = before.state === 'error' && !wentLive && !stopAttempted;
    sourceLostFlag = true;
    reviewedSourceId = null; // invalidate review/consent immediately
    lifecycleEpoch += 1; // a start waiting on pairing must not proceed
    if (preLiveStartError) {
      // The dead caster never went live and accepted no output, so it
      // can be dropped straight away; keep the loss flag and cleared
      // review on the fresh caster (replaceCaster resets both).
      recastInitialStartError();
      sourceLostFlag = true;
      reviewedSourceId = null;
      return Promise.resolve({ ...sourceState(), confirmed: true, status: bridgeStatus() });
    }
    const needsStop = pairInFlight || pairingState === 'pending'
      || ['starting', 'live', 'idle', 'stopping'].includes(before.state);
    if (!needsStop) {
      return Promise.resolve({ ...sourceState(), confirmed: false, status: bridgeStatus() });
    }
    // End the session instead of leaving an idle live stream (or a
    // paired-but-never-started grant) open on a feed that is gone:
    // stop() aborts any pairing poll, drains only output queued
    // before the loss, and sends the exit frame. A transient
    // reconnect then needs Stop-confirmation + fresh review + Go
    // live; nothing resumes silently.
    return (async () => {
      let confirmed = false;
      try {
        confirmed = (await stop()).confirmed === true;
      } catch (error) {
        if (castRef === cast) lastError = error?.message ?? String(error);
      }
      return { ...sourceState(), confirmed, status: bridgeStatus() };
    })();
  }

  // Changing the bound source needs a fresh deliberate consent action and
  // either an unlocked pre-pairing state or a confirmed ended session. A
  // completed pairing, pending code, live stream, unconfirmed stop/panic,
  // or post-start error stays locked to its reviewed character. Source
  // changes clear review consent so the new source must be reviewed again.
  function changeSource(newSourceId, opts) {
    validSourceId(newSourceId);
    if (opts?.consent !== true) {
      throw conflict('changing source requires fresh consent: pass { consent: true } from a deliberate user action');
    }
    if (pairInFlight) throw conflict('device pairing request is in progress; stop first, then change source');
    const status = cast.status();
    const ended = pairingState !== 'pending'
      && (status.state === 'stopped' || status.panic === 'confirmed');
    const failedInitialStart = status.state === 'error' && !wentLive && !stopAttempted;
    if (sessionLocked && !ended && !failedInitialStart) {
      throw conflict(`source locked to ${boundSourceId} for this pairing/broadcast; stop (and confirm panic if needed) first, then change source with fresh consent`);
    }
    if (boundSourceId !== newSourceId) characterOverride = null;
    boundSourceId = newSourceId;
    replaceCaster({ forget: status.state === 'idle' || ended });
    return sourceState(); // reviewed is false: fresh review is required
  }

  async function panic() {
    lifecycleEpoch += 1;
    pairAttempt += 1;
    reviewedSourceId = null;
    pairingState = 'idle';
    pairingInfo = null;
    pairingPromise = null;
    const result = await cast.panic();
    if (result.confirmed) sessionLocked = false; // unconfirmed panic stays locked until a retry confirms
    return { ...result, status: bridgeStatus() };
  }

  async function stop() {
    lifecycleEpoch += 1;
    pairAttempt += 1;
    reviewedSourceId = null; // Go-live consent ends with the session
    stopAttempted = true;
    const result = await cast.stop();
    pairingState = 'idle';
    pairingInfo = null;
    pairingPromise = null;
    if (result.confirmed) sessionLocked = false; // unconfirmed stop stays locked until a retry confirms
    return { ...result, status: bridgeStatus() };
  }

  function sendJson(res, status, body, extraHeaders = {}) {
    res.writeHead(status, {
      'Content-Type': 'application/json; charset=utf-8',
      'Cache-Control': 'no-store',
      'X-Content-Type-Options': 'nosniff',
      'Cross-Origin-Resource-Policy': 'same-origin',
      ...extraHeaders,
    });
    res.end(JSON.stringify(body));
  }

  async function readJson(req) {
    const mediaType = String(req.headers['content-type'] ?? '').split(';', 1)[0].trim().toLowerCase();
    if (mediaType !== 'application/json') throw httpError('Content-Type must be application/json', 415);
    const chunks = [];
    let size = 0;
    for await (const chunk of req) {
      size += chunk.length;
      if (size > 64 * 1024) throw httpError('request body too large', 413);
      chunks.push(chunk);
    }
    if (size === 0) return {};
    let body;
    try {
      body = JSON.parse(Buffer.concat(chunks).toString('utf8'));
    } catch {
      throw httpError('request body must be valid JSON', 400);
    }
    if (!body || typeof body !== 'object' || Array.isArray(body)) throw new TypeError('JSON body must be an object');
    return body;
  }

  // Strict loopback Host on every request (blocks DNS rebinding), and on
  // mutations an exact same-origin loopback Origin, JSON media type, and
  // a non-simple random session capability header. No CORS grant is sent.
  function loopbackHost(req) {
    const address = server.address();
    const port = address && typeof address === 'object' ? address.port : null;
    const raw = req.headers.host;
    if (!port || typeof raw !== 'string') return null;
    const match = /^(127\.0\.0\.1|localhost):(\d+)$/i.exec(raw);
    if (!match || Number(match[2]) !== port) return null;
    return `${match[1].toLowerCase()}:${port}`;
  }

  function hasCapability(req) {
    const supplied = req.headers['x-mudcast-capability'];
    if (typeof supplied !== 'string') return false;
    const a = Buffer.from(supplied);
    const b = Buffer.from(controlCapability);
    return a.length === b.length && timingSafeEqual(a, b);
  }

  // These routes are the bridge's own control API for its operator page.
  // They are not a MUDcast API. Keep the server bound to loopback; exposing
  // it anywhere else also requires real operator auth and TLS.
  const server = createServer(async (req, res) => {
    try {
      const host = loopbackHost(req);
      if (!host) return sendJson(res, 403, { error: 'Host must be 127.0.0.1 or localhost on this bridge port' });
      const origin = `http://${host}`;
      const url = new URL(req.url, origin);
      if (req.method === 'GET' && url.pathname === '/') {
        res.writeHead(200, {
          'Content-Type': 'text/html; charset=utf-8',
          'Cache-Control': 'no-store',
          'X-Content-Type-Options': 'nosniff',
          'Cross-Origin-Resource-Policy': 'same-origin',
        });
        return res.end(renderPage(boundSourceId, controlCapability));
      }
      if (req.method === 'GET' && url.pathname === '/status') return sendJson(res, 200, bridgeStatus());
      if (req.method === 'OPTIONS') return sendJson(res, 403, { error: 'cross-origin preflight refused' });
      if (req.method !== 'POST') return sendJson(res, 404, { error: 'not found' });

      if (req.headers.origin !== origin) return sendJson(res, 403, { error: 'Origin must exactly match this bridge loopback origin' });
      if (!hasCapability(req)) return sendJson(res, 403, { error: 'missing or invalid bridge control capability' });
      const body = await readJson(req);

      if (url.pathname === '/review') return sendJson(res, 200, review(body.sourceId));
      if (url.pathname === '/pair') return sendJson(res, 200, await pair(body.sourceId));
      if (url.pathname === '/start') {
        const begun = beginStart(body.sourceId); // validates synchronously; throws 400/409, never fake 202
        if (begun.pending) {
          begun.promise.catch((error) => { lastError = error?.message ?? String(error); });
          return sendJson(res, 202, { pending: true, ...bridgeStatus() });
        }
        return sendJson(res, 200, await begun.promise);
      }
      if (url.pathname === '/output') {
        const result = await output(body.text, body.sourceId);
        return sendJson(res, result.queued ? 200 : 409, result);
      }
      if (url.pathname === '/synthetic') {
        const result = await synthetic();
        return sendJson(res, result.queued ? 200 : 409, result);
      }
      if (url.pathname === '/flush') return sendJson(res, 200, { status: await flush() });
      if (url.pathname === '/sensitive') return sendJson(res, 200, { status: setSensitive(body.on === true) });
      if (url.pathname === '/source') {
        return sendJson(res, 200, { source: changeSource(body.sourceId ?? body.newSourceId, { consent: body.consent === true }) });
      }
      if (url.pathname === '/source-lost') {
        if (body.sourceId === undefined) throw new TypeError('sourceId is required on /source-lost');
        const lost = await sourceLost(body.sourceId); // settles after any auto-stop completes
        return sendJson(res, 200, { source: lost, confirmed: lost.confirmed, status: lost.status });
      }
      if (url.pathname === '/panic') return sendJson(res, 200, await panic());
      if (url.pathname === '/stop') return sendJson(res, 200, await stop());
      return sendJson(res, 404, { error: 'not found' });
    } catch (error) {
      const status = Number.isInteger(error.status) && error.status >= 400 && error.status < 600 ? error.status : error instanceof TypeError ? 400 : 500;
      return sendJson(res, status, { error: error.message, status: bridgeStatus() });
    }
  });

  return {
    server,
    // No raw caster getter: every text write goes through bridge.output(text,
    // fromSource) so the mandatory feed tag and loss/review checks cannot be
    // bypassed in-process. Tests stay fully injectable via options.fetch/sleep.
    controlCapability, // trusted in-process HTTP clients only; never expose remotely
    hubUrl,
    review, pair, start, output, synthetic, flush, setSensitive,
    notePaneFocus, noteLeaderChange, sourceLost, changeSource, sourceState,
    panic, stop,
    status: bridgeStatus,
  };
}

function renderPage(initialSourceId, controlCapability) {
  // JSON-encode into JS string literals, escape '<' so neither value can close
  // the script element or open markup, and use function replacers so '$&' or
  // "$'" sequences inside caller-supplied strings stay literal.
  const safeInitial = JSON.stringify(initialSourceId ?? null).replace(/</g, '\\u003c');
  const safeCapability = JSON.stringify(controlCapability).replace(/</g, '\\u003c');
  return PAGE.replace('__CONTROL_CAPABILITY__', () => safeCapability).replace('__INITIAL_SOURCE__', () => safeInitial);
}

const PAGE = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Web bridge synthetic sample</title>
</head>
<body>
  <h1>Web bridge synthetic sample</h1>
  <p>Synthetic text only. This page talks to your bridge on this machine.
     The bridge talks to the hub. Viewers never see this page.</p>
  <ol>
    <li>Enter the main character's feed ID and choose <strong>Review source</strong>.
        Review binds that one source (leader or not); changing or losing it
        later invalidates review and never falls back to another pane.</li>
    <li>If your hub requires auth, choose <strong>Approve pairing</strong>,
        then open the approval link in your system browser and approve
        there. The link opens in a new window (app wrappers may route it
        to the system browser); if that window does not share your hub
        sign-in, use <strong>Copy URL</strong> instead and paste the URL
        into your system browser, typing the displayed code. Never
        approve a code you did not start here.</li>
    <li>Choose <strong>Go live</strong>, then <strong>Send synthetic text</strong>.
        The status summary refreshes on its own while pairing finishes;
        action results and errors appear separately below it and are not
        overwritten by polling. Source stays locked from pairing until
        the session is stopped.</li>
    <li>Use the <strong>Watch stream</strong> link in the status summary
        to watch as a viewer. Choose <strong>Panic</strong> to discard
        unpublished text, or <strong>Stop</strong> to end cleanly. After
        Stop or confirmed Panic, review a source explicitly again before
        the next Go live.</li>
  </ol>
  <p>
    <label for="sourceId">Main source ID</label>
    <input id="sourceId" type="text" autocomplete="off" list="sourceSuggestions">
    <datalist id="sourceSuggestions">
      <option value="main"></option>
      <option value="alt"></option>
      <option value="third"></option>
    </datalist>
    <button type="button" id="review">Review source</button>
  </p>
  <p>
    <button type="button" id="pair">Approve pairing</button>
    <button type="button" id="start">Go live</button>
    <button type="button" id="synthetic">Send synthetic text</button>
    <button type="button" id="panic">Panic</button>
    <button type="button" id="stop">Stop</button>
  </p>
  <p>
    <label><input type="checkbox" id="sensitive"> Drop writes while I enter
    secrets (sensitive: local pause, stream stays live)</label>
  </p>
  <p id="pairing" hidden>
    <a id="pairingLink" href="#" target="_blank" rel="noopener noreferrer">Open approval page</a>
    <span>Code: <code id="pairingCode"></code></span>
    <button type="button" id="copyUrl">Copy URL</button>
  </p>
  <p id="watch" hidden>
    <a id="watchLink" href="#" target="_blank" rel="noopener noreferrer">Watch stream</a>
  </p>
  <p id="status" role="status">Not started</p>
  <p id="feedback" role="status"></p>
  <script type="module">
    const controlCapability = __CONTROL_CAPABILITY__;
    const initialSourceId = __INITIAL_SOURCE__;
    const sourceInput = document.querySelector('#sourceId');
    sourceInput.value = initialSourceId ?? '';
    const statusEl = document.querySelector('#status');
    const feedbackEl = document.querySelector('#feedback');
    const sensitiveEl = document.querySelector('#sensitive');
    const pairingEl = document.querySelector('#pairing');
    const pairingLinkEl = document.querySelector('#pairingLink');
    const pairingCodeEl = document.querySelector('#pairingCode');
    const watchEl = document.querySelector('#watch');
    const watchLinkEl = document.querySelector('#watchLink');
    let pairingUrl = '';
    let sensitivePending = false;
    let lastSummary = '';
    function feedback(text) { feedbackEl.textContent = text; }
    function showPairing(info) {
      if (!info || !(info.verificationUriComplete || info.verificationUri)) return;
      pairingUrl = info.verificationUriComplete || info.verificationUri;
      pairingLinkEl.href = pairingUrl;
      pairingLinkEl.textContent = pairingUrl; // textContent only: hub text is never HTML.
      pairingCodeEl.textContent = info.userCode ?? '';
      pairingEl.hidden = false;
    }
    function hidePairing() { pairingEl.hidden = true; pairingUrl = ''; }
    async function copyUrl() {
      try {
        await navigator.clipboard.writeText(pairingUrl);
        feedback('Copied approval URL. Paste it into your system browser and enter the displayed code.');
      } catch {
        feedback('Copy failed; open the approval link above or copy its URL manually.');
      }
    }
    function summarize(s) {
      const parts = ['State: ' + (s.state ?? 'unknown')];
      if (s.source) {
        parts.push('Source: ' + (s.source.boundSourceId ?? '(none reviewed)'));
        if (s.source.reviewed) parts.push('reviewed');
        if (s.source.locked) parts.push('locked');
        if (s.source.sourceLost) parts.push('source lost — review again before Go live');
      }
      if (s.pairingState && s.pairingState !== 'idle') parts.push('Pairing: ' + s.pairingState);
      if (s.panic && s.panic !== 'none') parts.push('Panic: ' + s.panic);
      if (s.droppedWrites) parts.push('dropped writes: ' + s.droppedWrites);
      if (s.effectiveDelaySec !== null && s.effectiveDelaySec !== undefined) parts.push('Effective delay: ' + s.effectiveDelaySec + 's');
      if (s.sensitive) parts.push('writes dropped (sensitive)');
      if (s.lastError) parts.push('Error: ' + s.lastError);
      return parts.join(' · ');
    }
    async function refresh() {
      try {
        const s = await (await fetch('/status')).json();
        const summary = summarize(s);
        if (summary !== lastSummary) { lastSummary = summary; statusEl.textContent = summary; }
        if (s.pairingState === 'pending') showPairing(s.pairing);
        else hidePairing();
        if (s.watchUrl) {
          watchLinkEl.href = s.watchUrl;
          watchLinkEl.textContent = s.watchUrl;
          watchEl.hidden = false;
        } else watchEl.hidden = true;
        // Keep the Drop writes checkbox honest across recasts: a fresh
        // caster starts unsuppressed, so mirror the caster's real state
        // unless the operator's own toggle request is still in flight.
        if (!sensitivePending) sensitiveEl.checked = s.sensitive === true;
      } catch {}
    }
    async function act(path, init) {
      const response = await fetch(path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-MUDcast-Capability': controlCapability },
        body: JSON.stringify(init ?? {}),
      });
      const body = await response.json().catch(() => ({}));
      if (path === '/pair' && response.ok) showPairing(body);
      if (!response.ok) {
        feedback(path + ' refused (HTTP ' + response.status + '): ' + (body.error ?? 'request failed'));
      } else if (path === '/pair') {
        feedback('Approve the displayed code in your system browser, then choose Go live.');
      } else if (path === '/review') {
        feedback('Source reviewed. Choose Go live (and Approve pairing first if your hub requires auth).');
      } else if (path === '/start' && body.pending) {
        feedback('Go live is waiting for pairing approval; the status summary will show live once it lands.');
      } else if (path === '/start') {
        feedback('Go live accepted; state is ' + (body.state ?? 'live') + '.');
      } else if (path === '/synthetic') {
        feedback('Synthetic line queued for the bound source.');
      } else if (path === '/panic') {
        feedback(body.confirmed
          ? 'Panic confirmed: unpublished text discarded. Review a source again before the next Go live.'
          : 'Panic UNCONFIRMED: unpublished text may not be purged — press Panic again to retry.');
      } else if (path === '/stop') {
        feedback(body.confirmed
          ? 'Stream stopped (confirmed). Review a source explicitly again before the next Go live.'
          : 'Stop UNCONFIRMED: the exit was not acknowledged — press Stop again (or Panic) to finish.');
      } else if (path === '/sensitive') {
        feedback(init?.on === true
          ? 'Writes dropped locally (sensitive); the stream stays live.'
          : 'Sensitive suppression off; writes flow again when live.');
      } else if (path === '/flush') {
        feedback('Queue flushed.');
      } else {
        feedback(path + ' succeeded.');
      }
      await refresh();
      return body;
    }
    document.querySelector('#review').addEventListener('click', () => {
      act('/review', { sourceId: sourceInput.value }).catch((e) => { feedback(e.message); });
    });
    for (const id of ['pair', 'start', 'synthetic', 'panic', 'stop']) {
      document.querySelector('#' + id).addEventListener('click', () => { act('/' + id).catch((e) => { feedback(e.message); }); });
    }
    sensitiveEl.addEventListener('change', (e) => {
      sensitivePending = true;
      act('/sensitive', { on: e.target.checked })
        .catch((err) => { feedback(err.message); })
        .finally(async () => { sensitivePending = false; await refresh(); });
    });
    document.querySelector('#copyUrl').addEventListener('click', copyUrl);
    await refresh();
    setInterval(refresh, 1000);
  </script>
</body>
</html>
`;

// Resolve symlinks on both sides so launching through a linked path
// (node <symlink-to-bridge.mjs>) still starts the CLI instead of
// silently exiting: import.meta.url is the real path, argv[1] is not.
function isMainModule() {
  if (!process.argv[1]) return false;
  try {
    return realpathSync(fileURLToPath(import.meta.url)) === realpathSync(process.argv[1]);
  } catch {
    return fileURLToPath(import.meta.url) === process.argv[1];
  }
}

if (isMainModule()) {
  const rawPort = process.env.MUDCAST_BRIDGE_PORT ?? '8899';
  const port = Number(rawPort);
  if (String(rawPort).trim() === '' || !Number.isInteger(port) || port < 0 || port > 65535) {
    throw new TypeError('MUDCAST_BRIDGE_PORT must be a port number (0..65535)');
  }
  const rawDelay = process.env.MUDCAST_DELAY_SEC ?? '5';
  const delaySec = Number(rawDelay);
  if (String(rawDelay).trim() === '' || !Number.isInteger(delaySec) || delaySec < 0 || delaySec > 86400) {
    throw new TypeError('MUDCAST_DELAY_SEC must be an integer between 0 and 86400');
  }
  const bridge = createBridge({
    hubUrl: process.env.MUDCAST_HUB_URL ?? 'http://127.0.0.1:8787',
    delaySec,
    sourceId: process.env.MUDCAST_SOURCE_ID ?? 'main',
  });
  await new Promise((resolve) => bridge.server.listen(port, '127.0.0.1', resolve));
  console.log(`Bridge page: http://127.0.0.1:${bridge.server.address().port}/`);
  console.log(`Hub: ${bridge.hubUrl}`);
  console.log(`Source candidate: ${bridge.sourceState().boundSourceId} — choose Review source on the page before pairing or Go live`);
  console.log('Use Approve pairing only if your hub requires auth. After Go live, the status watchUrl is the viewer address.');
  const shutdown = async () => {
    await bridge.stop().catch(() => {});
    bridge.server.close(() => process.exit(0));
    bridge.server.closeIdleConnections?.(); // do not linger on the page's keep-alive poll sockets
  };
  process.on('SIGINT', shutdown);
  process.on('SIGTERM', shutdown);
}
