package mudcast

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizeUTF8Latin1(t *testing.T) {
	// Latin-1 "café" = 0x63 0x61 0x66 0xe9
	raw := []byte{0x63, 0x61, 0x66, 0xe9}
	got := NormalizeUTF8(raw, "latin1")
	if got != "café" {
		t.Fatalf("got %q, want %q", got, "café")
	}
	// ISO-8859-1 preserves 0x80..0x9F 1:1 as U+0080..U+009F.
	c1 := NormalizeUTF8([]byte{0x80, 0x93}, "iso-8859-1")
	if c1 != "\u0080\u0093" {
		t.Fatalf("iso-8859-1 got %q, want %q", c1, "\u0080\u0093")
	}
}

func TestNormalizeUTF8CP1252(t *testing.T) {
	raw := []byte{0x80, 0x85, 0x91, 0x92, 0x93, 0x94, 0x96, 0x97, 0x99, 0x9F, 0x81, 0x8D, 0x8F, 0x90, 0x9D}
	want := "€…‘’“”–—™Ÿ\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD"
	got := NormalizeUTF8(raw, "cp1252")
	if got != want {
		t.Fatalf("cp1252 got %q, want %q", got, want)
	}
	// Verify no byte in 0x80..0x9F ever produces a C1 control code (U+0080..U+009F).
	all := make([]byte, 32)
	for i := range all {
		all[i] = byte(0x80 + i)
	}
	mapped := NormalizeUTF8(all, "cp1252")
	for _, r := range mapped {
		if r >= 0x80 && r <= 0x9F {
			t.Fatalf("cp1252 emitted C1 control code U+%04X", r)
		}
	}
}

func TestNormalizeUTF8InvalidBytes(t *testing.T) {
	raw := []byte{'a', 0xff, 'b'}
	got := NormalizeUTF8(raw, "utf-8")
	if got != "a\uFFFDb" {
		t.Fatalf("got %q, want %q", got, "a\uFFFDb")
	}
}

func TestFrameEffectivePaneAndJSON(t *testing.T) {
	f := Frame{
		Seq:  42,
		DtMS: 120,
		Code: CodeOutput,
		Data: json.RawMessage(`"You slash the guard!"`),
	}
	if f.EffectivePane() != DefaultPane {
		t.Fatalf("got %q, want %q", f.EffectivePane(), DefaultPane)
	}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var rt Frame
	if err := json.Unmarshal(b, &rt); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rt.Seq != 42 || rt.DtMS != 120 || rt.Code != CodeOutput {
		t.Fatalf("roundtrip mismatch: %+v", rt)
	}
}

func TestStatusPayloadDelayPresence(t *testing.T) {
	// Regression (mc-timeline L27): an explicit delay of zero must reach the
	// wire; an unset delay must stay omitted ("unchanged").
	cases := []struct {
		name string
		in   StatusPayload
		want string
	}{
		{"mask only", StatusPayload{Mask: MaskMap}, `{"mask":"map"}`},
		{"explicit zero via helper", DelayPayload(0), `{"delay_sec":0}`},
		{"explicit zero via flag", StatusPayload{DelaySec: 0, DelaySecSet: true}, `{"delay_sec":0}`},
		{"nonzero without flag (compat)", StatusPayload{DelaySec: 30}, `{"delay_sec":30}`},
		{"mask and zero", StatusPayload{Mask: MaskNone, DelaySecSet: true}, `{"mask":"none","delay_sec":0}`},
	}
	for _, tc := range cases {
		b, err := json.Marshal(tc.in)
		if err != nil {
			t.Fatalf("%s: marshal: %v", tc.name, err)
		}
		if string(b) != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, b, tc.want)
		}
	}
	// Unmarshal records presence, including explicit zero.
	var z StatusPayload
	if err := json.Unmarshal([]byte(`{"delay_sec":0}`), &z); err != nil {
		t.Fatal(err)
	}
	if !z.DelaySecSet || z.DelaySec != 0 {
		t.Fatalf("explicit zero decoded as %+v", z)
	}
	var u StatusPayload
	if err := json.Unmarshal([]byte(`{"mask":"map"}`), &u); err != nil {
		t.Fatal(err)
	}
	if u.DelaySecSet {
		t.Fatalf("absent delay decoded as set: %+v", u)
	}
	// Roundtrip of explicit zero stays explicit.
	b, _ := json.Marshal(z)
	if !strings.Contains(string(b), `"delay_sec":0`) {
		t.Fatalf("roundtrip lost explicit zero: %s", b)
	}
}
