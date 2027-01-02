---
title: Privacy notice (draft)
description: Plain-English notice for the hosted MUDcast service — what is public, what is tracked (it is not), how long things are kept, and what cannot be taken back.
banner:
  content: 'DRAFT: approved hosted policy adopted; deployment checks still pending. Not a claim of legal compliance.'
---

:::caution[This is a draft]
MUDcast is pre-release software. The owner-approved hosted policy below is
adopted in this notice, but several hosted settings still need deployment
verification (see *Still to verify before this stops being a draft*). Where a
hosted commitment differs from what the current source code measures, both
are stated. This page is not legal advice and is not a claim of legal
compliance. Last edited 1 January 2027.
:::

## The short version

- **You can watch without an account, and watching is not tracked.** There is
  no Google Analytics, advertising, third-party analytics JavaScript,
  beacon, fingerprinting, unique-visitor count or viewer history. Future
  Search Console use, if any, is by DNS verification only. Optional
  Cloudflare use is limited to aggregate network counts only — no Web
  Analytics beacon. No new public dashboard is added; private operational
  metrics stay on the operator socket, with no per-user tracking or export.
- **Anything broadcast past the delay is public** (public streams) **or
  anyone-with-the-link** (unlisted streams). The delay and panic drop only
  unpublished text. Published text and saved clips cannot be recalled once
  other people have copied them.
- **Clips are opt-in by the broadcaster, then anyone can save one** without
  signing in. Saved clips on the hosted service are kept up to 30 days.
- **Signing in** (only needed to broadcast on the hosted service) uses
  Google, Discord or GitHub with minimized scopes. We do not request an
  email scope or store an email address. Your stable private provider ID is
  used only for enforcement (blocks and token limits); the public handle is
  the only name shown on streams.
- **We never sell your data, target ads with it, or train AI on broadcasts**
  without your separate explicit permission.
- **Age:** the hosted service is for people aged **13+**, or the higher
  minimum age where you live. We do not collect date of birth — please do
  not send one.
- **Questions or removals:** email
  [privacy@mudcast.org](mailto:privacy@mudcast.org). Forwarding to the
  operator is configured. We aim to acknowledge within **7 days** and aim
  to resolve within **30 days**. Appeals are handled by a human, by email.

## Who runs this

The hosted `mudcast.org` service is operated by **Zach Greene** in
**South Carolina, USA**. No private address is published. Email
[privacy@mudcast.org](mailto:privacy@mudcast.org) for privacy questions or
removal requests; keep passwords, pairing codes, tokens and private
transcripts out of those emails. End-to-end delivery to the operator's
intended inbox was confirmed by an operator test message on 2027-01-01
(see *Still to verify* for the mailbox-checking arrangements that remain
to be recorded).

If you use a hub run by someone else, that operator decides what happens to
your data and this notice does not cover their hub. MUDcast can be
[self-hosted](/docs/guides/self-hosting/).

## Just visiting (anonymous watching)

You can browse, watch streams and clips, read the docs and use `/demo`
without signing in. `/demo` plays a scripted synthetic broadcast generated
inside your own browser; it never joins a real stream and involves no real
player.

The shipped pages load no advertising, analytics, tag managers, third-party
scripts or web fonts, and write no cookies from JavaScript. That describes
the current source build; it is not a guarantee about a future build or an
external proxy.

Your browser sends your IP address with each request. The hub uses it **in
memory only** as a rate-limit bucket key (per route class; IPv6 grouped to
its `/64` network). It is never written to disk or to the hub's own log
lines by the hub code, and there is no hub access log. The shipped Caddy
configuration also has no access-log directive (errors go to stderr).

- **Approved hosted setting and measured source default:** idle IP bucket
  entries are evicted after **15 minutes** in both limiter maps. The hub
  sweeps idle entries periodically (and on rate-limit checks; sweeps run
  at most about once a minute), so a key does not stay until restart and
  entries idle for 15 minutes are removed at the next sweep after that
  threshold.

