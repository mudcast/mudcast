# Generic bridge quickstart (Telnet tap → MCSP v0.2)

Build a local bridge that tees a player's MUD Telnet session to a MUDcast hub
through the Go SDK (`github.com/mudcast/mudcast/sdk/go`). Everything below is
generic: pick the hub URL, game slug, and privacy rules for your deployment.
No game or engine compatibility is claimed or implied by this document.

Read first: [../SKILL.md](../SKILL.md) invariants and
[fidelity-and-evidence.md](fidelity-and-evidence.md) before claiming fidelity or
compatibility. Paths below starting with `assets/` are relative to
`skills/mudcast-integration/`.

## 1. Honest labels for a Telnet bridge

Set these on `hello` (`StreamMeta.Capabilities`) and in compat records:

| Field | Telnet bridge value | Why |
|---|---|---|
| `privacy_mode` / `privacy_filter.mode` | `"heuristic"` (or `"none"` if unfiltered) | Line/ECHO/regex filtering cannot prove a line is public. Never claim `structural` over Telnet — the generic example refuses it in code, and an anchored public allowlist is still a heuristic. |
| `verified_mud` / `identity.status` | `false` / `"unverified"` | Only hub-side Ed25519 attestation + well-known verification sets hub-verified identity. |
| `delay_enforced` | `false` | Hub derives enforcement from its policy floor; never self-assert. |
| `profiles` | `["basic"]` | Do not advertise `terminal` without real VT state snapshots. |
| `term.source_encoding` / `Options.SourceEncoding` | `"utf-8"`, `"latin1"`, or `"cp1252"` (SDK also accepts `iso-8859-1`, `utf8`, `windows-1252`) | Original source encoding **and** the encoding of the raw bytes passed to `EmitOutput` — SDK `Producer.EmitOutput` runs `NormalizeUTF8(raw, SourceEncoding)` on its argument once. |

Record `subject.integration` as `"proxy"` for a standalone TCP/Telnet bridge
(`"client-package"` if embedded inside a client package, `"gateway"` only for a
network gateway tier — there is no `"bridge"` enum; never use `"native"`).
A synthetic loopback run supports at most `claim: "tested"` — never `compatible`
or `native` — even when every recorded check passes.

## 2. Data flow and credential boundary

```text
MUD TCP ──raw bytes──► player terminal (untouched, never paused)
   │
   └──copy──► telnet.Decoder.Feed ──► CompleteUTF8Prefix (utf-8 only)
                                      ──► CRLF normalizer (source bytes)
                                      ──► NormalizeUTF8 + PlainText + FoldForMatch (classification copy)
                                      ──► anchored public ALLOWLIST heuristic classifier
                                      ──► Bridge/SDK EmitOutput (single worker,
                                          source bytes; SDK converts once)

player keystrokes / local ## commands ──► MUD TCP only (never Feed, never Emit*)
bridge RFC 8628 pairing/revoke ──► hub https (or http on loopback only)
```

- Only `IAC WILL ECHO` (option 1) pauses local capture; the player's own terminal
  is never paused. `telnet-starter` alone is **framing + ECHO gating**, not a
  private-line filter: classify each logical line/prompt independently and
  **fail closed** — forward only units whose plain copy matches an anchored
  public allowlist (section 4); everything else, including password prompts on
  servers that never toggle ECHO and echoed password lines, is dropped.
- `Result.Reply` (MCCP refusal) is written **only to the MUD TCP socket** — never
  to the player terminal, never to the hub, never into `o` frames.
- `access_token`, `device_code`, and persistent tokens stay in bridge memory on
  the HTTPS side: never in game commands, chat, Telnet, URLs, logs, or GMCP. Show
  a human only `user_code` and validated `verification_uri`; never automate a
  real person's browser approval or call `/v1/device/approve` for them.
- Intercept local control commands on the upstream/player side before forwarding
  to the MUD; never capture keystrokes.

## 3. Copy the two skill assets (not import paths you expect)

