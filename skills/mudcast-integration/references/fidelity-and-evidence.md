# Gameplay presentation fidelity and compatibility evidence

Read this before claiming faithful styles, delay enforcement, native/structural privacy, or compatibility. MCSP v0.2 section 6.6 is a **v1 acceptance requirement**, not a certification that every current component passes it. Keep producer wire fidelity separate from what a particular renderer currently displays.

Contents: producer/transport rules · viewer and `.mcast` behavior · fidelity test matrix · compatibility kit workflow · claim boundaries · evidence hygiene.

## Producer and transport fidelity (spec 6.6)

A spectator should recognize the game from its transcript alone. Reference for comparison is the permitted output a player sees in a **named client** at the **same terminal width, palette, and game settings**.

### Producer

- Preserve permitted visual output: combat colors, prompt segments, visible effects, item alignment/columns, spacing between rounds, leading/trailing spaces, tabs used for layout, blank lines, and prompts without trailing newline.
- Never "clean up" ANSI by converting colors to a generic palette, stripping SGR to make text pretty, trimming spaces (`TrimSpace` destroys prompts/alignment), collapsing blank lines, or resetting style between frames.
- Filter **before** capture/formatting merge: never forward raw socket/session output merely to fill fidelity gaps. If a category is intentionally omitted (e.g. cursor-positioned minimap, MXP popups, unsupported `terminal` VT features), document it explicitly in metadata/docs and test `limitations`. Never include player keystrokes, secret prompts, ECHO-off intervals, private tells, party chat without opt-in, or formatting state from suppressed content. A fail-closed public allowlist over a Telnet tap (the quickstart `tap`) also drops blank lines, OSC-hyperlink/title units, and any unfamiliar line format — record those as intentional omissions in `limitations` and extend the allowlist with anchored shapes you have rehearsed; never loosen it with a catch-all or a fall-through to a public class to recover fidelity.
- Choose `basic` profile for scrolling UTF-8 + ANSI SGR. `basic` does not specify full cursor addressing or screen regions. Do not advertise `terminal` unless your implementation genuinely produces its state snapshots and the hub's `welcome.accepted_profiles` agrees. Even though `sdk/go` defines `ProfileTerminal` and reference hub recognizes it in `knownProfiles`, that is not proof a viewer/producer pipeline implements full VT fidelity.
- Convert character encoding once at producer boundary before UTF-8 JSON serialization. `Producer.EmitOutput` already calls `NormalizeUTF8(raw, Term.SourceEncoding)` on the `[]byte` you pass, so pass raw source-encoded bytes with `Term.SourceEncoding` set to `"latin1"`/`"cp1252"`/`"utf-8"` (classify on a separate `NormalizeUTF8` copy), or pass pre-converted UTF-8 only when `Term.SourceEncoding` is `"utf-8"`. Pre-converting to UTF-8 while leaving `SourceEncoding` `"latin1"`/`"cp1252"` double-decodes (`"é"` → `"Ã©"`). Raw non-UTF-8 bytes never reach JSON: `Producer.EmitOutput` normalizes them to a UTF-8 string before `json.Marshal`.

### Frame boundaries, newlines, and cadence

