# MUDcast Universal Mudlet Package (`mudcast.mpackage`)

A zero-dependency, pure-Lua Mudlet broadcaster for **any MUD**. It implements [MCSP v0.2](../../docs/spec/MCSP-v0.2.md) over Mudlet's built-in `postHTTP()` and `yajl` JSON library.

`mc` commands are Mudlet commands. Type them in the Mudlet command bar. They are not in-game commands.

The code default hub is `https://mudcast.org`. That hub has not launched. It operates no public hub. Set your own hub first. Run `mc hub <url>` before `mc live`. Check the Hub line in the `mc live` preview. The package works against any self-hosted `mudcast-server`.

---

## Install in Mudlet

1. Open the profile you play in, in **Mudlet** (4.x).
2. Go to **Toolbox -> Package Manager -> Install**.
3. Select [`mudcast.mpackage`](./mudcast.mpackage).
4. Type `mc help` in the Mudlet command bar to verify it loaded. You should see the `[ MUDcast ]` help list. It lists `mc live` first.

To rebuild `mudcast.xml` and `mudcast.mpackage` after editing [`src/mudcast.lua`](./src/mudcast.lua):

```bash
./integrations/mudlet/build.sh
node --test integrations/integrations.test.mjs
```

The archive is built deterministically. The tests check that the package matches the sources. They run the Lua with mocked Mudlet APIs. They use a private local `redis-server`. They skip that part if `redis-server` is not installed. They do not replace a test in the Mudlet GUI.

---

## Go live

1. Set a hub you trust. Run `mc hub https://your-hub.example`. The code default hub has not launched.
2. Turn on only the sharing you want. Set these before `mc live`. `mc gmcp on` shares GMCP data. `mc clips on` lets viewers save clips. `mc vod on` allows video on demand. `mc character <name>` shares a public character name. All of these stay off by default. A character name stays unshared by default. Changing one clears a preview. Run `mc live` again after a change.
3. Log in to your MUD. Start streaming after login.
4. Type `mc live 30`. Check the preview. The Hub line must name the hub you set. The Listing line says PUBLIC by default. You can choose Unlisted on the pairing page instead. Nothing is sent yet.
5. Type `mc confirm`. Mudlet prints a pairing code and an approval link. Open the link and approve the code in your browser. Choose Public or Unlisted there.
6. Back in Mudlet you should see a PUBLIC or UNLISTED line and a Watch link. The stream starts after the hub accepts the token.

---

## Commands

All commands accept either `mc` or `mudcast` as the prefix and are handled strictly client-side (never sent to the MUD):

| Command | Description |
|---|---|
| `mc live [delay]` | Show a preview of exactly what would leave your computer. Sends nothing. |
| `mc confirm` | Accept the preview, pair in the browser (RFC 8628), and start. |
| `mc preview` | Show the preview again. |
| `mc stop` | Stop capture at once, discard unsent text, and end the stream. Reported as done only when the hub acknowledges. Does not purge the delay buffer or revoke the token. |
| `mc revoke` | Revoke your ingest token at the hub (pair again to resume). On failure the token may stay valid until it expires 24 hours after approval. Run `mc revoke` again to retry. |
| `mc panic` | Stop capture at once and ask the hub to purge the unpublished delay buffer. See below. |
| `mc blackout` | Toggle full blackout (nothing new is captured). |
| `mc unmask` | Resume after blackout, map mask, or a confirmed panic. |
| `mc mask` | Toggle map mask (`Room.Info` not sent. Terminal text, including room names, still is). |
| `mc clip [title]` | Save what viewers have **already seen**. Needs `mc clips on` for this stream. Refused during blackout. Saved only once a link appears. |
| `mc delay <sec>` | Delay in whole seconds, 0 to 86400 (default `30`). |
| `mc gmcp on\|off` | Share vitals, level/class/race/position, and room data (default **off**). |
| `mc clips on\|off` | Let viewers save clips (default **off**). |
| `mc vod on\|off` | Allow video on demand (default **off**). |
| `mc character <name>` | Public character name (default **not shared**, `off` to clear). |
| `mc test <line>` | Check whether the filter would drop a line. |
| `mc hub <url>` | Self-hosted hub. `https://` only, except `http://` on localhost or loopback. |
| `mc status` | Show connection, delay, mask, panic, and filter status. |
| `mc help` | Display the command reference. |

