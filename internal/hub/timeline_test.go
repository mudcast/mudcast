package hub

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const secretSentinel = "SENTINEL-PRIVATE"

func tlClock() *fakeClock { return newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)) }

func tlRegister(t *testing.T, h *Hub, m mudcast.StreamMeta) {
	t.Helper()
	if _, err := h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m}); err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}
}

func statusFrame(t *testing.T, seq uint64, st mudcast.StatusPayload) mudcast.Frame {
	return mudcast.Frame{Seq: seq, Code: mudcast.CodeStatus, Data: mustJSON(t, st)}
}

// assertNoSentinel checks every consumer surface (snapshot, directory, clip, viewer channel).
func assertNoSentinel(t *testing.T, h *Hub, id string, v *Viewer) {
	t.Helper()
	snap, err := h.Snapshot(id)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if s := fmt.Sprintf("%v %v %v", snap.Scrollback, snap.GMCPLatest, snap.RecentAgent); strings.Contains(s, secretSentinel) {
		t.Fatalf("snapshot leaked hidden content: %s", s)
	}
	for _, sum := range h.Streams() {
		if strings.Contains(sum.RoomName+sum.ZoneName, secretSentinel) {
			t.Fatalf("directory leaked hidden room: %+v", sum)
		}
	}
	if _, frames, err := h.ExportClip(id); err == nil {
		for _, f := range frames {
			if strings.Contains(string(f.Data), secretSentinel) {
				t.Fatalf("clip leaked hidden frame: %s", f.Data)
			}
		}
	}
	if v != nil {
		for {
			select {
			case env := <-v.C():
				if env.Frame != nil && strings.Contains(string(env.Frame.Data), secretSentinel) {
					t.Fatalf("viewer received hidden frame: %s", env.Frame.Data)
				}
				continue
			default:
			}
			break
		}
	}
}

// Blackout must survive content floods at, below and above the pending cap.
func TestTimelineBlackoutSurvivesPendingOverflow(t *testing.T) {
	for _, n := range []int{MaxPendingFrames - 1, MaxPendingFrames, MaxPendingFrames + 1, 2 * MaxPendingFrames} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			clk := tlClock()
			h := New(Config{Now: clk.Now})
			tlRegister(t, h, testMeta("flood", 120, true))
			h.Flush(clk.Advance(120 * time.Second)) // stream becomes public; nothing pending yet
			v, _, _ := h.Subscribe("flood")
			defer h.Unsubscribe(v)

			seq := uint64(1)
			ingest := func(f mudcast.Frame) error {
				f.Seq = seq
				seq++
				_, _, err := h.IngestFrame("flood", "sess-flood", f)
				return err
			}
			if err := ingest(statusFrame(t, 0, mudcast.StatusPayload{Mask: mudcast.MaskMap})); err != nil {
				t.Fatal(err)
			}
			_ = ingest(mudcast.Frame{Code: mudcast.CodeGMCP, Data: mustJSON(t, mudcast.GMCPPayload{Pkg: "Room.Info",
				Data: mustJSON(t, map[string]string{"name": secretSentinel})})})
			if err := ingest(statusFrame(t, 0, mudcast.StatusPayload{Mask: mudcast.MaskBlackout})); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < n; i++ {
				clk.Advance(25 * time.Millisecond)
				code := []string{mudcast.CodeOutput, mudcast.CodeAgentTrace, mudcast.CodeMarker}[i%3]
				data := mustJSON(t, secretSentinel+"\n")
				if code == mudcast.CodeAgentTrace {
					data = mustJSON(t, mudcast.AgentTracePayload{Choice: secretSentinel})
				}
				if err := ingest(mudcast.Frame{Code: code, Data: data}); err != nil {
					t.Fatalf("suppressed frame %d rejected: %v", i, err)
				}
			}
			if got := h.streams["flood"].pendingLen(); got > 3 {
				t.Fatalf("blackout content should never be queued, pending=%d", got)
			}
			h.Flush(clk.Advance(200 * time.Second))
			snap, _ := h.Snapshot("flood")
			if snap.Mask != mudcast.MaskBlackout {
				t.Fatalf("mask lost under traffic: %q", snap.Mask)
			}
			assertNoSentinel(t, h, "flood", v)

			// Resume (mask none) then exit still publish in order.
			_ = ingest(statusFrame(t, 0, mudcast.StatusPayload{Mask: mudcast.MaskNone}))
			_ = ingest(mudcast.Frame{Code: mudcast.CodeOutput, Data: mustJSON(t, "public\n")})
			_ = ingest(mudcast.Frame{Code: mudcast.CodeExit})
			h.Flush(clk.Advance(121 * time.Second))
			snap, _ = h.Snapshot("flood")
			if snap.Mask != mudcast.MaskNone || snap.State != StateEnded || len(snap.Scrollback) != 1 {
				t.Fatalf("unexpected post-resume snapshot: mask=%q state=%q scrollback=%v", snap.Mask, snap.State, snap.Scrollback)
			}
		})
	}
}

