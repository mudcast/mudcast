package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func dialRawWS(t *testing.T, srv *httptest.Server) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, ingestURL(srv), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func rawHello(t *testing.T, c *websocket.Conn, hello mudcast.HelloMessage) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, c, mudcast.IngestEnvelope{Type: "hello", Hello: &hello}); err != nil {
		t.Fatal(err)
	}
	var reply map[string]any
	if err := wsjson.Read(ctx, c, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestWSHelloUnsupportedProtocolRejected(t *testing.T) {
	h, _, srv := ingestTestHub(t)
	for _, proto := range []string{"mcsp/9.9", "mcsp/0.1"} {
		c := dialRawWS(t, srv)
		reply := rawHello(t, c, mudcast.HelloMessage{Type: "hello", Protocol: proto, Meta: testMeta("badproto", 0, true)})
		errObj, _ := reply["error"].(map[string]any)
		if reply["type"] != "error" || errObj["code"] != "unsupported_protocol" || errObj["retryable"] != false {
			t.Fatalf("proto %s reply=%v", proto, reply)
		}
		if want := "unsupported protocol " + strconv_Quote(proto); errObj["message"] != want {
			t.Fatalf("proto %s message=%v want %s", proto, errObj["message"], want)
		}
		_ = c.CloseNow()
	}
	if _, err := h.Snapshot("badproto"); err == nil {
		t.Fatal("unsupported hello registered a stream")
	}
}

func strconv_Quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestWSHelloAbsentAndSupportedProtocolAccepted(t *testing.T) {
	_, _, srv := ingestTestHub(t)
	for name, proto := range map[string]string{"absent": "", "supported": mudcast.ProtocolVersion} {
		c := dialRawWS(t, srv)
		id := "proto-" + name
		reply := rawHello(t, c, mudcast.HelloMessage{Type: "hello", Protocol: proto, Meta: testMeta(id, 0, true)})
		if reply["type"] != "welcome" || reply["protocol"] != mudcast.ProtocolVersion {
			t.Fatalf("%s reply=%v", name, reply)
		}
		_ = c.CloseNow()
	}
}

func TestBatchHelloUnsupportedProtocolRejected(t *testing.T) {
	h, _, srv := ingestTestHub(t)
	post := func(proto, id string) (int, mudcast.ErrorMessage, mudcast.BatchAck) {
		t.Helper()
		req := mudcast.BatchRequest{
			BatchID: "b-" + id, StreamID: id, SessionID: "sess-" + id,
			Hello:  &mudcast.HelloMessage{Type: "hello", Protocol: proto, Meta: testMeta(id, 0, true)},
			Frames: []mudcast.Frame{{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "hi\n")}},
		}
		body, _ := json.Marshal(req)
		resp, err := srv.Client().Post(srv.URL+"/v1/ingest/batch", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var e mudcast.ErrorMessage
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return resp.StatusCode, e, mudcast.BatchAck{}
	}
	if code, e, _ := post("mcsp/9.9", "batchbad"); code != http.StatusBadRequest || e.Code != "unsupported_protocol" || e.Retryable {
		t.Fatalf("unsupported: code=%d err=%+v", code, e)
	}
	if _, err := h.Snapshot("batchbad"); err == nil {
		t.Fatal("unsupported batch hello registered a stream")
	}
	// Absent protocol stays compatible (existing HTTP producers omit it).
	if code, _, _ := post("", "batchabsent"); code != http.StatusOK {
		t.Fatalf("absent protocol: code=%d", code)
	}
	if code, _, _ := post(mudcast.ProtocolVersion, "batchgood"); code != http.StatusOK {
		t.Fatalf("supported protocol: code=%d", code)
	}
}

func TestWSCriticalAckAndDedupSurfaced(t *testing.T) {
	_, _, srv := ingestTestHub(t)
	c := dialRawWS(t, srv)
	ctx := context.Background()
	hello := mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: testMeta("crit", 10, true)}
	if reply := rawHello(t, c, hello); reply["type"] != "welcome" {
		t.Fatalf("welcome=%v", reply)
	}
	send := func(f mudcast.Frame) {
		t.Helper()
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := wsjson.Write(rctx, c, mudcast.IngestEnvelope{Type: "frame", Frame: &f}); err != nil {
			t.Fatal(err)
		}
	}
	readAck := func(wantCode string, wantSeq uint64, wantDedup bool) mudcast.AckMessage {
		t.Helper()
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var ack mudcast.AckMessage
		if err := wsjson.Read(rctx, c, &ack); err != nil {
			t.Fatalf("read ack %s/%d: %v", wantCode, wantSeq, err)
		}
		if ack.Type != "ack" || ack.Code != wantCode || ack.Seq != wantSeq || ack.Deduplicated != wantDedup {
			t.Fatalf("ack=%+v want code=%s seq=%d dedup=%v", ack, wantCode, wantSeq, wantDedup)
		}
		return ack
	}
	// Accepted non-critical frames stay silent: the first reply read
	// below must be the seq2 status ack, not an output ack. (A timed
	// read here would cancel the websocket connection, so ordering
	// is the silence proof.)
	send(mudcast.Frame{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "hi\n")})
	// Critical status acked after queued, with effective delay.
	send(mudcast.Frame{Seq: 2, Code: mudcast.CodeStatus, Data: mustJSON(t, mudcast.StatusPayload{Mask: mudcast.MaskMap})})
	if ack := readAck("s", 2, false); ack.EffectiveDelaySec != 10 {
		t.Fatalf("s ack effective=%d want 10 (%+v)", ack.EffectiveDelaySec, ack)
	}
	// Duplicates are told apart, for critical and non-critical codes alike.
	send(mudcast.Frame{Seq: 2, Code: mudcast.CodeStatus, Data: mustJSON(t, mudcast.StatusPayload{Mask: mudcast.MaskMap})})
	readAck("s", 2, true)
	send(mudcast.Frame{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "hi\n")})
	readAck("o", 1, true)
	// Panic and exit acked (panic shape unchanged: no effective delay).
	send(mudcast.Frame{Seq: 3, Code: mudcast.CodePanic, Data: mustJSON(t, mudcast.PanicPayload{})})
	if ack := readAck("p", 3, false); ack.EffectiveDelaySec != 0 {
		t.Fatalf("panic ack effective=%d", ack.EffectiveDelaySec)
	}
	send(mudcast.Frame{Seq: 4, Code: mudcast.CodeExit, Data: mustJSON(t, mudcast.ExitPayload{Reason: "stopped"})})
	readAck("x", 4, false)
}