- Ordered UTF-8 and SGR only. Do not add `\n` or `\x1b[0m` when packaging a chunk into an `o` frame. SGR remains active across frames and lines until a later SGR changes it.
- Treat CRLF and LF as one logical newline each, **including CR and LF split across TCP reads or frame inputs**. Holding a trailing `\r` until the next read and then emitting one `\n` avoids emitting an extra break. Reference hub scrollback joins complete lines on `\n` and strips a trailing `\r`; `@mudcast/core` `ansiToHtml` converts `\r\n` to `\n` and drops remaining bare `\r`. Bare CR overwrite/progress animations are not VT-emulated by `basic`; either transform deterministically or document as an intentional omission. Never emit split CRLF as two independent line breaks.
- **Reassemble incomplete UTF-8 before calling `EmitOutput`:** `EmitOutput` calls `NormalizeUTF8` on each byte slice. If a multi-byte rune is split into two invalid byte slices across two calls, each half becomes U+FFFD. Complete UTF-8 runes in the Telnet/byte decoder first (or use `CompleteUTF8Prefix` in `assets/telnet-starter/telnet.go`, which returns the complete prefix and holds back an incomplete trailing rune); only frame and normalize at rune boundaries. Splitting `"Caf"` then `"é square\n"` at a rune boundary is valid (golden `non-ascii-split-reads` scenario); splitting `0xC3` from `0xA9` is not.
- Do not split in the middle of an ANSI SGR escape sequence (`ESC [` ... final byte). If a viewer rejoins incomplete lines, its buffer caps may still drop or sanitize differently. Choose chunk boundaries between complete text/escape units.
- Respect negotiated payload size: SDK checks marshaled JSON `data` length against `min(32768, welcome.MaxFrameBytes)` (panic exempt). JSON escaping of quotes, backslashes, and control bytes expands size; use conservative chunks (e.g. ~16 KiB UTF-8 payload or measure `json.Marshal` length) and never truncate mid-rune or mid-escape. Truncating a string and appending a reset+newline to make it fit changes gameplay presentation—avoid that pattern in faithful integrations.
- Relative timing (`dt_ms`): hub enforces `0 <= dt_ms <= 86400000`. Preserve cadence after the publication delay subject to scheduling/network jitter.
  - `sdk/go` `EmitOutput`/`EmitGMCP` compute `dt_ms` internally from the time **Emit is called**, not when a game event originally occurred. If you buffer events and flush them in a burst, SDK frames get `dt_ms ≈ 0` and collapse combat cadence.
  - For queued bridges, feed permitted events to the producer with their original relative pacing after classification, or write protocol frames yourself (WS `IngestEnvelope` or batch `Frame`) using monotonic elapsed `dt_ms` between retained events. Carry elapsed time across suppressed private frames so public-event spacing remains honest, and never leak private event content in timing metadata. Test cadence separately rather than assuming the SDK reconstructs original timestamps.
  - SDK `Producer` assigns strictly increasing `seq` under a write lock and `dt_ms = max(0, now-lastEmit)` automatically.

## Viewer behavior: current repo facts vs target requirements

Spec 6.6 viewer requirement: preserve game colors/emphasis by default; cover fixtures for 16-color, indexed 256-color, truecolor SGR, bold, italic, underline, reverse, and resets (mid-line and across frames); keep text selectable; allow palette/contrast/wrapping/speech overrides **without rewriting the source transcript**; never execute unsafe control sequences.

Verified against this checkout's `packages/core/index.js`:

- `sanitizeTerminalText` keeps only 7-bit CSI sequences ending in `m` (`ESC[` + `[0-9;:]*` + `m`) plus `\t`, `\n`, `\r`, and strips OSC/DCS/SOS/PM/APC, non-SGR CSI, other ESC sequences, and other C0/C1 controls. It does not preserve 8-bit C1 CSI `\x9b...m` (regex `CSI_SEQ_RE` only restores `sevenBitBody`, which is set for 7-bit form)—if source MUD emits 8-bit CSI SGR, translate it to 7-bit `ESC[` SGR at producer boundary or document/test it.
- `ansiToHtml` HTML-escapes first, renders `<span style="...">`, and supports:
  - foreground `30–37`, `39` default, `90–97`; background `40–47`, `49` default, `100–107`;
  - `bold` (`1`), `dim` (`2`), `italic` (`3`), `underline` (`4`) and resets `22` (clears bold+dim), `23`, `24`, full `0` (or empty `ESC[m`);
  - 256-color and truecolor foreground/background (`38`/`48` with `5;N` / `2;r;g;b`, including colon subparameter forms `38:5:N`, `38:2::r:g:b`, `38:2:r:g:b`).
- **Current gap:** `ansiToHtml` has no `reverse`/`inverse` state. SGR `7` and `27` are ignored, and blink (`5`) is not rendered. Verified result: `ansiToHtml("\x1b[7mrev\x1b[0m ok")` returns plain `rev ok` with no style span. **Do not strip reverse on the producer to hide this viewer gap**—preserve `7` on the MCSP wire, test wire preservation, and record viewer reverse rendering as an unresolved mismatch until a viewer implements `reverse` + `27` reset (and `0` clearing it). Custom viewers should implement a real SGR state machine (including `reverse` swapping fg/bg with defaults handled and `27` restoring) rather than regex-only sequential guesses.
- `<mudcast-player>` mitigates some cross-frame cases around `ansiToHtml` by tracking active SGR (`carrySgr`, capped at 64 sequences of max 64 chars) and prepending carried SGR to chunks, and by rejoining lines with incomplete escape sequences up to 8192 chars. This is bounded heuristic state reconstruction, not a full VT engine; keep producer SGR sequences clean, complete, and reasonably reset.
- Rendering safely in custom viewers: set plain text via `textContent`, or if rendering styled HTML use the safe sanitizer/renderer after HTML escaping; never assign unsanitized stream strings to `innerHTML`. Strip dangerous sequences at consumer boundary too—never rely solely on a bridge being well-behaved.