// When unmasked content fills the queue, newest content is rejected (fail closed) and controls still queue.
func TestTimelineOverflowFailsClosedAndKeepsControls(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("full", 60, true))
	for i := 1; i <= MaxPendingFrames; i++ {
		if _, _, err := h.IngestFrame("full", "sess-full", mudcast.Frame{Seq: uint64(i), Code: mudcast.CodeOutput, Data: mustJSON(t, "x\n")}); err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
	}
	_, _, err := h.IngestFrame("full", "sess-full", mudcast.Frame{Seq: MaxPendingFrames + 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "x\n")})
	if !errors.Is(err, ErrPendingOverflow) {
		t.Fatalf("expected ErrPendingOverflow, got %v", err)
	}
	// The rejected seq is not consumed, so a retry is not silently deduplicated later.
	if acc, _, _ := h.IngestFrame("full", "sess-full", statusFrame(t, MaxPendingFrames+1, mudcast.StatusPayload{Mask: mudcast.MaskBlackout})); !acc {
		t.Fatalf("blackout control rejected while content queue full")
	}
	if _, _, err := h.IngestFrame("full", "sess-full", mudcast.Frame{Seq: MaxPendingFrames + 2, Code: mudcast.CodeOutput, Data: mustJSON(t, secretSentinel)}); err != nil {
		t.Fatalf("blackout content should be accepted (suppressed): %v", err)
	}
	h.Flush(clk.Advance(61 * time.Second))
	snap, _ := h.Snapshot("full")
	if snap.Mask != mudcast.MaskBlackout {
		t.Fatalf("blackout control was lost: %q", snap.Mask)
	}
	// Everything queued was published in order, but a clip taken under blackout carries only the control.
	if n := len(h.streams["full"].publishedFrames); n != MaxPendingFrames+1 || snap.LastSeq != MaxPendingFrames+1 {
		t.Fatalf("expected all %d queued frames + blackout status published, got %d", MaxPendingFrames, n)
	}
	if _, frames, _ := h.ExportClip("full"); len(frames) != 1 || frames[0].Code != mudcast.CodeStatus {
		t.Fatalf("blackout clip carried content: %d frames", len(frames))
	}
	assertNoSentinel(t, h, "full", nil)
}

// A retried opening batch must not reset the acknowledged delay or any other state.
func TestTimelineRetriedOpeningBatchDoesNotMutate(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	m := testMeta("retry", 10, true)
	d90 := 90
	req := mudcast.BatchRequest{
		StreamID: "retry",
		BatchID:  "b1",
		Hello:    &mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m},
		Frames: []mudcast.Frame{
			{Seq: 1, Code: mudcast.CodeStatus, Data: mustJSON(t, statusWire{DelaySec: &d90})},
		},
	}
	ack, err := h.IngestBatch(req)
	if err != nil || ack.EffectiveDelay != 90 {
		t.Fatalf("first batch: ack=%+v err=%v", ack, err)
	}
	pendingBefore := h.streams["retry"].pendingLen()
	retry, err := h.IngestBatch(req)
	if err != nil || retry.EffectiveDelay != 90 || retry.Deduplicated != 1 || retry.Accepted != 0 {
		t.Fatalf("retry changed state: ack=%+v err=%v", retry, err)
	}
	if got := h.streams["retry"].pendingLen(); got != pendingBefore {
		t.Fatalf("retry enqueued frames: %d -> %d", pendingBefore, got)
	}
	// A later batch carrying the same hello (not a retry) must also not lower the delay.
	ack, _ = h.IngestBatch(mudcast.BatchRequest{StreamID: "retry", SessionID: m.SessionID, BatchID: "b2", Hello: req.Hello,
		Frames: []mudcast.Frame{{Seq: 2, Code: mudcast.CodeOutput, Data: mustJSON(t, "later\n")}}})
	if ack.EffectiveDelay != 90 {
		t.Fatalf("repeated hello lowered delay to %d", ack.EffectiveDelay)
	}
	h.Flush(clk.Advance(89 * time.Second))
	if snap, _ := h.Snapshot("retry"); len(snap.Scrollback) != 0 {
		t.Fatalf("later frame published before 90s: %v", snap.Scrollback)
	}
	h.Flush(clk.Advance(1 * time.Second))
	if snap, _ := h.Snapshot("retry"); len(snap.Scrollback) != 1 {
		t.Fatalf("later frame not published at 90s: %v", snap.Scrollback)
	}
}

