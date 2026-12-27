package mudcast

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A hub that acks critical frames ("s"/"x"/"p") must not stall the
// producer: s/x acks arrive via OnAck, and the panic ack still resolves
// EmitPanic (matching requires seq and code).
func TestProducerKeepsReadingCriticalAcks(t *testing.T) {
	acks := make(chan AckMessage, 8)
	url := fakeHub(t, 0, func(f Frame) any {
		switch f.Code {
		case CodeStatus, CodeExit, CodePanic:
			return AckMessage{Type: "ack", Code: f.Code, Seq: f.Seq, DroppedFrames: 2}
		}
		return nil
	})
	p, err := DialWSWithOptions(context.Background(), url, StreamMeta{StreamID: "s"}, DialOptions{
		OnAck: func(a AckMessage) { acks <- a },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background(), "") }()
	ctx := context.Background()
	if err := p.EmitOutput(ctx, []byte("hi\n"), ""); err != nil {
		t.Fatal(err)
	}
	if err := p.EmitMask(ctx, MaskMap); err != nil {
		t.Fatal(err)
	}
	if err := p.EmitDelay(ctx, 5); err != nil {
		t.Fatal(err)
	}
	if err := p.EmitPanic(ctx, "x"); err != nil {
		t.Fatalf("panic after s acks: %v", err)
	}
	want := []AckMessage{
		{Code: CodeStatus, Seq: 2, DroppedFrames: 2},
		{Code: CodeStatus, Seq: 3, DroppedFrames: 2},
		{Code: CodePanic, Seq: 4, DroppedFrames: 2},
	}
	for _, w := range want {
		select {
		case got := <-acks:
			if got.Code != w.Code || got.Seq != w.Seq || got.DroppedFrames != w.DroppedFrames || got.Deduplicated {
				t.Fatalf("ack=%+v want %+v", got, w)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timeout waiting ack %+v", w)
		}
	}
}

// An ack with the right seq but the wrong code must not confirm a panic.
func TestPanicAckRequiresMatchingCode(t *testing.T) {
	url := fakeHub(t, 0, func(f Frame) any {
		if f.Code != CodePanic {
			return nil
		}
		return AckMessage{Type: "ack", Code: CodeStatus, Seq: f.Seq}
	})
	p, err := DialWS(context.Background(), url, StreamMeta{StreamID: "s"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background(), "") }()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := p.EmitPanic(ctx, "x"); !errors.Is(err, ErrPanicUnconfirmed) {
		t.Fatalf("err=%v want ErrPanicUnconfirmed", err)
	}
}

func TestBatchAckDroppedFieldsRoundTrip(t *testing.T) {
	raw, err := json.Marshal(BatchAck{BatchID: "b", Accepted: 1, Dropped: 2, DroppedFrames: 5})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"dropped":2`, `"dropped_frames":5`} {
		found := false
		for i := 0; i+len(want) <= len(raw); i++ {
			if string(raw[i:i+len(want)]) == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("ack json %s missing %s", raw, want)
		}
	}
	// Legacy ack without the additive fields decodes as zero.
	var ack BatchAck
	if err := json.Unmarshal([]byte(`{"batch_id":"b","accepted":3,"deduplicated":0,"highest_seq":3,"effective_delay_sec":10}`), &ack); err != nil || ack.Dropped != 0 || ack.DroppedFrames != 0 {
		t.Fatalf("legacy ack=%+v err=%v", ack, err)
	}
	// Deduplicated ack round-trips; plain panic ack keeps the golden shape.
	raw, _ = json.Marshal(AckMessage{Type: "ack", Code: CodePanic, Seq: 7})
	if string(raw) != `{"type":"ack","code":"p","seq":7}` {
		t.Fatalf("panic ack=%s", raw)
	}
	raw, _ = json.Marshal(AckMessage{Type: "ack", Code: CodeStatus, Seq: 2, Deduplicated: true, DroppedFrames: 3, EffectiveDelaySec: 10})
	var back AckMessage
	if err := json.Unmarshal(raw, &back); err != nil || !back.Deduplicated || back.DroppedFrames != 3 || back.EffectiveDelaySec != 10 {
		t.Fatalf("dedup ack=%+v err=%v raw=%s", back, err, raw)
	}
}

func TestPostBatchParsesDroppedCounts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"batch_id":"b1","accepted":1,"deduplicated":0,"highest_seq":2,"effective_delay_sec":10,"dropped":1,"dropped_frames":4}`))
	}))
	defer srv.Close()
	ack, err := PostBatch(context.Background(), srv.Client(), srv.URL, BatchRequest{
		BatchID: "b1",
		Frames:  []Frame{{Seq: 1, Code: CodeOutput, Data: json.RawMessage(`"x"`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ack.Dropped != 1 || ack.DroppedFrames != 4 {
		t.Fatalf("ack=%+v", ack)
	}
}
