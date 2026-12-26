/**
 * @mudcast/player — Embeddable <mudcast-player> Web Component.
 * Pure ES Module, zero build step, Shadow DOM with Dark & Haunted Paperback themes.
 */

import {
  MUDcastClient,
  McastReplayer,
  MAX_LINES,
  ansiToHtml,
  formatCapabilities,
  parseMcast,
  safeHttpUrl,
} from "../core/index.js";

const STYLES = `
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

*, *::before, *::after {
  box-sizing: border-box;
}

button, input, a {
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
  .vital-fill {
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
.jump-btn:focus-visible,
.speed-btn:focus-visible {
  outline: 2px solid var(--_accent);
  outline-offset: 2px;
}

/* ---- Stage Grid ---- */
.stage {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 310px;
  min-height: 0;
  overflow: hidden;
}

@container (max-width: 780px) {
  .stage {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: minmax(260px, 1.4fr) minmax(180px, 1fr);
  }
  .hud {
    border-left: none;
    border-top: 1px solid var(--_border);
  }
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
  font-size: 0.84rem;
  line-height: 1.5;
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
  min-height: 1.5em;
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

.jump-btn[hidden] {
  display: none;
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

.replay-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.45rem;
  flex: 1 1 280px;
}

.replay-bar[hidden] {
  display: none;
}

.scrubber {
  flex: 1 1 120px;
  min-width: 100px;
  accent-color: var(--_accent);
  cursor: pointer;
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

.ctrl-btn[aria-disabled="true"],
.ctrl-btn:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}

.file-input-hidden {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
}
`;

const TEMPLATE = document.createElement("template");
TEMPLATE.innerHTML = `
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
  </header>

  <div class="stage">
    <section class="terminal-wrap" part="terminal" aria-label="Terminal output">
      <div class="terminal-scroll" data-el="terminal" role="log" aria-live="off">
        <div class="term-empty">No broadcast connected.</div>
      </div>
      <button type="button" class="jump-btn" data-el="jump-btn" hidden>↓ Jump to live</button>
      <div class="blackout-overlay" data-el="blackout" hidden>
        <span class="blackout-tag">Privacy Blackout</span>
        <h3 class="blackout-title">Broadcast Blacked Out</h3>
        <p class="blackout-desc">The broadcaster temporarily masked terminal output and GMCP state. The stream remains connected.</p>
      </div>
    </section>

    <aside class="hud" part="hud" aria-label="Stream HUD">
      <section class="hud-section">
        <h3 class="hud-heading">Vitals</h3>
        <div class="vital-row">
          <div class="vital-label-row"><span class="vital-name">HP</span><span class="vital-val" data-el="hp-val">—</span></div>
          <div class="vital-track"><div class="vital-fill" data-kind="hp" data-el="hp-bar"></div></div>
        </div>
        <div class="vital-row">
          <div class="vital-label-row"><span class="vital-name">Mana</span><span class="vital-val" data-el="mana-val">—</span></div>
          <div class="vital-track"><div class="vital-fill" data-kind="mana" data-el="mana-bar"></div></div>
        </div>
        <div class="vital-row">
          <div class="vital-label-row"><span class="vital-name">Move</span><span class="vital-val" data-el="mv-val">—</span></div>
          <div class="vital-track"><div class="vital-fill" data-kind="mv" data-el="mv-bar"></div></div>
        </div>
      </section>

      <section class="hud-section">
        <h3 class="hud-heading">Location</h3>
        <div data-el="room-content">
          <p class="masked-notice">Awaiting Room.Info…</p>
        </div>
      </section>

      <section class="hud-section agent-section" data-el="agent-section" hidden>
        <h3 class="hud-heading">AI Decision Trace</h3>
        <div class="agent-meta-card" data-el="agent-meta" hidden>
          <div class="agent-name-row">
            <span class="agent-name" data-el="agent-name"></span>
            <span class="agent-model" data-el="agent-model"></span>
          </div>
          <p class="agent-goal" data-el="agent-goal" hidden></p>
        </div>
        <div class="trace-feed" data-el="trace-feed"></div>
      </section>
    </aside>
  </div>

  <footer class="controls" part="controls">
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

    <div class="actions-bar">
      <a class="ctrl-btn" data-el="clip-link" aria-disabled="true" download>Download .mcast</a>
      <button type="button" class="ctrl-btn" data-el="load-file-btn">Load .mcast file</button>
      <input type="file" class="file-input-hidden" data-el="file-input" accept=".mcast,.ndjson,.json,text/plain" />
    </div>
  </footer>
</div>
`;

