# Design System — MUDcast (`mudcast.org`)

## Brand Direction

MUDcast uses a **clean, familiar modern streaming-directory standard** anchored by a dark ANSI terminal hero, crisp terminal-prompt SVG wordmark, and restrained broadcast signal cues. It is completely independent of Dark Pawns' brand and built to earn immediate trust from both MUD players (including blind/screen-reader users) and MUD administrators/developers.

Reference comp: `.impeccable/mocks/decision/canon.png` (approved).

## Color Tokens (3 First-Class Themes)

All themes meet WCAG AA (≥ 4.5:1 body text) and High Contrast meets WCAG AAA (≥ 7:1).

### 1. Dark Mode (Default — `data-theme="dark"`)
- `--bg`: `#0f172a` (deep navy-slate ground)
- `--surface`: `#1e293b` (elevated slate cards & panels)
- `--surface-elevated`: `#263348` (hover / active rows)
- `--terminal-bg`: `#080d18` (crisp ANSI terminal stage)
- `--border`: `#334155` (subtle 1px hairline)
- `--border-strong`: `#475569`
- `--ink`: `#f8fafc` (primary text)
- `--ink-muted`: `#94a3b8` (secondary text)
- `--accent`: `#3b82f6` (crisp primary action blue)
- `--accent-hover`: `#2563eb`
- `--accent-ink`: `#ffffff`
- `--live`: `#ef4444` (on-air tally red)
- `--verified`: `#10b981` (verified MUD emerald)

### 2. First-Class Light Mode (`data-theme="light"`, `prefers-color-scheme: light`)
Designed as an authentic daylight & anti-halation accessibility mode (no harsh glare, crisp slate ink):
- `--bg`: `#f8fafc`
- `--surface`: `#ffffff`
- `--surface-elevated`: `#f1f5f9`
- `--terminal-bg`: `#0f172a` (crisp dark terminal inset with optional light-terminal toggle)
- `--border`: `#cbd5e1`
- `--border-strong`: `#94a3b8`
- `--ink`: `#0f172a`
- `--ink-muted`: `#475569`
- `--accent`: `#2563eb`
- `--accent-hover`: `#1d4ed8`
- `--accent-ink`: `#ffffff`
- `--live`: `#dc2626`
- `--verified`: `#059669`

### 3. WCAG AAA High Contrast (`data-theme="high-contrast"`, `prefers-contrast: more`)
- `--bg`: `#000000`
- `--surface`: `#000000`
- `--surface-elevated`: `#141414`
- `--terminal-bg`: `#000000`
- `--border`: `#00ffff`
- `--border-strong`: `#ffff00`
- `--ink`: `#ffffff`
- `--ink-muted`: `#e5e5e5`
- `--accent`: `#ffff00`
- `--accent-hover`: `#00ffff`
- `--accent-ink`: `#000000`
- `--live`: `#ff4d4d`
- `--verified`: `#00ff88`

## Typography

- **UI / Display:** Clean geometric/humanist sans (`Inter`, `system-ui`, `-apple-system`, `Segoe UI`, sans-serif) with `font-variant-numeric: tabular-nums` for viewer counts, delays, and timestamps.
- **Terminal / Code / Badges:** Crisp monospace (`JetBrains Mono`, `Fira Code`, `ui-monospace`, `SFMono-Regular`, `Menlo`, `Consolas`, monospace).
- **Wordmark:** Canonical `28×26` SVG icon ([`assets/logo.svg`](assets/logo.svg)) — a rounded terminal frame with `>_` inside and **two concentric RSS/cast broadcast waves** radiating from the top-right corner (`viewBox="0 0 28 26"`, `stroke="#3b82f6"` / `currentColor`) + bold `MUDcast` wordmark (never Unicode emoji, never omit the broadcast waves).

## Layout & Accessibility Floor

- **First viewport:** Full-width top navigation bar (Wordmark, `Live` / `Clips` / `MUDs` / `Dev Kit`, Dark/Light/High Contrast switcher, Auth + `Go Live` CTA), main `<mudcast-player>` terminal stage (left, ~70% width on desktop) paired with a scannable `Live Channels` sidebar (right, ~30% width), and `Recent Clips` / `Supports MUDcast` / `Admin Badges` below.
- **Accessibility:** Skip links (`Skip to terminal`, `Skip to live channels`), full keyboard tab/arrow navigation, visible 3px focus rings, `prefers-reduced-motion: reduce` support, selectable UTF-8 text everywhere, zero untrusted `innerHTML`.
