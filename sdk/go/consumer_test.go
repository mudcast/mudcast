package mudcast_test

// An independent consumer: only the public SDK API, the spec fixtures and a
// synthetic loopback hub. Nothing from internal/ or the JavaScript packages.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestConsumerReadsSpecFixtures(t *testing.T) {
	raw, err := os.ReadFile("../../docs/spec/fixtures/batch.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("spec fixtures are outside this module's distribution")
	}
	if err != nil {
		t.Fatal(err)
	}
	var batch mudcast.BatchRequest
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open("../../docs/spec/fixtures/replay.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	var header mudcast.McastHeader
	if !lines.Scan() || json.Unmarshal(lines.Bytes(), &header) != nil {
		t.Fatal("bad header")
	}
	if header.Version != 3 || batch.Hello == nil || header.Protocol != batch.Hello.Protocol {
		t.Fatalf("header = %+v", header)
	}
	n := 0
	for ; lines.Scan(); n++ {
		var tuple []json.RawMessage
		if err := json.Unmarshal(lines.Bytes(), &tuple); err != nil || len(tuple) < 3 || n >= len(batch.Frames) {
			t.Fatalf("line %d: %v", n+2, err)
		}
		want := batch.Frames[n]
		var dt int64
		var code string
		var got, data any
		if json.Unmarshal(tuple[0], &dt) != nil || json.Unmarshal(tuple[1], &code) != nil ||
			json.Unmarshal(tuple[2], &got) != nil || json.Unmarshal(want.Data, &data) != nil {
			t.Fatalf("line %d: bad tuple", n+2)
		}
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(data)
		if dt != want.DtMS || code != want.Code || string(a) != string(b) {
			t.Fatalf("protocol=%s transport=http-batch/mcast-replay: first difference at event %d (line %d)", header.Protocol, n, n+2)
		}
	}
	if n != len(batch.Frames) {
		t.Fatalf("replay has %d events, batch %d", n, len(batch.Frames))
	}
}

func TestConsumerResumesAboveLastSeqAndHonorsFrameLimit(t *testing.T) {
	seqs := make(chan uint64, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		var env mudcast.IngestEnvelope
		if wsjson.Read(r.Context(), c, &env) != nil {
			return
		}
		_ = wsjson.Write(r.Context(), c, mudcast.WelcomeMessage{Type: "welcome", LastSeq: 9, MaxFrameBytes: 16})
		for wsjson.Read(r.Context(), c, &env) == nil {
			if env.Type != "frame" {
				continue
			}
			seqs <- env.Frame.Seq
			if env.Frame.Code == mudcast.CodePanic {
				_ = wsjson.Write(r.Context(), c, mudcast.AckMessage{Type: "ack", Code: mudcast.CodePanic, Seq: env.Frame.Seq})
			}
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	p, err := mudcast.DialWS(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), mudcast.StreamMeta{StreamID: "s"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx, "")
	if err := p.EmitOutput(ctx, []byte(strings.Repeat("x", 64)), ""); err == nil {
		t.Fatal("oversize frame accepted")
	}
	if err := p.EmitOutput(ctx, []byte("ok"), ""); err != nil {
		t.Fatal(err)
	}
	if err := p.EmitPanic(ctx, strings.Repeat("r", 64)); err != nil {
		t.Fatal(err)
	}
	if a, b := <-seqs, <-seqs; a != 10 || b != 11 {
		t.Fatalf("seqs = %d, %d", a, b)
	}
}

func TestConsumerBatchPanicConfirmation(t *testing.T) {
	var reply atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(reply.Load().(string)))
	}))
	defer srv.Close()
	for name, tc := range map[string]struct {
		id, reply string
		ok        bool
	}{
		"accepted":     {"a", `{"batch_id":"a","accepted":1}`, true},
		"retried":      {"a", `{"batch_id":"a","deduplicated":1}`, true},
		"not covered":  {"a", `{"batch_id":"a"}`, false},
		"wrong batch":  {"a", `{"batch_id":"b","accepted":1}`, false},
		"no batch id":  {"", `{"accepted":1}`, false},
		"broken reply": {"a", `nope`, false},
	} {
		reply.Store(tc.reply)
		_, err := mudcast.PostBatch(context.Background(), nil, srv.URL, mudcast.BatchRequest{
			BatchID: tc.id, Frames: []mudcast.Frame{{Seq: 1, Code: mudcast.CodePanic, Data: json.RawMessage(`{}`)}},
		})
		if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, mudcast.ErrPanicUnconfirmed)) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestConsumerPairingNeverFollowsRedirects(t *testing.T) {
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Add(1) }))
	defer target.Close()
	hub := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer hub.Close()

	ctx, client := context.Background(), &http.Client{}
	if _, err := mudcast.PollDeviceToken(ctx, client, hub.URL, "secret"); err == nil {
		t.Fatal("poll followed redirect")
	}
	if _, err := mudcast.RequestDeviceCode(ctx, client, hub.URL, mudcast.DeviceCodeRequest{}); err == nil {
		t.Fatal("code request followed redirect")
	}
	if leaked.Load() != 0 || client.CheckRedirect != nil {
		t.Fatal("redirect target reached or caller's client mutated")
	}
}

