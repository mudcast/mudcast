package hub

// Synthetic local soak test for mc-timeline blocker 5 (OPS-4.4 / B4.6):
// "No Go soak test (skip in -short); cgroup MemoryMax=512M/-max-streams 12
// run never done."
//
// This test repeatedly drives the deployed stream cap (12, matching
// -max-streams 12 in deploy/mudcast-server.service and the cmd/mudcast-server
// default) through the full producer lifecycle against a fake clock:
//
//	connect -> delayed read (nothing visible before t_pub on any surface)
//	-> disconnect -> delayed reconnecting state -> resume -> live again
//	-> exit -> ended -> viewer unsubscribe -> TTL eviction (cleanup)
//
// after which every slot must be reusable by the next round (wraparound at
// the cap). A 13th distinct stream must be rejected with ErrCapacity while
// the hub is full, every round.
//
// Determinism / bounded duration: there is no sleeping and no wall-clock
// assertion anywhere. All hub time comes from fakeClock and every Flush
// instant is computed by advancing that clock by fixed durations, so the
// result cannot flake under load. The default work is fixed:
// soakRounds*soakStreams lifecycles of 5 producer frames each, spanning
// soakRounds*180s of virtual hub time. Repeat with -count=N for longer
// local runs. The test is skipped under -short so the default unit gate
// stays fast; run it explicitly with:
//
//	go test ./internal/hub/ -run TestHubSoak -count=1 -v
//	go test -race ./internal/hub/ -run TestHubSoak -count=1
//
// What this does NOT prove (still necessary, external): the cgroup
// validation in blocker 5. This test is in-process only — no HTTP/WebSocket
// sockets, no binary, no cgroup — so it cannot show that the deployed unit
// (MemoryMax=512M, CPUQuota=50%, GOMEMLIMIT=360MiB, -max-streams 12) holds
// a memory plateau without OOM under sustained real producer/viewer
// traffic. That still requires running the built mudcast-server under the
// systemd unit (or an equivalent cgroup v2 scope) with real ingest and
// watch clients, sampling memory.current / memory.events (oom count) and
// RSS over time, and confirming the plateau plus the same t_pub/masking
// invariants over real sockets. See REPORT.md ("Remaining gaps").

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	// soakStreams is the deployed resident-stream cap (-max-streams 12).
	soakStreams = 12
	// soakRounds bounds the default run: 25 rounds * 12 streams.
	soakRounds = 25
	// soakDelay is the per-stream publication delay used every round.
	soakDelay = 30 * time.Second
	// soakEndedTTL is passed as Config.EndedStreamTTL: an ended stream with
	// no viewers is evicted once the hub clock passes endedAt+TTL.
	soakEndedTTL = time.Minute
	// soakVirtualPerRound is the fixed fake-clock advance per round:
	// 30s to first publication + 30s to reconnecting + 30s to resumed-live
	// + 30s to ended + 60s TTL eviction.
	soakVirtualPerRound = 180 * time.Second
)