Private operational metrics (counts such as streams, viewers in aggregate,
clip files, disk space and fixed-label auth counters) are available only on
the operator's private socket. They are not labelled by IP, handle or
person, are not exported per user, and no new dashboard is planned.

## Signing in

Sign-in is through Google, Discord or GitHub, whichever the operator turns
on; production requires at least one provider. We never receive your
provider password. We do not request an email scope and do not read or
store an email field. The OAuth access token is used once to fetch the
profile and then discarded; no refresh token is kept.

| Provider | Scope requested | Profile fields read | Public handle | Display name / avatar |
|---|---|---|---|---|
| Google | `openid` | `sub` only | `google_` + 24 hex characters — a pseudonym, not your Google name | No display name or avatar is read, stored for display, or shown |
| Discord | `identify` | `id`, `username` | Your Discord username | No display name or avatar is read or shown |
| GitHub | (none) | `id`, `login` | Your GitHub login | No display name or avatar is read or shown |

Minimization commitment: names, email, OAuth scope and remote profile
images are kept to the minimum above. Signed-in pages show only your
public handle, with a small **local** initials avatar generated in your
browser from that handle. No remote profile image is loaded, so a
provider's servers do not see a routine avatar request from your browser.

Your identity lives in a signed but **unencrypted** `mudcast_session`
cookie (anyone who obtains it can read its JSON), not in a server account
database. It holds provider, provider account ID (`subject`), public
handle, and issued/expiry times — no display name, email or avatar URL is
stored for display (a cookie minted by an older build may still carry
those fields; the server strips them on read and never returns them).
`GET /auth/me` returns only the provider label and your public handle
(plus an `authenticated` flag); nothing about you is copied into public
listings, clips or webhooks.

**Private enforcement ID.** Blocks and pairing limits for signed-in
broadcasters use a stable private ID derived from provider + provider
account ID (`provider:subject`). It is never published on streams, clips or
public pages and is not returned by `/auth/me`. It appears only on the
private operator socket and, if you are blocked, in the operator's block
file on the hub host; application log lines carry only a short
irreversible hash of it, not the ID itself. A username change does not
change it, and matching usernames on different providers do not merge
accounts.

## Cookies and browser storage

The hub sets only two cookies, both `HttpOnly`, `SameSite=Lax`, `Path=/`
and `Secure` in production. Signed-out browsing sets no cookies.

| Name | Where | Purpose | Lasts |
|---|---|---|---|
| `mudcast_session` | Cookie | Keeps you signed in | Up to 24 hours |
| `mudcast_oauth_state` | Cookie | Signed login-state / PKCE check while signing in | Up to 10 minutes |
| `mudcast-theme`, `starlight-theme` | Local storage | Light/dark/high-contrast choice | Until you clear site data |
| `mudcast.speechMode`, `mudcast.fontSize`, `mudcast.lineSpacing` | Local storage | Player accessibility settings | Until you clear site data |
| `mudcast-broadcaster` | Local storage | Free-text handle prefill, only when not signed in (no-OAuth hubs) | Until you clear site data |
| `sl-sidebar-state` | Session storage | Docs sidebar open/closed state | Until the tab closes |

Signing out (`POST /auth/logout`) clears the session cookie and records a
hash of the session server-side until its original expiry (≤24 hours) so a
copied cookie stops working. Known caveat: if saving that record fails, the
hub returns HTTP 500 and keeps your cookie for retry, while refusing the
session in memory until restart; the sign-out buttons do not surface that
error, so the page can look signed out while the cookie would work again
after a restart. Signing out does not stop a live stream or revoke a
pairing token — use `##revoke` for that. Rotating the session secret ends
all login sessions at once.

## What becomes public

