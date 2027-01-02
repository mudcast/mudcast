---
title: Build a Web Bridge (JavaScript)
description: A short server-side JavaScript bridge from your own browser page to a MUDcast hub, using @mudcast/client from a local checkout, with a tested synthetic example.
---

This guide is for third-party developers whose game or client already runs in a browser, and who want a small server-side bridge to relay text they choose to share to a MUDcast hub. You do not need permission from the protocol owners to build one, and nothing here is tied to a particular game, hub, or client.

You will run a synthetic first broadcast against a hub on your own machine. No real game text, accounts, or public hub are involved.

## The picture

```text
Your browser page          Your bridge server             MUDcast hub            Viewer browser
(source + buttons)         (Node.js, this guide)          (delay + publish)      (watch page)

   Review source ──────────►  review(sourceId)            binds reviewed main
   Approve pairing ─────────►  pair() + person approves  ──►  device grant (main locked)
   Go live  ───────────────►  start({ consent: true })  ──►  ingest (same main)
   tagged main text ─────────►  output(text, sourceId) ──►  delay ring  ──►  published text
   Panic  ───────────────────►  panic()                 ──►  purge unpublished
   Stop  ────────────────────►  stop()                  ──►  end stream
```

Read the arrows in order:

1. **Your browser page talks only to your bridge.** The example page has a Main source ID field, **Review source**, and five action buttons — Approve pairing, Go live, Send synthetic text, Panic, Stop — plus a “Drop writes” (sensitive) checkbox, and posts JSON to the bridge on the same origin. It never talks to the hub and never sees an ingest token. A one-line status summary polls the bridge once a second, so pairing approval and the hub’s `effectiveDelaySec` appear without another click, while action results and errors go to a separate feedback line that polling never overwrites.
2. **Review binds one main before pairing or streaming.** `review(sourceId)` (or `POST /review`) requires an explicit, valid `sourceId`; it never falls back to a default or to the focused pane. The reviewed source stays bound through pairing and streaming. Only output explicitly tagged with that same `sourceId` is forwarded, and losing or changing the source invalidates review consent rather than failing over to another feed.
3. **Your bridge server talks to the hub** with `@mudcast/client` (`MUDcastBroadcaster` from `packages/client/`). The pairing token, if your hub uses one, stays in the bridge process's memory and is never returned to the browser.
4. **The hub holds every line for a delay**, then publishes it. The status field `effectiveDelaySec` tells you the delay the hub actually applied. It can be longer than the delay you requested, never shorter than the hub's floor.
5. **Viewers watch on the hub.** The bridge page shows a clickable **Watch stream** link (`watchUrl`) after Go live. Open it in a second tab or window to watch as a viewer.

Why a server-side bridge at all? In a browser, `MUDcastBroadcaster` requires the page and the hub to share an origin, and pairing tokens should not ship to a page every visitor can read. A bridge keeps credentials on your server, lets your page live on any origin you control, and gives you one place to decide what text is forwarded. The [Custom Client guide](/docs/guides/custom-client/) covers the same-origin browser route instead.

## What you need first

- A MUDcast checkout (for the hub and the client SDK) and Node.js 20.3 or newer. The SDK package declares `engines.node >=20.3`.
- Go 1.26.9 to build the hub from the checkout, as in the [Self-Hosting guide](/docs/guides/self-hosting/). Running the bridge example needs nothing else: its only import is the zero-dependency SDK from the checkout.
- Consent discipline, same as every MUDcast producer: publish only text you have permission to share. This example sends synthetic lines only, declares `privacy_mode: "none"`, and does no filtering for you. Never forward keystrokes, login or password prompts, private tells, or other party members’ feeds — see [Go Live](/docs/guides/go-live/) for a full preview checklist before any real broadcast, and “One main character” below for multi-character clients.

## 1. Start a loopback hub

Terminal 1, from the checkout root. No auth yet, so your first run needs no pairing step:

