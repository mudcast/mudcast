---
title: Get Listed & Add Live Badges
description: List your MUD on MUDcast, add a live-status SVG badge to your README or site, and embed live streams — zero server code required.
---

You **do not** need to touch your MUD's source code to get listed on MUDcast, display live-status badges, or let players stream your game.

Players can broadcast a Telnet/TLS MUD using the [Mudlet package](/docs/guides/go-live/#option-1-mudlet-mudcastmpackage), [TinTin++](/docs/guides/go-live/#option-3-tintin-mudcasttin), or [`mudcast proxy`](/docs/guides/go-live/#option-2-universal-cli-proxy-mudcast-proxy). As a MUD admin, adopt only the level you want:

---

## Level 1: Get Listed & Grab Your Live Badge (Zero Code)

`mudcast.org` has not launched and operates no public hub; use your own hub URL (`https://your-hub.example`) in place of it on this page — for the verify UI, badge URLs, and player embeds below.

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

Then open **MUDs → Verify a MUD domain** on your hub (or `POST /v1/muds/verify` with `{"domain": "yourmud.example"}`). The hub fetches the file over HTTPS from your domain; once the check passes, your MUD appears in the directory. Re-publish and verify again to update name, `play_url`, connect hosts, or policy for the same domain+slug. A different slug for the same domain, or the same slug claimed by another domain, conflicts (HTTP 409) — contact the hub operator privately; there is no self-service transfer. Note: omitting `policy.allow_client_streams` means `false` (client streams claiming your listing are refused).

A static well-known file proves **domain ownership**. It does not by itself classify your game output — `privacy_mode` claims must reflect what the hub actually applied, and the verification status shown to viewers is derived from the hub's check, not from self-assertion. Update the same domain and verify again to correct a listing.

Verification gets you:

1. A verified listing in **Supports MUDcast** with a **Watch → Play** button pointing to your `play_url`.
2. Online player counts when the operator enables the crawler and your MUD supports Telnet MSSP (Option 70).
3. A live-status SVG badge for your GitHub README or website:

```markdown
[![Live on MUDcast](https://your-hub.example/v1/muds/yourmud/badge.svg)](https://your-hub.example/?mud=yourmud)
```

The badge reads only published (`<= t_pub`) streams and matches them to your listing by slug, then domain, then Telnet/TelnetTLS host[:port], then name. States include `live`, `verified`, `pending` (listed but never MSSP-crawled — the hub cannot distinguish that from crawling being disabled operator-side; the SVG carries `last_crawled`/`policy_checked_at`), `listed`, and `unlisted`. Use the interactive [Dynamic Badges & Embeds](/docs/dev-kit/badges/) builder to preview `flat` and `broadcast` badge styles and copy ready-to-paste snippets.

:::note[Control your listing]
A verified domain owns its slug. Set `policy.allow_client_streams` to false to decline client streams claiming your listing. Set `policy.stop_streams` to an array of stream IDs to stop specific broadcasts claiming your slug or domain. Publish the file and verify again — re-verification also stops already-live matching streams that the new policy forbids. The hub matches a client's self-reported MUD claim by tiers (slug/domain, then Telnet/TelnetTLS host[:port] — proxy sends host, Mudlet host:port — then name; stronger tiers win), but an unattested client can still *claim* your identity without proving control of the domain; that limit is why `allow_client_streams`/`stop_streams` exist and why attestation (Level 3) is separate. Contact the operator privately about false labels or saved clips.

| Policy field | Directory listing | Unattested client stream (Mudlet/proxy) | Attested native stream |
|---|---|---|---|
| `min_delay_sec` | Stored on re-verify; shown per listing | Matching listing raises the floor (`delay_enforced`); a too-short claimed delay is raised, not trusted | Floor is the highest of well-known policy, attested `min_delay_sec`, and listed policy |
| `allow_client_streams: false` | Stored on re-verify; stops live unverified matching streams | Refused at ingest (`client streams disabled`) | Not refused on this field (attestation proves domain control) |
| `stop_streams: [ids]` | Stored on re-verify; stops live matching IDs | Refused at ingest for a listed ID | Refused for IDs in the signed domain's document or the listing |
:::

---

## Level 2: Embed Live Streams on Your Website (3 Lines of HTML)

Want a `/live` page on your own website? `<mudcast-player>` is a zero-build standard Web Component — no bundler, no framework, no lock-in:

```html
<script type="module" src="https://your-hub.example/packages/player/mudcast-player.js"></script>
<mudcast-player hub-url="https://your-hub.example" stream-id="your-stream-id" theme="dark"></mudcast-player>
```

Note for packagers: the player imports `@mudcast/core` (`../core/index.js` when served from a hub's `/packages/` directory), so deploy **both** packages — copying only `mudcast-player.js` is not sufficient.

---

## Level 3: Native Server Integration (Optional, Advanced)

When you're ready for **cryptographically verified streams** (`verified_mud: true`), server-side **structural privacy** (tells/passwords never leave your server), and in-game GMCP `MUDcast 1` controls, head to the [Advanced: Native Server SDK & GMCP](/docs/guides/native-server/) guide.
