# Minimal Telnet input starter (server → client)

`telnet.go` is a single-file, stdlib-only Telnet byte-stream decoder you can copy
into a bridge, sidecar, or proxy. It has **no external module dependencies** (not
even `sdk/go` or `coder/websocket`), so its tests pass offline even with an empty
`GOMODCACHE` and `GOPROXY=off`.

It decodes the **MUD server → player** byte stream only. Always forward the
original raw TCP bytes to the local player's terminal untouched; feed a copy to
`Decoder.Feed` for capture. Never forward Telnet commands, player keystrokes, or
local command lines to the hub.

**The starter forwards nothing by itself and must stay that way.** `Result.Data`
is unclassified text; whatever you wire above it has to be **fail closed** —
forward a unit only when an explicit public allowlist matches its
styling-stripped plain copy (see `PlainText`/`FoldForMatch` below and the
[tested `tap` pipeline](../../references/bridge-quickstart.md)). Unclassified
lines, private tells, password prompts (styled or not, with or without ECHO
toggling), echoed passwords, and malformed escape sequences are dropped.

## What it handles

- **IAC framing across arbitrary TCP reads:** state survives chunks split between
  any two bytes (`IAC` alone at end of read, `SB ... IAC SE` split across reads).
- **`IAC IAC` unescaping:** becomes one literal `0xFF` data byte in `Result.Data`,
  never a Telnet command. Raw `0xFF` is then converted according to source
  encoding by `mudcast.NormalizeUTF8` inside `Producer.EmitOutput` (for UTF-8
  sources an isolated literal `0xFF` becomes `U+FFFD`).
- **RFC 857 ECHO capture pause:** `IAC WILL ECHO` (option byte `1` = `0x01`, not
  binary `0` or SGA `3`) pauses local capture and drops any partial line fragment
  already buffered; `IAC WONT ECHO` resumes local capture after the ECHO interval
  (and after any transitional `dropLine` remainder up to `\n`). `DO`/`DONT ECHO`
  do not change the pause state. Only capture pauses — never pause or delay the
  player's own terminal session. Add password-prompt regex heuristics above this
  layer as defense-in-depth; they are heuristic, not proof of secrecy.
- **MCCP refusal & fail-closed loss:**
  - `DO 85/86/87` gets `IAC DONT <opt>` and `WILL 85/86/87` gets `IAC WONT <opt>`
    in `Result.Reply` (loop-free: no reply to `WONT`/`DONT`). Non-MCCP options are
    left to your host client/proxy negotiation policy.
  - Write `Result.Reply` **only to the MUD TCP socket**. Never send `Reply` to the
    MCSP hub, never inject it into `o` frames, and (for an inline proxy) make sure
    your upstream/downstream forwarding doesn't deliver contradictory replies to
    both endpoints.
  - If the server still starts `IAC SB 85 ... IAC SE` or `IAC SB 86 ... IAC SE`
    (MCCP1/2 compression), or sends malformed `IAC` inside a subnegotiation,
    `Result.Lost` becomes **sticky**: capture emits no further data and stops
    scanning compressed bytes. Surface an alert and start a fresh session (or
    run with capture off); do not decompress heuristically or feed compressed
    bytes into line classifiers.
- **Subnegotiations & non-data commands:** `SB ... IAC SE` payloads (including GMCP
  and embedded `IAC IAC`) are swallowed from text without buffering payload bytes.
  Non-data commands (`NOP`, etc.) are dropped from text. `IAC GA` and `IAC EOR`
  flush the buffered partial line immediately as prompt bytes without adding `\n`.
- **Bounded lines & partial-prompt control:**
  - Lines are buffered whole (up to `DefaultMaxLineBytes` = 16 KiB) so heuristic
    classifiers classify a complete line. Overlong lines set `DroppedLine` and
    drop the entire line up to the next `\n` — partial overlong text is never
    emitted.
  - Call `FlushPrompt()` from a quiet-period timer (e.g. 150–250ms without input)
    to emit prompts that have neither `\n` nor `GA`/`EOR`. Never adds `\n` or SGR.
  - Call `DiscardLine()` on mask tightening, panic, stop, or disconnect to drop
    buffered partial text and suppress its unread remainder to `\n`. (If a prompt
    prefix was *already* flushed earlier via `FlushPrompt`/`GA`/`EOR`, text already
    sent to the hub is on the timeline; `DiscardLine` cannot recall it.)

