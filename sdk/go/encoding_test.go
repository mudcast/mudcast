package mudcast

import (
	"testing"
	"unicode/utf8"
)

func TestNormalizeUTF8InvalidBytePerByteReplacement(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"consecutive invalid bytes", []byte{0xff, 0xfe}, "\uFFFD\uFFFD"},
		{"truncated three byte then ascii", []byte{0xe2, 0x82, 'A'}, "\uFFFD\uFFFD" + "A"},
		{"overlong encoding", []byte{0xc0, 0x80}, "\uFFFD\uFFFD"},
		{"surrogate encoding", []byte{0xed, 0xa0, 0x80}, "\uFFFD\uFFFD\uFFFD"},
		{"partial rune alone", []byte{0xc3}, "\uFFFD"},
		{"mixed valid and invalid", []byte("Caf"), "Caf"},
	}
	cases[5].raw = append([]byte("Caf"), 0xc3, ' ', 0xc3, 0xa9)
	cases[5].want = "Caf\uFFFD é"
	for _, tc := range cases {
		if got := NormalizeUTF8(tc.raw, "utf-8"); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
		if got := NormalizeUTF8(tc.raw, ""); got != tc.want {
			t.Errorf("%s default encoding: got %q, want %q", tc.name, got, tc.want)
		}
	}
	// Cross-check against Go's canonical utf8.DecodeRune replacement behavior.
	inputs := [][]byte{
		[]byte("\xc3\xa9\xe2\x82\xac\xf0\x9f\x99\x82"),
		{0xf0, 0x9f, 0x92}, {0xe2, 0x28, 0xa1}, {0x80, 0xbf, 0xfe, 0xff, 'z'},
	}
	for _, raw := range inputs {
		var sb []rune
		for i := 0; i < len(raw); {
			r, size := utf8.DecodeRune(raw[i:])
			sb = append(sb, r)
			i += size
		}
		if got := NormalizeUTF8(raw, "utf-8"); got != string(sb) {
			t.Errorf("NormalizeUTF8(%x) = %q, want %q (DecodeRune reference)", raw, got, string(sb))
		}
	}
}

func TestNormalizeUTF8SingleByteSourceSplitBoundaries(t *testing.T) {
	cases := []struct {
		enc  string
		raw  []byte
		want string
	}{
		{"latin1", []byte("Caf\xe9 \xa3\xf1\n"), "Café £ñ\n"},
		{" ISO-8859-1 ", []byte{0x80, 0x93, 0xe9}, "\u0080\u0093é"},
		{"cp1252", []byte{0x93, 0x48, 0x69, 0x94, ' ', 0xe9, 0x80, 0x81}, "“Hi” é€\uFFFD"},
		{"Windows-1252", []byte{0x91, 0x92, 0x96, 0x9f}, "‘’–Ÿ"},
	}
	for _, tc := range cases {
		whole := NormalizeUTF8(tc.raw, tc.enc)
		if whole != tc.want {
			t.Fatalf("NormalizeUTF8(%q, %q) = %q, want %q", tc.raw, tc.enc, whole, tc.want)
		}
		for i := 0; i <= len(tc.raw); i++ {
			left := NormalizeUTF8(tc.raw[:i], tc.enc)
			right := NormalizeUTF8(tc.raw[i:], tc.enc)
			if left+right != whole {
				t.Errorf("%q split at %d: %q + %q != %q", tc.enc, i, left, right, whole)
			}
		}
		var byteByByte string
		for _, b := range tc.raw {
			byteByByte += NormalizeUTF8([]byte{b}, tc.enc)
		}
		if byteByByte != whole {
			t.Errorf("%q one-byte chunks concatenated = %q, want %q", tc.enc, byteByByte, whole)
		}
	}
}

func TestNormalizeUTF8UTF8SplitBoundaries(t *testing.T) {
	raw := []byte("Café €🙂\n")
	// Without carry-over, splitting a multi-byte rune across calls yields one
	// U+FFFD per undecodable byte — the documented stateless contract.
	cut := 4 // inside 'é' (0xC3 0xA9)
	if got := NormalizeUTF8(raw[:cut], "utf-8") + NormalizeUTF8(raw[cut:], "utf-8"); got != "Caf\uFFFD\uFFFD €🙂\n" {
		t.Fatalf("mid-rune split without carry = %q", got)
	}
	// Caller carry-over using utf8.FullRune reassembles split runes for any chunk size.
	for size := 1; size <= len(raw); size++ {
		var joined string
		var pending []byte
		for i := 0; i < len(raw); i += size {
			end := min(i+size, len(raw))
			chunk := append(pending, raw[i:end]...)
			complete, rest := utf8PrefixForTest(chunk)
			pending = rest
			joined += NormalizeUTF8(complete, "utf-8")
		}
		joined += NormalizeUTF8(pending, "utf-8")
		if joined != string(raw) {
			t.Errorf("chunk size %d with FullRune carry = %q, want %q", size, joined, string(raw))
		}
	}
}

func utf8PrefixForTest(b []byte) (complete, pending []byte) {
	for i := 0; i < len(b); {
		if !utf8.FullRune(b[i:]) {
			return b[:i], b[i:]
		}
		_, n := utf8.DecodeRune(b[i:])
		i += n
	}
	return b, nil
}