### `.mcast` and clip surfaces

- `.mcast` is UTF-8 NDJSON, format version `3`: first line `McastHeader` (`"format":"mcast"`, `"protocol":"mcsp/0.2"`), then one array per line `[dt_ms, code, data]` or `[dt_ms, code, data, pane]` when pane is not default `"main"`. Replay order is **line order**; ingest `seq` is not required in tuples. Golden pair: `docs/spec/fixtures/batch.json` and `replay.ndjson`.
- Reference hub `ExportClip` reads from the published ring (`<= t_pub`, public window), requires `Retention.AllowClips` (else `clips_disabled` 403), applies `allow_vod` retention window limits, and runs `maskClipFrames` using current published mask. Mask-dropped frames' `dt_ms` values are added (`carry`) to the next retained frame so cadence across a suppressed interval stays relative to original timeline. Do not edit frame payloads or mutate shared ring slices.
- Clip card SVG/PNG previews are **not** style evidence: `parseMcastPreview` calls `stripANSIAndControl` and keeps only a few plain lines for card art. Similarly, `stripAnsi` / `MUDcastClient.lines` consumers using plain text are for speech/plain fallback, not visual color comparison. Test `.mcast` style via `parseMcast` + `McastReplayer` and a styled terminal renderer.

## Fidelity test matrix (synthetic, local)

Spec 6.6 evidence compares paired client and viewer transcripts for **two distinct engine families** and requires an independent implementation to pass the same portable fixtures. In a privacy-bounded development task, model two distinct synthetic game-server emitters locally (different output/state-machine families, loopback only) and record that they are synthetic models, not external MUDs. If testing a real local game engine, it must be user-authorized, local/self-hosted, and populated with synthetic characters only.

Record for every run:
- checkout revision (or `"unavailable: no .git"` plus source file hashes), date UTC, producer/bridge version, SDK version, hub binary/source hash;
- named reference client + version, terminal `cols`/`rows`, palette/background defaults, encoding (`utf-8`/`latin1`/`cp1252`), game ANSI/prompt/combat display settings, intentional omissions and unsupported sequences;
- effective delay observed from `welcome`/ack and MUD/hub floor, test timestamps and jitter tolerance, viewer transport (live WS / late-join init / clip replay).

Fixture coverage to build and compare:

1. **SGR palettes & attributes:** 16 base + 8 bright foreground and background (`30–37`, `90–97`, `40–47`, `100–107`), `39`/`49` default fg/bg; 256 cube and grayscale (`38;5;16`, `38;5;196`, `38;5;244`, backgrounds, colon form `38:5:N`); truecolor `38;2;r;g;b`, `48;2;r;g;b` and colon forms; bold, dim, italic, underline, reverse (`1,2,3,4,7`), resets `0`, `m`, `22`, `23`, `24`, `27`, `39`, `49`; style changes mid-line, style active across multiple frames and multiple lines, repeated SGR, reset mid-span. (Mark reverse span comparisons against bundled `ansiToHtml` as known failing/mismatch unless fixed—never silently skip without recording.)
2. **Layout & text:** leading/trailing spaces, multiple spaces between items, tab characters, blank lines (`\n\n`), CRLF and LF, CR split at end of one chunk and LF at start of next, prompt without newline at end of burst then continuation later, non-ASCII Latin accents and multi-byte symbols, Latin-1 and CP1252 byte sources (`0x93` smart quote in CP1252), and item alignment. Test raw TCP reads splitting multi-byte runes and SGR sequences (reassemble before framing).
3. **Timing:** scripted pauses (e.g. 20ms, 150ms, 400ms between visible lines) surviving queueing and publication delay with monotonic seq and reasonable relative `dt_ms`/arrival deltas; delay increase mid-stream (no early publication of ring) and explicit `delay_sec:0` under non-zero floor (`scenarios.json` `delay-change` semantics). Compare relative cadence, not producer wall-clock send time vs viewer receive time (publication delay shifts both).
4. **Three consumer surfaces over matching published ranges:**
   - live viewer WebSocket (`/v1/watch/{id}`; handle initial `init.last_seq` and skip already-seen seqs; send JSON ping every 20s so 60s idle timeout does not disconnect);
   - late-join viewer `init` (replaces all state; `scrollback` entries and `gmcp_latest` reflect published state at snapshot; do not combine pre-init partial state with post-init frames twice);
   - `.mcast` clip export + `McastReplayer` replay (when `allow_clips:true`), matching published sequence/time range. Note retention/window trimming and current mask filtering.