function formatDuration(ms) {
  const totalSec = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  const min = Math.floor(totalSec / 60);
  const sec = totalSec % 60;
  return `${String(min).padStart(2, "0")}:${String(sec).padStart(2, "0")}`;
}

export class MUDcastPlayer extends HTMLElement {
  static observedAttributes = ["stream-id", "hub-url", "theme"];

  constructor() {
    super();
    this.attachShadow({ mode: "open" });
    this.shadowRoot.appendChild(TEMPLATE.content.cloneNode(true));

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
    this.setAttribute("theme", v === "paperback" ? "paperback" : "dark");
  }

  connectedCallback() {
    if (!this.hasAttribute("theme")) {
      this.setAttribute("theme", "dark");
    }
    if (this.streamId && !this._client && !this._replayer) {
      this.loadStream(this.streamId, this.hubUrl);
    }
  }

  disconnectedCallback() {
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
      this._els["jump-btn"].hidden = this._autoScroll;
    });

    this._els["jump-btn"].addEventListener("click", () => {
      this._autoScroll = true;
      term.scrollTop = term.scrollHeight;
      this._els["jump-btn"].hidden = true;
    });

    this._els["clip-link"].addEventListener("click", (e) => {
      if (this._els["clip-link"].getAttribute("aria-disabled") === "true") {
        e.preventDefault();
      }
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
      if (!this._replayer) return;
      this._replayer.seek(Number(e.target.value));
    });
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
    this._els.viewers.hidden = false;

    if (this.getAttribute("stream-id") !== streamId) {
      this.setAttribute("stream-id", streamId);
    }

    this._meta = null;
    this._mask = "none";
    this._effectiveDelaySec = null;
    this._gmcp = {};
    this._agentTrace = [];
    this._clearTerminal();
    this._showTerminalMessage(`Connecting to stream "${streamId}"…`);
    this._updateStatus("connecting", "Connecting");
    this._updateBlackout();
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
      this._agentTrace = Array.isArray(init.recent_agent) ? [...init.recent_agent].reverse() : [];
      this._els.viewers.textContent = `${init.viewer_count ?? 0} watching`;
      this._renderMeta();
      this._renderScrollback(init.scrollback || []);
      this._renderVitals();
      this._renderLocation();
      this._renderAgent();
      this._updateBlackout();
      this._updateClipLink();
      this._updateStatus(init.state || "live", init.state || "live");
    });

    client.addEventListener("output", (e) => {
      this._appendOutput(e.detail.text);
    });

    client.addEventListener("gmcp", (e) => {
      this._gmcp[e.detail.pkg] = e.detail.data;
      if (e.detail.pkg === "Char.Vitals") this._renderVitals();
      if (e.detail.pkg === "Room.Info") this._renderLocation();
    });

    client.addEventListener("agent", (e) => {
      this._agentTrace.unshift(e.detail.trace);
      if (this._agentTrace.length > 50) this._agentTrace.length = 50;
      this._renderAgent();
    });

    client.addEventListener("marker", (e) => {
      this._appendMarker(e.detail.label || "Marker");
    });

    client.addEventListener("status", (e) => {
      const { state, mask, delay_sec: delaySec } = e.detail || {};
      if (mask) {
        this._mask = mask;
        if (mask === "map" || mask === "blackout") {
          delete this._gmcp["Room.Info"];
        }
        this._updateBlackout();
        this._renderVitals();
        this._renderLocation();
      }
      if (typeof delaySec === "number") {
        this._effectiveDelaySec = delaySec;
        this._renderCapPill();
      }
      if (state) {
        this._updateStatus(state, state);
      }
    });

    client.addEventListener("viewers", (e) => {
      this._els.viewers.textContent = `${e.detail.viewerCount ?? 0} watching`;
    });

    client.addEventListener("ended", (e) => {
      this._updateStatus("ended", `Ended (${e.detail.reason || "stopped"})`);
    });

    client.addEventListener("error", (e) => {
      const msg = e.detail?.message || "Connection error";
      if (!this._meta) {
        this._showTerminalMessage(`Stream notice: ${msg}`);
      }
    });

    client.connect();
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

    this._els["replay-bar"].hidden = false;
    this._els.viewers.hidden = true;
    this._els.scrubber.max = String(replayer.frames.length);
    this._els.scrubber.value = "0";
    this._els["time-label"].textContent = `00:00 / ${formatDuration(replayer.durationMs)}`;
    this._els["replay-toggle"].textContent = options.autoplay ? "Pause" : "Play";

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
      this._agentTrace = Array.isArray(init.recent_agent) ? [...init.recent_agent].reverse() : [];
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
      if (e.detail.pkg === "Room.Info") this._renderLocation();
    });

    replayer.addEventListener("agent", (e) => {
      this._agentTrace.unshift(e.detail.trace);
      if (this._agentTrace.length > 50) this._agentTrace.length = 50;
      this._renderAgent();
    });

    replayer.addEventListener("marker", (e) => {
      this._appendMarker(e.detail.label || "Marker");
    });

    replayer.addEventListener("status", (e) => {
      const { state, mask } = e.detail || {};
      if (mask) {
        this._mask = mask;
        if (mask === "map" || mask === "blackout") {
          delete this._gmcp["Room.Info"];
        }
        this._updateBlackout();
        this._renderVitals();
        this._renderLocation();
      }
      if (state === "ended") {
        this._updateStatus("ended", "Replay ended");
        this._els["replay-toggle"].textContent = "Play";
      } else if (state === "paused") {
        this._updateStatus("replay", "Paused");
        this._els["replay-toggle"].textContent = "Play";
      } else if (state === "replay") {
        this._updateStatus("replay", "Replay");
        this._els["replay-toggle"].textContent = "Pause";
      } else if (state === "stopped") {
        this._updateStatus("replay", "Stopped");
        this._els["replay-toggle"].textContent = "Play";
      }
    });

    replayer.addEventListener("progress", (e) => {
      this._els.scrubber.value = String(e.detail.index);
      this._els["time-label"].textContent = `${formatDuration(e.detail.elapsedMs)} / ${formatDuration(e.detail.durationMs)}`;
    });

    replayer.addEventListener("ended", () => {
      this._updateStatus("ended", "Replay ended");
      this._els["replay-toggle"].textContent = "Play";
    });

    if (options.autoplay !== false) {
      replayer.play();
    }
    this.dispatchEvent(new CustomEvent("mcast-loaded", { detail: { header: replayer.header, frameCount: replayer.frames.length } }));
  }

  _updateStatus(state, label) {
    const mapped = state === "stopped" ? "ended" : state;
    const normalized = mapped === "live" || mapped === "replay" || mapped === "reconnecting" || mapped === "connecting" || mapped === "ended"
      ? mapped
      : "idle";
    this._els["status-badge"].dataset.state = normalized;
    this._els["status-text"].textContent = label.charAt(0).toUpperCase() + label.slice(1);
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
    const allowClips = Boolean(this._meta?.retention?.allow_clips);
    const safeBase = safeHttpUrl(this._activeHubUrl);
    if (this._mode === "live" && this._activeStreamId && allowClips && safeBase) {
      const base = safeBase.replace(/\/+$/, "");
      link.href = `${base}/v1/streams/${encodeURIComponent(this._activeStreamId)}/clip.mcast`;
      link.removeAttribute("aria-disabled");
      link.title = "Download recent .mcast clip";
    } else {
      link.removeAttribute("href");
      link.setAttribute("aria-disabled", "true");
      link.title = allowClips ? "Available for live streams" : "Clips disabled by broadcaster";
    }
  }

  _updateBlackout() {
    const isBlackout = this._mask === "blackout";
    this._els.blackout.hidden = !isBlackout;
    this._els.terminal.setAttribute("aria-hidden", String(isBlackout));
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

  _appendOutput(text) {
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
      for (const k of ["hp", "mana", "mv"]) {
        this._els[`${k}-val`].textContent = this._mask === "blackout" ? "Masked" : "—";
        this._els[`${k}-bar`].style.width = "0%";
      }
      return;
    }

    const update = (key, cur, max) => {
      const c = Number(cur);
      const m = Number(max);
      if (!Number.isFinite(c)) {
        this._els[`${key}-val`].textContent = "—";
        this._els[`${key}-bar`].style.width = "0%";
        return;
      }
      if (Number.isFinite(m) && m > 0) {
        const pct = Math.max(0, Math.min(100, (c / m) * 100));
        this._els[`${key}-val`].textContent = `${c} / ${m}`;
        this._els[`${key}-bar`].style.width = `${pct}%`;
      } else {
        this._els[`${key}-val`].textContent = String(c);
        this._els[`${key}-bar`].style.width = "100%";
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
      if (agent.goal) {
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

    if (this._mask === "blackout") {
      const p = document.createElement("p");
      p.className = "masked-notice";
      p.textContent = "Agent trace masked during blackout.";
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
