# MUDcast Roadmap & Milestone Status

Protocol `MCSP v1` freeze is intentionally held until **Milestone 0.4** (live validation on a second, unrelated MUD) and **Milestone 1.0** (conformance suite).

| Milestone | Status | Summary |
|---|---|---|
| **0.1 — First Light** | ✅ Complete | `MCSP v0.2` draft spec, `sdk/go`, `cmd/mudcast-server` (single `t_pub` timeline, panic purge, `.mcast` clips, batch idempotency), `@mudcast/core`, `<mudcast-player>` (Dark & Haunted Paperback), and `cmd/mudcast-demo` (Pippin AI stream). |
| **0.1.5 — First-Class Accessibility** | ✅ Complete | Controlled live-region speech modes (`Off` / `Highlights` / `All`), Pause & Catch-Up (`Alt+P`/`Alt+C`), spoken vitals/room/AI on demand (`Alt+V`/`Alt+R`/`Alt+A`), WCAG AAA High Contrast theme (`prefers-contrast: more`), font scaling (`12–28px`), line spacing, `prefers-reduced-motion`, skip links, and `docs/ACCESSIBILITY.md`. |
| **0.2 — Human Broadcasting** | ✅ Complete | RFC 8628 server-to-hub device pairing (`POST /v1/device/code`, `/pair`, `POST /v1/device/token`), Bearer ingest auth, `authBound` anti-hijacking, Producer 15s heartbeat + `Done()`, and reference Dark Pawns (`GMCP MUDcast 1` + Mudlet `dp live`/`dp mask`/`dp blackout`/`dp panic`/`dp clip`/`dp stop` + Haunted Paperback `darkpawns.org/live` + `/.well-known/mudcast.json`). |
| **0.3 — Replay & Delay Consistency** | ✅ Core Complete | Single `t_pub` publication timeline enforced across WS fanout, `InitSnapshot`, `GET /v1/streams`, and `.mcast` clip export; `McastReplayer` enforces `map`/`blackout` masks and preserves `play_url`. Remaining polish: live DVR scrubber UI for in-progress streams. |
| **0.4 — Independence** | 🟡 Ready for 2nd MUD Test | `cmd/mudcast` (`mudcast proxy host:port` with `##live`/`##mask`/`##blackout`/`##panic`/`##clip`/`##stop`, RFC 857 `IAC WILL ECHO` pause, GMCP extraction, heuristic tell filter) and screen-reader-friendly `integrations/tintin/mudcast.tin` built & tested. **Next:** validate live against a second, unrelated MUD + ship universal pure-Lua `mudcast.mpackage` (`postHTTP()`). |
| **0.5 — Discovery (`mudcast.org`)** | 🟡 Packages Built, Wiring Next | `internal/attest` (Ed25519 `/.well-known/mudcast.json`), `internal/directory` (atomic MUD/clip store + MSSP Option 70 crawler), and `internal/auth` (Google/Discord/GitHub OAuth2+PKCE + HMAC-SHA256 cookies) are built and race-tested. **Next:** wire them into `cmd/mudcast-server`, `/pair` OAuth login, `/v1/muds` + `/v1/clips` endpoints, and the `mudcast.org` directory UI (*Live Now*, *Clips*, *Supports MUDcast*, *Watch → Play*). |
| **1.0 — Interoperability** | ⬜ Planned | Freeze `MCSP v1`, publish conformance test suite, ship `mudcast gateway` (zero-C TLS+WS+streaming sidecar for legacy C MUDs), `evennia-mudcast`, Discord/OG clip preview cards, and signed hub federation. |

## Immediate Next Tasks (for the Next Session)

1. **Wire Milestone 0.5 into `cmd/mudcast-server` & `web/`:**
   - Mount `internal/auth` (`/auth/{provider}/login`, `/auth/{provider}/callback`, `/auth/logout`, `/auth/me`) and connect `/pair` so logged-in users approve with their verified OAuth handle (keeping dev-mode handle fallback when no OAuth providers are configured).
   - Mount `internal/directory` (`GET /v1/muds`, `POST /v1/muds/verify` using `internal/attest.FetchWellKnown`, `GET /v1/clips`, background MSSP crawler).
   - Wire `internal/attest.VerifyAttestation` into `/v1/ingest` so servers presenting a valid Ed25519 attestation earn real `verified_mud: true` without `-dev-allow-verified`.
   - Upgrade `web/index.html` into the full `mudcast.org` hub UI (*Live Now*, *Clips*, *Supports MUDcast* tabs + Human/AI filter + Watch → Play cards).
2. **Validate Milestone 0.4 on a second, unrelated MUD:** Run `mudcast proxy` against a public ROM/Circle/Evennia MUD and fix any real-world Telnet/GMCP quirks.
3. **Deploy `mudcast.org` v0.5** and open the Dark Pawns PR (`~/wt/neon-mudcast-m02`, branch `feat/mudcast-m02`).