func TestConsumerWindows1252Alias(t *testing.T) {
	if got := mudcast.NormalizeUTF8([]byte{0x93, 0xe9}, "Windows-1252"); got != "“é" {
		t.Fatalf("got %q", got)
	}
}

func TestConsumerReadsEnvelopesAndScenarios(t *testing.T) {
	raw, err := os.ReadFile("../../docs/spec/fixtures/envelopes.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("spec fixtures are outside this module's distribution")
	}
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Hello    mudcast.HelloMessage   `json:"hello"`
		Welcome  mudcast.WelcomeMessage `json:"welcome"`
		Ack      mudcast.AckMessage     `json:"ack"`
		BatchAck mudcast.BatchAck       `json:"batch_ack"`
		Init     mudcast.WatchEnvelope  `json:"watch_init"`
		Row      mudcast.StreamSummary  `json:"directory_row"`
		Clip     struct {
			Status int                  `json:"status"`
			Body   mudcast.ErrorMessage `json:"body"`
		} `json:"clip_refusal_http"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	if env.Welcome.Protocol != mudcast.ProtocolVersion || env.Welcome.LastSeq != env.Hello.ResumeFromSeq {
		t.Fatalf("welcome = %+v hello.resume = %d", env.Welcome, env.Hello.ResumeFromSeq)
	}
	if env.Ack.Code != mudcast.CodePanic || env.BatchAck.Accepted+env.BatchAck.Deduplicated != 3 {
		t.Fatalf("ack = %+v batchAck = %+v", env.Ack, env.BatchAck)
	}
	if env.Init.Init == nil || len(env.Init.Init.RecentAgent) != 1 ||
		env.Init.Init.RecentAgent[0].Candidates != nil || env.Init.Init.RecentAgent[0].Goal != "" || env.Init.Init.RecentAgent[0].Note != "" {
		t.Fatalf("init recent_agent not minimal: %+v", env.Init.Init)
	}
	if env.Row.Agent == nil || env.Row.Agent.Harness != mudcast.AgentHarnessScriptedDemo {
		t.Fatalf("directory harness = %+v", env.Row.Agent)
	}
	if env.Clip.Status != 403 || env.Clip.Body.Code != "clips_disabled" {
		t.Fatalf("clip refusal = %+v", env.Clip)
	}
	raw, err = os.ReadFile("../../docs/spec/fixtures/scenarios.json")
	if err != nil {
		t.Fatal(err)
	}
	var scen struct {
		Protocol  string `json:"protocol"`
		Scenarios []struct {
			Name  string `json:"name"`
			Steps []struct {
				TMS     int                     `json:"t_ms"`
				Frame   *mudcast.Frame          `json:"frame"`
				Hello   *mudcast.HelloMessage   `json:"hello"`
				Welcome *mudcast.WelcomeMessage `json:"welcome"`
				Ack     *mudcast.AckMessage     `json:"ack"`
				Init    json.RawMessage         `json:"init"`
			} `json:"steps"`
		} `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &scen); err != nil {
		t.Fatal(err)
	}
	if scen.Protocol != mudcast.ProtocolVersion {
		t.Fatalf("protocol = %q", scen.Protocol)
	}
	for _, sc := range scen.Scenarios {
		for i := 1; i < len(sc.Steps); i++ {
			if sc.Steps[i].TMS < sc.Steps[i-1].TMS {
				t.Fatalf("%s: virtual clock regressed at step %d", sc.Name, i)
			}
		}
		switch sc.Name {
		case "delay-change":
			var st mudcast.StatusPayload
			if err := json.Unmarshal(sc.Steps[1].Frame.Data, &st); err != nil || !st.DelaySecSet || st.DelaySec != 0 {
				t.Fatalf("delay-change status = %+v err=%v, want explicit zero", st, err)
			}
		case "panic":
			if sc.Steps[1].Ack == nil || sc.Steps[1].Ack.Seq != sc.Steps[0].Frame.Seq {
				t.Fatalf("panic ack mismatch: %+v vs frame %+v", sc.Steps[1].Ack, sc.Steps[0].Frame)
			}
		case "masked-room-info":
			var init struct {
				Mask       string                     `json:"mask"`
				GMCPLatest map[string]json.RawMessage `json:"gmcp_latest"`
			}
			if err := json.Unmarshal(sc.Steps[0].Init, &init); err != nil {
				t.Fatal(err)
			}
			if init.Mask != mudcast.MaskMap {
				t.Fatalf("mask = %q", init.Mask)
			}
			if _, ok := init.GMCPLatest["Room.Info"]; ok {
				t.Fatal("Room.Info present under mask=map fixture")
			}
		case "non-ascii-split-reads", "sequence-gaps", "reconnect-resume", "blackout-recovery", "clip-refusal", "end":
		default:
			t.Fatalf("unknown scenario %q", sc.Name)
		}
	}
}
