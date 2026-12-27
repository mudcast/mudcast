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
  stripAnsi,
} = __core;

const MAX_DVR_FRAMES = 5000;

const STORAGE_SPEECH_MODE_KEY = "mudcast.speechMode";
const STORAGE_FONT_SIZE_KEY = "mudcast.fontSize";
const STORAGE_LINE_SPACING_KEY = "mudcast.lineSpacing";
const MIN_FONT_SIZE = 12;
const MAX_FONT_SIZE = 28;
const DEFAULT_FONT_SIZE = 14;
const FONT_SIZE_STEP = 2;
const MAX_SR_NODES = 12;

export const STYLES = `
:host {
  display: block;
  container-type: inline-size;
  font-family: var(--mc-font-sans, "Source Serif 4", Charter, Georgia, serif);
  font-size: 14px;
  line-height: 1.45;
  box-sizing: border-box;
  height: 100%;
  min-height: 460px;

  /* Dark theme defaults (internal aliases so external --mc-* overrides inherit freely) */
  --_bg: var(--mc-bg, #0f1116);
  --_surface: var(--mc-surface, #151821);
  --_surface-alt: var(--mc-surface-alt, #1b1f2b);
  --_border: var(--mc-border, #262c3a);
  --_border-strong: var(--mc-border-strong, #384154);
  --_ink: var(--mc-ink, #e9e4da);
  --_ink-muted: var(--mc-ink-muted, #9299a8);
  --_accent: var(--mc-accent, #c43b33);
  --_accent-hover: var(--mc-accent-hover, #a62f28);
  --_accent-ink: var(--mc-accent-ink, #f7f2ea);
  --_live: var(--mc-live, #3fb950);
  --_live-text: var(--mc-live-text, #6ad97a);
  --_warn: var(--mc-warn, #d4a259);
  --_ai: var(--mc-ai, #d4a259);
  --_ai-bg: var(--mc-ai-bg, rgba(212, 162, 89, 0.1));
  --_pill-bg: var(--mc-pill-bg, rgba(255, 255, 255, 0.04));
  --_radius: var(--mc-radius, 3px);
  --_term-bg: var(--mc-term-bg, #08090c);
  --_term-ink: var(--mc-term-ink, #dcd6c8);
  --_term-dim: var(--mc-term-dim, #7e8494);
  --_term-select: var(--mc-term-select, #2f3a4d);
  --_hp: var(--mc-hp, #d9534f);
  --_mana: var(--mc-mana, #5b9bd5);
  --_mv: var(--mc-mv, #6abf69);
  --_track: var(--mc-track, rgba(255, 255, 255, 0.08));
  --_font-display: var(--mc-font-display, "DM Serif Display", "Iowan Old Style", Georgia, serif);
  --_font-mono: var(--mc-font-mono, "JetBrains Mono", "Fira Code", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace);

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
  border: 1px solid var(--_border-strong);
  border-radius: var(--_radius);
  background: var(--_bg);
  color: var(--_ink);
  overflow: hidden;
}

/* ---- Top Bar ---- */
.topbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.65rem 1rem;
  padding: 0.65rem 0.9rem;
  background: var(--_surface);
  border-bottom: 1px solid var(--_border);
}

.status-badge {
  display: inline-flex;
  align-items: center;
  gap: 0.4rem;
  padding: 0.18rem 0.5rem;
  border: 1px solid var(--_border);
  border-radius: var(--_radius);
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  font-weight: 700;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  background: var(--_pill-bg);
  color: var(--_ink-muted);
  white-space: nowrap;
}

.status-badge[data-state="live"] {
  border-color: var(--_live);
  color: var(--_live-text);
}

.status-badge[data-state="replay"] {
  border-color: var(--_warn);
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
  flex: 1 1 200px;
}

.stream-title {
  margin: 0;
  font-family: var(--_font-display);
  font-size: 1.08rem;
  font-weight: 400;
  line-height: 1.2;
  letter-spacing: 0.01em;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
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
  padding: 0.2rem 0.55rem;
  border: 1px solid var(--_border);
  border-radius: var(--_radius);
  background: var(--_pill-bg);
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  letter-spacing: 0.02em;
  color: var(--_ink-muted);
  white-space: nowrap;
}

.cap-pill[data-verified="true"] {
  color: var(--_ink);
  border-color: var(--_border-strong);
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

/* ---- Stage Grid ---- */
.stage {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 310px;
  min-height: 0;
  overflow: hidden;
}

/* ---- Terminal Pane ---- */
.terminal-wrap {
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
  padding: 0.9rem 1rem 1.2rem;
  font-family: var(--_font-mono);
  font-size: var(--_term-font-size, 14px);
  line-height: var(--_term-line-height, 1.4);
  white-space: pre-wrap;
  word-break: break-word;
  overflow-wrap: anywhere;
  user-select: text;
  -webkit-user-select: text;
  scrollbar-gutter: stable;
}

.terminal-scroll ::selection {
  background: var(--_term-select);
  color: #ffffff;
}

.term-line {
  min-height: 1em;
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
  user-select: none;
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

/* ---- Side HUD Panel ---- */
.hud {
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow-y: auto;
  background: var(--_surface);
  border-left: 1px solid var(--_border);
}

.hud-section {
  padding: 0.8rem 0.9rem;
  border-bottom: 1px solid var(--_border);
}

.hud-section[hidden] {
  display: none;
}

.hud-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 0 0 0.55rem;
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  font-weight: 700;
  letter-spacing: 0.1em;
  text-transform: uppercase;
  color: var(--_ink-muted);
}

summary.hud-heading {
  list-style: none;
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

/* Vitals */
.vital-row {
  margin-bottom: 0.45rem;
}

.vital-row:last-child {
  margin-bottom: 0;
}

.vital-label-row {
  display: flex;
  justify-content: space-between;
  font-family: var(--_font-mono);
  font-size: 0.74rem;
  margin-bottom: 0.18rem;
}

.vital-name {
  color: var(--_ink-muted);
  text-transform: uppercase;
  letter-spacing: 0.05em;
}

.vital-val {
  color: var(--_ink);
  font-variant-numeric: tabular-nums;
}

.vital-track {
  height: 7px;
  background: var(--_track);
  border-radius: var(--_radius);
  overflow: hidden;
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
  margin: 0.15rem 0 0.5rem;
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
  padding: 0.1rem 0.42rem;
  border: 1px solid var(--_border);
  border-radius: var(--_radius);
  background: var(--_pill-bg);
  font-family: var(--_font-mono);
  font-size: 0.68rem;
  text-transform: uppercase;
  letter-spacing: 0.05em;
}

.masked-notice {
  margin: 0;
  padding: 0.45rem 0.55rem;
  border: 1px dashed var(--_border-strong);
  background: var(--_pill-bg);
  font-family: var(--_font-mono);
  font-size: 0.72rem;
  color: var(--_ink-muted);
}

/* AI Trace */
.agent-section {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  min-height: 0;
  border-bottom: none;
}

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
  gap: 0.6rem 1rem;
  padding: 0.55rem 0.9rem;
  background: var(--_surface);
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
  border: 1px solid var(--_live);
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
  border: 1px solid var(--_border-strong);
  border-radius: var(--_radius);
  background: transparent;
  color: var(--_ink);
  font-family: var(--_font-mono);
  font-size: 0.7rem;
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

/* Narrow layouts: intrinsic heights, page-level scrolling, collapsible HUD.
   The terminal keeps its own bounded scroll region instead of competing with page scroll.
   Must stay last: these selectors rely on source order to override the base rules. */
@container (max-width: 780px) {
  .player {
    height: auto;
    min-height: 0;
  }
  .stage {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: auto auto;
    overflow: visible;
  }
  .terminal-wrap {
    min-height: 220px;
  }
  .terminal-scroll {
    max-height: 24rem;
  }
  .hud {
    border-left: none;
    border-top: 1px solid var(--_border);
    overflow-y: visible;
    max-height: none;
  }
  .hud-section {
    padding: 0.6rem 0.8rem;
  }
  .trace-feed {
    overflow-y: visible;
    max-height: none;
  }
  .agent-section {
    flex: 0 0 auto;
  }
}
`;

