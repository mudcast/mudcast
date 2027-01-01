import type { StreamInfo } from "./types";

const PROVIDER_LABELS: Record<string, string> = {
  google: "Google",
  discord: "Discord",
  github: "GitHub",
};

/**
 * Validates that a URL uses strictly http: or https: (rejecting javascript:, data:, //...).
 */
export function safeHttpUrl(raw?: string | null): string | null {
  if (!raw || typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed || trimmed.startsWith("//")) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === "http:" || parsed.protocol === "https:") {
      return parsed.href;
    }
    return null;
  } catch {
    return null;
  }
}

export function formatClipDuration(ms?: number): string {
  const totalSec = Math.max(0, Math.round((Number(ms) || 0) / 1000));
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  return `${mins}:${secs.toString().padStart(2, "0")}`;
}

export function formatShortDate(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

export function providerLabel(provider?: string): string {
  const key = String(provider || "").toLowerCase();
  return PROVIDER_LABELS[key] || (key ? key.charAt(0).toUpperCase() + key.slice(1) : "Account");
}

export function mudInitials(name?: string): string {
  const cleaned = (name || "MC").trim();
  const parts = cleaned.split(/\s+/).filter(Boolean);
  if (parts.length >= 2) {
    return (parts[0][0] + parts[1][0]).toUpperCase();
  }
  return cleaned.slice(0, 2).toUpperCase();
}

function normalizeMudKey(value: string): string {
  return value.toLowerCase().replace(/[^a-z0-9]+/g, "");
}

/** Retained stream histories are replayable, but must not appear as live discovery. */
export function isLiveStream(stream: StreamInfo): boolean {
  return stream.state !== "ended" && stream.state !== "stopped";
}

/** Matches badge/directory slugs against the public stream identity fields. */
export function streamMatchesMud(stream: StreamInfo, query: string): boolean {
  const needle = query.trim().toLowerCase();
  if (!needle) return false;
  const normalizedNeedle = normalizeMudKey(needle);
  return [stream.slug, stream.mud, stream.mud_name].some((value) => {
    if (typeof value !== "string" || !value.trim()) return false;
    const candidate = value.trim().toLowerCase();
    return candidate === needle ||
      (normalizedNeedle.length > 0 && normalizeMudKey(candidate) === normalizedNeedle);
  });
}

export interface McastTimeRange {
  startedAt: Date | null;
  startOffsetMs: number;
  endOffsetMs: number;
}

/** Reads only timing metadata from a local .mcast response; terminal text is not retained. */
export function readMcastTimeRange(ndjson: string): McastTimeRange {
  const lines = ndjson.split(/\r?\n/);
  let startedAt: Date | null = null;
  let cursor = 0;
  let startOffsetMs: number | null = null;

  for (let index = 0; index < lines.length; index++) {
    const line = lines[index].trim();
    if (!line) continue;
    try {
      const parsed: unknown = JSON.parse(line);
      if (index === 0 && parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        const rawStart = (parsed as { started_at?: unknown }).started_at;
        if (typeof rawStart === "string") {
          const date = new Date(rawStart);
          if (!Number.isNaN(date.getTime())) startedAt = date;
        }
        continue;
      }
      if (!Array.isArray(parsed)) continue;
      // Support both [dt_ms, code, data, pane?] and [seq, dt_ms, code, data, pane?].
      const delta = Number(typeof parsed[1] === "string" ? parsed[0] : parsed[1]);
      if (!Number.isFinite(delta) || delta < 0) continue;
      if (startOffsetMs === null) startOffsetMs = cursor;
      cursor += delta;
    } catch {
      // Ignore malformed rows here; the player performs full replay validation.
    }
  }

  return {
    startedAt,
    startOffsetMs: startOffsetMs ?? 0,
    endOffsetMs: cursor,
  };
}

export function formatTimelineOffset(ms: number): string {
  const totalSeconds = Math.max(0, Math.round(ms / 1000));
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  const mm = String(minutes).padStart(2, "0");
  const ss = String(seconds).padStart(2, "0");
  return hours > 0 ? `${hours}:${mm}:${ss}` : `${minutes}:${ss}`;
}

/**
 * "Public clip saved (1:00 published)": the duration is the hub's record of
 * what it stored, which is the hub's clip window at the moment of saving and
 * not the range the viewer reviewed. Nothing is invented when the hub gives
 * no usable record. A clip cut from an unlisted stream is unlisted too (the
 * hub says so on the response), and the label must not call it public.
 */
export function clipSavedLabel(data: unknown): string {
  const ms = (data as { record?: { duration_ms?: unknown } } | null)?.record?.duration_ms;
  const what = clipIsUnlisted(data) ? "Unlisted clip saved" : "Public clip saved";
  return typeof ms === "number" && Number.isFinite(ms) && ms > 0
    ? `${what} (${formatTimelineOffset(ms)} published)`
    : what;
}

/** Whether a clip save response describes an unlisted clip (hub-bound). */
export function clipIsUnlisted(data: unknown): boolean {
  const d = data as { visibility?: unknown; record?: { unlisted?: unknown } } | null;
  return d?.visibility === "unlisted" || d?.record?.unlisted === true;
}

/** Whether a stream summary describes an unlisted (link-only) broadcast. */
export function isUnlistedStream(stream: { visibility?: unknown } | null | undefined): boolean {
  return stream?.visibility === "unlisted";
}

/**
 * Player width at/below which <mudcast-player> switches to its stacked,
 * intrinsic-height layout (`@container (max-width: 780px)` in the player).
 * The shell wrapper must stack at exactly the same width: its viewport
 * breakpoints cannot mirror a container query (the player column width
 * depends on the sidebar/layout mode and on browser zoom), and a fixed
 * wrapper height clips the stacked HUD below the fold.
 */
export const PLAYER_STACKED_MAX_WIDTH_PX = 780;

export function playerStacksAtWidth(widthPx: number): boolean {
  return Number.isFinite(widthPx) && widthPx <= PLAYER_STACKED_MAX_WIDTH_PX;
}

/** Human label for a hub privacy mode; "" for unset/unknown modes. */
export function privacyModeLabel(mode?: string | null): string {
  if (mode === "structural") return "Structural privacy";
  if (mode === "heuristic") return "Heuristic privacy";
  if (mode === "none") return "No privacy filtering";
  return "";
}

export const DEFAULT_FETCH_TIMEOUT_MS = 10_000;

export function isTimeoutError(err: unknown): boolean {
  return (
    typeof err === "object" &&
    err !== null &&
    ((err as { name?: unknown }).name === "TimeoutError" ||
      (err as { name?: unknown }).name === "AbortError")
  );
}

/**
 * Fetches with a hard timeout so a hung request always settles (and any
 * caller-side in-flight guard clears). An external signal, when given,
 * aborts the request too; a timer abort rejects with name "TimeoutError".
 */
export async function fetchWithTimeout(
  input: string | URL,
  init: RequestInit = {},
  timeoutMs: number = DEFAULT_FETCH_TIMEOUT_MS,
  fetchImpl: typeof fetch = (...args: Parameters<typeof fetch>) => fetch(...args)
): Promise<Response> {
  const external = init.signal ?? undefined;
  if (external?.aborted) {
    const err = new Error("Request aborted.");
    err.name = "AbortError";
    throw err;
  }
  const controller = new AbortController();
  let timedOut = false;
  const forwardAbort = () => controller.abort();
  external?.addEventListener("abort", forwardAbort, { once: true });
  const timer = setTimeout(() => {
    timedOut = true;
    controller.abort();
  }, Math.max(0, timeoutMs));
  try {
    return await fetchImpl(input, { ...init, signal: controller.signal });
  } catch (err) {
    if (timedOut) {
      const timeoutErr = new Error("Request timed out.");
      timeoutErr.name = "TimeoutError";
      throw timeoutErr;
    }
    throw err;
  } finally {
    clearTimeout(timer);
    external?.removeEventListener("abort", forwardAbort);
  }
}

/** True when the hub rejected a clip request because retention disables clips. */
export function isClipsDisabled(status: number, data: unknown): boolean {
  if (status !== 403 || typeof data !== "object" || data === null) return false;
  const code = (data as { code?: unknown }).code;
  return code === "clips_disabled";
}

export async function copyText(text: string): Promise<boolean> {
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      return false;
    }
  }
  return false;
}

let playerScriptPromise: Promise<void> | null = null;

/**
 * Loads the zero-build <mudcast-player> Web Component from the hub (/packages/player/mudcast-player.js)
 * once at runtime so Vite does not attempt to bundle the external ESM package.
 */
export function loadPlayerScript(): Promise<void> {
  if (typeof window === "undefined") return Promise.resolve();
  if (customElements.get("mudcast-player")) return Promise.resolve();
  if (playerScriptPromise) return playerScriptPromise;

  // Wait for evaluation, including the player's asynchronous core import.
  // A module script's load event can precede custom element registration.
  const src = "/packages/player/mudcast-player.js";
  playerScriptPromise = import(/* @vite-ignore */ src)
    .then(() => {
      if (!customElements.get("mudcast-player")) throw new Error("Player registration failed");
    })
    .catch((error) => {
      playerScriptPromise = null;
      throw error;
    });
  return playerScriptPromise;
}
