package hub

import (
	"bytes"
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

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{now: t.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return b
}

func testMeta(streamID string, delaySec int, allowClips bool) mudcast.StreamMeta {
	return mudcast.StreamMeta{
		StreamID:        streamID,
		SessionID:       "sess-" + streamID,
		Title:           "Test Stream",
		MUD:             "darkpawns.org",
		MUDName:         "Dark Pawns",
		Broadcaster:     "tester",
		BroadcasterType: mudcast.BroadcasterHuman,
		Character:       "Pippin",
		Capabilities: mudcast.Capabilities{
			VerifiedMUD:   true,
			PrivacyMode:   mudcast.PrivacyStructural,
			DelayEnforced: delaySec > 0,
			Profiles:      []string{mudcast.ProfileBasic},
		},
		Retention: mudcast.RetentionPolicy{
			AllowClips: allowClips,
			AllowVOD:   allowClips,
		},
		Term: mudcast.TermConfig{
			Cols: 80,
			Rows: 28,
		},
		DelaySec: delaySec,
	}
}

func TestSinglePublicationTimeline(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{MinDelaySec: 30, Now: clk.Now})

	// Streamer asks for 10s, hub floor enforces 30s.
	welcome, err := h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("delayed", 10, true),
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}
	if welcome.EffectiveDelay != 30 {
		t.Fatalf("expected effective delay 30, got %d", welcome.EffectiveDelay)
	}

	// Ingest room, output, and agent trace at t=0.
	_, _, err = h.IngestFrame("delayed", "sess-delayed", mudcast.Frame{
		Seq:  1,
		DtMS: 0,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{
			Pkg:  "Room.Info",
			Data: mustJSON(t, map[string]any{"name": "Secret Hideout", "zone": "Shadow Valley"}),
		}),
	})
	if err != nil {
		t.Fatalf("ingest gmcp: %v", err)
	}
	_, _, err = h.IngestFrame("delayed", "sess-delayed", mudcast.Frame{
		Seq:  2,
		DtMS: 50,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "You enter the secret hideout.\r\n"),
	})
	if err != nil {
		t.Fatalf("ingest output: %v", err)
	}
	_, _, err = h.IngestFrame("delayed", "sess-delayed", mudcast.Frame{
		Seq:  3,
		DtMS: 100,
		Code: mudcast.CodeAgentTrace,
		Data: mustJSON(t, mudcast.AgentTracePayload{Step: 1, Choice: "hide"}),
	})
	if err != nil {
		t.Fatalf("ingest agent: %v", err)
	}

	// Flush at t+29s: EVERYTHING must still be hidden from all consumer surfaces!
	h.Flush(clk.Advance(29 * time.Second))

	snap, err := h.Snapshot("delayed")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.LastSeq != 0 {
		t.Fatalf("expected last_seq=0 before t_pub, got %d", snap.LastSeq)
	}
	if len(snap.Scrollback) != 0 {
		t.Fatalf("scrollback leaked before t_pub: %v", snap.Scrollback)
	}
	if len(snap.GMCPLatest) != 0 {
		t.Fatalf("gmcp_latest leaked before t_pub: %v", snap.GMCPLatest)
	}
	if len(snap.RecentAgent) != 0 {
		t.Fatalf("recent_agent leaked before t_pub: %v", snap.RecentAgent)
	}

	streams := h.Streams()
	if len(streams) != 0 || snap.Meta.Character != "" || snap.Meta.Agent != nil || snap.Meta.Title != "" {
		t.Fatalf("unpublished identity leaked: %+v %+v", streams, snap.Meta)
	}
	_, clipFrames, err := h.ExportClip("delayed")
	if err != ErrStreamNotFound || len(clipFrames) != 0 {
		t.Fatalf("unpublished clip visible: %v %d", err, len(clipFrames))
	}

	// Advance 1s more (t=30s): all 3 frames cross t_pub together.
	h.Flush(clk.Advance(1 * time.Second))

	snap, err = h.Snapshot("delayed")
	if err != nil {
		t.Fatalf("Snapshot after flush: %v", err)
	}
	if snap.LastSeq != 3 {
		t.Fatalf("expected last_seq=3 at t_pub, got %d", snap.LastSeq)
	}
	if len(snap.Scrollback) != 1 || snap.Scrollback[0] != "You enter the secret hideout.\n" {
		t.Fatalf("unexpected scrollback after t_pub: %#v", snap.Scrollback)
	}
	if _, ok := snap.GMCPLatest["Room.Info"]; !ok {
		t.Fatalf("expected Room.Info in gmcp_latest after t_pub")
	}
	if len(snap.RecentAgent) != 1 || snap.RecentAgent[0].Choice != "hide" {
		t.Fatalf("unexpected recent_agent after t_pub: %#v", snap.RecentAgent)
	}

	streams = h.Streams()
	if len(streams) != 1 || streams[0].EffectiveDelay != 30 {
		t.Fatalf("publication boundary: %+v", streams)
	}
	if streams[0].RoomName != "Secret Hideout" || streams[0].ZoneName != "Shadow Valley" {
		t.Fatalf("unexpected directory room/zone after t_pub: %+v", streams[0])
	}

	_, clipFrames, err = h.ExportClip("delayed")
	if err != nil {
		t.Fatalf("ExportClip after flush: %v", err)
	}
	if len(clipFrames) != 3 {
		t.Fatalf("expected 3 clip frames after t_pub, got %d", len(clipFrames))
	}
}

