# Glassharbor synthetic bridge example

Self-contained teaching bridge for the **fictional** game *Glassharbor*. Uses only public `github.com/mudcast/mudcast/sdk/go`, `github.com/coder/websocket` (already used by `sdk/go`), a loopback `httptest` fake hub, and synthetic text. `NewBridge` refuses non-loopback hub URLs by design. No game account, Telnet login, real pairing approval, production hub, or production data is involved.

## Offline run commands (and two environment traps)

Run from the **MUDcast checkout root**. Keep `GOCACHE` and `TMPDIR` in one scratch directory **outside this example's module directory** and delete that scratch directory afterwards:

```bash
ROOT="$PWD"
SCRATCH="$ROOT/.glassharbor-scratch"
mkdir -p "$SCRATCH/gocache" "$SCRATCH/tmp"
cd "$ROOT/skills/mudcast-integration/assets/glassharbor-example"

GOPROXY=off GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp" gofmt -l .
# gofmt -l . must print nothing. If it lists files, run gofmt -w *.go first
# (go vet does NOT check formatting).

GOPROXY=off GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp" go vet ./...
GOPROXY=off GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp" go test -race -count=1 ./...
GOPROXY=off GOCACHE="$SCRATCH/gocache" TMPDIR="$SCRATCH/tmp" go run .

cd "$ROOT" && rm -rf "$SCRATCH"
```

Two traps verified on this checkout's Go toolchain (`go1.26.9`):

1. **Never set `TMPDIR` to the directory containing `go.mod` (or any module root).** With `TMPDIR="$PWD"` inside this example, Go treats the module directory itself as the system temp root, ignores its `go.mod`, and fails before compiling with:
   ```text
   go: warning: ignoring go.mod in system temp root .../glassharbor-example
   pattern ./...: directory prefix . does not contain main module or its selected dependencies
   ```
   Use a dedicated scratch subdirectory elsewhere (as above, or a parent directory outside the module), not the module directory itself.
2. **`GOPROXY=off` is cold-cache hostile by design.** It forbids all module/sum downloads. Offline runs succeed here only when `github.com/coder/websocket v1.8.17` (the exact version in `sdk/go/go.mod`) is already present in `GOMODCACHE` (default `~/go/pkg/mod`) and the two `go.sum` lines match (`go.sum` here is identical to `sdk/go/go.sum` — do not run `go mod tidy` to "fix" sums on a cold offline cache). On an empty `GOMODCACHE` the verified failure is:
   ```text
   go: downloading github.com/coder/websocket v1.8.17
   ...: module lookup disabled by GOPROXY=off
   ```
   To run on a machine with a cold module cache:
   - **Pre-warm while online in an authorized environment** (outside an offline-only session): run `go mod download` once with normal `GOPROXY` inside this module directory, or copy a populated `GOMODCACHE` (or an offline module-cache archive) from a machine that already fetched `sdk/go`'s dependencies. Then run offline with `GOPROXY=off` and `GOMODCACHE=<that cache>`.
   - **Or vendor ahead of time** in an authorized networked step (`go mod vendor` produces `vendor/` + `vendor/modules.txt`; commit or carry that directory with your code) and build/test offline with `-mod=vendor`.
   - If you only need a byte-level Telnet parser, [`../telnet-starter/`](../telnet-starter/README.md) has **zero external dependencies** and tests offline with a completely empty `GOMODCACHE`.

`go.mod` points `replace github.com/mudcast/mudcast/sdk/go` at `../../../../sdk/go` relative to its location inside this repository. When copying the example elsewhere, edit only that `replace` target to your local checkout's `sdk/go` directory and keep the pinned `github.com/coder/websocket` version plus matching `go.sum`.

## Simulated pairing approval in `go run .`

`go run .` prints a public pairing URL and user code (`GLS-234`) **without opening a browser or prompting a human**. That is intentional and disclosed in the output itself: the loopback fake hub returns `authorization_pending`, then `slow_down`, then a token on **poll 3 automatically**, and the demo replaces `b.sleep` with an instant no-op sleep so zero real seconds pass. Real bridges must never automate browser approval or call `/v1/device/approve` for a person; real users approve manually in their browser over HTTPS (or loopback HTTP) and `PollDeviceToken` must sleep for the hub-returned interval.

## Delay status, exact zero, and panic timing notes