| Asset | Module / package | How to use it in your own module |
|---|---|---|
| `assets/telnet-starter/` | Module `example.com/mudcast-telnet-starter`, package `telnetstarter`, **stdlib-only** | Importable. Copy directory into your tree (or keep path) and add `require example.com/mudcast-telnet-starter v0.0.0` + `replace example.com/mudcast-telnet-starter => <local path>`. |
| `assets/glassharbor-example/bridge.go` | **`package main`** (`NewlineStream`, `Bridge`, `Options`, `OutputClass`) | **Not importable.** Copy `bridge.go` into your own package and supply your own entry point. For synthetic tests you may also copy `synthetic_hub.go`; keep it in test-only files or delete it for production. |
| `assets/glassharbor-example/tap.go` | **`package main`** (`Classifier`, `newTap`, `newHeuristicClassifier`) — the section 4 skeleton | **Not importable.** Copy next to `bridge.go`. Requires the `telnet-starter` module (local `replace`). Its allowlist is synthetic: replace it, keep the fail-closed shape. |

Copy-out traps verified on this checkout (Go 1.26.9):

- Importing the Glassharbor example module fails:
  `import "..." is a program, not an importable package`.
- Running `go build` on a copied `bridge.go` alone fails with
  `runtime.main_main·f: function main is undeclared in the main package` — even
  though `go test` on that same directory can exit `0` with `[no test files]`.
  Do not treat bare `go test` as proof your copied package builds a binary.
- `NewBridge` in Glassharbor **refuses non-loopback hubs by design**. Adapt
  `NewBridge` or call `mudcast.DialWSWithOptions` directly in production with
  the skill URL rules: `https`/`wss` for remote hubs, `http`/`ws` on loopback
  (`localhost` or loopback IP) only, no URL userinfo/query/fragment, no
  cross-hub fallback, no redirects with credentials, SDK `AllowInsecure` false.
- Glassharbor's `Options.PrivacyMode` validation **refuses `"structural"`**: `Preview`,
  `Pair`, and `GoLive` all return an error before any hub contact (verified by
  `TestPrivacyModeStructuralIsRefusedBeforeAnyHubContact`), and typos/case
  variants fail rather than being normalized to `none` by the hub. Keep
  `"heuristic"` (its default) or `"none"`; do not re-enable `structural` in a
  copied `bridge.go` unless the classifier is a native server adapter that
  allowlists typed output before it is formatted.
- `cmd/mudcast/telnet_filter.go` is also `package main`: mine its generic
  regexes/approach critically (drop game-specific aliases) rather than importing.
- In `glassharbor-example/go.mod` (and yours), set
  `replace github.com/mudcast/mudcast/sdk/go => <local checkout>/sdk/go`, keep
  `github.com/coder/websocket v1.8.17` and its two `go.sum` lines, and never set
  `TMPDIR` to a directory containing `go.mod`. Offline `GOPROXY=off` requires
  `github.com/coder/websocket` already in `GOMODCACHE` (or a vendor dir).

Minimal `go.mod` for a sibling copy layout (adjust `replace` paths to yours):

```text
module example.com/my-bridge

go 1.26.9

require (
	github.com/coder/websocket v1.8.17
	github.com/mudcast/mudcast/sdk/go v0.0.0
	example.com/mudcast-telnet-starter v0.0.0
)

replace github.com/mudcast/mudcast/sdk/go => /path/to/mudcast/sdk/go
replace example.com/mudcast-telnet-starter => /path/to/local/telnet-starter
```

## 4. Telnet → `EmitOutput` pipeline (tested skeleton)

The skeleton below is the example's `assets/glassharbor-example/tap.go`, embedded
verbatim (`TestQuickstartTapBlockMatchesSource` fails if the two drift). It is
**fail closed**: a unit reaches the hub only when the installed `Classifier`
returns a public class for the unit's styling-stripped plain copy. No classifier
(`newTap(enc, nil)`), an unclassified line, a private/secret shape, a malformed
escape sequence, or a string payload the classifier cannot see — all dropped.

Rules that matter most for privacy and fidelity:

- **Forward only allowlisted units.** `ClassPublicRoom`/`ClassPublicCombat` are
  returned *only* on an explicit match against an anchored public allowlist
  (`^...$`); never `return ClassPublicRoom` as a default/fall-through. The
  private/secret denylist is checked first so the drop reason is informative,
  but it is not what keeps you safe — the allowlist is. Keep
  `privacy_mode: "heuristic"`: an allowlist of line shapes over Telnet bytes is
  still a line heuristic, never `structural`.
