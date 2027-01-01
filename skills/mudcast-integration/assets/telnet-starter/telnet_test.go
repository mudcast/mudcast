package telnetstarter

import (
	"bytes"
	"testing"
)

func bytesSplit(b []byte, size int) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		n := size
		if len(b) < n {
			n = len(b)
		}
		out = append(out, b[:n])
		b = b[n:]
	}
	return out
}

func feedAll(d *Decoder, chunks ...[]byte) Result {
	var merged Result
	for _, c := range chunks {
		r := d.Feed(c)
		merged.Data = append(merged.Data, r.Data...)
		merged.Reply = append(merged.Reply, r.Reply...)
		merged.DroppedLine = merged.DroppedLine || r.DroppedLine
		merged.Lost = r.Lost
		merged.Paused = r.Paused
	}
	return merged
}

func TestIACSubnegAndEscapedIACSplitOneByteAtATime(t *testing.T) {
	raw := []byte("Hello ")
	raw = append(raw, iac, iac) // escaped literal 0xFF in terminal stream
	raw = append(raw, []byte(" world\r\n")...)
	raw = append(raw, iac, sb, 201, 'x', iac, iac, 'y', iac, se) // GMCP SB with escaped IAC inside
	raw = append(raw, []byte("Next\n")...)

	got := feedAll(NewDecoder(), bytesSplit(raw, 1)...).Data
	want := append([]byte("Hello "), iac)
	want = append(want, []byte(" world\r\nNext\n")...)
	if !bytes.Equal(got, want) {
		t.Fatalf("Data = %q, want %q", got, want)
	}
	if n := bytes.Count(got, []byte{iac}); n != 1 {
		t.Fatalf("expected exactly one literal 0xFF byte, got %d in %q", n, got)
	}
}

func TestEverySplitPointOfTelnetSequence(t *testing.T) {
	seq := []byte("Prompt> ")
	seq = append(seq, iac, will, optEcho) // drops partial "Prompt> " fragment
	seq = append(seq, []byte("password")...)
	seq = append(seq, iac, wont, optEcho, '\r', '\n')
	seq = append(seq, []byte("Public room\r\n")...)

	for cut := 0; cut <= len(seq); cut++ {
		d := NewDecoder()
		r1 := d.Feed(seq[:cut])
		r2 := d.Feed(seq[cut:])
		got := append(append([]byte(nil), r1.Data...), r2.Data...)
		if string(got) != "Public room\r\n" {
			t.Fatalf("cut=%d got %q, want %q", cut, got, "Public room\r\n")
		}
	}
}

func TestECHOPauseDropsPasswordAndResumesAtLineBoundary(t *testing.T) {
	d := NewDecoder()
	if r := d.Feed([]byte("user: wren\r\n")); string(r.Data) != "user: wren\r\n" {
		t.Fatalf("r.Data = %q", r.Data)
	}
	if r := d.Feed([]byte{iac, will, optEcho}); !r.Paused || len(r.Data) != 0 {
		t.Fatalf("WILL ECHO result = %+v", r)
	}
	if r := d.Feed([]byte("s3cr3t")); len(r.Data) != 0 {
		t.Fatalf("password bytes captured during ECHO: %q", r.Data)
	}
	// Bytes before WONT ECHO are swallowed; bytes after WONT ECHO resume at once.
	rAfter := feedAll(d,
		[]byte("tail"),
		[]byte{iac, wont, optEcho},
		[]byte("Welcome back\r\n"),
	)
	if rAfter.Paused || string(rAfter.Data) != "Welcome back\r\n" {
		t.Fatalf("post-ECHO result = %+v, want clean Welcome back line", rAfter)
	}

	// Clean WILL/WONT ECHO cycle with no partial text must not drop the next line.
	d2 := NewDecoder()
	_ = d2.Feed([]byte("line1\n"))
	_ = d2.Feed([]byte{iac, will, optEcho})
	_ = d2.Feed([]byte{iac, wont, optEcho})
	if got := d2.Feed([]byte("line2\n")).Data; string(got) != "line2\n" {
		t.Fatalf("clean ECHO cycle dropped next public line: %q", got)
	}
}

