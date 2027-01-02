package mudcast

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type wireCaptureHub struct {
	url      string
	rawHello chan []byte
	rawFrame chan []byte
}

func newWireCaptureHub(t *testing.T) *wireCaptureHub {
	t.Helper()
	h := &wireCaptureHub{
		rawHello: make(chan []byte, 1),
		rawFrame: make(chan []byte, 1024),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		if _, raw, err := c.Read(ctx); err != nil {
			return
		} else {
			h.rawHello <- raw
		}
		if err := wsjson.Write(ctx, c, WelcomeMessage{
			Type: "welcome", Protocol: ProtocolVersion, StreamID: "enc-test",
			HeartbeatSec: 60,
		}); err != nil {
			return
		}
		for {
			_, msg, err := c.Read(ctx)
			if err != nil {
				return
			}
			h.rawFrame <- msg
		}
	}))
	t.Cleanup(srv.Close)
	h.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	return h
}

func readWireOutput(t *testing.T, ch <-chan []byte) (Frame, string, []byte) {
	t.Helper()
	select {
	case raw := <-ch:
		if !utf8.Valid(raw) || !json.Valid(raw) {
			t.Fatalf("wire frame is not valid UTF-8 JSON: %q", raw)
		}
		var env IngestEnvelope
		if err := json.Unmarshal(raw, &env); err != nil || env.Frame == nil || env.Type != "frame" {
			t.Fatalf("wire envelope invalid: err=%v raw=%s", err, raw)
		}
		var s string
		if err := json.Unmarshal(env.Frame.Data, &s); err != nil {
			t.Fatalf("frame data is not a JSON string: %s (%v)", env.Frame.Data, err)
		}
		if !utf8.ValidString(s) {
			t.Fatalf("decoded frame string is not valid UTF-8: %q", s)
		}
		return *env.Frame, s, raw
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for output frame on loopback hub")
		return Frame{}, "", nil
	}
}

func TestEmitOutputMetadataVsWireUTF8(t *testing.T) {
	cases := []struct {
		name  string
		enc   string
		raw   []byte
		want  string
		runes bool // true when splits are restricted to UTF-8 rune starts
	}{
		{"latin1", "latin1", []byte("Caf\xe9 \xa3\xf1!\n"), "Café £ñ!\n", false},
		{"latin1 alias", "ISO-8859-1", []byte{0x50, 0xe9, 0x80}, "Pé\u0080", false},
		{"cp1252", "cp1252", []byte{0x93, 'H', 'i', 0x94, ' ', 0xe9, 0x80, '\n'}, "“Hi” é€\n", false},
		{"cp1252 alias and undefined byte", "Windows-1252", []byte{0x91, 0x81, 0xe9}, "‘\uFFFDé", false},
		{"utf-8", "utf-8", []byte("Café €🙂\n"), "Café €🙂\n", true},
		{"empty defaults to utf-8", "", []byte("é€🙂"), "é€🙂", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hub := newWireCaptureHub(t)
			ctx := context.Background()
			p, err := DialWS(ctx, hub.url, StreamMeta{
				StreamID: "enc-test", Title: "enc",
				Term: TermConfig{Cols: 80, Rows: 24, SourceEncoding: tc.enc},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Close(context.Background(), "") })
			var rawHello []byte
			select {
			case rawHello = <-hub.rawHello:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for hello")
			}
			if !utf8.Valid(rawHello) || !json.Valid(rawHello) {
				t.Fatalf("hello not UTF-8 JSON: %q", rawHello)
			}
			var helloEnv IngestEnvelope
			if err := json.Unmarshal(rawHello, &helloEnv); err != nil || helloEnv.Hello == nil {
				t.Fatalf("hello envelope: err=%v raw=%s", err, rawHello)
			}
			if got := helloEnv.Hello.Meta.Term.SourceEncoding; got != tc.enc {
				t.Fatalf("hello source_encoding = %q, want declared %q", got, tc.enc)
			}
			if tc.enc != "" && !bytes.Contains(rawHello, []byte(`"source_encoding":"`+tc.enc+`"`)) {
				t.Fatalf("wire hello missing literal source_encoding %q: %s", tc.enc, rawHello)
			}

			wantSeq := uint64(1)
			emitPair := func(left, right []byte, pane string) {
				t.Helper()
				if err := p.EmitOutput(ctx, left, pane); err != nil {
					t.Fatal(err)
				}
				if err := p.EmitOutput(ctx, right, pane); err != nil {
					t.Fatal(err)
				}
				f1, s1, r1 := readWireOutput(t, hub.rawFrame)
				f2, s2, r2 := readWireOutput(t, hub.rawFrame)
				for i, f := range []Frame{f1, f2} {
					if f.Code != CodeOutput || f.Pane != pane || f.Seq != wantSeq {
						t.Fatalf("frame %d meta = %+v, want code=o pane=%q seq=%d", i, f, pane, wantSeq)
					}
					wantSeq++
				}
				if s1+s2 != tc.want {
					t.Fatalf("concatenated wire data = %q, want %q (halves %q, %q raw %s / %s)", s1+s2, tc.want, s1, s2, r1, r2)
				}
			}
			for i := 1; i < len(tc.raw); i++ {
				if tc.runes && !utf8.RuneStart(tc.raw[i]) {
					continue
				}
				pane := ""
				if i%2 == 1 {
					pane = "hud"
				}
				emitPair(tc.raw[:i], tc.raw[i:], pane)
			}
			// Whole buffer also normalizes once without touching metadata.
			if err := p.EmitOutput(ctx, tc.raw, ""); err != nil {
				t.Fatal(err)
			}
			f, s, _ := readWireOutput(t, hub.rawFrame)
			if s != tc.want || f.EffectivePane() != DefaultPane {
				t.Fatalf("whole emit got %q pane %q, want %q", s, f.EffectivePane(), tc.want)
			}
			if p.meta.Term.SourceEncoding != tc.enc {
				t.Fatalf("producer meta source_encoding mutated to %q", p.meta.Term.SourceEncoding)
			}
		})
	}
}