- **Classify a plain copy, emit the original bytes.** `telnetstarter.PlainText`
  strips SGR/CSI, OSC/DCS/APC strings, other ESC sequences, C0/C1 controls and
  zero-width/bidi characters, and `FoldForMatch` lowercases and collapses
  whitespace; `"te\x1b[0mlls you"`, `"te\u200blls you"` and a Latin-1 8-bit CSI
  all read as `tells you`. A plain substring check on raw bytes is bypassed by
  styling interleaved inside the keyword. Keep `unit` in raw source bytes for
  `EmitOutput` (keep `\n`, spaces, SGR; never `TrimSpace`, never append `\n` or
  `\x1b[0m`, never pass raw Telnet IAC bytes) and never emit the plain copy.
- **Malformed or hidden content is dropped.** `PlainText` returns `ok=false` for
  an unterminated escape (e.g. an SGR cut by a newline or a quiet-timer flush
  landing mid-sequence) and for units carrying OSC/DCS/SOS/PM/APC payloads
  (window titles, OSC 52 clipboard, hyperlinks) the classifier cannot read;
  `classifyUnit` turns that into `ClassUnknown`. MSP/MXP and other proprietary
  escape forms are not interpreted and normally fail the allowlist too.
- **Blank lines and unfamiliar formats are dropped** by the allowlist. Record
  that as an intentional omission in metadata/docs `limitations` rather than
  adding a catch-all. (`^$` would forward escape-only lines too, so blank-line
  fidelity needs a deliberate producer-side rule, not a looser classifier.)
- One `Decoder.Feed` can return **several complete lines** in `res.Data` (partial
  lines stay inside `Decoder` until `\n`). Classify each `\n`-delimited unit
  separately — classifying a whole multi-line chunk once can let a private line
  ride behind a public line.
- **`GA`/`EOR` prompt tail in `res.Data`:** `Result` has no prompt flag, but
  `Decoder` only returns non-`\n`-terminated bytes in `res.Data` when `IAC GA` or
  `IAC EOR` flushed a partial line. Pass `prompt=true` when `res.Data` has a
  non-newline tail (as `feed` below does). Passing `prompt=false` leaves the
  prompt sitting in `t.rest`, un-emitted, and merges it into the next line.
- **Encode once at `EmitOutput` (double-conversion trap):** `Producer.EmitOutput`
  (and Glassharbor `Bridge.EmitOutput`, which calls it) already runs
  `NormalizeUTF8(raw, Term.SourceEncoding)` on the bytes you pass. Keep `unit`
  in **raw source bytes** for `EmitOutput` and pass `mudcast.NormalizeUTF8(unit,
  enc)` only to the classifier, with `Options.SourceEncoding` set to `enc`
  (`newTap(enc, ...)`). Passing pre-converted UTF-8 into `EmitOutput` while
  declaring `SourceEncoding: "latin1"`/`"cp1252"` decodes it twice — verified: UTF-8 `"é"`
  arrives on wire as `"Ã©"`. (If you instead pre-convert to UTF-8 before
  `EmitOutput`, declare `SourceEncoding: "utf-8"`.) Run `CompleteUTF8Prefix` only
  for `utf-8` sources; `latin1`/`cp1252` are single-byte encodings.
- `FlushPrompt()` bytes are raw source bytes too: pass them through the same
  `ingest(..., prompt=true)` path (`flushPrompt` below) on a 150–250 ms quiet
  timer so a rune split inside a prompt is not replaced by `U+FFFD`. Emit
  prompts without adding `\n`. Marshal the quiet timer onto the **same
  goroutine/worker** that calls `Feed` — `Decoder` and `tap` are not
  concurrency-safe.
- Call `reset()` on mask tightening, panic, stop, or disconnect. Note that
  `DiscardLine()` also swallows input up to the next `\n` when a partial line was
  buffered: the first newline after reset closes the interrupted line, so assert
  clean output starting on the **next** fresh line/prompt.
- Feed `b.EmitOutput` from one serialized worker. `EmitOutput` returning `nil` is
  **write-complete on the socket**, not proof the hub (or fake hub in tests) has
  processed the frame — poll for hub-observed state in tests.