func TestHubSoakConnectDisconnectResumeDelayedRead(t *testing.T) {
	if testing.Short() {
		t.Skip("soak test: skipping in -short mode (run without -short, optionally with -count=N)")
	}

	clk := newFakeClock(time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC))
	start := clk.Now()
	h := New(Config{
		Now:            clk.Now,
		MaxStreams:     soakStreams,
		ReconnectGrace: 10 * time.Minute, // never fires inside a round; disconnect is always resumed
		EndedStreamTTL: soakEndedTTL,
	})

	for round := 1; round <= soakRounds; round++ {
		ids := make([]string, soakStreams)
		metas := make([]mudcast.StreamMeta, soakStreams)
		for i := range ids {
			ids[i] = fmt.Sprintf("soak-r%02d-s%02d", round, i)
			metas[i] = testMeta(ids[i], 30, true)
		}

		// Connect: register the full cap of producer streams.
		for i := range ids {
			welcome, err := h.RegisterStream(mudcast.HelloMessage{
				Type:     "hello",
				Protocol: mudcast.ProtocolVersion,
				Meta:     metas[i],
			})
			if err != nil {
				t.Fatalf("round %d stream %s: register: %v", round, ids[i], err)
			}
			if welcome.EffectiveDelay != 30 || welcome.SessionID != metas[i].SessionID {
				t.Fatalf("round %d stream %s: welcome delay=%d session=%q, want 30/%q",
					round, ids[i], welcome.EffectiveDelay, welcome.SessionID, metas[i].SessionID)
			}
		}
		if got := soakStreamCount(h); got != soakStreams {
			t.Fatalf("round %d: resident streams=%d, want %d", round, got, soakStreams)
		}
		// The cap is hard while full: a 13th distinct stream is rejected and
		// must not disturb the resident set.
		overflow := testMeta(fmt.Sprintf("soak-r%02d-overflow", round), 30, true)
		if _, err := h.RegisterStream(mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta:     overflow,
		}); !errors.Is(err, ErrCapacity) {
			t.Fatalf("round %d: 13th stream err=%v, want ErrCapacity", round, err)
		}
		if got := soakStreamCount(h); got != soakStreams {
			t.Fatalf("round %d: resident streams after overflow=%d, want %d", round, got, soakStreams)
		}

		// One viewer per stream, attached before first publication.
		viewers := make([]*Viewer, soakStreams)
		for i := range ids {
			v, snap, err := h.Subscribe(ids[i])
			if err != nil {
				t.Fatalf("round %d stream %s: subscribe: %v", round, ids[i], err)
			}
			viewers[i] = v
			if len(snap.Scrollback) != 0 {
				t.Fatalf("round %d stream %s: pre-publication snapshot scrollback=%q, want empty", round, ids[i], snap.Scrollback)
			}
		}

		// Line 1 is ingested at t0 and must stay invisible on every surface
		// until t0+delay: directory, snapshot, clip export and viewer fanout.
		soakIngestAll(t, h, ids, metas, soakOutputFrames(t, round, ids, []int{1}))
		h.Flush(clk.Advance(soakDelay - time.Second))
		if got := len(h.Streams()); got != 0 {
			t.Fatalf("round %d: directory lists %d streams before t_pub, want 0", round, got)
		}
		for i := range ids {
			soakAssertSnapshot(t, h, round, i, ids[i], StateStarting, 0, 0)
			if _, _, err := h.ExportClip(ids[i]); !errors.Is(err, ErrStreamNotFound) {
				t.Fatalf("round %d stream %s: pre-publication clip err=%v, want ErrStreamNotFound", round, ids[i], err)
			}
			if seqs := soakDrainOutputSeqs(viewers[i]); len(seqs) != 0 {
				t.Fatalf("round %d stream %s: viewer got frames %v before t_pub, want none", round, ids[i], seqs)
			}
		}
		h.Flush(clk.Advance(time.Second)) // exactly t_pub for line 1
		if got := len(h.Streams()); got != soakStreams {
			t.Fatalf("round %d: directory lists %d streams at t_pub, want %d", round, got, soakStreams)
		}
		for i := range ids {
			soakAssertSnapshot(t, h, round, i, ids[i], StateLive, 1, 1)
			if seqs := soakDrainOutputSeqs(viewers[i]); !soakSeqsEqual(seqs, []uint64{1}) {
				t.Fatalf("round %d stream %s: viewer output seqs=%v at t_pub, want [1]", round, ids[i], seqs)
			}
		}

		// Lines 2-3, then disconnect. The reconnecting transition itself is
		// delayed: one second before it crosses t_pub the published state
		// must still be live with only line 1 visible.
		soakIngestAll(t, h, ids, metas, soakOutputFrames(t, round, ids, []int{2, 3}))
		for i := range ids {
			h.MarkProducerDisconnected(ids[i], metas[i].SessionID)
		}
		h.Flush(clk.Advance(soakDelay - time.Second))
		for i := range ids {
			soakAssertSnapshot(t, h, round, i, ids[i], StateLive, 1, 1)
			if seqs := soakDrainOutputSeqs(viewers[i]); len(seqs) != 0 {
				t.Fatalf("round %d stream %s: viewer got frames %v before reconnecting t_pub, want none", round, ids[i], seqs)
			}
		}
		h.Flush(clk.Advance(time.Second))
		for i := range ids {
			soakAssertSnapshot(t, h, round, i, ids[i], StateReconnecting, 3, 3)
			if seqs := soakDrainOutputSeqs(viewers[i]); !soakSeqsEqual(seqs, []uint64{2, 3}) {
				t.Fatalf("round %d stream %s: viewer output seqs=%v, want [2 3]", round, ids[i], seqs)
			}
		}

		// Resume the same sessions (identity and session unchanged). The hub
		// must report the ingest high-water mark so the producer continues
		// the sequence instead of restarting it.
		for i := range ids {
			welcome, err := h.RegisterStream(mudcast.HelloMessage{
				Type:          "hello",
				Protocol:      mudcast.ProtocolVersion,
				Meta:          metas[i],
				ResumeFromSeq: 3,
			})
			if err != nil {
				t.Fatalf("round %d stream %s: resume: %v", round, ids[i], err)
			}
			if welcome.LastSeq != 3 {
				t.Fatalf("round %d stream %s: resume LastSeq=%d, want 3", round, ids[i], welcome.LastSeq)
			}
		}
		soakIngestAll(t, h, ids, metas, soakOutputFrames(t, round, ids, []int{4}))
		h.Flush(clk.Advance(soakDelay))
		for i := range ids {
			soakAssertSnapshot(t, h, round, i, ids[i], StateLive, 4, 4)
			if seqs := soakDrainOutputSeqs(viewers[i]); !soakSeqsEqual(seqs, []uint64{4}) {
				t.Fatalf("round %d stream %s: viewer output seqs=%v after resume, want [4]", round, ids[i], seqs)
			}
		}

		// End: the exit frame crosses t_pub like every other frame, so one
		// second early the stream must still read live.
		exitFrames := make([][]mudcast.Frame, soakStreams)
		for i := range ids {
			exitFrames[i] = []mudcast.Frame{{Seq: 5, Code: mudcast.CodeExit}}
		}
		soakIngestAll(t, h, ids, metas, exitFrames)
		h.Flush(clk.Advance(soakDelay - time.Second))
		for i := range ids {
			soakAssertSnapshot(t, h, round, i, ids[i], StateLive, 4, 4)
		}
		h.Flush(clk.Advance(time.Second))
		for i := range ids {
			soakAssertSnapshot(t, h, round, i, ids[i], StateEnded, 4, 5)
			// Delayed read via clip export: exactly the four published
			// output lines of this stream, in order, nothing else.
			_, frames, err := h.ExportClip(ids[i])
			if err != nil {
				t.Fatalf("round %d stream %s: export clip: %v", round, ids[i], err)
			}
			var got []uint64
			for _, f := range frames {
				if f.Code != mudcast.CodeOutput {
					continue
				}
				got = append(got, f.Seq)
				if !strings.Contains(string(f.Data), soakMarker(round, i, int(f.Seq))) {
					t.Fatalf("round %d stream %s: clip frame seq=%d data=%s, want own marker", round, ids[i], f.Seq, f.Data)
				}
			}
			if !soakSeqsEqual(got, []uint64{1, 2, 3, 4}) {
				t.Fatalf("round %d stream %s: clip output seqs=%v, want [1 2 3 4]", round, ids[i], got)
			}
			// Plateau bookkeeping at end of life: nothing pending, retained
			// history inside the published caps.
			soakAssertDrained(t, h, round, ids[i])
		}

		// Cleanup: detach viewers, pass the ended-stream TTL, flush. Every
		// resident stream must be evicted so the next round reuses the slots.
		for i := range ids {
			h.Unsubscribe(viewers[i])
		}
		h.Flush(clk.Advance(soakEndedTTL))
		if got := soakStreamCount(h); got != 0 {
			t.Fatalf("round %d: resident streams after TTL eviction=%d, want 0", round, got)
		}
		if got := len(h.Streams()); got != 0 {
			t.Fatalf("round %d: directory lists %d streams after eviction, want 0", round, got)
		}
		for i := range ids {
			if _, err := h.Snapshot(ids[i]); !errors.Is(err, ErrStreamNotFound) {
				t.Fatalf("round %d stream %s: post-eviction snapshot err=%v, want ErrStreamNotFound", round, ids[i], err)
			}
		}
	}

	virtual := clk.Now().Sub(start)
	if want := time.Duration(soakRounds) * soakVirtualPerRound; virtual != want {
		t.Fatalf("virtual hub time advanced %s, want %s (fixed-step soak drifted)", virtual, want)
	}
	t.Logf("soak: %d rounds x %d streams (connect/disconnect/resume/delayed-read/end/cleanup), virtual=%s, resident=%d",
		soakRounds, soakStreams, virtual, soakStreamCount(h))
}

