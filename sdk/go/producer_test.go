package mudcast

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// fakeHub welcomes a producer, then passes each frame to reply.
func fakeHub(t *testing.T, lastSeq uint64, reply func(Frame) any) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		var hello IngestEnvelope
		if wsjson.Read(r.Context(), c, &hello) != nil {
			return
		}
		_ = wsjson.Write(r.Context(), c, WelcomeMessage{Type: "welcome", LastSeq: lastSeq})
		for {
			var env IngestEnvelope
			if wsjson.Read(r.Context(), c, &env) != nil {
				return
			}
			if env.Frame != nil {
				if v := reply(*env.Frame); v != nil {
					_ = wsjson.Write(r.Context(), c, v)
				}
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func dial(t *testing.T, url string) *Producer {
	t.Helper()
	p, err := DialWS(context.Background(), url, StreamMeta{StreamID: "s"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background(), "") })
	return p
}

func TestEmitPanicRequiresMatchingAck(t *testing.T) {
	for name, tc := range map[string]struct {
		offset uint64
		reply  bool
		ok     bool
	}{"ack": {0, true, true}, "wrong seq": {1, true, false}, "silent": {0, false, false}} {
		t.Run(name, func(t *testing.T) {
			p := dial(t, fakeHub(t, 0, func(f Frame) any {
				if !tc.reply || f.Code != CodePanic {
					return nil
				}
				return AckMessage{Type: "ack", Code: CodePanic, Seq: f.Seq + tc.offset}
			}))
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			err := p.EmitPanic(ctx, "x")
			if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, ErrPanicUnconfirmed)) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestAsyncErrorAndResumeCursor(t *testing.T) {
	got := make(chan uint64, 4)
	url := fakeHub(t, 41, func(f Frame) any {
		if f.Code != CodePanic {
			return nil
		}
		got <- f.Seq
		return WatchEnvelope{Type: "error", Error: &ErrorMessage{Code: "ingest_error", Seq: f.Seq}}
	})
	p := dial(t, url)
	err := p.EmitPanic(context.Background(), "x")
	if !errors.Is(err, ErrPanicUnconfirmed) || p.Err() == nil {
		t.Fatalf("err = %v, Err = %v", err, p.Err())
	}
	if seq := <-got; seq != 42 {
		t.Fatalf("seq = %d, want 42", seq)
	}
}

func TestCredentialsRequireTLS(t *testing.T) {
	ctx := context.Background()
	_, err := DialWSWithToken(ctx, "ws://hub.example/v1/ingest", "tok", StreamMeta{StreamID: "s"})
	if !errors.Is(err, ErrInsecureTransport) {
		t.Fatalf("dial: %v", err)
	}
	_, err = PostBatchWithOptions(ctx, nil, "http://hub.example/v1/ingest/batch", BatchRequest{}, BatchOptions{BearerToken: "tok"})
	if !errors.Is(err, ErrInsecureTransport) {
		t.Fatalf("batch: %v", err)
	}
	if _, err := PollDeviceToken(ctx, nil, "http://hub.example", "code"); !errors.Is(err, ErrInsecureTransport) {
		t.Fatalf("poll: %v", err)
	}
	for _, u := range []string{"ws://127.0.0.1:1", "http://[::1]:1", "http://localhost", "wss://hub.example"} {
		if err := requireSecureURL(u); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
	}
}

// welcomeHub replies with the given welcome, then forwards frames to reply.
func welcomeHub(t *testing.T, welcome WelcomeMessage, reply func(Frame)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		var hello IngestEnvelope
		if wsjson.Read(r.Context(), c, &hello) != nil {
			return
		}
		_ = wsjson.Write(r.Context(), c, welcome)
		for {
			var env IngestEnvelope
			if wsjson.Read(r.Context(), c, &env) != nil {
				return
			}
			if env.Frame != nil && reply != nil {
				reply(*env.Frame)
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func TestEmitDelayZeroReachesWire(t *testing.T) {
	got := make(chan string, 1)
	p := dial(t, fakeHub(t, 0, func(f Frame) any {
		if f.Code == CodeStatus {
			got <- string(f.Data)
		}
		return nil
	}))
	if err := p.EmitDelay(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if data := <-got; !strings.Contains(data, `"delay_sec":0`) {
		t.Fatalf("status data = %s, want explicit delay_sec:0", data)
	}
	if err := p.EmitDelay(context.Background(), -1); err == nil {
		t.Fatal("negative delay accepted")
	}
}

func TestWelcomeProtocolMismatchRejected(t *testing.T) {
	url := welcomeHub(t, WelcomeMessage{Type: "welcome", Protocol: "mcsp/9.9"}, nil)
	if _, err := DialWS(context.Background(), url, StreamMeta{StreamID: "s"}); err == nil ||
		!strings.Contains(err.Error(), "mcsp/9.9") {
		t.Fatalf("dial err = %v, want unsupported protocol rejection", err)
	}
}

func TestResumeFoldsLastSeqByPane(t *testing.T) {
	// v0.2 hubs send last_seq; a hub sending only last_seq_by_pane must still
	// resume the single session cursor above every pane high-water mark.
	seqs := make(chan uint64, 1)
	url := welcomeHub(t, WelcomeMessage{
		Type: "welcome", Protocol: ProtocolVersion,
		LastSeqByPane: map[string]uint64{"main": 7, "hud": 9},
	}, func(f Frame) { seqs <- f.Seq })
	p := dial(t, url)
	if err := p.EmitOutput(context.Background(), []byte("ok"), "hud"); err != nil {
		t.Fatal(err)
	}
	if seq := <-seqs; seq != 10 {
		t.Fatalf("first seq after resume = %d, want 10", seq)
	}
}
