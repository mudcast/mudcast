// @mudcast/client — MCSP v0.2 broadcaster over HTTP micro-batches.
// It never hooks sockets, terminals or input: only what you pass to writeOutput/writeGMCP is sent.

const MAX_DATA_BYTES = 32_000; // hub limit is 32 KiB of encoded JSON per frame
const MAX_BATCH_BYTES = 256 * 1024;
const MAX_BATCH_FRAMES = 64;
const MAX_QUEUE_BYTES = 1024 * 1024;
const MAX_ATTEMPTS = 4;

const encoder = new TextEncoder();
const byteLength = (value) => encoder.encode(value).length;
const uuid = () => globalThis.crypto.randomUUID();

const isLoopback = (host) =>
  host === 'localhost' || host === '[::1]' || /^127\.\d+\.\d+\.\d+$/.test(host);

function secureURL(raw) {
  if (typeof raw !== 'string' || !/^https?:\/\//i.test(raw)) throw new TypeError('URL must be absolute http(s)');
  const url = new URL(raw);
  if (url.username || url.password) throw new TypeError('URL must not contain credentials');
  if (url.protocol !== 'https:' && !isLoopback(url.hostname)) {
    throw new TypeError('HTTPS is required except on loopback');
  }
  return url;
}

// A kept exit batch is the single 'x' frame stop() mints (it may also
// carry hello when stop() ran before the first ack). Ordinary batches
// never consist of one lone exit frame.
function isExitBatch(batch) {
  try {
    const frames = JSON.parse(batch.body)?.frames;
    return Array.isArray(frames) && frames.length === 1 && frames[0]?.code === 'x';
  } catch {
    return false;
  }
}

function requireConsent(options) {
  if (options?.consent !== true) {
    throw new Error('explicit consent is required: pass { consent: true } from a deliberate user action');
  }
}

class HubError extends Error {
  constructor(message, { status = 0, code = '', retryable = false } = {}) {
    super(message);
    this.name = 'HubError';
    Object.assign(this, { status, code, retryable });
  }
}

export class MUDcastBroadcaster {
  #origin; #fetch; #sleep; #options; #meta; #token = ''; #pairing = false;
  #state = 'idle'; #panic = 'none'; #panicBody = ''; #panicPromise = null; #stopPromise = null;
  #seq = 0; #lastFrameAt = 0; #queue = []; #queuedBytes = 0; #inflight = null; #pump = null;
  #abort = new AbortController(); #pairAbort = new AbortController(); #timer = null; #lastSendAt = 0;
  #opened = false; #attempted = false; #sensitive = false; #dropped = 0; #delay = null; #error = '';

  constructor(options) {
    const url = secureURL(options?.hubUrl);
    if (url.pathname !== '/' || url.search || url.hash) throw new TypeError('hubUrl must be an origin without a path');
    const pageOrigin = globalThis.location?.origin;
    if (pageOrigin && pageOrigin !== url.origin) throw new TypeError('browser use must be same-origin with the hub');
    const privacyMode = options.privacyMode ?? 'none';
    if (privacyMode !== 'none' && privacyMode !== 'heuristic') {
      throw new TypeError("privacyMode must be 'none' or 'heuristic'; a client cannot claim 'structural'");
    }
    const delaySec = options.delaySec ?? 30;
    if (!Number.isInteger(delaySec) || delaySec < 0 || delaySec > 86400) throw new TypeError('delaySec must be 0..86400');
    this.#origin = url.origin;
    this.#fetch = options.fetch ?? ((...args) => globalThis.fetch(...args));
    this.#sleep = options.sleep ?? ((ms) => new Promise((resolve) => setTimeout(resolve, ms)));
    this.#options = {
      flushMs: options.flushMs ?? 250,
      heartbeatMs: options.heartbeatMs ?? 10_000,
      requestTimeoutMs: options.requestTimeoutMs ?? 10_000,
    };
    this.#meta = {
      stream_id: `s-${uuid()}`,
      session_id: uuid(),
      title: String(options.title ?? ''),
      mud: String(options.mud ?? ''),
      broadcaster: String(options.broadcaster ?? 'anonymous'),
      broadcaster_type: options.broadcasterType === 'ai' ? 'ai' : 'human',
      character: String(options.character ?? ''),
      capabilities: { verified_mud: false, privacy_mode: privacyMode, delay_enforced: false, profiles: ['basic'] },
      retention: { allow_clips: options.allowClips === true, allow_vod: options.allowVod === true },
      term: { cols: options.cols ?? 80, rows: options.rows ?? 28 },
      delay_sec: delaySec,
      started_at: new Date(0).toISOString(),
    };
  }

  status() {
    return {
      state: this.#state,
      panic: this.#panic,
      streamId: this.#meta.stream_id,
      watchUrl: this.#opened ? `${this.#origin}/?stream=${encodeURIComponent(this.#meta.stream_id)}` : null,
      paired: this.#token !== '',
      sensitive: this.#sensitive,
      queuedBytes: this.#queuedBytes,
      droppedWrites: this.#dropped,
      effectiveDelaySec: this.#delay,
      lastError: this.#error,
    };
  }

  /** RFC 8628 device pairing. The ingest token stays in memory and is never returned. */
  async pair(options) {
    requireConsent(options);
    if (this.#state !== 'idle' || this.#pairing || this.#token) throw new Error('pair() must be called once, before start()');
    this.#pairing = true;
    let grant;
    try {
      // Disclose what hello will request; explicit 0 is sent as 0, never omitted.
      // These are client-reported requests, not enforced delays: hub and game
      // minimums still apply, and status().effectiveDelaySec reports the hub ack.
      grant = await this.#request('/v1/device/code', {
        mud: this.#meta.mud,
        character: this.#meta.character,
        title: this.#meta.title,
        broadcaster_type: this.#meta.broadcaster_type,
        delay_sec: this.#meta.delay_sec,
        privacy_mode: this.#meta.capabilities.privacy_mode,
        allow_clips: this.#meta.retention.allow_clips,
        allow_vod: this.#meta.retention.allow_vod,
      }, this.#pairAbort.signal);
      if (!grant.device_code || !grant.user_code) throw new HubError('invalid device code response');
      secureURL(grant.verification_uri);
      if (grant.verification_uri_complete) secureURL(grant.verification_uri_complete);
    } catch (error) {
      this.#pairing = false;
      throw error;
    }
    let pending;
    return {
      userCode: grant.user_code,
      verificationUri: grant.verification_uri,
      verificationUriComplete: grant.verification_uri_complete,
      expiresInSec: grant.expires_in,
      complete: () => (pending ??= this.#poll(grant).finally(() => { this.#pairing = false; })),
    };
  }

  async #poll(grant) {
    let interval = Math.min(Math.max(Number(grant.interval) || 5, 1), 60);
    let remaining = Math.min(Number(grant.expires_in) || 300, 1800);
    const { signal } = this.#pairAbort;
    while (remaining > 0) {
      signal.throwIfAborted();
      await this.#sleep(interval * 1000);
      signal.throwIfAborted();
      remaining -= interval;
      try {
        const token = await this.#request('/v1/device/token', { device_code: grant.device_code }, signal);
        signal.throwIfAborted();
        if (!token.access_token || !token.stream_id) throw new HubError('invalid token response');
        this.#token = token.access_token;
        this.#meta.stream_id = token.stream_id;
        if (token.broadcaster) this.#meta.broadcaster = token.broadcaster;
        return;
      } catch (error) {
        if (error.code === 'slow_down') interval += 5;
        else if (error.code !== 'authorization_pending' && !(error.retryable && !signal.aborted)) throw error;
      }
    }
    throw new HubError('device code expired', { code: 'expired_token' });
  }

  /** Begin accepting writes. Resolves once the hub acknowledged the stream. */
  async start(options) {
    requireConsent(options);
    if (this.#state !== 'idle') throw new Error('a broadcaster is single use; create a new one');
    if (this.#pairing) throw new Error('pairing has not completed');
    this.#state = 'starting';
    this.#meta.started_at = new Date().toISOString();
    this.#lastFrameAt = Date.now();
    await this.#drain(true);
    if (this.#state !== 'starting') throw new Error(this.#error || 'start was interrupted');
    this.#state = 'live';
    this.#timer = setInterval(() => this.#tick(), this.#options.flushMs);
  }

  /** Drop writes while the MUD is asking for secrets (for example after IAC WILL ECHO). */
  setSensitive(on) {
    this.#sensitive = on === true;
  }

  /** Queue terminal output. Returns false if it was not queued. */
  writeOutput(text) {
    if (typeof text !== 'string') throw new TypeError('output must be a string');
    if (!this.#capturing() || text === '') return false;
    const chunks = [];
    let chunk = '';
    let size = 2;
    for (const char of text.toWellFormed?.() ?? text) {
      const cost = byteLength(JSON.stringify(char)) - 2;
      if (size + cost > MAX_DATA_BYTES) {
        chunks.push(chunk);
        chunk = '';
        size = 2;
      }
      chunk += char;
      size += cost;
    }
    chunks.push(chunk);
    return this.#enqueue('o', chunks);
  }

  /** Queue a GMCP update. You are responsible for sending only public packages. */
  writeGMCP(pkg, data) {
    if (typeof pkg !== 'string' || !pkg) throw new TypeError('GMCP package name is required');
    if (!this.#capturing()) return false;
    const encoded = JSON.stringify({ pkg, data });
    if (byteLength(encoded) > MAX_DATA_BYTES) throw new RangeError('GMCP payload is too large');
    // Snapshot now: later changes to the caller's object must not reach the wire.
    return this.#enqueue('g', [JSON.parse(encoded)]);
  }

  #capturing() {
    return this.#state === 'live' && !this.#sensitive;
  }

  #frame(code, data) {
    const now = Date.now();
    const frame = { seq: ++this.#seq, dt_ms: Math.min(Math.max(now - this.#lastFrameAt, 0), 86_400_000), code, data };
    this.#lastFrameAt = now;
    return frame;
  }

  // All or nothing, so a split write is never published with a hole.
  #enqueue(code, payloads) {
    const sizes = payloads.map((data) => byteLength(JSON.stringify(data)) + 80);
    const total = sizes.reduce((sum, size) => sum + size, 0);
    if (this.#queuedBytes + total > MAX_QUEUE_BYTES) {
      this.#dropped++;
      return false;
    }
    payloads.forEach((data, i) => this.#queue.push({ frame: this.#frame(code, data), size: sizes[i] }));
    this.#queuedBytes += total;
    return true;
  }

  /** Send everything queued. Rejects, keeping the batch for retry, if the hub cannot confirm it. */
  async flush() {
    if (this.#state !== 'live' && this.#state !== 'error') return;
    await this.#drain(false);
  }

  #tick() {
    if (this.#pump || this.#state !== 'live') return;
    const heartbeat = Date.now() - this.#lastSendAt >= this.#options.heartbeatMs;
    if (this.#queue.length || this.#inflight || heartbeat) this.#drain(heartbeat).catch(() => {});
  }

  #drain(allowEmpty) {
    const run = async () => {
      let empty = allowEmpty;
      while (this.#inflight || this.#queue.length || empty) {
        this.#inflight ??= this.#nextBatch();
        empty = false;
        await this.#deliver(this.#inflight);
        this.#inflight = null;
      }
    };
    // Serialize: exactly one ordinary batch is ever in flight.
    const previous = this.#pump ?? Promise.resolve();
    const next = previous.catch(() => {}).then(run).catch((error) => {
      if (this.#panic === 'none') this.#fail(error);
      throw error;
    });
    const tracked = next.finally(() => { if (this.#pump === tracked) this.#pump = null; });
    this.#pump = tracked;
    return tracked;
  }

  #fail(error) {
    this.#error = error.message;
    clearInterval(this.#timer);
    if (this.#state === 'live' || this.#state === 'starting') this.#state = 'error';
  }

  #batch(frames) {
    const batch = {
      batch_id: uuid(),
      stream_id: this.#meta.stream_id,
      session_id: this.#meta.session_id,
      frames,
    };
    if (!this.#opened) batch.hello = { type: 'hello', protocol: 'mcsp/0.2', meta: this.#meta };
    return { id: batch.batch_id, count: frames.length, body: JSON.stringify(batch) };
  }

  #nextBatch() {
    const frames = [];
    let size = 0;
    while (this.#queue.length && frames.length < MAX_BATCH_FRAMES) {
      if (size + this.#queue[0].size > MAX_BATCH_BYTES) break;
      const item = this.#queue.shift();
      frames.push(item.frame);
      size += item.size;
    }
    this.#queuedBytes -= size;
    return this.#batch(frames);
  }

  // Retries the identical body and batch_id; only a correlated, complete ack counts.
  async #deliver(batch, signal = this.#abort.signal) {
    for (let attempt = 1; ; attempt++) {
      signal?.throwIfAborted();
      try {
        this.#attempted = true;
        const ack = await this.#request('/v1/ingest/batch', batch.body, signal);
        if (ack.batch_id !== batch.id || !(ack.accepted + ack.deduplicated >= batch.count)) {
          throw new HubError('hub did not acknowledge this batch', { retryable: true });
        }
        this.#opened = true;
        this.#lastSendAt = Date.now();
        this.#delay = ack.effective_delay_sec;
        this.#error = '';
        return;
      } catch (error) {
        if (signal?.aborted || !error.retryable || attempt >= MAX_ATTEMPTS) throw error;
        await this.#sleep(250 * 2 ** (attempt - 1));
      }
    }
  }

  async #request(path, body, signal) {
    const timeout = AbortSignal.timeout(this.#options.requestTimeoutMs);
    const headers = { 'Content-Type': 'application/json' };
    if (this.#token) headers.Authorization = `Bearer ${this.#token}`;
    let response;
    let json;
    try {
      response = await this.#fetch(this.#origin + path, {
        method: 'POST',
        headers,
        body: typeof body === 'string' ? body : JSON.stringify(body),
        redirect: 'error',
        credentials: 'omit',
        cache: 'no-store',
        signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
      });
      json = await response.json().catch(() => null);
    } catch (error) {
      if (signal?.aborted) throw error;
      throw new HubError(`request failed: ${error.message}`, { retryable: true });
    }
    if (response.ok && json) return json;
    const code = json?.error && typeof json.error === 'string' ? json.error : json?.code ?? '';
    throw new HubError(`hub returned ${response.status}${code ? ` (${code})` : ''}`, {
      status: response.status,
      code,
      retryable: response.ok || response.status === 429 || response.status >= 500,
    });
  }

  /**
   * Stop capture, send what is queued, then end the stream. Already queued output still
   * publishes after the delay; use panic() to discard it. Call again to retry.
   */
  stop() {
    this.#pairAbort.abort();
    if (this.#panic !== 'none') return this.panic();
    if (this.#state === 'idle') {
      this.#state = 'stopped';
      return Promise.resolve({ confirmed: true });
    }
    if (this.#state === 'stopped') return Promise.resolve({ confirmed: true });
    if (this.#stopPromise) return this.#stopPromise;
    clearInterval(this.#timer);
    this.#state = 'stopping';
    this.#stopPromise = (async () => {
      try {
        // On a retry the kept #inflight batch may already be the exit
        // batch from the failed attempt. It is resent by the drain
        // below; minting a second exit frame after it lands would end
        // the stream twice, so only mint when no exit batch was kept.
        const keptExit = this.#inflight ? isExitBatch(this.#inflight) : false;
        await this.#drain(false);
        if (this.#panic === 'none' && !keptExit) {
          this.#inflight = this.#batch([this.#frame('x', { reason: 'stopped' })]);
          await this.#drain(false);
        }
      } catch {
        // reported through the result and status().lastError
      }
      if (this.#panic !== 'none') return this.panic();
      const confirmed = !this.#inflight && !this.#queue.length;
      this.#state = confirmed ? 'stopped' : 'error';
      this.#stopPromise = null;
      return { confirmed };
    })();
    return this.#stopPromise;
  }

  /**
   * Stop capture immediately, discard the local queue and ask the hub to purge unpublished
   * output, ahead of any queued batch. Purged only if the result says confirmed: true.
   */
  panic() {
    if (this.#panic === 'confirmed') return Promise.resolve({ confirmed: true });
    if (this.#panicPromise) return this.#panicPromise;
    this.#pairAbort.abort();
    clearInterval(this.#timer);
    this.#queue = [];
    this.#queuedBytes = 0;
    this.#inflight = null;
    this.#abort.abort();
    if (!this.#attempted) {
      // No batch ever left this process, so the hub holds nothing to purge.
      this.#panic = 'confirmed';
      this.#state = 'panicked';
      return Promise.resolve({ confirmed: true });
    }
    this.#panic = 'pending';
    this.#state = 'panicked';
    // Built once so every retry is identical. The exit ends this single-use session.
    this.#panicBody ||= this.#batch([this.#frame('p', {}), this.#frame('x', { reason: 'stopped' })]);
    this.#panicPromise = this.#deliver(this.#panicBody, null).then(
      () => {
        this.#panic = 'confirmed';
        return { confirmed: true };
      },
      (error) => {
        this.#panic = 'unconfirmed';
        this.#error = error.message;
        return { confirmed: false };
      },
    ).finally(() => { this.#panicPromise = null; });
    return this.#panicPromise;
  }

  /** Drop the in-memory token. Panic for a paired stream is impossible afterwards. */
  forget() {
    if (this.#state !== 'idle' && this.#state !== 'stopped' && this.#panic !== 'confirmed') {
      throw new Error('stop() or a confirmed panic() is required before forget()');
    }
    this.#pairAbort.abort();
    this.#token = '';
    this.#state = 'stopped';
  }
}
