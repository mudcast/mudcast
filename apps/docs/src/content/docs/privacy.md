---
title: Privacy notice (draft)
description: Draft plain-English notice about what a MUDcast hub handles, what becomes public, how long it is kept, and what cannot be taken back.
banner:
  content: 'DRAFT: pending operator review. Not final, and not a claim of legal compliance.'
---

:::caution[This is a draft]
MUDcast is pre-release software. This page describes a **proposed** hosted
service and planned features. The live setup has not been
fully checked against it, details may change, and it is not legal advice.
Last edited 31 December 2026.
:::

## Who this covers

The operator of the hosted `mudcast.org` service is Zach Greene, in
South Carolina, USA.

MUDcast can also be [self-hosted](/docs/guides/self-hosting/). If you use a
hub run by someone else, that operator decides what happens to your data, and
this notice does not cover it.

Email [privacy@mudcast.org](mailto:privacy@mudcast.org) for privacy questions or removal requests. Keep personal information out of public issues.

## The short version

- Anything you broadcast is meant to be public. The delay gives you time to
  stop something before it goes out. It does not make it private afterwards.
- The hosted pages do not include advertising or audience tracking.
- Signing in uses cookies. Some display settings are saved in your browser.
- Other people can save clips of your stream if you allow clips.

## Just visiting

You can browse and watch without signing in. On 28 December 2026, a fresh
Chromium browser visiting the homepage, pairing, downloads, docs and go-live guide loaded files only from the site itself, stored only
the documentation theme and sidebar settings, and received no cookies. That
was a single check, not a guarantee about every page or later versions.

Your browser still sends your IP address with each request. The hub uses it
in memory to limit abuse. The hub code does not write a log of page requests,
but the web server, host or network provider may keep their own logs. Those
settings and how long any logs last are **pending operator review**.

## Signing in

Sign-in is through Google, Discord or GitHub, whichever the operator turns
on. We do not receive your password. The provider handles your visit under
its own privacy policy.

| Provider | What the hub reads | Public broadcaster name |
|---|---|---|
| Google | Account ID, name, picture | A made-up ID starting `google_`, not your Google name |
| Discord | Account ID, username, display name, avatar | Your Discord username |
| GitHub | Account ID, username, name, avatar | Your GitHub username |

The hub does not ask for your email address. Your sign-in details are kept in
a signed cookie in your browser rather than in a user account database. The
cookie is protected against changes but is not encrypted. If there is an
avatar, your browser loads it from the provider's servers.

## Cookies and browser storage

| Name | Type | What it does | Lasts |
|---|---|---|---|
| `mudcast_session` | Cookie | Keeps you signed in | Up to 24 hours |
| `mudcast_oauth_state` | Cookie | Protects the sign-in step | About 10 minutes |
| `mudcast_return_to` | Cookie | Returns you to your page after sign-in | About 10 minutes |
| `mudcast-theme` | Local storage | Site theme | Until you clear it |
| `mudcast.speechMode`, `mudcast.fontSize`, `mudcast.lineSpacing` | Local storage | Player accessibility settings | Until you clear it |
| `mudcast-broadcaster` | Local storage | Name remembered on the pairing page | Until you clear it |
| `starlight-theme` | Local storage | Documentation theme | Until you clear it |
| `sl-sidebar-state` | Session storage | Documentation sidebar | Until the tab's session ends |

You can clear or block these in your browser. Blocking cookies will stop
sign-in from working.

When you sign out, the hub also stores a fingerprint (hash) of that session
and its expiry time, so a copied cookie stops working. Expired entries are
removed at a later sign-out, not on a timer. Signing out does not stop a live
stream or cancel a pairing token.

## What becomes public

The hosted preview requires sign-in to approve a broadcast. **All broadcasts are listed.** Anyone with hub access can see the title, MUD, broadcaster name, character name and viewer count on Watch and in the public stream list. Do not rely on keeping your link secret. This preview does not offer unlisted broadcasts.

Once the delay has passed, anyone may see:

- the game text and game data being streamed, which can include room, map,
  health and similar details;
- the stream title, MUD, broadcaster name, character name, room and zone
  names, start time and viewer count;
