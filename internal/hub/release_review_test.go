package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// clientAccepts mirrors @mudcast/core MUDcastClient._applyFrame on the default pane: numbered frames at or
// below the pane cursor are discarded as duplicates; seq 0 is unnumbered and always applied.
func clientAccepts(seq, lastSeqMain uint64) bool {
	return seq == 0 || seq > lastSeqMain
}

func drainFrames(t *testing.T, v *Viewer) []mudcast.Frame {
	t.Helper()
	var out []mudcast.Frame
	for {
		select {
		case env, ok := <-v.C():
			if !ok {
				return out
			}
			if env.Frame != nil {
				out = append(out, *env.Frame)
			}
		default:
			return out
		}
	}
}

// A restarted producer may resend panic with a seq the published timeline has already passed. The immediate
// blackout status must still be deliverable to consumers that drop stale seqs (previously it carried the
// stale seq and was silently discarded, leaving viewers on a frozen pre-panic screen with no blackout).
// Stronger still: the status is hub-generated and never carries the producer's seq, stale or fresh. A
// viewer must not learn how far the producer's sequence has advanced (a measure of unseen output); only the
// producer's own ingest cursor (welcome/batch ack) advances.
func TestReviewStaleSeqPanicStatusIsDeliverable(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("sp", 30, true))
	if _, _, err := h.IngestFrame("sp", "sess-sp", mudcast.Frame{Seq: 1000, Code: mudcast.CodeOutput, Data: mustJSON(t, "old\n")}); err != nil {
		t.Fatal(err)
	}
	h.Flush(clk.Advance(31 * time.Second))
	if snap, _ := h.Snapshot("sp"); snap.LastSeq != 1000 || len(snap.Scrollback) != 1 {
		t.Fatalf("setup: lastSeq=%d scrollback=%q", snap.LastSeq, snap.Scrollback)
	}
	v, _, err := h.Subscribe("sp")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Unsubscribe(v)
	drainFrames(t, v)

	acc, dedup, err := h.IngestFrame("sp", "sess-sp", mudcast.Frame{Seq: 3, Code: mudcast.CodePanic})
	if !acc || dedup || err != nil {
		t.Fatalf("stale-seq panic dropped: acc=%v dedup=%v err=%v", acc, dedup, err)
	}
	frames := drainFrames(t, v)
	if len(frames) != 1 || frames[0].Code != mudcast.CodeStatus {
		t.Fatalf("expected exactly one blackout status, got %+v", frames)
	}
	if !clientAccepts(frames[0].Seq, 1000) {
		t.Fatalf("blackout status seq=%d would be dropped by consumers (main cursor 1000)", frames[0].Seq)
	}
	if frames[0].Seq != 0 {
		t.Fatalf("stale-seq panic status must be renumbered 0, got %d", frames[0].Seq)
	}
	if !strings.Contains(string(frames[0].Data), mudcast.MaskBlackout) {
		t.Fatalf("status payload: %s", frames[0].Data)
	}
	if snap, _ := h.Snapshot("sp"); snap.Mask != mudcast.MaskBlackout || snap.LastSeq != 1000 {
		t.Fatalf("mask=%q lastSeq=%d", snap.Mask, snap.LastSeq)
	}

	// A fresh seq is not echoed either: unnumbered, hub-generated, deliverable, and the published cursor
	// does not move. Only the producer's own ingest cursor advances.
	if _, _, err := h.IngestFrame("sp", "sess-sp", mudcast.Frame{Seq: 1001, Code: mudcast.CodePanic}); err != nil {
		t.Fatal(err)
	}
	frames = drainFrames(t, v)
	if len(frames) != 1 || frames[0].Code != mudcast.CodeStatus {
		t.Fatalf("fresh-seq panic status: %+v", frames)
	}
	if f := frames[0]; f.Seq != 0 || f.DtMS != 0 || f.Pane != mudcast.DefaultPane || !clientAccepts(f.Seq, 1000) {
		t.Fatalf("fresh-seq panic status must be unnumbered and hub-generated, got %+v", f)
	}
	if snap, _ := h.Snapshot("sp"); snap.LastSeq != 1000 {
		t.Fatalf("lastSeq=%d, want 1000", snap.LastSeq)
	}
	h.mu.Lock()
	producerCursor := h.streams["sp"].highestIngestSeqLocked()
	h.mu.Unlock()
	if producerCursor != 1001 {
		t.Fatalf("producer cursor=%d, want 1001 (the ack and resume welcome still echo it)", producerCursor)
	}
	// The .mcast ring holds the same unnumbered status: no consumer surface discloses the sequence.
	if _, clip, err := h.ExportClip("sp"); err != nil {
		t.Fatal(err)
	} else {
		for _, f := range clip {
			if f.Code == mudcast.CodeStatus && f.Seq != 0 {
				t.Fatalf("clip carries a numbered hub status: %+v", f)
			}
		}
	}

	// Before publication start, neither the panic status nor the snapshot carries producer seq or pane.
	{
		h := New(Config{Now: tlClock().Now})
		m := testMeta("pre", 90, true)
		if _, err := h.IngestBatch(mudcast.BatchRequest{StreamID: "pre", SessionID: m.SessionID,
			Hello: &mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m}}); err != nil {
			t.Fatal(err)
		}
		v, _, err := h.Subscribe("pre")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := h.IngestFrame("pre", m.SessionID, mudcast.Frame{Seq: 77, Pane: "secret-pane", DtMS: 5,
			Code: mudcast.CodePanic}); err != nil {
			t.Fatal(err)
		}
		statuses := 0
		for len(v.ch) > 0 {
			if f := (<-v.ch).Frame; f != nil {
				statuses++
				if f.Seq != 0 || f.DtMS != 0 || f.Pane != mudcast.DefaultPane || f.Code != mudcast.CodeStatus {
					t.Fatalf("producer fields sent before horizon: %+v", f)
				}
			}
		}
		if snap, _ := h.Snapshot("pre"); statuses != 1 || snap.LastSeq != 0 || snap.State != StateStarting {
			t.Fatalf("statuses=%d lastSeq=%d state=%q", statuses, snap.LastSeq, snap.State)
		}
	}

	// Fresh on its own low-seq pane: still unnumbered, and it never moves the published cursor.
	if _, _, err := h.IngestFrame("sp", "sess-sp", mudcast.Frame{Seq: 5, Pane: "hud", Code: mudcast.CodePanic}); err != nil {
		t.Fatal(err)
	}
	frames = drainFrames(t, v)
	if len(frames) != 1 || frames[0].Seq != 0 || !clientAccepts(frames[0].Seq, 1000) {
		t.Fatalf("low-seq pane panic status: %+v", frames)
	}
}