```bash
go run ./cmd/mudcast-server -addr 127.0.0.1:8787
```

The hub writes its data directory (`data/` by default, git-ignored) in the current directory. Leave `-require-auth` off for this first pass; section 5 covers approval.

## 2. Get the SDK from the local checkout

There is no published registry package yet: `@mudcast/client` is `private: true` in `packages/client/package.json` and is distributed as a local checkout folder or a hub tarball. Do not run `npm install @mudcast/client` expecting a registry download.

**Route A — run it in the checkout (nothing to install).** The example imports the SDK by relative path, `../../packages/client/index.js`. Run it in place:

```bash
node examples/web-bridge/bridge.mjs
```

**Route B — copy the example into your own project.** Install the checkout folder locally (offline, adds no dependencies — the SDK has none), then change the one import line to `@mudcast/client`:

```bash
mkdir my-bridge && cd my-bridge
npm init -y
npm install --offline --no-audit --no-fund /path/to/mudcast/packages/client
```

Save the example below as `bridge.mjs` in that folder and replace its import line:

```js
import { MUDcastBroadcaster } from '@mudcast/client';
```

If you obtained the hub tarball instead of a checkout folder, the same offline install works from the folder containing it: `npm install --offline --no-audit --no-fund ./mudcast-client-0.2.0.tgz`. Both local routes were verified against this checkout on Node 22: the folder install completes offline and `import { MUDcastBroadcaster } from '@mudcast/client'` resolves.

## 3. The copyable example

Save this as `bridge.mjs`. It is embedded verbatim from `examples/web-bridge/bridge.mjs` in the checkout, and a docs test fails if the two drift. The example file itself carries the full test commands in its companion test files (section 7).

```js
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
```

## 4. Run the bridge and send the first synthetic broadcast

Terminal 2 — Route A, from the checkout root:

```bash
node examples/web-bridge/bridge.mjs
```

Route B instead runs the copy you saved in your project folder (section 2) from that folder, with its import changed to `@mudcast/client`:

```bash
node bridge.mjs
```

It prints `Bridge page: http://127.0.0.1:8899/`. Optional environment variables: `MUDCAST_HUB_URL` (default `http://127.0.0.1:8787`), `MUDCAST_BRIDGE_PORT` (default `8899`; `0` picks an ephemeral port and the printed line shows the actual port), `MUDCAST_DELAY_SEC` (default `5`, a synthetic-demo value — see the delay warning in section 8; a non-integer or out-of-range value fails fast naming the variable), and `MUDCAST_SOURCE_ID` (default `main`, the source candidate pre-filled in the page). Even with `MUDCAST_SOURCE_ID` or `createBridge({ sourceId })`, the candidate is **not reviewed yet**: library callers have no silent `'main'` default unless they pass one explicitly or review it explicitly.

Open `http://127.0.0.1:8899/` in your browser. The controls are ordinary keyboard-operable inputs and buttons, and the status line is a polite live region that refreshes itself. Then:

1. Enter `main` (or another chosen feed ID — the main does **not** have to be the party leader) in **Main source ID** and choose **Review source**. The response/status shows `source.reviewed: true` and `reviewedSourceId` for that exact feed. Review performs no hub request and does **not** go live on its own — only **Go live** starts streaming.
2. Choose **Go live**. The status summary settles on the live state and `effectiveDelaySec`, a clickable **Watch stream** link (`watchUrl`) appears, and any refusal is shown in the separate feedback line. If pairing is still pending, Go live answers `202` immediately and the polled status reaches live once approval lands — unless a refusal (such as a mismatched `sourceId`) applies, which is returned immediately as `400`/`409`, never disguised as `202`. Go live is the operator's explicit action, never something to trigger on page load.
3. Choose **Send synthetic text** once or twice. The page calls the synthetic helper, which explicitly passes the bound source tag to `output(line, boundSourceId)`. Each accepted press queues a line for the SDK's batcher (250 ms / 64 frames); the bridge never flushes per line.
4. Open the **Watch stream** link in a second tab and watch as a viewer. Lines appear only after the effective delay passes — the example requests 5 seconds, and a hub floor can make the wait longer. Trust `effectiveDelaySec` in the status summary over the requested value.
5. After a confirmed **Stop** (or confirmed **Panic**), review the source explicitly again before the next **Go live**: ending a session invalidates its Go-live consent and recasts with a fresh single-use caster and stream ID. Re-pair first if your hub requires auth; no process restart is needed.