- any AI agent details, for streams run by an AI;
- live-status badges, and for saved clips a clip page, a downloadable file
  and preview cards showing some of the text;
- if the operator sets up notifications, a message to a service such as
  Discord with the stream or clip details.

Link previews on other sites may copy titles, names and card images.

**Text can mention other people.** Filtering in the current client tools is
best effort and can miss private messages. Read
[Go Live](/docs/guides/go-live/) before streaming.

### The delay and the panic command

Viewers, clips and listings follow the same delayed timeline. The shipped
production setup enforces at least 30 seconds, and a MUD or broadcaster can
ask for more. The panic command (`##panic` in the client proxy) throws away
text that has not been published yet. It cannot recall what has already gone
out.

## How long things are kept

These are the software's defaults. The values used on the hosted service are
**pending operator confirmation**.

| Information | Default |
|---|---|
| Live and recent stream text | In memory, size-limited. An ended stream is dropped about an hour after it ends, once nobody is watching. A restart clears it. |
| Pairing codes | 5 minutes, in memory |
| Broadcaster pairing tokens | 24 hours, in memory |
| Saved clips | Up to 30 days. Older clips can go sooner when the limit of 500 clips or 1 GiB is reached. |
| MUD directory listings | Until the operator hides them. Hiding removes a listing from every public page. The hub keeps the listing's record (its slug, domain and rules) so the MUD's protections stay in force, for as long as the hub runs. |
| Operator blocks | Until the operator lifts them or a time-limited block expires: the blocked broadcaster handle or stream ID, the operator's reason, who decided and when. After a block ends, its record (with who lifted it and when, or when it expired) is kept for 90 days and deleted automatically |
| Server and provider logs, backups | **Not yet decided** |

A stream can turn clips off. If it allows clips but not full replay, a new
clip can cover only about the last 60 seconds. If clips are allowed, a viewer
can save or download one; you do not have to make it yourself.

Deleting a clip from the hub does not delete copies that people downloaded,
posted elsewhere or that another service cached. Backups may also hold a copy.

## Service providers

The hosted service runs on a GreenCloud virtual server. Cloudflare manages
the domain. We are checking which infrastructure services process visits,
where they process them and how long they keep logs. Sign-in providers, and notification services such as Discord,
also receive data when those features are used. The optional server traffic
monitor in the repository records data totals, not visitor addresses or
packet contents.

A MUD that asks to be verified has a public file on its domain fetched by the
hub. A hub operator may also turn on checks of public MUD status information.

## Your choices and requests

You can:

- not broadcast, or use panic to drop unpublished text;
- leave clips and full replay off (in the `mudcast proxy` client they stay
  off unless you start it with `--allow-clips` or `--allow-vod`);
- sign out and clear your browser storage;
- ask the operator to delete a clip, stop a stream or hide a directory
  listing, including when you appear in someone else's stream. Hiding removes
  a listing from every public page but keeps its record; say so if you want
  the record itself deleted, which today means the operator removing it from
  the hub's data file by hand;
- ask what is held about you, or ask for it to be corrected or deleted.

There is no self-service button for deleting saved clips. Depending on where
you live, you may have legal rights over your personal data. Some requests
may be limited, for example when information is needed to deal with abuse or
when copies are outside the operator's control.

Email [privacy@mudcast.org](mailto:privacy@mudcast.org) with the stream or clip link and what you want removed. Never send passwords, pairing codes or private transcripts.

### Security problems are separate

Report security vulnerabilities through GitHub's
[private vulnerability reporting](https://github.com/mudcast/mudcast/security/advisories),
not the public issue tracker. See the
[security policy](https://github.com/mudcast/mudcast/blob/main/SECURITY.md).

## Still to be decided

Before publication, the operator needs to confirm hosting providers and locations, logs and backups, the retention
settings in use, how requests are handled, any rules about children, and the
legal basis for processing where one is required.

For that review, not as a statement that any of it is met:
[GDPR Article 13](https://eur-lex.europa.eu/eli/reg/2016/679/oj/eng/) lists
information that notices may need to give, and the
[CNIL's guide to legal bases](https://www.cnil.fr/en/sheet-ndeg15-take-account-legal-basis-technical-implementation)
explains how they affect design.

See also the draft [community terms](/docs/terms/).
