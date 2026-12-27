package hub

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func gzipSize(t *testing.T, v any) int {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Len()
}

// Per-pane rate budget: sustained burst rejected fail-closed (seq unconsumed), refill re-accepts,
// other panes and controls unaffected, batch gap held for retry.
func TestPaneRateBudgetRejectsAndRefills(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("rate", 60, true))
	big := mustJSON(t, strings.Repeat("x", 30*1024))
	var rejectedSeq uint64
	for seq := uint64(1); seq <= 40; seq++ {
		_, _, err := h.IngestFrame("rate", "sess-rate", mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: big})
		if err != nil {
			if !errors.Is(err, ErrPaneRateLimited) || !errors.Is(err, ErrCapacity) {
				t.Fatalf("seq %d err=%v", seq, err)
			}
			rejectedSeq = seq
			break
		}
	}
	if rejectedSeq == 0 {
		t.Fatal("burst never rejected")
	}
	if got, _ := h.DroppedFrames("rate"); got < 1 {
		t.Fatalf("dropped=%d", got)
	}
	// Other pane independent.
	if _, _, err := h.IngestFrame("rate", "sess-rate", mudcast.Frame{Seq: 1, Pane: "other", Code: mudcast.CodeOutput, Data: big}); err != nil {
		t.Fatalf("other pane: %v", err)
	}
	// Control exempt while bucket exhausted.
	if _, _, err := h.IngestFrame("rate", "sess-rate", mudcast.Frame{Seq: rejectedSeq, Code: mudcast.CodeStatus, Data: mustJSON(t, mudcast.StatusPayload{Mask: mudcast.MaskMap})}); err != nil {
		t.Fatalf("control rate-limited: %v", err)
	}
	// Retry of the rejected seq after refill is accepted, not deduplicated (use a fresh seq slot:
	// rejected seq was consumed by the status above, so retry content on next seq).
	clk.Advance(2 * time.Second)
	if acc, dedup, err := h.IngestFrame("rate", "sess-rate", mudcast.Frame{Seq: rejectedSeq + 1, Code: mudcast.CodeOutput, Data: big}); !acc || dedup || err != nil {
		t.Fatalf("after refill acc=%v dedup=%v err=%v", acc, dedup, err)
	}
}

func TestPaneRateBudgetDisabledAndBatchGap(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now, PaneRateBytesPerSec: -1})
	tlRegister(t, h, testMeta("off", 60, true))
	big := mustJSON(t, strings.Repeat("x", 30*1024))
	for seq := uint64(1); seq <= 25; seq++ {
		if _, _, err := h.IngestFrame("off", "sess-off", mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: big}); err != nil {
			t.Fatalf("disabled limiter rejected seq %d: %v", seq, err)
		}
	}

	// Batch: a rate-rejected frame holds later frames (no cursor gap), retry succeeds.
	clk2 := tlClock()
	h2 := New(Config{Now: clk2.Now, PaneRateBytesPerSec: 8192, PaneBurstBytes: 8192})
	tlRegister(t, h2, testMeta("gap", 60, true))
	// Pre-charge the bucket with an unnumbered frame so seq1 (7002B) exceeds the remainder.
	if _, _, err := h2.IngestFrame("gap", "sess-gap", mudcast.Frame{Code: mudcast.CodeOutput, Data: mustJSON(t, strings.Repeat("y", 2000))}); err != nil {
		t.Fatal(err)
	}
	req := mudcast.BatchRequest{StreamID: "gap", SessionID: "sess-gap", BatchID: "b1", Frames: []mudcast.Frame{
		{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, strings.Repeat("y", 7000))},
		{Seq: 2, Code: mudcast.CodeOutput, Data: mustJSON(t, "small\n")},
	}}
	ack, err := h2.IngestBatch(req)
	if !errors.Is(err, ErrPaneRateLimited) || ack.HighestSeq != 0 {
		t.Fatalf("ack=%+v err=%v", ack, err)
	}
	clk2.Advance(10 * time.Second)
	ack, err = h2.IngestBatch(req)
	if err != nil || ack.Accepted != 2 || ack.Deduplicated != 0 {
		t.Fatalf("retry ack=%+v err=%v", ack, err)
	}
}