func soakMarker(round, streamIdx, line int) string {
	return fmt.Sprintf("soak-r%02d-s%02d-line%d", round, streamIdx, line)
}

func soakStreamCount(h *Hub) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams)
}

// soakOutputFrames pre-marshals one output frame per line for every stream.
// Payloads are built on the test goroutine (mustJSON may Fatalf); only the
// IngestFrame calls run concurrently.
func soakOutputFrames(t *testing.T, round int, ids []string, lines []int) [][]mudcast.Frame {
	t.Helper()
	out := make([][]mudcast.Frame, len(ids))
	for i := range ids {
		for _, line := range lines {
			out[i] = append(out[i], mudcast.Frame{
				Seq:  uint64(line),
				DtMS: int64(line * 100),
				Code: mudcast.CodeOutput,
				Data: mustJSON(t, soakMarker(round, i, line)+"\n"),
			})
		}
	}
	return out
}

// soakIngestAll ingests frames[i] into ids[i] from one goroutine per stream.
// Streams are independent, so outcomes are identical under any interleaving;
// the fake clock is not advanced until every goroutine has finished.
func soakIngestAll(t *testing.T, h *Hub, ids []string, metas []mudcast.StreamMeta, frames [][]mudcast.Frame) {
	t.Helper()
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for _, f := range frames[i] {
				accepted, dedup, err := h.IngestFrame(ids[i], metas[i].SessionID, f)
				if err != nil {
					errs[i] = err
					return
				}
				if !accepted || dedup {
					errs[i] = fmt.Errorf("seq=%d accepted=%v dedup=%v, want accepted without dedup", f.Seq, accepted, dedup)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("ingest stream %s frames: %v", ids[i], err)
		}
	}
}