func TestPanicPurgeWipesUnpublishedRing(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})

	_, err := h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("panic-stream", 60, true),
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	viewer, _, err := h.Subscribe("panic-stream")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer h.Unsubscribe(viewer)

	// Drain initial viewers notification.
	select {
	case env := <-viewer.C():
		if env.Type != "viewers" {
			t.Fatalf("expected viewers envelope, got %s", env.Type)
		}
	default:
		t.Fatalf("expected initial viewers broadcast")
	}

	// Safe frame published first.
	_, _, _ = h.IngestFrame("panic-stream", "sess-panic-stream", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "Safe public line.\n"),
	})
	h.Flush(clk.Advance(61 * time.Second))

	select {
	case env := <-viewer.C():
		if env.Type != "init" || env.Init == nil || env.Init.Meta.Character == "" {
			t.Fatalf("missing public identity at deadline: %+v", env)
		}
	default:
		t.Fatal("no publication init")
	}
	select {
	case env := <-viewer.C():
		if env.Type != "frame" || env.Frame.Code != mudcast.CodeOutput {
			t.Fatalf("expected safe output frame, got %+v", env)
		}
	default:
		t.Fatalf("expected safe output frame broadcast")
	}

	// Sensitive frames inside the unpublished 60s window.
	_, _, _ = h.IngestFrame("panic-stream", "sess-panic-stream", mudcast.Frame{
		Seq:  2,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "TOP SECRET PASSWORD: hunter2\n"),
	})
	_, _, _ = h.IngestFrame("panic-stream", "sess-panic-stream", mudcast.Frame{
		Seq:  3,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{
			Pkg:  "Room.Info",
			Data: mustJSON(t, map[string]any{"name": "My Home Base", "zone": "Secret"}),
		}),
	})

	// Panic arrives before the 60s window expires!
	clk.Advance(10 * time.Second)
	_, _, err = h.IngestFrame("panic-stream", "sess-panic-stream", mudcast.Frame{
		Seq:  4,
		Code: mudcast.CodePanic,
		Data: mustJSON(t, mudcast.PanicPayload{Reason: "accident"}),
	})
	if err != nil {
		t.Fatalf("ingest panic: %v", err)
	}

	// Viewer must IMMEDIATELY receive a CodeStatus frame with mask=blackout.
	select {
	case env := <-viewer.C():
		if env.Type != "frame" || env.Frame == nil || env.Frame.Code != mudcast.CodeStatus {
			t.Fatalf("expected immediate status frame after panic, got %+v", env)
		}
		var st mudcast.StatusPayload
		if err := json.Unmarshal(env.Frame.Data, &st); err != nil {
			t.Fatalf("unmarshal status: %v", err)
		}
		if st.Mask != mudcast.MaskBlackout {
			t.Fatalf("expected mask=blackout, got %q", st.Mask)
		}
	default:
		t.Fatalf("expected immediate blackout status frame on viewer channel")
	}

	// Advance well past the delay window and flush: sensitive frames MUST NOT appear anywhere.
	h.Flush(clk.Advance(120 * time.Second))

	select {
	case env := <-viewer.C():
		t.Fatalf("unexpected frame delivered after panic purge: %+v", env)
	default:
	}

	snap, _ := h.Snapshot("panic-stream")
	if snap.Mask != mudcast.MaskBlackout {
		t.Fatalf("expected snapshot mask=blackout, got %q", snap.Mask)
	}
	if len(snap.Scrollback) != 0 || len(snap.GMCPLatest) != 0 {
		t.Fatalf("expected redacted snapshot during blackout, got scrollback=%v gmcp=%v", snap.Scrollback, snap.GMCPLatest)
	}

	streams := h.Streams()
	if streams[0].RoomName != "" || streams[0].ZoneName != "" {
		t.Fatalf("expected empty room/zone after panic blackout, got %+v", streams[0])
	}

	_, clipFrames, err := h.ExportClip("panic-stream")
	if err != nil {
		t.Fatalf("ExportClip: %v", err)
	}
	for _, f := range clipFrames {
		if strings.Contains(string(f.Data), "hunter2") || strings.Contains(string(f.Data), "My Home Base") {
			t.Fatalf("sensitive frame leaked into clip export: %s", string(f.Data))
		}
	}
}

