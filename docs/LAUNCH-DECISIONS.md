# Hosted launch decisions · 31 December 2026

These are approved product requirements. Record implementation and test results in [acceptance](ACCEPTANCE.md) before opening. They do not authorize opening the domain.

- Anyone can watch, browse the directory, use the demo and offer accessibility feedback without a MUDcast account.
- Pairing defaults to public with a visible unlisted choice. Anyone with the link can watch an unlisted stream. Keep it out of discovery, rankings and automatic promotion. Explain link sharing before approval.
- Hide directory listings promptly on request. Support a separate deliberate permanent deletion including associated verification records.
- Retain active moderation blocks during enforcement. Purge expired or lifted block records automatically after 90 days.
- Rank verified games streaming now first, then recently streamed games, then alphabetical. No voting or player-count ranking. Check approved, opted-in declarations daily. Three consecutive failures trigger human review before delisting.
- Offer a permanent, clearly labelled synthetic broadcast at /demo through the real player. No installation, sign-in or wait for a live caster. Include movement, combat, vitals, speech controls, pause and catch-up. Let people volunteer for screen-reader testing once other opening gates pass. Track human validation separately.

## Discord video after the demo works

Capture the actual demo for a 10–15 second captioned, silent-friendly video. Try Anomaly/Bloodshot, with Charm VHS optional for a terminal insert. Use only synthetic gameplay. Keep the demo label visible. Avoid real player names, credentials, notifications and unrelated desktop content.

- 0–3 seconds. Open on the MUDcast wordmark and a room change.
- 3–10 seconds. Let a short combat exchange play with ANSI colours, prompts and changing HP. Frame for a phone in Discord.
- 10–13 seconds. Hold on the readable address mudcast.org/demo and “Open source”.

Draft accompanying message

> hey, I made MUDcast. it’s like Twitch for MUDs, and it’s open source. you can try it here without signing in: https://mudcast.org/demo

Include a short text description of the action. Verify the link from outside the preview before sharing. Obtain separate approval for outreach.

## Hosted privacy policy (owner-approved, 1 January 2027)

Approved hosted requirements. Implementation and deployment verification are separate — adopting this policy in the notices does not authorize opening the domain, and no external service is changed by it. Measured source defaults and pending items are audited in [data inventory](DATA-INVENTORY.md) (*Hosted policy vs measured source defaults*).

- No Google Analytics, advertising, third-party analytics JavaScript, beacons, fingerprinting, unique-visitor counts or viewer history. Future Search Console, if used, by DNS verification only. Optional Cloudflare use limited to aggregate network counts only — no Web Analytics beacon.
- No new dashboard. Preserve private operational metrics on the operator socket only; no per-user tracking or export. Watching stays anonymous.
- Enforcement uses the stable private `provider:subject` ID; only the public handle is shown publicly. Minimise names, email, OAuth scope and remote profile images (no email scope/field; no remote avatar loading — the UI shows a local initials avatar derived from the public handle).
- Retention (hosted commitments): idle IP limiter eviction **15 minutes in both maps**; ended viewerless streams **15 minutes**; pairing **5 minutes**; session and ingest tokens **24 hours**; explicit opt-in clips **30 days**; ended moderation records **90 days**. The hub-code values now measure exactly these in source (integrator-verified against code and the hosted-privacy tests); the operations items below remain proposed hosted configuration until deployed and verified.
- Operations (hosted commitments, pending deployment): access logs off; redacted diagnostics **7 days**; encrypted backups **7 days excluding clips/gameplay**; rollback quarantine deleted after verified recovery (the hub never purges quarantine itself).
- Operator: Zach Greene, South Carolina, USA; no private address published. `privacy@mudcast.org` forwarding configured (reported Cloudflare) — end-to-end delivery subtask **complete**: operator confirmed on 2027-01-01 that a test message to `privacy@mudcast.org` reached the intended inbox (this closes only that subtask; private reporting, mailbox reader/cadence and the other B5 gates remain separate and open). Acknowledge requests within **7 days**, aim to resolve within **30 days**; human appeals by email.
- Age **13+**, subject to any higher local minimum age; no date-of-birth collection. Never sell data, target ads, or train AI on broadcasts without separate explicit permission.
- Describe Cloudflare and GreenCloud accurately: Cloudflare email forwarding is configured and a Cloudflare site path is optional/unverified; GreenCloud hosting is **not verified** in source and must not be stated as live until the operator confirms the actual host/region and any provider logging.
- No legal conclusions and no compliance claims in the public notices. Known law/operational review gaps stay internal (data inventory §15) until reviewed.
