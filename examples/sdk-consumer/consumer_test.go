package main

// Standalone-module consumer tests: this module imports sdk/go only
// (replace => ../../sdk/go), with a synthetic fake hub. No root-module
// or internal/ packages are involved. The fake hub records transport
// credentials without verifying them; signature verification lives in
// the real hub.

import (
	"context"
	"encoding/json"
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

type fakeHub struct {
	mu        sync.Mutex
	auth      []string
	kids      []string
	frames    []mudcast.Frame
	batchAuth string
	batchKid  string
	srv       *httptest.Server
}

func newFakeHub(t *testing.T) *fakeHub {
	t.Helper()
	h := &fakeHub{}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/ingest/batch" {
			var req mudcast.BatchRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			h.mu.Lock()
			h.batchAuth = r.Header.Get("Authorization")
			if req.Hello != nil && req.Hello.Attestation != nil {
				h.batchKid = req.Hello.Attestation.KeyID
			}
			h.frames = append(h.frames, req.Frames...)
			h.mu.Unlock()
			_ = json.NewEncoder(w).Encode(mudcast.BatchAck{
				BatchID: req.BatchID, Accepted: len(req.Frames),
				HighestSeq: 90, EffectiveDelay: 5,
			})
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		var env mudcast.IngestEnvelope
		if wsjson.Read(r.Context(), c, &env) != nil {
			return
		}
		h.mu.Lock()
		h.auth = append(h.auth, r.Header.Get("Authorization"))
		if env.Hello != nil && env.Hello.Attestation != nil {
			h.kids = append(h.kids, env.Hello.Attestation.KeyID)
		}
		h.mu.Unlock()
		_ = wsjson.Write(r.Context(), c, mudcast.WelcomeMessage{
			Type: "welcome", Protocol: mudcast.ProtocolVersion,
		})
		for wsjson.Read(r.Context(), c, &env) == nil {
			if env.Frame == nil {
				continue
			}
			h.mu.Lock()
			h.frames = append(h.frames, *env.Frame)
			h.mu.Unlock()
			if env.Frame.Code == mudcast.CodePanic {
				_ = wsjson.Write(r.Context(), c, mudcast.AckMessage{Type: "ack", Code: "p", Seq: env.Frame.Seq})
			}
		}
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeHub) wsURL() string    { return "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/v1/ingest" }
func (h *fakeHub) batchURL() string { return h.srv.URL + "/v1/ingest/batch" }

var testAttestation = &mudcast.SessionAttestation{
	Domain: "example.invalid", MUD: "example.invalid", Character: "Consumer",
	BroadcasterType: mudcast.BroadcasterHuman, KeyID: "test-kid", Signature: "c3ludGhldGlj",
}

func testMeta() mudcast.StreamMeta {
	return mudcast.StreamMeta{StreamID: "consumer", SessionID: "one", Term: mudcast.TermConfig{Cols: 80, Rows: 24}}
}

func TestConsumerBearerTransport(t *testing.T) {
	h := newFakeHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p, err := mudcast.DialWSWithToken(ctx, h.wsURL(), "synthetic-bearer", testMeta())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx, "")
	if err := p.EmitOutput(ctx, []byte("hello\n"), ""); err != nil {
		t.Fatal(err)
	}
	// Minimal agent trace (step + choice): no opt-in detail keys.
	if err := p.EmitAgentTrace(ctx, mudcast.AgentTracePayload{Step: 1, Choice: "look"}, ""); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	if len(h.auth) != 1 || h.auth[0] != "Bearer synthetic-bearer" {
		t.Fatalf("authorization seen by hub = %v", h.auth)
	}
	h.mu.Unlock()
	var agent mudcast.Frame
	for deadline := time.Now().Add(2 * time.Second); ; {
		h.mu.Lock()
		found := false
		for _, f := range h.frames {
			if f.Code == mudcast.CodeAgentTrace {
				agent, found = f, true
			}
		}
		h.mu.Unlock()
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("hub never received the agent frame")
		}
		time.Sleep(5 * time.Millisecond)
	}
	var data map[string]any
	if err := json.Unmarshal(agent.Data, &data); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"candidates", "goal", "note"} {
		if _, ok := data[forbidden]; ok {
			t.Fatalf("minimal trace carried opt-in key %q: %s", forbidden, agent.Data)
		}
	}
	if data["choice"] != "look" {
		t.Fatalf("agent trace = %s", agent.Data)
	}
}

func TestConsumerAttestationTransport(t *testing.T) {
	h := newFakeHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p, err := mudcast.DialWSWithOptions(ctx, h.wsURL(), testMeta(), mudcast.DialOptions{Attestation: testAttestation})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx, "")
	if err := p.EmitOutput(ctx, []byte("hello\n"), ""); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.kids) != 1 || h.kids[0] != "test-kid" {
		t.Fatalf("attestation kids seen by hub = %v", h.kids)
	}
	if len(h.auth) != 1 || h.auth[0] != "" {
		t.Fatalf("attestation dial also sent bearer = %v", h.auth)
	}
}

func TestConsumerBatchBearerAndAttestation(t *testing.T) {
	h := newFakeHub(t)
	ctx := context.Background()
	hello := mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: testMeta()}
	ack, err := mudcast.PostBatchWithOptions(ctx, nil, h.batchURL(), mudcast.BatchRequest{
		BatchID: "b1", StreamID: "consumer", SessionID: "one", Hello: &hello,
		Frames: []mudcast.Frame{{Seq: 1, Code: mudcast.CodeOutput, Data: json.RawMessage(`"hi\n"`)}},
	}, mudcast.BatchOptions{BearerToken: "synthetic-bearer", Attestation: testAttestation})
	if err != nil {
		t.Fatal(err)
	}
	if ack.BatchID != "b1" || ack.Accepted != 1 {
		t.Fatalf("ack = %+v", ack)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.batchAuth != "Bearer synthetic-bearer" || h.batchKid != "test-kid" {
		t.Fatalf("batch auth=%q attestation kid=%q", h.batchAuth, h.batchKid)
	}
}