func TestMaskingModes(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("masked", 0, true),
	})

	viewer, _, _ := h.Subscribe("masked")
	defer h.Unsubscribe(viewer)
	<-viewer.C() // initial viewers count

	// Publish initial room + vitals + output.
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{Pkg: "Room.Info", Data: mustJSON(t, map[string]any{"name": "Market", "zone": "Midgaard"})}),
	})
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  2,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{Pkg: "Char.Vitals", Data: mustJSON(t, map[string]any{"hp": 100})}),
	})
	h.Flush(clk.Now())

	// Enable MaskMap: Room.Info must be stripped and suppressed, Char.Vitals and output still flow.
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  3,
		Code: mudcast.CodeStatus,
		Data: mustJSON(t, mudcast.StatusPayload{Mask: mudcast.MaskMap}),
	})
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  4,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{Pkg: "Room.Info", Data: mustJSON(t, map[string]any{"name": "Hidden Cave", "zone": "Underdark"})}),
	})
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  5,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{Pkg: "Char.Vitals", Data: mustJSON(t, map[string]any{"hp": 80})}),
	})
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  6,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "Still scrolling!\n"),
	})
	h.Flush(clk.Now())

	snap, _ := h.Snapshot("masked")
	if _, leaked := snap.GMCPLatest["Room.Info"]; leaked {
		t.Fatalf("Room.Info leaked under MaskMap")
	}
	if _, ok := snap.GMCPLatest["Char.Vitals"]; !ok {
		t.Fatalf("Char.Vitals missing under MaskMap")
	}
	if len(snap.Scrollback) != 1 || snap.Scrollback[0] != "Still scrolling!\n" {
		t.Fatalf("expected output to keep flowing under MaskMap, got %v", snap.Scrollback)
	}
	streams := h.Streams()
	if streams[0].RoomName != "" || streams[0].ZoneName != "" {
		t.Fatalf("directory leaked room/zone under MaskMap: %+v", streams[0])
	}

	// Drain viewer channel and verify no seq 4 (Room.Info) was delivered.
	for {
		select {
		case env := <-viewer.C():
			if env.Type == "frame" && env.Frame.Seq == 4 {
				t.Fatalf("suppressed Room.Info frame sent to viewer under MaskMap")
			}
		default:
			goto doneMap
		}
	}
doneMap:

	// Switch to MaskBlackout: both output and GMCP suppressed.
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  7,
		Code: mudcast.CodeStatus,
		Data: mustJSON(t, mudcast.StatusPayload{Mask: mudcast.MaskBlackout}),
	})
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  8,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "Should be blacked out.\n"),
	})
	_, _, _ = h.IngestFrame("masked", "sess-masked", mudcast.Frame{
		Seq:  9,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{Pkg: "Char.Vitals", Data: mustJSON(t, map[string]any{"hp": 10})}),
	})
	h.Flush(clk.Now())

	for {
		select {
		case env := <-viewer.C():
			if env.Type == "frame" && (env.Frame.Seq == 8 || env.Frame.Seq == 9) {
				t.Fatalf("frame seq=%d leaked to viewer under MaskBlackout", env.Frame.Seq)
			}
		default:
			return
		}
	}
}

func TestBatchIdempotencyAndDuplicateText(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	hello := mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("batch-stream", 0, true),
	}
	req := mudcast.BatchRequest{
		BatchID:   "batch-001",
		StreamID:  "batch-stream",
		SessionID: "sess-batch-stream",
		Hello:     &hello,
		Frames: []mudcast.Frame{
			{Seq: 1, DtMS: 10, Code: mudcast.CodeOutput, Data: mustJSON(t, "You hit the guard hard.\n")},
			{Seq: 2, DtMS: 20, Code: mudcast.CodeOutput, Data: mustJSON(t, "You hit the guard hard.\n")},
		},
	}

	ack1, err := mudcast.PostBatch(context.Background(), srv.Client(), srv.URL+"/v1/ingest/batch", req)
	if err != nil {
		t.Fatalf("first PostBatch: %v", err)
	}
	if ack1.Accepted != 2 || ack1.Deduplicated != 0 || ack1.HighestSeq != 2 {
		t.Fatalf("unexpected first ack: %+v", ack1)
	}

	// Retry exact same batch_id: must deduplicate all frames!
	ack2, err := mudcast.PostBatch(context.Background(), srv.Client(), srv.URL+"/v1/ingest/batch", req)
	if err != nil {
		t.Fatalf("retry PostBatch: %v", err)
	}
	if ack2.Accepted != 0 || ack2.Deduplicated != 2 || ack2.HighestSeq != 2 {
		t.Fatalf("unexpected retry ack: %+v", ack2)
	}

	// New batch_id with overlapping seq=2 and new seq=3: seq=2 deduped, seq=3 accepted.
	req2 := mudcast.BatchRequest{
		BatchID:   "batch-002",
		StreamID:  "batch-stream",
		SessionID: "sess-batch-stream",
		Frames: []mudcast.Frame{
			{Seq: 2, DtMS: 20, Code: mudcast.CodeOutput, Data: mustJSON(t, "You hit the guard hard.\n")},
			{Seq: 3, DtMS: 30, Code: mudcast.CodeOutput, Data: mustJSON(t, "You hit the guard hard.\n")},
		},
	}
	ack3, err := mudcast.PostBatch(context.Background(), srv.Client(), srv.URL+"/v1/ingest/batch", req2)
	if err != nil {
		t.Fatalf("overlap PostBatch: %v", err)
	}
	if ack3.Accepted != 1 || ack3.Deduplicated != 1 || ack3.HighestSeq != 3 {
		t.Fatalf("unexpected overlap ack: %+v", ack3)
	}

	// Distinct seq on a different pane is allowed even if seq <= main pane's highest.
	reqPane := mudcast.BatchRequest{
		BatchID:   "batch-003",
		StreamID:  "batch-stream",
		SessionID: "sess-batch-stream",
		Frames: []mudcast.Frame{
			{Seq: 1, DtMS: 5, Code: mudcast.CodeOutput, Pane: "chat", Data: mustJSON(t, "Chat line\n")},
		},
	}
	ackPane, err := mudcast.PostBatch(context.Background(), srv.Client(), srv.URL+"/v1/ingest/batch", reqPane)
	if err != nil {
		t.Fatalf("pane PostBatch: %v", err)
	}
	if ackPane.Accepted != 1 || ackPane.Deduplicated != 0 {
		t.Fatalf("expected chat pane seq=1 accepted, got %+v", ackPane)
	}

	h.Flush(clk.Now())

	snap, err := h.Snapshot("batch-stream")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	// Three identical combat lines + 1 chat line = 4 lines total.
	if len(snap.Scrollback) != 4 {
		t.Fatalf("expected 4 scrollback lines, got %d: %#v", len(snap.Scrollback), snap.Scrollback)
	}
}

