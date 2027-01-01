/**
 * @mudcast/player — Embeddable <mudcast-player> Web Component.
 * Pure ES Module, zero build step, Shadow DOM with Dark & Haunted Paperback themes.
 */

// Import portability: prefer the sibling ../core/ layout (hub static serving at
// /packages/, npm co-install of @mudcast/core), falling back to the bare package
// specifier for standalone copies, CDNs, and import-map based zero-build usage.
let __core;
try {
  __core = await import(new URL("../core/index.js", import.meta.url).href);
} catch {
  __core = await import("@mudcast/core");
}

const {
  LiveDvrBuffer,
  MUDcastClient,
  McastReplayer,
  MAX_LINES,
  ansiToHtml,
  formatAgentSpeech,
  formatCapabilities,
  formatClipDuration,
  formatRelativeOffset,
  formatRoomSpeech,
  formatVitalsSpeech,
  parseMcast,
  safeHttpUrl,
  sanitizeTerminalText,
  stripAnsi,
} = __core;

const MAX_DVR_FRAMES = 5000;
// An unfinished line longer than this is no longer re-read for split escapes.
const MAX_REJOIN_CHARS = 8192;
const MAX_CARRIED_SGR = 64;
const MAX_CARRIED_SGR_CHARS = 64;
// eslint-disable-next-line no-control-regex
const ESCAPE_START_RE = /[\x1b\x90\x98\x9b\x9d-\x9f]/;

/**
 * SGR sequences still in force after `text`, given those in force before it.
 * Colors persist across lines until changed or reset, as in a MUD client.
 * SGR codes only assign, so a repeat makes its earlier copy redundant; that and
 * the caps keep a stream that never resets from growing the list.
 */
