export interface BroadcasterOptions {
  /** Hub origin. https, or http on loopback only. Browsers: must equal location.origin. */
  hubUrl: string;
  title?: string;
  mud?: string;
  /** Ignored once paired: the hub assigns the handle. */
  broadcaster?: string;
  broadcasterType?: 'human' | 'ai';
  character?: string;
  /** Requested publication delay in seconds. Default 30. */
  delaySec?: number;
  /** Declare 'heuristic' only if you filter before calling writeOutput. Default 'none'. */
  privacyMode?: 'none' | 'heuristic';
  allowClips?: boolean;
  allowVod?: boolean;
  cols?: number;
  rows?: number;
  flushMs?: number;
  heartbeatMs?: number;
  requestTimeoutMs?: number;
  fetch?: typeof fetch;
  sleep?: (ms: number) => Promise<unknown>;
}

export interface Consent {
  consent: true;
}

export interface Pairing {
  readonly userCode: string;
  readonly verificationUri: string;
  readonly verificationUriComplete?: string;
  readonly expiresInSec: number;
  /** Poll until approved. The token is held internally. */
  complete(): Promise<void>;
}

export interface BroadcasterStatus {
  state: 'idle' | 'starting' | 'live' | 'stopping' | 'stopped' | 'panicked' | 'error';
  panic: 'none' | 'pending' | 'unconfirmed' | 'confirmed';
  streamId: string;
  watchUrl: string | null;
  paired: boolean;
  sensitive: boolean;
  queuedBytes: number;
  droppedWrites: number;
  effectiveDelaySec: number | null;
  lastError: string;
}

export interface Confirmation {
  confirmed: boolean;
}

export class MUDcastBroadcaster {
  constructor(options: BroadcasterOptions);
  status(): BroadcasterStatus;
  pair(options: Consent): Promise<Pairing>;
  start(options: Consent): Promise<void>;
  setSensitive(on: boolean): void;
  writeOutput(text: string): boolean;
  writeGMCP(pkg: string, data: unknown): boolean;
  flush(): Promise<void>;
  stop(): Promise<Confirmation>;
  panic(): Promise<Confirmation>;
  forget(): void;
}
