---
title: Get Listed & Add Live Badges
description: List your MUD on MUDcast, add a live-status SVG badge to your README or site, and embed live streams — zero server code required.
---

You **do not** need to touch your MUD's source code to get listed on MUDcast, display live-status badges, or let players stream your game.

Players can broadcast a Telnet/TLS MUD using the [Mudlet package](/docs/guides/go-live/#option-1-mudlet-mudcastmpackage), [TinTin++](/docs/guides/go-live/#option-3-tintin-mudcasttin), or [`mudcast proxy`](/docs/guides/go-live/#option-2-universal-cli-proxy-mudcast-proxy). As a MUD admin, adopt only the level you want:

---

## Level 1: Get Listed & Grab Your Live Badge (Zero Code)

`mudcast.org` is in private preview. Use your own hub URL (`https://your-hub.example`) in place of it on this page — for the verify UI, badge URLs, and player embeds below.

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

Then verify the domain. Open **MUDs** on your hub and use the domain submission form. You can also send `POST /v1/muds/verify` with `{"domain": "yourmud.example"}`.

The hub fetches your file over HTTPS. It files the listing as **pending**. The listing appears in the directory only after a hub operator lists it. Until then, the badge reads `unlisted` and `/m/{slug}` redirects to the front page.

Verification and listing are separate steps. Verification checks your domain file. Listing is the operator review that makes the record public.

To update the listing, publish a new file and verify again with the same domain and slug. Re-verification updates the name, `play_url`, connect hosts, and policy. It does not change the pending, listed, or hidden state.

A different slug for the same domain conflicts. The same slug claimed by another domain also conflicts. The hub returns HTTP 409. Contact the hub operator privately. There is no self-service transfer.

Set `policy.allow_client_streams` explicitly. Do not rely on omission. This hub's fetcher defaults an omitted field to `true`. Omission therefore allows client streams claiming your listing. Set it to `false` to refuse them.

A static well-known file proves **domain ownership**. It does not by itself classify your game output — `privacy_mode` claims must reflect what the hub actually applied, and the verification status shown to viewers is derived from the hub's check, not from self-assertion. Update the same domain and verify again to correct a listing.

After an operator lists you, you get:

1. A row in the directory with **Play** (your `play_url`, opened in a new tab) and **Watch** controls. While watching a stream that carries a `play_url`, the player stage offers **Play this MUD** to the same destination.
2. Online player counts when the operator enables the crawler and your MUD supports Telnet MSSP (Option 70).
3. A live-status SVG badge for your GitHub README or website:

```markdown
[![Live on MUDcast](https://your-hub.example/v1/muds/yourmud/badge.svg)](https://your-hub.example/?mud=yourmud)
```

The badge reads only published (`<= t_pub`) streams. It matches them to your listing by slug, then domain, then Telnet/TelnetTLS host[:port], then name.

Badge states include `live`, `verified`, `pending`, `listed`, and `unlisted`. Watch the word `pending` here. In badge states, `pending` means listed but never MSSP-crawled. The SVG description ends with `last_crawled: never`. It adds `policy_checked_at` when the hub has checked policy. The hub cannot tell that case from crawling being disabled by the operator.

A directory record still awaiting review is a different case. Its badge reads `unlisted`. Use the interactive [Dynamic Badges & Embeds](/docs/dev-kit/badges/) builder to preview `flat` and `broadcast` badge styles and copy ready-to-paste snippets.

:::note[Control your listing]
The hub binds your slug to your domain. Set `policy.allow_client_streams` to false to decline client streams claiming your listing. Set `policy.stop_streams` to an array of stream IDs to stop specific broadcasts claiming your slug or domain. Publish the file and verify again — re-verification also stops already-live matching streams that the new policy forbids. The hub matches a client's self-reported MUD claim by tiers (slug/domain, then Telnet/TelnetTLS host[:port] — proxy sends host, Mudlet host:port — then name. Stronger tiers win.) An unattested client can still *claim* your identity. It does not prove control of the domain. That limit is why `allow_client_streams`/`stop_streams` exist and why attestation (Level 3) is separate. Contact the operator privately about false labels or saved clips.

| Policy field | Directory listing | Unattested client stream (Mudlet/proxy) | Attested native stream |
|---|---|---|---|
| `min_delay_sec` | Stored on re-verify. Shown per listing | Matching listing raises the floor (`delay_enforced`). A too-short claimed delay is raised, not trusted | Floor is the highest of well-known policy, attested `min_delay_sec`, listed policy, and the hub minimum |
| `allow_client_streams: false` | Stored on re-verify. Stops live unverified matching streams | Refused at ingest (`client streams disabled`) | Not refused on this field (attestation proves domain control) |
| `stop_streams: [ids]` | Stored on re-verify. Stops live matching IDs | Refused at ingest for a listed ID | Refused for IDs in the signed domain's document or the listing |
:::

---

## Level 2: Embed Live Streams on Your Website (3 Lines of HTML)

Want a `/live` page on your own website? `<mudcast-player>` is a zero-build standard Web Component — no bundler, no framework, no lock-in. Copy `stream-id` from your hub's watch link. The link looks like `/?stream=your-stream-id`:

```html
<script type="module" src="https://your-hub.example/packages/player/mudcast-player.js"></script>
<mudcast-player hub-url="https://your-hub.example" stream-id="your-stream-id" theme="dark"></mudcast-player>
```

Note for packagers: the player imports `@mudcast/core` (`../core/index.js` when served from a hub's `/packages/` directory), so deploy **both** packages — copying only `mudcast-player.js` is not sufficient.

---

## Level 3: Native Server Integration (Optional, Advanced)

When you're ready for **cryptographically verified streams** (`verified_mud: true`), server-side **structural privacy** (tells/passwords never leave your server), and in-game GMCP `MUDcast 1` controls, head to the [Advanced: Native Server SDK & GMCP](/docs/guides/native-server/) guide.
