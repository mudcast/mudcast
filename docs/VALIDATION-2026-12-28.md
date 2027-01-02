# What we tested on 28 December 2026

We matched the deployed Linux hub and downloadable x64 proxy by SHA-256, then ran isolated copies on loopback with fresh data. No public broadcasts or traffic to third-party games. These measurements precede the candidate UI changes.

| Binary | SHA-256 |
|---|---|
| Hub | `d665a32573929a2be41024d7b9b671a608056e163b38377d34dece32ffcd92f1` |
| Proxy | `2d23ce8b430779d999b8bcab9431b6dcc452ce04fddc1c21cc778568c6774c4f` |

## Nine concurrent connections

Stock CircleMUD 3.1, tbaMUD 2025, ROM 2.4b6, Evennia 6.1.0, CoffeeMud 5.11.0.1, GoMud 0.9.10, PennMUSH 8b6305bc, FluffOS v2026.1202.0 with the Lil test mudlib, and Ranvier core 3.0.5 all ran locally. The harness paired separate proxies using synthetic sessions, waited for nine live IDs, then opened the upstream gates together. At five seconds all 122 checks passed, including banner attribution, late joins and delayed delivery.

At a 30-second delay, two runs with passive watchers failed 18 checks each. The hub waits at most 60 seconds for incoming JSON. Pairing, waiting for live status and then waiting out the delay exceeded that window. The deployed viewer lacked a heartbeat and could reconnect every minute.

The candidate viewer and test watcher now send a JSON ping every 20 seconds. The repeat passed 122/122, with greetings arriving 30.04–30.10 seconds after the harness timestamped the upstream greetings. A separate Node test using the updated core client against the isolated production hub held one connection for 68 seconds and received three pongs. Background tab suspension and prolonged mobile sleep remain untested.

Use `python3 -I scripts/engine-output.py --help` for the local fixture format. Start your own isolated games and use distinct greeting markers. This exercises greeting output only. Custom games can change login prompts, privacy wording, encodings and client negotiation. Earlier named public games were not re-tested.

## Two players in stock CircleMUD

One proxied player and one direct Telnet player exchanged synthetic tells and replies. Private messages arrived in-game and stayed off the watcher. Public speech arrived after 10.17 seconds at a ten-second delay. Panic purged unpublished room content, a new watcher received a clean blackout snapshot and room output resumed after unmask. All 29 applicable checks passed. Clip export was disabled (403). These are heuristic filters. Repeat with your own prompts and localizations before inviting players.

## Capacity and launch risk

On a local hub capped at 512 MiB and half a CPU, twelve paired synthetic publishers sent two batches per second each for 48 seconds. Five viewers watched four streams including a late join. Across 172 frames the minimum measured delay was 30.06 seconds against a 30-second floor. No early or cross-stream frames were observed. Peak hub memory was 11.2 MiB. Pairing hit the burst limiter and succeeded after backoff. Publisher 13 got HTTP 429 capacity.

This short test excludes CDN, TLS, OAuth providers and shared VPS contention. Ended histories still consume slots until eligible for eviction (normally an hour after ending with no viewers or pending data). Stagger demos and rehearse turnover before broad outreach. Do not promise twelve continuously available live slots.

For a separate source-level exercise run
`go test -v -count=1 -run '^TestConcurrentStreamsBoundedLoad$' ./internal/hub/ -mudcast.load`.
Sixteen streams and 64 viewers passed locally. This uses different limits and a one-second delay.

## Next session as planned on 28 December

Historical plan. For the current test, use the [acceptance checklist](ACCEPTANCE.md) and the effective delay shown for that stream.

Use Dark Pawns native streaming with two consenting players. Check the preview before confirming, verify the effective 90-second minimum, compare public speech with private tells and map masking, then panic before a harmless marker publishes. Check a fresh viewer during blackout and again after unmask. Confirm the marker never returns. Test clips separately with explicit permission. Record versions and results without transcripts or pairing codes.