Consent options apply to the next stream (`mc gmcp off` applies immediately). Your Mudlet profile name is never used.

### Panic, stop, and what cannot be undone

- `mc panic` reports **requested** first and **CONFIRMED** only when the hub acknowledges that exact request. It tries five times, then reports **NOT CONFIRMED**. Capture stays off until then. Run `mc panic` again.
- `mc panic` also works shortly after `mc stop`, while delayed text may still be waiting.
- Text already published cannot be recalled. Stopping does not purge the delay buffer.
- If delivery of normal data fails repeatedly, capture blacks out instead of continuing.

---

## Self-Hosted Hub

To stream to your own `mudcast-server` instead of the (unlaunched) code default `https://mudcast.org`:

```text
mc hub https://live.example.com
mc live 60
mc confirm
```

For local development, `mc hub http://127.0.0.1:8787` is accepted.

You can also set `mudcast.hub_url` and `mudcast.delay_sec` in your own Mudlet profile scripts.

---

## Honest Privacy & Capability Notes

Per MCSP v0.2 (**Authentication != Privacy**), this universal client package always declares:

- `verified_mud: false` (client capture cannot assert MUD server identity)
- `privacy_mode: "heuristic"` (client-side pattern filtering, **not** server-side `structural` classification)
- `delay_enforced: false` (delay is player-configured unless a hub enforces a floor)
- `profiles: ["basic"]` (UTF-8 + ANSI SGR scrolling output + standard GMCP `Char.Vitals`, `Char.Status`, `Room.Info`)

### What the heuristic filter suppresses locally

Before lines enter the outbound batch queue, `mudcast.isPrivateLine()` suppresses common:

- Private tells, whispers, and pages (`tells you`, `You tell`, `whispers`, `pages you`, `(private)`)
- Party/group chat by default (`mudcast.include_party_chat = false`)
- Password, passphrase, email, and bearer-token prompts
- Up to five wrapped continuation lines after a private message with an unclosed quote

It over-suppresses on purpose. Any line containing `whispers` or `gtell` is dropped. After a panic, only `mc unmask` resumes capture. `mc blackout` will not lift it.

Profile limits cover scrolling text with ANSI SGR and the three GMCP packages only. Only allowlisted fields are shared. Other package names are not shared. `mc test` checks one line. It does not check wrapped continuation lines.

There is no detection of the server's password-echo mode. Start streaming after you have logged in.

Because every MUD formats channels differently, **heuristic filtering is best-effort** and unrecognized text is published. If sensitive text ever appears on screen while streaming with a delay (e.g. `mc live 60`), run `mc panic` within the delay window to wipe both the local queue and the hub's unpublished delay ring before viewers see it.

You can customize `mudcast.privacy_patterns` and `mudcast.party_chat_patterns` in your own Mudlet scripts.

### Zero Credentials Over Telnet

Broadcaster authentication uses [RFC 8628](https://www.rfc-editor.org/rfc/rfc8628) device pairing. Mudlet talks directly to the hub over HTTPS. The pairing calls are `POST /v1/device/code` and `POST /v1/device/token`. Pairing polls at the hub interval. `authorization_pending` keeps polling until the code expires. Then run `mc live` and `mc confirm` again. `slow_down` adds 2 seconds to the poll wait. A failed code request streams nothing. That rule includes a hub 429 response. Wait. Retry from `mc live`. The hub pairing page honours `Retry-After` / `retry_after_sec` with a countdown. Bearer tokens go only in HTTPS `Authorization: Bearer <token>` headers to the hub. They are never transmitted over Telnet. They are never passed to the MUD server.