func TestClipExportPermissionsAndNDJSON(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	// Stream with clips disabled -> 403 Forbidden.
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("no-clips", 0, false),
	})
	resp, err := http.Get(srv.URL + "/v1/streams/no-clips/clip.mcast")
	if err != nil {
		t.Fatalf("GET no-clips: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when allow_clips=false, got %d", resp.StatusCode)
	}

	// Stream with clips enabled -> valid NDJSON header + [dt, code, data(, pane)].
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("yes-clips", 0, true),
	})
	_, _, _ = h.IngestFrame("yes-clips", "sess-yes-clips", mudcast.Frame{
		Seq:  1,
		DtMS: 120,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "Hello world\n"),
	})
	_, _, _ = h.IngestFrame("yes-clips", "sess-yes-clips", mudcast.Frame{
		Seq:  2,
		DtMS: 45,
		Code: mudcast.CodeOutput,
		Pane: "sidebar",
		Data: mustJSON(t, "HP: 100\n"),
	})
	h.Flush(clk.Now())

	resp, err = http.Get(srv.URL + "/v1/streams/yes-clips/clip.mcast")
	if err != nil {
		t.Fatalf("GET yes-clips: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read clip body: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 NDJSON lines (header + 2 frames), got %d:\n%s", len(lines), buf.String())
	}

	var hdr mudcast.McastHeader
	if err := json.Unmarshal([]byte(lines[0]), &hdr); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if hdr.Format != "mcast" || hdr.Protocol != mudcast.ProtocolVersion {
		t.Fatalf("unexpected header: %+v", hdr)
	}

	var row1 []json.RawMessage
	if err := json.Unmarshal([]byte(lines[1]), &row1); err != nil {
		t.Fatalf("unmarshal row1: %v", err)
	}
	if len(row1) != 3 {
		t.Fatalf("expected 3 elements for default pane, got %d: %s", len(row1), lines[1])
	}

	var row2 []json.RawMessage
	if err := json.Unmarshal([]byte(lines[2]), &row2); err != nil {
		t.Fatalf("unmarshal row2: %v", err)
	}
	if len(row2) != 4 {
		t.Fatalf("expected 4 elements for non-default pane, got %d: %s", len(row2), lines[2])
	}
	var pane string
	if err := json.Unmarshal(row2[3], &pane); err != nil || pane != "sidebar" {
		t.Fatalf("expected pane=sidebar, got %s (err=%v)", row2[3], err)
	}
}

func TestScrollbackAndAgentLimits(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("limits", 0, true),
	})

	var big strings.Builder
	for i := 1; i <= 200; i++ {
		big.WriteString("line\n")
	}
	_, _, _ = h.IngestFrame("limits", "sess-limits", mudcast.Frame{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, big.String())})
	for i := 1; i <= 40; i++ {
		_, _, _ = h.IngestFrame("limits", "sess-limits", mudcast.Frame{
			Seq:  uint64(1 + i),
			Code: mudcast.CodeAgentTrace,
			Data: mustJSON(t, mudcast.AgentTracePayload{Step: i, Choice: "look"}),
		})
	}
	h.Flush(clk.Now())

	snap, _ := h.Snapshot("limits")
	if len(snap.Scrollback) != MaxScrollbackLines {
		t.Fatalf("expected %d scrollback lines, got %d", MaxScrollbackLines, len(snap.Scrollback))
	}
	if len(snap.RecentAgent) != MaxRecentAgent {
		t.Fatalf("expected %d agent traces, got %d", MaxRecentAgent, len(snap.RecentAgent))
	}
	if snap.RecentAgent[0].Step != 16 || snap.RecentAgent[MaxRecentAgent-1].Step != 40 {
		t.Fatalf("expected agent trace window [16..40], got [%d..%d]", snap.RecentAgent[0].Step, snap.RecentAgent[MaxRecentAgent-1].Step)
	}
}