func TestMCCPDeclinedAndCompressionLostFailsClosed(t *testing.T) {
	d := NewDecoder()
	feed := []byte{iac, doCmd, optMCCP2, iac, will, optMCCP2, iac, doCmd, optMCCP3, iac, will, optMCCP1}
	r := d.Feed(feed)
	wantReply := []byte{
		iac, dont, optMCCP2,
		iac, wont, optMCCP2,
		iac, dont, optMCCP3,
		iac, wont, optMCCP1,
	}
	if !bytes.Equal(r.Reply, wantReply) || len(r.Data) != 0 || r.Lost {
		t.Fatalf("decline reply = %v, want %v (data=%q lost=%t)", r.Reply, wantReply, r.Data, r.Lost)
	}

	// Non-MCCP negotiation generates no replies from this minimal starter.
	if rNon := d.Feed([]byte{iac, doCmd, 3, iac, will, 3}); len(rNon.Reply) != 0 {
		t.Fatalf("unexpected reply to non-MCCP: %v", rNon.Reply)
	}

	// Server ignores refusal and starts MCCP2 subnegotiation: fail closed, sticky.
	rComp := d.Feed([]byte{iac, sb, optMCCP2, iac, se, 0x78, 0x9c, iac, iac, 0xff})
	if !rComp.Lost || len(rComp.Data) != 0 {
		t.Fatalf("MCCP SB did not trip Lost: %+v", rComp)
	}
	if rAfter := d.Feed([]byte("plain text after compression\n")); !rAfter.Lost || len(rAfter.Data) != 0 {
		t.Fatalf("decoder resumed emitting after Lost: %+v", rAfter)
	}

	// Malformed SB (IAC followed by neither SE nor IAC) also fails closed.
	d3 := NewDecoder()
	if rBad := d3.Feed([]byte{iac, sb, 201, 'a', iac, 0x42, 'b', '\n'}); !rBad.Lost || len(rBad.Data) != 0 {
		t.Fatalf("malformed SB did not fail closed: %+v", rBad)
	}
}

func TestPromptFlushGAEOROverflowAndDiscardLine(t *testing.T) {
	d := NewDecoder()
	if r := d.Feed(append([]byte("HP: 50> "), iac, ga)); string(r.Data) != "HP: 50> " {
		t.Fatalf("GA prompt = %q", r.Data)
	}
	if r := d.Feed(append([]byte("EP: 9> "), iac, eor)); string(r.Data) != "EP: 9> " {
		t.Fatalf("EOR prompt = %q", r.Data)
	}
	if got := d.Feed([]byte("Prompt: ")).Data; len(got) != 0 {
		t.Fatalf("partial prompt flushed early: %q", got)
	}
	if got := d.FlushPrompt(); string(got) != "Prompt: " {
		t.Fatalf("FlushPrompt = %q", got)
	}
	if got := d.FlushPrompt(); len(got) != 0 {
		t.Fatalf("second FlushPrompt duplicated bytes: %q", got)
	}

	small := NewDecoder()
	small.maxLine = 8
	rOver := small.Feed([]byte("1234567890abcdef\nok\n"))
	if !rOver.DroppedLine || string(rOver.Data) != "ok\n" {
		t.Fatalf("overlong line handling = %+v", rOver)
	}

	dDisc := NewDecoder()
	_ = dDisc.Feed([]byte("unfinished "))
	dDisc.DiscardLine()
	if got := dDisc.Feed([]byte("tail\nnext\n")).Data; string(got) != "next\n" {
		t.Fatalf("DiscardLine remainder = %q, want next\\n", got)
	}
}

func TestCompleteUTF8PrefixAcrossChunks(t *testing.T) {
	full := []byte("caf\u00e9")
	first := full[:4] // "caf" + 0xC3 (first byte of multi-byte 'é')
	second := full[4:]
	c1, p1 := CompleteUTF8Prefix(first)
	if string(c1) != "caf" || !bytes.Equal(p1, []byte{0xC3}) {
		t.Fatalf("c1=%q p1=%v", c1, p1)
	}
	combined := append(append([]byte(nil), p1...), second...)
	c2, p2 := CompleteUTF8Prefix(combined)
	if string(c2) != "\u00e9" || len(p2) != 0 {
		t.Fatalf("c2=%q p2=%v", c2, p2)
	}
}