- **Explicit `delay_sec:0` request vs hub-applied `effective_delay_sec`:** `SetDelay(ctx, 0)` calls `EmitDelay` (`DelayPayload(0)` sets `DelaySecSet`), so `"delay_sec":0` is on the wire. `EmitDelay` returning `nil` proves only that the frame was written. Effective delay is `max(floors, request)` (5s floor here), and confirmation arrives via `OnAck` `s` acks.
  - `SetDelay` records the written `s` frame's seq (via `Producer.LastSeq()` immediately after write on the single ordered worker) and sets `StatusReport.DelayAckPending`. Only an `s` ack with that **same seq** clears `DelayAckPending` and updates `LastDelayAckSeq` — a mask `s` ack or unrelated status ack does not count.
  - `AckMessage.EffectiveDelaySec` has `json:"effective_delay_sec,omitempty"`, and the reference hub (`internal/hub/http.go`) puts `effectiveDelay` into `mudcast.AckMessage` before marshaling — so **on the wire itself**, an `s` ack with true effective delay `0` omits `effective_delay_sec` (tested here). `OnAck` also decodes it to Go `0` either way. This bridge never overwrites a known non-zero effective delay with an unconfirmed `0`.
  - For exact-zero hub-applied confirmation on wire fields that are **not** `omitempty`: `welcome.effective_delay_sec` (initial handshake delay), HTTP 200 `BatchAck.EffectiveDelay` (batch transport), and published consumer surfaces (`init.effective_delay_sec`, subject to `t_pub`). Test `TestDelayAckMatchesSeqAndZeroFloorWireShapes` proves all three wire shapes with a zero-floor fake hub.
- **Panic waits are bounded and status stays honest while waiting:** SDK `EmitPanic(ctx, ...)` uses `DefaultPanicAckTimeout` (10s) **only when `ctx` has no deadline**; passing a long-lived session `ctx` with a 30-minute deadline lets an unanswered panic block for 30 minutes. `Bridge.Panic` wraps each attempt in `context.WithTimeout(ctx, b.panicAckTimeout)` (default `DefaultExamplePanicAckTimeout = 3s`, adjustable via `SetPanicAckTimeout`). Before calling the network it closes local capture and sets `panicPending` + `blackout`, so concurrent `Status()` calls immediately show `Capturing=false`, `panic: PENDING / NOT CONFIRMED ... local capture OFF` rather than a misleading "capture enabled" line. Timeout/disconnect returns an error wrapping both `mudcast.ErrPanicUnconfirmed` and `context.DeadlineExceeded` and moves `panicState` to `unconfirmed` (still gated off until confirmed retry and explicit `Unmask`).
- **`StatusReport.Live` vs `Capturing`:** `Live` means the ingest session is still attached locally (e.g. socket kept open for panic retry); `Capturing` means public `o` text is currently allowed through the local gate (`Live && mask != blackout && panicState == none`). Read `Capturing`, `Mask`, and `PanicState` for user-facing capture state.

## What it exercises