Choosing **Send synthetic text** before Go live sends nothing: the bridge answers `409` with `queued: false`, because `writeOutput` returns `false` until the caster is live. Custom `POST /output` without `sourceId` is refused earlier with `400` — untagged text is never assumed to come from the main feed.

### Calling the HTTP control API from local code

Browser use of the served page needs no setup: it already sends the right headers. If a trusted local script drives the HTTP control API instead of the page, every `POST` must include all four of:

- a strict loopback `Host` on this bridge port (`127.0.0.1:<port>` or `localhost:<port>`; Node `fetch` sets this from the URL);
- an exact same-origin `Origin` matching that `Host` (`Origin: http://127.0.0.1:<port>` when `Host` is `127.0.0.1:<port>`); missing Origin, `Origin: null`, cross-site origins and other-port origins are refused with `403`;
- `Content-Type: application/json` with a JSON object body (or `{}` for empty actions); `text/plain` and other non-JSON media types get `415`, and no CORS preflight (`OPTIONS`) or `Access-Control-Allow-Origin` header is ever granted;
- `X-MUDcast-Capability: <capability>`: the random per-process session capability. A trusted in-process caller reads `bridge.controlCapability` and sends it with the requests above. The served page receives it JSON-encoded as a JS string literal in its own HTML (with `<` escaped as `\u003c` so it can never break out of the script) and keeps it in memory; it is never returned by `/status`, never written to logs, and is not the hub ingest token.

A trusted in-process integrator does not need HTTP at all and can call `bridge.review`, `bridge.pair`, `bridge.start`, `bridge.output(text, sourceId)` and `bridge.stop` directly. The bridge deliberately exposes **no raw caster getter**, so in-process callers cannot bypass the feed-tag, review or source-loss checks with an untagged `writeOutput`, an unconsented `start()`, or raw `writeGMCP`. Tests stay fully injectable through `createBridge({ fetch, sleep, flushMs })`, and integrators needing SDK features this bridge does not wrap (such as GMCP) should write their own deployment wrapper over `MUDcastBroadcaster` (section 8) that enforces the same one-main tag check.

## 5. Approval, when your hub requires auth

Restart the hub with `-require-auth`, review the chosen main, and pair once. Pairing is an approval by a person, not a step your bridge may perform for them:

1. Review the chosen source first (**Review source**, `POST /review { "sourceId": "main" }`, or `bridge.review('main')`). Pairing before review is refused (`409`) without contacting the hub. Then on the bridge page choose **Approve pairing**. The page shows the hub approval link (`verificationUriComplete`, falling back to `verificationUri`) as a clickable link alongside the short code, displayed separately. Nothing has gone live and no text has been sent. The link opens in a new window — app wrappers that route external links to the system browser (for example an Electron client using `shell.openExternal`) need no change — but if the opened window does not share your hub sign-in, use **Copy URL** (the raw URL only, ready to paste into an address bar) in your system browser and type the displayed code. In your own app wrapper, likewise open the URL with the system browser rather than an embedded view.
2. A person approves the code at the hub in that browser.
3. Choose **Go live** — before or after approving. The bridge polls in the background (`pairing.complete()` in the SDK); while approval is outstanding the click answers `202` with `pairingState: "pending"` and the page’s status polling shows live once the grant lands. Passing a `sourceId` on `/pair` or `/start` is only an equality assertion against the reviewed main: a mismatch returns `409` (even while pairing is pending) and never reselects the feed. The granted stream id replaces the local one, so read `streamId` and `watchUrl` from status after Go live, not before.