5. **Privacy transitions and style hygiene:** inject synthetic private sentinel lines (never real secrets) and track ANSI colors active when they are dropped; tighten `map` with agent traces and `Room.Info` queued before and after transition (verify `a` absent in live, `init`, and `.mcast`, `Room.Info` absent, and hidden-room names absent from any text you intentionally emit after mask); tighten `blackout` with an unfinished colored line and verify nothing new appears on live/late-join/clip; `panic` with a unique unpublished styled marker, verify hub purge ack and marker absent from post-panic published/live/late-join surfaces, and verify local post-unmask line starts with clean expected style (no SGR bleed from the purged line). Keep `p` and hub immediate `seq:0` blackout status handling straight—never move viewer cursor backward on `seq:0`.

Compare four dimensions **separately** and fail on unexplained differences:

- **Text:** Unicode code points (plus width if checking columns), exact spaces/tabs, no private sentinels. Use a consistent safe ANSI stripper for the plain-text view.
- **Hard line breaks:** positions/count of logical newlines, blank lines, prompt-without-newline boundary. Do not compare a single `\n`-joined blob where frame-boundary concatenation differences are hidden unless you also test frame boundaries explicitly.
- **Style spans:** half-open character-offset intervals with explicit attributes `{bold, dim, italic, underline, reverse, fg, bg}` (normalize unset defaults and merge adjacent identical spans before comparing). Compare semantic SGR colors or resolved RGB under the same declared palette; if using hex strings from `ansiToHtml` CSS variables, resolve computed CSS or parse the variables rather than string-matching `var(...)` blindly. Record known `reverse` limitation explicitly instead of coercing spans to pass.
- **Cadence:** per-interval `dt_ms` (or viewer publication deltas) and ordering of frames, with stated tolerance for timer/network jitter. Missing intervals or huge spikes after burst queueing are cadence failures.

## Compatibility kit (`tests/compatibility/`)

The kit is Python 3.8+ standard library only and schema `mudcast-compat/1`. Its CLI and files are local; `greeting` can launch local built binaries and its loopback-only `scripts/engine-output.py` harness. For wiring a Telnet byte tap to an SDK producer before recording anything, read [bridge-quickstart.md](bridge-quickstart.md).

### Commands that need no `.git` or game binaries

From checkout root:

```bash
python3 -I tests/compatibility/test_compat.py
python3 -I tests/compatibility/compat.py validate \
  tests/compatibility/samples/synthetic-a.result.json \
  tests/compatibility/samples/synthetic-b.result.json
```

`test_compat.py` docstring states it runs without network or binaries. `samples/` outputs are synthetic greeting runs and say nothing about any MUD server.

### Greeting harness limits

`compat.py greeting --sample` uses two built-in loopback TCP greeters (`SyntheticGreeter`, fixed greeting, sends nothing to server, never logs in) and local proxy and hub binaries. `README.md` suggests building them with `GOCACHE` under `.first-check` and `GOPROXY=off` and passing `--mudcast .first-check/mudcast --hub-bin .first-check/mudcast-server`. Pass both flags explicitly: when omitted, `scripts/engine-output.py` defaults them to `dist/web/downloads/release/mudcast-linux-x64` and `dist/bin/mudcast-server`, which are absent on a fresh source checkout. `compat.py greeting` checks the effective binaries before creating `--out` or running the harness and exits `2` with `error: greeting needs an executable ... binary at ...` when one is missing or not executable (running `scripts/engine-output.py` directly still fails with `harness_error` `FileNotFoundError` and exit `1`). `--delay` must be `>= 3` (default `5`; `compat.py` rejects lower values before creating `--out`); a loopback run takes ~20s and reaches `31 passed, 0 failed` on built local binaries. Unlike `new`/`redact` (mode `"x"`), `greeting` writes `<name>.result.json` and `harness-output.json` into `--out` with mode `"w"`, but it now **refuses by default** to overwrite: if `--out` already holds `harness-output.json` or any `*.result.json` it exits `2` before the harness with `error: greeting would overwrite existing file(s) in ...` — use a fresh `--out` per run, or pass `--overwrite` to replace earlier outputs.

