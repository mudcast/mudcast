# Design System — MUDcast (`mudcast.org`)

## Brand Direction

The spectator experience should feel like opening a MUD client. The transcript is the main event. Keep it selectable, let ANSI carry the game’s voice, and reserve the pixel lettering for the MUDcast logo. Directory artwork stays in the directory.

Use the split prompt wordmark throughout. A blue chevron and underscore frame the amber Jersey 10 lettering (`>MUDcast_`). Keep the cursor still. Use the compact `>_` mark for favicons and avatars. Keep navigation order and footer links consistent. The shared source lives in `apps/shared/chrome.mjs` and `apps/shared/chrome.css`. After editing, run `node scripts/stage-site.mjs --sync-pair` and `node scripts/sync-clip-chrome.mjs --write`. The staging tests check the embedded copies.

## Color Tokens (3 First-Class Themes)

Target WCAG AA (≥ 4.5:1 body text) and target WCAG AAA (≥ 7:1) in High Contrast.

### Dark mode

Use the near-black ground (`#090e13`), navy header (`#0c131c`) and thin blue-gray rules (`#334b60`). Amber (`#ffc461`) marks the wordmark, current page and primary actions. Use dark text on amber. Blue (`#65afff`) identifies links. See `apps/web/src/styles/tokens.css` for the app palette.

### 2. First-Class Light Mode (`data-theme="light"`, `prefers-color-scheme: light`)
Designed as an authentic daylight & anti-halation accessibility mode (no harsh glare, crisp slate ink):
- `--bg`: `#f8fafc`
- `--surface`: `#ffffff`
- `--surface-elevated`: `#f1f5f9`
- `--terminal-bg`: `#0f172a` (crisp dark terminal inset with optional light-terminal toggle)
- `--border`: `#cbd5e1`
- `--border-strong`: `#6d8191` (field borders need at least 3:1)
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

## Typography and layout

- Use Fira Sans with system fallbacks for reading, navigation, labels and forms. Keep Starlight’s search, guide navigation and page outline around a comfortable reading column.
- Use Fira Mono with monospace fallbacks for the transcript, codes, commands and technical values. Keep an adjustable size, preserve whitespace and allow a compact HUD on phones.
- Use the shared pixel SVG in the header. The standalone mark is in [assets/logo.svg](assets/logo.svg).
- Keep Watch, Clips, MUDs and Docs in the main navigation. Keep Community in the docs sidebar and footer. Keep Dev Kit, downloads, contribution and legal links available through the footer. Keep the viewer free of decorative banners.
- Check phones down to 320 CSS pixels and test keyboard focus, reduced motion, contrast and zoom. Use text for status, even where color reinforces it. Preserve skip links, Pause and Catch Up, speech and privacy disclosures.