// Compressed snapshot budget: oversized history trimmed oldest-first, newest retained, meta intact.
func TestCompressedSnapshotBudget(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("snap", 0, true))
	state := uint32(12345)
	next := func() byte {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		return byte('a' + state%26)
	}
	for i := 0; i < 150; i++ {
		var sb strings.Builder
		for j := 0; j < 1800; j++ {
			sb.WriteByte(next())
		}
		line := sb.String() + fmt.Sprintf("-%d\n", i)
		if _, _, err := h.IngestFrame("snap", "sess-snap", mudcast.Frame{Seq: uint64(i + 1), Code: mudcast.CodeOutput, Data: mustJSON(t, line)}); err != nil {
			t.Fatal(err)
		}
		clk.Advance(100 * time.Millisecond)
	}
	h.Flush(clk.Now())
	snap, err := h.Snapshot("snap")
	if err != nil {
		t.Fatal(err)
	}
	if n := gzipSize(t, snap); n > MaxCompressedSnapshotBytes {
		t.Fatalf("compressed snapshot %d > budget %d (lines=%d)", n, MaxCompressedSnapshotBytes, len(snap.Scrollback))
	}
	if len(snap.Scrollback) == 0 || !strings.Contains(snap.Scrollback[len(snap.Scrollback)-1], "-149") {
		t.Fatalf("newest line not retained: %d lines", len(snap.Scrollback))
	}
	if snap.Meta.Character != "Pippin" || snap.State != StateLive {
		t.Fatalf("meta/state trimmed: %+v state=%q", snap.Meta.Character, snap.State)
	}
}

// Export outside the lock: concurrent publish/evict/compaction never tears exported frames;
// no-VOD trimmed flag semantics preserved.
func TestExportWindowConcurrentAndTrimmed(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now, PaneRateBytesPerSec: -1})
	m := testMeta("exp", 0, true)
	m.Retention.AllowVOD = false
	tlRegister(t, h, m)
	send := func(seq uint64) {
		t.Helper()
		if _, _, err := h.IngestFrame("exp", "sess-exp", mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: mustJSON(t, "x\n")}); err != nil {
			t.Fatal(err)
		}
		h.Flush(clk.Now())
	}
	send(1)
	clk.Advance(120 * time.Second)
	send(2)
	_, frames, trimmed, err := h.exportWindow("exp")
	if err != nil || !trimmed || len(frames) != 1 || frames[0].Seq != 2 {
		t.Fatalf("trimmed=%v frames=%+v err=%v", trimmed, frames, err)
	}

	// Concurrent exports while the published ring evicts and compacts (white-box appends).
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			_, fs, err := h.ExportClip("exp")
			if err != nil {
				t.Errorf("export: %v", err)
				return
			}
			for j := 1; j < len(fs); j++ {
				if fs[j].Seq != fs[j-1].Seq+1 {
					t.Errorf("torn export at %d: seq %d -> %d", j, fs[j-1].Seq, fs[j].Seq)
					return
				}
			}
		}
	}()
	payload := mustJSON(t, "x\n")
	for chunk := 0; chunk < 11; chunk++ {
		h.mu.Lock()
		s := h.streams["exp"]
		s.flushNow = clk.Now()
		for i := 0; i < 5000; i++ {
			seq := uint64(3 + chunk*5000 + i)
			s.appendPublishedFrameLocked(mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: payload})
		}
		h.mu.Unlock()
	}
	wg.Wait()
}