Copy this file next to a copied `bridge.go` in `package main` (tested with
`telnet-starter` and `-race` for `utf-8`, `latin1`, and `cp1252` sources in
`tap_test.go`; set `Options.SourceEncoding` to the same encoding passed to
`newTap`). Replace the **synthetic** public allowlist with your game's public
room/combat/prompt shapes and extend the denylist from
`cmd/mudcast/telnet_filter.go`. Before going live, rehearse the classifier
offline against synthetic styled private tells, wrapped tells, channel
prefixes, password prompts (with and without ECHO toggling), echoed password
lines, and OSC/zero-width obfuscation — `TestTapStyledPrivateAndSecretUnitsNeverReachHub`
is the template. An earlier naive placeholder that returned
`ClassPublicRoom` for anything without `"tell"`/`"password"` both forwarded
every unfamiliar line *and* missed `"Bob te\x1b[0mlls you:"`; do not reintroduce it.

```go
package main

// Telnet tap -> Bridge.EmitOutput pipeline from the generic bridge quickstart
// (skills/mudcast-integration/references/bridge-quickstart.md), which embeds
// this file verbatim; TestQuickstartTapBlockMatchesSource keeps both in sync.
//
// Fail closed by construction: a unit reaches the hub only when the installed
// Classifier returns a public class for the unit's styling-stripped plain copy.
// No classifier, an unclassified line, a private/secret shape, a malformed
// escape sequence, or a string payload the classifier cannot see -> dropped.

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"

	telnetstarter "example.com/mudcast-telnet-starter"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Classifier assigns an OutputClass to one logical unit: a '\n'-terminated
// line, or a prompt flushed without '\n' (prompt=true). plain is the
// styling-stripped UTF-8 classification copy (telnetstarter.PlainText), never
// the bytes that are emitted. Return ClassPublicRoom or ClassPublicCombat only
// for an explicit public-pattern match; every other class, including
// ClassUnknown, is dropped by Bridge.EmitOutput. A nil Classifier drops all.
type Classifier func(plain string, prompt bool) OutputClass

// heuristicClassifier is the placeholder classifier: a private/secret denylist
// (checked first so the drop reason is informative and survives a loosened
// allowlist) plus a public ALLOWLIST that is the only path to the wire.
// Patterns match the folded plain copy (lowercase, whitespace collapsed). It
// is still a line heuristic: keep privacy_mode "heuristic" — an allowlist of
// line shapes over Telnet bytes is never "structural" (that needs a native
// server adapter that allowlists typed output before it is formatted).
type heuristicClassifier struct {
	private *regexp.Regexp
	secret  *regexp.Regexp
	public  []*regexp.Regexp
}

// SYNTHETIC public allowlist for the Glassharbor demo and tests. Replace it
// with your game's public room/combat/prompt shapes. Keep every pattern
// anchored (^...$) so a public-looking prefix cannot carry private text, and
// never add a catch-all: unmatched lines are meant to be dropped.
var syntheticPublicPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^you are in [\p{L} ,'’\-]+\.$`), // synthetic room line
	regexp.MustCompile(`^a lanternfish flickers\.$`),    // synthetic ambient line
	regexp.MustCompile(`^hp: \d+/\d+ *>$`),              // synthetic prompt
	regexp.MustCompile(`^\[exits: [a-z ]+\]$`),          // synthetic exits line
}

var (
	// Private-communication shapes: a subset of cmd/mudcast/telnet_filter.go.
	// Extend from there and from your game's channel vocabulary.
	syntheticPrivatePattern = regexp.MustCompile(strings.Join([]string{
		`\btells? you\b`,
		`\byou tell\b`,
		`\bwhispers?\b`,
		`\bpages? you\b`,
		`\byou (whisper|page|reply|message|msg)\b`,
		`\breplies to you\b`,
		`\b(say|says|chat|chats|ask|asks|reply|replies) to (the |your )?(group|party|clan|guild|raid)\b`,
		`^[\[({<] ?(group|party|clan|guild|raid|tell|whisper|private|pm)\b`,
	}, "|"))
	// Secret prompts and credential shapes: a password prompt on a server that
	// never toggles ECHO, or a token pasted into output, misses the allowlist
	// anyway; this only names the reason.
	syntheticSecretPattern = regexp.MustCompile(`(password|passphrase|passcode)\s*:|\b(password|passphrase|passcode|token|pin|secret)\b[^:?]{0,40}[:?]\s*$|mc_ingest_|\bbearer [a-z0-9._~+/=-]{16,}`)
)

