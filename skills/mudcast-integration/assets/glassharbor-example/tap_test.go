package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Telnet command bytes (see assets/telnet-starter/telnet.go); spelled out here
// because the starter's constants are unexported.
const (
	tIAC  byte = 255
	tWILL byte = 251
	tWONT byte = 252
	tGA   byte = 249
	tSB   byte = 250
	tSE   byte = 240

	tOptEcho  byte = 1
	tOptMCCP2 byte = 86
)

// hubOutputs waits until the hub has received exactly want output frames, then
// lets any still-in-flight leaked frame land before returning their decoded
// text, so a leak cannot slip past the assertion. Extra frames are printed.
func hubOutputs(t *testing.T, hub *syntheticHub, want int) []string {
	t.Helper()
	var outs []string
	if err := waitFor(2*time.Second, func() bool {
		outs = hubOutputsOrNil(hub)
		return len(outs) == want
	}); err != nil {
		t.Fatalf("hub received %d output frames, want exactly %d; frames=%q", len(outs), want, outs)
	}
	time.Sleep(50 * time.Millisecond)
	if outs = hubOutputsOrNil(hub); len(outs) != want {
		t.Fatalf("hub received %d output frames after settling, want exactly %d; frames=%q", len(outs), want, outs)
	}
	return outs
}

func feedTap(t *testing.T, tp *tap, b *Bridge, chunks ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, c := range chunks {
		if _, err := tp.feed(ctx, b, []byte(c)); err != nil {
			t.Fatalf("feed %q: %v", c, err)
		}
	}
}

func assertHubNeverSaw(t *testing.T, hub *syntheticHub, needles ...string) {
	t.Helper()
	if joined := hub.joinedFrames(); strings.Contains(joined, needles[0]) {
		t.Fatalf("hub wire contains leaked %q:\n%s", needles[0], joined)
	}
	for _, n := range needles[1:] {
		if strings.Contains(hub.joinedFrames(), n) {
			t.Fatalf("hub wire contains leaked %q", n)
		}
	}
}

func TestTapWithoutClassifierForwardsNothing(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	tp := newTap("utf-8", nil)
	feedTap(t, tp, b,
		"You are in a lantern-lit alley.\r\n",
		"\x1b[32mHP: 50/100>\x1b[0m ",
		"Bob tells you: SYNTHETIC-PRIVATE-SENTINEL-nil\n",
	)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := tp.flushPrompt(ctx, b); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := hubOutputsOrNil(hub); len(got) != 0 {
		t.Fatalf("nil classifier forwarded %d frame(s): %q", len(got), got)
	}
}

func hubOutputsOrNil(hub *syntheticHub) []string {
	var outs []string
	for _, f := range hub.snapshot().frames {
		if f.Code != mudcast.CodeOutput {
			continue
		}
		var s string
		if json.Unmarshal(f.Data, &s) == nil {
			outs = append(outs, s)
		}
	}
	return outs
}

func TestTapStyledPrivateAndSecretUnitsNeverReachHub(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	tp := newTap("utf-8", newHeuristicClassifier())

	feedTap(t, tp, b,
		"\x1b[1mYou are in\x1b[0m a lantern-lit alley.\r",                      // public: allowlist hit, CRLF split across chunks
		"\nBob \x1b[1mte\x1b[0mlls you: SYNTHETIC-PRIVATE-SENTINEL-sgr\n",      // SGR inside the keyword
		"Bo\x1b[38;5;196mb te\u200blls you: SYNTHETIC-PRIVATE-SENTINEL-zwsp\n", // zero-width space inside the keyword
		"\x1b[1m[P\x1b[0marty] Bob: SYNTHETIC-PRIVATE-SENTINEL-channel\n",      // styled channel prefix
		"Bob tells\n", // wrapped private message: denylist misses
		"you: SYNTHETIC-PRIVATE-SENTINEL-wrapped\n",                                   //   line 1, allowlist drops both
		"SYNTHETIC-UNCLASSIFIED unfamiliar line format\n",                             // unclassified: dropped
		"\x1b[1mYou are in\x1b[0m a lane.\x1b]0;SYNTHETIC-PRIVATE-SENTINEL-osc\x07\n", // public shape hiding an OSC payload
		"You are in a lane.\x1b]52;c;SYNTHETIC-PRIVATE-SENTINEL-clip\x1b\\\n",         // public shape hiding OSC 52
		"You are in a lane.\x1b[1;",                                                   // public shape + SGR cut by the newline
		"Bob te\u009b0mlls you: SYNTHETIC-PRIVATE-SENTINEL-c1\n",                      // 8-bit CSI inside the keyword
		"\x1b[7mPass\x1b[0mword: ",                                                    // styled password prompt, no ECHO toggle
	)
	if _, err := tp.feed(context.Background(), b, []byte{tIAC, tGA}); err != nil { // GA flushes the prompt
		t.Fatal(err)
	}
	feedTap(t, tp, b, "hunter2\n") // echoed password line: no public shape

	got := hubOutputs(t, hub, 1)
	want := []string{"\x1b[1mYou are in\x1b[0m a lantern-lit alley.\n"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wire output = %q, want %q", got, want)
	}
	assertHubNeverSaw(t, hub, "SYNTHETIC-PRIVATE-SENTINEL", "SYNTHETIC-UNCLASSIFIED", "hunter2", "word:", "Bob tells")
}

