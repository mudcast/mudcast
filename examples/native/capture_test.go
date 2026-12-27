package native

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

type record struct{ events []string }

func (r *record) EmitOutput(_ context.Context, b []byte, _ string) error {
	r.events = append(r.events, string(b))
	return nil
}
func (r *record) EmitGMCP(_ context.Context, p string, _ any, _ string) error {
	r.events = append(r.events, p)
	return nil
}
func (r *record) EmitAgentTrace(_ context.Context, a mudcast.AgentTracePayload, _ string) error {
	r.events = append(r.events, a.Choice)
	return nil
}
func TestCapture(t *testing.T) {
	ctx := context.Background()
	r := new(record)
	c := Capture{Producer: r, Consented: true}
	c.Output(ctx, PublicRoom, "login")
	c.Playing = true
	for _, k := range []Class{Unknown, Private, Party, Staff, Secret, Class(99)} {
		c.Output(ctx, k, "hidden")
	}
	c.Output(ctx, PublicRoom, "square")
	c.Vitals(ctx, 20, 50)
	c.Decision(ctx, 1, "look")
	c.ShareVitals = true
	c.ShareDecisions = true
	c.Decision(ctx, 2, "tell friend secret")
	c.Decision(ctx, 3, "rest")
	c.Vitals(ctx, 20, 50)
	c.Blackout = true
	c.Output(ctx, PublicCombat, "hidden")
	c.Decision(ctx, 4, "look")
	c.Vitals(ctx, 5, 50)
	if got := fmt.Sprint(r.events); got != "[square rest Char.Vitals]" {
		t.Fatal(got)
	}
}

// Byte-level regression (mc-timeline L26): synthetic private sentinels must
// never appear in serialized wire bytes, across a disconnect/reconnect.
func TestCaptureSentinelNeverOnWireAcrossReconnect(t *testing.T) {
	ctx := context.Background()
	sentinel := "SYNTHETIC-PRIVATE-SENTINEL-9c1e"
	var mu sync.Mutex
	var raw [][]byte
	var seqs []uint64
	var serverMax uint64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_, helloRaw, err := c.Read(r.Context())
		if err != nil {
			return
		}
		var helloEnv mudcast.IngestEnvelope
		if json.Unmarshal(helloRaw, &helloEnv) != nil || helloEnv.Hello == nil {
			return
		}
		mu.Lock()
		serverMax = max(serverMax, helloEnv.Hello.ResumeFromSeq)
		last := serverMax
		mu.Unlock()
		_ = wsjson.Write(r.Context(), c, mudcast.WelcomeMessage{Type: "welcome", Protocol: mudcast.ProtocolVersion, LastSeq: last})
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			mu.Lock()
			raw = append(raw, append([]byte(nil), data...))
			var env mudcast.IngestEnvelope
			if json.Unmarshal(data, &env) == nil && env.Frame != nil {
				seqs = append(seqs, env.Frame.Seq)
				serverMax = max(serverMax, env.Frame.Seq)
			}
			mu.Unlock()
		}
	}))
	defer srv.Close()
	l := &Link{IngestURL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ingest", Meta: Metadata("wire", "sess-wire", "t", "c", 0)}
	attempts := func(cap Capture) {
		for _, k := range []Class{Unknown, Private, Party, Staff, Secret, Class(99)} {
			cap.Output(ctx, k, sentinel)
		}
		cap.Decision(ctx, 1, sentinel)
		cap.Output(ctx, PublicRoom, "public square\n")
	}
	if err := l.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	attempts(Capture{Producer: l.Producer, Playing: true, Consented: true, ShareDecisions: true})
	if err := l.Connect(ctx); err != nil { // disconnect + reconnect, same session
		t.Fatal(err)
	}
	defer l.Producer.Close(ctx, "")
	cap2 := Capture{Producer: l.Producer, Playing: true, Consented: true, ShareDecisions: true, Blackout: true}
	cap2.Output(ctx, PublicCombat, sentinel)
	cap2.Decision(ctx, 2, "look")
	cap2.Blackout = false
	attempts(cap2)
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		joined := ""
		for _, b := range raw {
			joined += string(b)
		}
		n := strings.Count(joined, "public square")
		mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d public lines reached the wire", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	joined := ""
	for _, b := range raw {
		joined += string(b)
	}
	if strings.Contains(joined, sentinel) {
		t.Fatalf("sentinel leaked into serialized wire bytes (%d messages)", len(raw))
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] <= seqs[i-1] {
			t.Fatalf("seq not strictly increasing across reconnect: %v", seqs)
		}
	}
}