func TestWSPaneRateErrorRetryableWithDropped(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now, PaneRateBytesPerSec: 8192, PaneBurstBytes: 8192})
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)
	c := dialRawWS(t, srv)
	hello := mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: testMeta("wsrate", 60, true)}
	if reply := rawHello(t, c, hello); reply["type"] != "welcome" {
		t.Fatalf("welcome=%v", reply)
	}
	big := mustJSON(t, strings.Repeat("x", 7000))
	ctx := context.Background()
	sendRead := func(seq uint64) mudcast.WatchEnvelope {
		t.Helper()
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := wsjson.Write(rctx, c, mudcast.IngestEnvelope{Type: "frame", Frame: &mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: big}}); err != nil {
			t.Fatal(err)
		}
		var env mudcast.WatchEnvelope
		if err := wsjson.Read(rctx, c, &env); err != nil {
			t.Fatal(err)
		}
		return env
	}
	// seq1 fills most of the burst (accepted, so silent: do not read);
	// seq2 is pane-rate rejected. The hub used to flag this
	// non-retryable; batch treats it as 429 retryable.
	wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
	if err := wsjson.Write(wctx, c, mudcast.IngestEnvelope{Type: "frame", Frame: &mudcast.Frame{Seq: 1, Code: mudcast.CodeOutput, Data: big}}); err != nil {
		t.Fatal(err)
	}
	wcancel()
	env := sendRead(2)
	if env.Type != "error" || env.Error == nil || !env.Error.Retryable || env.Error.DroppedFrames < 1 {
		t.Fatalf("rate error env=%+v err=%+v", env, env.Error)
	}
	if got, _ := h.DroppedFrames("wsrate"); got < 1 {
		t.Fatalf("dropped=%d", got)
	}
}

func TestBatchDroppedCountsOverHTTP(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now, PaneRateBytesPerSec: 8192, PaneBurstBytes: 8192})
	tlRegister(t, h, testMeta("gaphttp", 60, true))
	if _, _, err := h.IngestFrame("gaphttp", "sess-gaphttp", mudcast.Frame{Code: mudcast.CodeOutput, Data: mustJSON(t, strings.Repeat("y", 2000))}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	reqBody, _ := json.Marshal(mudcast.BatchRequest{
		StreamID: "gaphttp", SessionID: "sess-gaphttp", BatchID: "b1",
		Frames: []mudcast.Frame{
			{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, strings.Repeat("y", 7000))},
			{Seq: 2, Code: mudcast.CodeOutput, Data: mustJSON(t, "small\n")},
		},
	})
	r := httptest.NewRequest(http.MethodPost, "/v1/ingest/batch", bytes.NewReader(reqBody))
	h.Handler().ServeHTTP(rec, r)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("first batch code=%d body=%s", rec.Code, rec.Body.String())
	}
	var ebody struct {
		mudcast.ErrorMessage
		BatchID       string `json:"batch_id"`
		Accepted      int    `json:"accepted"`
		Dropped       int    `json:"dropped"`
		DroppedFrames uint64 `json:"dropped_frames"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ebody); err != nil {
		t.Fatalf("decode 429: %v (%s)", err, rec.Body.String())
	}
	if ebody.Code != "capacity" || !ebody.Retryable || ebody.BatchID != "b1" || ebody.Accepted != 0 || ebody.Dropped != 2 || ebody.DroppedFrames != 2 {
		t.Fatalf("429 body=%s decoded=%+v", rec.Body.String(), ebody)
	}
	clk.Advance(10 * time.Second)
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v1/ingest/batch", bytes.NewReader(reqBody))
	h.Handler().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry code=%d body=%s", rec.Code, rec.Body.String())
	}
	var ack mudcast.BatchAck
	if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil {
		t.Fatal(err)
	}
	if ack.Accepted != 2 || ack.Deduplicated != 0 || ack.Dropped != 0 || ack.DroppedFrames != 2 || ack.BatchID != "b1" {
		t.Fatalf("retry ack=%+v body=%s", ack, rec.Body.String())
	}
	// Identical replay deduplicates, still reporting the cumulative count.
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v1/ingest/batch", bytes.NewReader(reqBody))
	h.Handler().ServeHTTP(rec, r)
	ack = mudcast.BatchAck{}
	if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil || ack.Deduplicated != 2 || ack.Dropped != 0 || ack.DroppedFrames != 2 {
		t.Fatalf("replay ack=%+v err=%v body=%s", ack, err, rec.Body.String())
	}
}