// A resume that withdraws consent or downgrades identity/privacy applies immediately, on both transports.
func TestTimelineResumeRestrictsConsentImmediately(t *testing.T) {
	for _, transport := range []string{"ws", "batch"} {
		t.Run(transport, func(t *testing.T) {
			clk := tlClock()
			h := New(Config{Now: clk.Now, AllowDevVerified: true})
			m := testMeta("consent", 5, true)
			tlRegister(t, h, m)
			h.Flush(clk.Advance(5 * time.Second))
			if _, _, err := h.ExportClip("consent"); err != nil {
				t.Fatalf("clip should be allowed initially: %v", err)
			}

			m2 := m
			m2.Retention = mudcast.RetentionPolicy{}
			m2.Capabilities.VerifiedMUD = false
			m2.Capabilities.PrivacyMode = mudcast.PrivacyHeuristic
			hello := mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m2, ResumeFromSeq: 1}
			var err error
			if transport == "ws" {
				_, err = h.RegisterStream(hello)
			} else {
				_, err = h.IngestBatch(mudcast.BatchRequest{StreamID: "consent", SessionID: m.SessionID, BatchID: "r1", Hello: &hello})
			}
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if _, _, err := h.ExportClip("consent"); !errors.Is(err, ErrClipsDisabled) {
				t.Fatalf("withdrawn clip consent not enforced: %v", err)
			}
			snap, _ := h.Snapshot("consent")
			if snap.Meta.Capabilities.VerifiedMUD || snap.Meta.Capabilities.PrivacyMode != mudcast.PrivacyHeuristic || snap.Meta.Retention.AllowVOD {
				t.Fatalf("resume did not downgrade labels: %+v %+v", snap.Meta.Capabilities, snap.Meta.Retention)
			}

			// Re-granting consent on a resume is ignored.
			m3 := m
			_, _ = h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m3, ResumeFromSeq: 2})
			if _, _, err := h.ExportClip("consent"); !errors.Is(err, ErrClipsDisabled) {
				t.Fatalf("resume re-granted clip consent: %v", err)
			}
			if snap, _ := h.Snapshot("consent"); snap.Meta.Capabilities.PrivacyMode != mudcast.PrivacyHeuristic {
				t.Fatalf("resume upgraded privacy label to %q", snap.Meta.Capabilities.PrivacyMode)
			}

			// Identity changes are rejected without mutation.
			m4 := m
			m4.Character = "Someone Else"
			if _, err := h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m4, ResumeFromSeq: 3}); !errors.Is(err, ErrInconsistentResume) || !errors.Is(err, ErrInvalidHello) {
				t.Fatalf("expected ErrInconsistentResume, got %v", err)
			}
			if snap, _ := h.Snapshot("consent"); snap.Meta.Character != "Pippin" {
				t.Fatalf("rejected resume mutated identity: %q", snap.Meta.Character)
			}
		})
	}
}