**Public** is the default visibility at pairing approval; **Unlisted** is a
visible alternative chosen before approval. Anyone with an unlisted link
(stream, clip or by-id summary) can watch and can pass the link on. Unlisted
streams and clips stay out of public lists, badges, directory ranking and
webhooks, and no hub page lists them. Visibility is fixed to the approved
pairing token; the producer cannot change it mid-stream.

Once the delay (`t_pub = t_now - effective_delay`, at least the hub floor;
production refuses a floor below 30 seconds) has passed, anyone who can
reach the stream may see: streamed game text and allow-listed GMCP data;
title, MUD, broadcaster and character names, room/zone names, start time,
viewer count and effective delay; AI agent labels for agent streams; live
snapshots and `.mcast` downloads; and, for saved clips, a clip page,
download and preview cards. If the operator configures webhooks, public
stream/clip notices go to that service (no viewer IPs). There are no
retraction webhooks: removing something later does not notify recipients,
link previews or people who already downloaded it.

`##panic` wipes only the **unpublished** delay ring and blacks out further
output. It cannot recall published text or saved clips, and is unconfirmed
until the hub acknowledges it. Privacy filtering in client tools is
**heuristic** (best effort) and the hub does not filter stream text — it can
miss private messages and other players' chat. Read
[Go Live](/docs/guides/go-live/) before streaming.

## Clips

Clips are **off unless the broadcaster explicitly opts in** (`allow_clips`
defaults off). If clips are on but full replay is off, a clip covers only
about the last 60 seconds. Anyone — signed in or not — can then save and
download a clip; the saver is not recorded. A saved clip inherits the
stream's public/unlisted visibility. There is no self-service clip-delete
button and no bulk “delete all clips for this handle” action; removal is
per clip by the operator, matched by clip link/ID (or stream link/handle to
search). Copies already downloaded, shared, previewed or sent by webhook
cannot be recalled.

## How long things are kept

Hosted commitments below are owner-approved. “Source default” is what the
current code measures; where they differ, the hosted value is **not yet
verified** and must not be read as live fact.

| Information | Hosted commitment | Source default / status |
|---|---|---|
| Viewer IP rate-limit keys (memory only) | Idle keys evicted after **15 minutes**, both maps | Matches code (periodic idle sweep of both maps) |
| Ended stream with no viewers (memory only) | Dropped after **15 minutes** | Matches code (15-minute source default) |
| Pairing codes | **5 minutes** in memory | Matches code |
| Login session & ingest token | **24 hours** (token from approval; restart clears tokens) | Matches code (24 h TTLs) |
| Opt-in saved clips | Up to **30 days**, then deleted | Matches code default (30 d / 500 clips / 1 GiB caps; env can override — hosted env to confirm) |
| Ended moderation block records | kept for 90 days and deleted automatically | Matches code (hourly/startup sweep) |
| Logged-out session hashes | Until original session expiry (≤24 h) | Matches code |
| Access logs | **Off** | Hub writes none; shipped Caddyfile has no `log` directive |
| Redacted diagnostics | **7 days** | Proposed hosted operations — pending deployment |
| Backups | **Encrypted, 7 days, excluding clips/gameplay** | Proposed hosted operations — pending deployment; the hub itself defines no backup schedule |
| Rollback quarantine copies | **Deleted after verified recovery** | Code never purges quarantine; proposed operator step after a verified restore |

Live stream text is memory-only and bounded per stream (scrollback, rings
and GMCP caps in the source). MUD directory records persist until hidden
(record kept, protections stay in force) or permanently deleted by the
operator on request — neither is time-based, and neither stops streams,
deletes clips or lifts blocks. Daily declaration rechecks of listed,
verified games flag three consecutive failures for human review; they never
delist automatically.

## Service providers

- **Cloudflare.** Email forwarding for `privacy@mudcast.org` is configured
  (reported as Cloudflare forwarding); messages pass through that service
  to the operator's mailbox, whose provider-side retention is outside this
  repository. Whether Cloudflare fronts website traffic (DNS/proxy/tunnel)
  is **not verified** by the source review — the deploy docs describe it as
  an optional path. If used for the website, the approved use is aggregate
  network counts only: no Web Analytics beacon, no per-user analytics. This
  notice update makes no change to any external service.