func TestPlainTextRemovesStylingSoKeywordsCannotBeSplit(t *testing.T) {
	cases := []struct {
		name string
		in   string
		text string
		ok   bool
	}{
		{"plain", "Bob tells you: hi", "Bob tells you: hi", true},
		{"sgr inside keyword", "Bob te\x1b[0mlls you: hi", "Bob tells you: hi", true},
		{"sgr with params inside keyword", "Bo\x1b[38;5;196mb te\x1b[1;33mlls you: hi", "Bob tells you: hi", true},
		{"truecolor and reverse", "\x1b[38;2;10;20;30mA \x1b[7mroom\x1b[0m.", "A room.", true},
		{"zero-width inside keyword", "Bob te\u200blls you: hi", "Bob tells you: hi", true},
		{"soft hyphen and arabic number sign", "Pass\u00adword: se\u206dcret", "Password: secret", true},
		{"bidi isolates around prompt", "\u202ehm:x\u202c \u2066Password:\u2069 ", "hm:x Password: ", true},
		{"8-bit CSI as code point", "Bob te\u009b0mlls you: hi", "Bob tells you: hi", true},
		{"8-bit OSC title then text", "\u009d0;title\u009cBob tells you", "Bob tells you", false},
		{"non-sgr CSI (cursor) and ESC 7", "a\x1b[2Jb\x1b7c\x1b8d", "abcd", true},
		{"esc ( B charset", "\x1b(BHello", "Hello", true},
		{"c0 controls dropped, tab and newline kept", "a\x00b\x07c\rd\te\nf", "abcd\te\nf", true},
		{"c1 controls dropped", "a\u0085b\u009cc", "abc", true},
		{"osc bel terminated", "You are in a room.\x1b]0;title\x07", "You are in a room.", false},
		{"osc st terminated (hyperlink)", "You are in \x1b]8;;http://x\x1b\\a room\x1b]8;;\x1b\\.", "You are in a room.", false},
		{"dcs and apc payloads", "a\x1bPq;...\x1b\\b\x1b_secret\x1b\\c", "abc", false},
		{"unterminated csi", "You are in a room.\x1b[1;", "You are in a room.", false},
		{"csi cut by newline", "line\x1b[1;\nnext", "line\nnext", false},
		{"unterminated osc swallows rest", "You are in a room.\x1b]0;hidden", "You are in a room.", false},
		{"osc aborted by other esc", "\x1b]0;hidden\x1b[0mtext", "text", false},
		{"lone esc", "abc\x1b", "abc", false},
		{"esc then newline is malformed and keeps the newline", "abc\x1b\nnext", "abc\nnext", false},
		{"esc final only", "abc\x1b", "abc", false},
		{"invalid utf8 dropped", "caf\xe9", "caf", true},
		{"legit replacement char kept", "caf\uFFFD", "caf\uFFFD", true},
		{"empty", "", "", true},
		{"sgr only", "\x1b[0m\n", "\n", true},
	}
	for _, tc := range cases {
		text, ok := PlainText(tc.in)
		if text != tc.text || ok != tc.ok {
			t.Errorf("%s: PlainText = (%q, %t), want (%q, %t)", tc.name, text, ok, tc.text, tc.ok)
		}
	}
}

func TestFoldForMatchNormalizesCaseAndWhitespace(t *testing.T) {
	cases := map[string]string{
		"  Bob   tells\t\tyou: hi \n": "bob tells you: hi",
		"\x1b[1mPass\x1b[0mword: ":    "password:",
		"HP: 50/100> ":                "hp: 50/100>",
		"Bob\u00a0tells you":          "bob tells you",
		"":                            "",
		"   ":                         "",
	}
	for in, want := range cases {
		if got := FoldForMatch(PlainTextOk(t, in)); got != want {
			t.Errorf("FoldForMatch(%q) = %q, want %q", in, got, want)
		}
	}
}

// PlainTextOk fails the test when the plain copy is malformed.
func PlainTextOk(t *testing.T, in string) string {
	t.Helper()
	text, ok := PlainText(in)
	if !ok {
		t.Fatalf("PlainText(%q) reported malformed", in)
	}
	return text
}