func TestTapAllowlistedPromptSplitRuneAndBlankLines(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	tp := newTap("utf-8", newHeuristicClassifier())

	feedTap(t, tp, b,
		"You are in caf\xc3", // é split across TCP reads
		"\xa9 alley.\r\n",    //
		"\n",                 // blank line: no public shape -> dropped (document as an omission)
		"\x1b[0m\n",          // SGR-only line: dropped
		"\x1b[32mHP: 50/",    // prompt without newline, split across reads
		"100>\x1b[0m ",
	)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := tp.flushPrompt(ctx, b); err != nil { // quiet-timer prompt path
		t.Fatal(err)
	}
	if err := tp.flushPrompt(ctx, b); err != nil {
		t.Fatal(err)
	}
	got := hubOutputs(t, hub, 2)
	want := []string{"You are in café alley.\n", "\x1b[32mHP: 50/100>\x1b[0m "}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wire output = %q, want %q", got, want)
	}
}

func TestTapEchoPauseWithStyledPromptSwallowsPassword(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	tp := newTap("utf-8", newHeuristicClassifier())
	feedTap(t, tp, b,
		"login: wren\r\n",
		"\x1b[1mPas",
	)
	if res, err := tp.feed(context.Background(), b, []byte{tIAC, tWILL, tOptEcho}); err != nil || !res.Paused {
		t.Fatalf("WILL ECHO: err=%v paused=%t", err, res.Paused)
	}
	feedTap(t, tp, b, "sword: ", "s3cr3t-sentinel")
	if res, err := tp.feed(context.Background(), b, []byte{tIAC, tWONT, tOptEcho}); err != nil || res.Paused {
		t.Fatalf("WONT ECHO: err=%v paused=%t", err, res.Paused)
	}
	feedTap(t, tp, b, "\r\n", "You are in a harbour.\r\n")

	got := hubOutputs(t, hub, 1)
	want := []string{"You are in a harbour.\n"} // tap normalizes CRLF to one LF
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wire output = %q, want %q", got, want)
	}
	assertHubNeverSaw(t, hub, "s3cr3t", "sword", "login:")
}

func TestTapClassifiesNormalizedCopyForLatin1AndCP1252Sources(t *testing.T) {
	cases := []struct {
		enc    string
		chunks []string
		want   []string
		leaked []string
	}{
		{
			enc: "latin1",
			chunks: []string{
				"You are in caf\xe9 alley.\r\n",                                 // public, Latin-1 byte 0xE9
				"Bob te\x1b[0mlls you: caf\xe9 SYNTHETIC-PRIVATE-SENTINEL-l1\n", // private, styled
				"Bob te\x9b0mlls you: SYNTHETIC-PRIVATE-SENTINEL-l1c1\n",        // 8-bit CSI in Latin-1
			},
			want:   []string{"You are in café alley.\n"},
			leaked: []string{"SYNTHETIC-PRIVATE-SENTINEL"},
		},
		{
			enc: "cp1252",
			chunks: []string{
				"You are in an alley.\r\n",
				"Bob te\x1b[0mlls you: \x93caf\x94 SYNTHETIC-PRIVATE-SENTINEL-cp\n", // private, CP1252 smart quotes
				"Password: SYNTHETIC-SECRET-SENTINEL-cp\r\n",                        // secret prompt line
			},
			want:   []string{"You are in an alley.\n"},
			leaked: []string{"SYNTHETIC-PRIVATE-SENTINEL", "SYNTHETIC-SECRET-SENTINEL"},
		},
	}
	for _, tc := range cases {
		opts := DefaultOptions()
		opts.SourceEncoding = tc.enc
		b, hub := liveBridge(t, opts)
		tp := newTap(opts.SourceEncoding, newHeuristicClassifier())
		feedTap(t, tp, b, tc.chunks...)
		if got := hubOutputs(t, hub, len(tc.want)); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: wire output = %q, want %q", tc.enc, got, tc.want)
		}
		assertHubNeverSaw(t, hub, tc.leaked...)
	}
}