- Consent-gated, zero-I/O `Preview` and shared disclosure between pairing and `StreamMeta`.
- RFC 8628 `RequestDeviceCode`/`PollDeviceToken` with `authorization_pending` and `slow_down` backoff; only public `user_code` and `verification_uri` reach `PairPrompt`; token stays in memory and bound to one `Bridge` hub URL. Verification URLs are validated with no cross-hub fallback.
- `GoLive` over WS with Bearer token, `verified_mud:false`, heuristic privacy label (`privacy_mode "structural"` is **refused** by `Preview`/`Pair`/`GoLive` before any hub contact — the bridge cannot verify a caller's classifier), `delay_enforced:false`, clips/VOD/GMCP off by default, character omitted, `basic` profile, and hub delay floor (`welcome.effective_delay_sec`).
- Faithful styled output across frame boundaries (16-color, 256-color, truecolor, and reverse SGR preserved on wire), local private-class rejection, CRLF normalized once even when split between chunks, and encoding normalization.
- **Fail-closed Telnet tap (`tap.go`, the quickstart skeleton, kept byte-identical to `bridge-quickstart.md` by `TestQuickstartTapBlockMatchesSource`):** `newTap(enc, nil)` forwards nothing; `newHeuristicClassifier()` returns a public class only on an anchored allowlist match over the `PlainText` copy, so styled private tells (`te\x1b[0mlls you`, zero-width/8-bit-CSI variants), channel prefixes, wrapped tells, styled password prompts without ECHO toggling, echoed passwords, OSC/clipboard payloads hidden behind a public-looking line, unterminated escapes, and blank/unfamiliar lines are all dropped while allowlisted units keep their SGR and CRLF→LF normalization. `go run .` prints one line reporting this.
- `EmitDelay(0)` explicit wire zero with floor retained and `s` ack matched by seq; `SetMask` (`map`/`blackout`) and explicit `Unmask`; opt-in numeric `Char.Vitals` sideband gate.
- `Panic` using SDK `EmitPanic` acknowledgement, bounded per-attempt wait, local gate closing first, confirmed blackout hold until `Unmask`, and unconfirmed-ack tests proving capture stays off and mask/stop/unmask cannot bypass it.
- `Stop` (`x` `reason:"stopped"`, does not revoke token) and separate `Revoke` (`RevokeDeviceToken`). Tests scan wire frame JSON for private sentinels and tokens.

## What it does not prove

The fake hub is not `mudcast-server`: it does not schedule a real `t_pub` wall-clock release queue, run viewer sockets, verify Ed25519 well-known attestations, or export clips. It models an unpublished output list cleared on `p` and returns protocol-shaped welcomes/acks. Passing these tests supports a synthetic local unit/wire test result only — at most `claim: "tested"` in `mudcast-compat/1` terms, never `compatible`, `native`, `verified_mud`, or real-game fidelity/compatibility claims. Known viewer limit: bundled `@mudcast/core` `ansiToHtml` does not render SGR reverse (`7`) even though `7` is preserved on the wire here.

`bridge.go` methods are designed to be called from one ordered bridge/TUI worker goroutine (tests verify state safety under concurrent status reads and panic waits). `EmitOutput` here takes **pre-classified** synthetic text; it is not a Telnet parser. `tap.go` is the tested Telnet byte layer wired to it (`assets/telnet-starter` + the fail-closed allowlist classifier), and its `syntheticPublicPatterns` are **synthetic Glassharbor shapes** — they prove the pipeline's behaviour, not that any real game's lines are recognised. For production, start from [`../telnet-starter/telnet.go`](../telnet-starter/telnet.go) and `tap.go`, replace the allowlist with your game's public shapes, rehearse offline, and keep `privacy_mode: "heuristic"` and `verified_mud: false`. Production adapters must also keep game loops non-blocking via a pre-classified bounded queue with priority control paths, apply the stricter TLS rule for non-loopback hubs (`https`/`wss`), and connect the local output gate to real game classifications.

## Reusing `bridge.go` outside this directory

See the [generic bridge quickstart](../../references/bridge-quickstart.md) for a
tested `telnet-starter` + `bridge.go` pipeline skeleton and lifecycle checklist.
Copy-out facts verified on this checkout:

- This module is **`package main`**, so it is **not importable** (`import "..." is a
  program, not an importable package`). Copy `bridge.go` into your own package and
  write your own entry point (and connect `tap` output to `EmitOutput`).
- A copied `bridge.go` **without** a `main` function fails `go build` with
  `function main is undeclared in the main package`, even though `go test` can
  exit `0` with `[no test files]` — always run `go build` as well as `go test`.
- `synthetic_hub.go` is a test fake in a non-`_test.go` file: keep it out of
  production builds (move/rename to `*_test.go` or delete it).
- `Bridge.EmitOutput(ctx, class, text)` forwards `[]byte(text)` to
  `Producer.EmitOutput`, which normalizes with `Options.SourceEncoding` once:
  pass **raw source-encoded bytes** for `latin1`/`cp1252` (as in
  `TestHubURLValidationAndLatin1Normalization`) or pre-converted UTF-8 only with
  `SourceEncoding: "utf-8"`. Pre-converting UTF-8 while leaving `SourceEncoding: "latin1"`
  double-decodes (`"é"` → `"Ã©"`).
- `NewBridge` here accepts **loopback hubs only** by design; production code must
  adapt hub validation per the skill rules or call `mudcast.DialWSWithOptions`
  directly.
- `Options.PrivacyMode` **refuses `"structural"`** (`normalizeOptions` returns an
  error for `Preview`, `Pair`, and `GoLive`; `TestPrivacyModeStructuralIsRefusedBeforeAnyHubContact`
  proves no hub contact happens). Only `"heuristic"` (default) and `"none"` are
  accepted, and typos/case variants fail rather than becoming `none` on the hub.
  Do not re-enable it in a copy: `OutputClass` comes from whatever classifier the
  caller wires up (`tap.go`'s is a line allowlist), which is heuristic by
  construction. `structural` needs a native server adapter that allowlists typed
  output before it is formatted (`examples/native/capture.go`).
- `tap.go` needs the `example.com/mudcast-telnet-starter` module (local `replace`
  in `go.mod`, stdlib-only so no `go.sum` lines); when copying the example out,
  point that `replace` at your copy of `assets/telnet-starter`.