- **GreenCloud / hosting.** Earlier drafts named a GreenCloud virtual
  server. The current source does not verify the live hosting provider,
  server region or DNS/CDN in front of `mudcast.org`, so GreenCloud is
  **not stated here as a confirmed production fact**. In code, Caddy on
  loopback proxies to the hub with Let's Encrypt TLS and HSTS. Confirming
  the actual host, region and any CDN/proxy logging is a pre-launch item.
- **Sign-in providers** (Google, Discord, GitHub) receive the sign-in
  redirect visit, under their own policies. Signed-in pages load no
  remote profile images from them (see *Signing in*).
- **MUD servers** receive hub fetches of their public
  `/.well-known/mudcast.json` (hub IP only) when verification, attested
  streaming or daily rechecks run. Optional MSSP crawling (off by default)
  connects by plaintext Telnet to listed games only.
- **Webhook recipients and link previews**, if webhooks are configured,
  receive public stream/clip details from the hub's IP. Link-preview
  crawlers fetch public clip pages and cards when links are pasted
  elsewhere. Neither is notified of later removals.
- **Search Console (future, optional).** If ever used, verification is by
  DNS record only — no analytics script and no visitor tagging.

## Your choices and requests

Without contacting the operator you can: watch and browse anonymously;
block or clear cookies and local storage; choose Public or Unlisted before
approving pairing; leave clips/replay off; use `##panic`, `##stop` or
`##revoke`; and sign out. Blocking cookies stops sign-in from working.

Email [privacy@mudcast.org](mailto:privacy@mudcast.org) to ask for removal,
correction, deletion or review of a block. Include the stream/clip link (or
stream link/handle) and what you want — anonymous clip saves record no
creator identity, so links are how requests are matched. Never send
passwords, pairing codes, tokens, date of birth or private transcripts.

We aim to **acknowledge within 7 days** and aim to **resolve within
30 days**. **Appeals are by email and decided by a human.** Depending on
where you live you may have legal rights over your personal data; this
notice makes no statement that any particular legal regime applies or is
satisfied, and no legal conclusion should be drawn from it. Requests can be
limited by an active abuse block that must stay in force, by the absence of
creator identity on anonymous clips, or because copies are outside the
operator's control.

### Security problems are separate

Report vulnerabilities through GitHub's
[private vulnerability reporting](https://github.com/mudcast/mudcast/security/advisories),
not public issues. See the
[security policy](https://github.com/mudcast/mudcast/blob/main/SECURITY.md).

## Still to verify before this stops being a draft

Approved policy is adopted above. The following are **unverified deployment
or review gaps**, recorded here without any compliance claim:

1. Who checks the `privacy@mudcast.org` mailbox and how often. (The
   end-to-end delivery test itself is complete: the operator confirmed on
   2027-01-01 that a test message reached the intended inbox. That does
   not verify the separate private security-reporting path.)
2. Confirmed hosting provider/region (including whether GreenCloud is the
   live host), DNS/CDN/proxy in front of the site, and any provider-side
   logging — despite the approved “access logs off” setting.
3. Deployment of the proposed hosted operations marked above: 7-day
   redacted diagnostics, 7-day encrypted backups excluding clips/gameplay,
   and quarantine deletion after verified recovery — plus the after-deploy
   check that no proxy/CDN has injected a script or beacon into the served
   pages (see the predeploy walkthrough). The 15-minute retention values,
   minimized scopes and no-remote-avatar behaviour above are measured in
   the current source; confirming the *deployed* build and its hosted
   env/flags for clips and delay is still part of this item.
4. Legal and operational review for the operator's situation (including
   age rules where viewers live, and how the 13+ policy is applied without
   collecting date of birth). The code has no age gate; this notice states
   the policy and the no-DOB-collection commitment only.
