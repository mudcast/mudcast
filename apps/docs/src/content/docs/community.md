---
title: Community & Contributing
description: Welcoming, safe ways to play, test, build, list a MUD, design, translate, and contribute code to the open MUDcast protocol.
---

You don't need to know Go, run a MUD or read a protocol spec to help here. You
can play, listen, draw, translate, test or build, and a small report of what
confused you is a real contribution.

If MUDs are new to you, [watch the scripted demo](/demo) first. In 74 seconds,
Wren fights a troll, meets a ferryman and rings a bell in a drowned chapel.
There is no real player or game behind it.

The protocol specifications are public domain under
[CC0-1.0](https://github.com/mudcast/mudcast/blob/main/docs/spec/LICENSE), and
the code is [Apache-2.0](https://github.com/mudcast/mudcast/blob/main/LICENSE).
Independent clients, hubs and directories are welcome. You don't need
permission to make one.

> **Current status:** MCSP v0.2 is a draft release candidate. The hosted site is
> in private preview. You can run a local or self-hosted hub today.
> Accessibility sign-off with blind players has not been completed, so please
> report accessibility findings as observations.

## Pick your path

Share feedback in a [GitHub issue](https://github.com/mudcast/mudcast/issues)
and changes in a [pull request](https://github.com/mudcast/mudcast/pulls).
Each path below starts with something small.

### Players & broadcasters

**Start small:** follow [Set Up Without Go](/docs/guides/setup/) and tell us
where you got stuck.

- When you want to stream, [Go live](/docs/guides/go-live/) covers Mudlet,
  TinTin++ and other Telnet clients through `mudcast proxy`. Your MUD's server
  does not need to change.
- Rehearse first, check your MUD's rules and get consent before broadcasting.
  Start only after login, and never broadcast other players' private lines.
  Learn the panic command (`mc panic` in Mudlet, `##panic` in the proxy), which
  asks the hub to purge anything unpublished. Client filters are best-effort
  heuristics. They are not proof of safety.
- If game text or colours come through wrong, open an issue with your versions
  and a minimal **synthetic** example, such as scripted demo output or a
  made-up `.mcast` replay. Never use a live session or private log.

### Assistive-technology users & testers

**Start small:** try one part of the
[assistive technology walkthrough](https://github.com/mudcast/mudcast/blob/main/docs/AT-WALKTHROUGH.md).
When hosted volunteer testing opens, nontechnical volunteers use the
no-install [scripted demo](/demo) first, with no sign-in. The walkthrough's
local test page uses invented data and needs a copy of MUDcast and Node.js 22.

The player uses real, selectable text. It has speech modes, Pause and Catch up
(`Alt+P` / `Alt+C`), and spoken health, room and AI status on request (`Alt+V` /
`Alt+R` / `Alt+A`). It also has Dark, Light and High Contrast themes. The
[Accessibility Contract](/docs/reference/accessibility/) describes how it is
meant to behave.

- Try the player, the pairing page or the TinTin++ script with NVDA, JAWS,
  VoiceOver, Orca or a keyboard alone. Tell us what was noisy, awkward or
  impossible to reach. Tell us what worked well too, so we don't break it.
- Describe what you heard or read, in what order, and which keys you used. Plain
  text is more useful than a screenshot alone. Include the versions of your
  assistive technology and browser or client, and a synthetic example.

### Client & integration developers

**Start small:** make the viewer in
[Build a Custom Client](/docs/guides/custom-client/). You can write a JavaScript
client for an existing hub without installing Go.

- For another language, start with the
  [test fixtures](https://github.com/mudcast/mudcast/tree/main/docs/spec/fixtures).
  You could write a program that sends a stream, shows one or reads a `.mcast`
  replay. Tell us where the spec left you guessing.
- If you work with a coding agent, give it the
  [MUDcast integration skill](https://github.com/mudcast/mudcast/blob/main/skills/mudcast-integration/SKILL.md)
  and begin with synthetic data on a local hub.
- New client plugins and improvements to the Mudlet package and TinTin++ script
  are welcome. Keep secrets off Telnet. Pairing happens over HTTPS/TLS
  (RFC 8628), and players never type tokens into the game.

### MUD administrators & engine developers

**Start small:** read [Get Listed & Add Live Badges](/docs/guides/mud-admins/)
and try a listing on your own hub. It needs no game code, and a hub operator
reviews each listing before it appears.

- The same guide shows how to embed the player on your site.
- To build streaming into your game server, follow
  [Advanced: Native Server SDK](/docs/guides/native-server/). It explains what
  signing your sessions does and does not prove. Verified identity, privacy mode
  and delay enforcement are independent claims, so state only the ones you
  support.
- To run a hub, follow the [Self-Hosting Guide](/docs/guides/self-hosting/). It
  lists the outbound connections a hub can make. The hub sends no telemetry.
  Report bugs with a synthetic example.

### Artists & designers

**Start small:** check one player theme, badge or clip card for text that is
hard to read, and suggest a fix.

- [DESIGN.md](https://github.com/mudcast/mudcast/blob/main/DESIGN.md) has the
  colours and wordmark rules. Body text needs a contrast of at least 4.5:1
  (WCAG AA), or 7:1 in High Contrast.
- Check your work in Light and High Contrast as well as Dark. Include your
  contrast results and a text alternative for any image-only content.
- The wordmark in `assets/logo.svg` is a blue chevron and underscore around
  amber lettering. Keep those parts, keep the cursor still and don't swap in an
  emoji.
- Artwork merged into the code follows the
  [Apache-2.0 license](https://github.com/mudcast/mudcast/blob/main/LICENSE).
  Artwork under `docs/spec/` follows CC0-1.0. If you are unsure, ask in an issue
  before you start.

### Translators

**Start small:** open an issue titled `translation: <language>` and name one
page you would like to translate, so two people don't do the same work.

- The docs and player are English-only today, and there is no locale build yet.
  Docs pages are Markdown files under `apps/docs/src/content/docs/`, and you can
  send translations as pull requests. `README.md` and `CONTRIBUTING.md` are in
  the repository root.
- Keep protocol terms such as `t_pub`, `verified_mud`, frame codes and
  capability names recognisable. Tell us about any sentence that only makes
  sense with a screenshot or colour. Fixing it helps English readers too.
- Making the player's text translatable would be a welcome code contribution.
  Raise it in an issue first so the approach fits the zero-build packages.

### Code contributors

**Start small:** follow the first check in
[CONTRIBUTING.md](https://github.com/mudcast/mudcast/blob/main/CONTRIBUTING.md).
It needs only Python 3 and leads to a choice of small pull requests.

- The same page covers local setup (Go 1.26.9, with Node 22 for tests and the
  `apps/` sites), starter tasks and the checks to run (`make check`).
- Read [AGENTS.md](https://github.com/mudcast/mudcast/blob/main/AGENTS.md)
  before changing code. Its rules on the single `t_pub` timeline, panic and
  masking, credentials and accessibility are invariants.
- Keep pull requests small, add tests and use conventional commit titles
  (`feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`). Test on local hubs
  with synthetic events only, never against live services.

## Give feedback on the protocol

The protocol is still open to change before the v1 freeze. If you tried to
build from it and had to guess, we want to know where.

1. Open a [GitHub issue](https://github.com/mudcast/mudcast/issues) titled
   `protocol-rfc: <summary>`. Describe the problem, your proposed change, and
   its effect on the single `t_pub` timeline and privacy guarantees.
2. Propose spec changes against `docs/spec/MCSP-v0.2.md` (CC0-1.0). The spec
   stays in preview (v0.x) until independent implementations pass identical
   fixtures. The v1 freeze requires that evidence.
3. Review proposals from your own hub or client. You don't need to run the
   reference hub to take part.

The [MCSP v0.2 reference](/docs/reference/protocol/) explains the protocol, and
the [compatibility matrix](/docs/reference/compatibility/) records past runs.
Its earlier runs are undated and have not been re-verified for this release
candidate. Fresh, dated runs against your own hub are welcome as issues or pull
requests.

## Be safe, and keep others safe

- **Synthetic data only.** Reproduce bugs with scripted demo output, a
  synthetic `.mcast` file, or a local fixture. Never attach raw private MUD
  logs, other players' messages, pairing codes, Bearer tokens, or session
  secrets to a public issue or pull request.
- **Test only what you own.** Do not test against accounts, streams, or MUDs
  you do not own or operate. Good-faith research against your own
  self-hosted instance and the scripted demo is welcome; see
  [SECURITY.md](https://github.com/mudcast/mudcast/blob/main/SECURITY.md).
- **Report vulnerabilities privately.** Please do not open a public issue,
  discussion, or pull request for a security problem. Use GitHub's private
  vulnerability reporting on
  [`github.com/mudcast/mudcast`](https://github.com/mudcast/mudcast/security/advisories)
  ("Report a vulnerability"). MUDcast is maintained by volunteers: expect a
  best-effort acknowledgment in the private thread — there is no guaranteed
  response time or bounty.
- **Report conduct privately too.** The
  [Code of Conduct](https://github.com/mudcast/mudcast/blob/main/CODE_OF_CONDUCT.md)
  applies in all project spaces. Contact the maintainer team — the repository
  owners — through a private GitHub conversation, or use the same private
  reporting route and state that it is a conduct report. Include links and a
  plain-text description; never attach private logs or credentials.

## Licenses at a glance

| Material | License |
|---|---|
| Code (hub, SDKs, packages, integrations) | Apache-2.0 (`LICENSE`) |
| Protocol specifications under `docs/spec/` | CC0-1.0 public domain (`docs/spec/LICENSE`) |

Contributing means your code contributions are Apache-2.0 and your spec
contributions under `docs/spec/` are CC0-1.0, as stated in
[CONTRIBUTING.md](https://github.com/mudcast/mudcast/blob/main/CONTRIBUTING.md).

---

New here? Pick one path, try it on your own local hub, and open an issue to say
hello and tell us what happened. "I got stuck on step two" is a useful report.

If you like this project, please consider donating to [withmorehope.org](https://withmorehope.org).
