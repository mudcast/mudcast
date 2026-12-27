# MUDcast Universal Mudlet Package (`mudcast.mpackage`)

A zero-dependency, pure-Lua Mudlet broadcaster for **any MUD**, implementing [MCSP v0.2](../../docs/spec/MCSP-v0.2.md) over Mudlet's built-in `postHTTP()` and `yajl` JSON library.

Works out of the box with `https://mudcast.org` or any self-hosted `mudcast-server`.

---

## Install in Mudlet

1. Open your profile in **Mudlet** (4.x).
2. Go to **Toolbox -> Package Manager -> Install**.
3. Select [`mudcast.mpackage`](./mudcast.mpackage).
4. Type `mc help` in the Mudlet command bar to verify it loaded.

To rebuild `mudcast.xml` and `mudcast.mpackage` after editing [`src/mudcast.lua`](./src/mudcast.lua):

```bash
./integrations/mudlet/build.sh
```

---

## Commands

All commands accept either `mc` or `mudcast` as the prefix and are handled strictly client-side (never sent to the MUD):

| Command | Description |
|---|---|
| `mc live [delay]` | Pair with the hub via RFC 8628 browser flow and start broadcasting (optional delay in seconds; default `30`). |
| `mc stop` | Send an exit frame (`x`), flush, and stop broadcasting cleanly. |
| `mc mask` | Toggle **map mask** (`Room.Info` suppressed while terminal text continues). |
| `mc blackout` | Toggle **full blackout** (all terminal output, GMCP, and markers suppressed locally and on the hub). |
| `mc panic` | **Immediately** wipe the local unsent queue, enter blackout, and send a `p` panic purge frame to wipe the hub's unpublished delay ring `[t_pub, t_now]`. |
| `mc clip [title]` | Emit a clip marker (`m`) and request a shareable `.mcast` clip from the hub (`POST /v1/streams/<id>/clips`). |
| `mc delay <sec>` | Set stream delay in seconds (default `30`). |
| `mc hub <url>` | Point the broadcaster at a custom or self-hosted MUDcast hub (must be `https://` or `http://`). |
| `mc status` | Show connection state, hub URL, stream ID, watch URL, delay, mask, and filtered line count. |
| `mc help` | Display the command reference. |

---

## Self-Hosted Hub

To stream to your own `mudcast-server` instead of `https://mudcast.org`:

```text
mc hub https://live.example.com
mc live 60
```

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

Because every MUD formats channels differently, **heuristic filtering is best-effort**. If sensitive text ever appears on screen while streaming with a delay (e.g. `mc live 60`), run `mc panic` within the delay window to wipe both the local queue and the hub's unpublished delay ring before viewers see it.

You can customize `mudcast.privacy_patterns` and `mudcast.party_chat_patterns` in your own Mudlet scripts.

### Zero Credentials Over Telnet

Broadcaster authentication uses [RFC 8628](https://www.rfc-editor.org/rfc/rfc8628) device pairing directly between Mudlet and the hub over HTTPS (`POST /v1/device/code` and `POST /v1/device/token`). Bearer tokens are sent strictly in HTTPS `Authorization: Bearer <token>` headers to the hub and are never transmitted over Telnet or passed to the MUD server.