// Nothing about a stream is public before its hub-clock publication start, regardless of producer StartedAt.
func TestTimelineNoMetadataBeforePublicationStart(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	m := testMeta("early", 120, true)
	m.Agent = &mudcast.AgentMeta{Goal: secretSentinel}
	m.StartedAt = clk.Now().Add(-24 * time.Hour) // backdated producer clock
	tlRegister(t, h, m)

	check := func(at string, public bool) {
		t.Helper()
		snap, err := h.Snapshot("early")
		if err != nil {
			t.Fatalf("%s Snapshot: %v", at, err)
		}
		listed := len(h.Streams()) == 1
		_, _, clipErr := h.ExportClip("early")
		if public {
			if !listed || snap.Meta.Character != "Pippin" || snap.State != StateLive || clipErr != nil {
				t.Fatalf("%s: expected public stream: listed=%v snap=%+v clip=%v", at, listed, snap.Meta, clipErr)
			}
			if !snap.Meta.StartedAt.Equal(clk.Now().Add(-120 * time.Second)) {
				t.Fatalf("%s: StartedAt not hub clock: %v", at, snap.Meta.StartedAt)
			}
			return
		}
		if listed || snap.Meta.Character != "" || snap.Meta.Agent != nil || snap.Meta.Title != "" || snap.State != StateStarting || clipErr == nil {
			t.Fatalf("%s: metadata leaked before publication: listed=%v meta=%+v state=%q clip=%v", at, listed, snap.Meta, snap.State, clipErr)
		}
	}
	check("t0", false)
	h.Flush(clk.Advance(120*time.Second - time.Millisecond))
	check("delay-1ms", false)
	h.Flush(clk.Advance(time.Millisecond))
	check("delay", true)
}

// Panic before first publication blacks out without exposing metadata early; replacement streams restart the horizon.
func TestTimelinePanicBeforePublicationAndReplacement(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("pre", 60, true))
	v, _, _ := h.Subscribe("pre")
	defer h.Unsubscribe(v)
	_, _, _ = h.IngestFrame("pre", "sess-pre", mudcast.Frame{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, secretSentinel)})
	_, _, _ = h.IngestFrame("pre", "sess-pre", mudcast.Frame{Seq: 2, Code: mudcast.CodePanic})
	if snap, _ := h.Snapshot("pre"); snap.State != StateStarting || snap.Mask != mudcast.MaskBlackout || snap.Meta.Character != "" {
		t.Fatalf("unexpected pre-publication panic snapshot: %+v", snap)
	}
	h.Flush(clk.Advance(61 * time.Second))
	if snap, _ := h.Snapshot("pre"); snap.Mask != mudcast.MaskBlackout {
		t.Fatalf("blackout lost: %q", snap.Mask)
	}
	assertNoSentinel(t, h, "pre", v)

	// Replacement session: new horizon, viewers get a redacted init.
	m := testMeta("pre", 60, true)
	m.SessionID = "sess-new"
	m.Character = "Replacement"
	tlRegister(t, h, m)
	for {
		env := <-v.C()
		if env.Type == "init" {
			if env.Init.Meta.Character != "" || env.Init.State != StateStarting {
				t.Fatalf("replacement init leaked metadata: %+v", env.Init)
			}
			break
		}
	}
	if len(h.Streams()) != 0 {
		t.Fatalf("replacement listed before its publication start")
	}
}