// ErrCapacity at stream cap (with resume-at-cap allowed) and viewer cap.
func TestErrCapacityStreamAndViewerCaps(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now, MaxStreams: 2})
	tlRegister(t, h, testMeta("a", 0, true))
	tlRegister(t, h, testMeta("b", 0, true))
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta("c", 0, true)}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("third stream err=%v", err)
	}
	m := testMeta("a", 0, true)
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: m, ResumeFromSeq: 1}); err != nil {
		t.Fatalf("resume at cap: %v", err)
	}
	var viewers []*Viewer
	for i := 0; i < maxStreamViewers; i++ {
		v, _, err := h.Subscribe("a")
		if err != nil {
			t.Fatalf("viewer %d: %v", i, err)
		}
		viewers = append(viewers, v)
	}
	if _, _, err := h.Subscribe("a"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("257th viewer err=%v", err)
	}
	h.Unsubscribe(viewers[0])
	v, _, err := h.Subscribe("a")
	if err != nil {
		t.Fatalf("subscribe after unsubscribe: %v", err)
	}
	h.Unsubscribe(v)
	for _, v := range viewers[1:] {
		h.Unsubscribe(v)
	}
}

// Pending deque: partial flush compacts (head>=1024), order and pendingBytes correct, panic clears indices.
func TestPendingDequeCompactionAndPurge(t *testing.T) {
	clk := tlClock()
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("dq", 60, true))
	payload := mustJSON(t, "x\n")
	for seq := uint64(1); seq <= 1500; seq++ {
		if _, _, err := h.IngestFrame("dq", "sess-dq", mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: payload}); err != nil {
			t.Fatal(err)
		}
	}
	clk.Advance(30 * time.Second)
	for seq := uint64(1501); seq <= 3000; seq++ {
		if _, _, err := h.IngestFrame("dq", "sess-dq", mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: payload}); err != nil {
			t.Fatal(err)
		}
	}
	h.Flush(clk.Advance(30 * time.Second)) // first 1500 due; compaction branch
	s := h.streams["dq"]
	if s.pendingLen() != 1500 || s.pendingBytes != 1500*len(payload) {
		t.Fatalf("after compaction len=%d bytes=%d head=%d", s.pendingLen(), s.pendingBytes, s.pendingHead)
	}
	if s.pending[s.pendingHead].frame.Seq != 1501 {
		t.Fatalf("head seq=%d", s.pending[s.pendingHead].frame.Seq)
	}
	if _, _, err := h.IngestFrame("dq", "sess-dq", mudcast.Frame{Seq: 3001, Code: mudcast.CodePanic}); err != nil {
		t.Fatal(err)
	}
	if s.pendingLen() != 0 || s.pendingBytes != 0 || s.pendingHead != 0 {
		t.Fatalf("panic purge indices len=%d bytes=%d head=%d", s.pendingLen(), s.pendingBytes, s.pendingHead)
	}
}