// newHeuristicClassifier returns the placeholder Classifier.
func newHeuristicClassifier() Classifier {
	h := &heuristicClassifier{private: syntheticPrivatePattern, secret: syntheticSecretPattern, public: syntheticPublicPatterns}
	return h.classify
}

func (h *heuristicClassifier) classify(plain string, prompt bool) OutputClass {
	folded := telnetstarter.FoldForMatch(plain)
	if h.secret.MatchString(folded) {
		return ClassSecret
	}
	if h.private.MatchString(folded) {
		return ClassPrivate
	}
	for _, re := range h.public {
		if re.MatchString(folded) {
			return ClassPublicRoom // allowlist hit: heuristic, never proven-public or structural
		}
	}
	return ClassUnknown // fail closed: unclassified text is never forwarded
}

type tap struct {
	dec      *telnetstarter.Decoder
	enc      string // source encoding; set Options.SourceEncoding to the same value
	classify Classifier
	u8       []byte // held partial UTF-8 rune tail (utf-8 sources only)
	nl       NewlineStream
	rest     []byte // CRLF-normalized source bytes after the last '\n'
}

// newTap builds a tap for one MUD->client stream. classify == nil drops every
// unit: start from that and install a classifier you have rehearsed offline.
func newTap(sourceEncoding string, classify Classifier) *tap {
	enc := strings.ToLower(strings.TrimSpace(sourceEncoding))
	if enc == "" {
		enc = "utf-8"
	}
	return &tap{dec: telnetstarter.NewDecoder(), enc: enc, classify: classify}
}

// feed consumes one MUD->client TCP chunk. Caller relays raw chunk unchanged to
// the player's terminal and writes res.Reply only to the MUD TCP socket.
func (t *tap) feed(ctx context.Context, b *Bridge, chunk []byte) (telnetstarter.Result, error) {
	res := t.dec.Feed(chunk)
	if res.Lost { // sticky: MCCP or malformed SB; fail closed
		return res, errors.New("capture lost: telnet compression or malformed SB")
	}
	// Decoder buffers partial lines internally; non-newline trailing bytes in
	// res.Data exist only when IAC GA or IAC EOR flushed a prompt this call.
	prompt := len(res.Data) > 0 && res.Data[len(res.Data)-1] != '\n'
	return res, t.ingest(ctx, b, res.Data, prompt)
}

// flushPrompt emits a quiet-period prompt (same worker as feed). Call it after
// 150-250ms without bytes so a prompt with neither '\n', GA, nor EOR is not
// held forever; it is classified like any other unit.
func (t *tap) flushPrompt(ctx context.Context, b *Bridge) error {
	return t.ingest(ctx, b, t.dec.FlushPrompt(), true)
}

// ingest runs decoder bytes (or FlushPrompt bytes with prompt=true) through
// rune completion (utf-8 only), CRLF normalization, and per-unit classification.
// Only units classified public reach EmitOutput. Producer.EmitOutput applies
// NormalizeUTF8 once using Term.SourceEncoding, so `unit` stays in SOURCE bytes;
// the classifier sees a separate UTF-8 plain copy.
func (t *tap) ingest(ctx context.Context, b *Bridge, raw []byte, prompt bool) error {
	src := raw
	if t.enc == "utf-8" || t.enc == "utf8" {
		in := append(append([]byte(nil), t.u8...), raw...)
		var tail []byte
		src, tail = telnetstarter.CompleteUTF8Prefix(in)
		t.u8 = append(t.u8[:0], tail...) // tail aliases in, not t.u8
	} else {
		t.u8 = nil // latin1/cp1252 are single-byte encodings
	}
	text := t.nl.Feed(string(src)) // NewlineStream inspects ASCII CR/LF only
	buf := append(append([]byte(nil), t.rest...), text...)
	for {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			break
		}
		unit := append([]byte(nil), buf[:i+1]...) // keep '\n' and SGR; never TrimSpace
		buf = buf[i+1:]
		if err := t.emit(ctx, b, unit, false); err != nil {
			return err
		}
	}
	t.rest = append(t.rest[:0], buf...)
	if prompt && len(t.rest) > 0 { // idle or GA/EOR prompt without newline: emit as-is
		unit := append([]byte(nil), t.rest...)
		t.rest = t.rest[:0]
		return t.emit(ctx, b, unit, true)
	}
	return nil
}