// Panic is never lost to sequence dedup, pane limits or a reused session's old high-water marks.
func TestTimelinePanicNeverDeduplicated(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("ps", 30, true))
	_, _, _ = h.IngestFrame("ps", "sess-ps", mudcast.Frame{Seq: 1000, Code: mudcast.CodeOutput, Data: mustJSON(t, "old\n")})
	for i := 0; i < MaxIngestPanes; i++ {
		_, _, _ = h.IngestFrame("ps", "sess-ps", mudcast.Frame{Seq: 1, Pane: fmt.Sprintf("p%d", i), Code: mudcast.CodeResize})
	}
	_, _, _ = h.IngestFrame("ps", "sess-ps", mudcast.Frame{Seq: 1001, Code: mudcast.CodeOutput, Data: mustJSON(t, secretSentinel)})
	// Restarted producer on the same session resends panic with a low seq on an unknown pane.
	acc, dedup, err := h.IngestFrame("ps", "sess-ps", mudcast.Frame{Seq: 3, Pane: "overflow-pane", Code: mudcast.CodePanic})
	if !acc || dedup || err != nil {
		t.Fatalf("panic dropped: acc=%v dedup=%v err=%v", acc, dedup, err)
	}
	// A stale, already-seen control cannot undo the panic.
	_, dedup, _ = h.IngestFrame("ps", "sess-ps", statusFrame(t, 5, mudcast.StatusPayload{Mask: mudcast.MaskNone}))
	if !dedup {
		t.Fatalf("stale status with old seq should be deduplicated")
	}
	h.Flush(clk.Advance(31 * time.Second))
	if snap, _ := h.Snapshot("ps"); snap.Mask != mudcast.MaskBlackout {
		t.Fatalf("stale control undid panic: %q", snap.Mask)
	}
	assertNoSentinel(t, h, "ps", nil)
	// New-pane overflow is reported, not silent.
	if _, _, err := h.IngestFrame("ps", "sess-ps", mudcast.Frame{Seq: 1, Pane: "another", Code: mudcast.CodeOutput, Data: mustJSON(t, "x")}); !errors.Is(err, ErrTooManyPanes) {
		t.Fatalf("expected ErrTooManyPanes, got %v", err)
	}
}

// Delay decreases never reorder seq; delay increases never publish early.
func TestTimelineDelayChangesKeepOrder(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now, MinDelaySec: 10})
	tlRegister(t, h, testMeta("dly", 60, true))
	_, _, _ = h.IngestFrame("dly", "sess-dly", mudcast.Frame{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "a\n")})
	zero := 0
	_, _, _ = h.IngestFrame("dly", "sess-dly", mudcast.Frame{Seq: 2, Code: mudcast.CodeStatus, Data: mustJSON(t, statusWire{DelaySec: &zero})})
	_, _, _ = h.IngestFrame("dly", "sess-dly", mudcast.Frame{Seq: 3, Code: mudcast.CodeOutput, Data: mustJSON(t, "b\n")})
	h.Flush(clk.Advance(30 * time.Second))
	if snap, _ := h.Snapshot("dly"); len(snap.Scrollback) != 0 {
		t.Fatalf("decrease published b before a: %v", snap.Scrollback)
	}
	h.Flush(clk.Advance(30 * time.Second))
	snap, _ := h.Snapshot("dly")
	if len(snap.Scrollback) != 2 || snap.Scrollback[0] != "a\n" || snap.EffectiveDelay != 10 {
		t.Fatalf("order/floor wrong: %v delay=%d", snap.Scrollback, snap.EffectiveDelay)
	}
	// Increase: frame after the increase waits for the new delay.
	d120 := 120
	_, _, _ = h.IngestFrame("dly", "sess-dly", mudcast.Frame{Seq: 4, Code: mudcast.CodeStatus, Data: mustJSON(t, statusWire{DelaySec: &d120})})
	_, _, _ = h.IngestFrame("dly", "sess-dly", mudcast.Frame{Seq: 5, Code: mudcast.CodeOutput, Data: mustJSON(t, "c\n")})
	h.Flush(clk.Advance(119 * time.Second))
	if snap, _ := h.Snapshot("dly"); len(snap.Scrollback) != 2 {
		t.Fatalf("increase leaked early: %v", snap.Scrollback)
	}
	h.Flush(clk.Advance(1 * time.Second))
	if snap, _ := h.Snapshot("dly"); len(snap.Scrollback) != 3 {
		t.Fatalf("c not published at 120s: %v", snap.Scrollback)
	}
}

// DelayEnforced is derived from the actual hub/MUD floor, never from producer claims; profiles are not echoed.
func TestTimelineDelayEnforcedAndProfilesNotSelfAsserted(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	m := testMeta("claims", 0, true)
	m.Capabilities.DelayEnforced = true
	m.Capabilities.Profiles = []string{mudcast.ProfileTerminal, "evil-profile"}
	w, err := h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: m})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.AcceptedProfiles) != 1 || w.AcceptedProfiles[0] != mudcast.ProfileTerminal {
		t.Fatalf("unexpected accepted profiles: %v", w.AcceptedProfiles)
	}
	if snap, _ := h.Snapshot("claims"); snap.Meta.Capabilities.DelayEnforced || snap.Meta.Capabilities.VerifiedMUD {
		t.Fatalf("self-asserted capabilities accepted: %+v", snap.Meta.Capabilities)
	}
}