The source is **locked from pairing until the session ends**, including the window after a device grant completes but before `start()` runs: `changeSource` / `POST /source` cannot discard a completed pairing and replace it with an unpaired caster under stale `"complete"` status. `pair()` only returns a cached completed code while the underlying caster is actually `paired`, and concurrent `pair()` calls during the initial device-code request coalesce into one hub request. A code that **expires or fails** holds no grant, so it releases the lock instead: `source.locked` returns to `false` and the operator may re-pair the same source, review a different one, or `changeSource` with fresh consent — no idle-session **Stop** press is needed first.

If a code expires or approval is rejected, the status shows `pairingState: "expired"` (or `"failed"`) and the source is unlocked (see above): choose **Approve pairing** again for a fresh code — the bridge never reuses a dead code as if it were still valid — then Go live. Switching main at this point is an explicit **Review source** (or consented source change), never a silent reselect.

The token itself never leaves the bridge process: the SDK pairing object is `{ userCode, verificationUri, verificationUriComplete, expiresInSec, complete() }`, the bridge’s `/pair` route returns only the first four fields, and `status()` reports only `paired: true`. `/status` carries `pairing` (code and URLs) only while `pairingState` is `"pending"`; once pairing completes, expires, or fails, the status returns it as `null` so a dead code is never advertised as actionable. Stop, panic, or loss of the bound source before finishing aborts the background poll. A device-code response or token-poll result that arrives *after* Stop, source change, or source loss is treated as stale: its callback cannot set `pairingState: "complete"`, attach a late token, or start the stream.

The example's hub test shows the same exchange against a real loopback hub. There the test harness approves its *own* synthetic code with a direct hub call, because a test has no person at a browser — that shortcut is for synthetic tests only and must never be copied for a real user.

## 6. Text, review, panic, and stop

**Your own text, always feed-tagged.** The bridge's `POST /output` route requires both `{ "text": "...", "sourceId": "<pane feed id>" }` and calls `writeOutput` only when that tag equals the reviewed, bound `sourceId`. Library callers likewise call `bridge.output(text, fromSource)` with `fromSource` supplied: `bridge.output(text)` with no tag rejects with a `TypeError` (HTTP `400`), and untagged text is never attributed to main by default. A tag for another feed is refused (`queued: false`, `reason: "not-bound-source"`, HTTP `409`). Tagged lines are sent in batches by the SDK (250 ms / 64 frames), never flushed per line, so a burst of combat lines travels as a few batches instead of serializing behind one HTTP request each. `POST /flush` drains on demand (tests, shutdown). Point `/output` at text *you* chose and have permission to share — the example performs no filtering and declares `privacy_mode: "none"` by default. If your source is a Telnet session or a client you do not control, use the filter guidance in the [integration skill](https://github.com/mudcast/mudcast/blob/main/skills/mudcast-integration/SKILL.md) first, and pass `createBridge({ privacyMode: 'heuristic' })` only for a filter you actually run before `output()`; the option defaults to `'none'` and `'structural'` is refused. The SDK refuses `privacy_mode: "structural"` outright; only a native server adapter may claim it.

**GMCP.** The HTTP batch SDK *does* support GMCP: `MUDcastBroadcaster.writeGMCP('Char.Vitals', { hp: 64 })` queues a `g` frame, for public packages only, and an oversized payload throws instead of truncating. This example never sends GMCP and exposes neither a raw caster nor a GMCP route (its synthetic lines are `o` frames sent through `bridge.output`); there is no contradiction with `packages/client/README.md` — the earlier “no GMCP” wording for this page was wrong. A deployment wrapper that needs GMCP must apply the same bound-main tag check and upstream filtering before calling the SDK's `writeGMCP`.