func TestSlowViewerResyncFlag(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("slow", 0, true),
	})

	slowViewer, _, _ := h.Subscribe("slow")
	defer h.Unsubscribe(slowViewer)

	// Push more frames than ViewerBufferCap without reading from slowViewer.C().
	for i := 1; i <= ViewerBufferCap+20; i++ {
		_, _, _ = h.IngestFrame("slow", "sess-slow", mudcast.Frame{
			Seq:  uint64(i),
			Code: mudcast.CodeOutput,
			Data: mustJSON(t, "burst\n"),
		})
	}
	h.Flush(clk.Now())

	if !slowViewer.TakeResync() {
		t.Fatalf("expected slow viewer to be flagged for resync after channel overflow")
	}
	if slowViewer.TakeResync() {
		t.Fatalf("expected resync flag to be cleared after TakeResync")
	}
}

func TestEndToEndWSProducerToViewerRoundtrip(t *testing.T) {
	h := New(Config{MinDelaySec: 0})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	// Run periodic flush loop like production server.
	flushCtx, cancelFlush := context.WithCancel(context.Background())
	defer cancelFlush()
	go func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-flushCtx.Done():
				return
			case now := <-ticker.C:
				h.Flush(now)
			}
		}
	}()

	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Producer connects via sdk/go.DialWS.
	meta := testMeta("e2e-pippin", 0, true)
	prod, err := mudcast.DialWS(ctx, wsBase+"/v1/ingest", meta)
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer prod.Close(ctx, "stopped")

	if prod.Welcome().Protocol != mudcast.ProtocolVersion {
		t.Fatalf("unexpected welcome protocol: %+v", prod.Welcome())
	}

	// Verify CORS header on /v1/streams.
	resp, err := http.Get(srv.URL + "/v1/streams")
	if err != nil {
		t.Fatalf("GET /v1/streams: %v", err)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("expected CORS *, got %q", got)
	}
	var list []mudcast.StreamSummary
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("decode streams: %v", err)
	}
	resp.Body.Close()
	if len(list) != 1 || list[0].StreamID != "e2e-pippin" {
		t.Fatalf("unexpected streams list: %+v", list)
	}

	// 2. Viewer connects via WebSocket to /v1/watch/{id}.
	vconn, _, err := websocket.Dial(ctx, wsBase+"/v1/watch/e2e-pippin", nil)
	if err != nil {
		t.Fatalf("viewer Dial: %v", err)
	}
	defer vconn.Close(websocket.StatusNormalClosure, "done")

	var initEnv mudcast.WatchEnvelope
	if err := wsjson.Read(ctx, vconn, &initEnv); err != nil {
		t.Fatalf("read init: %v", err)
	}
	if initEnv.Type != "init" || initEnv.Init == nil {
		t.Fatalf("expected init envelope, got %+v", initEnv)
	}
	if initEnv.Init.Meta.StreamID != "e2e-pippin" {
		t.Fatalf("unexpected init stream_id: %q", initEnv.Init.Meta.StreamID)
	}

	// 3. Producer emits Room.Info, agent trace, and ANSI output.
	if err := prod.EmitGMCP(ctx, "Room.Info", map[string]any{"name": "The Bakery", "zone": "Midgaard"}, ""); err != nil {
		t.Fatalf("EmitGMCP: %v", err)
	}
	if err := prod.EmitAgentTrace(ctx, mudcast.AgentTracePayload{Step: 1, Choice: "buy bread"}, ""); err != nil {
		t.Fatalf("EmitAgentTrace: %v", err)
	}
	if err := prod.EmitOutput(ctx, []byte("\x1b[1;32mYou buy a loaf of bread.\x1b[0m\r\n"), ""); err != nil {
		t.Fatalf("EmitOutput: %v", err)
	}

	// 4. Viewer receives all three frames (ignoring viewer count envelopes).
	var gotGMCP, gotAgent, gotOutput bool
	for !(gotGMCP && gotAgent && gotOutput) {
		var env mudcast.WatchEnvelope
		if err := wsjson.Read(ctx, vconn, &env); err != nil {
			t.Fatalf("viewer read frame: %v (got gmcp=%v agent=%v output=%v)", err, gotGMCP, gotAgent, gotOutput)
		}
		if env.Type != "frame" || env.Frame == nil {
			continue
		}
		switch env.Frame.Code {
		case mudcast.CodeGMCP:
			var gp mudcast.GMCPPayload
			if err := json.Unmarshal(env.Frame.Data, &gp); err != nil {
				t.Fatalf("unmarshal gmcp: %v", err)
			}
			if gp.Pkg == "Room.Info" {
				gotGMCP = true
			}
		case mudcast.CodeAgentTrace:
			var tr mudcast.AgentTracePayload
			if err := json.Unmarshal(env.Frame.Data, &tr); err != nil {
				t.Fatalf("unmarshal agent: %v", err)
			}
			if tr.Choice == "buy bread" {
				gotAgent = true
			}
		case mudcast.CodeOutput:
			var text string
			if err := json.Unmarshal(env.Frame.Data, &text); err != nil {
				t.Fatalf("unmarshal output: %v", err)
			}
			if strings.Contains(text, "You buy a loaf of bread.") {
				gotOutput = true
			}
		}
	}
}