## What it intentionally leaves to the bridge

1. **Privacy classification — fail closed, allowlist only.** `Data` contains all
   non-ECHO server text, including private tells/channels, password prompts on
   servers that never toggle ECHO, and echoed passwords. Nothing in `Data` is
   proven public. Forward a unit **only** when its classification copy matches an
   explicit, `^...$`-anchored public allowlist; drop everything else
   (`ClassUnknown` → never emitted). Never fall through to a public class. Declare
   `privacy_mode: "heuristic"` (or `"none"` only if you forward raw output with
   no filter at all) and `verified_mud: false` — never `structural`: an allowlist
   of line shapes over Telnet bytes is still a line heuristic, and the generic
   bridge example refuses `structural` in code. The reference
   `cmd/mudcast/telnet_filter.go` is a mature *denylist* that forwards lines it
   does not recognize (labelled `PUBLIC (unclassified)`); inspect it critically
   for patterns and `Lost()` handling, but do not copy its "forward unmatched"
   default into a starter with a three-line denylist. For full reference heuristic
   patterns see that file in the MUDcast checkout (do not copy game-specific
   aliases blindly).

   Two helpers build the classification copy so styling cannot hide a keyword:
   - `PlainText(utf8String) (text string, ok bool)` removes ANSI CSI (SGR and
     every other CSI), OSC/DCS/SOS/PM/APC strings, other ESC sequences, C0
     controls other than tab/newline, C1 controls (including 8-bit CSI once
     decoded to U+009B), and zero-width/bidi format characters, so
     `"te\x1b[0mlls you"`, `"te\u200blls you"` and a Latin-1 `0x9B` CSI all read as
     `"tells you"`. `ok` is **false** when the unit must be dropped without
     classification: it ends inside an escape sequence (unterminated CSI/OSC), or
     it carries an OSC/DCS/SOS/PM/APC payload (window title, OSC 52 clipboard,
     hyperlink) the classifier cannot see. SGR alone never makes a unit unsafe.
     Input must already be valid UTF-8 — pass `latin1`/`cp1252` bytes through
     `mudcast.NormalizeUTF8` (or equivalent) first.
   - `FoldForMatch(text) string` lowercases and collapses runs of whitespace
     (tabs, newlines, Unicode spaces) to single spaces, trimming the ends. Write
     private/secret/public patterns against this folded form.
   Neither output is ever emitted: emit the original source bytes, classify the
   copy. MSP/MXP and other proprietary escape forms are not interpreted; units
   carrying them normally fail the allowlist and are dropped.
2. **Encoding normalization once at `EmitOutput`:** `Data` is still in the source
   encoding and can end mid-rune when a UTF-8 source splits a rune.
   `Producer.EmitOutput` (and Glassharbor `Bridge.EmitOutput`) already normalizes
   its input bytes with `Term.SourceEncoding` via `mudcast.NormalizeUTF8`:
   - Pass raw source-encoding line/prompt bytes to `EmitOutput` with
     `Term.SourceEncoding` set to the source encoding, and call
     `mudcast.NormalizeUTF8` only on a **separate copy** for classification
     (reassemble UTF-8 runes across `FlushPrompt`/chunk boundaries first); or
   - pre-convert to UTF-8 before `EmitOutput` using `CompleteUTF8Prefix` + a held
     pending tail (never convert half a rune — each half becomes `U+FFFD` — and
     flush any held tail on session end) and set `Term.SourceEncoding: "utf-8"`.
   Never pre-convert to UTF-8 and pass that to `EmitOutput` while
   `Term.SourceEncoding` is `"latin1"`/`"cp1252"` — the second decode mangles
   non-ASCII (`"é"` becomes `"Ã©"`).
3. **CRLF normalization:** run a split-CRLF normalizer (such as Glassharbor's
   `NewlineStream`, which only inspects ASCII `\r`/`\n` and therefore also works
   on raw Latin-1/CP1252 source bytes) so a `\r` and `\n` split across TCP reads
   become one logical newline. Bare-CR progress redraws are not
   VT-emulated by profile `basic`; document any handling.