// emit is the single choke point to the hub: a unit is forwarded only when the
// installed classifier returns a public class for its plain copy.
func (t *tap) emit(ctx context.Context, b *Bridge, unit []byte, prompt bool) error {
	_, err := b.EmitOutput(ctx, t.classifyUnit(unit, prompt), string(unit))
	return err
}

// classifyUnit is fail closed. ClassUnknown — dropped by EmitOutput — when no
// classifier is installed, the plain copy is malformed (unterminated escape) or
// hides a string payload (OSC/DCS/APC), or the unit carries only escape codes
// the classifier cannot see.
func (t *tap) classifyUnit(unit []byte, prompt bool) OutputClass {
	if t.classify == nil {
		return ClassUnknown
	}
	plain, ok := telnetstarter.PlainText(mudcast.NormalizeUTF8(unit, t.enc))
	if !ok || (strings.TrimSpace(plain) == "" && len(bytes.TrimSpace(unit)) > 0) {
		return ClassUnknown
	}
	return t.classify(plain, prompt)
}

// reset runs on mask tightening, panic, stop, or disconnect. DiscardLine drops
// any partial line and swallows its unread tail up to the next '\n'; we also drop
// held UTF-8/line state so pre-blackout bytes never resume after Unmask.
func (t *tap) reset() {
	t.dec.DiscardLine()
	t.u8 = nil
	t.nl = NewlineStream{}
	t.rest = nil
}
```

For bounded queueing off a game/socket read loop, enqueue **already-classified**
units (or classify before enqueue) and keep mask/panic controls on a prioritized
path. Remember `sdk/go` computes `dt_ms` when `EmitOutput` is called — bursting a
backed-up queue collapses cadence; see [fidelity-and-evidence.md](fidelity-and-evidence.md) ("Frame boundaries, newlines, and cadence").

## 5. Lifecycle minimums (summary)

| Step | Non-negotiable behavior |
|---|---|
| Preview → Pair | Preview formats disclosure locally and sends nothing. Explicit consent before `RequestDeviceCode`; validate `verification_uri` (`https`, or `http` on loopback) with no other-hub fallback; fail closed on expiry/denial/code-request 429. Sleep poll intervals; handle `authorization_pending` and `slow_down`. Token in memory only. |
| Go Live | Fresh explicit confirm after reviewing Preview (delay default `30s`, clips/VOD/GMCP off, character omitted, `privacy_mode:"heuristic"`, `verified_mud:false`, `delay_enforced:false`). Start local capture only after `welcome`; read `welcome.effective_delay_sec` as initial effective delay. |
| Delay / Mask | `EmitDelay`/`EmitMask` nil return = written. Track delay confirmation by matching `s` ack `seq` (capture `Producer.LastSeq()` right after `EmitDelay` on the single worker); acks omit `effective_delay_sec` at `0`. `map` mask does **not** hide room names inside `o` text — never call it full location privacy. |
| Panic | Close local gate and call `tap.reset()` + drop queued content **before** network I/O. Wrap each `EmitPanic` attempt in `context.WithTimeout(ctx, ackTimeout)` (SDK's 10s default applies only when `ctx` has no deadline). While pending or on `ErrPanicUnconfirmed`: keep capture off, report **NOT CONFIRMED**, refuse mask toggles, `Unmask`, and `Stop` socket close; offer retry or Revoke. Confirmed panic still holds blackout until explicit `Unmask`. |
| Stop / Revoke / Drop | `Stop` closes local gate immediately and sends `x` (`Close`); it does **not** purge the delay ring or revoke the token. Call `RevokeDeviceToken` separately (refuse while panic is still `pending`; allowed when `unconfirmed` to kill the token/stop stream hub-side, but revoke is not a confirmed delay-ring purge ack). On WS `Done()`/unexpected error close the local gate immediately; reconnect with same `SessionID` + `ResumeFromSeq` only for transient resume (drop disconnected-interval output), fresh `SessionID` for a new broadcast. |

## 6. Offline verification and compat-kit record flow

Run from the MUDcast checkout root. Keep `GOCACHE` and `TMPDIR` in one scratch
directory **outside** every module root and delete it afterwards. Never use real
game accounts, public MUDs, or non-loopback hubs in these checks.

```bash
ROOT="$PWD"
SCRATCH="$ROOT/.bridge-check-scratch"
mkdir -p "$SCRATCH/gocache" "$SCRATCH/tmp" "$SCRATCH/gomodcache"