func TestTapLostFailsClosedAndNeverResumes(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	tp := newTap("utf-8", newHeuristicClassifier())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := tp.feed(ctx, b, []byte{tIAC, 253, tOptMCCP2}) // server DO MCCP2: declined
	if err != nil || string(res.Reply) != string([]byte{tIAC, 254, tOptMCCP2}) {
		t.Fatalf("MCCP decline reply = %v err=%v", res.Reply, err)
	}
	if _, err := tp.feed(ctx, b, []byte{tIAC, tSB, tOptMCCP2, tIAC, tSE}); err == nil {
		t.Fatal("compression start did not fail closed")
	}
	if _, err := tp.feed(ctx, b, []byte("You are in a compressed alley.\r\n")); err == nil {
		t.Fatal("feed after Lost did not fail closed")
	}
	time.Sleep(50 * time.Millisecond)
	if got := hubOutputsOrNil(hub); len(got) != 0 {
		t.Fatalf("frames emitted after Lost: %q", got)
	}
}

func TestTapResetDropsInterruptedLineAndHeldState(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	tp := newTap("utf-8", newHeuristicClassifier())

	feedTap(t, tp, b, "You are in a par") // partial line inside the decoder
	tp.reset()
	feedTap(t, tp, b, "tial.\r\n", "You are in a fresh room.\r\n")

	feedTap(t, tp, b, "HP: 50/") // partial prompt inside the decoder
	tp.reset()
	feedTap(t, tp, b, "100> \n") // the interrupted prompt's remainder is swallowed through its newline
	feedTap(t, tp, b, "\x1b[32mHP: 9/10>\x1b[0m ")
	if err := tp.flushPrompt(context.Background(), b); err != nil {
		t.Fatal(err)
	}

	got := hubOutputs(t, hub, 2)
	want := []string{"You are in a fresh room.\n", "\x1b[32mHP: 9/10>\x1b[0m "}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wire output = %q, want %q (interrupted line/prompt resumed after reset)", got, want)
	}
}

func TestHeuristicClassifierRehearsalVerdicts(t *testing.T) {
	c := newHeuristicClassifier()
	cases := map[string]OutputClass{
		"You are in a lantern-lit alley.":   ClassPublicRoom,
		"  HP: 50/100>  ":                   ClassPublicRoom,
		"[Exits: north south]":              ClassPublicRoom,
		"":                                  ClassUnknown,
		"   ":                               ClassUnknown,
		"Bob waves.":                        ClassUnknown, // unclassified, not proven public
		"You are in a room. Bob waves.":     ClassUnknown, // anchored: a public prefix cannot carry more text
		"Bob tells you: hi":                 ClassPrivate,
		"Bob tells you: You are in a room.": ClassPrivate, // denylist wins over the allowlist
		"[Party] Bob: hi":                   ClassPrivate,
		"Password: ":                        ClassSecret,
		"Enter your secret, then press: ":   ClassSecret,
		"token mc_ingest_abc":               ClassSecret,
	}
	for in, want := range cases {
		if got := c(in, false); got != want {
			t.Errorf("classify(%q) = %d, want %d", in, got, want)
		}
	}
}

// TestQuickstartTapBlockMatchesSource keeps the copy-paste Go block in the
// generic bridge quickstart byte-identical to tap.go, so the documented
// pipeline is exactly what these tests exercise.
func TestQuickstartTapBlockMatchesSource(t *testing.T) {
	mdPath := filepath.Join("..", "..", "references", "bridge-quickstart.md")
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Skipf("quickstart not found next to the example (copied out of the skill?): %v", err)
	}
	src, err := os.ReadFile("tap.go")
	if err != nil {
		t.Fatal(err)
	}
	var blocks []string
	for _, part := range strings.Split(string(raw), "```go\n") {
		if i := strings.Index(part, "\n```"); i >= 0 {
			blocks = append(blocks, part[:i+1])
		}
	}
	found := false
	for _, blk := range blocks {
		if !strings.Contains(blk, "type tap struct") {
			continue
		}
		found = true
		if strings.TrimRight(blk, "\n") != strings.TrimRight(string(src), "\n") {
			t.Fatalf("bridge-quickstart.md ```go tap block differs from tap.go; update both (block %d bytes, source %d bytes)", len(blk), len(src))
		}
	}
	if !found {
		t.Fatal("bridge-quickstart.md has no ```go block containing the tap pipeline")
	}
}