// If the bearer token is revoked or expires in the window after registration succeeded but before the handler's
// re-check, the handler must release the producer lease. Otherwise Flush never retires the producer (it only
// does so for nil producers), so the stream is advertised "live" forever and is never evicted.
func TestReviewPostRegisterRevocationDoesNotStrandLiveStream(t *testing.T) {
	h, clk, srv := ingestTestHub(t)
	ctx := context.Background()
	dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	sid, err := h.Pairing().Approve(dc.UserCode, "alice")
	if err != nil {
		t.Fatal(err)
	}
	tok, status := h.Pairing().Poll(dc.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("poll status %d", status)
	}
	base := clk.Now()
	expired := base.AddDate(10, 0, 0)
	// authorizeIngest (1) and registerProducer (2) see a valid token; the post-registration re-check (3)
	// sees it expired. The test asserts the dial succeeds so the stranded path is really exercised.
	var calls atomic.Int32
	h.Pairing().Now = func() time.Time {
		if calls.Add(1) >= 3 {
			return expired
		}
		return base
	}

	// The handler rejects the handshake on its post-registration re-check (that message text is unique to this
	// path), so the dial fails; the stream must not be left holding the abandoned lease.
	if _, err := mudcast.DialWSWithToken(ctx, ingestURL(srv), tok.AccessToken, testMeta("x", 0, true)); err == nil {
		t.Fatal("dial unexpectedly succeeded; token expiry window was not hit")
	} else if !strings.Contains(err.Error(), "revoked or expired") {
		t.Fatalf("dial: %v (not the post-register re-check path)", err)
	}

	// The released producer lets the reconnect grace run its course to "ended".
	h.Flush(base.Add(DefaultReconnectGrace + time.Second))
	for _, s := range h.Streams() {
		if s.StreamID == sid && s.State != StateEnded {
			t.Fatalf("stream stranded as %q after its revoked producer was disconnected", s.State)
		}
	}
	snap, err := h.Snapshot(sid)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.State != StateEnded {
		t.Fatalf("snapshot state %q, want %q", snap.State, StateEnded)
	}
}