// soakAssertSnapshot checks the published (<= t_pub) snapshot: state, last
// published seq, and exactly the first wantLines markers of this stream.
func soakAssertSnapshot(t *testing.T, h *Hub, round, streamIdx int, id, wantState string, wantLines int, wantLastSeq uint64) {
	t.Helper()
	snap, err := h.Snapshot(id)
	if err != nil {
		t.Fatalf("round %d stream %s: snapshot: %v", round, id, err)
	}
	if snap.State != wantState || snap.LastSeq != wantLastSeq || len(snap.Scrollback) != wantLines {
		t.Fatalf("round %d stream %s: state=%q lastSeq=%d scrollback=%q, want state=%q lastSeq=%d lines=%d",
			round, id, snap.State, snap.LastSeq, snap.Scrollback, wantState, wantLastSeq, wantLines)
	}
	for line := 1; line <= wantLines; line++ {
		if !strings.Contains(snap.Scrollback[line-1], soakMarker(round, streamIdx, line)) {
			t.Fatalf("round %d stream %s: scrollback[%d]=%q, want marker %q",
				round, id, line-1, snap.Scrollback[line-1], soakMarker(round, streamIdx, line))
		}
	}
}

// soakDrainOutputSeqs non-blockingly drains a viewer channel and returns the
// seqs of output frames in arrival order. Init/viewers/status envelopes are
// skipped; callers assert the exact output sequence per phase.
func soakDrainOutputSeqs(v *Viewer) []uint64 {
	var seqs []uint64
	for {
		select {
		case env := <-v.C():
			if env.Frame != nil && env.Frame.Code == mudcast.CodeOutput {
				seqs = append(seqs, env.Frame.Seq)
			}
		default:
			return seqs
		}
	}
}

func soakSeqsEqual(got, want []uint64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// soakAssertDrained checks the structural plateau at end of life: the delay
// queue is empty and retained published history is inside its caps. This is
// the in-process evidence available here; it is not RSS/cgroup evidence.
func soakAssertDrained(t *testing.T, h *Hub, round int, id string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.streams[id]
	if !ok {
		t.Fatalf("round %d stream %s: missing before cleanup", round, id)
	}
	published := len(s.publishedFrames) - s.publishedHead
	if s.pendingLen() != 0 || s.pendingBytes != 0 {
		t.Fatalf("round %d stream %s: pending len=%d bytes=%d after end flush, want 0/0",
			round, id, s.pendingLen(), s.pendingBytes)
	}
	if published > MaxPublishedFrames || s.publishedBytes > MaxPublishedBytes {
		t.Fatalf("round %d stream %s: retained published=%d frames/%d bytes exceeds caps %d/%d",
			round, id, published, s.publishedBytes, MaxPublishedFrames, MaxPublishedBytes)
	}
}