// Pins the documented contract from spec 6.1 / EmitOutput docs so accidental
// changes to normalization semantics are caught.
func TestEmitOutputDoubleEncodingAndPartialRuneContract(t *testing.T) {
	hub := newWireCaptureHub(t)
	ctx := context.Background()
	p, err := DialWS(ctx, hub.url, StreamMeta{
		StreamID: "enc-test", Term: TermConfig{SourceEncoding: "latin1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background(), "") })
	<-hub.rawHello

	// EmitOutput expects RAW latin1 bytes: 0xE9 becomes UTF-8 "é".
	if err := p.EmitOutput(ctx, []byte{0xe9}, ""); err != nil {
		t.Fatal(err)
	}
	if _, s, _ := readWireOutput(t, hub.rawFrame); s != "é" {
		t.Fatalf("raw latin1 0xE9 -> %q, want é", s)
	}
	// Pre-converted UTF-8 bytes passed as latin1 double-encode (documented pitfall).
	if err := p.EmitOutput(ctx, []byte("é"), ""); err != nil {
		t.Fatal(err)
	}
	if _, s, _ := readWireOutput(t, hub.rawFrame); s != "Ã©" {
		t.Fatalf("pre-converted UTF-8 under latin1 = %q, want documented mojibake Ã©", s)
	}
}

func TestEmitOutputUTF8SplitRuneWithoutCarryOnWire(t *testing.T) {
	hub := newWireCaptureHub(t)
	ctx := context.Background()
	p, err := DialWS(ctx, hub.url, StreamMeta{
		StreamID: "enc-test", Term: TermConfig{SourceEncoding: "utf-8"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background(), "") })
	<-hub.rawHello

	for _, b := range [][]byte{{'C', 'a', 'f', 0xc3}, {0xa9}, {0xc3, 0xa9}} {
		if err := p.EmitOutput(ctx, b, ""); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []string{"Caf\uFFFD", "\uFFFD", "é"} {
		f, got, _ := readWireOutput(t, hub.rawFrame)
		if got != want || f.Seq != uint64(i+1) {
			t.Fatalf("frame %d = %q (seq %d), want %q (seq %d)", i, got, f.Seq, want, i+1)
		}
	}
}