// Abandoned producers end after the reconnect grace and ended streams are evicted.
func TestTimelineLifecycleExpiry(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now, ReconnectGrace: time.Minute, EndedStreamTTL: 10 * time.Minute})
	tlRegister(t, h, testMeta("gone", 10, true))
	h.Flush(clk.Advance(10 * time.Second))
	h.MarkProducerDisconnected("gone", "sess-gone")
	h.Flush(clk.Advance(30 * time.Second))
	if snap, _ := h.Snapshot("gone"); snap.State != StateReconnecting {
		t.Fatalf("expected reconnecting, got %q", snap.State)
	}
	h.Flush(clk.Advance(30 * time.Second)) // grace hit: ended queued
	h.Flush(clk.Advance(10 * time.Second)) // ended crosses t_pub
	if snap, _ := h.Snapshot("gone"); snap.State != StateEnded {
		t.Fatalf("expected ended after grace, got %q", snap.State)
	}
	h.Flush(clk.Advance(10 * time.Minute))
	if _, err := h.Snapshot("gone"); !errors.Is(err, ErrStreamNotFound) {
		t.Fatalf("ended stream not evicted: %v", err)
	}
}

// A delay increase also holds frames that were already queued under the shorter delay, on every path that can
// raise it, and publishes them later in their original order.
func TestTimelineDelayIncreaseHoldsQueuedFrames(t *testing.T) {
	for _, path := range []string{"status", "resume"} {
		t.Run(path, func(t *testing.T) {
			clk := tlClock()
			h := New(Config{Now: clk.Now})
			m := testMeta("hold", 30, true)
			tlRegister(t, h, m)
			send := func(seq uint64, text string) {
				t.Helper()
				if _, _, err := h.IngestFrame("hold", "sess-hold", mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: mustJSON(t, text)}); err != nil {
					t.Fatal(err)
				}
			}
			send(1, "a\n")
			clk.Advance(10 * time.Second)
			send(2, "b\n")
			if path == "status" {
				d := 120
				if _, _, err := h.IngestFrame("hold", "sess-hold", mudcast.Frame{Seq: 3, Code: mudcast.CodeStatus, Data: mustJSON(t, statusWire{DelaySec: &d})}); err != nil {
					t.Fatal(err)
				}
			} else {
				m.DelaySec = 120
				if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: m, ResumeFromSeq: 2}); err != nil {
					t.Fatal(err)
				}
			}
			want := func(advance time.Duration, n int) {
				t.Helper()
				h.Flush(clk.Advance(advance))
				if snap, _ := h.Snapshot("hold"); len(snap.Scrollback) != n {
					t.Fatalf("scrollback=%q want %d lines", snap.Scrollback, n)
				}
			}
			want(110*time.Second-time.Millisecond, 0) // a is just under 120s old
			if len(h.Streams()) != 0 {
				t.Fatal("publication start did not move with the delay")
			}
			want(time.Millisecond, 1)
			want(10*time.Second-time.Millisecond, 1)
			want(time.Millisecond, 2)
		})
	}
}

