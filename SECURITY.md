# Security Policy

MUDcast streams live gameplay text. A security failure can expose private in-game communication — tells, party chat, passwords, or unpublishable location data — so privacy-relevant reports are treated as security reports and handled privately.

## Supported Versions

| Version | Status | Security fixes |
|---|---|---|
| `MCSP v0.2` (release candidate, `main`) | Pre-release software | Best effort |

MCSP is still evolving. Fixes land on `main`. Operators should rebuild from a reviewed revision and verify the packaged site before replacing a running instance.

## Reporting a Vulnerability

**Please do not open a public issue, discussion, or pull request for a security problem.**

Report privately using **GitHub's private vulnerability reporting** on [`github.com/mudcast/mudcast`](https://github.com/mudcast/mudcast/security/advisories) ("Report a vulnerability"). This reaches the maintainer team without any public exposure.

When reporting, please include:

- Affected component and commit hash (`cmd/mudcast-server`, `internal/hub`, `sdk/go`, `cmd/mudcast`, `packages/core`, `packages/player`, integrations).
- A minimal, **synthetic** reproduction: a scripted demo stream, a synthetic `.mcast` file, or a local fixture — never a real session.
- The observed behavior versus the invariant you believe was violated.

**Please never include:** raw private MUD logs or other players' messages, pairing codes, Bearer tokens, OAuth client secrets, session secrets, or credentials of any kind. Do not test against accounts, streams, or MUDs you do not own or operate yourself.

## Priority Invariants

Reports that touch these guarantees are triaged first (see [AGENTS.md](AGENTS.md)):

1. **Single publication timeline (`t_pub`)** — no consumer surface (live fanout, late-joiner `init` snapshot, `/v1/streams`, badges, clips, agent traces) may read ahead of `t_pub`; delay increases must never leak early and delay decreases must never reorder `seq`.
2. **Panic purge & blackout masking** — `p` must wipe the entire unpublished delay ring and blackout must suppress `o`, `g`, `a`, and `m` frames everywhere, including exports.
3. **Zero credentials over Telnet** — persistent Bearer tokens must never cross Telnet or in-game commands.
4. **XSS / ANSI sanitization** — HTML escaping before SGR rendering; OSC (including OSC 52), DCS, APC, and non-SGR CSI stripping; URL scheme validation (`http(s)`, `ws(s)` only).
5. **CORS boundaries** — wildcard CORS strictly on public read endpoints, never on `/v1/ingest*` or `/v1/device/*`.

## What to Expect

MUDcast is maintained by volunteers. Triage ownership sits with the **maintainer team — the repository owners listed on the GitHub project page**; there is no published individual contact address, rotation roster, or service-level agreement. Reports receive a best-effort acknowledgment and triage in the private reporting thread — there is **no guaranteed response time or bounty**. Disclosures are coordinated with the reporter; credit is given on request.

Before exposing a hub, run it behind a TLS-terminating proxy, bind to loopback, set `-min-delay` ≥ 30, configure real OAuth with a stable 32-byte `MUDCAST_SESSION_SECRET`, and review the [self-hosting guide](apps/docs/src/content/docs/guides/self-hosting.md) network inventory before exposing anything beyond loopback.

## Safe Harbor

Good-faith security research against your own self-hosted instance, the scripted demo, and synthetic data is welcome and will not be met with legal action. Research must avoid service degradation, real user data, and third-party MUD servers.