func TestDelayIncreaseNoLeak(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{MinDelaySec: 5, Now: clk.Now})

	_, err := h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("dyn-delay", 10, true),
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	// Frame 1 at t=0 with delay=10s -> publishes at t=10s.
	_, _, _ = h.IngestFrame("dyn-delay", "sess-dyn-delay", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "before\n"),
	})

	// At t=1s, producer increases delay to 30s -> ingestDelay immediately becomes 30s,
	// and everything still queued, including frame 1, is held to the new horizon. The stream is not public yet,
	// so its publication start and reported delay move too.
	clk.Advance(1 * time.Second)
	_, _, _ = h.IngestFrame("dyn-delay", "sess-dyn-delay", mudcast.Frame{
		Seq:  2,
		Code: mudcast.CodeStatus,
		Data: mustJSON(t, mudcast.StatusPayload{DelaySec: 30}),
	})
	_, _, _ = h.IngestFrame("dyn-delay", "sess-dyn-delay", mudcast.Frame{
		Seq:  3,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "secret-after-increase\n"),
	})

	// At t=10s (the old deadline) frame 1 is younger than the new delay and stays hidden.
	h.Flush(clk.Advance(9 * time.Second))
	snap, _ := h.Snapshot("dyn-delay")
	if snap.EffectiveDelay != 30 || snap.State != StateStarting || len(snap.Scrollback) != 0 {
		t.Fatalf("queued frame leaked under the old delay: %+v", snap)
	}

	// At t=30s frame 1 publishes; frame 3 MUST still be hidden (scheduled for t=31s).
	h.Flush(clk.Advance(20 * time.Second))
	snap, _ = h.Snapshot("dyn-delay")
	if snap.LastSeq != 1 || len(snap.Scrollback) != 1 || snap.Scrollback[0] != "before\n" {
		t.Fatalf("frame leaked early at t=30s: last_seq=%d scrollback=%#v", snap.LastSeq, snap.Scrollback)
	}

	// At t=31s, status and frame 3 publish together and effectiveDelay updates to 30.
	h.Flush(clk.Advance(1 * time.Second))
	snap, _ = h.Snapshot("dyn-delay")
	if snap.EffectiveDelay != 30 {
		t.Fatalf("expected effective_delay_sec=30 at t=31s, got %d", snap.EffectiveDelay)
	}
	if snap.LastSeq != 3 || len(snap.Scrollback) != 2 || snap.Scrollback[1] != "secret-after-increase\n" {
		t.Fatalf("unexpected state at t=31s: %+v", snap)
	}
}

func TestBlackoutSuppressesAgentAndMarker(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("blk", 0, true),
	})

	viewer, _, _ := h.Subscribe("blk")
	defer h.Unsubscribe(viewer)
	<-viewer.C() // viewers count

	// Seed Room.Info before blackout.
	_, _, _ = h.IngestFrame("blk", "sess-blk", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{Pkg: "Room.Info", Data: mustJSON(t, map[string]any{"name": "Secret", "zone": "Vault"})}),
	})
	h.Flush(clk.Now())

	// Enter blackout.
	_, _, _ = h.IngestFrame("blk", "sess-blk", mudcast.Frame{
		Seq:  2,
		Code: mudcast.CodeStatus,
		Data: mustJSON(t, mudcast.StatusPayload{Mask: mudcast.MaskBlackout}),
	})
	_, _, _ = h.IngestFrame("blk", "sess-blk", mudcast.Frame{
		Seq:  3,
		Code: mudcast.CodeAgentTrace,
		Data: mustJSON(t, mudcast.AgentTracePayload{Step: 99, Choice: "whisper secret"}),
	})
	_, _, _ = h.IngestFrame("blk", "sess-blk", mudcast.Frame{
		Seq:  4,
		Code: mudcast.CodeMarker,
		Data: mustJSON(t, mudcast.MarkerPayload{Label: "secret marker", Kind: "chapter"}),
	})
	h.Flush(clk.Now())

	// Verify neither seq 3 nor seq 4 reached viewer.
	for {
		select {
		case env := <-viewer.C():
			if env.Type == "frame" && (env.Frame.Seq == 3 || env.Frame.Seq == 4) {
				t.Fatalf("blackout leaked frame seq=%d code=%s to viewer", env.Frame.Seq, env.Frame.Code)
			}
		default:
			goto drained
		}
	}
drained:

	// Verify clip export has neither seq 3 nor seq 4.
	_, frames, err := h.ExportClip("blk")
	if err != nil {
		t.Fatalf("ExportClip: %v", err)
	}
	for _, f := range frames {
		if f.Seq == 3 || f.Seq == 4 {
			t.Fatalf("blackout leaked frame seq=%d code=%s into clip", f.Seq, f.Code)
		}
	}

	// Un-blackout and confirm Room.Info was deleted (does not reappear) and recentAgent is empty.
	_, _, _ = h.IngestFrame("blk", "sess-blk", mudcast.Frame{
		Seq:  5,
		Code: mudcast.CodeStatus,
		Data: mustJSON(t, mudcast.StatusPayload{Mask: mudcast.MaskNone}),
	})
	h.Flush(clk.Now())
	snap, _ := h.Snapshot("blk")
	if _, leaked := snap.GMCPLatest["Room.Info"]; leaked {
		t.Fatalf("Room.Info reappeared after leaving blackout")
	}
	if len(snap.RecentAgent) != 0 {
		t.Fatalf("recentAgent leaked agent trace recorded during blackout: %#v", snap.RecentAgent)
	}
}