// Webhooks: 500 and slow/timeout receivers are accounted, logs never carry URL secrets,
// queue-full drops and expired jobs are counted.
func TestWebhookFailureAccountingAndRedaction(t *testing.T) {
	var logBuf syncBuffer
	log.SetOutput(&logBuf)
	defer log.SetOutput(os.Stderr)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	d := newWebhookDispatcher([]WebhookConfig{{URL: srv.URL + "/SECRETTOKEN?key=SECRETQ"}}, srv.Client())
	if d == nil {
		t.Fatal("nil dispatcher")
	}
	defer func() { close(d.queue) }()
	d.EmitStreamLive(mudcast.StreamSummary{StreamID: "s1", MUD: "m.example", Broadcaster: "b"}, "", time.Now())
	deadline := time.Now().Add(3 * time.Second)
	for d.stats().FailedStatus < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := d.stats().FailedStatus; got < 1 {
		t.Fatalf("failedStatus=%d", got)
	}
	if strings.Contains(logBuf.String(), "SECRETTOKEN") || strings.Contains(logBuf.String(), "SECRETQ") {
		t.Fatalf("webhook URL secret in log: %s", logBuf.String())
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slow.Close()
	d2 := newWebhookDispatcher([]WebhookConfig{{URL: slow.URL}}, &http.Client{Timeout: 100 * time.Millisecond})
	defer func() { close(d2.queue) }()
	d2.EmitStreamLive(mudcast.StreamSummary{StreamID: "s2", MUD: "m.example", Broadcaster: "b"}, "", time.Now())
	deadline = time.Now().Add(3 * time.Second)
	for d2.stats().FailedTransport < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := d2.stats().FailedTransport; got < 1 {
		t.Fatalf("failedTransport=%d", got)
	}

	// Queue-full accounting without a consumer goroutine.
	d3 := &webhookDispatcher{queue: make(chan webhookJob, 2)}
	d3.enqueue(webhookJob{url: "http://127.0.0.1/hook"})
	d3.enqueue(webhookJob{url: "http://127.0.0.1/hook"})
	d3.enqueue(webhookJob{url: "http://127.0.0.1/hook"})
	if got := d3.stats().DroppedQueueFull; got != 1 {
		t.Fatalf("droppedQueueFull=%d", got)
	}
	// Expired job never reaches the receiver.
	hits := 0
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer sink.Close()
	d4 := &webhookDispatcher{client: sink.Client(), queue: make(chan webhookJob, 1)}
	d4.deliver(webhookJob{url: sink.URL, body: []byte(`{}`), expires: time.Now().Add(-time.Second)})
	if hits != 0 || d4.stats().Expired != 1 {
		t.Fatalf("hits=%d expired=%d", hits, d4.stats().Expired)
	}
	// Hub-level accessor with no webhooks configured.
	if st := New(Config{}).WebhookStats(); st != (WebhookStats{}) {
		t.Fatalf("empty stats=%+v", st)
	}
	_ = io.Discard
}

func BenchmarkFlushStreams(b *testing.B) {
	for _, n := range []int{1, 10, 100} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			clk := tlClock()
			h := New(Config{Now: clk.Now})
			for i := 0; i < n; i++ {
				id := fmt.Sprintf("s%d", i)
				tlRegisterBench(b, h, id)
			}
			b.ReportAllocs()
			b.ResetTimer()
			var seq uint64 = 1
			for i := 0; i < b.N; i++ {
				for sIdx := 0; sIdx < n; sIdx++ {
					id := fmt.Sprintf("s%d", sIdx)
					_, _, _ = h.IngestFrame(id, "sess-"+id, mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: []byte(`"line\n"`)})
				}
				seq++
				h.Flush(clk.Now())
			}
		})
	}
}

func tlRegisterBench(b *testing.B, h *Hub, id string) {
	b.Helper()
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta(id, 0, true)}); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkExportUnderLoad(b *testing.B) {
	clk := tlClock()
	h := New(Config{Now: clk.Now, PaneRateBytesPerSec: -1})
	tlRegisterBench(b, h, "exp")
	payload := []byte(`"x\n"`)
	h.mu.Lock()
	s := h.streams["exp"]
	s.flushNow = clk.Now()
	for i := 1; i <= 5000; i++ {
		s.appendPublishedFrameLocked(mudcast.Frame{Seq: uint64(i), Code: mudcast.CodeOutput, Data: payload})
	}
	h.mu.Unlock()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := h.ExportClip("exp"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRenderClipCardPNG(b *testing.B) {
	header := mudcast.McastHeader{Title: "demo clip", MUDName: "Dark Pawns", Broadcaster: "tester"}
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = "You enter the hideout and look around carefully."
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := renderClipCardPNG(header, lines); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAppendPublishedFrameLocked(b *testing.B) {
	s := &stream{}
	payload := []byte(`"x\n"`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.appendPublishedFrameLocked(mudcast.Frame{Seq: uint64(i + 1), Code: mudcast.CodeOutput, Data: payload})
	}
}