**Panic.** Choose **Panic** to discard unpublished text. The SDK stops capture and discards its local queue *before* network I/O, then asks the hub to purge the delay ring. Only `{ "confirmed": true }` means purged: if you see `confirmed: false` with panic state `unconfirmed`, capture stays off, published text cannot be recalled, and pressing Panic again retries the identical batch. While panic is unconfirmed the source stays locked and Go live is refused with `409`. The page summary shows `Panic: unconfirmed` (later `Panic: confirmed`) and the feedback line states confirmed vs UNCONFIRMED on every press, so a stale earlier message never stands in for the outcome. Once panic confirms, `source.locked` is `false` again. A stream with an effective delay of `0` has nothing left to purge.

**Stop.** Choose **Stop** to end cleanly. Stop sends what is already queued, then ends the stream; text already sent to the hub still publishes after its delay. Stop does **not** purge and does **not** revoke a pairing token (`forget()` drops the in-memory token locally after confirmed stop or confirmed panic; revocation is a separate hub operation in the Go SDK). If stop reports `confirmed: false` (`state: "error"`), capture stays off and source rebinding and new starts are refused with `409` telling you to retry **Stop** or **Panic**: press Stop again — it resends the unconfirmed batch unchanged (byte for byte, the exit batch included, with no second exit frame minted) and finishes once the hub acknowledges — or Panic to purge instead. Do not try to clear the lock by starting a new broadcast. After a **confirmed** stop the lock releases (`source.locked: false`, no longer shown as locked) and the next step is a fresh explicit review before Go live.

**Safe start retries vs unconfirmed exits.** If the caster's *initial* `start()` fails before the stream ever went live (for example a temporary hub `500` on the first batch, after the SDK's own retries), no feed output was ever accepted into that caster: the next `start()` / `POST /start` — or an explicit `review(...)` of the same or a new source, as on the page's **Review source** button — drops that single-use caster, mints a fresh one for the reviewed main, and retries cleanly without abandoning an established broadcast. A prior hub token is deliberately not copied to the fresh caster, so if your hub requires auth, pair again before retrying. Once a stream *has* gone live or a `stop()` was attempted, `state: "error"` is never auto-recast by `start()` — that would abandon an uncertain queue or exit — and instead surfaces the `409` recovery instruction above.

**Sensitive suppression is not masking.** Tick **Drop writes** (or `POST /sensitive` with `{ "on": true }`) while a password prompt is on screen: the bridge's `setSensitive(true)` (the SDK's local `setSensitive(true)`) drops writes *locally* — nothing is queued — while the stream stays live, and writes flow again when you untick it. The page mirrors the caster’s real sensitive state on every poll, so the checkbox unticks itself when a recast starts a fresh, unsuppressed session — it never implies protection that is not on. That is a silent local pause, not a protocol mask: it creates no mask frame and changes nothing hub-side. Protocol-level masks (and mid-stream delay changes) require the Go WebSocket SDK; the HTTP batch SDK deliberately has neither, which is what `packages/client/README.md` means by “mask … not included”. The bridge calls `forget()` on a finished, forgettable caster before recasting, so no token survives into the next session.

After a confirmed panic, or a confirmed stop, that session’s caster is finished (it is single-use) — but the bridge process is not: review a source explicitly again and choose **Go live** for a fresh caster and stream ID (pair again first if your hub requires auth).

**One main character, bound through review, pairing and streaming.** Multi-character clients publish **one stream for the explicitly selected main character** — never one stream per party member, and the main need not be the party leader. The contract has four separate steps that do not blur into each other:

1. **Select and review explicitly:** `bridge.review(sourceId)` or `POST /review { "sourceId": "main" }` with a non-empty string (1–128 characters, no control characters, not whitespace-only). `review()` with no argument fails even if `options.sourceId` or `MUDCAST_SOURCE_ID` supplied a candidate, and review never contacts the hub or goes live by itself. Reviewing a different source while unlocked before pairing rebinds the idle caster so `hello.meta.character` matches the reviewed source; after a failed *initial* start it likewise recasts the dead pre-live caster for the explicitly reviewed source (see Safe start retries above).
2. **Change only with fresh consent and outside lock:** `bridge.changeSource(id, { consent: true })` or `POST /source { "sourceId": id, "consent": true }` works before pairing locks the session, after pairing expires/fails (no grant exists), or after a confirmed Stop/Panic (plus a failed initial pre-live start error), and always clears `reviewedSourceId` so the new source must be reviewed before `pair()` or `start()`. Consent must be boolean `true` (`"true"` is refused). A pending or completed pairing, live broadcast, unconfirmed stop/panic, or post-start error stays locked (`409`).
3. **Pair and start without reselecting:** `/pair` and `/start` (and `bridge.pair(requested)` / `bridge.start(requested)`) use the reviewed `boundSourceId`. If you pass `sourceId` on those routes it is checked only as an equality assertion; it never chooses a source. Pane focus (`notePaneFocus`) and party leadership (`noteLeaderChange`) are observations only and never switch the source. `hello.meta.character` follows the bound source; a fixed `options.character` label (single-source bridges only) is dropped whenever the bound source changes, so a new main is never labelled with the previous character.
4. **Tag output and handle loss without failover:** only `output(text, sourceId)` matching the bound source can queue, and ordinary party activity visible *on the main feed* flows because matching is by feed identity, not by filtering names. If the bound source is lost, call `await bridge.sourceLost(boundId)` in-process or `POST /source-lost { "sourceId": boundId }` (an explicit tag is required in both: a missing/invalid tag throws `TypeError` / returns `400` and never silently kills the bound stream): forwarding stops immediately (`reason: "source-lost"`), `reviewedSourceId` and review consent are invalidated synchronously, any pending pairing poll or starting attempt is cancelled, and there is **no automatic fallback** to a second or third pane. Loss also ends the session itself: a live, starting, or idle (including paired-but-never-started) session is stopped — any pairing poll is aborted, only output queued *before* the loss drains, and the exit frame goes out — so no idle stream is left listed as live on a feed that is gone, and a transient reconnect cannot silently resume the old stream. The awaited result (and the HTTP response, which waits for the same completion) carries `{ confirmed, status }`: `confirmed: true` means that stop finished and `source.locked` released, a non-bound loss is a no-op, and `confirmed: false` on a post-live error or unconfirmed panic leaves completion to the retry **Stop**/**Panic** path above rather than polling blindly. (A failed *initial* start that never went live is simply recast; a post-live error or unconfirmed panic is left to the retry **Stop**/**Panic** recovery above.) Once that stop completes, re-selecting the same feed — or changing to another — needs fresh consent (`changeSource(..., { consent: true })` when changing) and an explicit `review(...)`, and you should only review once the feed is actually back: review is the fresh consent, not proof of connection. Losing a *non-bound* feed changes nothing.

This is a bridge-local policy for your client, not an MCSP restriction: the protocol imposes no such rule on other games or clients, and single-character bridges work the same way with their one feed as main.

SDK facts used above, each verified against `packages/client/index.js` and its tests in this checkout: `pair`/`start` require `{ consent: true }`; `writeOutput` returns `false` before live; `status()` fields are `state`, `panic`, `streamId`, `watchUrl` (present only after the hub's first ack), `paired`, `sensitive`, `effectiveDelaySec` (the hub's value, `null` until acked), and `lastError`; `delaySec` defaults to `30` in the SDK, so the example's `5` is an explicit override; `stop()` and `panic()` both resolve `{ confirmed }`. The bridge adds its own `session`, `source` (`boundSourceId`, `sourceLost`, `locked`, `reviewed`), `reviewedSourceId`, `pairingState`, and `pairing` fields around caster status in `GET /status` — those are bridge-control fields, not MCSP wire fields.

## 7. Check the example yourself

From the checkout root, with no network needed for the offline tests:

```bash
node --check examples/web-bridge/bridge.mjs
node --test examples/web-bridge/*.test.mjs docs/docs.test.mjs apps/docs/regressions.test.mjs
```