func TestPanicDeletesRoomInfo(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("panic-room", 0, true),
	})

	_, _, _ = h.IngestFrame("panic-room", "sess-panic-room", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodeGMCP,
		Data: mustJSON(t, mudcast.GMCPPayload{Pkg: "Room.Info", Data: mustJSON(t, map[string]any{"name": "Vault", "zone": "Keep"})}),
	})
	h.Flush(clk.Now())

	_, _, _ = h.IngestFrame("panic-room", "sess-panic-room", mudcast.Frame{
		Seq:  2,
		Code: mudcast.CodePanic,
		Data: mustJSON(t, mudcast.PanicPayload{Reason: "oops"}),
	})
	_, _, _ = h.IngestFrame("panic-room", "sess-panic-room", mudcast.Frame{
		Seq:  3,
		Code: mudcast.CodeStatus,
		Data: mustJSON(t, mudcast.StatusPayload{Mask: mudcast.MaskNone}),
	})
	h.Flush(clk.Now())

	snap, _ := h.Snapshot("panic-room")
	if _, leaked := snap.GMCPLatest["Room.Info"]; leaked {
		t.Fatalf("Room.Info reappeared after panic purge")
	}
}

func TestVerifiedMUDForcedFalseByDefault(t *testing.T) {
	hDefault := New(Config{})
	_, err := hDefault.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("ws-untrusted", 0, true),
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}
	snap, _ := hDefault.Snapshot("ws-untrusted")
	if snap.Meta.Capabilities.VerifiedMUD {
		t.Fatalf("expected VerifiedMUD=false by default on RegisterStream")
	}

	batchHello := mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("batch-untrusted", 0, true),
	}
	if _, err := hDefault.IngestBatch(mudcast.BatchRequest{
		BatchID:   "b1",
		StreamID:  "batch-untrusted",
		SessionID: "sess-batch-untrusted",
		Hello:     &batchHello,
	}); err != nil {
		t.Fatalf("IngestBatch: %v", err)
	}
	snap, _ = hDefault.Snapshot("batch-untrusted")
	if snap.Meta.Capabilities.VerifiedMUD {
		t.Fatalf("expected VerifiedMUD=false by default on IngestBatch")
	}

	hDev := New(Config{AllowDevVerified: true})
	_, _ = hDev.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("ws-dev", 0, true),
	})
	snap, _ = hDev.Snapshot("ws-dev")
	if !snap.Meta.Capabilities.VerifiedMUD {
		t.Fatalf("expected VerifiedMUD=true when AllowDevVerified is enabled")
	}
}

func TestAtomicResync(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("resync", 0, true),
	})

	v, _, err := h.Subscribe("resync")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer h.Unsubscribe(v)

	for i := 1; i <= ViewerBufferCap+20; i++ {
		_, _, _ = h.IngestFrame("resync", "sess-resync", mudcast.Frame{
			Seq:  uint64(i),
			Code: mudcast.CodeOutput,
			Data: mustJSON(t, "burst\n"),
		})
	}
	h.Flush(clk.Now())

	if !v.NeedsResync() {
		t.Fatalf("expected NeedsResync()=true after overflow")
	}

	fresh, ok := h.Resync(v)
	if !ok {
		t.Fatalf("expected Resync to succeed")
	}
	if v.NeedsResync() {
		t.Fatalf("expected Resync to clear needsResync flag")
	}
	if len(v.C()) != 0 {
		t.Fatalf("expected Resync to drain viewer channel, got %d remaining", len(v.C()))
	}
	if fresh.LastSeq != uint64(ViewerBufferCap+20) {
		t.Fatalf("expected fresh LastSeq=%d, got %d", ViewerBufferCap+20, fresh.LastSeq)
	}
}

func TestStaleSessionDisconnectAndIngestIgnored(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})

	m1 := testMeta("takeover", 0, true)
	m1.SessionID = "sess-old"
	_, _ = h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m1})

	m2 := testMeta("takeover", 0, true)
	m2.SessionID = "sess-new"
	_, _ = h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m2})

	// Stale producer disconnects: must NOT flip new session to reconnecting.
	h.MarkProducerDisconnected("takeover", "sess-old")
	snap, _ := h.Snapshot("takeover")
	if snap.State != "live" {
		t.Fatalf("stale disconnect mutated new session state to %q", snap.State)
	}

	// Stale producer frame ingest must fail with ErrStaleSession.
	_, _, err := h.IngestFrame("takeover", "sess-old", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "hijack\n"),
	})
	if err != ErrStaleSession {
		t.Fatalf("expected ErrStaleSession, got %v", err)
	}
}