func TestTimelinePanicKeepsPurgedExit(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("px", 30, true))
	for i, code := range []string{mudcast.CodeExit, mudcast.CodePanic} {
		if _, _, err := h.IngestFrame("px", "sess-px", mudcast.Frame{Seq: uint64(i + 1), Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	h.Flush(clk.Advance(30*time.Second - time.Millisecond))
	if snap, _ := h.Snapshot("px"); snap.State == StateEnded {
		t.Fatal("exit published early")
	}
	h.Flush(clk.Advance(time.Millisecond))
	if snap, _ := h.Snapshot("px"); snap.State != StateEnded || snap.Mask != mudcast.MaskBlackout {
		t.Fatalf("state=%q mask=%q", snap.State, snap.Mask)
	}
}

// Clips of already published history honor the current published mask.
func TestTimelineClipHonorsPublishedMask(t *testing.T) {
	for _, mask := range []string{mudcast.MaskMap, mudcast.MaskBlackout, "panic"} {
		t.Run(mask, func(t *testing.T) {
			clk := tlClock()
			h := New(Config{Now: clk.Now})
			tlRegister(t, h, testMeta("cm", 0, true))
			seq := uint64(0)
			send := func(code string, v any) {
				t.Helper()
				seq++
				if _, _, err := h.IngestFrame("cm", "sess-cm", mudcast.Frame{Seq: seq, DtMS: 5, Code: code, Data: mustJSON(t, v)}); err != nil {
					t.Fatal(err)
				}
				h.Flush(clk.Advance(time.Second))
			}
			send(mudcast.CodeGMCP, mudcast.GMCPPayload{Pkg: "Room.Info", Data: mustJSON(t, map[string]string{"name": secretSentinel})})
			if mask != mudcast.MaskMap {
				send(mudcast.CodeOutput, secretSentinel)
				send(mudcast.CodeMarker, secretSentinel)
				send(mudcast.CodeAgentTrace, mudcast.AgentTracePayload{Choice: secretSentinel})
			}
			if mask == "panic" {
				send(mudcast.CodePanic, nil)
			} else {
				send(mudcast.CodeStatus, mudcast.StatusPayload{Mask: mask})
			}
			assertNoSentinel(t, h, "cm", nil)
			_, frames, err := h.ExportClip("cm")
			if err != nil || len(frames) != 1 || frames[0].Code != mudcast.CodeStatus {
				t.Fatalf("frames=%+v err=%v", frames, err)
			}
		})
	}
}

func TestScrollbackHugeChunkStaysBounded(t *testing.T) {
	s := &stream{}
	s.appendScrollbackLocked("old\npartial")
	s.appendScrollbackLocked(strings.Repeat("x\n", 100000))
	if len(s.scrollback) != MaxScrollbackLines || cap(s.scrollback) > 4*MaxScrollbackLines || s.scrollbackBytes != 2*MaxScrollbackLines {
		t.Fatalf("len=%d cap=%d bytes=%d", len(s.scrollback), cap(s.scrollback), s.scrollbackBytes)
	}
}

func BenchmarkFlushIdle100Streams(b *testing.B) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("s%d", i)
		_, _ = h.RegisterStream(mudcast.HelloMessage{Meta: testMeta(id, 120, true)})
		for j := 1; j <= 1000; j++ {
			_, _, _ = h.IngestFrame(id, "sess-"+id, mudcast.Frame{Seq: uint64(j), Code: mudcast.CodeOutput, Data: []byte(`"line\n"`)})
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.Flush(clk.Now())
	}
}

// Stricter map rule (S3-03): under MaskMap an "a" frame can name the hidden
// room in choice/candidates/goal/note, so it is suppressed at ingest, scrubbed
// from the pending ring on tightening, never fanned out or stored, withheld
// from init/clip history, and the meta agent goal is blanked on every surface.
func TestTimelineMapMaskSuppressesAgentFrames(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	m := testMeta("mapa", 0, true)
	m.Agent = &mudcast.AgentMeta{Name: "Pippin", Goal: secretSentinel}
	tlRegister(t, h, m)
	v, _, _ := h.Subscribe("mapa")
	defer h.Unsubscribe(v)
	drain := func() []mudcast.WatchEnvelope {
		var out []mudcast.WatchEnvelope
		for {
			select {
			case env := <-v.C():
				out = append(out, env)
			default:
				return out
			}
		}
	}
	seq := uint64(0)
	send := func(code string, data any) {
		t.Helper()
		seq++
		var raw []byte
		if data != nil {
			raw = mustJSON(t, data)
		}
		if _, _, err := h.IngestFrame("mapa", "sess-mapa", mudcast.Frame{Seq: seq, DtMS: 5, Code: code, Data: raw}); err != nil {
			t.Fatalf("ingest %s seq %d: %v", code, seq, err)
		}
	}
	flush := func() { t.Helper(); h.Flush(clk.Advance(time.Second)) }
	sentinelTrace := mudcast.AgentTracePayload{Step: 9, Choice: secretSentinel, Candidates: []string{secretSentinel}, Goal: secretSentinel, Note: secretSentinel}

	send(mudcast.CodeGMCP, mudcast.GMCPPayload{Pkg: "Room.Info", Data: mustJSON(t, map[string]string{"name": secretSentinel, "zone": "Underdark"})})
	flush()
	drain() // pre-mask fanout is timeline-consistent; discard before assertions
	send(mudcast.CodeAgentTrace, mudcast.AgentTracePayload{Step: 1, Choice: "east"})
	flush()
	drain()
	if snap, _ := h.Snapshot("mapa"); len(snap.RecentAgent) != 1 {
		t.Fatalf("pre-mask benign trace missing: %+v", snap.RecentAgent)
	}

	// Queued before the tightening, then scrubbed from pending by it.
	send(mudcast.CodeAgentTrace, sentinelTrace)
	if got := h.streams["mapa"].pendingLen(); got != 1 {
		t.Fatalf("pending=%d want the sentinel trace only", got)
	}
	send(mudcast.CodeStatus, mudcast.StatusPayload{Mask: mudcast.MaskMap})
	if got := h.streams["mapa"].pendingLen(); got != 1 {
		t.Fatalf("pending=%d after tightening, want status only (trace scrubbed)", got)
	}
	flush()
	snap, _ := h.Snapshot("mapa")
	if snap.Mask != mudcast.MaskMap || len(snap.RecentAgent) != 0 {
		t.Fatalf("mask=%q recent_agent=%+v", snap.Mask, snap.RecentAgent)
	}
	if snap.Meta.Agent == nil || snap.Meta.Agent.Goal != "" {
		t.Fatalf("init meta goal leaked under map: %+v", snap.Meta.Agent)
	}
	if sum := h.Streams()[0]; sum.RoomName != "" || sum.ZoneName != "" || sum.Agent == nil || sum.Agent.Goal != "" {
		t.Fatalf("directory leaked under map: %+v agent=%+v", sum, sum.Agent)
	}
	assertNoSentinel(t, h, "mapa", nil)

	// Ingested while map is in force: consumed, never queued; o/g still flow.
	send(mudcast.CodeAgentTrace, sentinelTrace)
	send(mudcast.CodeGMCP, mudcast.GMCPPayload{Pkg: "Room.Info", Data: mustJSON(t, map[string]string{"name": secretSentinel})})
	send(mudcast.CodeOutput, "public\n")
	send(mudcast.CodeGMCP, mudcast.GMCPPayload{Pkg: "Char.Vitals", Data: mustJSON(t, map[string]any{"hp": 9})})
	if got := h.streams["mapa"].pendingLen(); got != 2 {
		t.Fatalf("pending=%d want output+vitals only", got)
	}
	flush()
	sawOutput := false
	for _, env := range drain() {
		if env.Frame == nil {
			continue
		}
		if env.Frame.Code == mudcast.CodeAgentTrace {
			t.Fatalf("agent frame fanned out under map: %s", env.Frame.Data)
		}
		if strings.Contains(string(env.Frame.Data), secretSentinel) {
			t.Fatalf("sentinel fanned out under map: %s", env.Frame.Data)
		}
		if env.Frame.Code == mudcast.CodeOutput {
			sawOutput = true
		}
	}
	if !sawOutput {
		t.Fatalf("output did not keep flowing under map")
	}
	header, frames, err := h.ExportClip("mapa")
	if err != nil {
		t.Fatal(err)
	}
	if header.Agent != nil && header.Agent.Goal != "" {
		t.Fatalf("clip header goal leaked: %+v", header.Agent)
	}
	for _, f := range frames {
		if f.Code == mudcast.CodeAgentTrace {
			t.Fatalf("clip contains agent frame under map: %s", f.Data)
		}
	}
	assertNoSentinel(t, h, "mapa", nil)

	// Lifting the mask re-enables traces (suppression was by mask, not seq).
	send(mudcast.CodeStatus, mudcast.StatusPayload{Mask: mudcast.MaskNone})
	flush()
	send(mudcast.CodeAgentTrace, mudcast.AgentTracePayload{Step: 2, Choice: "west"})
	flush()
	if snap, _ := h.Snapshot("mapa"); len(snap.RecentAgent) != 1 || snap.RecentAgent[0].Choice != "west" {
		t.Fatalf("post-lift trace missing: %+v", snap.RecentAgent)
	}
}