// sessionlessOpeningBatch builds an opening batch from a producer that sets no session_id: MaxPendingFrames
// small frames (which fill the delay queue exactly) followed by one private frame on its own pane that is rejected
// until the queue has drained.
func sessionlessOpeningBatch(t *testing.T, streamID, fill string) mudcast.BatchRequest {
	t.Helper()
	m := testMeta(streamID, 30, true)
	m.SessionID = ""
	req := mudcast.BatchRequest{
		StreamID: streamID,
		BatchID:  "open-1",
		Hello:    &mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m},
	}
	for i := 1; i <= MaxPendingFrames+1; i++ {
		text := fmt.Sprintf("%s %d\n", fill, i)
		frame := mudcast.Frame{Seq: uint64(i), Code: mudcast.CodeOutput, Data: mustJSON(t, text)}
		if i == MaxPendingFrames+1 {
			// Its own pane: a later panic on "main" cannot make it stale, so a retry under blackout must rely on
			// suppression rather than sequence dedup.
			frame.Data = mustJSON(t, secretSentinel+"\n")
			frame.Pane = "tail"
		}
		req.Frames = append(req.Frames, frame)
	}
	return req
}

// A partially rejected opening batch from a sessionless producer is deliberately not recorded as seen, so
// its retry reaches the hello again. The retry must resume the very same stream: nothing already queued is
// re-queued or dropped, the publication horizon is not re-armed and viewers are not re-initialised.
func TestReviewSessionlessOpeningBatchPartialRetryResumes(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	req := sessionlessOpeningBatch(t, "sl", "line")
	ack, err := h.IngestBatch(req)
	if !errors.Is(err, ErrPendingOverflow) || ack.Accepted != MaxPendingFrames || ack.Deduplicated != 0 {
		t.Fatalf("opening batch: ack=%+v err=%v", ack, err)
	}
	s0 := h.streams["sl"]
	publicAt := s0.publicAt
	v, _, err := h.Subscribe("sl")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Unsubscribe(v)
	drainFrames(t, v)

	// Identical retry while the queue is still full: a resume, not a replacement.
	ack, err = h.IngestBatch(req)
	if !errors.Is(err, ErrPendingOverflow) || ack.Accepted != 0 || ack.Deduplicated != MaxPendingFrames {
		t.Fatalf("retry while full: ack=%+v err=%v", ack, err)
	}
	if s := h.streams["sl"]; s != s0 || !s.publicAt.Equal(publicAt) || s.pendingLen() != MaxPendingFrames || s.mask != mudcast.MaskNone {
		t.Fatalf("retry replaced or re-queued the stream: same=%v publicAtMoved=%v pending=%d mask=%q",
			s == s0, !s.publicAt.Equal(publicAt), s.pendingLen(), s.mask)
	}
	if env := drainFrames(t, v); len(env) != 0 {
		t.Fatalf("retry fanned out to viewers: %+v", env)
	}
	if snap, _ := h.Snapshot("sl"); snap.State != StateStarting || snap.LastSeq != 0 || len(snap.Scrollback) != 0 {
		t.Fatalf("retry changed the pre-start snapshot: %+v", snap)
	}

	// Once the horizon has passed the queue drains; the same retry accepts exactly the rejected tail.
	h.Flush(clk.Advance(31 * time.Second))
	ack, err = h.IngestBatch(req)
	if err != nil || ack.Accepted != 1 || ack.Deduplicated != MaxPendingFrames {
		t.Fatalf("retry after drain: ack=%+v err=%v", ack, err)
	}
	if h.streams["sl"] != s0 {
		t.Fatal("retry replaced the stream")
	}
	h.Flush(clk.Advance(30 * time.Second))
	snap, _ := h.Snapshot("sl")
	if snap.State != StateLive || snap.LastSeq != MaxPendingFrames+1 || len(snap.Scrollback) != MaxScrollbackLines ||
		snap.Scrollback[len(snap.Scrollback)-1] != secretSentinel+"\n" {
		t.Fatalf("snapshot after retry: state=%q lastSeq=%d lines=%d last=%q", snap.State, snap.LastSeq,
			len(snap.Scrollback), snap.Scrollback[len(snap.Scrollback)-1])
	}
	_, clip, err := h.ExportClip("sl")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, f := range clip {
		if f.Code == mudcast.CodeOutput {
			seen[string(f.Data)]++
		}
	}
	if len(seen) != MaxPendingFrames+1 {
		t.Fatalf("clip holds %d distinct output frames, want %d (input dropped or replayed)", len(seen), MaxPendingFrames+1)
	}
	for data, n := range seen {
		if n != 1 {
			t.Fatalf("frame %s published %d times", data, n)
		}
	}
	// Fully accepted at last, the batch id is recorded: a further identical post is a pure dedup.
	ack, err = h.IngestBatch(req)
	if err != nil || ack.Accepted != 0 || ack.Deduplicated != MaxPendingFrames+1 || h.streams["sl"].pendingLen() != 0 {
		t.Fatalf("post-acceptance retry: ack=%+v err=%v pending=%d", ack, err, h.streams["sl"].pendingLen())
	}
}