func TestDelayedDisconnectAndResumeNoImmediateMutation(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})

	m := testMeta("del-conn", 30, true)
	m.Title = "Original Title"
	_, _ = h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m})

	// Establish a published session before exercising delayed disconnect.
	h.Flush(clk.Advance(30 * time.Second))
	h.MarkProducerDisconnected("del-conn", "sess-del-conn")
	snap, _ := h.Snapshot("del-conn")
	if snap.State != "live" {
		t.Fatalf("expected delayed disconnect to stay live at t_now, got %q", snap.State)
	}

	// Resume before delay expires with changed title and delay: published state must NOT change at t_now.
	m2 := m
	m2.Title = "New Title"
	m2.DelaySec = 60
	_, err := h.RegisterStream(mudcast.HelloMessage{
		Type:          "hello",
		Protocol:      mudcast.ProtocolVersion,
		Meta:          m2,
		ResumeFromSeq: 1,
	})
	if err != nil {
		t.Fatalf("resume RegisterStream: %v", err)
	}
	snap, _ = h.Snapshot("del-conn")
	if snap.Meta.Title != "Original Title" || snap.EffectiveDelay != 30 {
		t.Fatalf("resume overwrote published state at t_now: title=%q delay=%d", snap.Meta.Title, snap.EffectiveDelay)
	}

	// The increase to 60s also holds the already-queued reconnecting status: nothing changes until t+60s.
	h.Flush(clk.Advance(60*time.Second - time.Millisecond))
	snap, _ = h.Snapshot("del-conn")
	if snap.State != "live" || snap.EffectiveDelay != 30 {
		t.Fatalf("queued status published under the old delay: state=%q delay=%d", snap.State, snap.EffectiveDelay)
	}

	// At t+60s, reconnecting and then the resumed live status (with delay=60) cross t_pub in order.
	h.Flush(clk.Advance(time.Millisecond))
	snap, _ = h.Snapshot("del-conn")
	if snap.State != "live" || snap.EffectiveDelay != 60 {
		t.Fatalf("expected state=live and delay=60 at t+60s, got state=%q delay=%d", snap.State, snap.EffectiveDelay)
	}
}

func TestStatusStoppedNormalizedAndPlayURLInClip(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})

	m := testMeta("meta-check", 0, true)
	m.PlayURL = "https://darkpawns.org/play"
	_, _ = h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m})

	v, _, _ := h.Subscribe("meta-check")
	defer h.Unsubscribe(v)
	<-v.C()

	_, _, _ = h.IngestFrame("meta-check", "sess-meta-check", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodeStatus,
		Data: mustJSON(t, mudcast.StatusPayload{State: "stopped"}),
	})
	h.Flush(clk.Now())

	env := <-v.C()
	var st mudcast.StatusPayload
	if err := json.Unmarshal(env.Frame.Data, &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if st.State != "ended" {
		t.Fatalf("expected normalized state=ended, got %q", st.State)
	}

	hdr, _, err := h.ExportClip("meta-check")
	if err != nil {
		t.Fatalf("ExportClip: %v", err)
	}
	if hdr.PlayURL != "https://darkpawns.org/play" {
		t.Fatalf("expected McastHeader.PlayURL preserved, got %q", hdr.PlayURL)
	}
}

func TestIngestCORSAndOriginProtection(t *testing.T) {
	h := New(Config{})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	// Cross-origin POST to /v1/ingest/batch must be rejected with 403 and no ACAO *.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/ingest/batch", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("batch cross-origin request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin batch ingest, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unexpected ACAO header on /v1/ingest/batch: %q", got)
	}

	// Cross-origin WS upgrade to /v1/ingest must fail.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ingest"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, wsResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"https://evil.example"}},
	})
	if err == nil {
		t.Fatalf("expected cross-origin /v1/ingest WS dial to fail")
	}
	if wsResp != nil && wsResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin WS ingest, got %d", wsResp.StatusCode)
	}
}

func TestDialWSReturnsHubError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")
		var env mudcast.IngestEnvelope
		_ = wsjson.Read(r.Context(), conn, &env)
		_ = writeWSError(r.Context(), conn, "auth_failed", "bad stream token", false)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := mudcast.DialWS(ctx, wsURL, testMeta("rejected", 0, true))
	if err == nil {
		t.Fatalf("expected DialWS to return error on hub error frame")
	}
	if !strings.Contains(err.Error(), "auth_failed") || !strings.Contains(err.Error(), "bad stream token") {
		t.Fatalf("expected error code and message in error, got: %v", err)
	}
}

func TestScrollbackPartialBoundAndNewlines(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	_, _ = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta:     testMeta("partial", 0, true),
	})

	longPrompt := strings.Repeat("x", MaxScrollbackPartialBytes+500)
	_, _, _ = h.IngestFrame("partial", "sess-partial", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodeOutput,
		Data: mustJSON(t, "complete\n"+longPrompt),
	})
	h.Flush(clk.Now())

	snap, _ := h.Snapshot("partial")
	if len(snap.Scrollback) != 2 {
		t.Fatalf("expected 2 entries (complete + partial), got %d", len(snap.Scrollback))
	}
	if snap.Scrollback[0] != "complete\n" {
		t.Fatalf("expected trailing newline on complete line, got %q", snap.Scrollback[0])
	}
	if len(snap.Scrollback[1]) != MaxScrollbackPartialBytes {
		t.Fatalf("expected partial capped at %d bytes, got %d", MaxScrollbackPartialBytes, len(snap.Scrollback[1]))
	}
	if strings.HasSuffix(snap.Scrollback[1], "\n") {
		t.Fatalf("partial prompt should not end with newline")
	}
}
