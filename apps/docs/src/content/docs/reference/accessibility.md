---
title: Accessibility Contract
description: Screen-reader pacing, keyboard shortcuts, Dark/Light/WCAG AAA High Contrast modes, and first-class TinTin++ support in MUDcast.
---

Many blind and low-vision players enjoy text-based MUDs. Video sites such as Twitch and YouTube turn game text into pictures. Pictures are hard to follow with a screen reader.

MUDcast streams **real UTF-8 text**. It also sends structured GMCP state, such as `Char.Vitals` and `Room.Info`. It can also send AI decision traces. Accessibility is a founding requirement for the protocol and the player.

---

## Core Accessibility Requirements

1. **Real, selectable UTF-8 text:** The player never draws the terminal as a `<canvas>` picture. Each line is text. You can select it and copy it. You can browse it line by line. NVDA, JAWS, VoiceOver and Orca are the target screen readers. Human validation has not finished yet. See Community Co-Design &amp; Testing below.
2. **Controlled screen-reader pacing:** A fast combat log can flood a screen reader if you attach `aria-live="polite"` to the log. The player keeps the scrollable log separate from spoken announcements. You choose a speech mode: **Off**, **Rooms &amp; Highlights** or **All lines**. **Off** stays quiet. **Rooms &amp; Highlights** speaks room names, markers, each new opponent and the end of a fight. **All lines** speaks whole lines in batches. It counts repeated lines. It says how many lines it skipped when speech falls behind. Skipped speech does not remove lines from the transcript. **Pause &amp; Catch-Up** buffers new lines while you rest. Catch up puts them in the transcript. It says how many lines arrived while you were paused. Catch up does not read missed lines aloud.
3. **Spoken status on demand:** GMCP frames carry vitals, room and AI state. Press a shortcut or a button to hear the current state. You do not need to hunt through scrolling text.
4. **Low-vision &amp; anti-halation ergonomics:**
   - **Dark Mode** (`#090e13` ground, `#e2e4dd` ink) — WCAG AA (&ge; 4.5:1)
   - **First-Class Light Mode** (`#f8fafc` ground, `#0f172a` ink, `prefers-color-scheme: light`) — designed for daylight and anti-halation readability. The terminal stays dark in this theme (`#0f172a` ground, `#e2e8f0` ink).
   - **Haunted Paperback** (`#efe7d6` ground, `#1a1614` ink) — warm paper colours for the chrome. The terminal stays dark (`#0a0908` ground, `#c8b896` ink).
   - **WCAG AAA High Contrast** (`#000000` ground, `#ffffff` ink, `#ffff00` accent, `#00ffff` borders, auto-detected via `prefers-contrast: more`) — WCAG AAA (&ge; 7:1)
   - You can set the terminal font size from 12px to 28px. You can switch line spacing between compact and relaxed. Focus outlines are 2px. High Contrast uses a 3px yellow outline. The player honours `prefers-reduced-motion: reduce`.
5. **Accessible broadcasting:** **TinTin++** is a first-class broadcaster target alongside Mudlet and `mudcast proxy`.

---

## Keyboard Shortcuts (`<mudcast-player>`)

Most actions also have a button. Use a shortcut when you have a keyboard and it suits you.

| Shortcut | Action |
|---|---|
| `Alt+P` | Pause / resume live stream (buffers unread lines for catch-up) |
| `Alt+C` | Catch up and jump to live |
| `Alt+V` | Announce current vitals (HP, Mana, Move), plus the opponent during a fight |
| `Alt+R` | Announce current room, zone, and exits (respects `map` / `blackout` masking) |
| `Alt+A` | Announce latest AI agent decision trace |
| `Alt+L` | Move keyboard focus to the terminal log |
| `Alt+/` | Open / close keyboard shortcuts reference dialog |
| `Esc` / `Tab` / `Shift+Tab` | Leave the terminal log or the AI trace region |
| Arrow keys on the replay timeline | Move about 5 seconds back or forward |

Alt shortcuts are ignored while you type in a text field.

---

## First-Class TinTin++ Support

If you use TinTin++ (`tt++ -G -s`), you can broadcast in two ways.

1. **Any MUD via `mudcast proxy`:** Connect TinTin++ to `127.0.0.1:7777`. The proxy declines MCCP1/2/3 compression. TinTin++ stays in plain mode and avoids `#COMPRESSION ERROR` breaks. During password entry the MUD sends `IAC WILL ECHO` (RFC 857). The proxy pauses capture at those moments. Your password does not go to the broadcast. Status lines start with `[mudcast]`.
2. **Native `GMCP MUDcast 1` via `integrations/tintin/mudcast.tin`:** Status lines start with `[MUDcast]`. There is no box art. Type `dp help` for the full list. Common commands are `dp live`, `dp mask`, `dp blackout`, `dp panic`, `dp clip` and `dp stop`. `dp live` asks for a pairing code. Nothing streams yet.

---

## Community Co-Design & Testing

Validation with blind screen-reader users has not been completed yet. This page describes intended behaviour. It is not a sign-off.

We want real-world testing and co-design feedback before the `MCSP v1.0` freeze. You can try the [synthetic demo](https://mudcast.org/?demo=1) in your browser. You need no MUDcast account and no install. Tell us what friction you find. You do not need GitHub. Email [privacy@mudcast.org](mailto:privacy@mudcast.org) in plain text. Plain text is enough. Please do not attach private MUD logs or other players' messages. If you already use GitHub, you can open an issue at [`github.com/mudcast/mudcast/issues`](https://github.com/mudcast/mudcast/issues) instead.