- It requires Linux for `scripts/engine-output.py` and a `.git` checkout for `git_revision()` (uses `git --no-optional-locks` read-only commands). In a plain source copy without `.git`, `greeting` checks `git_revision()` first and exits `2` immediately (before creating `--out` or running the harness) with `error: greeting record writing needs a git checkout for the repository root ...`—do not initialize a git repository or fabricate a commit hash just to satisfy the harness. Run `test_compat.py` and sample/template validation instead, and report greeting harness record generation as not run.
- `greeting --engines <glob>` takes descriptors `{"name","port","banner","encoding":"utf8"|"latin1"}` for **already-running** servers (harness checks ports listen; it does not start game servers). `name` is sanitized to `[A-Za-z0-9_-]{1,32}` and must be unique case-insensitively; `port` is `1..65535`; `banner` must appear in the greeting with `norm(banner).strip()` at least 8 chars (avoid outer spaces — matching uses `norm(banner)` unstripped). The harness hardcodes `HOST = "127.0.0.1"` for all sockets (a `host` descriptor key is ignored). Every `.json` file matching `<glob>` is loaded, and any non-descriptor `.json` aborts with `invalid engine descriptor` — keep descriptors in a dedicated directory, never in the `--out`/output directory. Non-`--sample` runs record `subject.synthetic: false` and `subject.version: "unspecified"`: for your own synthetic test servers set `subject.synthetic: true` and an honest `subject.version` in each record. Under this workflow, only create descriptors for synthetic loopback servers you started for the task—never scan, discover, or connect to real/public MUDs (no census). (`scripts/engine-output.py` itself can run without `.git` and writes `harness-output.json` only; `compat.py` requires `.git` because it writes `revision.commit` records. Verified loopback without `.git` by running `engine-output.py` directly: `31 passed, 0 failed` and both resulting records passed `validate` using a placeholder fixture commit in a temporary scratch directory, deleted afterwards and never cited as run evidence.)
- A greeting run proves at most greeting/delay/passthrough/clean-stop checks. It never proves gameplay, native integration, privacy safety, or structural filtering.

### Manual records, checks, and validation mechanics

Workflow from kit README — run from the checkout root with all files (synthetic
only) in a task-scoped local scratch directory:

```bash
ROOT="$PWD"
SCRATCH="$ROOT/.compat-manual-scratch"
mkdir -p "$SCRATCH/out"
printf 'room says hello\npassword=placeholder-synthetic\n' > "$SCRATCH/raw.log"
python3 -I tests/compatibility/compat.py new "$SCRATCH/out/game.result.json"   # uses mode "x": never overwrites
python3 -I tests/compatibility/compat.py redact "$SCRATCH/raw.log" "$SCRATCH/out/session.txt"
python3 -I tests/compatibility/compat.py hash "$SCRATCH/out/session.txt"
python3 -I tests/compatibility/compat.py validate "$SCRATCH/out/game.result.json"
rm -rf "$SCRATCH"
```

`redact` also opens output with `"x"` (choose a fresh path). Keep raw unredacted logs **outside** the record directory and delete them after review so they are never packaged.

`CHECKS` in `compat.py` defines exact keys—records must contain exactly those groups/check IDs plus exact template top-level keys:

- `greeting`: `greeting_after_delay`, `late_joiner_not_ahead`, `passthrough`, `clean_stop`.
- `gameplay`: `commands_and_output`, `secret_not_published`, `delay_enforced`, `mask_blackout`, `panic_purge`, `client_unaffected`, `clean_stop`. (Use spec semantics for what each mask suppresses; check descriptions are terse.)
- `native`: `no_proxy_required`, `playing_state_gate`, `policy_delay`, `native_panic`, `no_telnet_credentials`.

Validation rules to satisfy without fudging:

- Every check `status` is `pass`, `fail`, `not_run`, or `not_applicable`. **Both `pass` and `fail` require non-empty `evidence` IDs.** Unobserved checks stay `not_run` (not `pass`, not guessed). `not_applicable` requires a `note` and on a `gameplay` check still prevents `compatible`.
- `native` checks can only have `status: "pass"` when `subject.integration == "native"`.
- `subject.integration` must be one of `proxy`, `client-package`, `gateway`, `native`. Use the closest honest category and describe custom bridge/TUI details in `limitations` (there is no generic `bridge` enum value; do not use `native` for a proxy/TUI just to pass native checks).
- Evidence items live in top-level `"evidence"` with unique `id`, `kind` in `harness-output | log-excerpt | screenshot | attestation | note`, `path`, `sha256`, and description. `path` must be relative and resolve **inside the record's directory** (symlinks resolved via `realpath`); file must exist, SHA-256 must match `sha256`, and text files must decode as UTF-8 (binary files allowed only for `screenshot` kind). Check references must point to existing evidence IDs.
- Once any check ran (`pass` or `fail`), record requires valid non-future UTC `run_date` (`YYYY-MM-DD`), `subject.name` and `subject.version`, `revision.commit` matching `[0-9a-f]{7,40}`, boolean `revision.dirty`, and non-negative integer `capabilities.delay_sec`. In a snapshot without `.git`, do not invent a commit SHA for a run you didn't record as a fixture; either record test output outside a formal compat record or clearly label fixture hashes separately. If creating a synthetic test fixture record to validate schema mechanics, label in `limitations` that revision is a placeholder/fixture value and never cite it as real-run evidence. Prefer validating unmodified template (no checks run -> commit not required) and supplied samples over fabricating run metadata.
- Capabilities `delay_sec` is the delay used in that run, **not** proof delay was enforced. Enforcement evidence comes from passing measured `delay_enforced` checks over consumer surfaces including late join/clip.

### Claims and independent capability axes

`supported_level(rec)` computes the highest claim supported by checks; `validate` rejects `rec["claim"]` above it (a lower conservative claim is allowed). `claim` must be one of:

| `claim` | Exact requirement in kit |
|---|---|
| `untested` | Nothing ran (no `pass`/`fail` check statuses). |
| `tested` | At least one check ran (`pass` or `fail`). It may include failures and says **nothing** about support. Synthetic runs cap here. |
| `compatible` | Every `gameplay` check passed, no check anywhere failed, `subject.synthetic == false`, and `privacy.redaction_reviewed == true`. |
| `native` | `compatible` plus `subject.integration == "native"` and every `native` check passed. |

Consequence for safe third-party integration work: a synthetic-only loopback run can never support `compatible` or `native` under this kit (even with every check passing). Report `claim: "tested"` and state plainly that synthetic fixtures do not establish real-game compatibility or non-synthetic `compatible`/`native` claims.

Keep these fields separate from `claim` and each other:

- `capabilities.identity.status`: `unverified` or `hub-verified`. `hub-verified` requires at least one referenced evidence item of `kind: "attestation"`. Producer self-assertion is never enough. `unverified` does not imply bad privacy.
- `capabilities.privacy_filter.mode`: `none`, `heuristic`, or `structural`. `structural` requires referenced evidence and is rejected by validator for `integration` `proxy` or `client-package`. `native` claim/label does not automatically imply `structural` or `hub-verified`.
- `capabilities.delay_sec`: integer delay used.

### Agent rules for the kit and evidence honesty

Follow `tests/compatibility/README.md` "For agents" verbatim in substance:

1. Only servers the task names, on loopback. Under this task's stricter boundary, use only synthetic loopback fixtures and never public streams or production data.
2. Mark `pass` only if you personally observed that check in this run; otherwise `not_run`. List everything not tested in `limitations`.
3. **Never set `privacy.redaction_reviewed` to `true` for a person.** Leave it `false` and report that human review is still needed. The validator only *requires* `true` at `compatible`/`native`—verified against `compat.py`: it still accepts `redaction_reviewed: true` on `untested`/`tested` records. Leaving it `false` on synthetic/agent runs is therefore your discipline, not a validator check.
4. Finish record work with `compat.py validate` and quote its exact output. Exit codes: `0` ok, `1` invalid record or failed check in record, `2` usage/setup error. A record can also validate with `claim:"tested"` while containing failed checks—always read `pass`/`fail` counts and `limitations`, not exit code alone.
5. The validator checks internal consistency, file hashes, and known leak regexes; it does **not** verify that evidence is truthful. A human still has to inspect whether a log/screenshot actually proves the assertion.