export const TEMPLATE_HTML = `
<style>${STYLES}</style>
<div class="player">
  <div class="sr-only" data-el="sr-polite" aria-live="polite" aria-atomic="false"></div>
  <div class="sr-only" data-el="sr-assertive" aria-live="assertive" aria-atomic="true"></div>
  <!-- Dedicated safety/connectivity region: independent of narration speech mode. -->
  <div class="sr-only" data-el="sr-safety" role="alert" aria-live="assertive" aria-atomic="true"></div>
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

    <aside class="hud" part="hud" aria-label="Stream HUD">
      <details class="hud-section" open>
        <summary class="hud-heading">Vitals <span class="hud-chevron" aria-hidden="true"></span></summary>
        <div class="vital-row">
          <div class="vital-label-row"><span class="vital-name">HP</span><span class="vital-val" data-el="hp-val">—</span></div>
          <div class="vital-track" role="progressbar" aria-label="Hit points" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0" aria-valuetext="No data" data-el="hp-progress"><div class="vital-fill" data-kind="hp" data-el="hp-bar"></div></div>
        </div>
        <div class="vital-row">
          <div class="vital-label-row"><span class="vital-name">Mana</span><span class="vital-val" data-el="mana-val">—</span></div>
          <div class="vital-track" role="progressbar" aria-label="Mana" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0" aria-valuetext="No data" data-el="mana-progress"><div class="vital-fill" data-kind="mana" data-el="mana-bar"></div></div>
        </div>
        <div class="vital-row">
          <div class="vital-label-row"><span class="vital-name">Move</span><span class="vital-val" data-el="mv-val">—</span></div>
          <div class="vital-track" role="progressbar" aria-label="Move points" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0" aria-valuetext="No data" data-el="mv-progress"><div class="vital-fill" data-kind="mv" data-el="mv-bar"></div></div>
        </div>
      </details>

      <details class="hud-section" open>
        <summary class="hud-heading">Location <span class="hud-chevron" aria-hidden="true"></span></summary>
        <div data-el="room-content">
          <p class="masked-notice">Awaiting Room.Info…</p>
        </div>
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
    </aside>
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
      <button type="button" class="ctrl-btn" data-el="pause-btn" aria-pressed="false" title="Pause or resume feed (Alt+P)">Pause Feed</button>
      <label class="ctrl-label">
        <span>Speech</span>
        <select class="ctrl-select" data-el="speech-mode" aria-label="Screen-reader speech mode">
          <option value="off">Off</option>
          <option value="highlights">Rooms &amp; Highlights</option>
          <option value="all">All lines</option>
        </select>
      </label>
      <div class="font-size-group" role="group" aria-label="Terminal font size">
        <button type="button" class="ctrl-btn" data-el="font-dec" aria-label="A- (decrease terminal font size)" title="Decrease terminal font size">A-</button>
        <span class="font-size-val" data-el="font-size-val" aria-live="off">14px</span>
        <button type="button" class="ctrl-btn" data-el="font-inc" aria-label="A+ (increase terminal font size)" title="Increase terminal font size">A+</button>
      </div>
      <button type="button" class="ctrl-btn" data-el="spacing-btn" aria-pressed="false" title="Toggle line spacing">Spacing: Compact</button>
      <button type="button" class="ctrl-btn" data-el="keys-btn" aria-haspopup="dialog" title="Keyboard shortcuts and spoken status (Alt+/)">Keys (?)</button>
    </div>

    <div class="actions-bar">
      <span class="clip-feedback" data-el="clip-feedback" role="status" aria-live="polite" hidden></span>
      <button type="button" class="ctrl-btn" data-el="save-clip-btn" disabled hidden>Save Clip</button>
      <a class="ctrl-btn" data-el="clip-link" aria-disabled="true" download hidden>Download .mcast</a>
      <button type="button" class="ctrl-btn" data-el="load-file-btn">Load .mcast file</button>
      <input type="file" class="file-input-hidden" hidden aria-label="Load local .mcast replay" data-el="file-input" accept=".mcast,.ndjson,.json,text/plain" />
    </div>
  </footer>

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
          <tr><td><kbd>Alt+P</kbd></td><td>Pause / resume live feed (buffers unread lines)</td></tr>
          <tr><td><kbd>Alt+C</kbd></td><td>Catch up and jump to live</td></tr>
          <tr><td><kbd>Alt+V</kbd></td><td>Speak current vitals (HP, Mana, Move)</td></tr>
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
      <p class="clip-intro">Review what will be published before saving.</p>
      <dl class="clip-facts">
        <dt>Stream</dt>
        <dd data-el="clip-fact-stream">—</dd>
        <dt>Time range</dt>
        <dd data-el="clip-fact-range">—</dd>
        <dt>Visibility</dt>
        <dd>Saved clips are public: anyone with the link can watch them on this hub.</dd>
        <dt>Deletion</dt>
        <dd>Clips are stored on the hub. Removal is handled by the hub operator — contact them to delete a clip.</dd>
      </dl>
      <div class="clip-actions">
        <button type="button" class="play-cta" data-el="clip-confirm">Save Clip</button>
      </div>
    </div>
  </dialog>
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
  static observedAttributes = ["stream-id", "hub-url", "theme"];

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
    this._meta = null;
    this._mask = "none";
    this._effectiveDelaySec = null;
    this._gmcp = {};
    this._agentTrace = [];
    this._autoScroll = true;
    this._termLineCount = 0;
    this._activeStreamId = "";
    this._activeHubUrl = "";

    this._paused = false;
    this._pausedBuffer = [];
    this._pausedUnreadLines = 0;
    this._lastAnnouncedRoomKey = "";
    this._assertiveTimer = null;

    this._dvr = new LiveDvrBuffer({ maxFrames: MAX_DVR_FRAMES, maxLines: MAX_LINES });
    this._dvrPinned = true;
    this._dvrIndex = 0;
    this._liveState = "idle";
    this._clipFeedbackTimer = null;
    this._savingClip = false;
    this._blackoutFocusStolen = false;
    this._safetyTimer = null;
    this._lastStatusState = "";

    const savedSpeech = readStorage(STORAGE_SPEECH_MODE_KEY);
    this._speechMode = savedSpeech === "all" || savedSpeech === "highlights" ? savedSpeech : "off";

    const savedFontSize = Number(readStorage(STORAGE_FONT_SIZE_KEY));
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
    this._els["load-file-btn"].hidden = this.hasAttribute("external-clip-controls");
    if (typeof document !== "undefined") {
      document.addEventListener("keydown", this._onDocumentKeyDown);
    }
    if (this.streamId && !this._client && !this._replayer) {
      this.loadStream(this.streamId, this.hubUrl);
    }
  }

  disconnectedCallback() {
    if (typeof document !== "undefined") {
      document.removeEventListener("keydown", this._onDocumentKeyDown);
    }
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
      this._els["jump-btn"].hidden = this._paused || this._autoScroll;
    });

    const agentSummary = this.shadowRoot.querySelector(".agent-section > summary");
    const escapeTargets = [
      [term, [this._els["pause-btn"], this._els["keys-btn"]]],
      [this._els["trace-feed"], [agentSummary]],
    ];
    for (const [region, targets] of escapeTargets) {
      region.addEventListener("keydown", (e) => {
        if (e.key !== "Escape" || e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey) return;
        const next = targets.find((el) => el && !el.hidden && !el.disabled);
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
      this._closeClipDialog();
      this._performClipSave();
    });

    this._els["clip-cancel"].addEventListener("click", () => {
      this._closeClipDialog();
    });

    this._els["clip-dialog"].addEventListener("cancel", (e) => {
      e.preventDefault();
      this._closeClipDialog();
    });

    this._els["clip-dialog"].addEventListener("close", () => {
      const btn = this._els["save-clip-btn"];
      if (!btn.hidden) btn.focus({ preventScroll: true });
    });

    this._els["dvr-live-btn"].addEventListener("click", () => {
      this._goLive(true);
    });

    this._els["dvr-scrubber"].addEventListener("input", (e) => {
      const target = Number(e.target.value);
      this._syncSliderVars(e.target);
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
      if (!this._replayer) return;
      if (this._replayer.playing) {
        this._replayer.pause();
        this._els["replay-toggle"].textContent = "Play";
      } else {
        this._replayer.play();
        this._els["replay-toggle"].textContent = "Pause";
      }
    });

    this._els["replay-stop"].addEventListener("click", () => {
      if (!this._replayer) return;
      this._replayer.stop();
      this._els["replay-toggle"].textContent = "Play";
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
      this._replayer.seek(Number(e.target.value));
    });
  }

  _syncSliderVars(slider) {
    if (!slider) return;
    slider.style.setProperty("--attr-min", slider.min || "0");
    slider.style.setProperty("--attr-max", slider.max || "1");
    slider.style.setProperty("--control-value", slider.value || "0");
  }

  _shouldHandleShortcut(e) {
    if (!e.altKey || e.ctrlKey || e.metaKey) return false;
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
    if (normalized === "off") {
      this._clearPolite();
    }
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
    this._els["font-dec"].disabled = clamped <= MIN_FONT_SIZE;
    this._els["font-inc"].disabled = clamped >= MAX_FONT_SIZE;
    if (persist) {
      writeStorage(STORAGE_FONT_SIZE_KEY, clamped);
    }
  }

  _applyLineSpacing(mode, persist = true) {
    const normalized = mode === "relaxed" ? "relaxed" : "compact";
    this._lineSpacing = normalized;
    this._els.terminal.style.setProperty("--_term-line-height", normalized === "relaxed" ? "1.75" : "1.4");
    const isRelaxed = normalized === "relaxed";
    this._els["spacing-btn"].setAttribute("aria-pressed", String(isRelaxed));
    this._els["spacing-btn"].textContent = isRelaxed ? "Spacing: Relaxed" : "Spacing: Compact";
    if (persist) {
      writeStorage(STORAGE_LINE_SPACING_KEY, normalized);
    }
  }

  _clearPolite() {
    this._els["sr-polite"].textContent = "";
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

  _announcePolite(text) {
    if (this._paused || this._speechMode === "off" || this._mask === "blackout") return;
    const clean = stripAnsi(text).replace(/\s+/g, " ").trim();
    if (!clean) return;
    const region = this._els["sr-polite"];
    const node = document.createElement("div");
    node.textContent = clean;
    region.appendChild(node);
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
    this._announceAssertive(formatVitalsSpeech(this._gmcp));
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
    this._els["pause-btn"].textContent = "Pause Feed";
    this._els["catchup-btn"].hidden = true;
  }

  _updateCatchUpButton() {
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

  _togglePause() {
    if (this._mode === "replay" && this._replayer) {
      if (this._replayer.playing) {
        this._replayer.pause();
        this._els["replay-toggle"].textContent = "Play";
        this._els["pause-btn"].setAttribute("aria-pressed", "true");
        this._els["pause-btn"].textContent = "Resume Feed";
        this._announceAssertive("Replay paused");
      } else {
        this._replayer.play();
        this._els["replay-toggle"].textContent = "Pause";
        this._els["pause-btn"].setAttribute("aria-pressed", "false");
        this._els["pause-btn"].textContent = "Pause Feed";
        this._announceAssertive("Replay resumed");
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
      this._els["pause-btn"].textContent = "Resume Feed";
      this._clearPolite();
      this._updateCatchUpButton();
      this._announceAssertive("Live feed paused");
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
    if (this._mode === "live" && !this._dvrPinned) {
      this._goLive(true);
      return;
    }
    const wasPaused = this._paused;
    this._paused = false;
    this._els["pause-btn"].setAttribute("aria-pressed", "false");
    this._els["pause-btn"].textContent = "Pause Feed";
    this._els["catchup-btn"].hidden = true;
    if (wasPaused && this._pausedBuffer.length > 0) {
      this._flushPausedBuffer();
    }
    this._autoScroll = true;
    this._els.terminal.scrollTop = this._els.terminal.scrollHeight;
    this._els["jump-btn"].hidden = true;
    if (wasPaused) {
      this._announceAssertive("Resumed live feed");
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
        const div = document.createElement("div");
        div.className = "term-line";
        div.innerHTML = ansiToHtml(raw.replace(/\r?\n$/, ""));
        if (i === sliced.length - 1 && !raw.endsWith("\n")) {
          div.dataset.incomplete = "true";
        }
        frag.appendChild(div);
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

    if (this._dvrPinned || value >= total) {
      liveBtn.dataset.live = "true";
      liveLabel.textContent = "LIVE";
      offsetEl.textContent = "LIVE";
      scrubber.setAttribute("aria-valuetext", "Live edge");
    } else {
      const offsetMs = this._dvr.offsetMsAt(value);
      const label = offsetMs >= 1000 ? formatRelativeOffset(offsetMs) : "DVR";
      liveBtn.dataset.live = "false";
      liveLabel.textContent = "Go Live";
      offsetEl.textContent = label;
      const sec = Math.max(1, Math.floor(offsetMs / 1000));
      scrubber.setAttribute("aria-valuetext", `${sec} second${sec === 1 ? "" : "s"} behind live`);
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
    this._els["pause-btn"].textContent = "Pause Feed";
    this._els["catchup-btn"].hidden = true;
    this._autoScroll = true;
    this._els.terminal.scrollTop = this._els.terminal.scrollHeight;
    this._els["jump-btn"].hidden = true;
    this._updateDvrUi();
    if (announce && wasScrubbed) {
      this._announceAssertive("Returned to live edge");
    }
  }

  _setClipFeedback(message, { isError = false, linkHref = "", linkLabel = "" } = {}) {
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
    this._clipFeedbackTimer = setTimeout(() => {
      this._clipFeedbackTimer = null;
      el.hidden = true;
    }, 8000);
  }

  // Consent gate: disclose time range, public visibility, and deletion terms
  // before anything is published to the hub.
  _saveClip() {
    if (this._savingClip || this._mode !== "live" || !this._activeStreamId) return;
    if (!safeHttpUrl(this._activeHubUrl)) return;
    this._els["clip-fact-stream"].textContent = this._els.title.textContent || "Untitled Broadcast";
    this._els["clip-fact-range"].textContent = this._clipRangeLabel();
    const dialog = this._els["clip-dialog"];
    if (typeof dialog.showModal === "function") {
      dialog.showModal();
    } else {
      dialog.setAttribute("open", "");
    }
    this.dispatchEvent(new CustomEvent("clip-consent-requested"));
  }

  _clipRangeLabel() {
    const range = typeof this._dvr.timeRange === "function" ? this._dvr.timeRange() : null;
    if (!range) {
      return "Only the live edge is available (no buffered history yet).";
    }
    return formatClipTimeRange(range.startMs, range.endMs);
  }

  async _performClipSave() {
    if (this._savingClip || this._mode !== "live" || !this._activeStreamId) return;
    const safeBase = safeHttpUrl(this._activeHubUrl);
    if (!safeBase) return;
    const btn = this._els["save-clip-btn"];
    this._savingClip = true;
    btn.disabled = true;
    btn.textContent = "Saving…";
    try {
      const base = safeBase.replace(/\/+$/, "");
      const resp = await fetch(`${base}/v1/streams/${encodeURIComponent(this._activeStreamId)}/clips`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ title: this._meta?.title || "" }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) {
        this._setClipFeedback(data.message || "Could not save clip.", { isError: true });
        return;
      }
      let absUrl = "";
      if (data.clip_url) {
        try {
          absUrl = safeHttpUrl(new URL(data.clip_url, base).href) || "";
        } catch {
          absUrl = "";
        }
      } else if (data.clip_id) {
        absUrl = safeHttpUrl(`${base}/clip/${encodeURIComponent(data.clip_id)}`) || "";
      }

      let copied = false;
      if (absUrl && typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
        try {
          await navigator.clipboard.writeText(absUrl);
          copied = true;
        } catch {
          copied = false;
        }
      }

      if (copied) {
        this._setClipFeedback("Clip saved — link copied! ", { linkHref: absUrl, linkLabel: "Open" });
      } else if (absUrl) {
        this._setClipFeedback("Clip saved: ", { linkHref: absUrl, linkLabel: "Open clip" });
      } else {
        this._setClipFeedback("Clip saved!");
      }
      this.dispatchEvent(new CustomEvent("clip-saved", { detail: { ...data, abs_clip_url: absUrl } }));
    } catch {
      this._setClipFeedback("Network error saving clip.", { isError: true });
    } finally {
      this._savingClip = false;
      btn.textContent = "Save Clip";
      this._updateClipLink();
    }
  }

  disconnect() {
    if (this._client) {
      this._client.disconnect();
      this._client = null;
    }
    if (this._replayer) {
      this._replayer.pause();
      this._replayer = null;
    }
  }

  loadStream(streamId, hubUrl = this.hubUrl) {
    if (!streamId) return;
    this.disconnect();
    this._mode = "live";
    this._activeStreamId = streamId;
    this._activeHubUrl = hubUrl || window.location.origin;
    this._els["replay-bar"].hidden = true;
    this._els["dvr-bar"].hidden = false;
    this._els.viewers.hidden = false;
    this._els["pause-btn"].hidden = false;

    if (this.getAttribute("stream-id") !== streamId) {
      this.setAttribute("stream-id", streamId);
    }

    this._meta = null;
    this._mask = "none";
    this._effectiveDelaySec = null;
    this._gmcp = {};
    this._agentTrace = [];
    this._lastAnnouncedRoomKey = "";
    this._dvr = new LiveDvrBuffer({ maxFrames: MAX_DVR_FRAMES, maxLines: MAX_LINES });
    this._dvrPinned = true;
    this._dvrIndex = 0;
    this._liveState = "connecting";
    this._setClipFeedback("");
    this._resetPauseState();
    this._clearPolite();
    this._clearTerminal();
    this._showTerminalMessage(`Connecting to stream "${streamId}"…`);
    this._updateStatus("connecting", "Connecting");
    this._announceSafety(`Connecting to stream "${streamId}"…`);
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
      this._meta = init.meta || null;
      this._mask = init.mask || "none";
      this._effectiveDelaySec = typeof init.effective_delay_sec === "number" ? init.effective_delay_sec : null;
      this._gmcp = { ...(init.gmcp_latest || {}) };
      if (this._mask === "map" || this._mask === "blackout") {
        delete this._gmcp["Room.Info"];
      }
      this._agentTrace =
        this._mask === "map" || this._mask === "blackout" || !Array.isArray(init.recent_agent)
          ? []
          : [...init.recent_agent].reverse();
      this._dvr.reset(init, Date.now());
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
    });

    client.addEventListener("output", (e) => {
      const frame = e.detail.frame || { code: "o", data: e.detail.text };
      this._dvr.push(frame, Date.now());
      if (this._dvrPinned) {
        this._appendOutput(e.detail.text);
      }
      this._updateDvrUi();
    });

    client.addEventListener("gmcp", (e) => {
      const frame = e.detail.frame || { code: "g", data: { pkg: e.detail.pkg, data: e.detail.data } };
      this._dvr.push(frame, Date.now());
      if (this._dvrPinned) {
        this._gmcp[e.detail.pkg] = e.detail.data;
        if (e.detail.pkg === "Char.Vitals") this._renderVitals();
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
      this._agentTrace = [];
      this._lastAnnouncedRoomKey = "";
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
      if (mask === "blackout" && !this._dvrPinned) {
        // Immediately enforce blackout even if scrubbed backwards so masked content is never shown.
        this._applyMaskUpdate("blackout");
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
    });

    client.addEventListener("viewers", (e) => {
      this._els.viewers.textContent = `${e.detail.viewerCount ?? 0} watching`;
    });

    client.addEventListener("ended", (e) => {
      this._liveState = "ended";
      if (this._dvrPinned) {
        this._updateStatus("ended", `Ended (${e.detail.reason || "stopped"})`);
      }
    });

    client.addEventListener("error", (e) => {
      const msg = e.detail?.message || "Connection error";
      if (!this._meta) {
        this._showTerminalMessage(`Stream notice: ${msg}`);
      }
    });

    client.connect();
  }

  loadReplay(ndjsonText, options = { autoplay: true }) {
    return this.loadMcast(ndjsonText, options);
  }

  loadMcast(ndjsonText, options = { autoplay: true }) {
    const parsed = parseMcast(ndjsonText);
    this.disconnect();
    this._mode = "replay";
    this._activeStreamId = "";
    this.removeAttribute("stream-id");

    const replayer = new McastReplayer(parsed);
    this._replayer = replayer;
    this._meta = replayer.meta;
    this._mask = "none";
    this._effectiveDelaySec = null;
    this._gmcp = {};
    this._agentTrace = [];
    this._lastAnnouncedRoomKey = "";
    this._dvrPinned = true;
    this._setClipFeedback("");
    this._resetPauseState();
    this._clearPolite();

    this._els["dvr-bar"].hidden = true;
    this._els["replay-bar"].hidden = false;
    this._els.viewers.hidden = true;
    this._els["pause-btn"].hidden = true;
    this._els.scrubber.max = String(replayer.frames.length);
    this._els.scrubber.value = "0";
    this._syncSliderVars(this._els.scrubber);
    this._els["time-label"].textContent = `00:00 / ${formatDuration(replayer.durationMs)}`;
    const autoplay = options.autoplay !== false;
    this._els["replay-toggle"].textContent = autoplay ? "Pause" : "Play";
    this._els["pause-btn"].setAttribute("aria-pressed", String(!autoplay));
    this._els["pause-btn"].textContent = autoplay ? "Pause Feed" : "Resume Feed";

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

    replayer.addEventListener("init", (e) => {
      const init = e.detail;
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
      if (e.detail.pkg === "Char.Vitals") this._renderVitals();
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
      this._agentTrace = [];
      this._lastAnnouncedRoomKey = "";
    });

    replayer.addEventListener("status", (e) => {
      const { state, mask } = e.detail || {};
      if (mask) {
        this._applyMaskUpdate(mask);
      }
      if (state === "ended") {
        this._updateStatus("ended", "Replay ended");
        this._els["replay-toggle"].textContent = "Play";
        this._els["pause-btn"].setAttribute("aria-pressed", "true");
        this._els["pause-btn"].textContent = "Resume Feed";
      } else if (state === "paused") {
        this._updateStatus("replay", "Paused");
        this._els["replay-toggle"].textContent = "Play";
        this._els["pause-btn"].setAttribute("aria-pressed", "true");
        this._els["pause-btn"].textContent = "Resume Feed";
      } else if (state === "replay") {
        this._updateStatus("replay", "Replay");
        this._els["replay-toggle"].textContent = "Pause";
        this._els["pause-btn"].setAttribute("aria-pressed", "false");
        this._els["pause-btn"].textContent = "Pause Feed";
      } else if (state === "stopped") {
        this._updateStatus("replay", "Stopped");
        this._els["replay-toggle"].textContent = "Play";
        this._els["pause-btn"].setAttribute("aria-pressed", "true");
        this._els["pause-btn"].textContent = "Resume Feed";
      }
    });

    replayer.addEventListener("progress", (e) => {
      this._els.scrubber.value = String(e.detail.index);
      this._syncSliderVars(this._els.scrubber);
      this._els["time-label"].textContent = `${formatDuration(e.detail.elapsedMs)} / ${formatDuration(e.detail.durationMs)}`;
    });

    replayer.addEventListener("ended", () => {
      this._updateStatus("ended", "Replay ended");
      this._els["replay-toggle"].textContent = "Play";
      this._els["pause-btn"].setAttribute("aria-pressed", "true");
      this._els["pause-btn"].textContent = "Resume Feed";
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
    if (mask === "map" || mask === "blackout") {
      delete this._gmcp["Room.Info"];
      this._agentTrace = [];
      this._lastAnnouncedRoomKey = "";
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
    this._els["status-badge"].dataset.state = normalized;
    this._els["status-text"].textContent = label.charAt(0).toUpperCase() + label.slice(1);
    if (this._mode === "live" && normalized !== this._lastStatusState) {
      const prev = this._lastStatusState;
      this._lastStatusState = normalized;
      if (normalized === "reconnecting") {
        this._announceSafety("Connection lost. Reconnecting…");
      } else if (normalized === "ended") {
        this._announceSafety("Stream ended.");
      } else if (normalized === "live" && (prev === "reconnecting" || prev === "connecting")) {
        this._announceSafety("Connected. Live feed resumed.");
      }
    }
  }

  _renderCapPill() {
    if (!this._meta) {
      this._els["cap-pill"].hidden = true;
      return;
    }
    const caps = formatCapabilities(this._meta, this._effectiveDelaySec);
    this._els["cap-pill"].textContent = caps.label;
    this._els["cap-pill"].dataset.verified = String(caps.verified);
    this._els["cap-pill"].hidden = !caps.label;
  }

  _renderMeta() {
    const meta = this._meta;
    if (!meta) return;
    this._els.title.textContent = meta.title || "Untitled Broadcast";

    const who = meta.character || meta.broadcaster || "Unknown";
    const mud = meta.mud_name || meta.mud || "";
    this._els.subtitle.textContent = mud ? `${who} · ${mud}` : who;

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

  _updateClipLink() {
    const link = this._els["clip-link"];
    const saveBtn = this._els["save-clip-btn"];
    const allowClips = !this.hasAttribute("external-clip-controls") && this._meta?.retention?.allow_clips === true;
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
      // Hide unavailable clip actions instead of showing duplicate disabled controls.
      link.removeAttribute("href");
      link.setAttribute("aria-disabled", "true");
      link.title = allowClips ? "Available for live streams" : "Clips disabled by broadcaster";
      link.hidden = true;
      if (saveBtn) {
        saveBtn.disabled = true;
        saveBtn.title = allowClips ? "Available for live streams" : "Clips disabled by broadcaster";
        saveBtn.hidden = true;
      }
    }
  }

  _updateBlackout({ announce = true } = {}) {
    const isBlackout = this._mask === "blackout";
    const overlay = this._els.blackout;
    const wasBlackout = !overlay.hidden;
    overlay.hidden = !isBlackout;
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
      if (announce && !wasBlackout) {
        this._announceSafety("Broadcast blacked out. Terminal output is temporarily suppressed.");
      }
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
      const div = document.createElement("div");
      div.className = "term-line";
      div.innerHTML = ansiToHtml(raw.replace(/\r?\n$/, ""));
      if (i === sliced.length - 1 && !raw.endsWith("\n")) {
        div.dataset.incomplete = "true";
      }
      frag.appendChild(div);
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
    const key = `${room.num ?? ""}|${room.name ?? ""}|${room.zone ?? room.area ?? ""}`;
    if (key === this._lastAnnouncedRoomKey) return;
    this._lastAnnouncedRoomKey = key;
    this._announcePolite(formatRoomSpeech(this._gmcp, this._mask));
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

    this._appendOutputToDom(text);

    if (this._speechMode === "all") {
      const plain = stripAnsi(text);
      for (const line of plain.split("\n")) {
        const trimmed = line.trim();
        if (trimmed) {
          this._announcePolite(trimmed);
        }
      }
    }
  }

  _appendOutputToDom(text) {
    const term = this._els.terminal;
    // Remove placeholder notice if present.
    const empty = term.querySelector(".term-empty");
    if (empty) empty.remove();

    const segments = String(text ?? "").split(/(?<=\n)/);
    for (const seg of segments) {
      if (!seg) continue;
      const endsWithNewline = seg.endsWith("\n");
      const content = endsWithNewline ? seg.replace(/\r?\n$/, "") : seg;
      const last = term.lastElementChild;
      if (last && last.classList.contains("term-line") && last.dataset.incomplete === "true") {
        if (content) {
          const span = document.createElement("span");
          span.innerHTML = ansiToHtml(content);
          last.appendChild(span);
        }
        if (endsWithNewline) {
          delete last.dataset.incomplete;
        }
      } else {
        const line = document.createElement("div");
        line.className = "term-line";
        if (content) {
          line.innerHTML = ansiToHtml(content);
        }
        if (!endsWithNewline) {
          line.dataset.incomplete = "true";
        }
        term.appendChild(line);
        this._termLineCount += 1;
      }
    }

    this._trimTerminalLines();
    this._maybeScrollBottom();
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

    this._appendMarkerToDom(label);

    if (this._speechMode === "highlights" || this._speechMode === "all") {
      this._announcePolite(`Marker: ${label}`);
    }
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

  _renderVitals() {
    const vitals = this._gmcp["Char.Vitals"];
    if (this._mask === "blackout" || !vitals || typeof vitals !== "object") {
      const valueText = this._mask === "blackout" ? "Masked" : "No data";
      for (const k of ["hp", "mana", "mv"]) {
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
        this._els[`${key}-val`].textContent = `${c} / ${m}`;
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
  }

  _renderLocation() {
    const box = this._els["room-content"];
    box.textContent = "";

    if (this._mask === "map" || this._mask === "blackout") {
      const p = document.createElement("p");
      p.className = "masked-notice";
      p.textContent = "Location masked";
      box.appendChild(p);
      return;
    }

    const room = this._gmcp["Room.Info"];
    if (!room || typeof room !== "object") {
      const p = document.createElement("p");
      p.className = "masked-notice";
      p.textContent = "Awaiting Room.Info…";
      box.appendChild(p);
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

    const exits = Array.isArray(room.exits)
      ? room.exits
      : room.exits && typeof room.exits === "object"
        ? Object.keys(room.exits)
        : [];
    if (exits.length > 0) {
      const row = document.createElement("div");
      row.className = "exits-row";
      for (const ex of exits) {
        const chip = document.createElement("span");
        chip.className = "exit-chip";
        chip.textContent = String(ex);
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