// If the producer purges between a partially accepted opening batch and its retry, the retry must not
// replay what the purge discarded. Replacing the stream (the old behaviour) restarted it with mask none and
// re-queued every frame from scratch, publishing content the producer had already purged.
func TestReviewSessionlessOpeningBatchRetryAfterPanicDoesNotReplay(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	req := sessionlessOpeningBatch(t, "sl2", "x")
	if ack, err := h.IngestBatch(req); !errors.Is(err, ErrPendingOverflow) || ack.Accepted != MaxPendingFrames {
		t.Fatalf("opening batch: ack=%+v err=%v", ack, err)
	}
	s0 := h.streams["sl2"]
	v, _, err := h.Subscribe("sl2")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Unsubscribe(v)
	drainFrames(t, v)

	// The producer continues sessionless (resume_from_seq) and purges; the stream keeps its session.
	cont := *req.Hello
	cont.ResumeFromSeq = 1
	if _, err := h.IngestBatch(mudcast.BatchRequest{StreamID: "sl2", BatchID: "panic-1", Hello: &cont,
		Frames: []mudcast.Frame{{Seq: MaxPendingFrames + 2, Code: mudcast.CodePanic}}}); err != nil {
		t.Fatal(err)
	}
	if h.streams["sl2"] != s0 || s0.pendingLen() != 0 || s0.mask != mudcast.MaskBlackout {
		t.Fatalf("panic via sessionless resume: same=%v pending=%d mask=%q", h.streams["sl2"] == s0, s0.pendingLen(), s0.mask)
	}
	if frames := drainFrames(t, v); len(frames) != 1 || frames[0].Seq != 0 || frames[0].Code != mudcast.CodeStatus {
		t.Fatalf("expected one unnumbered blackout status, got %+v", frames)
	}

	// Identical retry of the opening batch under blackout: queued frames dedup, the rejected tail is
	// consumed and suppressed, nothing is queued.
	ack, err := h.IngestBatch(req)
	if err != nil || ack.Accepted != 1 || ack.Deduplicated != MaxPendingFrames {
		t.Fatalf("retry after panic: ack=%+v err=%v", ack, err)
	}
	if h.streams["sl2"] != s0 || s0.ingestMask != mudcast.MaskBlackout || s0.pendingLen() != 0 {
		t.Fatalf("retry replaced or re-queued: same=%v mask=%q pending=%d", h.streams["sl2"] == s0, s0.ingestMask, s0.pendingLen())
	}
	h.Flush(clk.Advance(31 * time.Second))
	if snap, _ := h.Snapshot("sl2"); snap.Mask != mudcast.MaskBlackout || snap.LastSeq != 0 || len(snap.Scrollback) != 0 {
		t.Fatalf("snapshot after retry: mask=%q lastSeq=%d scrollback=%q", snap.Mask, snap.LastSeq, snap.Scrollback)
	}
	assertNoSentinel(t, h, "sl2", v)
	if env := drainFrames(t, v); len(env) != 0 {
		t.Fatalf("retry replayed frames to viewers: %+v", env)
	}
	if _, clip, err := h.ExportClip("sl2"); err != nil || len(clip) != 1 || clip[0].Seq != 0 || clip[0].Code != mudcast.CodeStatus {
		t.Fatalf("clip after retry: err=%v frames=%+v", err, clip)
	}
}