# Glassharbor example (needs cached coder/websocket v1.8.17 in GOMODCACHE).
# go test covers tap.go (fail-closed pipeline), the structural refusal, and
# TestQuickstartTapBlockMatchesSource (this file's tap block == tap.go).
(
  cd "$ROOT/skills/mudcast-integration/assets/glassharbor-example"
  export GOPROXY=off GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp"
  test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && go run .
)

# Telnet starter (stdlib-only: passes with an empty GOMODCACHE)
# Use export, not `VAR=x cmd1 && cmd2` (which applies VAR only to cmd1).
(
  cd "$ROOT/skills/mudcast-integration/assets/telnet-starter"
  export GOPROXY=off GOMODCACHE="$SCRATCH/gomodcache" GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp"
  go vet ./... && go test -race -count=1 ./...
)

# Compatibility kit checks that need no .git and no binaries
python3 -I tests/compatibility/test_compat.py
python3 -I tests/compatibility/compat.py validate \
  tests/compatibility/samples/synthetic-a.result.json \
  tests/compatibility/samples/synthetic-b.result.json

# Manual synthetic record mechanics in a throwaway directory:
mkdir -p "$SCRATCH/records"
python3 -I tests/compatibility/compat.py new "$SCRATCH/records/bridge.result.json"
python3 -I tests/compatibility/compat.py validate "$SCRATCH/records/bridge.result.json"
rm -rf "$SCRATCH"
```

`compat.py greeting --sample` additionally needs Linux, locally built
`mudcast`/`mudcast-server` binaries, and a `.git` checkout covering the
repository root. Pass `--mudcast <path> --hub-bin <path>` explicitly: when
omitted, `scripts/engine-output.py` defaults them to
`dist/web/downloads/release/mudcast-linux-x64` and
`dist/bin/mudcast-server`, which do not exist in a fresh source tree
(`compat.py greeting` then fails fast with exit `2`,
`error: greeting needs an executable ... binary at ...`, before creating
`--out` or running the harness; running the harness directly still fails
with `harness_error` `FileNotFoundError`). `--delay` must be `>= 3`
(default `5`); a loopback run takes ~20s. `greeting` writes the
two `<name>.result.json` files and `harness-output.json` in `--out` with mode
`"w"`, but refuses by default to overwrite existing ones there (exit `2`,
`error: greeting would overwrite existing file(s) in ...`, before the
harness) — use a fresh `--out` per run you want to keep, or pass
`--overwrite` to replace them. Without `.git` it fails
fast with exit `2` before running the harness or creating `--out`. Do not run
`git init` or fabricate `revision.commit` to get around this: `revision.commit`
must match `[0-9a-f]{7,40}` on real run records, so in a plain source copy stick
to the no-git checks above (or test schema mechanics only with clearly labeled
placeholder fixtures, never cited as runs).

With `--engines "<dir>/*.json"` instead of `--sample`, every matching `.json`
file is parsed as a descriptor and non-descriptor `.json` files cause
`invalid engine descriptor` — keep descriptors in their own directory. The
harness only ever dials `127.0.0.1` (`HOST` is hardcoded). Non-`--sample` runs
write `subject.synthetic: false` and `subject.version: "unspecified"` into
records: if your descriptors point to synthetic test servers, edit
`subject.synthetic` to `true` and set an honest `subject.version` afterwards.

When filling a real compat record on an authorized `.git` checkout:
`subject.synthetic` reflects the game (`true` for synthetic fixtures),
`claim` at most `"tested"`, `capabilities.identity.status: "unverified"`,
`capabilities.privacy_filter.mode: "heuristic"`, `privacy.redaction_reviewed`
left **`false`** (the validator does not reject `true` on `tested`, so leave it
alone by rule), and only observed checks set to `pass`/`fail` with hashed
evidence inside the record directory. `compat.py redact` is best-effort and will
not remove character names or IPv6 addresses — use fixed synthetic sentinels,
read every evidence file by hand, and ask a person to review before sharing.
Always finish with `compat.py validate`, quote its `OK ...` or `INVALID ...`
output and exit code, and list every untested item in `limitations`.