The offline tests use a fake hub fetch (loopback refusal, strict Host/Origin/JSON/capability checks and cross-site CSRF chains, explicit review before pair/start, mandatory tagged output, batching without per-line flush, recast and fresh review after confirmed stop, sensitive suppression, three-member main-source lock independent of focus/leader, consent invalidation, auto-stop and fresh-consent reconnect with no fallback on source loss (live, idle, and paired-idle), pairing code/URLs exposed only while pending, completed-pairing source lock, fixed-character-label drop on rebind and explicit `privacyMode`, failed initial start retry vs unconfirmed stop recovery, pending-pairing mismatch refusal, pairing coalescing/expiry/no-hang start, confirmed stop/panic source unlock vs locked unconfirmed exits, pairing expiry/failure unlock without an idle Stop (completed-pairing lock preserved), review recovery after a failed initial start, awaitable source-loss completion with an explicit tag required in-process, no-arg source-loss refusal, consented-only source change, cancellation and stale device-code/token completions (after Stop, Panic-path loss, and source loss), unconfirmed and confirmed panic retry, no token leakage, the page’s pairing/watch links, panic state in the summary with confirmed/unconfirmed and per-action success feedback, separate Copy URL and sensitive-checkbox sync, JSON-safe custom `controlCapability` interpolation (quotes, angle brackets/`</script>`, `$` replacement patterns) and no raw caster getter bypass, and the documented CLI command end to end — including through a symlink, on an ephemeral port, and with a bad `MUDCAST_DELAY_SEC` named in the error). The real-hub test needs Go; it builds `cmd/mudcast-server`, runs it on loopback in a temporary data directory, and drives the bridge endpoints through review, approval, a viewer-visible synthetic line, panic purge, and stop:

```bash
node --test examples/web-bridge/bridge.test.mjs
node --test examples/web-bridge/bridge.hub.test.mjs
node --test docs/docs.test.mjs   # includes the check that this page embeds bridge.mjs verbatim
```

## 8. Limitations of this example

- **Loopback-only single-operator demo — the production boundary is yours.** The example refuses any non-loopback or non-`http:` hub, binds its page and control routes to `127.0.0.1`, and defends its loopback HTTP control API against cross-site simple requests, DNS rebinding and blind CSRF with strict loopback `Host`, exact same-origin `Origin`, `application/json` bodies and a random per-process `X-MUDcast-Capability` header (with no CORS grants). It still has no named-operator authentication or TLS, and is not designed to be mounted on a non-loopback interface: one bridge process serves one operator and one bound main source, in memory only. Before exposing a real bridge beyond your machine, put it behind your own operator auth and TLS, keep tokens server-side, add filtering/persistence, and run separate authenticated processes per simultaneous operator — none of that is in this quickstart. Do not relax this example into that production bridge: `createBridge()` as shipped refuses any non-loopback/`https:` hub (see the deployment path below for the SDK-direct route an `https:` hub needs). Non-loopback multi-client integration also should not mount the loopback-only HTTP check unchanged. The served page fetches its control API by relative path, so it must be loaded from the bridge’s own loopback origin; for a loopback hub, a backend or app wrapper on another origin should instead embed `createBridge()` in-process and call `bridge.review`/`pair`/`start`/`output` directly (never listen on `bridge.server`), rather than proxying the page or its capability-bearing POSTs. The in-process server object is inert until listened on, so embedding costs nothing.
- **One caster per broadcast session.** Each session’s `MUDcastBroadcaster` is single-use; after a confirmed stop/panic the next reviewed Go live recasts (fresh stream, re-pair if needed), while an unconfirmed stop/panic retries the same session and blocks start/rebind until confirmed. No reconnect/resume across process restarts and no persistence.
- **Hub must be an origin root.** Hubs mounted under a URL path are unsupported by the HTTP batch SDK, and redirects are refused; point `hubUrl` at the hub origin itself (this example at a loopback origin).
- **HTTP batch SDK limits.** No protocol masks or mid-stream delay changes (sensitive suppression is a local pause, not a mask — section 6), no markers or AI traces. GMCP *is* supported by the SDK (`writeGMCP`, public packages only) but unused by this example. See `packages/client/README.md` in the checkout. The Go SDK (`sdk/go`) covers WebSocket producers with masks and resume — see the [Native Server SDK guide](/docs/guides/native-server/).
- **Delay default is for the synthetic demo.** The example requests `delaySec: 5` so a first viewer line arrives quickly; the SDK default is `30`. Real play needs enough unpublished delay to reach Panic — choose yours deliberately and always trust the hub’s `effectiveDelaySec`.
- **No privacy filtering.** `privacy_mode: "none"` unless you explicitly pass `privacyMode: 'heuristic'` for a filter you run yourself before `output()` (`'structural'` is refused). Filtering, consent previews, and classification are your bridge's job before any text reaches `writeOutput`.
- **Synthetic approval in tests only.** The hub test approves its own pairing; the example itself never approves for a person.

