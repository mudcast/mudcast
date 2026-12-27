---
title: Accessibility Contract
description: Screen-reader pacing, keyboard shortcuts, Dark/Light/WCAG AAA High Contrast modes, and first-class TinTin++ support in MUDcast.
---

Text-based MUDs have one of the largest, most active blind and low-vision player communities in gaming — yet traditional video streaming (Twitch, YouTube) flattens crisp text into inaccessible pixels.

Because MUDcast streams **real UTF-8 text** alongside structured GMCP state (`Char.Vitals`, `Room.Info`) and optional AI decision traces, accessibility is a **founding protocol and UI requirement**.

---

## Core Accessibility Requirements

1. **Real, selectable UTF-8 text:** Terminal output is never rendered as `<canvas>` bitmaps. Every line in `<mudcast-player>` is selectable, copyable, and navigable by NVDA, JAWS, VoiceOver, and Orca.
2. **Controlled screen-reader pacing (limits speech-queue flooding):** Naively attaching `aria-live="polite"` to a fast-scrolling combat log overwhelms screen readers. `<mudcast-player>` separates the scrollable `role="log"` from a controlled live-region announcer with three explicit modes (**Off**, **Rooms &amp; Highlights**, **All lines**) plus **Pause &amp; Catch-Up** buffering.
3. **Spoken status on demand:** Typed GMCP frames let blind spectators query vitals, location, or AI decisions at any instant via keyboard shortcuts without scraping scrolling text.
4. **Low-vision &amp; anti-halation ergonomics:**
   - **Dark Mode** (`#0f172a` ground, `#f8fafc` ink) — WCAG AA (&ge; 4.5:1)
   - **First-Class Light Mode** (`#f8fafc` ground, `#0f172a` ink, `prefers-color-scheme: light`) — designed for daylight &amp; anti-halation readability
   - **WCAG AAA High Contrast** (`#000000` ground, `#ffffff` ink, `#ffff00` accent, `#00ffff` borders, auto-detected via `prefers-contrast: more`) — WCAG AAA (&ge; 7:1)
   - Adjustable terminal font size (`12px–28px`), relaxed line-spacing toggle, visible 3px `:focus-visible` rings, and full `prefers-reduced-motion: reduce` support.
5. **Accessible broadcasting:** **TinTin++** is a first-class broadcaster target alongside Mudlet and `mudcast proxy`.

---

## Keyboard Shortcuts (`<mudcast-player>`)

| Shortcut | Action |
|---|---|
| `Alt+P` | Pause / resume live stream (buffers unread lines for catch-up) |
| `Alt+C` | Catch up and jump to live |
| `Alt+V` | Announce current vitals (HP, Mana, Move) |
| `Alt+R` | Announce current room, zone, and exits (respects `map` / `blackout` masking) |
| `Alt+A` | Announce latest AI agent decision trace |
| `Alt+L` | Move keyboard focus to the terminal log |
| `Alt+/` | Open / close keyboard shortcuts reference dialog |

---

## First-Class TinTin++ Support

Screen-reader players running **TinTin++** (`tt++ -G -s`) can broadcast in two ways:

1. **Any MUD via `mudcast proxy`:** Connect TinTin++ to `127.0.0.1:7777`. `mudcast proxy` declines MCCP1/2/3 compression cleanly so TinTin++ never encounters `#COMPRESSION ERROR`, suppresses password echo via RFC 857 `IAC WILL ECHO`, and prints plain, screen-reader-clean `[mudcast]` status lines.
2. **Native `GMCP MUDcast 1` via `integrations/tintin/mudcast.tin`:** Zero ASCII box-art, concise `[MUDcast]` status announcements, and simple `dp live`, `dp mask`, `dp blackout`, `dp panic`, `dp clip`, and `dp stop` aliases.

---

## Community Co-Design & Testing

Validation with blind screen-reader users is still pending.

Before freezing `MCSP v1.0`, MUDcast is collecting real-world testing and co-design feedback from blind and low-vision MUD players using **NVDA**, **JAWS**, **VoiceOver**, and **Orca**. If you encounter friction or want to help test, please open an issue at [`github.com/mudcast/mudcast/issues`](https://github.com/mudcast/mudcast/issues).
