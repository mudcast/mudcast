package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func ingestTestHub(t *testing.T) (*Hub, *fakeClock, *httptest.Server) {
	t.Helper()
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)
	return h, clk, srv
}

func ingestURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ingest"
}

func assertPurged(t *testing.T, h *Hub, clk *fakeClock, id string) {
	t.Helper()
	// Any time after the delay: nothing queued before the panic may surface.
	h.Flush(clk.Now().Add(2 * time.Minute))
	snap, err := h.Snapshot(id)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Mask != mudcast.MaskBlackout || len(snap.Scrollback) != 0 {
		t.Fatalf("mask=%q scrollback=%q", snap.Mask, snap.Scrollback)
	}
}

func TestWSPanicAckAfterPurgeAndResume(t *testing.T) {
	h, clk, srv := ingestTestHub(t)
	ctx := context.Background()
	meta := testMeta("ack-stream", 90, true)

	p, err := mudcast.DialWS(ctx, ingestURL(srv), meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.EmitOutput(ctx, []byte("secret\n"), ""); err != nil {
		t.Fatal(err)
	}
	if err := p.EmitPanic(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	assertPurged(t, h, clk, "ack-stream")

	// Resume with no client-side cursor: the welcome supplies it.
	p2, err := mudcast.DialWS(ctx, ingestURL(srv), meta)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close(ctx, "")
	if got := p2.LastSeq(); got != 2 {
		t.Fatalf("resume cursor = %d, want 2", got)
	}
	if err := p2.EmitPanic(ctx, "again"); err != nil {
		t.Fatal(err)
	}
}

func TestBatchStalePanicStillPurges(t *testing.T) {
	h, clk, srv := ingestTestHub(t)
	hello := mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: testMeta("stale", 90, true)}
	post := func(id string, f mudcast.Frame) {
		t.Helper()
		_, err := mudcast.PostBatch(context.Background(), srv.Client(), srv.URL+"/v1/ingest/batch", mudcast.BatchRequest{
			BatchID: id, StreamID: "stale", SessionID: hello.Meta.SessionID, Hello: &hello, Frames: []mudcast.Frame{f},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	post("a", mudcast.Frame{Seq: 5, Code: mudcast.CodeOutput, Data: mustJSON(t, "secret\n")})
	post("b", mudcast.Frame{Seq: 1, Code: mudcast.CodePanic, Data: mustJSON(t, mudcast.PanicPayload{})})
	assertPurged(t, h, clk, "stale")
}

func TestWSRevocationStopsActiveProducer(t *testing.T) {
	h, _, srv := ingestTestHub(t)
	ctx := context.Background()
	dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Pairing().Approve(dc.UserCode, "alice"); err != nil {
		t.Fatal(err)
	}
	tok, status := h.Pairing().Poll(dc.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("poll status %d", status)
	}
	p, err := mudcast.DialWSWithToken(ctx, ingestURL(srv), tok.AccessToken, testMeta("x", 0, true))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx, "")
	h.Pairing().RevokeToken(tok.AccessToken)
	_ = p.EmitOutput(ctx, []byte("after revoke\n"), "")
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("producer not disconnected")
	}
	if p.Err() == nil || !strings.Contains(p.Err().Error(), "unauthorized") {
		t.Fatalf("Err = %v", p.Err())
	}
}