### Real deployment path: Dark Pawns Unbound over HTTPS, filtering upstream

The example above stays loopback and synthetic-only, exactly as shipped. A real Unbound deployment should not expose or fork-relax it; it uses the SDK directly:

- **SDK over HTTPS, outside the browser.** Run `@mudcast/client` (`MUDcastBroadcaster` from `packages/client/`) in a non-browser process — Unbound's server side, or its Electron main process (verify the bundled Node is `>=20.3` before embedding there; otherwise run an external Node sidecar) — with `hubUrl` at the hub's `https:` origin. The SDK already requires HTTPS except on loopback, refuses credentials embedded in the URL and refuses redirects, and its same-origin restriction applies only to browser pages, so the renderer must never hold the pairing token: keep the token in the SDK process's memory, and open approval/watch links in the system browser (an Electron wrapper's existing `shell.openExternal` routing needs no change). Pairing approval is still a person's deliberate action in that browser, never something the deployment performs for them. In Unbound-facing UI, label this component “Broadcast bridge” so it does not collide with Unbound's own “The Bridge” client.
- **One chosen main only, enforced in Unbound code.** Replicate this guide's bridge policy in a thin deployment-owned wrapper over the SDK (the shipped `createBridge()` cannot be pointed at an `https:` hub unchanged): explicitly review/bind exactly one feed — the chosen main, whether or not it is the party leader or the focused pane — tag every line with that feed, drop every other pane's lines, treat focus/leader changes as observations only, and on loss of the bound feed invalidate review consent and stop with no fallback to another member. Changing the bound source needs a fresh deliberate consent action plus a fresh review; `pair`/`start` never reselect it. Behind any hosted control UI put real operator authentication and TLS, and run separate authenticated processes per simultaneous operator.
- **Filter upstream, before the SDK.** Filtering is the deployment's job and happens before `writeOutput`/`writeGMCP`, never after: drop password and login-prompt material and any secret-entry state (suppress locally with `setSensitive(true)` or drop those lines entirely), and drop tells, group/clan chat, and other party members' feeds, matching Unbound's own sharing norms for its main feed. Declare `privacyMode: 'heuristic'` only when that filter actually runs, otherwise declare `'none'` honestly — the client SDK refuses `'structural'`, which only a native server adapter may claim. The example's `privacy_mode: "none"` default makes no filtering claim for Unbound; the concrete Unbound filter needs its own review before any real play is streamed.

## Next steps

- Watch a stream from your own page instead: [Build a Custom Client](/docs/guides/custom-client/).
- Read the wire contract: [MCSP v0.2 Protocol & .mcast](/docs/reference/protocol/).
- Building a Telnet bridge or TUI? Follow the [Go bridge quickstart](https://github.com/mudcast/mudcast/blob/main/skills/mudcast-integration/references/bridge-quickstart.md) and the integration skill linked in section 6.
