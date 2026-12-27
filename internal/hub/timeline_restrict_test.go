package hub

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func fillQueue(t *testing.T, h *Hub, id string, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		if _, _, err := h.IngestFrame(id, "sess-"+id, mudcast.Frame{Seq: uint64(i), Code: mudcast.CodeOutput, Data: mustJSON(t, "x\n")}); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
	}
}

// A frame accepted after a rejected one must not move the cursor past it, or the retry loses it.
func TestBatchOverflowHoldsLaterFramesForRetry(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("gap", 30, true))
	fillQueue(t, h, "gap", MaxPendingFrames)

	n := uint64(MaxPendingFrames)
	req := mudcast.BatchRequest{StreamID: "gap", SessionID: "sess-gap", BatchID: "b", Frames: []mudcast.Frame{
		{Seq: n + 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "first\n")},
		{Seq: n + 2, Code: mudcast.CodeResize, Data: mustJSON(t, map[string]int{"cols": 90, "rows": 30})},
	}}
	ack, err := h.IngestBatch(req)
	if !errors.Is(err, ErrPendingOverflow) || ack.Accepted != 0 || ack.HighestSeq != n {
		t.Fatalf("ack=%+v err=%v", ack, err)
	}
	if got, _ := h.DroppedFrames("gap"); got != 2 {
		t.Fatalf("dropped=%d", got)
	}
	h.Flush(clk.Advance(31 * time.Second))
	if ack, err = h.IngestBatch(req); err != nil || ack.Accepted != 2 || ack.Deduplicated != 0 {
		t.Fatalf("retry: ack=%+v err=%v", ack, err)
	}
}

func TestBatchOverflowStillAppliesRestrictions(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("tight", 30, true))
	fillQueue(t, h, "tight", MaxPendingFrames)

	n := uint64(MaxPendingFrames)
	d := 90
	req := mudcast.BatchRequest{StreamID: "tight", SessionID: "sess-tight", BatchID: "b", Frames: []mudcast.Frame{
		{Seq: n + 1, Code: mudcast.CodeOutput, Data: mustJSON(t, secretSentinel)},
		{Seq: n + 2, Code: mudcast.CodeStatus, Data: mustJSON(t, statusWire{Mask: mudcast.MaskBlackout, DelaySec: &d})},
	}}
	ack, err := h.IngestBatch(req)
	if !errors.Is(err, ErrPendingOverflow) || ack.EffectiveDelay != 90 || ack.HighestSeq != n {
		t.Fatalf("ack=%+v err=%v", ack, err)
	}
	// Retry fails closed: the held content is suppressed by the blackout applied above.
	if ack, err = h.IngestBatch(req); err != nil || ack.Accepted != 2 {
		t.Fatalf("retry: ack=%+v err=%v", ack, err)
	}
	h.Flush(clk.Advance(91 * time.Second))
	if snap, _ := h.Snapshot("tight"); snap.Mask != mudcast.MaskBlackout || snap.EffectiveDelay != 90 {
		t.Fatalf("mask=%q delay=%d", snap.Mask, snap.EffectiveDelay)
	}
	assertNoSentinel(t, h, "tight", nil)
}

func TestBatchPanicAfterOverflowClearsRetry(t *testing.T) {
	h := New(Config{Now: tlClock().Now})
	tlRegister(t, h, testMeta("pp", 30, true))
	fillQueue(t, h, "pp", MaxPendingFrames)
	n := uint64(MaxPendingFrames)
	ack, err := h.IngestBatch(mudcast.BatchRequest{StreamID: "pp", SessionID: "sess-pp", BatchID: "b", Frames: []mudcast.Frame{
		{Seq: n + 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "x")},
		{Seq: n + 2, Code: mudcast.CodePanic},
	}})
	if err != nil || ack.Accepted != 1 || h.streams["pp"].pendingLen() != 0 {
		t.Fatalf("ack=%+v err=%v", ack, err)
	}
}

func TestUninterpretableStatusIsRejected(t *testing.T) {
	h := New(Config{Now: tlClock().Now})
	tlRegister(t, h, testMeta("bad", 30, true))
	for i, raw := range []string{`{"mask":"Blackout"}`, `{"mask":"blackout","delay_sec":"90"}`, `"blackout"`} {
		_, _, err := h.IngestFrame("bad", "sess-bad", mudcast.Frame{Seq: uint64(i + 1), Code: mudcast.CodeStatus, Data: json.RawMessage(raw)})
		if !errors.Is(err, ErrInvalidHello) {
			t.Fatalf("%s: err=%v", raw, err)
		}
	}
}

func TestSnapshotRoomStateIsNeverStaleOrUnmasked(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("room", 0, true))
	seq := uint64(0)
	send := func(code string, v any) {
		t.Helper()
		seq++
		if _, _, err := h.IngestFrame("room", "sess-room", mudcast.Frame{Seq: seq, Code: code, Data: mustJSON(t, v)}); err != nil {
			t.Fatal(err)
		}
		h.Flush(clk.Advance(time.Second))
	}
	room := func(pkg string, data map[string]string) {
		send(mudcast.CodeGMCP, mudcast.GMCPPayload{Pkg: pkg, Data: mustJSON(t, data)})
	}
	room("Room.Info", map[string]string{"name": "A", "zone": "Z"})
	room("Room.Info", map[string]string{"name": "B"})
	if sum := h.Streams()[0]; sum.RoomName != "B" || sum.ZoneName != "" {
		t.Fatalf("stale zone: %+v", sum)
	}
	room("Room.Info", map[string]string{"name": strings.Repeat("n", MaxGMCPValueBytes)})
	if snap, _ := h.Snapshot("room"); len(snap.GMCPLatest) != 0 || h.Streams()[0].RoomName != "" {
		t.Fatalf("superseded room retained: %s", snap.GMCPLatest)
	}
	send(mudcast.CodeStatus, mudcast.StatusPayload{Mask: mudcast.MaskMap})
	room("room.info", map[string]string{"name": secretSentinel})
	assertNoSentinel(t, h, "room", nil)
}
