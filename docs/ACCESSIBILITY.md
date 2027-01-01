# Accessibility in MUDcast

Text-based MUDs have one of the largest, most active blind and low-vision player communities in gaming — yet traditional video streaming (Twitch, YouTube) turns crisp text into flat, inaccessible pixels.

Because **MUDcast** streams structured UTF-8 text alongside semantic GMCP state (`Char.Vitals`, `Room.Info`) and AI decision traces, accessibility is a **founding feature**, not an afterthought.

## Design Principles

1. **Real, selectable, screen-reader-accessible text:** Never render terminal output as `<canvas>` bitmaps when semantic text works. Every line in `@mudcast/player` is selectable, copyable, and navigable by assistive technology.
2. **Controlled speech pacing (no speech-queue flooding):** Naively attaching `aria-live="polite"` to a fast-scrolling MUD combat log overwhelms NVDA, JAWS, and VoiceOver. `@mudcast/player` separates the scrollable `role="log"` from a controlled screen-reader announcer with explicit speech modes (`Off`, `Rooms & Highlights`, `All lines`) and **Pause & Catch-Up** buffering. `All lines` speaks whole lines in paced batches, counts repeats, and says how many lines it skipped when output outruns speech; the transcript always keeps every line. `Rooms & Highlights` speaks new rooms, markers, each new opponent and the end of a fight. Replays say when they end, and catching up says how many lines arrived while paused.
3. **Spoken status on demand:** Structured GMCP state lets blind spectators query vitals, location, or AI decisions at any instant via keyboard shortcuts without scraping scrolling text.
4. **First-class low-vision ergonomics:** WCAG AAA **High Contrast** theme (auto-detected via `prefers-contrast: more`), adjustable terminal font size (`12px–28px`), relaxed line-spacing toggle, `prefers-reduced-motion` support, and clear `:focus-visible` rings.
5. **Accessible broadcasting:** **TinTin++** (widely favored by blind MUD players) is a first-class broadcaster target alongside Mudlet, `mudcast proxy`, and web clients.

## Keyboard Shortcuts (`<mudcast-player>`)

| Shortcut | Action |
|---|---|
| `Alt+P` | Pause / resume live stream (buffers unread lines for catch-up) |
| `Alt+C` | Catch up and jump to live |
| `Alt+V` | Announce current vitals (HP, Mana, Move) and, in a fight, the opponent |
| `Alt+R` | Announce current room, zone, and exits (respects `map` / `blackout` masking) |
| `Alt+A` | Announce latest AI agent decision trace |
| `Alt+L` | Move keyboard focus to the terminal log |
| `Alt+/` | Open / close keyboard shortcuts reference dialog |
| Arrow keys on the replay timeline | Move about 5 seconds back or forward |

The `Alt` shortcuts are ignored while you type in a text field.

## Community Testing & Collaboration

Before any `MCSP v1` freeze, we want real-world testing and co-design feedback from blind and low-vision MUD players using **NVDA**, **JAWS**, **VoiceOver**, and **Orca** across desktop and mobile. **As of the v0.2 release candidate that sign-off has not been completed** — the contract above describes intended behaviour, not validated behaviour, so report findings as observations.

[`AT-WALKTHROUGH.md`](AT-WALKTHROUGH.md) is a step-by-step script with a local test page and a results form.

If you'd like to help test, report friction, or contribute accessibility improvements, open an issue in [`github.com/mudcast/mudcast`](https://github.com/mudcast/mudcast/issues) with a minimal synthetic reproduction; never attach private MUD logs or other players' messages.