4. **Player→MUD direction & local commands:** keystrokes, local `##` command
   aliases, and status banners are on the *upstream* socket and must never enter
   `Feed`. Intercept local controls in your client/proxy's upstream handler (see
   `clientLineFilter` in `cmd/mudcast/proxy.go`) before forwarding upstream.

### Minimal per-stream pipeline (synthetic bridge side)

For a complete, tested end-to-end `tel` → `Bridge.EmitOutput` pipeline plus hub
lifecycle steps, read the [generic bridge quickstart](../../references/bridge-quickstart.md).
Its `tap` skeleton is the quickstart's embedded copy of
`assets/glassharbor-example/tap.go` (kept byte-identical by a test) and is fail
closed: `newTap(enc, nil)` forwards nothing; `newHeuristicClassifier()` returns a
public class only on an anchored allowlist match over the `PlainText` copy.

Five rules that are easy to get wrong when wiring this decoder to a producer:

- **Never forward an unclassified unit.** `r.Data` is raw text; a unit reaches
  `EmitOutput` only after an explicit public allowlist match on its
  `PlainText`/`FoldForMatch` copy, and `ok == false` from `PlainText` means drop.
  A substring denylist on raw bytes is bypassed by SGR interleaved inside a
  keyword (`"te\x1b[0mlls you"`).

- **`r.Data` can hold multiple complete lines plus a prompt tail.** `Decoder`
  buffers partial lines internally until `\n`, so `r.Data` is zero or more
  complete lines — plus non-`\n`-terminated prompt bytes **only if `IAC GA` or
  `IAC EOR` flushed a partial line**. Classify **each** `\n`-delimited line
  separately — never run one privacy regex/verdict over a multi-line `r.Data`
  blob — and emit any trailing non-`\n` segment as a prompt immediately (there is
  no `Result` prompt flag; the quickstart sets `prompt` from a non-`\n` tail).
  Otherwise the prompt sits un-emitted and merges with the next line.
- **Preserve emitted bytes.** Classify a stripped/lowercased copy; emit the
  original line bytes including `\n` (and trailing spaces). Never `TrimSpace` or
  append a reset/newline per frame.
- **`FlushPrompt()` output is raw source bytes too.** Feed it through the same
  rune-completion (UTF-8 only) + CRLF + classification path as `r.Data` (a
  quiet-timer flush can split a multi-byte rune), and emit the prompt without
  adding `\n`. Run the quiet timer on the **same goroutine/worker** that calls
  `Feed` — `Decoder` is not safe for concurrent use.
- **On mask/panic/stop, clear both decoder and caller buffers.** Call
  `DiscardLine()` *and* clear held `pendingUTF8`, newline-normalizer state, and
  any line accumulator. Note that when `DiscardLine()` drops a buffered partial
  line, `dropLine` also swallows input up to the next `\n` — the next fresh line
  after a newline boundary is clean, while a line completing the interrupted
  one is intentionally discarded.

For non-UTF-8 (`latin1`/`cp1252`) sources, skip `CompleteUTF8Prefix` (those are
single-byte encodings) and keep `unit` in raw source bytes for CRLF splitting and
`EmitOutput`, passing `mudcast.NormalizeUTF8(unit, sourceEncoding)` to the
classifier — or pre-convert to UTF-8 before `EmitOutput` with
`Term.SourceEncoding: "utf-8"`. See item 2 above.

## Verify offline (works on a cold module cache)

Run from the **MUDcast checkout root** (the block `cd`s into this directory).
`TMPDIR` must **not** be this directory — Go ignores a `go.mod` located in
`os.TempDir()` itself — so point `TMPDIR` at a scratch subdir outside any module
root:

```bash
ROOT="$PWD"
cd "$ROOT/skills/mudcast-integration/assets/telnet-starter"
SCRATCH="$(mktemp -d)"
mkdir -p "$SCRATCH/gocache" "$SCRATCH/tmp" "$SCRATCH/gomodcache"
GOPROXY=off GOMODCACHE="$SCRATCH/gomodcache" GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp" gofmt -l .
# gofmt -l . must print nothing (run gofmt -w *.go to fix formatting).
GOPROXY=off GOMODCACHE="$SCRATCH/gomodcache" GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp" go vet ./...
GOPROXY=off GOMODCACHE="$SCRATCH/gomodcache" GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp" go test -race -count=1 ./...
cd "$ROOT" && rm -rf "$SCRATCH"
```