// Oversized fields are bounded before anything is retained: a panic with an oversized pane still purges but
// never stores the pane as a sequence key, oversized hello strings are rejected (not truncated) on both
// transports, and the snapshot side-stores (scrollback bytes, GMCP keys/values, agent traces) are capped
// without touching the published stream.
func TestReviewOversizedFieldsBoundedBeforeStoring(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("bounds", 0, true))
	s := h.streams["bounds"]
	huge := strings.Repeat("p", 4096)

	acc, dedup, err := h.IngestFrame("bounds", "sess-bounds", mudcast.Frame{Seq: 7, Pane: huge, Code: mudcast.CodePanic})
	if !acc || dedup || err != nil {
		t.Fatalf("oversized-pane panic: acc=%v dedup=%v err=%v", acc, dedup, err)
	}
	if s.mask != mudcast.MaskBlackout || len(s.ingestHighestSeq) != 0 {
		t.Fatalf("panic must purge without retaining the pane: mask=%q panes=%d", s.mask, len(s.ingestHighestSeq))
	}
	if _, _, err := h.IngestFrame("bounds", "sess-bounds", mudcast.Frame{Seq: 1, Pane: huge, Code: mudcast.CodeResize}); !errors.Is(err, ErrInvalidHello) || len(s.ingestHighestSeq) != 0 {
		t.Fatalf("oversized pane on a normal frame: err=%v panes=%d", err, len(s.ingestHighestSeq))
	}
	// A valid pane still advances the producer's own cursor.
	if _, _, err := h.IngestFrame("bounds", "sess-bounds", mudcast.Frame{Seq: 9, Pane: "hud", Code: mudcast.CodePanic}); err != nil || s.ingestHighestSeq["hud"] != 9 {
		t.Fatalf("valid-pane panic: err=%v hud=%d", err, s.ingestHighestSeq["hud"])
	}

	// Hello metadata strings are rejected, never truncated.
	m := testMeta("cap", 0, true)
	m.Title = strings.Repeat("t", 513)
	if _, err := h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m}); !errors.Is(err, ErrInvalidHello) || !strings.Contains(err.Error(), "meta.title") {
		t.Fatalf("oversized title over WS: err=%v", err)
	}
	if _, err := h.Snapshot("cap"); !errors.Is(err, ErrStreamNotFound) {
		t.Fatalf("rejected hello created a stream: %v", err)
	}
	hello := &mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m}
	post := func(batchID string) error {
		_, err := h.IngestBatch(mudcast.BatchRequest{StreamID: "cap", BatchID: batchID, Hello: hello})
		return err
	}
	if err := post("b1"); !errors.Is(err, ErrInvalidHello) || !strings.Contains(err.Error(), "meta.title") || len(h.streams) != 1 {
		t.Fatalf("oversized title over batch: err=%v streams=%d", err, len(h.streams))
	}
	m.Title = "ok"
	m.Agent = &mudcast.AgentMeta{Goal: strings.Repeat("g", 1025)}
	hello.Meta = m
	if err := post("b1"); !errors.Is(err, ErrInvalidHello) || !strings.Contains(err.Error(), "meta.agent.goal") || len(h.streams) != 1 {
		t.Fatalf("oversized agent goal: err=%v streams=%d", err, len(h.streams))
	}
	m.Agent = nil
	hello.Meta = m
	hello.Attestation = &mudcast.SessionAttestation{Domain: strings.Repeat("d", 300)}
	if err := post("b1"); !errors.Is(err, ErrInvalidHello) || !strings.Contains(err.Error(), "attestation.domain") || len(h.streams) != 1 {
		t.Fatalf("oversized attestation domain: err=%v streams=%d", err, len(h.streams))
	}
	hello.Attestation = nil
	if err := post("b1"); err != nil {
		t.Fatal(err)
	}
	bad := m
	bad.Character = strings.Repeat("c", 257)
	if _, err := h.IngestBatch(mudcast.BatchRequest{StreamID: "cap", SessionID: m.SessionID, BatchID: "b2",
		Hello:  &mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: bad},
		Frames: []mudcast.Frame{{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "x\n")}}}); !errors.Is(err, ErrInvalidHello) || len(h.streams) != 2 {
		t.Fatalf("oversized character on resume: err=%v streams=%d", err, len(h.streams))
	}
	if snap, _ := h.Snapshot("cap"); snap.Meta.Character != m.Character || snap.Meta.Title != "ok" || len(snap.Scrollback) != 0 {
		t.Fatalf("rejected resume mutated the stream: character=%q title=%q scrollback=%q", snap.Meta.Character, snap.Meta.Title, snap.Scrollback)
	}

	// Snapshot side-stores are capped; the live stream and the clip ring are unaffected.
	big := strings.Repeat("x", 30*1024)
	seq := uint64(100)
	for i := 0; i < 10; i++ {
		if _, _, err := h.IngestFrame("cap", m.SessionID, mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: mustJSON(t, big+"\n")}); err != nil {
			t.Fatal(err)
		}
		seq++
	}
	h.Flush(clk.Now())
	snap, _ := h.Snapshot("cap")
	total := 0
	for _, line := range snap.Scrollback {
		total += len(line)
		if line != big+"\n" {
			t.Fatalf("scrollback line truncated (%d bytes)", len(line))
		}
	}
	if total == 0 || total > MaxScrollbackBytes || len(snap.Scrollback) == 10 {
		t.Fatalf("scrollback retains %d bytes in %d lines (cap %d)", total, len(snap.Scrollback), MaxScrollbackBytes)
	}
	gmcp := func(pkg string, n int) {
		if _, _, err := h.IngestFrame("cap", m.SessionID, mudcast.Frame{Seq: seq, Code: mudcast.CodeGMCP,
			Data: mustJSON(t, mudcast.GMCPPayload{Pkg: pkg, Data: mustJSON(t, map[string]string{"v": strings.Repeat("v", n)})})}); err != nil {
			t.Fatal(err)
		}
		seq++
	}
	gmcp("Char.Vitals", MaxGMCPValueBytes+1)         // value too large to retain
	gmcp(strings.Repeat("k", maxGMCPPkgBytes+1), 10) // key too long to retain
	gmcp("Char.Small", 10)                           // retained
	if _, _, err := h.IngestFrame("cap", m.SessionID, mudcast.Frame{Seq: seq, Code: mudcast.CodeAgentTrace,
		Data: mustJSON(t, mudcast.AgentTracePayload{Choice: strings.Repeat("c", MaxAgentTraceBytes+1)})}); err != nil {
		t.Fatal(err)
	}
	seq++
	h.Flush(clk.Now())
	snap, _ = h.Snapshot("cap")
	if len(snap.GMCPLatest) != 1 || snap.GMCPLatest["Char.Small"] == nil || len(snap.RecentAgent) != 0 {
		t.Fatalf("snapshot retains oversized values: gmcp=%d agent=%d", len(snap.GMCPLatest), len(snap.RecentAgent))
	}
	if _, clip, err := h.ExportClip("cap"); err != nil {
		t.Fatal(err)
	} else {
		codes := map[string]int{}
		for _, f := range clip {
			codes[f.Code]++
		}
		if codes[mudcast.CodeGMCP] != 3 || codes[mudcast.CodeAgentTrace] != 1 {
			t.Fatalf("published ring lost capped frames: %v", codes)
		}
	}
}