export function carrySgr(active, text) {
  const next = new Set(active);
  // eslint-disable-next-line no-control-regex
  for (const [seq, params] of sanitizeTerminalText(text).matchAll(/\x1b\[([0-9;:]*)m/g)) {
    if (/^0*(?:;|$)/.test(params)) next.clear();
    if (/^0*$/.test(params) || seq.length > MAX_CARRIED_SGR_CHARS) continue;
    next.delete(seq);
    next.add(seq);
  }
  return [...next].slice(-MAX_CARRIED_SGR);
}

const STORAGE_SPEECH_MODE_KEY = "mudcast.speechMode";
const STORAGE_FONT_SIZE_KEY = "mudcast.fontSize";
const STORAGE_LINE_SPACING_KEY = "mudcast.lineSpacing";
const MIN_FONT_SIZE = 12;
const MAX_FONT_SIZE = 28;
const DEFAULT_FONT_SIZE = 16;
const FONT_SIZE_STEP = 2;
const MAX_SR_NODES = 12;
// "All lines" speech is handed to the screen reader in batches. Text already in
// its queue cannot be withdrawn, so the next batch waits roughly as long as the
// last one takes to read. The reading rate is an estimate, about 400 words a minute.
const MAX_SPEECH_LINES = 10; // plus a "lines skipped" note; stays under MAX_SR_NODES
const SPEECH_MIN_GAP_MS = 1000;
const SPEECH_MAX_GAP_MS = 15_000;
const SPEECH_MS_PER_CHAR = 30;
const PROMPT_IDLE_MS = 700;
const QUIET_AFTER_MS = 30_000;
const HEALTH_TICK_MS = 5_000;
const MAX_EXITS = 24;
// A focused slider is re-read whenever its text changes, so while playback moves
// it the text is refreshed only this often. The viewer's own moves are immediate.
const SLIDER_TEXT_GAP_MS = 10_000;
const REPLAY_STEP_MS = 5_000;
// What the player calls the feed. Real broadcasts always use LIVE_WORDS; DEMO_WORDS
// applies only to a load the host page itself marks synthetic (see loadStream).
const LIVE_WORDS = {
  edge: "LIVE", toEdge: "Go Live", edgeName: "Jump to live edge", jump: "↓ Jump to live",
  timeline: "Live DVR timeline", edgeValue: "Live edge", behind: "behind live",
  terminal: "Live MUD terminal output",
  paused: "Live feed paused", resumed: "Resumed live feed.", returned: "Returned to live edge",
  pauseHelp: "Pause / resume live feed (buffers unread lines)", catchupHelp: "Catch up and jump to live",
};
const DEMO_WORDS = {
  edge: "Latest", toEdge: "Jump to latest", edgeName: "Jump to latest", jump: "↓ Jump to latest",
  timeline: "Demo timeline", edgeValue: "Latest", behind: "behind the latest line",
  terminal: "Demo MUD terminal output",
  paused: "Demo paused", resumed: "Resumed demo.", returned: "Returned to the latest line",
  pauseHelp: "Pause / resume the demo (buffers unread lines)", catchupHelp: "Catch up and jump to the latest line",
};
const NON_TEXT_INPUTS = new Set(["button", "checkbox", "color", "file", "image", "radio", "range", "reset", "submit"]);

/** True where Alt+letter may be typing a character (Option+P is "π" on a Mac). */
function isTextEntry(node) {
  if (node?.nodeType !== 1) return false;
  if (node.isContentEditable || node.localName === "textarea") return true;
  return node.localName === "input" && !NON_TEXT_INPUTS.has(node.type);
}

/** "1 minute 5 seconds", for speech. */
export function formatSpokenDuration(ms) {
  const total = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  const unit = (n, name) => `${n} ${name}${n === 1 ? "" : "s"}`;
  const parts = [[Math.floor(total / 3600), "hour"], [Math.floor((total % 3600) / 60), "minute"], [total % 60, "second"]]
    .filter(([n]) => n > 0)
    .map(([n, name]) => unit(n, name));
  return parts.join(" ") || "0 seconds";
}

/** Frame index about `stepMs` away from the current one, and always at least one frame. */
export function replayStepIndex({ frames, currentIndex, elapsedMs }, stepMs) {
  const dt = (i) => Number(frames[i].dt_ms) || 0;
  const target = elapsedMs + stepMs;
  let index = currentIndex;
  let at = elapsedMs;
  if (stepMs > 0) {
    while (index < frames.length && (index === currentIndex || at + dt(index) <= target)) at += dt(index++);
  } else {
    while (index > 0 && (index === currentIndex || at > target)) at -= dt(--index);
  }
  return index;
}

/** Plain, bounded, single-line text from an untrusted GMCP string. */
function cleanField(value, max = 80) {
  if (typeof value !== "string") return "";
  return stripAnsi(value).replace(/[\p{Cc}\p{Cf}\s]+/gu, " ").trim().slice(0, max);
}

/** Reads only the display-safe fields of Char.Combat; null unless actively fighting. */
function parseCombat(data) {
  if (!data || typeof data !== "object" || data.fighting !== true) return null;
  return { target: cleanField(data.target), condition: cleanField(data.condition, 120) };
}

/** "Level 10 thief" from the published Char.Status fields; "" when neither is present. */
function formatCharacterDetail(status) {
  if (!status || typeof status !== "object") return "";
  const level = Number.isFinite(status.level) ? String(status.level) : cleanField(status.level, 12);
  return [level && `Level ${level}`, cleanField(status.class, 40)].filter(Boolean).join(" ");
}

function formatAge(ms) {
  const sec = Math.floor(ms / 1000);
  return sec < 60 ? `${sec}s` : `${Math.floor(sec / 60)}m`;
}

export const STYLES = `
:host {
  display: block;
  container-type: inline-size;
  font-family: var(--mc-font-sans, "Fira Sans", system-ui, sans-serif);
  font-size: 14px;
  line-height: 1.45;
  box-sizing: border-box;
  height: 100%;
  min-height: 460px;

  /* Dark theme defaults (internal aliases so external --mc-* overrides inherit freely) */
  --_bg: var(--mc-bg, #090e13);
  --_surface: var(--mc-surface, #0c131c);
  --_surface-alt: var(--mc-surface-alt, #152534);
  --_border: var(--mc-border, #334b60);
  --_border-strong: var(--mc-border-strong, #45617a);
  --_ink: var(--mc-ink, #e2e4dd);
  --_ink-muted: var(--mc-ink-muted, #a1b2bf);
  --_accent: var(--mc-accent, #ffc461);
  --_accent-hover: var(--mc-accent-hover, #ffda91);
  --_accent-ink: var(--mc-accent-ink, #161309);
  --_live: var(--mc-live, #8fe39a);
  --_live-text: var(--mc-live-text, #8fe39a);
  --_warn: var(--mc-warn, #ffc461);
  --_ai: var(--mc-ai, #ffc461);
  --_ai-bg: var(--mc-ai-bg, rgba(212, 162, 89, 0.1));
  --_pill-bg: var(--mc-pill-bg, rgba(255, 255, 255, 0.04));
  --_radius: var(--mc-radius, 3px);
  --_term-bg: var(--mc-term-bg, #090e13);
  --_term-ink: var(--mc-term-ink, #e2e4dd);
  --_term-dim: var(--mc-term-dim, #a1b2bf);
  --_term-select: var(--mc-term-select, #25598c);
  --_hp: var(--mc-hp, #8fe39a);
  --_mana: var(--mc-mana, #70dfe9);
  --_mv: var(--mc-mv, #c3a4ff);
  --_track: var(--mc-track, rgba(255, 255, 255, 0.08));
  --_font-display: var(--mc-font-display, "Fira Sans", system-ui, sans-serif);
  --_font-mono: var(--mc-font-mono, "Fira Mono", "JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace);

  color-scheme: dark;
  color: var(--_ink);
  background: var(--_bg);
}

:host([theme="paperback"]) {
  --_bg: var(--mc-bg, #EFE7D6);
  --_surface: var(--mc-surface, #E5DAC1);
  --_surface-alt: var(--mc-surface-alt, #DCD0B3);
  --_border: var(--mc-border, rgba(26, 22, 20, 0.2));
  --_border-strong: var(--mc-border-strong, #0F0F0F);
  --_ink: var(--mc-ink, #1A1614);
  --_ink-muted: var(--mc-ink-muted, #56504A);
  --_accent: var(--mc-accent, #A8201A);
  --_accent-hover: var(--mc-accent-hover, #7A1812);
  --_accent-ink: var(--mc-accent-ink, #EFE7D6);
  --_live: var(--mc-live, #3A8A3A);
  --_live-text: var(--mc-live-text, #2B662B);
  --_warn: var(--mc-warn, #8A5A10);
  --_ai: var(--mc-ai, #7A1812);
  --_ai-bg: var(--mc-ai-bg, rgba(168, 32, 26, 0.07));
  --_pill-bg: var(--mc-pill-bg, rgba(26, 22, 20, 0.05));
  --_radius: var(--mc-radius, 0px);
  --_term-bg: var(--mc-term-bg, #0A0908);
  --_term-ink: var(--mc-term-ink, #C8B896);
  --_term-dim: var(--mc-term-dim, #8D8474);
  --_term-select: var(--mc-term-select, #3A2A1A);
  --_hp: var(--mc-hp, #A8201A);
  --_mana: var(--mc-mana, #2E5A88);
  --_mv: var(--mc-mv, #3A8A3A);
  --_track: var(--mc-track, rgba(26, 22, 20, 0.14));

  color-scheme: light;
  color: var(--_ink);
  background: var(--_bg);
}

/* First-class Light Mode (anti-halation daylight accessibility).
   The terminal stays a crisp dark inset per DESIGN.md; all chrome is daylight-readable. */
:host([theme="light"]) {
  --_bg: var(--mc-bg, #f8fafc);
  --_surface: var(--mc-surface, #ffffff);
  --_surface-alt: var(--mc-surface-alt, #f1f5f9);
  --_border: var(--mc-border, #cbd5e1);
  --_border-strong: var(--mc-border-strong, #94a3b8);
  --_ink: var(--mc-ink, #0f172a);
  --_ink-muted: var(--mc-ink-muted, #475569);
  --_accent: var(--mc-accent, #2563eb);
  --_accent-hover: var(--mc-accent-hover, #1d4ed8);
  --_accent-ink: var(--mc-accent-ink, #ffffff);
  --_live: var(--mc-live, #dc2626);
  --_live-text: var(--mc-live-text, #b91c1c);
  --_warn: var(--mc-warn, #92400e);
  --_ai: var(--mc-ai, #9a3412);
  --_ai-bg: var(--mc-ai-bg, rgba(154, 52, 18, 0.07));
  --_pill-bg: var(--mc-pill-bg, rgba(15, 23, 42, 0.04));
  --_radius: var(--mc-radius, 3px);
  --_term-bg: var(--mc-term-bg, #0f172a);
  --_term-ink: var(--mc-term-ink, #e2e8f0);
  --_term-dim: var(--mc-term-dim, #94a3b8);
  --_term-select: var(--mc-term-select, #334155);
  --_hp: var(--mc-hp, #b91c1c);
  --_mana: var(--mc-mana, #1d4ed8);
  --_mv: var(--mc-mv, #15803d);
  --_track: var(--mc-track, rgba(15, 23, 42, 0.12));

  color-scheme: light;
  color: var(--_ink);
  background: var(--_bg);
}

:host([theme="high-contrast"]) {
  --_bg: #000000;
  --_surface: #000000;
  --_surface-alt: #0d0d0d;
  --_border: #00FFFF;
  --_border-strong: #FFFF00;
  --_ink: #FFFFFF;
  --_ink-muted: #E0E0E0;
  --_accent: #FFFF00;
  --_accent-hover: #00FFFF;
  --_accent-ink: #000000;
  --_live: #00FF00;
  --_live-text: #00FF00;
  --_warn: #FFFF00;
  --_ai: #00FFFF;
  --_ai-bg: #001a1a;
  --_pill-bg: #000000;
  --_radius: 0px;
  --_term-bg: #000000;
  --_term-ink: #FFFFFF;
  --_term-dim: #D4D4D4;
  --_term-select: #FFFF00;
  --_hp: #FF6666;
  --_mana: #66DDFF;
  --_mv: #66FF66;
  --_track: #2b2b2b;

  /* WCAG AAA vivid high-contrast ANSI palette on pure #000000 */
  --mc-ansi-0: #B8B8B8;
  --mc-ansi-1: #FF6B6B;
  --mc-ansi-2: #5BFF7A;
  --mc-ansi-3: #FFFF55;
  --mc-ansi-4: #66C2FF;
  --mc-ansi-5: #FF7BFF;
  --mc-ansi-6: #55FFFF;
  --mc-ansi-7: #FFFFFF;
  --mc-ansi-8: #D0D0D0;
  --mc-ansi-9: #FF8A8A;
  --mc-ansi-10: #80FF99;
  --mc-ansi-11: #FFFF80;
  --mc-ansi-12: #99D6FF;
  --mc-ansi-13: #FFA3FF;
  --mc-ansi-14: #80FFFF;
  --mc-ansi-15: #FFFFFF;

  /* Explicit backgrounds: near-black tints, so that every text color above
     (and the default ink) stays at 7:1 or better on any of them. */
  --mc-ansi-bg-0: #000000;
  --mc-ansi-bg-1: #220000;
  --mc-ansi-bg-2: #000F00;
  --mc-ansi-bg-3: #0E0B00;
  --mc-ansi-bg-4: #00003C;
  --mc-ansi-bg-5: #1A0024;
  --mc-ansi-bg-6: #000C14;
  --mc-ansi-bg-7: #0C0C0C;
  --mc-ansi-bg-8: #0A0A0A;
  --mc-ansi-bg-9: #240000;
  --mc-ansi-bg-10: #001000;
  --mc-ansi-bg-11: #0F0C00;
  --mc-ansi-bg-12: #000040;
  --mc-ansi-bg-13: #1C0026;
  --mc-ansi-bg-14: #000C1C;
  --mc-ansi-bg-15: #0C0C0C;

  color-scheme: dark;
  color: var(--_ink);
  background: var(--_bg);
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  clip-path: inset(50%);
  white-space: nowrap;
  border: 0;
}

*, *::before, *::after {
  box-sizing: border-box;
}

/* Honor the hidden attribute even where display is otherwise set
   (e.g. .play-cta, .cap-pill previously overrode [hidden]). */
[hidden] {
  display: none !important;
}

button, input, select, a {
  font: inherit;
  color: inherit;
}

.player {
  display: grid;
  grid-template-rows: auto 1fr auto;
  height: 100%;
  min-height: 460px;
  background: var(--_bg);
  color: var(--_ink);
  overflow: hidden;
}

/* ---- Top Bar ---- */
.topbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.2rem 0.85rem;
  padding: 0.45rem 0.5rem;
  border-bottom: 1px solid var(--_border);
}

.status-badge {
  display: inline-flex;
  align-items: center;
  gap: 0.4rem;
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  font-weight: 700;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--_ink-muted);
  white-space: nowrap;
}

.status-badge[data-state="live"] {
  color: var(--_live-text);
}

.status-badge[data-state="replay"],
.status-badge[data-state="demo"] {
  color: var(--_warn);
}

.status-badge[data-state="reconnecting"],
.status-badge[data-state="connecting"] {
  border-color: var(--_warn);
  color: var(--_warn);
}

.status-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}

.status-badge[data-state="live"] .status-dot,
.status-badge[data-state="replay"] .status-dot {
  animation: pulse 1.8s ease-in-out infinite;
}

@keyframes pulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.35; transform: scale(0.85); }
}

@media (prefers-reduced-motion: reduce) {
  .status-badge .status-dot {
    animation: none !important;
  }
  .vital-fill,
  .hud-chevron,
  .play-cta,
  .ctrl-btn,
  .jump-btn,
  .catchup-btn,
  .speed-btn,
  .ctrl-select {
    transition: none !important;
  }
}

.title-block {
  min-width: 0;
  flex: 1 1 11rem;
}

.stream-title {
  margin: 0;
  font-family: var(--_font-mono);
  font-size: 1rem;
  font-weight: 700;
  line-height: 1.2;
  letter-spacing: 0.01em;
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.stream-sub {
  margin: 0.1rem 0 0;
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  color: var(--_ink-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* Delay and connection health: a full-width, wrapping row so it survives narrow layouts. */
.health-line {
  flex: 1 0 100%;
  min-width: 0;
  margin: 0;
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  color: var(--_ink-muted);
  overflow-wrap: anywhere;
}

.exits-label {
  align-self: center;
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  color: var(--_ink-muted);
}

.topbar-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.55rem;
}

.cap-pill {
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  letter-spacing: 0.02em;
  color: var(--_ink-muted);
  overflow-wrap: anywhere;
}

.cap-pill[data-verified="true"] {
  color: var(--_ink);
}

.viewer-count {
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  color: var(--_ink-muted);
  white-space: nowrap;
}

.play-cta {
  display: inline-flex;
  align-items: center;
  gap: 0.35rem;
  padding: 0.34rem 0.75rem;
  background: var(--_accent);
  color: var(--_accent-ink);
  border: 1px solid var(--_accent);
  border-radius: var(--_radius);
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  font-weight: 700;
  letter-spacing: 0.05em;
  text-transform: uppercase;
  text-decoration: none;
  white-space: nowrap;
  transition: background 120ms ease, border-color 120ms ease;
}

.play-cta:hover {
  background: var(--_accent-hover);
  border-color: var(--_accent-hover);
}

.play-cta:focus-visible,
.ctrl-btn:focus-visible,
.ctrl-select:focus-visible,
.jump-btn:focus-visible,
.catchup-btn:focus-visible,
.speed-btn:focus-visible,
.scrubber:focus-visible,
.dialog-close:focus-visible,
.quick-speak-btn:focus-visible {
  outline: 2px solid var(--_accent);
  outline-offset: 2px;
}

.terminal-scroll:focus-visible {
  outline: 2px solid var(--_accent);
  outline-offset: -2px;
}

:host([theme="high-contrast"]) .play-cta:focus-visible,
:host([theme="high-contrast"]) .ctrl-btn:focus-visible,
:host([theme="high-contrast"]) .ctrl-select:focus-visible,
:host([theme="high-contrast"]) .jump-btn:focus-visible,
:host([theme="high-contrast"]) .catchup-btn:focus-visible,
:host([theme="high-contrast"]) .speed-btn:focus-visible,
:host([theme="high-contrast"]) .scrubber:focus-visible,
:host([theme="high-contrast"]) .dialog-close:focus-visible,
:host([theme="high-contrast"]) .quick-speak-btn:focus-visible {
  outline: 3px solid #FFFF00;
  outline-offset: 2px;
}

:host([theme="high-contrast"]) .terminal-scroll:focus-visible {
  outline: 3px solid #FFFF00;
  outline-offset: -3px;
}

:host([theme="high-contrast"]) .terminal-scroll ::selection {
  background: #FFFF00;
  color: #000000;
}

/* ---- Stage Grid ----
   Compact by default: character and combat above the transcript, vitals below
   it. Wide players move the HUD into a right-hand pane (see the 880px query). */
.stage {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  grid-template-rows: auto minmax(0, 1fr) auto auto;
  grid-template-areas: "summary" "log" "vitals" "details";
  min-height: 0;
  overflow: hidden;
  border-inline: 1px solid var(--_border);
}

/* ---- Terminal Pane ---- */
.terminal-wrap {
  grid-area: log;
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 0;
  color-scheme: only dark;
  background: var(--_term-bg);
  color: var(--_term-ink);
}

.terminal-scroll {
  flex: 1 1 auto;
  overflow-y: auto;
  overflow-x: auto;
  padding: clamp(14px, 2cqi, 28px);
  font-family: var(--_font-mono);
  font-size: var(--_term-font-size, ${DEFAULT_FONT_SIZE}px);
  line-height: var(--_term-line-height, 1.48);
  white-space: pre-wrap;
  word-break: break-word;
  overflow-wrap: anywhere;
  user-select: text;
  -webkit-user-select: text;
  scrollbar-gutter: stable;
  scrollbar-width: thin;
  scrollbar-color: var(--_border-strong) transparent;
}

.terminal-scroll ::selection {
  background: var(--_term-select);
  color: #ffffff;
}

/* Hanging indent: wrapped rows step in, so each real line start stays visible.
   First rows keep column 0, so maps and tables still line up. */
.term-line {
  padding-inline-start: 2ch;
  text-indent: -2ch;
}

.term-marker {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin: 0.55rem 0;
  color: #d4a259;
  font-size: 0.72rem;
  letter-spacing: 0.06em;
  text-transform: uppercase;
}

.term-marker::before,
.term-marker::after {
  content: "";
  flex: 1 1 auto;
  border-top: 1px dashed rgba(212, 162, 89, 0.35);
}

.term-empty {
  color: var(--_term-dim);
  padding: 2rem 0.5rem;
  font-style: italic;
}

.jump-btn {
  position: absolute;
  bottom: 0.85rem;
  right: 1rem;
  z-index: 5;
  padding: 0.3rem 0.65rem;
  background: var(--_accent);
  color: var(--_accent-ink);
  border: 1px solid rgba(255, 255, 255, 0.16);
  border-radius: var(--_radius);
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  font-weight: 600;
  cursor: pointer;
  box-shadow: 0 2px 10px rgba(0, 0, 0, 0.45);
}

.jump-btn[hidden],
.catchup-btn[hidden] {
  display: none;
}

.catchup-btn {
  position: absolute;
  bottom: 0.85rem;
  left: 50%;
  transform: translateX(-50%);
  z-index: 6;
  padding: 0.42rem 0.9rem;
  background: var(--_accent);
  color: var(--_accent-ink);
  border: 2px solid var(--_border-strong);
  border-radius: var(--_radius);
  font-family: var(--_font-mono);
  font-size: 0.78rem;
  font-weight: 700;
  cursor: pointer;
  white-space: nowrap;
  box-shadow: 0 3px 14px rgba(0, 0, 0, 0.55);
}

:host([theme="high-contrast"]) .catchup-btn {
  background: #FFFF00;
  color: #000000;
  border: 2px solid #FFFFFF;
}

/* ---- Blackout Overlay ---- */
.blackout-overlay {
  position: absolute;
  inset: 0;
  z-index: 10;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
  padding: 1.5rem;
  background: #070709;
  color: #dcd6c8;
  border: 1px solid rgba(196, 59, 51, 0.45);
}

.blackout-overlay[hidden] {
  display: none;
}

.blackout-tag {
  font-family: var(--_font-mono);
  font-size: 0.7rem;
  letter-spacing: 0.14em;
  text-transform: uppercase;
  color: #d04e45;
  border: 1px solid rgba(208, 78, 69, 0.5);
  padding: 0.2rem 0.55rem;
  margin-bottom: 0.75rem;
}

.blackout-title {
  margin: 0 0 0.35rem;
  font-family: var(--_font-display);
  font-size: 1.35rem;
  font-weight: 400;
}

.blackout-desc {
  margin: 0;
  max-width: 34ch;
  font-size: 0.85rem;
  color: #9b9589;
}

:host([theme="high-contrast"]) .blackout-overlay {
  background: #000000;
  color: #FFFFFF;
  border-color: #FFFF00;
}

:host([theme="high-contrast"]) .blackout-tag {
  color: #FFFF00;
  border-color: #FFFF00;
}

:host([theme="high-contrast"]) .blackout-desc {
  color: #FFFFFF;
}

/* 256-color and truecolor text keeps its hue but is lifted to 7:1, on
   backgrounds held near black. Without relative color support these fall back
   to the plain terminal colors. Dim text would drop below 7:1, so it is not dimmed. */
:host([theme="high-contrast"]) .term-line [style*="--mc-sgr-fg"] {
  color: oklch(from var(--mc-sgr-fg) max(l, 0.82) min(c, 0.12) h) !important;
}

:host([theme="high-contrast"]) .term-line [style*="--mc-sgr-bg"] {
  background-color: oklch(from var(--mc-sgr-bg) min(l, 0.13) min(c, 0.04) h) !important;
}

:host([theme="high-contrast"]) .term-line [style*="opacity"] {
  opacity: 1 !important;
}

/* Compact layouts place the two HUD groups in separate stage rows, so the
   aside itself has no box. Empty groups take no space at any width. */
.hud {
  display: contents;
}

.hud-summary {
  grid-area: summary;
  display: grid;
  grid-auto-flow: column;
  grid-auto-columns: minmax(0, 1fr);
  gap: 0.75rem;
  padding: 0.6rem clamp(14px, 2cqi, 28px);
  background: var(--_surface);
  border-bottom: 1px solid var(--_border);
}

.hud-details {
  grid-area: details;
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: 0 1.3rem;
  max-height: min(12rem, 26dvh);
  overflow-y: auto;
  padding: 0 clamp(14px, 2cqi, 28px);
  border-top: 1px solid var(--_border);
}

.hud:not(:has(.hud-section:not([hidden]))),
.hud-summary:not(:has(> :not([hidden]))),
.hud-details:not(:has(> :not([hidden]))),
.hud[hidden] + .vitals {
  display: none;
}

.hud-section {
  min-width: 0;
  overflow-wrap: anywhere;
}

.hud-section[open] {
  flex: 1 1 100%;
  padding-bottom: 0.6rem;
}

.hud-primary,
.hud-secondary {
  margin: 0;
  font-family: var(--_font-mono);
  font-size: 0.875rem;
}

.hud-primary {
  font-weight: 700;
}

[data-el="combat-target"] {
  color: var(--_accent);
}

.hud-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 0;
  gap: 0.2rem;
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  font-weight: 700;
  letter-spacing: 0.1em;
  text-transform: uppercase;
  color: var(--_ink-muted);
}

summary.hud-heading {
  list-style: none;
  min-height: 2.75rem;
  width: fit-content;
  cursor: pointer;
  border-radius: var(--_radius);
}

summary.hud-heading::-webkit-details-marker {
  display: none;
}

summary.hud-heading:hover {
  color: var(--_ink);
}

summary.hud-heading:focus-visible {
  outline: 2px solid var(--_accent);
  outline-offset: 2px;
}

:host([theme="high-contrast"]) summary.hud-heading:focus-visible {
  outline: 3px solid #FFFF00;
  outline-offset: 2px;
}

/* Authored disclosure chevron (collapsed points right, open points down). */
.hud-chevron {
  width: 7px;
  height: 7px;
  margin-left: 0.35rem;
  border-right: 2px solid currentColor;
  border-bottom: 2px solid currentColor;
  transform: rotate(-45deg);
  transition: transform 120ms ease;
  flex-shrink: 0;
}

details[open] > summary.hud-heading .hud-chevron {
  transform: rotate(45deg);
}

/* The label, numeric value and meter express the same state at all sizes. */
.vitals {
  grid-area: vitals;
  display: flex;
  flex-wrap: wrap;
  gap: 0.4rem 1.75rem;
  align-items: center;
  padding: 0.7rem clamp(14px, 2cqi, 28px);
  background: var(--_surface);
  border-top: 1px solid var(--_border);
}

.vital-row {
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 0.6rem;
}

.vital-label-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0 0.3rem;
  font-family: var(--_font-mono);
  font-size: 0.875rem;
}

.vital-name {
  color: var(--_ink-muted);
}

.vital-val {
  color: var(--_ink);
  font-variant-numeric: tabular-nums;
}

.vital-track {
  height: 0.75rem;
  width: 5rem;
  background: var(--_track);
  overflow: hidden;
  mask-image: repeating-linear-gradient(to right, black 0 calc(10% - 1px), transparent calc(10% - 1px) 10%);
}

.vital-fill {
  height: 100%;
  width: 0%;
  transition: width 280ms cubic-bezier(0.22, 1, 0.36, 1);
}

.vital-fill[data-kind="hp"] { background: var(--_hp); }
.vital-fill[data-kind="mana"] { background: var(--_mana); }
.vital-fill[data-kind="mv"] { background: var(--_mv); }

/* Location */
.room-name {
  margin: 0;
  font-family: var(--_font-display);
  font-size: 1rem;
  line-height: 1.25;
}

.room-zone {
  margin: 0;
  font-family: var(--_font-mono);
  font-size: 0.7rem;
  color: var(--_ink-muted);
}

.exits-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.3rem;
}

.exit-chip {
  color: var(--_ink);
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  text-transform: uppercase;
  letter-spacing: 0.05em;
}

.masked-notice {
  margin: 0;
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  color: var(--_ink-muted);
}

/* AI Trace */
.agent-meta-card {
  padding: 0.5rem 0.6rem;
  margin-bottom: 0.6rem;
  background: var(--_ai-bg);
  border: 1px solid var(--_border);
  border-left: 3px solid var(--_ai);
}

.agent-name-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 0.4rem;
}

.agent-name {
  font-family: var(--_font-mono);
  font-size: 0.76rem;
  font-weight: 700;
  color: var(--_ink);
}

.agent-model {
  font-family: var(--_font-mono);
  font-size: 0.66rem;
  color: var(--_ink-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.agent-goal {
  margin: 0.25rem 0 0;
  font-size: 0.78rem;
  color: var(--_ink);
  line-height: 1.35;
}

.trace-feed {
  display: flex;
  flex-direction: column;
  gap: 0.45rem;
  overflow-y: auto;
  min-height: 0;
  max-height: 320px;
}

.trace-item {
  padding: 0.45rem 0.55rem;
  border: 1px solid var(--_border);
  background: var(--_surface-alt);
  border-radius: var(--_radius);
}

.trace-item:first-child {
  border-left: 3px solid var(--_ai);
}

.trace-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.4rem;
  margin-bottom: 0.25rem;
}

.trace-choice {
  padding: 0.08rem 0.38rem;
  background: var(--_accent);
  color: var(--_accent-ink);
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  font-weight: 700;
  border-radius: var(--_radius);
}

.trace-step {
  font-family: var(--_font-mono);
  font-size: 0.64rem;
  color: var(--_ink-muted);
}

.trace-cands {
  display: flex;
  flex-wrap: wrap;
  gap: 0.22rem;
  margin-bottom: 0.25rem;
}

.cand-chip {
  font-family: var(--_font-mono);
  font-size: 0.62rem;
  padding: 0.05rem 0.3rem;
  border: 1px solid var(--_border);
  color: var(--_ink-muted);
}

.cand-chip[data-chosen="true"] {
  border-color: var(--_ai);
  color: var(--_ink);
}

.trace-note {
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.35;
  color: var(--_ink-muted);
}

/* ---- Bottom Controls ---- */
.controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 0.3rem 1rem;
  padding: 0.3rem 0.5rem;
  border-top: 1px solid var(--_border);
}

.replay-bar,
.dvr-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.45rem;
  flex: 1 1 280px;
}

.replay-bar[hidden],
.dvr-bar[hidden] {
  display: none;
}

.dvr-live-btn {
  display: inline-flex;
  align-items: center;
  gap: 0.35rem;
  padding: 0.24rem 0.55rem;
  border: none;
  border-radius: var(--_radius);
  background: transparent;
  color: var(--_live-text);
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  font-weight: 700;
  letter-spacing: 0.06em;
  text-transform: uppercase;
  cursor: pointer;
  white-space: nowrap;
}

.dvr-bar[data-synthetic] .dvr-live-btn[data-live="true"] {
  color: var(--_ink-muted);
}

.dvr-live-btn[data-live="false"] {
  border-color: var(--_accent);
  background: var(--_accent);
  color: var(--_accent-ink);
}

.dvr-live-btn:focus-visible {
  outline: 2px solid var(--_accent);
  outline-offset: 2px;
}

:host([theme="high-contrast"]) .dvr-live-btn:focus-visible {
  outline: 3px solid #FFFF00;
  outline-offset: 2px;
}

.dvr-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}

.scrubber {
  --slider-track-size: 5px;
  --slider-thumb-size: 14px;
  --slider-track-color: var(--_track);
  --slider-fill-color: var(--_accent);
  --slider-thumb-color: var(--_accent);
  --attr-min: 0;
  --attr-max: 100;
  --control-value: 0;
  --slider-progress: calc(
    (var(--control-value) - var(--attr-min)) /
    max(1, (var(--attr-max) - var(--attr-min))) * 100%
  );
  flex: 1 1 120px;
  min-width: 100px;
  block-size: 24px;
  margin: 0;
  padding: 0;
  border: 0;
  background: transparent;
  accent-color: var(--_accent);
  cursor: pointer;
  appearance: none;
  -webkit-appearance: none;
}

.scrubber::-webkit-slider-runnable-track {
  block-size: var(--slider-track-size);
  border: 0;
  border-radius: 999px;
  background: linear-gradient(
    to right,
    var(--slider-fill-color) var(--slider-progress),
    var(--slider-track-color) var(--slider-progress)
  );
}

.scrubber::-webkit-slider-thumb {
  -webkit-appearance: none;
  appearance: none;
  inline-size: var(--slider-thumb-size);
  block-size: var(--slider-thumb-size);
  margin-block-start: calc((var(--slider-track-size) - var(--slider-thumb-size)) / 2);
  border: 0;
  border-radius: 50%;
  background: var(--slider-thumb-color);
}

.scrubber::-moz-range-track {
  block-size: var(--slider-track-size);
  border: 0;
  border-radius: 999px;
  background: var(--slider-track-color);
}

.scrubber::-moz-range-progress {
  block-size: var(--slider-track-size);
  border-radius: 999px;
  background: var(--slider-fill-color);
}

.scrubber::-moz-range-thumb {
  inline-size: var(--slider-thumb-size);
  block-size: var(--slider-thumb-size);
  border: 0;
  border-radius: 50%;
  background: var(--slider-thumb-color);
}

.clip-feedback {
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  color: var(--_live-text);
  white-space: nowrap;
}

.clip-feedback[data-error="true"] {
  color: var(--_warn);
}

.clip-feedback a {
  color: var(--_ink);
  text-decoration: underline;
  text-underline-offset: 2px;
}

.clip-feedback[hidden] {
  display: none;
}

.time-label {
  font-family: var(--_font-mono);
  font-size: 0.7rem;
  color: var(--_ink-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.speed-group {
  display: inline-flex;
  border: 1px solid var(--_border);
  border-radius: var(--_radius);
  overflow: hidden;
}

.speed-btn {
  min-block-size: 32px;
  padding: 0.2rem 0.42rem;
  background: transparent;
  border: none;
  border-right: 1px solid var(--_border);
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  color: var(--_ink-muted);
  cursor: pointer;
}

.speed-btn:last-child {
  border-right: none;
}

.speed-btn[aria-pressed="true"] {
  background: var(--_accent);
  color: var(--_accent-ink);
  font-weight: 700;
}

.actions-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  margin-left: auto;
}

.ctrl-btn {
  display: inline-flex;
  min-block-size: 32px;
  align-items: center;
  gap: 0.35rem;
  padding: 0.28rem 0.6rem;
  border: none;
  border-radius: var(--_radius);
  background: transparent;
  color: var(--_ink);
  font-family: var(--_font-mono);
  font-size: 0.875rem;
  letter-spacing: 0.03em;
  text-decoration: none;
  cursor: pointer;
  white-space: nowrap;
}

.ctrl-btn:hover:not([aria-disabled="true"]):not(:disabled) {
  background: var(--_surface-alt);
}

.ctrl-btn[aria-pressed="true"] {
  background: var(--_accent);
  color: var(--_accent-ink);
  border-color: var(--_accent);
  font-weight: 700;
}

.ctrl-btn[aria-disabled="true"],
.ctrl-btn:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}

.a11y-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.4rem;
}

.ctrl-label {
  display: inline-flex;
  align-items: center;
  gap: 0.3rem;
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  color: var(--_ink-muted);
  white-space: nowrap;
}

.ctrl-select {
  min-block-size: 32px;
  padding: 0.24rem 0.45rem;
  border: 1px solid var(--_border-strong);
  border-radius: var(--_radius);
  background: var(--_bg);
  color: var(--_ink);
  font-family: var(--_font-mono);
  font-size: 0.7rem;
  cursor: pointer;
}

.font-size-group {
  display: inline-flex;
  align-items: center;
  border: 1px solid var(--_border-strong);
  border-radius: var(--_radius);
  overflow: hidden;
}

.font-size-group .ctrl-btn {
  border: none;
  border-radius: 0;
  padding: 0.24rem 0.46rem;
}

.font-size-val {
  padding: 0 0.38rem;
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  color: var(--_ink-muted);
  font-variant-numeric: tabular-nums;
  border-left: 1px solid var(--_border);
  border-right: 1px solid var(--_border);
}

/* ---- Keyboard Shortcuts Dialog ---- */
.keys-dialog {
  width: min(520px, calc(100vw - 2rem));
  padding: 0;
  border: 2px solid var(--_border-strong);
  border-radius: var(--_radius);
  background: var(--_surface);
  color: var(--_ink);
  box-shadow: 0 12px 40px rgba(0, 0, 0, 0.6);
}

.keys-dialog::backdrop {
  background: rgba(0, 0, 0, 0.68);
}

.dialog-inner {
  padding: 1rem 1.15rem 1.1rem;
}

.dialog-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  padding-bottom: 0.6rem;
  margin-bottom: 0.75rem;
  border-bottom: 1px solid var(--_border);
}

.dialog-title {
  margin: 0;
  font-family: var(--_font-display);
  font-size: 1.18rem;
  font-weight: 400;
}

.dialog-close {
  padding: 0.24rem 0.55rem;
  border: 1px solid var(--_border-strong);
  border-radius: var(--_radius);
  background: transparent;
  color: var(--_ink);
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  cursor: pointer;
}

.dialog-close:hover {
  background: var(--_surface-alt);
}

.shortcuts-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.82rem;
  margin-bottom: 0.9rem;
}

.shortcuts-table th,
.shortcuts-table td {
  padding: 0.36rem 0.45rem;
  border-bottom: 1px solid var(--_border);
  text-align: left;
  vertical-align: top;
}

.shortcuts-table kbd {
  display: inline-block;
  padding: 0.1rem 0.36rem;
  border: 1px solid var(--_border-strong);
  border-radius: var(--_radius);
  background: var(--_bg);
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  font-weight: 700;
  white-space: nowrap;
}

.quick-speak-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.45rem;
  padding-top: 0.25rem;
}

.quick-speak-btn {
  padding: 0.3rem 0.65rem;
  border: 1px solid var(--_border-strong);
  border-radius: var(--_radius);
  background: var(--_bg);
  color: var(--_ink);
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  cursor: pointer;
}

.quick-speak-btn:hover {
  background: var(--_surface-alt);
}

.file-input-hidden {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
}

/* ---- Clip Consent Dialog ---- */
.clip-dialog {
  width: min(480px, calc(100vw - 2rem));
}

.clip-intro {
  margin: 0 0 0.8rem;
  font-size: 0.85rem;
  color: var(--_ink-muted);
}

.clip-facts {
  display: grid;
  grid-template-columns: minmax(5.5rem, auto) minmax(0, 1fr);
  gap: 0.4rem 0.9rem;
  margin: 0 0 1rem;
  font-size: 0.82rem;
}

.clip-facts dt {
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  font-weight: 700;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--_ink-muted);
  padding-top: 0.15rem;
}

.clip-facts dd {
  margin: 0;
  line-height: 1.45;
}

.clip-actions {
  display: flex;
  justify-content: flex-end;
}

.display-tools {
  display: flex;
  align-items: center;
}

.display-tools .ctrl-btn {
  padding: 0 0.4rem;
  min-width: 2.75rem;
  justify-content: center;
}

.display-tools .ctrl-btn[aria-pressed="true"] {
  color: var(--_ink);
  text-decoration: underline;
  text-decoration-color: var(--_accent);
  text-underline-offset: 0.3em;
  background: transparent;
}

.ctrl-btn, .speed-btn, .ctrl-select, .dvr-live-btn, .dialog-close {
  min-block-size: 2.75rem;
}

.ctrl-label, .ctrl-select, .speed-btn, .dvr-live-btn, .time-label,
.font-size-val, .hud-heading, .viewer-count, .status-badge, .cap-pill,
.health-line, .stream-sub, .masked-notice, .exit-chip, .exits-label {
  font-size: 0.8125rem;
}

[data-el="pause-btn"]:not([aria-pressed=true]),
[data-el="replay-toggle"] {
  color: var(--_warn);
  font-weight: bold;
}

.actions-bar, .topbar-meta {
  min-width: 0;
}

.dvr-live-btn[data-live="true"] ~ .time-label {
  display: none;
}

.actions-bar:not(:has(> :not([hidden]))) {
  display: none;
}

.clip-feedback {
  white-space: normal;
  overflow-wrap: anywhere;
}

[data-el="room-content"] {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem 0.65rem;
  align-items: baseline;
}

.room-name {
  font-family: var(--_font-mono);
  font-size: 0.875rem;
}

@media (max-height: 600px) {
  .vitals {
    padding-block: 0.35rem;
  }
}

@media (pointer: coarse) {
  .play-cta, .jump-btn, .catchup-btn, .quick-speak-btn {
    min-block-size: 2.75rem;
  }
  .scrubber {
    block-size: 2.75rem;
  }
  .clip-feedback a {
    display: inline-flex;
    align-items: center;
    min-block-size: 2.75rem;
  }
}

/* Forced colors drop the backgrounds that sliders, meters and pressed buttons are drawn with. */
@media (forced-colors: active) {
  .ctrl-btn, .dvr-live-btn {
    border: 1px solid ButtonText;
  }
  .ctrl-btn[aria-pressed="true"], .speed-btn[aria-pressed="true"] {
    forced-color-adjust: none;
    background: Highlight !important;
    color: HighlightText !important;
  }
  .vital-track {
    forced-color-adjust: none;
    background: Canvas;
    border: 1px solid CanvasText;
    mask-image: none;
  }
  .vital-fill[data-kind] {
    background: Highlight;
  }
  .scrubber {
    forced-color-adjust: none;
    --slider-track-size: 8px;
    --slider-track-color: Canvas;
    --slider-fill-color: Highlight;
    --slider-thumb-color: ButtonText;
  }
  .scrubber::-webkit-slider-runnable-track {
    box-shadow: 0 0 0 1px CanvasText;
  }
  .scrubber::-moz-range-track {
    box-shadow: 0 0 0 1px CanvasText;
  }
}

/* Wide players: one scrollable character and combat pane beside the transcript.
   The column is sized by the pane, so it disappears when nothing is available. */
@container (min-width: 880px) {
  .stage {
    grid-template-columns: minmax(0, 1fr) auto;
    grid-template-rows: minmax(0, 1fr) auto;
    grid-template-areas: "log info" "vitals vitals";
  }
  .hud {
    grid-area: info;
    display: block;
    width: clamp(240px, 24cqi, 288px);
    min-height: 0;
    overflow-y: auto;
    padding: 1.25rem 1.5rem;
    background: var(--_surface);
    border-left: 1px solid var(--_border);
    line-height: 1.7;
  }
  .hud-summary,
  .hud-details {
    display: block;
    max-height: none;
    overflow: visible;
    padding: 0;
    background: none;
    border: 0;
  }
  .hud-primary {
    font-size: 1.15rem;
  }
  .hud-section:not([hidden]) ~ .hud-section,
  .hud-summary:has(> :not([hidden])) + .hud-details {
    margin-top: 1rem;
    padding-top: 1rem;
    border-top: 1px solid var(--_border);
  }
}

@container (max-width: 620px) {
  .vitals {
    flex-wrap: nowrap;
    gap: 0.75rem;
    padding-block: 0.55rem;
  }
  .vital-row {
    flex: 1 1 0;
    flex-direction: column;
    align-items: stretch;
    gap: 0.2rem;
  }
  .vital-label-row {
    font-size: 0.8125rem;
  }
  .vital-track {
    width: 100%;
    height: 7px;
  }
  .topbar-meta {
    flex: 1 1 9rem;
    gap: 0 0.6rem;
  }
  .topbar {
    gap: 0.2rem 0.5rem;
  }
  .ctrl-select {
    field-sizing: content;
    max-width: 9.5rem;
  }
  .a11y-bar {
    gap: 0.35rem;
    min-width: 0;
  }
  .ctrl-btn {
    padding-inline: 0.35rem;
  }
}

/* Narrow layouts: intrinsic heights, page-level scrolling, collapsible details.
   The terminal keeps its own bounded scroll region instead of competing with page scroll.
   Must stay last: these selectors rely on source order to override the base rules. */
@container (max-width: 780px) {
  .player {
    height: auto;
    min-height: 0;
  }
  .stage {
    grid-template-rows: auto auto auto auto;
    overflow: visible;
  }
  .terminal-wrap {
    min-height: 220px;
    height: clamp(220px, 55dvh, 38rem);
  }
  .terminal-scroll {
    max-height: 100%;
  }
  .hud-details,
  .trace-feed {
    overflow-y: visible;
    max-height: none;
  }
}
`;

export const TEMPLATE_HTML = `
<style>${STYLES}</style>
<div class="player">
  <header class="topbar" part="header">
    <span class="status-badge" data-el="status-badge" data-state="idle">
      <span class="status-dot" aria-hidden="true"></span>
      <span data-el="status-text">Idle</span>
    </span>
    <div class="title-block">
      <h2 class="stream-title" data-el="title">Waiting for broadcast</h2>
      <p class="stream-sub" data-el="subtitle">Select a live stream or load a .mcast replay</p>
    </div>
    <div class="topbar-meta">
      <span class="cap-pill" data-el="cap-pill" hidden></span>
      <span class="viewer-count" data-el="viewers" hidden>0 watching</span>
      <a class="play-cta" data-el="play-cta" part="play-button" target="_blank" rel="noopener noreferrer" hidden>Play Now</a>
    </div>
    <div class="display-tools">
      <button type="button" class="ctrl-btn" data-el="hud-btn" aria-controls="mc-hud mc-vitals" aria-pressed="true" title="Show or hide character, combat and vitals" aria-label="HUD · Character, combat, vitals, location and AI trace">HUD</button>
      <button type="button" class="ctrl-btn" data-el="reading-btn" aria-label="Aa · Reading settings" aria-haspopup="dialog">Aa</button>
      <button type="button" class="ctrl-btn" data-el="keys-btn" aria-haspopup="dialog" title="Keyboard shortcuts and spoken status (Alt+/)">Keys</button>
    </div>
    <p class="health-line" data-el="health" hidden></p>
  </header>

  <p class="sr-only" id="mc-scroll-hint">Scrollable region. Press Tab or Shift+Tab to move on or back, or Escape to jump to nearby controls.</p>

  <div class="stage">
    <section class="terminal-wrap" part="terminal" aria-label="Terminal output">
      <div class="terminal-scroll" data-el="terminal" role="log" tabindex="0" aria-label="Live MUD terminal output" aria-describedby="mc-scroll-hint" aria-live="off">
        <div class="term-empty">No broadcast connected.</div>
      </div>
      <button type="button" class="catchup-btn" data-el="catchup-btn" hidden>0 unread lines — Catch up (Alt+C)</button>
      <button type="button" class="jump-btn" data-el="jump-btn" hidden>↓ Jump to live</button>
      <div class="blackout-overlay" data-el="blackout" tabindex="-1" hidden>
        <span class="blackout-tag">Privacy Blackout</span>
        <h3 class="blackout-title">Broadcast Blacked Out</h3>
        <p class="blackout-desc">The broadcaster temporarily masked terminal output and GMCP state. The stream remains connected.</p>
      </div>
    </section>

    <aside id="mc-hud" data-el="hud" class="hud" part="hud" aria-label="Stream HUD">
      <div class="hud-summary">
        <div class="hud-section" data-el="character-section" hidden>
          <h3 class="hud-heading">Character</h3>
          <p class="hud-primary" data-el="character-name" hidden></p>
          <p class="hud-secondary" data-el="character-detail" hidden></p>
        </div>
        <div class="hud-section" data-el="combat-section" hidden>
          <h3 class="hud-heading">Opponent</h3>
          <p class="hud-primary" data-el="combat-target"></p>
          <p class="hud-secondary" data-el="combat-condition" hidden></p>
        </div>
      </div>

      <div class="hud-details">
        <details class="hud-section" data-el="location-section" hidden>
          <summary class="hud-heading">Location <span class="hud-chevron" aria-hidden="true"></span></summary>
          <div data-el="room-content"></div>
        </details>

        <details class="hud-section agent-section" data-el="agent-section" hidden>
          <summary class="hud-heading">AI Decision Trace <span class="hud-chevron" aria-hidden="true"></span></summary>
          <div class="agent-meta-card" data-el="agent-meta" hidden>
            <div class="agent-name-row">
              <span class="agent-name" data-el="agent-name"></span>
              <span class="agent-model" data-el="agent-model"></span>
            </div>
            <p class="agent-goal" data-el="agent-goal" hidden></p>
          </div>
          <div class="trace-feed" data-el="trace-feed" role="region" aria-label="AI decision trace (scrollable)" tabindex="0" aria-describedby="mc-scroll-hint"></div>
        </details>
      </div>
    </aside>

    <!-- Must directly follow the HUD: the HUD button hides both (.hud[hidden] + .vitals). -->
    <section id="mc-vitals" class="vitals" part="vitals" data-el="vitals-section" aria-label="Vitals" hidden>
      <div class="vital-row" data-el="hp-row">
        <div class="vital-label-row"><span class="vital-name">HP</span><span class="vital-val" data-el="hp-val">—</span></div>
        <div class="vital-track" role="progressbar" aria-label="Hit points" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0" aria-valuetext="No data" data-el="hp-progress"><div class="vital-fill" data-kind="hp" data-el="hp-bar"></div></div>
      </div>
      <div class="vital-row" data-el="mana-row">
        <div class="vital-label-row"><span class="vital-name">MP</span><span class="vital-val" data-el="mana-val">—</span></div>
        <div class="vital-track" role="progressbar" aria-label="Mana" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0" aria-valuetext="No data" data-el="mana-progress"><div class="vital-fill" data-kind="mana" data-el="mana-bar"></div></div>
      </div>
      <div class="vital-row" data-el="mv-row">
        <div class="vital-label-row"><span class="vital-name">MV</span><span class="vital-val" data-el="mv-val">—</span></div>
        <div class="vital-track" role="progressbar" aria-label="Move points" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0" aria-valuetext="No data" data-el="mv-progress"><div class="vital-fill" data-kind="mv" data-el="mv-bar"></div></div>
      </div>
    </section>
  </div>

  <footer class="controls" part="controls">
    <div class="dvr-bar" data-el="dvr-bar" hidden>
      <button type="button" class="dvr-live-btn" data-el="dvr-live-btn" data-live="true" aria-label="Jump to live edge">
        <span class="dvr-dot" aria-hidden="true"></span>
        <span data-el="dvr-live-label">LIVE</span>
      </button>
      <input type="range" class="scrubber" data-el="dvr-scrubber" min="0" max="0" value="0" aria-label="Live DVR timeline" aria-valuetext="Live edge" />
      <span class="time-label" data-el="dvr-offset">LIVE</span>
    </div>

    <div class="replay-bar" data-el="replay-bar" hidden>
      <button type="button" class="ctrl-btn" data-el="replay-toggle">Play</button>
      <button type="button" class="ctrl-btn" data-el="replay-stop">Reset</button>
      <div class="speed-group" role="group" aria-label="Replay speed">
        <button type="button" class="speed-btn" data-speed="1" aria-pressed="true">1x</button>
        <button type="button" class="speed-btn" data-speed="2" aria-pressed="false">2x</button>
        <button type="button" class="speed-btn" data-speed="4" aria-pressed="false">4x</button>
      </div>
      <input type="range" class="scrubber" data-el="scrubber" min="0" max="0" value="0" aria-label="Replay timeline" />
      <span class="time-label" data-el="time-label">00:00 / 00:00</span>
    </div>

    <div class="a11y-bar" role="group" aria-label="Accessibility controls">
      <button type="button" class="ctrl-btn" data-el="pause-btn" aria-pressed="false" title="Pause or resume feed (Alt+P)">Pause</button>
      <label class="ctrl-label">
        <span>Speech</span>
        <select class="ctrl-select" data-el="speech-mode" aria-label="Screen-reader speech mode">
          <option value="off">Off</option>
          <option value="highlights">Rooms &amp; Highlights</option>
          <option value="all">All lines</option>
        </select>
      </label>
    </div>

    <div class="actions-bar">
      <span class="clip-feedback" data-el="clip-feedback" hidden></span>
      <button type="button" class="ctrl-btn" data-el="save-clip-btn" disabled hidden>Save Clip</button>
      <a class="ctrl-btn" data-el="clip-link" aria-disabled="true" download hidden>Download .mcast</a>
      <button type="button" class="ctrl-btn" data-el="load-file-btn">Load .mcast file</button>
      <input type="file" class="file-input-hidden" hidden aria-label="Load local .mcast replay" data-el="file-input" accept=".mcast,.ndjson,.json,text/plain" />
    </div>
  </footer>

  <dialog class="keys-dialog" data-el="reading-dialog" aria-labelledby="mc-reading-title">
    <div class="dialog-inner">
      <div class="dialog-header">
        <h3 class="dialog-title" id="mc-reading-title">Reading settings</h3>
        <button type="button" class="dialog-close" data-el="reading-close">Close</button>
      </div>
      <div class="a11y-bar">
        <div class="font-size-group" role="group" aria-label="Terminal font size">
          <button type="button" class="ctrl-btn" data-el="font-dec" aria-label="A- (decrease terminal font size)" title="Decrease terminal font size">A-</button>
          <span class="font-size-val" data-el="font-size-val" aria-live="off">${DEFAULT_FONT_SIZE}px</span>
          <button type="button" class="ctrl-btn" data-el="font-inc" aria-label="A+ (increase terminal font size)" title="Increase terminal font size">A+</button>
        </div>
        <button type="button" class="ctrl-btn" data-el="spacing-btn" aria-pressed="false" title="Toggle line spacing">Spacing: Compact</button>
      </div>
    </div>
  </dialog>

  <dialog class="keys-dialog" data-el="keys-dialog" aria-labelledby="mc-keys-title">
    <div class="dialog-inner">
      <div class="dialog-header">
        <h3 class="dialog-title" id="mc-keys-title">Keyboard Shortcuts &amp; Audio</h3>
        <button type="button" class="dialog-close" data-el="keys-close" aria-label="Close shortcuts dialog">Close</button>
      </div>
      <table class="shortcuts-table">
        <thead>
          <tr><th scope="col">Shortcut</th><th scope="col">Action</th></tr>
        </thead>
        <tbody>
          <tr><td><kbd>Alt+P</kbd></td><td data-el="pause-help">Pause / resume live feed (buffers unread lines)</td></tr>
          <tr><td><kbd>Alt+C</kbd></td><td data-el="catchup-help">Catch up and jump to live</td></tr>
          <tr><td><kbd>Alt+V</kbd></td><td>Speak current vitals (HP, Mana, Move) and opponent</td></tr>
          <tr><td><kbd>Alt+R</kbd></td><td>Speak current room, zone, and exits</td></tr>
          <tr><td><kbd>Alt+A</kbd></td><td>Speak latest AI agent decision trace</td></tr>
          <tr><td><kbd>Alt+L</kbd></td><td>Focus the terminal log</td></tr>
          <tr><td><kbd>Esc</kbd> / <kbd>Tab</kbd> / <kbd>Shift+Tab</kbd></td><td>Leave the terminal or AI trace scroll region</td></tr>
          <tr><td><kbd>Alt+/</kbd></td><td>Open / close this shortcuts dialog</td></tr>
        </tbody>
      </table>
      <div class="quick-speak-row" role="group" aria-label="Spoken status queries">
        <button type="button" class="quick-speak-btn" data-el="speak-vitals-btn">Speak Vitals</button>
        <button type="button" class="quick-speak-btn" data-el="speak-room-btn">Speak Room</button>
        <button type="button" class="quick-speak-btn" data-el="speak-agent-btn">Speak AI</button>
      </div>
    </div>
  </dialog>

  <dialog class="keys-dialog clip-dialog" data-el="clip-dialog" aria-labelledby="mc-clip-title">
    <div class="dialog-inner">
      <div class="dialog-header">
        <h3 class="dialog-title" id="mc-clip-title">Save Clip</h3>
        <button type="button" class="dialog-close" data-el="clip-cancel" aria-label="Cancel clip save">Cancel</button>
      </div>
      <p class="clip-intro">Review what saving publishes before you confirm.</p>
      <dl class="clip-facts">
        <dt>Stream</dt>
        <dd data-el="clip-fact-stream">—</dd>
        <dt>Stored on</dt>
        <dd data-el="clip-fact-host">—</dd>
        <dt>What is published</dt>
        <dd data-el="clip-fact-window">—</dd>
        <dt>Your player's buffer</dt>
        <dd data-el="clip-fact-range">—</dd>
        <dt>Visibility</dt>
        <dd data-el="clip-fact-visibility">—</dd>
      </dl>
      <div class="clip-actions">
        <button type="button" class="play-cta" data-el="clip-confirm">Save Clip</button>
      </div>
    </div>
  </dialog>
  <!-- Keep the live-region history after the playable transcript in browse order. -->
  <div class="sr-only" data-el="sr-polite" aria-live="polite" aria-atomic="false"></div>
  <div class="sr-only" data-el="sr-assertive" aria-live="assertive" aria-atomic="true"></div>
  <!-- Dedicated safety/connectivity region: independent of narration speech mode. -->
  <div class="sr-only" data-el="sr-safety" role="alert" aria-live="assertive" aria-atomic="true"></div>
</div>
`;

// Built lazily so the module can be imported outside a browser (tests, SSR)
// while preserving the zero-build single-file ES module.
function buildTemplate() {
  const tpl = document.createElement("template");
  tpl.innerHTML = TEMPLATE_HTML;
  return tpl;
}

function formatDuration(ms) {
  const totalSec = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  const min = Math.floor(totalSec / 60);
  const sec = totalSec % 60;
  return `${String(min).padStart(2, "0")}:${String(sec).padStart(2, "0")}`;
}

/**
 * Formats the actual buffered time range disclosed before saving a clip,
 * e.g. "14:02:11 – 14:07:45 local time (5:34 of buffered live feed)".
 */
export function formatClipTimeRange(startMs, endMs) {
  const start = Number(startMs);
  const end = Number(endMs);
  if (!Number.isFinite(start) || !Number.isFinite(end)) {
    return "Unavailable";
  }
  const clock = (t) => {
    const d = new Date(t);
    const p = (n) => String(n).padStart(2, "0");
    return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
  };
  const dur = formatClipDuration(Math.max(0, end - start));
  return `${clock(start)} – ${clock(end)} local time (${dur} of buffered live feed)`;
}

/** Host of the hub that will store the clip, for the consent dialog. */
export function clipHostLabel(hubUrl) {
  const raw = String(hubUrl ?? "");
  try {
    return new URL(raw).host || raw;
  } catch {
    return raw;
  }
}

/**
 * What a saved clip contains. The window is the hub's, not the player's: the
 * player cannot read the hub's retention setting, so it states the rule the
 * broadcaster chose (full retention or a recent window) and who sets the
 * length, instead of presenting its own buffer as the clip's range.
 */
export function clipWindowRule(allowVod) {
  return allowVod
    ? "Everything the hub holds of this broadcast so far — not only what this player is showing."
    : "The most recent part of the stream, cut from the hub's own recording. The hub operator sets how far back it goes (about a minute on a default hub), so it can include output that has already left this player.";
}

/**
 * What saving a clip publishes, by the stream's visibility. A clip inherits
 * its stream's visibility: an unlisted stream's clip is never placed on the
 * hub's clip list, so the public-clip promise must not be made for it.
 */
export function clipVisibilityRule(visibility) {
  return visibility === "unlisted"
    ? "Unlisted, like the stream: anyone with the clip's link can watch or download it, but it is not listed on the hub's Clips page. Anyone you share the link with can pass it on."
    : "Saved clips are public: they are listed on the hub's Clips page, and anyone can watch or download them.";
}

/** "Clip saved (1:00 published)": what the hub says it stored, when it says. */
export function clipSavedLabel(data) {
  const ms = Number(data?.record?.duration_ms);
  return Number.isFinite(ms) && ms > 0 ? `Clip saved (${formatClipDuration(ms)} published)` : "Clip saved";
}

/**
 * The link to a clip the hub says it saved, bound to the hub the viewer
 * consented to. The consent dialog disclosed one hub by host, so that is the
 * only place the "Open" link, the clipboard write and the host page's
 * `abs_clip_url` may point: the hub's `clip_url` is honoured only when it
 * resolves to the consented hub's origin (a cross-origin, scheme-downgraded
 * or non-http(s) URL is not), and otherwise the link is built from `clip_id`
 * on that hub. Nothing is invented when the hub gives neither.
 *
 * @param {unknown} data the hub's JSON response
 * @param {string} hubUrl the consented hub base URL
 * @returns {string} absolute http(s) URL, or ""
 */
export function clipLinkFor(data, hubUrl) {
  const base = safeHttpUrl(hubUrl);
  if (!base || !data || typeof data !== "object") return "";
  let origin;
  try {
    origin = new URL(base).origin;
  } catch {
    return "";
  }
  const onConsentedHub = (raw) => {
    if (typeof raw !== "string" || !raw.trim()) return "";
    try {
      const abs = new URL(raw, base);
      return abs.origin === origin && (abs.protocol === "http:" || abs.protocol === "https:") ? abs.href : "";
    } catch {
      return "";
    }
  };
  const fromURL = onConsentedHub(data.clip_url);
  if (fromURL) return fromURL;
  const id = typeof data.clip_id === "string" ? data.clip_id.trim() : "";
  return id ? onConsentedHub(`${base.replace(/\/+$/, "")}/clip/${encodeURIComponent(id)}`) : "";
}

function readStorage(key) {
  try {
    return typeof localStorage !== "undefined" ? localStorage.getItem(key) : null;
  } catch {
    return null;
  }
}

function writeStorage(key, value) {
  try {
    if (typeof localStorage !== "undefined") {
      localStorage.setItem(key, String(value));
    }
  } catch {
    // Ignore storage errors in private contexts.
  }
}

function countLinesInChunk(text) {
  const s = String(text ?? "");
  if (!s) return 0;
  const matches = s.match(/\n/g);
  return matches ? matches.length : 1;
}

// Base fallback lets the class be imported outside a browser (tests, SSR);
// instances still require a real DOM with customElements.
const BaseHTMLElement = typeof HTMLElement !== "undefined" ? HTMLElement : class {};

export class MUDcastPlayer extends BaseHTMLElement {
  // "external-clip-controls" is observed so a host that takes over the clip
  // controls withdraws a consent already under review (see _updateClipLink).
  static observedAttributes = ["stream-id", "hub-url", "theme", "external-clip-controls"];

  constructor() {
    super();
    this.attachShadow({ mode: "open" });
    this.shadowRoot.appendChild(buildTemplate().content.cloneNode(true));

    this._els = {};
    for (const node of this.shadowRoot.querySelectorAll("[data-el]")) {
      this._els[node.dataset.el] = node;
    }

    this._client = null;
    this._replayer = null;
    this._mode = "idle"; // "idle" | "live" | "replay"
    this._synthetic = false; // this load is a scripted demo, not a broadcast
    this._meta = null;
    this._visibility = "public";
    this._mask = "none";
    this._effectiveDelaySec = null;
    this._gmcp = {};
    // Combat is transient: set only from frames seen arriving, never from a snapshot.
    this._combat = null;
    this._lastActivityAt = null;
    this._watchingSince = null;
    this._healthTimer = null;
    this._agentTrace = [];
    this._autoScroll = true;
    this._termLineCount = 0;
    this._sgr = []; // SGR sequences in force at the end of the transcript
    this._openLine = null; // raw text and starting SGR of the unfinished line
    this._activeStreamId = "";
    this._activeHubUrl = "";

    this._paused = false;
    this._pausedBuffer = [];
    this._pausedUnreadLines = 0;
    this._lastAnnouncedRoom = null;
    this._lastAnnouncedCombat = null; // opponent last spoken in highlights mode
    this._replayEndSpoken = false;
    this._sliderTextAt = new Map(); // slider -> when its spoken text last changed
    this._assertiveTimer = null;
    this._speechQueue = new Map(); // "All lines" text waiting to be spoken -> times seen
    this._speechSkipped = 0;
    this._speechTimer = null; // set while the previous batch is being read
    this._promptTimer = null;
    this._spokenPrompt = null; // { el, text } of an unfinished line already spoken
    this._openDialogs = []; // most recently opened last

    this._dvr = new LiveDvrBuffer({ maxFrames: MAX_DVR_FRAMES, maxLines: MAX_LINES });
    this._dvrPinned = true;
    this._dvrIndex = 0;
    this._liveState = "idle";
    this._clipFeedbackTimer = null;
    this._savingClip = false;
    // Clip consent is bound to one watch context. The generation advances on
    // every context change (another stream, a replay, a disconnect), so a
    // dialog reviewed for one stream can never authorise publishing another.
    this._liveGeneration = 0;
    this._clipConsent = null; // facts the user is reviewing right now
    this._clipSave = null; // { streamId, generation, controller } while a save is in flight
    this._clipFocusParked = false; // focus moved to the terminal while a confirmed save runs
    this._blackoutFocusStolen = false;
    this._safetyTimer = null;
    this._lastStatusState = "";

    const savedSpeech = readStorage(STORAGE_SPEECH_MODE_KEY);
    this._speechMode = savedSpeech === "all" || savedSpeech === "highlights" ? savedSpeech : "off";

    const savedFontSize = Number(readStorage(STORAGE_FONT_SIZE_KEY) || DEFAULT_FONT_SIZE);
    this._fontSize = Number.isFinite(savedFontSize)
      ? Math.max(MIN_FONT_SIZE, Math.min(MAX_FONT_SIZE, Math.round(savedFontSize)))
      : DEFAULT_FONT_SIZE;

    const savedSpacing = readStorage(STORAGE_LINE_SPACING_KEY);
    this._lineSpacing = savedSpacing === "relaxed" ? "relaxed" : "compact";

    this._onDocumentKeyDown = this._handleKeyDown.bind(this);

    this._applySpeechMode(this._speechMode, false);
    this._applyFontSize(this._fontSize, false);
    this._applyLineSpacing(this._lineSpacing, false);
    this._bindEvents();
    this._trackDialogsForSpeech();
  }

  get streamId() {
    return this.getAttribute("stream-id") || "";
  }
  set streamId(v) {
    if (v) this.setAttribute("stream-id", v);
    else this.removeAttribute("stream-id");
  }

  get hubUrl() {
    return this.getAttribute("hub-url") || (typeof window !== "undefined" ? window.location.origin : "");
  }
  set hubUrl(v) {
    if (v) this.setAttribute("hub-url", v);
    else this.removeAttribute("hub-url");
  }

  get theme() {
    return this.getAttribute("theme") || "dark";
  }
  set theme(v) {
    const normalized = v === "paperback" || v === "high-contrast" || v === "light" ? v : "dark";
    this.setAttribute("theme", normalized);
  }

  focusTerminal() {
    this._els.terminal.focus();
  }

  connectedCallback() {
    if (!this.hasAttribute("theme")) {
      const mq = (q) =>
        typeof window !== "undefined" &&
        typeof window.matchMedia === "function" &&
        window.matchMedia(q).matches;
      const theme = mq("(prefers-contrast: more)")
        ? "high-contrast"
        : mq("(prefers-color-scheme: light)")
          ? "light"
          : "dark";
      this.setAttribute("theme", theme);
    }
    // A host supplying its own clip controls also supplies the replay file picker.
    this._applyExternalClipControls();
    if (typeof document !== "undefined") {
      document.addEventListener("keydown", this._onDocumentKeyDown);
    }
    // A host can hide the player with a dialog open (history navigation). An
    // unrendered modal would still make the whole page inert, so close it.
    if (typeof ResizeObserver === "function") {
      this._visibilityObserver = new ResizeObserver(() => {
        if (this._isRendered()) return;
        for (const dialog of this.shadowRoot.querySelectorAll("dialog[open]")) dialog.close();
      });
      this._visibilityObserver.observe(this);
    }
    if (this.streamId && !this._client && !this._replayer) {
      this.loadStream(this.streamId, this.hubUrl);
    }
  }

  disconnectedCallback() {
    if (typeof document !== "undefined") {
      document.removeEventListener("keydown", this._onDocumentKeyDown);
    }
    this._visibilityObserver?.disconnect();
    if (this._assertiveTimer !== null) {
      clearTimeout(this._assertiveTimer);
      this._assertiveTimer = null;
    }
    if (this._clipFeedbackTimer !== null) {
      clearTimeout(this._clipFeedbackTimer);
      this._clipFeedbackTimer = null;
    }
    if (this._safetyTimer !== null) {
      clearTimeout(this._safetyTimer);
      this._safetyTimer = null;
    }
    this.disconnect();
  }

  attributeChangedCallback(name, oldValue, newValue) {
    if (oldValue === newValue) return;
    if (name === "external-clip-controls") {
      this._applyExternalClipControls();
      return;
    }
    if ((name === "stream-id" || name === "hub-url") && this.isConnected && this.streamId) {
      if (newValue !== this._activeStreamId || name === "hub-url") {
        this.loadStream(this.streamId, this.hubUrl);
      }
    }
  }

  _bindEvents() {
    const term = this._els.terminal;
    term.addEventListener("scroll", () => {
      const distance = term.scrollHeight - term.scrollTop - term.clientHeight;
      this._autoScroll = distance <= 48;
      this._keepingFocus(() => {
        this._els["jump-btn"].hidden = this._paused || this._autoScroll;
      });
    });

    const agentSummary = this.shadowRoot.querySelector(".agent-section > summary");
    const escapeTargets = [
      [term, [this._els["pause-btn"], this._els["replay-toggle"], this._els["keys-btn"]]],
      [this._els["trace-feed"], [agentSummary]],
    ];
    for (const [region, targets] of escapeTargets) {
      region.addEventListener("keydown", (e) => {
        if (e.key !== "Escape" || e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey) return;
        const next = targets.find((el) => el && !el.disabled && el.checkVisibility?.() !== false);
        if (!next) return;
        e.preventDefault();
        e.stopPropagation();
        next.focus();
      });
    }

    this._els["jump-btn"].addEventListener("click", () => {
      this._catchUp();
    });

    this._els["catchup-btn"].addEventListener("click", () => {
      this._catchUp();
    });

    this._els["pause-btn"].addEventListener("click", () => {
      this._togglePause();
    });

    this._els["speech-mode"].addEventListener("change", (e) => {
      this._applySpeechMode(e.target.value, true);
    });

    this._els["hud-btn"].addEventListener("click", () => {
      const hud = this._els.hud;
      hud.hidden = !hud.hidden;
      this._els["hud-btn"].setAttribute("aria-pressed", String(!hud.hidden));
      this._renderSubtitle();
      this._maybeScrollBottom();
    });

    const reading = this._els["reading-dialog"];
    this._els["reading-btn"].addEventListener("click", () => reading.showModal());
    this._els["reading-close"].addEventListener("click", () => reading.close());
    reading.addEventListener("click", (e) => {
      if (e.target === reading) reading.close();
    });

    this._els["font-dec"].addEventListener("click", () => {
      this._applyFontSize(this._fontSize - FONT_SIZE_STEP, true);
    });

    this._els["font-inc"].addEventListener("click", () => {
      this._applyFontSize(this._fontSize + FONT_SIZE_STEP, true);
    });

    this._els["spacing-btn"].addEventListener("click", () => {
      const next = this._lineSpacing === "relaxed" ? "compact" : "relaxed";
      this._applyLineSpacing(next, true);
    });

    this._els["keys-btn"].addEventListener("click", () => {
      this._toggleKeysDialog();
    });

    this._els["keys-close"].addEventListener("click", () => {
      this._closeKeysDialog();
    });

    this._els["keys-dialog"].addEventListener("click", (e) => {
      if (e.target === this._els["keys-dialog"]) {
        this._closeKeysDialog();
      }
    });

    this._els["speak-vitals-btn"].addEventListener("click", () => {
      this._speakVitals();
    });

    this._els["speak-room-btn"].addEventListener("click", () => {
      this._speakRoom();
    });

    this._els["speak-agent-btn"].addEventListener("click", () => {
      this._speakAgent();
    });

    this._els["clip-link"].addEventListener("click", (e) => {
      if (this._els["clip-link"].getAttribute("aria-disabled") === "true") {
        e.preventDefault();
      }
    });

    this._els["save-clip-btn"].addEventListener("click", () => {
      this._saveClip();
    });

    this._els["clip-confirm"].addEventListener("click", () => {
      // The consent is consumed here: the save is built from what was reviewed,
      // never from whatever stream is on screen when this fires.
      const consent = this._clipConsent;
      this._clipConsent = null;
      this._hideClipDialog({ resumeFocus: true });
      this._performClipSave(consent);
    });

    this._els["clip-cancel"].addEventListener("click", () => {
      this._closeClipDialog();
    });

    this._els["clip-dialog"].addEventListener("cancel", (e) => {
      e.preventDefault();
      this._closeClipDialog();
    });

    this._els["clip-dialog"].addEventListener("close", () => {
      // The event is queued when close() runs. If the dialog is open again by
      // the time it arrives, it belongs to an earlier close and must not touch
      // the new consent or move focus out from under the open modal.
      if (this._clipDialogOpen()) return;
      // Closed by anything other than our own paths (a host calling
      // dialog.close()): the consent goes with it.
      if (this._clipConsent) {
        const consent = this._clipConsent;
        this._clipConsent = null;
        this._emitClipSaveCancelled(consent.streamId, "user", "consent");
      }
      this._clipFocusAfterClose({ deferred: true });
    });

    this._els["dvr-live-btn"].addEventListener("click", () => {
      this._catchUp(); // also shows what arrived while paused
    });

    this._els["dvr-scrubber"].addEventListener("input", (e) => {
      const target = Number(e.target.value);
      this._syncSliderVars(e.target);
      this._sliderTextAt.delete(e.target);
      this._seekDvr(target);
    });

    this._els["load-file-btn"].addEventListener("click", () => {
      this._els["file-input"].click();
    });

    this._els["file-input"].addEventListener("change", async (e) => {
      const file = e.target.files?.[0];
      if (!file) return;
      try {
        const text = await file.text();
        this.loadMcast(text);
      } catch (err) {
        this._showTerminalMessage(`Failed to load .mcast file: ${err.message}`);
      } finally {
        e.target.value = "";
      }
    });

    this._els["replay-toggle"].addEventListener("click", () => {
      if (this._replayer) this._togglePause();
    });

    this._els["replay-stop"].addEventListener("click", () => {
      if (!this._replayer) return;
      this._replayer.stop();
      this._els["replay-toggle"].textContent = "Play";
      this._announceAssertive("Replay reset to the start");
    });

    for (const btn of this.shadowRoot.querySelectorAll(".speed-btn")) {
      btn.addEventListener("click", () => {
        if (!this._replayer) return;
        const speed = Number(btn.dataset.speed) || 1;
        this._replayer.setSpeed(speed);
        for (const other of this.shadowRoot.querySelectorAll(".speed-btn")) {
          other.setAttribute("aria-pressed", String(other === btn));
        }
      });
    }

    this._els.scrubber.addEventListener("input", (e) => {
      this._syncSliderVars(e.target);
      if (!this._replayer) return;
      this._sliderTextAt.delete(e.target);
      this._replayer.seek(Number(e.target.value));
    });

    // The slider counts frames, and many share a timestamp: a native arrow press
    // could move without changing the time. Step by time instead.
    this._els.scrubber.addEventListener("keydown", (e) => {
      const direction = { ArrowRight: 1, ArrowUp: 1, ArrowLeft: -1, ArrowDown: -1 }[e.key];
      if (!direction || !this._replayer || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
      e.preventDefault();
      this._sliderTextAt.delete(e.target);
      this._replayer.seek(replayStepIndex(this._replayer, direction * REPLAY_STEP_MS));
    });
  }

  // `hold` marks text that playback keeps changing: see SLIDER_TEXT_GAP_MS.
  _setSliderText(slider, text, { hold = false } = {}) {
    if (slider.getAttribute("aria-valuetext") === text) return;
    const last = this._sliderTextAt.get(slider) ?? -Infinity;
    if (hold && this.shadowRoot.activeElement === slider && Date.now() - last < SLIDER_TEXT_GAP_MS) return;
    slider.setAttribute("aria-valuetext", text);
    this._sliderTextAt.set(slider, Date.now());
  }

  _renderReplayTime() {
    const { elapsedMs, durationMs, playing } = this._replayer;
    this._els["time-label"].textContent = `${formatDuration(elapsedMs)} / ${formatDuration(durationMs)}`;
    this._setSliderText(
      this._els.scrubber,
      `${formatSpokenDuration(elapsedMs)} of ${formatSpokenDuration(durationMs)}`,
      { hold: playing }
    );
  }

  _syncSliderVars(slider) {
    if (!slider) return;
    slider.style.setProperty("--attr-min", slider.min || "0");
    slider.style.setProperty("--attr-max", slider.max || "1");
    slider.style.setProperty("--control-value", slider.value || "0");
  }

  // False when the host page has hidden the player or one of its ancestors.
  _isRendered() {
    return this.checkVisibility?.({ visibilityProperty: true }) !== false;
  }

  // Runs an update that may hide the Catch up or Jump button, then moves focus
  // somewhere visible if the focused one went away.
  _keepingFocus(update) {
    const focused = this.shadowRoot.activeElement;
    update();
    const { "catchup-btn": catchUp, "jump-btn": jump, blackout, terminal } = this._els;
    if ((focused !== catchUp && focused !== jump) || !focused.hidden) return;
    const next = !catchUp.hidden ? catchUp : !blackout.hidden ? blackout : terminal;
    next.focus({ preventScroll: true });
  }

  _shouldHandleShortcut(e) {
    if (!e.altKey || e.ctrlKey || e.metaKey || !this._isRendered()) return false;
    if (isTextEntry(e.composedPath?.()[0] ?? e.target)) return false;
    const allPlayers = typeof document !== "undefined" ? document.querySelectorAll("mudcast-player") : [];
    if (allPlayers.length > 1) {
      const active = document.activeElement;
      if (active !== this && !this.contains(active) && !this.shadowRoot.activeElement) {
        return false;
      }
    }
    return true;
  }

  _handleKeyDown(e) {
    if (!this._shouldHandleShortcut(e)) return;
    const code = e.code || "";
    const key = String(e.key || "").toLowerCase();

    if (code === "KeyP" || key === "p") {
      e.preventDefault();
      this._togglePause();
    } else if (code === "KeyC" || key === "c") {
      e.preventDefault();
      this._catchUp();
    } else if (code === "KeyV" || key === "v") {
      e.preventDefault();
      this._speakVitals();
    } else if (code === "KeyR" || key === "r") {
      e.preventDefault();
      this._speakRoom();
    } else if (code === "KeyA" || key === "a") {
      e.preventDefault();
      this._speakAgent();
    } else if (code === "KeyL" || key === "l") {
      e.preventDefault();
      this.focusTerminal();
    } else if (code === "Slash" || key === "/") {
      e.preventDefault();
      this._toggleKeysDialog();
    }
  }

  _toggleKeysDialog() {
    const dialog = this._els["keys-dialog"];
    if (!dialog) return;
    if (dialog.open) {
      dialog.close();
    } else if (typeof dialog.showModal === "function") {
      dialog.showModal();
    } else {
      dialog.setAttribute("open", "");
    }
  }

  _closeKeysDialog() {
    const dialog = this._els["keys-dialog"];
    if (!dialog || !dialog.open) return;
    if (typeof dialog.close === "function") {
      dialog.close();
    } else {
      dialog.removeAttribute("open");
    }
  }

  _applySpeechMode(mode, persist = true) {
    const normalized = mode === "all" || mode === "highlights" ? mode : "off";
    this._speechMode = normalized;
    this._els["speech-mode"].value = normalized;
    this._clearPolite();
    if (persist) {
      writeStorage(STORAGE_SPEECH_MODE_KEY, normalized);
      const label =
        normalized === "all"
          ? "Speech mode: all lines"
          : normalized === "highlights"
            ? "Speech mode: rooms and highlights"
            : "Speech mode off";
      this._announceAssertive(label);
    }
  }

  _applyFontSize(px, persist = true) {
    const clamped = Math.max(MIN_FONT_SIZE, Math.min(MAX_FONT_SIZE, Math.round(Number(px) || DEFAULT_FONT_SIZE)));
    this._fontSize = clamped;
    this._els.terminal.style.setProperty("--_term-font-size", `${clamped}px`);
    this._els["font-size-val"].textContent = `${clamped}px`;
    // Not `disabled`: that would drop focus from the button that was just pressed.
    this._els["font-dec"].setAttribute("aria-disabled", String(clamped <= MIN_FONT_SIZE));
    this._els["font-inc"].setAttribute("aria-disabled", String(clamped >= MAX_FONT_SIZE));
    if (persist) {
      const limit = clamped <= MIN_FONT_SIZE ? ", smallest" : clamped >= MAX_FONT_SIZE ? ", largest" : "";
      this._announceAssertive(`Font size ${clamped} pixels${limit}`);
      this._maybeScrollBottom();
      writeStorage(STORAGE_FONT_SIZE_KEY, clamped);
    }
  }

  _applyLineSpacing(mode, persist = true) {
    const normalized = mode === "relaxed" ? "relaxed" : "compact";
    this._lineSpacing = normalized;
    this._els.terminal.style.setProperty("--_term-line-height", normalized === "relaxed" ? "1.75" : "1.48");
    const isRelaxed = normalized === "relaxed";
    this._els["spacing-btn"].setAttribute("aria-pressed", String(isRelaxed));
    this._els["spacing-btn"].textContent = isRelaxed ? "Spacing: Relaxed" : "Spacing: Compact";
    if (persist) {
      this._maybeScrollBottom();
      writeStorage(STORAGE_LINE_SPACING_KEY, normalized);
    }
  }

  /**
   * A modal dialog makes everything outside it inert, live regions included, so
   * the reply and safety regions move into whichever dialog is on top. Watching
   * the `open` attribute covers every way a dialog opens or closes.
   */
  _trackDialogsForSpeech() {
    const home = this._els["sr-polite"].parentNode;
    const observer = new MutationObserver((records) => {
      for (const { target } of records) {
        this._openDialogs = this._openDialogs.filter((d) => d !== target);
        if (target.open) this._openDialogs.push(target);
      }
      const host = this._openDialogs.at(-1) ?? home;
      for (const name of ["sr-assertive", "sr-safety"]) {
        const region = this._els[name];
        if (region.parentNode === host) continue;
        region.textContent = ""; // already spoken; moving it must not repeat it
        host.appendChild(region);
      }
      // Narration stays outside, unheard, so nothing may queue up behind a dialog.
      if (this._openDialogs.length > 0) this._clearPolite();
    });
    for (const name of ["reading-dialog", "keys-dialog", "clip-dialog"]) {
      observer.observe(this._els[name], { attributes: true, attributeFilter: ["open"] });
    }
  }

  _clearPolite() {
    this._clearSpeechQueue();
    this._els["sr-polite"].textContent = "";
  }

  _clearSpeechQueue() {
    clearTimeout(this._speechTimer);
    clearTimeout(this._promptTimer);
    this._speechTimer = null;
    this._promptTimer = null;
    this._speechQueue.clear();
    this._speechSkipped = 0;
  }

  /** Queues one "All lines" entry. Repeats are counted; the oldest give way when full. */
  _queueSpeech(text) {
    if (this._speechMode !== "all" || this._paused || this._mask === "blackout") return;
    if (this._openDialogs.length > 0) return;
    const clean = stripAnsi(text).replace(/\s+/g, " ").trim();
    if (!clean) return;
    const queue = this._speechQueue;
    const times = (queue.get(clean) ?? 0) + 1;
    queue.delete(clean); // re-adding moves it to the newest position
    queue.set(clean, times);
    if (queue.size > MAX_SPEECH_LINES) {
      const [oldest, dropped] = queue.entries().next().value;
      queue.delete(oldest);
      this._speechSkipped += dropped;
    }
  }

  /** Speaks the queue now, unless the previous batch is still being read. */
  _pumpSpeech() {
    if (this._speechTimer === null) this._flushSpeech();
  }

  _flushSpeech() {
    if (this._speechQueue.size === 0) return;
    const lines = [];
    const skipped = this._speechSkipped;
    if (skipped > 0) lines.push(`${skipped} line${skipped === 1 ? "" : "s"} skipped.`);
    for (const [line, times] of this._speechQueue) {
      lines.push(times > 1 ? `${line.replace(/\.$/, "")}, ${times} times` : line);
    }
    this._speechQueue.clear();
    this._speechSkipped = 0;
    this._announcePolite(...lines);
    const readingMs = lines.join(" ").length * SPEECH_MS_PER_CHAR;
    clearTimeout(this._speechTimer);
    this._speechTimer = setTimeout(() => {
      this._speechTimer = null;
      this._flushSpeech();
    }, Math.min(SPEECH_MAX_GAP_MS, Math.max(SPEECH_MIN_GAP_MS, readingMs)));
  }

  /** Text of a transcript line, minus any part already spoken as an idle prompt. */
  _unspokenText(line) {
    const text = line.textContent;
    const spoken = this._spokenPrompt?.el === line ? this._spokenPrompt.text : "";
    return text.startsWith(spoken) ? text.slice(spoken.length) : text;
  }

  /** Queues the unfinished last line, typically a prompt that ends without a newline. */
  _queuePrompt() {
    clearTimeout(this._promptTimer);
    this._promptTimer = null;
    const line = this._els.terminal.lastElementChild;
    if (line?.dataset.incomplete !== "true") return;
    this._queueSpeech(this._unspokenText(line));
    this._spokenPrompt = { el: line, text: line.textContent };
  }

  /** The stream is over: say what is left now, so nothing speaks after the ending. */
  _finishSpeech() {
    this._queuePrompt();
    this._flushSpeech();
  }

  /** Says once that a replay finished: after the last narrated lines, or as a reply when none are read. */
  _announceReplayEnd() {
    const { currentIndex, frames } = this._replayer ?? {};
    if (this._replayEndSpoken || !frames || currentIndex < frames.length) return;
    this._replayEndSpoken = true;
    const narrating = this._speechMode !== "off" && this._mask !== "blackout" && this._openDialogs.length === 0;
    if (narrating) this._announcePolite("Replay ended.");
    else this._announceAssertive("Replay ended.");
  }

  /**
   * Safety/connectivity transitions (blackout, mask, reconnect, stream end).
   * Announced on a dedicated region, independent of the narration speech mode.
   */
  _announceSafety(text) {
    const region = this._els["sr-safety"];
    if (!region) return;
    const clean = String(text ?? "").trim();
    if (!clean) return;
    if (this._safetyTimer !== null) {
      clearTimeout(this._safetyTimer);
      this._safetyTimer = null;
    }
    region.textContent = "";
    this._safetyTimer = setTimeout(() => {
      this._safetyTimer = null;
      region.textContent = clean;
    }, 30);
  }

  _clearSafety() {
    if (this._safetyTimer !== null) {
      clearTimeout(this._safetyTimer);
      this._safetyTimer = null;
    }
    const region = this._els["sr-safety"];
    if (region) region.textContent = "";
  }

  _announcePolite(...texts) {
    if (this._paused || this._speechMode === "off" || this._mask === "blackout") return;
    const region = this._els["sr-polite"];
    for (const text of texts) {
      const clean = stripAnsi(text).replace(/\s+/g, " ").trim();
      if (!clean) continue;
      const node = document.createElement("div");
      node.textContent = clean;
      region.appendChild(node);
    }
    while (region.childElementCount > MAX_SR_NODES && region.firstElementChild) {
      region.firstElementChild.remove();
    }
  }

  _clearAssertive() {
    if (this._assertiveTimer !== null) {
      clearTimeout(this._assertiveTimer);
      this._assertiveTimer = null;
    }
    const region = this._els["sr-assertive"];
    if (region) region.textContent = "";
  }

  _announceAssertive(text) {
    const clean = String(text ?? "").trim();
    if (!clean) return;
    const region = this._els["sr-assertive"];
    if (this._assertiveTimer !== null) {
      clearTimeout(this._assertiveTimer);
      this._assertiveTimer = null;
    }
    region.textContent = "";
    this._assertiveTimer = setTimeout(() => {
      this._assertiveTimer = null;
      region.textContent = clean;
    }, 20);
  }

  _speakVitals() {
    if (this._mask === "blackout") {
      this._announceAssertive("Stream is currently blacked out.");
      return;
    }
    const combat = this._visibleCombat();
    const vitals = formatVitalsSpeech(this._gmcp);
    this._announceAssertive(combat ? `${vitals} ${this._combatSpeech(combat, true)}` : vitals);
  }

  _speakRoom() {
    this._announceAssertive(formatRoomSpeech(this._gmcp, this._mask));
  }

  _speakAgent() {
    const latest = this._agentTrace.length > 0 ? [this._agentTrace[0]] : [];
    const fallbackName = this._meta?.agent?.name || this._meta?.character || "Agent";
    this._announceAssertive(formatAgentSpeech(latest, this._mask, fallbackName));
  }

  _resetPauseState() {
    this._paused = false;
    this._pausedBuffer = [];
    this._pausedUnreadLines = 0;
    this._els["pause-btn"].setAttribute("aria-pressed", "false");
    this._els["pause-btn"].textContent = "Pause";
    this._els["catchup-btn"].hidden = true;
  }

  _updateCatchUpButton() {
    this._keepingFocus(() => this._renderCatchUpButton());
  }

  _renderCatchUpButton() {
    const btn = this._els["catchup-btn"];
    if (!this._paused || this._mode !== "live") {
      btn.hidden = true;
      return;
    }
    const n = this._pausedUnreadLines;
    btn.textContent = n > 0
      ? `${n} unread line${n === 1 ? "" : "s"} — Catch up (Alt+C)`
      : "Feed paused — Catch up (Alt+C)";
    btn.hidden = false;
    this._els["jump-btn"].hidden = true;
  }

  _words() {
    return this._synthetic ? DEMO_WORDS : LIVE_WORDS;
  }

  /** Names the controls for this load. For a real broadcast these are the template's own words. */
  _applyWords() {
    const words = this._words();
    this._els.terminal.setAttribute("aria-label", words.terminal);
    this._els["jump-btn"].textContent = words.jump;
    this._els["dvr-live-btn"].setAttribute("aria-label", words.edgeName);
    this._els["dvr-scrubber"].setAttribute("aria-label", words.timeline);
    this._els["pause-help"].textContent = words.pauseHelp;
    this._els["catchup-help"].textContent = words.catchupHelp;
    this._els["dvr-bar"].toggleAttribute("data-synthetic", this._synthetic);
  }

  _togglePause() {
    if (this._mode === "replay" && this._replayer) {
      if (this._replayer.playing) {
        this._replayer.pause();
        this._els["replay-toggle"].textContent = "Play";
        this._els["pause-btn"].setAttribute("aria-pressed", "true");
        this._els["pause-btn"].textContent = "Resume";
        this._announceAssertive("Replay paused");
      } else {
        const { currentIndex, frames } = this._replayer;
        const fromStart = currentIndex === 0 || currentIndex >= frames.length;
        this._replayer.play();
        this._els["replay-toggle"].textContent = "Pause";
        this._els["pause-btn"].setAttribute("aria-pressed", "false");
        this._els["pause-btn"].textContent = "Pause";
        this._announceAssertive(fromStart ? "Replay playing from the start" : "Replay resumed");
      }
      return;
    }

    if (this._paused) {
      this._catchUp();
    } else {
      this._paused = true;
      this._pausedBuffer = [];
      this._pausedUnreadLines = 0;
      this._els["pause-btn"].setAttribute("aria-pressed", "true");
      this._els["pause-btn"].textContent = "Catch up";
      this._clearPolite();
      this._updateCatchUpButton();
      this._announceAssertive(this._words().paused);
    }
  }

  _flushPausedBuffer() {
    const items = this._pausedBuffer;
    this._pausedBuffer = [];
    this._pausedUnreadLines = 0;
    for (const item of items) {
      if (item.kind === "marker") {
        this._appendMarkerToDom(item.data);
      } else {
        this._appendOutputToDom(item.data);
      }
    }
  }

  _catchUp() {
    this._keepingFocus(() => this._resumeAtLiveEdge());
  }

  _resumeAtLiveEdge() {
    if (this._mode === "live" && !this._dvrPinned) {
      this._goLive(true);
      return;
    }
    const wasPaused = this._paused;
    const missed = this._pausedUnreadLines;
    this._paused = false;
    this._els["pause-btn"].setAttribute("aria-pressed", "false");
    this._els["pause-btn"].textContent = "Pause";
    this._els["catchup-btn"].hidden = true;
    if (wasPaused && this._pausedBuffer.length > 0) {
      this._flushPausedBuffer();
    }
    this._autoScroll = true;
    this._els.terminal.scrollTop = this._els.terminal.scrollHeight;
    this._els["jump-btn"].hidden = true;
    if (wasPaused) {
      const count = missed === 0 ? "No new lines" : `${missed} new line${missed === 1 ? "" : "s"}`;
      this._announceAssertive(`${this._words().resumed} ${count} while paused.`);
    }
  }

  _renderDvrItems(items) {
    this._clearTerminal();
    if (!items || items.length === 0) return;
    const sliced = items.slice(-MAX_LINES);
    const frag = document.createDocumentFragment();
    for (let i = 0; i < sliced.length; i++) {
      const item = sliced[i];
      if (item.kind === "marker") {
        const el = document.createElement("div");
        el.className = "term-marker";
        el.textContent = item.label || "Marker";
        frag.appendChild(el);
        this._termLineCount += 1;
      } else {
        const raw = String(item.text ?? "");
        frag.appendChild(this._buildLine(raw, i < sliced.length - 1 || raw.endsWith("\n")));
        this._termLineCount += 1;
      }
    }
    this._els.terminal.appendChild(frag);
    this._els.terminal.scrollTop = this._els.terminal.scrollHeight;
  }

  _updateDvrUi() {
    const scrubber = this._els["dvr-scrubber"];
    const total = this._dvr.length;
    const value = this._dvrPinned ? total : Math.min(this._dvrIndex, total);
    scrubber.min = "0";
    scrubber.max = String(total);
    scrubber.value = String(value);
    this._syncSliderVars(scrubber);

    const liveBtn = this._els["dvr-live-btn"];
    const liveLabel = this._els["dvr-live-label"];
    const offsetEl = this._els["dvr-offset"];
    const words = this._words();

    if (this._dvrPinned || value >= total) {
      liveBtn.dataset.live = "true";
      liveLabel.textContent = words.edge;
      offsetEl.textContent = words.edge;
      this._setSliderText(scrubber, words.edgeValue);
    } else {
      const offsetMs = this._dvr.offsetMsAt(value);
      const label = offsetMs >= 1000 ? formatRelativeOffset(offsetMs) : "DVR";
      liveBtn.dataset.live = "false";
      liveLabel.textContent = words.toEdge;
      offsetEl.textContent = label;
      this._setSliderText(scrubber, `${formatSpokenDuration(Math.max(1000, offsetMs))} ${words.behind}`, { hold: true });
    }
  }

  _seekDvr(index) {
    if (this._mode !== "live") return;
    const total = this._dvr.length;
    const clamped = Math.max(0, Math.min(total, Math.trunc(Number(index) || 0)));
    if (clamped >= total) {
      this._goLive(false);
      return;
    }
    this._dvrPinned = false;
    this._dvrIndex = clamped;
    let snap = this._dvr.snapshotAt(clamped);
    // Scrubbing back must not lift a blackout that is in force at the live edge.
    if (this._client?.mask === "blackout") {
      snap = { ...snap, mask: "blackout", items: [], gmcpLatest: {}, recentAgent: [] };
    } else if (this._client?.mask === "map") {
      const gmcpLatest = { ...(snap.gmcpLatest || {}) };
      delete gmcpLatest["Room.Info"];
      snap = { ...snap, mask: "map", gmcpLatest, recentAgent: [] };
    }
    this._mask = snap.mask || "none";
    this._gmcp = { ...(snap.gmcpLatest || {}) };
    this._agentTrace =
        snap.mask === "map" || snap.mask === "blackout" || !Array.isArray(snap.recentAgent)
          ? []
          : [...snap.recentAgent].reverse();
    this._renderDvrItems(snap.items);
    this._renderVitals();
    this._renderLocation();
    this._renderAgent();
    this._updateBlackout({ announce: false });
    this._updateDvrUi();
    this._updateStatus("replay", `DVR (${this._els["dvr-offset"].textContent})`);
  }

  _goLive(announce = false) {
    if (this._mode !== "live") return;
    const wasScrubbed = !this._dvrPinned;
    this._dvrPinned = true;
    this._dvrIndex = this._dvr.length;
    if (wasScrubbed) {
      const snap = this._dvr.snapshotAt(this._dvr.length);
      this._mask = snap.mask || "none";
      this._gmcp = { ...(snap.gmcpLatest || {}) };
      this._agentTrace =
        snap.mask === "map" || snap.mask === "blackout" || !Array.isArray(snap.recentAgent)
          ? []
          : [...snap.recentAgent].reverse();
      this._renderDvrItems(snap.items);
      this._renderVitals();
      this._renderLocation();
      this._renderAgent();
      this._updateBlackout();
      this._updateStatus(this._liveState || "live", this._liveState || "live");
    }
    this._paused = false;
    this._pausedBuffer = [];
    this._pausedUnreadLines = 0;
    this._els["pause-btn"].setAttribute("aria-pressed", "false");
    this._els["pause-btn"].textContent = "Pause";
    this._els["catchup-btn"].hidden = true;
    this._autoScroll = true;
    this._els.terminal.scrollTop = this._els.terminal.scrollHeight;
    this._els["jump-btn"].hidden = true;
    this._updateDvrUi();
    if (announce && wasScrubbed) {
      this._announceAssertive(this._words().returned);
    }
  }

  // `announce: false` is for a notice that is being spoken another way (the
  // blackout entry folds the withdrawn clip into its own safety announcement).
  _setClipFeedback(message, { isError = false, linkHref = "", linkLabel = "", announce = true } = {}) {
    const el = this._els["clip-feedback"];
    if (!el) return;
    if (this._clipFeedbackTimer !== null) {
      clearTimeout(this._clipFeedbackTimer);
      this._clipFeedbackTimer = null;
    }
    el.textContent = "";
    el.dataset.error = String(Boolean(isError));
    if (!message && !linkHref) {
      el.hidden = true;
      return;
    }
    if (message) {
      el.appendChild(document.createTextNode(message));
    }
    const safeLink = safeHttpUrl(linkHref);
    if (safeLink) {
      const a = document.createElement("a");
      a.href = safeLink;
      a.target = "_blank";
      a.rel = "noopener noreferrer";
      a.textContent = linkLabel || "Open clip";
      el.appendChild(a);
    }
    el.hidden = false;
    // Spoken through the reply region: it is always rendered, and it moves into an open dialog.
    if (announce) this._announceAssertive(el.textContent);
    if (safeLink) return; // keep the link until the next message or stream
    this._clipFeedbackTimer = setTimeout(() => {
      this._clipFeedbackTimer = null;
      el.hidden = true;
    }, 8000);
  }

  // ---- Clip consent ----
  // Saving publishes a window of a stream to the hub, so it happens only from
  // an explicit confirmation of facts the user has just reviewed. Everything
  // the request needs is captured when the dialog opens and bound to the watch
  // context (generation, stream, hub); any change to that context withdraws
  // the consent and aborts a save already in flight.

  _clipBase(rawUrl) {
    const safe = safeHttpUrl(rawUrl);
    return safe ? safe.replace(/\/+$/, "") : "";
  }

  _clipAllowed() {
    return !this.hasAttribute("external-clip-controls") && this._meta?.retention?.allow_clips === true;
  }

  // A host that supplies its own clip controls also supplies the replay file
  // picker, and the player's own Save and Download go away. A consent under
  // review goes with them (through _updateClipLink) instead of being left to
  // fail silently on Confirm.
  _applyExternalClipControls() {
    this._els["load-file-btn"].hidden = this.hasAttribute("external-clip-controls");
    this._updateClipLink();
  }

  _clipDialogOpen() {
    const dialog = this._els["clip-dialog"];
    return typeof dialog.open === "boolean" ? dialog.open : dialog.hasAttribute("open");
  }

  _hideClipDialog({ resumeFocus = false } = {}) {
    const dialog = this._els["clip-dialog"];
    if (!this._clipDialogOpen()) return;
    if (typeof dialog.close === "function") {
      dialog.close();
    } else {
      dialog.removeAttribute("open");
    }
    // Browsers dispatch the dialog's "close" event on a frame, so focus is
    // settled now; the close handler's deferred pass only rescues focus if
    // the browser's own close steps strand it afterwards.
    this._clipFocusAfterClose({ resumeFocus });
  }

  // `reason`: "user" (Cancel/Escape), "stream-changed", "stream-reset" (a new
  // InitSnapshot), "blackout", "unavailable" (clips no longer allowed), or
  // "host-controls" (the host set external-clip-controls). `stage` is
  // "consent" (nothing was sent) or "request" (a sent save was aborted; its
  // `outcome` is then "unknown", since the hub may already have stored it).
  _emitClipSaveCancelled(streamId, reason, stage, outcome = "none") {
    this.dispatchEvent(
      new CustomEvent("clip-save-cancelled", { detail: { stream_id: streamId, reason, stage, outcome } })
    );
  }

  // Focus after the dialog closes. Focus stranded inside the closed dialog or
  // dropped onto the document goes to the Save control when it can take it,
  // otherwise to the terminal (to the blackout notice while blacked out).
  // A confirmed save disables Save, so focus parks on the terminal for its
  // duration and is handed back when it ends. `deferred` is the pass driven
  // by the browser's "close" event, a frame later: by then the user or a
  // blackout may have moved focus somewhere legitimate, so that pass only
  // rescues stranded focus and never relocates it.
  _clipFocusAfterClose({ resumeFocus = false, deferred = false } = {}) {
    if (!this.isConnected) return;
    const dialog = this._els["clip-dialog"];
    const btn = this._els["save-clip-btn"];
    const active = this.shadowRoot.activeElement;
    const docActive = typeof document !== "undefined" ? document.activeElement : null;
    // Focus still inside the closed dialog, or dropped onto the document.
    const stranded =
      dialog.contains(active) ||
      (active === null && (!docActive || docActive === document.body || docActive === document.documentElement));
    const saveAvailable = !btn.hidden && !btn.disabled;
    // A confirmed save is about to disable Save: park on the terminal for its duration.
    if (resumeFocus) {
      this._clipFocusParked = true;
      this._els.terminal.focus({ preventScroll: true });
      return;
    }
    if (stranded) {
      if (this._mask === "blackout") {
        this._blackoutFocusStolen = true;
        this._els.blackout.focus({ preventScroll: true });
      } else if (saveAvailable) {
        btn.focus({ preventScroll: true });
      } else {
        if (this._clipSave) this._clipFocusParked = true;
        this._els.terminal.focus({ preventScroll: true });
      }
      return;
    }
    // Focus is somewhere legitimate. Only the immediate close moves it to the
    // Save control; the deferred pass never relocates it.
    if (!deferred && saveAvailable) btn.focus({ preventScroll: true });
  }

  // Cancel button and Escape: the user withdraws; nothing is or was sent.
  _closeClipDialog() {
    const consent = this._clipConsent;
    this._clipConsent = null;
    this._hideClipDialog();
    if (consent) this._emitClipSaveCancelled(consent.streamId, "user", "consent");
  }

  // Withdraws a pending consent and aborts an in-flight save. Returns a
  // summary for the caller's status message, or null when nothing was pending.
  // The hub may already have stored an aborted save; the client cannot know,
  // so the outcome is reported as unknown rather than assumed.
  _cancelClipSave(reason) {
    const consent = this._clipConsent;
    const request = this._clipSave;
    this._clipConsent = null;
    if (consent) this._hideClipDialog();
    if (request) {
      this._clipSave = null;
      this._savingClip = false;
      this._els["save-clip-btn"].textContent = "Save Clip";
      request.controller?.abort();
      // The aborted request's own cleanup is skipped, so restore the control here
      // and forget the focus it was going to hand back.
      this._clipFocusParked = false;
      this._updateClipLink();
    }
    if (!consent && !request) return null;
    // Everything reviewed or sent before a withdrawal is spent: a consent
    // object retained past it (reconnect, panic, blackout, a host change) no
    // longer validates against the generation, whatever else is unchanged.
    this._liveGeneration++;
    if (consent) this._emitClipSaveCancelled(consent.streamId, reason, "consent");
    if (request) this._emitClipSaveCancelled(request.streamId, reason, "request", "unknown");
    return { reason, interrupted: Boolean(request) };
  }

  _clipCancelNotice({ reason, interrupted }) {
    const cause =
      reason === "blackout"
        ? "the stream blacked out"
        : reason === "stream-reset"
          ? "the stream reconnected"
          : reason === "unavailable"
            ? "clips are no longer allowed for this stream"
            : reason === "host-controls"
              ? "this page took over the clip controls"
              : "the stream changed";
    return interrupted
      ? `Clip save interrupted: ${cause} before the hub answered. Check the clip list to see whether it was saved.`
      : `Clip not saved: ${cause}. Review the clip again before saving.`;
  }

  _clipConsentValid(consent) {
    return Boolean(
      consent &&
        consent.generation === this._liveGeneration &&
        this._mode === "live" &&
        this._mask !== "blackout" &&
        this._activeStreamId === consent.streamId &&
        this._clipBase(this._activeHubUrl) === consent.hubUrl &&
        this._clipAllowed()
    );
  }

  // Consent gate: disclose the stream, where the clip is stored, what the hub
  // publishes, the buffer shown here, public visibility, and deletion terms
  // before anything is published to the hub.
  _saveClip() {
    if (this._clipConsent || this._savingClip || this._mode !== "live" || !this._activeStreamId) return;
    // The hub refuses clips during a blackout; do not ask for consent it cannot honour.
    if (this._mask === "blackout") {
      this._setClipFeedback("Clips cannot be saved during a blackout.", { isError: true });
      return;
    }
    if (!this._clipAllowed()) return;
    const hubUrl = this._clipBase(this._activeHubUrl);
    if (!hubUrl) return;
    const consent = {
      generation: this._liveGeneration,
      streamId: this._activeStreamId,
      hubUrl,
      hubHost: clipHostLabel(hubUrl),
      // Which window the hub cuts is the broadcaster's and the hub operator's
      // choice, not the player's: full retention or a recent window.
      allowVod: this._meta?.retention?.allow_vod === true,
      title: this._meta?.title || "",
      streamLabel: this._els.title.textContent || "Untitled Broadcast",
      rangeLabel: this._clipRangeLabel(),
      // Bound to the consent: the visibility disclosed is the stream's at the
      // moment of review, whatever the host does to the player afterwards.
      // Anything but an explicit unlisted is public (an older hub names none).
      visibility: this._visibility === "unlisted" ? "unlisted" : "public",
    };
    this._clipConsent = consent;
    this._renderClipFacts(consent);
    const dialog = this._els["clip-dialog"];
    if (typeof dialog.showModal === "function") {
      dialog.showModal();
    } else {
      dialog.setAttribute("open", "");
    }
    this.dispatchEvent(new CustomEvent("clip-consent-requested", { detail: { stream_id: consent.streamId } }));
  }

  // The facts shown for review come from the consent object alone, so a host
  // changing the player under the open dialog cannot alter what was disclosed.
  _renderClipFacts(consent) {
    this._els["clip-fact-stream"].textContent = consent.streamLabel;
    this._els["clip-fact-host"].textContent =
      `${consent.hubHost} — the hub operator stores the clip and handles removal; contact them to delete it.`;
    this._els["clip-fact-window"].textContent = clipWindowRule(consent.allowVod);
    this._els["clip-fact-range"].textContent = consent.rangeLabel;
    this._els["clip-fact-visibility"].textContent = clipVisibilityRule(consent.visibility);
  }

  _clipRangeLabel() {
    const range = typeof this._dvr.timeRange === "function" ? this._dvr.timeRange() : null;
    if (!range) {
      return "Only the live edge is available (no buffered history yet).";
    }
    return formatClipTimeRange(range.startMs, range.endMs);
  }

  async _performClipSave(consent = null) {
    // No consent, or one withdrawn since (the withdrawal already told the host
    // and the user): nothing is sent.
    if (!consent || this._savingClip || !this._clipConsentValid(consent)) return;
    const btn = this._els["save-clip-btn"];
    // Bound to the reviewed consent, not to the player's current stream.
    const request = {
      streamId: consent.streamId,
      controller: typeof AbortController === "function" ? new AbortController() : null,
    };
    this._clipSave = request;
    this._savingClip = true;
    btn.disabled = true;
    btn.textContent = "Saving…";
    try {
      const resp = await fetch(`${consent.hubUrl}/v1/streams/${encodeURIComponent(consent.streamId)}/clips`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ title: consent.title }),
        signal: request.controller?.signal,
      });
      const data = await resp.json().catch(() => ({}));
      // The watch context changed while the hub answered. Nothing below may
      // land on whatever is on screen now: no feedback, link, clipboard write
      // or event, and no reset of a newer save's state in finally either.
      if (this._clipSave !== request) return;
      if (!resp.ok) {
        this._setClipFeedback(data.message || "Could not save clip.", { isError: true });
        return;
      }
      // Bound to the consented hub (see clipLinkFor): a clip_url that points
      // elsewhere never becomes the link, the clipboard write or the event.
      const absUrl = clipLinkFor(data, consent.hubUrl);

      let copied = false;
      if (absUrl && typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
        try {
          await navigator.clipboard.writeText(absUrl);
          copied = true;
        } catch {
          copied = false;
        }
        // Clipboard writes are async too: the context can still change here.
        if (this._clipSave !== request) return;
      }

      // The hub's record says what was actually published; say so, since the
      // window it cut is its own and may differ from the buffer shown here.
      const saved = clipSavedLabel(data);
      if (copied) {
        this._setClipFeedback(`${saved} — link copied! `, { linkHref: absUrl, linkLabel: "Open" });
      } else if (absUrl) {
        this._setClipFeedback(`${saved}: `, { linkHref: absUrl, linkLabel: "Open clip" });
      } else {
        this._setClipFeedback(`${saved}!`);
      }
      this.dispatchEvent(
        new CustomEvent("clip-saved", { detail: { ...data, abs_clip_url: absUrl, stream_id: consent.streamId } })
      );
    } catch {
      if (this._clipSave !== request) return;
      this._setClipFeedback("Network error saving clip.", { isError: true });
    } finally {
      if (this._clipSave === request) {
        this._clipSave = null;
        this._savingClip = false;
        btn.textContent = "Save Clip";
        this._updateClipLink();
        // Hand focus back to the invoking control, unless the user moved on.
        if (this._clipFocusParked) {
          this._clipFocusParked = false;
          if (this.shadowRoot.activeElement === this._els.terminal && !btn.hidden && !btn.disabled) {
            btn.focus({ preventScroll: true });
          }
        }
      }
    }
  }

  disconnect() {
    // A torn-down context authorises nothing: withdraw any clip consent and
    // stop a save still waiting on the hub.
    this._cancelClipSave("stream-changed");
    this._liveGeneration++;
    if (this._healthTimer !== null) {
      clearInterval(this._healthTimer);
      this._healthTimer = null;
    }
    this._combat = null;
    if (this._client) {
      this._client.disconnect();
      this._client = null;
    }
    if (this._replayer) {
      this._replayer.pause();
      this._replayer = null;
    }
    this._clearPolite();
    this._clearAssertive();
    this._clearSafety();
  }

  /**
   * `synthetic` is for a host page playing its own scripted frames: the player then
   * says "Demo", never "Live", on screen and in speech. It belongs to this load only,
   * so the next broadcast is live again, and nothing a hub sends can set it.
   */
  loadStream(streamId, hubUrl = this.hubUrl, { synthetic = false } = {}) {
    if (!streamId) return;
    const withdrawn = this._cancelClipSave("stream-changed");
    this.disconnect();
    this._mode = "live";
    this._synthetic = synthetic === true;
    this._applyWords();
    this._activeStreamId = streamId;
    this._activeHubUrl = hubUrl || window.location.origin;
    this._els["replay-bar"].hidden = true;
    this._els["dvr-bar"].hidden = false;
    this._els.viewers.hidden = this._synthetic; // a script has no audience to count
    this._els["pause-btn"].hidden = false;

    if (this.getAttribute("stream-id") !== streamId) {
      this.setAttribute("stream-id", streamId);
    }

    this._meta = null;
    this._mask = "none";
    this._effectiveDelaySec = null;
    this._visibility = "public";
    this._gmcp = {};
    this._agentTrace = [];
    this._lastAnnouncedRoom = null;
    this._lastActivityAt = null;
    this._watchingSince = null;
    this._dvr = new LiveDvrBuffer({ maxFrames: MAX_DVR_FRAMES, maxLines: MAX_LINES });
    this._dvrPinned = true;
    this._dvrIndex = 0;
    this._liveState = "connecting";
    this._setClipFeedback("");
    if (withdrawn) this._setClipFeedback(this._clipCancelNotice(withdrawn));
    this._resetPauseState();
    this._clearPolite();
    this._clearTerminal();
    const connecting = this._synthetic ? "Starting the demo…" : `Connecting to stream "${streamId}"…`;
    this._showTerminalMessage(connecting);
    this._updateStatus("connecting", "Connecting");
    this._announceSafety(connecting);
    this._updateBlackout();
    this._updateDvrUi();
    this._renderVitals();
    this._renderLocation();
    this._renderAgent();
    this._updateClipLink();

    const client = new MUDcastClient(streamId, this._activeHubUrl);
    this._client = client;

    client.addEventListener("init", (e) => {
      const init = e.detail;
      // A new InitSnapshot replaces the reviewed buffer (reconnect, or a
      // snapshot the host replays): the disclosed range is no longer truthful.
      const withdrawn = this._cancelClipSave("stream-reset");
      this._meta = init.meta || null;
      this._mask = init.mask || "none";
      this._effectiveDelaySec = typeof init.effective_delay_sec === "number" ? init.effective_delay_sec : null;
      // Hub-bound publication visibility (public | unlisted). Absent on an older hub means public.
      this._visibility = init.visibility === "unlisted" ? "unlisted" : "public";
      this._gmcp = { ...(init.gmcp_latest || {}) };
      if (this._mask === "map" || this._mask === "blackout") {
        delete this._gmcp["Room.Info"];
      }
      this._agentTrace =
        this._mask === "map" || this._mask === "blackout" || !Array.isArray(init.recent_agent)
          ? []
          : [...init.recent_agent].reverse();
      this._dvr.reset(init, Date.now());
      this._combat = null;
      this._lastActivityAt = null;
      this._watchingSince = Date.now();
      this._dvrPinned = true;
      this._dvrIndex = 0;
      this._liveState = init.state || "live";
      this._els.viewers.textContent = `${init.viewer_count ?? 0} watching`;
      this._renderMeta();
      this._renderScrollback(init.scrollback || []);
      this._renderVitals();
      this._renderLocation();
      this._renderAgent();
      this._updateBlackout();
      this._updateClipLink();
      this._updateDvrUi();
      this._updateStatus(this._liveState, this._liveState);
      this._renderHealth();
      if (withdrawn) this._setClipFeedback(this._clipCancelNotice(withdrawn));
    });

    client.addEventListener("output", (e) => {
      const frame = e.detail.frame || { code: "o", data: e.detail.text };
      this._dvr.push(frame, Date.now());
      if (this._dvrPinned) {
        this._appendOutput(e.detail.text);
      }
      this._noteActivity();
      this._updateDvrUi();
    });

    client.addEventListener("gmcp", (e) => {
      const frame = e.detail.frame || { code: "g", data: { pkg: e.detail.pkg, data: e.detail.data } };
      this._dvr.push(frame, Date.now());
      this._noteActivity();
      if (e.detail.pkg === "Char.Combat") {
        this._combat = client.mask === "none" ? parseCombat(e.detail.data) : null;
        this._maybeAnnounceCombat(e.detail.data);
        this._renderCombat();
      }
      if (this._dvrPinned) {
        this._gmcp[e.detail.pkg] = e.detail.data;
        if (e.detail.pkg === "Char.Vitals") this._renderVitals();
        if (e.detail.pkg === "Char.Status") this._renderCharacter();
        if (e.detail.pkg === "Room.Info") {
          this._renderLocation();
          this._maybeAnnounceRoomChange();
        }
      }
      this._updateDvrUi();
    });

    client.addEventListener("agent", (e) => {
      const frame = e.detail.frame || { code: "a", data: e.detail.trace };
      this._dvr.push(frame, Date.now());
      this._noteActivity();
      if (this._dvrPinned) {
        this._agentTrace.unshift(e.detail.trace);
        if (this._agentTrace.length > 50) this._agentTrace.length = 50;
        this._renderAgent();
      }
      this._updateDvrUi();
    });

    client.addEventListener("marker", (e) => {
      const frame = e.detail.frame || { code: "m", data: { label: e.detail.label || "Marker" } };
      this._dvr.push(frame, Date.now());
      if (this._dvrPinned) {
        this._appendMarker(e.detail.label || "Marker");
      }
      this._updateDvrUi();
    });

    client.addEventListener("panic", (e) => {
      this._dvr.push(e.detail?.frame || { code: "p" }, Date.now());
      this._dvrPinned = true;
      this._dvrIndex = 0;
      this._mask = "blackout";
      this._gmcp = {};
      this._combat = null;
      this._agentTrace = [];
      this._lastAnnouncedRoom = null;
      this._resetPauseState();
      this._clearTerminal();
      this._updateBlackout();
      this._renderVitals();
      this._renderLocation();
      this._renderAgent();
      this._updateDvrUi();
    });

    client.addEventListener("status", (e) => {
      const { state, mask, delay_sec: delaySec, frame, panic } = e.detail || {};
      if (!panic && frame) {
        this._dvr.push(frame, Date.now());
      }
      if (state) {
        this._liveState = state;
      }
      // Any mask, or any non-live state, ends what we know about a fight.
      if ((mask && mask !== "none") || (state && state !== "live")) {
        this._combat = null;
        this._renderCombat();
      }
      if ((mask === "blackout" || mask === "map") && !this._dvrPinned) {
        // Immediately enforce the mask even if scrubbed backwards so masked content is never shown.
        this._applyMaskUpdate(mask);
      } else if (mask && this._dvrPinned) {
        this._applyMaskUpdate(mask);
      }
      if (typeof delaySec === "number") {
        this._effectiveDelaySec = delaySec;
        this._renderCapPill();
      }
      if (state && this._dvrPinned) {
        this._updateStatus(state, state);
      }
      this._updateDvrUi();
      this._renderHealth();
    });

    client.addEventListener("viewers", (e) => {
      this._els.viewers.textContent = `${e.detail.viewerCount ?? 0} watching`;
    });

    client.addEventListener("ended", (e) => {
      this._liveState = "ended";
      this._combat = null;
      this._renderCombat();
      if (this._dvrPinned) {
        this._updateStatus("ended", `Ended (${e.detail.reason || "stopped"})`);
      }
      this._renderHealth();
    });

    client.addEventListener("error", (e) => {
      const msg = e.detail?.message || "Connection error";
      if (!this._meta) {
        this._showTerminalMessage(`Stream notice: ${msg}`);
      }
    });

    client.connect();
    this._healthTimer = setInterval(() => this._renderHealth(), HEALTH_TICK_MS);
    this._renderHealth();
  }

  loadReplay(ndjsonText, options = { autoplay: true }) {
    return this.loadMcast(ndjsonText, options);
  }

  loadMcast(ndjsonText, options = { autoplay: true }) {
    const parsed = parseMcast(ndjsonText);
    const withdrawn = this._cancelClipSave("stream-changed");
    this.disconnect();
    this._mode = "replay";
    this._synthetic = false;
    this._applyWords();
    this._activeStreamId = "";
    this.removeAttribute("stream-id");

    const replayer = new McastReplayer(parsed);
    this._replayer = replayer;
    this._meta = replayer.meta;
    this._mask = "none";
    this._effectiveDelaySec = null;
    // A clip cut from an unlisted stream says so in its header.
    this._visibility = replayer.header?.visibility === "unlisted" ? "unlisted" : "public";
    this._gmcp = {};
    this._agentTrace = [];
    this._lastAnnouncedRoom = null;
    this._dvrPinned = true;
    this._setClipFeedback("");
    if (withdrawn) this._setClipFeedback(this._clipCancelNotice(withdrawn));
    this._resetPauseState();
    this._clearPolite();

    this._els["dvr-bar"].hidden = true;
    this._els["replay-bar"].hidden = false;
    this._els.viewers.hidden = true;
    this._els["pause-btn"].hidden = true;
    this._els.scrubber.max = String(replayer.frames.length);
    this._els.scrubber.value = "0";
    this._syncSliderVars(this._els.scrubber);
    this._replayEndSpoken = false;
    this._sliderTextAt.delete(this._els.scrubber);
    this._renderReplayTime();
    const autoplay = options.autoplay !== false;
    this._els["replay-toggle"].textContent = autoplay ? "Pause" : "Play";
    this._els["pause-btn"].setAttribute("aria-pressed", String(!autoplay));
    this._els["pause-btn"].textContent = autoplay ? "Pause" : "Resume";

    for (const btn of this.shadowRoot.querySelectorAll(".speed-btn")) {
      btn.setAttribute("aria-pressed", String(btn.dataset.speed === "1"));
    }

    this._renderMeta();
    this._clearTerminal();
    this._renderVitals();
    this._renderLocation();
    this._renderAgent();
    this._updateBlackout();
    this._updateClipLink();
    this._updateStatus("replay", "Replay");
    this._renderHealth();

    replayer.addEventListener("init", (e) => {
      const init = e.detail;
      this._replayEndSpoken = false;
      this._lastAnnouncedRoom = null;
      this._combat = null; // seek: wait for the next played frame
      this._mask = init.mask || "none";
      this._gmcp = { ...(init.gmcp_latest || {}) };
      this._agentTrace =
        this._mask === "map" || this._mask === "blackout" || !Array.isArray(init.recent_agent)
          ? []
          : [...init.recent_agent].reverse();
      this._renderScrollback(init.scrollback || []);
      this._renderVitals();
      this._renderLocation();
      this._renderAgent();
      this._updateBlackout();
    });

    replayer.addEventListener("output", (e) => {
      this._appendOutput(e.detail.text);
    });

    replayer.addEventListener("gmcp", (e) => {
      this._gmcp[e.detail.pkg] = e.detail.data;
      if (e.detail.pkg === "Char.Combat") {
        this._combat = replayer.mask === "none" ? parseCombat(e.detail.data) : null;
        this._maybeAnnounceCombat(e.detail.data);
        this._renderCombat();
      }
      if (e.detail.pkg === "Char.Vitals") this._renderVitals();
      if (e.detail.pkg === "Char.Status") this._renderCharacter();
      if (e.detail.pkg === "Room.Info") {
        this._renderLocation();
        this._maybeAnnounceRoomChange();
      }
    });

    replayer.addEventListener("agent", (e) => {
      this._agentTrace.unshift(e.detail.trace);
      if (this._agentTrace.length > 50) this._agentTrace.length = 50;
      this._renderAgent();
    });

    replayer.addEventListener("marker", (e) => {
      this._appendMarker(e.detail.label || "Marker");
    });

    replayer.addEventListener("panic", () => {
      // A panic purges earlier output for good; it must not return if the mask lifts.
      this._clearTerminal();
      this._clearPolite();
      this._gmcp = {};
      this._combat = null;
      this._agentTrace = [];
      this._lastAnnouncedRoom = null;
      this._renderCombat();
    });

    replayer.addEventListener("status", (e) => {
      const { state, mask } = e.detail || {};
      if (mask && mask !== "none") this._combat = null;
      if (mask) {
        this._applyMaskUpdate(mask);
      }
      if (state === "ended") {
        this._updateStatus("ended", "Replay ended");
        this._els["replay-toggle"].textContent = "Play";
        this._els["pause-btn"].setAttribute("aria-pressed", "true");
        this._els["pause-btn"].textContent = "Resume";
      } else if (state === "paused") {
        this._clearPolite();
        this._renderReplayTime(); // may have been held while playing
        this._updateStatus("replay", "Paused");
        this._els["replay-toggle"].textContent = "Play";
        this._els["pause-btn"].setAttribute("aria-pressed", "true");
        this._els["pause-btn"].textContent = "Resume";
      } else if (state === "replay") {
        this._updateStatus("replay", "Replay");
        this._els["replay-toggle"].textContent = "Pause";
        this._els["pause-btn"].setAttribute("aria-pressed", "false");
        this._els["pause-btn"].textContent = "Pause";
      } else if (state === "stopped") {
        this._updateStatus("replay", "Stopped");
        this._els["replay-toggle"].textContent = "Play";
        this._els["pause-btn"].setAttribute("aria-pressed", "true");
        this._els["pause-btn"].textContent = "Resume";
      }
    });

    replayer.addEventListener("progress", (e) => {
      this._els.scrubber.value = String(e.detail.index);
      this._syncSliderVars(this._els.scrubber);
      this._renderReplayTime();
    });

    replayer.addEventListener("ended", () => {
      this._finishSpeech();
      this._announceReplayEnd();
      this._renderReplayTime();
      this._updateStatus("ended", "Replay ended");
      this._els["replay-toggle"].textContent = "Play";
      this._els["pause-btn"].setAttribute("aria-pressed", "true");
      this._els["pause-btn"].textContent = "Resume";
    });

    if (options.autoplay !== false) {
      replayer.play();
    }
    this.dispatchEvent(new CustomEvent("mcast-loaded", { detail: { header: replayer.header, frameCount: replayer.frames.length } }));
  }

  /**
   * Applies a mask transition once, for both live client and replayer paths.
   * Safety transitions are announced regardless of narration speech mode;
   * blackout enter/exit announcements happen in _updateBlackout.
   */
  _applyMaskUpdate(mask) {
    const prevMask = this._mask;
    this._mask = mask;
    if (mask === "map" && prevMask !== "map") {
      // A just-requested Alt+R reply can still be waiting on its timer.
      this._clearAssertive();
      this._clearPolite();
    }
    if (mask === "map" || mask === "blackout") {
      delete this._gmcp["Room.Info"];
      this._agentTrace = [];
      this._lastAnnouncedRoom = null;
    }
    this._updateBlackout();
    this._renderVitals();
    this._renderLocation();
    this._renderAgent();
    if (mask !== prevMask && mask !== "blackout" && prevMask !== "blackout") {
      if (mask === "map") {
        this._announceSafety("Location is currently masked.");
      } else if (prevMask === "map") {
        this._announceSafety("Location is no longer masked.");
      }
    }
  }

  _updateStatus(state, label) {
    const mapped = state === "stopped" ? "ended" : state;
    const normalized = mapped === "live" || mapped === "replay" || mapped === "reconnecting" || mapped === "connecting" || mapped === "ended"
      ? mapped
      : "idle";
    const demo = Boolean(this._synthetic) && normalized === "live";
    const shown = demo ? "Demo" : label;
    this._els["status-badge"].dataset.state = demo ? "demo" : normalized;
    this._els["status-text"].textContent = shown.charAt(0).toUpperCase() + shown.slice(1);
    if (this._mode === "live" && normalized !== this._lastStatusState) {
      const prev = this._lastStatusState;
      this._lastStatusState = normalized;
      if (normalized === "ended") this._finishSpeech();
      else if (normalized !== "live") this._clearPolite();
      if (normalized === "reconnecting") {
        // Over an open socket it is the broadcaster that dropped, not the viewer.
        this._announceSafety(
          this._client?.connected ? "Broadcaster reconnecting. You are still connected." : "Connection lost. Reconnecting…"
        );
      } else if (normalized === "ended") {
        this._announceSafety(this._synthetic ? "Demo ended." : "Stream ended.");
      } else if (normalized === "live" && (prev === "reconnecting" || prev === "connecting")) {
        this._announceSafety(this._synthetic ? "Demo ready." : "Connected. Live feed resumed.");
      }
    }
  }

  _renderCapPill() {
    if (!this._meta) {
      this._els["cap-pill"].hidden = true;
      return;
    }
    // Live delay is already presented in the connection line. An unlisted
    // stream leads with that fact: the viewer reached it through a link, not a list.
    const caps = formatCapabilities(this._meta, this._effectiveDelaySec);
    const parts = this._visibility === "unlisted" ? ["Unlisted", ...caps.parts] : caps.parts;
    this._els["cap-pill"].textContent = this._mode === "live" && caps.delaySec > 0
      ? parts.slice(0, -1).join(" · ")
      : parts.join(" · ");
    this._els["cap-pill"].dataset.verified = String(caps.verified);
    this._els["cap-pill"].hidden = !caps.label;
  }

  _renderMeta() {
    const meta = this._meta;
    if (!meta) return;
    this._els.title.textContent = meta.title || "Untitled Broadcast";
    this._els.title.title = this._els.title.textContent;

    this._renderSubtitle();
    this._renderCapPill();

    const playUrl = safeHttpUrl(meta.play_url);
    if (playUrl) {
      this._els["play-cta"].href = playUrl;
      this._els["play-cta"].hidden = false;
    } else {
      this._els["play-cta"].removeAttribute("href");
      this._els["play-cta"].hidden = true;
    }
  }

  // The character pane already names the player, so the subtitle only repeats
  // the name while that pane is hidden.
  _renderSubtitle() {
    const meta = this._meta;
    if (!meta) return;
    const who = meta.character || meta.broadcaster || "Unknown";
    const mud = meta.mud_name || meta.mud || "";
    const named = !this._els.hud.hidden && !this._els["character-name"].hidden;
    this._els.subtitle.textContent = !mud ? who : named ? mud : `${who} · ${mud}`;
  }

  _updateClipLink() {
    const link = this._els["clip-link"];
    const saveBtn = this._els["save-clip-btn"];
    const allowClips = this._clipAllowed();
    // Permission gone, or the host supplying its own controls, means consent
    // gone, however the metadata changed. The host taking over is not the
    // broadcaster refusing, so it is not reported as one.
    if (!allowClips && (this._clipConsent || this._clipSave)) {
      const withdrawn = this._cancelClipSave(
        this.hasAttribute("external-clip-controls") ? "host-controls" : "unavailable"
      );
      if (withdrawn) this._setClipFeedback(this._clipCancelNotice(withdrawn));
    }
    const safeBase = safeHttpUrl(this._activeHubUrl);
    const enabled = this._mode === "live" && Boolean(this._activeStreamId) && allowClips && Boolean(safeBase);
    if (enabled) {
      const base = safeBase.replace(/\/+$/, "");
      link.href = `${base}/v1/streams/${encodeURIComponent(this._activeStreamId)}/clip.mcast`;
      link.removeAttribute("aria-disabled");
      link.title = "Download recent .mcast clip";
      link.hidden = false;
      if (saveBtn) {
        saveBtn.disabled = this._savingClip;
        saveBtn.hidden = false;
        saveBtn.title = "Save a shareable clip on this hub";
      }
    } else {
      const hiddenTitle = allowClips
        ? "Available for live streams"
        : this.hasAttribute("external-clip-controls")
          ? "Clip controls are provided by this page"
          : "Clips disabled by broadcaster";
      // Hide unavailable clip actions instead of showing duplicate disabled controls.
      link.removeAttribute("href");
      link.setAttribute("aria-disabled", "true");
      link.title = hiddenTitle;
      link.hidden = true;
      if (saveBtn) {
        if (this.shadowRoot.activeElement === saveBtn) this._els["keys-btn"].focus({ preventScroll: true });
        saveBtn.disabled = true;
        saveBtn.title = hiddenTitle;
        saveBtn.hidden = true;
      }
    }
  }

  _updateBlackout({ announce = true } = {}) {
    const isBlackout = this._mask === "blackout";
    const overlay = this._els.blackout;
    const wasBlackout = !overlay.hidden;
    // Shown first: a hidden element cannot take focus, and withdrawing an open
    // consent below settles focus, possibly onto this notice.
    overlay.hidden = !isBlackout;
    // The hub refuses clips during a blackout and the purged buffer is not
    // what was reviewed, so an open consent or waiting save is withdrawn.
    const withdrawn = isBlackout ? this._cancelClipSave("blackout") : null;
    const term = this._els.terminal;
    if (isBlackout) {
      // Clear queued narration and safety speech so pre-purge content cannot linger.
      this._clearPolite();
      // Only on entry: repeat calls must not cancel the pending blackout notice
      // or a "currently blacked out" reply to a speech shortcut.
      if (!wasBlackout) {
        this._clearSafety();
        this._clearAssertive();
      }
      const hadFocus = this.shadowRoot.activeElement === term;
      if ("inert" in term) {
        term.inert = true;
      } else {
        term.setAttribute("aria-hidden", "true");
      }
      if (hadFocus) {
        // Never leave focus inside an aria-hidden/inert region; park it on the notice.
        this._blackoutFocusStolen = true;
        overlay.focus({ preventScroll: true });
      }
      // On entry the withdrawn clip is spoken with the blackout, after it: the
      // entry just cleared both speech regions, so the notice cannot simply
      // follow through the reply region without being wiped or jumping ahead.
      const entering = announce && !wasBlackout;
      const blackoutNotice = "Broadcast blacked out. Terminal output is temporarily suppressed.";
      if (entering) {
        this._announceSafety(
          withdrawn ? `${blackoutNotice} ${this._clipCancelNotice(withdrawn)}` : blackoutNotice
        );
      }
      if (withdrawn) this._setClipFeedback(this._clipCancelNotice(withdrawn), { announce: !entering });
    } else {
      if ("inert" in term) {
        term.inert = false;
      } else {
        term.removeAttribute("aria-hidden");
      }
      if (announce && wasBlackout) {
        this._announceSafety("Blackout lifted. Broadcast resumed.");
      }
      // Restore focus even on silent lifts, or it is stranded on a hidden overlay.
      // (A just-hidden element may already have been blurred by the browser.)
      const active = this.shadowRoot.activeElement;
      if (wasBlackout && this._blackoutFocusStolen && (active === overlay || !active)) {
        term.focus({ preventScroll: true });
      }
      this._blackoutFocusStolen = false;
    }
  }

  _clearTerminal() {
    this._els.terminal.textContent = "";
    this._termLineCount = 0;
    this._sgr = [];
    this._openLine = null;
    // Speech still waiting belongs to the transcript that was just removed.
    this._clearSpeechQueue();
    this._spokenPrompt = null;
  }

  // Live output, late-join scrollback, DVR and replay all build lines here, so
  // the same text renders the same way however it was split into frames.
  _buildLine(raw, complete) {
    const line = document.createElement("div");
    line.className = "term-line";
    this._openLine = { raw: "", sgr: this._sgr };
    this._extendLine(line, raw, complete);
    return line;
  }

  _extendLine(line, text, complete) {
    const open = this._openLine;
    const content = complete ? text.replace(/\r?\n$/, "") : text;
    const raw = open.raw === null ? null : open.raw + content;
    // An escape sequence split between frames only makes sense once rejoined.
    const rejoin =
      Boolean(open.raw) &&
      raw.length <= MAX_REJOIN_CHARS &&
      ESCAPE_START_RE.test(open.raw) &&
      sanitizeTerminalText(raw) !== sanitizeTerminalText(open.raw) + sanitizeTerminalText(content);
    if (rejoin) {
      line.innerHTML = ansiToHtml(open.sgr.join("") + raw);
      this._sgr = carrySgr(open.sgr, raw);
    } else if (content) {
      // Appending leaves the existing nodes, and any selection in them, alone.
      const span = document.createElement("span");
      span.innerHTML = ansiToHtml(this._sgr.join("") + content);
      line.append(...(line.hasChildNodes() ? [span] : span.childNodes));
      this._sgr = carrySgr(this._sgr, content);
    }
    if (complete) {
      delete line.dataset.incomplete;
      // A real <br> gives a blank line full height and keeps it when copied.
      if (!line.textContent) line.replaceChildren(document.createElement("br"));
      this._openLine = null;
    } else {
      line.dataset.incomplete = "true";
      open.raw = raw !== null && raw.length <= MAX_REJOIN_CHARS ? raw : null;
    }
  }

  _showTerminalMessage(msg) {
    this._clearTerminal();
    const el = document.createElement("div");
    el.className = "term-empty";
    el.textContent = msg;
    this._els.terminal.appendChild(el);
  }

  _renderScrollback(lines) {
    this._clearTerminal();
    if (!lines || lines.length === 0) return;
    const sliced = lines.slice(-MAX_LINES);
    const frag = document.createDocumentFragment();
    for (let i = 0; i < sliced.length; i++) {
      const raw = String(sliced[i] ?? "");
      frag.appendChild(this._buildLine(raw, i < sliced.length - 1 || raw.endsWith("\n")));
      this._termLineCount += 1;
    }
    this._els.terminal.appendChild(frag);
    this._maybeScrollBottom();
  }

  _maybeAnnounceRoomChange() {
    if (this._speechMode !== "highlights" || this._paused) return;
    if (this._mask === "map" || this._mask === "blackout") return;
    const room = this._gmcp["Room.Info"];
    if (!room || typeof room !== "object") return;
    // The same room may arrive in several GMCP updates as exits and
    // zone details fill in. Announce the name once. Alt+R reads full detail.
    const name = typeof room.name === "string" ? room.name.trim() : "";
    if (!name) return;
    const previous = this._lastAnnouncedRoom;
    const num = room.num == null ? null : String(room.num);
    const sameName = previous?.name === name;
    // A later frame may add an ID. Only distinct known IDs prove that
    // identically named rooms (e.g. two corridors) represent a move.
    this._lastAnnouncedRoom = { name, num: num ?? (sameName ? previous.num : null) };
    if (sameName && (previous.num == null || num == null || previous.num === num)) return;
    this._announcePolite(name);
  }

  _appendOutput(text) {
    if (this._paused && this._mode === "live") {
      this._pausedBuffer.push({ kind: "output", data: text });
      if (this._pausedBuffer.length > MAX_LINES) {
        this._pausedBuffer.splice(0, this._pausedBuffer.length - MAX_LINES);
      }
      this._pausedUnreadLines += countLinesInChunk(text);
      this._updateCatchUpButton();
      return;
    }

    const completed = this._appendOutputToDom(text);

    if (this._speechMode === "all") {
      for (const line of completed) this._queueSpeech(this._unspokenText(line));
      this._pumpSpeech();
      // An unfinished line waits for its remainder, or for the stream to go idle.
      clearTimeout(this._promptTimer);
      this._promptTimer = setTimeout(() => {
        this._queuePrompt();
        this._pumpSpeech();
      }, PROMPT_IDLE_MS);
    }
  }

  /** Renders output and returns the line elements it completed. */
  _appendOutputToDom(text) {
    const completed = [];
    const term = this._els.terminal;
    // Remove placeholder notice if present.
    const empty = term.querySelector(".term-empty");
    if (empty) empty.remove();

    const segments = String(text ?? "").split(/(?<=\n)/);
    for (const seg of segments) {
      if (!seg) continue;
      const endsWithNewline = seg.endsWith("\n");
      const last = term.lastElementChild;
      if (last && last.classList.contains("term-line") && last.dataset.incomplete === "true") {
        this._extendLine(last, seg, endsWithNewline);
      } else {
        term.appendChild(this._buildLine(seg, endsWithNewline));
        this._termLineCount += 1;
      }
      if (endsWithNewline) completed.push(term.lastElementChild);
    }

    this._trimTerminalLines();
    this._maybeScrollBottom();
    return completed;
  }

  _trimTerminalLines() {
    const term = this._els.terminal;
    while (this._termLineCount > MAX_LINES && term.firstElementChild) {
      term.firstElementChild.remove();
      this._termLineCount -= 1;
    }
  }

  _appendMarker(label) {
    if (this._paused && this._mode === "live") {
      this._pausedBuffer.push({ kind: "marker", data: label });
      if (this._pausedBuffer.length > MAX_LINES) {
        this._pausedBuffer.splice(0, this._pausedBuffer.length - MAX_LINES);
      }
      this._pausedUnreadLines += 1;
      this._updateCatchUpButton();
      return;
    }

    if (this._speechMode === "all") {
      this._queuePrompt(); // the marker ends the unfinished line above it
      this._queueSpeech(`Marker: ${label}`);
      this._pumpSpeech();
    } else if (this._speechMode === "highlights") {
      this._announcePolite(`Marker: ${label}`);
    }

    this._appendMarkerToDom(label);
  }

  _appendMarkerToDom(label) {
    const term = this._els.terminal;
    const el = document.createElement("div");
    el.className = "term-marker";
    el.textContent = label;
    term.appendChild(el);
    this._termLineCount += 1;
    this._trimTerminalLines();
    this._maybeScrollBottom();
  }

  _maybeScrollBottom() {
    if (this._autoScroll) {
      this._els.terminal.scrollTop = this._els.terminal.scrollHeight;
    }
  }

  // Panes that appear or disappear resize the transcript, so keep it pinned.
  _setSectionHidden(name, hidden) {
    const el = this._els[name];
    if (el.hidden === hidden) return;
    el.hidden = hidden;
    this._maybeScrollBottom();
  }

  _renderCharacter() {
    const masked = this._mask === "blackout";
    const name = masked ? "" : cleanField(this._meta?.character);
    const detail = masked ? "" : formatCharacterDetail(this._gmcp["Char.Status"]);
    this._els["character-name"].textContent = name;
    this._els["character-name"].hidden = !name;
    this._els["character-detail"].textContent = detail;
    this._els["character-detail"].hidden = !detail;
    this._setSectionHidden("character-section", !name && !detail);
    this._renderSubtitle();
  }

  _renderVitals() {
    // Every state transition that re-renders vitals also applies to the character.
    this._renderCharacter();
    const vitals = this._gmcp["Char.Vitals"];
    if (this._mask === "blackout" || !vitals || typeof vitals !== "object") {
      this._setSectionHidden("vitals-section", !vitals || typeof vitals !== "object");
      const valueText = this._mask === "blackout" ? "Masked" : "No data";
      for (const k of ["hp", "mana", "mv"]) {
        this._els[`${k}-row`].hidden = false;
        this._els[`${k}-progress`].hidden = false;
        this._els[`${k}-val`].textContent = this._mask === "blackout" ? "Masked" : "—";
        this._els[`${k}-bar`].style.width = "0%";
        const prog = this._els[`${k}-progress`];
        prog.setAttribute("aria-valuemin", "0");
        prog.setAttribute("aria-valuemax", "100");
        prog.setAttribute("aria-valuenow", "0");
        prog.setAttribute("aria-valuetext", valueText);
      }
      return;
    }

    const update = (key, cur, max) => {
      const c = cur === null || cur === undefined || cur === "" ? NaN : Number(cur);
      const m = max === null || max === undefined || max === "" ? NaN : Number(max);
      const prog = this._els[`${key}-progress`];
      // No value: no row. No maximum: the number alone, since a meter would be invented.
      this._els[`${key}-row`].hidden = !Number.isFinite(c);
      prog.hidden = !(Number.isFinite(m) && m > 0);
      if (!Number.isFinite(c)) {
        this._els[`${key}-val`].textContent = "—";
        this._els[`${key}-bar`].style.width = "0%";
        prog.setAttribute("aria-valuemin", "0");
        prog.setAttribute("aria-valuemax", "100");
        prog.setAttribute("aria-valuenow", "0");
        prog.setAttribute("aria-valuetext", "No data");
        return;
      }
      if (Number.isFinite(m) && m > 0) {
        const pct = Math.max(0, Math.min(100, (c / m) * 100));
        this._els[`${key}-val`].textContent = `${c}/${m}`;
        this._els[`${key}-bar`].style.width = `${pct}%`;
        prog.setAttribute("aria-valuemin", "0");
        prog.setAttribute("aria-valuemax", String(m));
        prog.setAttribute("aria-valuenow", String(c));
        prog.setAttribute("aria-valuetext", `${c} of ${m}`);
      } else {
        this._els[`${key}-val`].textContent = String(c);
        this._els[`${key}-bar`].style.width = "100%";
        prog.setAttribute("aria-valuemin", "0");
        prog.setAttribute("aria-valuemax", String(Math.max(1, c)));
        prog.setAttribute("aria-valuenow", String(c));
        prog.setAttribute("aria-valuetext", String(c));
      }
    };

    update("hp", vitals.hp, vitals.maxhp ?? vitals.max_hp);
    update("mana", vitals.mana, vitals.maxmana ?? vitals.max_mana);
    update("mv", vitals.mv ?? vitals.move, vitals.maxmv ?? vitals.maxmove ?? vitals.max_mv);
    this._setSectionHidden("vitals-section", ["hp", "mana", "mv"].every((k) => this._els[`${k}-row`].hidden));
  }

  _noteActivity() {
    this._lastActivityAt = Date.now();
    this._renderHealth();
  }

  _healthText(now = Date.now()) {
    const client = this._client;
    if (this._liveState === "ended") return "Broadcast ended";

    const delay = this._effectiveDelaySec ?? this._meta?.effective_delay_sec ?? this._meta?.delay_sec;
    const delayText = !Number.isFinite(delay) ? "" : delay > 0 ? `Delayed ${delay}s` : "No added delay";

    let status;
    if (!client?.connected) {
      status = this._liveState === "reconnecting" ? "Disconnected from hub, reconnecting" : "Connecting to hub";
    } else if (this._watchingSince === null) {
      status = "Connected, loading broadcast";
    } else if (this._liveState === "reconnecting") {
      status = "Connected to hub; broadcaster reconnecting";
    } else if (this._liveState !== "live") {
      status = "Connected; broadcast not live yet";
    } else if (client.mask === "blackout") {
      status = "Connected; output hidden by broadcaster";
    } else {
      const age = now - (this._lastActivityAt ?? this._watchingSince);
      if (age < QUIET_AFTER_MS) {
        status = this._lastActivityAt !== null ? "Connected; receiving gameplay"
          : this._termLineCount ? "Connected; showing recent play" : "Connected; waiting for gameplay";
      } else if (this._lastActivityAt === null) {
        status = `Connected; game quiet, no new gameplay since you connected ${formatAge(age)} ago`;
      } else {
        status = `Connected; game quiet, no new gameplay for ${formatAge(age)}`;
      }
    }
    return delayText ? `${delayText} · ${status}` : status;
  }

  // Deliberately not a live region: connection changes are announced by _updateStatus.
  _renderHealth() {
    const el = this._els.health;
    // A script has no connection or delay to report.
    el.hidden = this._mode !== "live" || Boolean(this._synthetic);
    const text = el.hidden ? "" : this._healthText();
    if (el.textContent !== text) el.textContent = text;
  }

  /** The fight on screen, or null while masked, rewound or not fighting. */
  _visibleCombat() {
    const atEdge = this._mode !== "live" || this._dvrPinned;
    return atEdge && this._mask === "none" ? this._combat : null;
  }

  _combatSpeech({ target, condition }, detailed = false) {
    const who = target ? `Fighting ${target}` : "In combat";
    return `${[who, detailed && condition].filter(Boolean).join(", ").replace(/[.!?]$/, "")}.`;
  }

  /**
   * Rooms & Highlights names each new opponent and the end of the fight. Condition
   * changes arrive every round, so they are left to Alt+V. Runs before
   * _renderCombat, which forgets the opponent when a fight leaves the screen.
   */
  _maybeAnnounceCombat(data) {
    if (this._speechMode !== "highlights" || this._paused) return;
    const combat = this._visibleCombat();
    if (combat) {
      if (combat.target === this._lastAnnouncedCombat) return;
      this._lastAnnouncedCombat = combat.target;
      this._announcePolite(this._combatSpeech(combat));
    } else if (this._lastAnnouncedCombat !== null && data?.fighting === false) {
      this._announcePolite("Combat over.");
    }
  }

  _renderCombat() {
    const combat = this._visibleCombat();
    if (!combat) this._lastAnnouncedCombat = null;
    this._els["combat-target"].textContent = combat ? combat.target || "In combat" : "";
    this._els["combat-condition"].textContent = combat?.condition || "";
    this._els["combat-condition"].hidden = !combat?.condition;
    this._setSectionHidden("combat-section", !combat);
  }

  _renderLocation() {
    this._renderCombat();
    const box = this._els["room-content"];
    box.textContent = "";

    // Room names already occur in the transcript. Keep metadata and exits
    // one disclosure away, and respect the viewer's choice across updates.
    const section = this._els["location-section"];
    section.hidden = false;
    if (this._mask === "map" || this._mask === "blackout") {
      const p = document.createElement("p");
      p.className = "masked-notice";
      p.textContent = "Location masked";
      box.appendChild(p);
      return;
    }

    const room = this._gmcp["Room.Info"];
    if (!room || typeof room !== "object") {
      section.hidden = true;
      return;
    }

    const name = document.createElement("p");
    name.className = "room-name";
    name.textContent = room.name || "Unknown Room";
    box.appendChild(name);

    const zoneText = room.zone || room.area || "";
    if (zoneText) {
      const zone = document.createElement("p");
      zone.className = "room-zone";
      zone.textContent = room.num != null ? `${zoneText} · #${room.num}` : zoneText;
      box.appendChild(zone);
    }

    const rawExits = Array.isArray(room.exits)
      ? room.exits
      : room.exits && typeof room.exits === "object"
        ? Object.keys(room.exits)
        : [];
    const exits = rawExits.map((ex) => cleanField(ex, 24)).filter(Boolean).slice(0, MAX_EXITS);
    if (exits.length > 0) {
      const row = document.createElement("div");
      row.className = "exits-row";
      const label = document.createElement("span");
      label.className = "exits-label";
      label.textContent = "Exits:";
      row.appendChild(label);
      for (const ex of exits) {
        const chip = document.createElement("span");
        chip.className = "exit-chip";
        chip.textContent = ex;
        row.appendChild(chip);
      }
      box.appendChild(row);
    }
  }

  _renderAgent() {
    const isAI = this._meta?.broadcaster_type === "ai";
    const show = isAI || this._agentTrace.length > 0;
    this._els["agent-section"].hidden = !show;
    if (!show) return;

    const agent = this._meta?.agent;
    if (agent && (agent.name || agent.model || agent.goal)) {
      this._els["agent-meta"].hidden = false;
      this._els["agent-name"].textContent = agent.name || this._meta?.character || "AI Agent";
      this._els["agent-model"].textContent = agent.model || "";
      if (agent.goal && this._mask !== "map" && this._mask !== "blackout") {
        this._els["agent-goal"].textContent = agent.goal;
        this._els["agent-goal"].hidden = false;
      } else {
        this._els["agent-goal"].hidden = true;
      }
    } else {
      this._els["agent-meta"].hidden = true;
    }

    const feed = this._els["trace-feed"];
    feed.textContent = "";

    if (this._mask === "blackout" || this._mask === "map") {
      const p = document.createElement("p");
      p.className = "masked-notice";
      p.textContent =
        this._mask === "blackout"
          ? "Agent trace masked during blackout."
          : "Agent trace masked while location is masked.";
      feed.appendChild(p);
      return;
    }

    for (const entry of this._agentTrace.slice(0, 20)) {
      const item = document.createElement("div");
      item.className = "trace-item";

      const top = document.createElement("div");
      top.className = "trace-top";

      const choice = document.createElement("span");
      choice.className = "trace-choice";
      choice.textContent = entry.choice || "—";
      top.appendChild(choice);

      if (entry.step != null) {
        const step = document.createElement("span");
        step.className = "trace-step";
        step.textContent = `step ${entry.step}`;
        top.appendChild(step);
      }
      item.appendChild(top);

      if (Array.isArray(entry.candidates) && entry.candidates.length > 0) {
        const cands = document.createElement("div");
        cands.className = "trace-cands";
        for (const c of entry.candidates) {
          const chip = document.createElement("span");
          chip.className = "cand-chip";
          chip.textContent = String(c);
          if (String(c) === String(entry.choice)) {
            chip.dataset.chosen = "true";
          }
          cands.appendChild(chip);
        }
        item.appendChild(cands);
      }

      if (entry.note) {
        const note = document.createElement("p");
        note.className = "trace-note";
        note.textContent = entry.note;
        item.appendChild(note);
      }

      feed.appendChild(item);
    }
  }
}

if (typeof customElements !== "undefined" && !customElements.get("mudcast-player")) {
  customElements.define("mudcast-player", MUDcastPlayer);
}
