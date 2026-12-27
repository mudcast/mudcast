---
title: Get Listed & Add Badges (60 Seconds)
description: List your MUD on MUDcast, add a live-status SVG badge to your README or site, and embed live streams — zero server code required.
---

You **do not** need to touch your MUD's source code to get listed on MUDcast, display live-status badges, or let players stream your game.

Players can already broadcast any Telnet/TLS MUD today using the [Mudlet package](/guides/go-live/#option-1-mudlet-zero-binary-pure-lua), [TinTin++](/guides/go-live/#option-3-tintin-screen-reader-first), or [`mudcast proxy`](/guides/go-live/#option-2-any-mud-client-mudcast-proxy). As a MUD admin, adopt only the level you want:

---

## Level 1: Get Listed & Grab Your Live Badge (60 Seconds, Zero Code)

Drop one tiny static JSON file at `https://<your-mud-domain>/.well-known/mudcast.json`:

```json
{
  "spec": "mudcast-wellknown/1",
  "name": "Your MUD Name",
  "slug": "yourmud",
  "play_url": "https://yourmud.example/play",
  "connect": {
    "telnet": "yourmud.example:4000"
  },
  "policy": {
    "min_delay_sec": 30,
    "allow_client_streams": true
  }
}
```

Then open **MUDs → Verify a MUD domain** on `mudcast.org` (or `POST /v1/muds/verify` with `{"domain": "yourmud.example"}`).

You immediately get:
1. A verified listing in **Supports MUDcast** with a **Watch → Play** button pointing to your `play_url`.
2. Automatic online player counts if your MUD supports Telnet MSSP (Option 70).
3. A live-status SVG badge for your GitHub README or website:

```markdown
[![Live on MUDcast](https://mudcast.org/v1/muds/yourmud/badge.svg)](https://mudcast.org/?mud=yourmud)
```

Use the interactive [Dynamic Badges & Embeds](/dev-kit/badges/) builder to preview `flat` and `broadcast` badge styles and copy ready-to-paste snippets.

---

## Level 2: Embed Live Streams on Your Website (2 Minutes, 3 Lines of HTML)

Want a `/live` page on your own website? `<mudcast-player>` is a zero-build standard Web Component — no bundler, no framework, no lock-in:

```html
<script type="module" src="https://mudcast.org/packages/player/mudcast-player.js"></script>
<mudcast-player hub="https://mudcast.org" stream="your-stream-id" theme="dark"></mudcast-player>
```

---

## Level 3: Native Server Integration (Optional, Advanced)

When you're ready for **cryptographically verified streams** (`verified_mud: true`), server-side **structural privacy** (tells/passwords never leave your server), and in-game GMCP `MUDcast 1` controls, head to the [Advanced: Native Server SDK & GMCP](/guides/native-server/) guide.