## General claim discipline (producer and hub observations)

Avoid conflating local API return values with end-to-end facts:

| Observation | What it actually proves | What it does **not** prove |
|---|---|---|
| `Preview()` returned | Disclosure text was formatted locally | User consented, anything paired, hub reachable |
| `RequestDeviceCode` HTTP 200 | Hub created a pending pairing request | User approved, token issued, identity verified |
| `PollDeviceToken` Go `err == nil` | HTTP body decoded (or HTTP 200) | Approval—must also check `tok.Error == ""` and non-empty `AccessToken` |
| `EmitOutput` returned `nil` | SDK wrote that frame to WS connection (and assigned seq) | Hub accepted (no per-output ack), frame crossed `t_pub`, private filter classified correctly, style rendered faithfully |
| `welcome` received | Hub accepted hello for that session and reported limits/floor | Viewer saw output, directory listed stream, structural privacy, verified MUD identity |
| `EmitDelay` returned `nil` | Status frame written with requested `delay_sec` | Effective delay changed to that exact value—wait for hub status ack/batch ack and inspect effective floor |
| `EmitMask` returned `nil` | Status frame written | Viewers have already applied mask (normal mask `s` transitions are on publication timeline) |
| `EmitPanic` returned `nil` | Hub sent matching `ack` code `"p"` for this seq after applying purge/blackout | Content already published/delivered was recalled; future panic unneeded after explicit unmask |
| `Close(ctx, "stopped")` returned `nil` | Client wrote `x` (if not already closed) and closed WS cleanly | Hub persisted end before close (`x` ack not awaited); unpublished delay ring purged; Bearer token revoked |
| `RevokeDeviceToken` returned `nil` | Hub returned 2xx to revoke request | Prior already-published downloads recalled; explicit panic batch ack observed |
| Local `meta.capabilities.verified_mud: true` | Only a self-written boolean | Domain ownership—hub overwrites and derives from verified attestation |

Never cite `docs/COMPATIBILITY.md` or `docs/VALIDATION-2026-12-28.md` rows as current evidence for your new bridge or game. Repository README explicitly labels historical compatibility rows undated and not re-verified for this release candidate. The dated 2026-12-28 validation covered specific binary hashes and local proxy/greeting/two-player CircleMUD runs, not native integrations or public game servers, and does not cover your bridge's style or state machine. Pin revision, binary hashes, date, and exact tested scope in any report you write.

## Privacy and redaction for evidence

`compat.py redact` masks common patterns: private keys, session cookies, `Bearer ...` tokens, `password|token|secret|api_key=...` assignments, `connect name password` lines, `ABC-234`-shaped device codes, emails, `/home/...`/`/Users/...`/Windows user paths, and non-loopback IPv4 addresses (it replaces with `[REDACTED:<kind>]`). Its regexes are **best-effort** and will miss:

- character/player names in ordinary prose, private chat or tells not labeled by keyword, room descriptions containing personal data;
- hostnames/domain names and **IPv6 addresses** (except 127.x IPv4 exemption pattern);
- secrets inside screenshots, non-UTF8 text, URLs with unusual formatting, base64 blobs, or split tokens;
- local home paths not matching the listed prefixes and git metadata containing user names/emails.

Before attaching or sharing any evidence:

- Use only synthetic game lines and fixed synthetic sentinel strings (e.g. `SYNTHETIC-PRIVATE-SENTINEL-...`). Never record live player sessions or real token values.
- Do not print `access_token` or `device_code` into bridge debug logs in the first place (redaction after logging is recovery, not prevention). Test logs for absence of tokens/device codes and synthetic private sentinels as part of automated tests.
- Read every text evidence file yourself after `redact`; treat screenshots as uninspectable by regex and avoid them or review pixels manually as a person. Never put raw logs, hub data directories (`data/` with pairing grants/sessions/clips), cookies, `.env` files, or signing keys in the record directory or archive.
- Leave `privacy.redaction_reviewed: false` for agent-created records and explicitly request human review before sharing. Validate and quote the command and exit status.
