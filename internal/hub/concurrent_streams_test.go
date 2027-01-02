package hub

// Concurrent multi-stream isolation tests over the real hub HTTP/WebSocket
// handlers on a loopback httptest server, with synthetic data only.
//
//	go test -race -count=20 -run '^TestConcurrentStreamsIsolation$' ./internal/hub/
//	go test -v -count=1 -run '^TestConcurrentStreamsBoundedLoad$' ./internal/hub/ -mudcast.load
//
// Every content string carries a marker MK<stream>x<seq>Z, so any byte a
// consumer surface returns can be attributed to one stream and one frame.

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

var concurrentLoad = flag.Bool("mudcast.load", false, "run the bounded concurrent-stream load test (real clock, loopback)")

var isoMarkerRE = regexp.MustCompile(`MK(\d+)x(\d+)Z`)

func isoMark(idx, seq int) string { return fmt.Sprintf("MK%dx%dZ", idx, seq) }

// isoScan returns the content seqs (>0) found in b and an error if any marker
// belongs to a stream other than idx. Seq 0 is used for stream metadata.
func isoScan(idx int, b []byte) (seqs []int, meta bool, err error) {
	for _, m := range isoMarkerRE.FindAllSubmatch(b, -1) {
		owner, _ := strconv.Atoi(string(m[1]))
		seq, _ := strconv.Atoi(string(m[2]))
		if owner != idx {
			return nil, false, fmt.Errorf("stream %d surface carries marker %s of stream %d: %.300s", idx, m[0], owner, b)
		}
		if seq == 0 {
			meta = true
			continue
		}
		seqs = append(seqs, seq)
	}
	return seqs, meta, nil
}

func isoSorted(set map[int]bool) []int {
	out := make([]int, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func isoSet(t *testing.T, idx int, b []byte) []int {
	t.Helper()
	seqs, _, err := isoScan(idx, b)
	if err != nil {
		t.Fatal(err)
	}
	set := map[int]bool{}
	for _, s := range seqs {
		set[s] = true
	}
	return isoSorted(set)
}

// ---- HTTP / WebSocket clients ----

func isoHTTP(t *testing.T, srv *httptest.Server, method, path, token string, origin bool, body, out any) (int, []byte) {
	t.Helper()
	status, raw, err := isoDo(srv, method, path, token, origin, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s %s: status %d decode %q: %v", method, path, status, raw, err)
		}
	}
	return status, raw
}

// isoDo is safe to call from non-test goroutines.
func isoDo(srv *httptest.Server, method, path, token string, origin bool, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if origin {
		req.Header.Set("Origin", srv.URL)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

type isoStream struct {
	idx         int
	broadcaster string
	character   string
	delay       int
	ws          bool // producer transport: WebSocket ingest, else HTTP batch

	id, token, session string
	conn               *websocket.Conn
	batch              int
}

func (s *isoStream) wsURL(srv *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + path
}

// pair runs the real RFC 8628 code/approve/token flow.
func (s *isoStream) pair(t *testing.T, srv *httptest.Server) {
	t.Helper()
	var code mudcast.DeviceCodeResponse
	st, raw := isoHTTP(t, srv, "POST", "/v1/device/code", "", false, mudcast.DeviceCodeRequest{
		MUD: "same.example", Character: s.character, DelaySec: s.delay, AllowClips: true, AllowVOD: true,
	}, &code)
	if st != http.StatusOK {
		t.Fatalf("device code: %d %s", st, raw)
	}
	st, raw = isoHTTP(t, srv, "POST", "/v1/device/approve", "", true,
		map[string]string{"user_code": code.UserCode, "broadcaster": s.broadcaster}, nil)
	if st != http.StatusOK {
		t.Fatalf("device approve: %d %s", st, raw)
	}
	var tok mudcast.DeviceTokenResponse
	st, raw = isoHTTP(t, srv, "POST", "/v1/device/token", "", false,
		mudcast.DeviceTokenRequest{DeviceCode: code.DeviceCode}, &tok)
	if st != http.StatusOK || tok.AccessToken == "" || tok.StreamID == "" {
		t.Fatalf("device token: %d %s", st, raw)
	}
	s.id, s.token = tok.StreamID, tok.AccessToken
	s.session = fmt.Sprintf("sess-iso-%d", s.idx)
}

func (s *isoStream) hello() mudcast.HelloMessage {
	meta := testMeta("", s.delay, true)
	meta.SessionID = s.session
	meta.Title = "title " + isoMark(s.idx, 0)
	meta.MUD = "same.example"
	meta.Broadcaster = s.broadcaster
	meta.Character = s.character
	meta.Capabilities.VerifiedMUD = false
	return mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: meta}
}

func (s *isoStream) connect(t *testing.T, ctx context.Context, srv *httptest.Server) {
	t.Helper()
	hello := s.hello()
	if !s.ws {
		var ack mudcast.BatchAck
		st, raw := isoHTTP(t, srv, "POST", "/v1/ingest/batch", s.token, false,
			mudcast.BatchRequest{BatchID: "open", SessionID: s.session, Hello: &hello}, &ack)
		if st != http.StatusOK || ack.EffectiveDelay != s.delay {
			t.Fatalf("batch hello %d: %d %s", s.idx, st, raw)
		}
		return
	}
	conn, _, err := websocket.Dial(ctx, s.wsURL(srv, "/v1/ingest"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + s.token}},
	})
	if err != nil {
		t.Fatalf("ingest dial %d: %v", s.idx, err)
	}
	s.conn = conn
	if err := wsjson.Write(ctx, conn, mudcast.IngestEnvelope{Type: "hello", Hello: &hello}); err != nil {
		t.Fatalf("ingest hello %d: %v", s.idx, err)
	}
	var welcome mudcast.WelcomeMessage
	if err := wsjson.Read(ctx, conn, &welcome); err != nil {
		t.Fatalf("ingest welcome %d: %v", s.idx, err)
	}
	if welcome.StreamID != s.id || welcome.EffectiveDelay != s.delay {
		t.Fatalf("welcome %d = %+v, want id %s delay %d", s.idx, welcome, s.id, s.delay)
	}
}

// send returns only after the hub has applied every frame. It is safe to call
// from a non-test goroutine (one goroutine per stream).
func (s *isoStream) send(ctx context.Context, srv *httptest.Server, frames []mudcast.Frame) error {
	if !s.ws {
		s.batch++
		st, raw, err := isoDo(srv, "POST", "/v1/ingest/batch", s.token, false, mudcast.BatchRequest{
			BatchID: fmt.Sprintf("b%d", s.batch), StreamID: s.id, SessionID: s.session, Frames: frames,
		})
		if err != nil {
			return err
		}
		var ack mudcast.BatchAck
		if err := json.Unmarshal(raw, &ack); err != nil || st != http.StatusOK || ack.Accepted != len(frames) {
			return fmt.Errorf("batch stream %d: status %d body %s", s.idx, st, raw)
		}
		return nil
	}
	for i := range frames {
		if err := wsjson.Write(ctx, s.conn, mudcast.IngestEnvelope{Type: "frame", Frame: &frames[i]}); err != nil {
			return err
		}
	}
	if err := wsjson.Write(ctx, s.conn, mudcast.IngestEnvelope{Type: "ping"}); err != nil {
		return err
	}
	for {
		var reply struct {
			Type  string          `json:"type"`
			Error json.RawMessage `json:"error"`
		}
		if err := wsjson.Read(ctx, s.conn, &reply); err != nil {
			return err
		}
		switch reply.Type {
		case "pong":
			return nil
		case "ack":
		default:
			return fmt.Errorf("ws ingest stream %d: %s %s", s.idx, reply.Type, reply.Error)
		}
	}
}

// phaseFrames builds output x3, marker, Room.Info and agent trace at base+1..base+6.
func (s *isoStream) phaseFrames(t *testing.T, base int) []mudcast.Frame {
	t.Helper()
	f := func(n int, code string, v any) mudcast.Frame {
		return mudcast.Frame{Seq: uint64(base + n), DtMS: 10, Code: code, Data: mustJSON(t, v)}
	}
	m := func(n int) string { return isoMark(s.idx, base+n) }
	return []mudcast.Frame{
		f(1, mudcast.CodeOutput, m(1)+"\n"),
		f(2, mudcast.CodeOutput, m(2)+"\n"),
		f(3, mudcast.CodeOutput, m(3)+"\n"),
		f(4, mudcast.CodeMarker, mudcast.MarkerPayload{Label: m(4), Kind: "clip"}),
		f(5, mudcast.CodeGMCP, mudcast.GMCPPayload{Pkg: "Room.Info", Data: mustJSON(t, map[string]string{"name": m(5)})}),
		f(6, mudcast.CodeAgentTrace, mudcast.AgentTracePayload{Step: base + 6, Choice: m(6)}),
	}
}

type isoViewer struct {
	stream *isoStream
	conn   *websocket.Conn
	done   chan struct{}

	mu       sync.Mutex
	seqs     map[int]bool
	counts   map[int]int // "viewers" envelopes seen per count value
	first    []byte      // first init message
	sawMeta  bool
	statuses []mudcast.StatusPayload
	err      error
}

func isoWatch(t *testing.T, ctx context.Context, srv *httptest.Server, s *isoStream) *isoViewer {
	t.Helper()
	conn, _, err := websocket.Dial(ctx, s.wsURL(srv, "/v1/watch/"+s.id), nil)
	if err != nil {
		t.Fatalf("watch dial %d: %v", s.idx, err)
	}
	conn.SetReadLimit(4 << 20)
	v := &isoViewer{stream: s, conn: conn, done: make(chan struct{}), seqs: map[int]bool{}, counts: map[int]int{}}
	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("watch init %d: %v", s.idx, err)
	}
	v.first = raw
	v.record(raw)
	go func() {
		defer close(v.done)
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			v.record(raw)
		}
	}()
	return v
}

func (v *isoViewer) record(raw []byte) {
	seqs, meta, err := isoScan(v.stream.idx, raw)
	var env mudcast.WatchEnvelope
	if jerr := json.Unmarshal(raw, &env); err == nil {
		err = jerr
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err != nil && v.err == nil {
		v.err = err
	}
	for _, s := range seqs {
		v.seqs[s] = true
	}
	v.sawMeta = v.sawMeta || meta
	if env.ViewerCount != nil {
		v.counts[*env.ViewerCount]++
	}
	if env.Frame != nil && env.Frame.Code == mudcast.CodeStatus {
		var st mudcast.StatusPayload
		if json.Unmarshal(env.Frame.Data, &st) == nil {
			v.statuses = append(v.statuses, st)
		}
	}
}

func (v *isoViewer) received(t *testing.T) []int {
	t.Helper()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		t.Fatal(v.err)
	}
	return isoSorted(v.seqs)
}

func (v *isoViewer) count(n int) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.counts[n]
}

// isoBarrier returns once every watcher has read everything the hub had queued
// for it: a throwaway in-process subscription emits a "viewers" envelope behind
// all earlier fanout on the same FIFO.
func isoBarrier(t *testing.T, h *Hub, s *isoStream, watchers []*isoViewer) {
	t.Helper()
	n := len(watchers) + 1
	before := make([]int, len(watchers))
	for i, v := range watchers {
		before[i] = v.count(n)
	}
	dummy, _, err := h.Subscribe(s.id)
	if err != nil {
		t.Fatalf("barrier subscribe %d: %v", s.idx, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for i, v := range watchers {
		for v.count(n) <= before[i] {
			if time.Now().After(deadline) {
				t.Fatalf("barrier timeout on stream %d watcher %d", s.idx, i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	h.Unsubscribe(dummy)
}

// TestConcurrentStreamsIsolation runs six streams from one MUD (five
// broadcasters, one of them with two characters) with distinct delays over a
// fake hub clock. At every release boundary (one second before and exactly at
// t_pub) each surface must hold exactly the model's set of markers.
func TestConcurrentStreamsIsolation(t *testing.T) {
	t.Setenv("MUDCAST_CLIP_MIN_FREE_BYTES", "0")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()

	start := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	clk := newFakeClock(start)
	dir := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Now: clk.Now, RequireAuth: true, Directory: store, ClipsDir: filepath.Join(dir, "clips")})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	const panicked, stopped = 0, 2
	streams := []*isoStream{
		{idx: 0, broadcaster: "alice", character: "Ayla", delay: 20, ws: true},
		{idx: 1, broadcaster: "bob", character: "Borin", delay: 10},
		{idx: 2, broadcaster: "carol", character: "Cedra", delay: 30, ws: true},
		{idx: 3, broadcaster: "dave", character: "Dorn", delay: 10, ws: true},
		{idx: 4, broadcaster: "alice", character: "Elowen", delay: 20}, // same broadcaster as the panicked stream
		{idx: 5, broadcaster: "frank", character: "Fenn", delay: 30},
	}
	for _, s := range streams {
		s.pair(t, srv)
		s.connect(t, ctx, srv)
	}

	watchers := make([][]*isoViewer, len(streams))
	join := func(s *isoStream) *isoViewer {
		v := isoWatch(t, ctx, srv, s)
		watchers[s.idx] = append(watchers[s.idx], v)
		return v
	}
	defer func() {
		for _, list := range watchers {
			for _, v := range list {
				_ = v.conn.CloseNow()
			}
		}
		for _, s := range streams {
			if s.conn != nil {
				_ = s.conn.CloseNow()
			}
		}
	}()
	for _, s := range streams {
		join(s)
		join(s)
	}

	// Model. release[idx][seq] is the virtual second at which seq may first appear.
	release := make([]map[int]int, len(streams))
	for i := range release {
		release[i] = map[int]int{}
	}
	now := 0
	isPanicked, isStopped := false, false
	published := func(idx, at int) []int {
		set := map[int]bool{}
		for seq, due := range release[idx] {
			if due <= at {
				set[seq] = true
			}
		}
		return isoSorted(set)
	}

	// Hammer public read surfaces from other goroutines throughout. ceiling is
	// raised before the Flush that may release a seq, never after.
	ceiling := make([]atomic.Int64, len(streams))
	hammerCtx, hammerStop := context.WithCancel(ctx)
	var hammer sync.WaitGroup
	var hammerReads atomic.Int64
	hammerErr := make(chan error, 16)
	report := func(err error) {
		select {
		case hammerErr <- err:
		default:
		}
	}
	defer func() { hammerStop(); hammer.Wait() }()
	for _, s := range streams {
		hammer.Add(1)
		go func(s *isoStream) {
			defer hammer.Done()
			for hammerCtx.Err() == nil {
				st, body, err := isoDo(srv, "GET", "/v1/streams/"+s.id+"/clip.mcast", "", false, nil)
				if err != nil {
					report(err)
					return
				}
				if st == http.StatusOK {
					seqs, _, err := isoScan(s.idx, body)
					if err != nil {
						report(err)
						return
					}
					max := int(ceiling[s.idx].Load())
					for _, seq := range seqs {
						if seq > max {
							report(fmt.Errorf("stream %d clip released seq %d above ceiling %d", s.idx, seq, max))
							return
						}
					}
					hammerReads.Add(1)
				}
				st, body, err = isoDo(srv, "GET", "/v1/streams", "", false, nil)
				if err != nil {
					report(err)
					return
				}
				var list []json.RawMessage
				if st != http.StatusOK || json.Unmarshal(body, &list) != nil {
					report(fmt.Errorf("/v1/streams: %d %s", st, body))
					return
				}
				for _, entry := range list {
					var sum mudcast.StreamSummary
					_ = json.Unmarshal(entry, &sum)
					for _, other := range streams {
						if other.id != sum.StreamID {
							continue
						}
						if _, _, err := isoScan(other.idx, entry); err != nil {
							report(err)
							return
						}
					}
				}
				time.Sleep(2 * time.Millisecond)
			}
		}(s)
	}

	// sendAll ingests base+1..base+6 on the given streams concurrently.
	sendAll := func(base int, targets []*isoStream, extra ...func() error) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make([]error, len(targets)+len(extra))
		for i, s := range targets {
			frames := s.phaseFrames(t, base)
			for n := 1; n <= 6; n++ {
				release[s.idx][base+n] = now + s.delay
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				for _, f := range frames { // one call per frame to interleave streams
					if errs[i] = s.send(ctx, srv, []mudcast.Frame{f}); errs[i] != nil {
						return
					}
				}
			}()
		}
		for i, fn := range extra {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[len(targets)+i] = fn()
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	check := func() {
		t.Helper()
		var list []mudcast.StreamSummary
		isoHTTP(t, srv, "GET", "/v1/streams", "", false, nil, &list)
		wantListed := 0
		for _, s := range streams {
			if now >= s.delay && !(isStopped && s.idx == stopped) {
				wantListed++
			}
		}
		if len(list) != wantListed {
			t.Fatalf("t=%d: directory has %d streams, want %d: %+v", now, len(list), wantListed, list)
		}
		for _, sum := range list {
			i := slices.IndexFunc(streams, func(s *isoStream) bool { return s.id == sum.StreamID })
			if i < 0 {
				t.Fatalf("t=%d: unknown directory stream %q", now, sum.StreamID)
			}
			// RoomName must be this stream's newest published Room.Info.
			wantRoom := ""
			for _, seq := range published(i, now) {
				if seq%10 == 5 {
					wantRoom = isoMark(i, seq)
				}
			}
			if isPanicked && i == panicked {
				wantRoom = ""
			}
			if sum.RoomName != wantRoom || sum.Broadcaster != streams[i].broadcaster || sum.Character != streams[i].character {
				t.Fatalf("t=%d: summary %d = %+v, want room %q", now, i, sum, wantRoom)
			}
		}
		for _, s := range streams {
			path := "/v1/streams/" + s.id + "/clip.mcast"
			st, body := isoHTTP(t, srv, "GET", path, "", false, nil, nil)
			gone := isStopped && s.idx == stopped
			dark := isPanicked && s.idx == panicked
			switch {
			case gone || now < s.delay:
				if st != http.StatusNotFound {
					t.Fatalf("t=%d: clip %d status %d, want 404: %s", now, s.idx, st, body)
				}
			default:
				want := published(s.idx, now)
				if dark {
					want = []int{}
				}
				if got := isoSet(t, s.idx, body); st != http.StatusOK || !slices.Equal(got, want) {
					t.Fatalf("t=%d: clip %d status %d seqs %v, want %v", now, s.idx, st, got, want)
				}
			}
			if gone {
				continue
			}
			// Snapshot: scrollback + agent traces accumulate, GMCP keeps only the newest.
			snap, err := h.Snapshot(s.id)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(snap)
			if got, want := isoSet(t, s.idx, raw), isoSnapshotSet(published(s.idx, now), dark); !slices.Equal(got, want) {
				t.Fatalf("t=%d: snapshot %d seqs %v, want %v", now, s.idx, got, want)
			}
			if _, meta, _ := isoScan(s.idx, raw); meta != (now >= s.delay) {
				t.Fatalf("t=%d: snapshot %d metadata visible=%v before/after publication", now, s.idx, meta)
			}
			isoBarrier(t, h, s, watchers[s.idx])
		}
		for _, s := range streams {
			// The first two watchers of each stream are live from t=0. A panicked or
			// stopped stream keeps only what was delivered before the action.
			for i, v := range watchers[s.idx][:2] {
				if got, want := v.received(t), published(s.idx, now); !slices.Equal(got, want) {
					t.Fatalf("t=%d: live watcher %d.%d seqs %v, want %v", now, s.idx, i, got, want)
				}
			}
			for _, v := range watchers[s.idx][2:] {
				v.received(t) // surfaces any cross-stream error
			}
		}
		select {
		case err := <-hammerErr:
			t.Fatal(err)
		default:
		}
	}
	// step advances the clock to virtual second `to`, flushing and checking.
	step := func(to int) {
		t.Helper()
		if to < now {
			t.Fatalf("clock cannot go back from %d to %d", now, to)
		}
		for _, s := range streams {
			if p := published(s.idx, to); len(p) > 0 {
				ceiling[s.idx].Store(int64(p[len(p)-1]))
			}
		}
		at := clk.Advance(time.Duration(to-now) * time.Second)
		now = to
		var wg sync.WaitGroup // concurrent flushers must not double-publish or reorder
		for range 3 {
			wg.Add(1)
			go func() { defer wg.Done(); h.Flush(at) }()
		}
		wg.Wait()
		check()
	}

	// Phase 1 at t=0.
	sendAll(0, streams)
	check()
	for _, to := range []int{9, 10, 19, 20, 29, 30} {
		step(to)
	}

	// Cross-producer attempt: bob's token cannot write into alice's stream.
	bob, alice := streams[1], streams[panicked]
	st, body := isoHTTP(t, srv, "POST", "/v1/ingest/batch", bob.token, false, mudcast.BatchRequest{
		BatchID: "intrude", StreamID: alice.id, SessionID: alice.session,
		Frames: []mudcast.Frame{{Seq: 900, Code: mudcast.CodeOutput, Data: mustJSON(t, isoMark(1, 900)+"\n")}},
	}, nil)
	if st != http.StatusConflict {
		t.Fatalf("cross-producer batch: %d %s, want 409", st, body)
	}

	// Late joiners see exactly their own published history.
	step(40)
	for _, s := range streams {
		for range 2 {
			v := join(s)
			if got, want := isoSet(t, s.idx, v.first), isoSnapshotSet(published(s.idx, now), false); !slices.Equal(got, want) {
				t.Fatalf("late watcher %d init seqs %v, want %v", s.idx, got, want)
			}
		}
	}

	// Save clips before the panic/stop; saved files must stay disjoint.
	saved := map[int]string{}
	for _, idx := range []int{1, 4, 5} {
		var created struct {
			McastURL string `json:"mcast_url"`
			CardURL  string `json:"card_url"`
		}
		st, body := isoHTTP(t, srv, "POST", "/v1/streams/"+streams[idx].id+"/clips", "", false, map[string]string{}, &created)
		if st != http.StatusCreated {
			t.Fatalf("save clip %d: %d %s", idx, st, body)
		}
		_, clip := isoHTTP(t, srv, "GET", created.McastURL, "", false, nil, nil)
		if got, want := isoSet(t, idx, clip), published(idx, now); !slices.Equal(got, want) {
			t.Fatalf("saved clip %d seqs %v, want %v", idx, got, want)
		}
		_, card := isoHTTP(t, srv, "GET", created.CardURL, "", false, nil, nil)
		isoSet(t, idx, card)
		saved[idx] = string(clip)
		saved[idx+100] = created.McastURL
	}

	// Phase 2 at t=40: queued on every stream.
	sendAll(10, streams)
	step(45)

	// Panic alice/Ayla and stop carol while the other four keep producing.
	survivors := []*isoStream{streams[1], streams[3], streams[4], streams[5]}
	gone := streams[stopped]
	sendAll(20, survivors,
		func() error {
			return alice.send(ctx, srv, []mudcast.Frame{{Seq: 50, Code: mudcast.CodePanic, Data: json.RawMessage(`{}`)}})
		},
		func() error {
			st, body, err := isoDo(srv, "POST", "/v1/device/revoke", gone.token, true, nil)
			if err == nil && st != http.StatusNoContent {
				err = fmt.Errorf("revoke: %d %s", st, body)
			}
			return err
		},
	)
	isPanicked, isStopped = true, true
	// Purged and stopped queues must never be released.
	for _, idx := range []int{panicked, stopped} {
		for seq, due := range release[idx] {
			if due > now {
				delete(release[idx], seq)
			}
		}
	}
	// Post-panic content is consumed and suppressed; a stopped producer is refused.
	if err := alice.send(ctx, srv, alice.phaseFrames(t, 30)); err != nil {
		t.Fatal(err)
	}
	st, body = isoHTTP(t, srv, "POST", "/v1/ingest/batch", gone.token, false, mudcast.BatchRequest{
		BatchID: "after-stop", StreamID: gone.id, SessionID: gone.session, Frames: gone.phaseFrames(t, 30),
	}, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("ingest after stop: %d %s, want 401", st, body)
	}
	for _, v := range watchers[stopped] {
		select {
		case <-v.done:
		case <-time.After(5 * time.Second):
			t.Fatal("stopped stream watcher was not disconnected")
		}
	}
	check()
	for i, v := range watchers[panicked] {
		v.mu.Lock()
		dark := slices.ContainsFunc(v.statuses, func(s mudcast.StatusPayload) bool { return s.Mask == mudcast.MaskBlackout })
		v.mu.Unlock()
		if !dark {
			t.Fatalf("panicked watcher %d got no blackout status", i)
		}
	}
	for _, idx := range []int{1, 3, 4, 5} {
		for i, v := range watchers[idx] {
			v.mu.Lock()
			for _, s := range v.statuses {
				if s.Mask == mudcast.MaskBlackout {
					t.Errorf("blackout leaked to stream %d watcher %d", idx, i)
				}
			}
			v.mu.Unlock()
		}
	}
	st, body = isoHTTP(t, srv, "POST", "/v1/streams/"+alice.id+"/clips", "", false, map[string]string{}, nil)
	if st != http.StatusConflict {
		t.Fatalf("save during blackout: %d %s, want 409", st, body)
	}

	// Release the rest on each stream's own horizon.
	for _, to := range []int{49, 50, 54, 55, 59, 60, 64, 65, 69, 70, 74, 75, 200} {
		step(to)
	}

	// Late watchers of survivors end with the same union as live watchers
	// (except the phase 1 marker, which snapshots do not retain).
	for _, idx := range []int{1, 3, 4, 5} {
		for _, v := range watchers[idx][2:] {
			want := published(idx, now)
			want = slices.DeleteFunc(want, func(seq int) bool { return seq == 4 })
			if got := v.received(t); !slices.Equal(got, want) {
				t.Fatalf("late watcher %d seqs %v, want %v", idx, got, want)
			}
		}
	}
	for _, idx := range []int{1, 4, 5} {
		if _, clip := isoHTTP(t, srv, "GET", saved[idx+100], "", false, nil, nil); string(clip) != saved[idx] {
			t.Fatalf("saved clip %d changed after other streams' panic/stop", idx)
		}
	}
	hammerStop()
	hammer.Wait()
	select {
	case err := <-hammerErr:
		t.Fatal(err)
	default:
	}
	if hammerReads.Load() == 0 {
		t.Fatal("hammer never read a published clip; concurrency coverage is vacuous")
	}
}

// isoSnapshotSet is what a late joiner may see for the published seqs: output
// lines and agent traces in full, plus only the newest Room.Info (seq%10==5);
// markers (seq%10==4) are not retained.
func isoSnapshotSet(published []int, dark bool) []int {
	out := []int{}
	if dark {
		return out
	}
	room := 0
	for _, s := range published {
		if s%10 == 5 {
			room = s
		}
	}
	for _, s := range published {
		if s%10 == 4 || (s%10 == 5 && s != room) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// ---- Bounded load test (opt-in) ----

const (
	loadStreams  = 16
	loadViewers  = 4 // two live from the start, two joining mid-broadcast
	loadFrames   = 250
	loadInterval = 20 * time.Millisecond
	loadPayload  = 512
	loadDelay    = time.Second // smallest non-zero protocol delay
	loadJoinAt   = 150         // frames sent before the late viewers join
	loadFlush    = 100 * time.Millisecond
)

// TestConcurrentStreamsBoundedLoad drives 16 WebSocket producers and 64
// WebSocket viewers on loopback against the real clock, flushing every 100ms as
// cmd/mudcast-server does. Latency is receive time minus producer send start
// minus the publication delay. Producers, hub and viewers share one process, so
// memory figures include all three.
func TestConcurrentStreamsBoundedLoad(t *testing.T) {
	if !*concurrentLoad {
		t.Skip("opt-in: pass -mudcast.load")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	heap := func() (uint64, uint64) {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc, m.Sys
	}
	runtime.GC()
	baseHeap, baseSys := heap()
	baseGoroutines := runtime.NumGoroutine()

	h := New(Config{MaxStreams: loadStreams})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	var peakHeap, peakSys atomic.Uint64
	var background sync.WaitGroup
	bgCtx, bgStop := context.WithCancel(ctx)
	defer bgStop()
	background.Add(1)
	go func() {
		defer background.Done()
		tick := time.NewTicker(loadFlush)
		defer tick.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case now := <-tick.C:
				h.Flush(now)
				a, s := heap()
				peakHeap.Store(max(peakHeap.Load(), a))
				peakSys.Store(max(peakSys.Load(), s))
			}
		}
	}()

	streams := make([]*isoStream, loadStreams)
	sentAt := make([][]atomic.Int64, loadStreams)
	for i := range streams {
		s := &isoStream{idx: i, broadcaster: fmt.Sprintf("load%d", i), character: "c", delay: int(loadDelay / time.Second), ws: true,
			id: fmt.Sprintf("load-%d", i), session: fmt.Sprintf("sess-load-%d", i)}
		streams[i] = s
		sentAt[i] = make([]atomic.Int64, loadFrames+1)
		conn, _, err := websocket.Dial(ctx, s.wsURL(srv, "/v1/ingest"), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		s.conn = conn
		hello := s.hello()
		hello.Meta.StreamID = s.id
		if err := wsjson.Write(ctx, conn, mudcast.IngestEnvelope{Type: "hello", Hello: &hello}); err != nil {
			t.Fatal(err)
		}
		var welcome mudcast.WelcomeMessage
		if err := wsjson.Read(ctx, conn, &welcome); err != nil || welcome.StreamID != s.id {
			t.Fatalf("welcome %d: %+v %v", i, welcome, err)
		}
	}

	type result struct {
		latencies []time.Duration
		first     int // lowest seq seen
		err       error
	}
	results := make(chan result, loadStreams*loadViewers)
	var viewersDone sync.WaitGroup
	watch := func(s *isoStream) error {
		conn, _, err := websocket.Dial(ctx, s.wsURL(srv, "/v1/watch/"+s.id), nil)
		if err != nil {
			return err
		}
		conn.SetReadLimit(4 << 20)
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		viewersDone.Add(1)
		go func() {
			defer viewersDone.Done()
			defer conn.CloseNow()
			r := result{latencies: make([]time.Duration, 0, loadFrames)}
			last := 0
			defer func() { results <- r }()
			for {
				recv := time.Now()
				var env mudcast.WatchEnvelope
				if r.err = json.Unmarshal(raw, &env); r.err != nil {
					return
				}
				seqs, _, err := isoScan(s.idx, raw)
				if err != nil {
					r.err = err
					return
				}
				for _, seq := range seqs {
					sent := sentAt[s.idx][seq].Load()
					age := time.Duration(recv.UnixNano() - sent)
					if sent == 0 || age < loadDelay {
						r.err = fmt.Errorf("stream %d seq %d released early: age %v", s.idx, seq, age)
						return
					}
					switch {
					case last == 0:
						r.first = seq
					case env.Init != nil && seq <= last: // repeated init overlaps history
						continue
					case seq != last+1:
						r.err = fmt.Errorf("stream %d: seq %d after %d (gap, duplicate or reorder)", s.idx, seq, last)
						return
					}
					last = seq
					if env.Frame != nil {
						r.latencies = append(r.latencies, age-loadDelay)
					}
				}
				if last == loadFrames {
					return
				}
				if _, raw, err = conn.Read(ctx); err != nil {
					r.err = fmt.Errorf("stream %d viewer read at seq %d: %w", s.idx, last, err)
					return
				}
			}
		}()
		return nil
	}
	for _, s := range streams {
		for range loadViewers / 2 {
			if err := watch(s); err != nil {
				t.Fatal(err)
			}
		}
	}

	begin := time.Now()
	var producers sync.WaitGroup
	producerErr := make(chan error, loadStreams*2)
	reached := make(chan struct{}, loadStreams)
	for _, s := range streams {
		producers.Add(1)
		go func() {
			defer producers.Done()
			tick := time.NewTicker(loadInterval)
			defer tick.Stop()
			for seq := 1; seq <= loadFrames; seq++ {
				mark := isoMark(s.idx, seq)
				data, _ := json.Marshal(mark + strings.Repeat(".", loadPayload-len(mark)-1) + "\n")
				sentAt[s.idx][seq].Store(time.Now().UnixNano())
				if err := wsjson.Write(ctx, s.conn, mudcast.IngestEnvelope{Type: "frame",
					Frame: &mudcast.Frame{Seq: uint64(seq), DtMS: loadInterval.Milliseconds(), Code: mudcast.CodeOutput, Data: data}}); err != nil {
					producerErr <- err
					return
				}
				if seq == loadJoinAt {
					reached <- struct{}{}
				}
				<-tick.C
			}
			// The pong proves every frame was applied without an error reply.
			if err := wsjson.Write(ctx, s.conn, mudcast.IngestEnvelope{Type: "ping"}); err != nil {
				producerErr <- err
				return
			}
			var reply struct {
				Type string `json:"type"`
			}
			if err := wsjson.Read(ctx, s.conn, &reply); err != nil || reply.Type != "pong" {
				producerErr <- fmt.Errorf("stream %d producer reply %q: %v", s.idx, reply.Type, err)
			}
		}()
	}
	for range loadStreams {
		select {
		case <-reached:
		case <-ctx.Done():
			t.Fatal("producers stalled")
		}
	}
	for _, s := range streams {
		for range loadViewers / 2 {
			if err := watch(s); err != nil {
				t.Fatal(err)
			}
		}
	}
	producers.Wait()
	viewersDone.Wait()
	elapsed := time.Since(begin)
	close(producerErr)
	for err := range producerErr {
		t.Error(err)
	}

	var latencies []time.Duration
	fromStart := 0
	for range loadStreams * loadViewers {
		r := <-results
		if r.err != nil {
			t.Error(r.err)
		}
		if r.first == 1 {
			fromStart++
		}
		latencies = append(latencies, r.latencies...)
	}
	for _, s := range streams {
		if n, err := h.DroppedFrames(s.id); err != nil || n != 0 {
			t.Errorf("stream %d dropped=%d err=%v", s.idx, n, err)
		}
	}
	if t.Failed() || len(latencies) == 0 {
		t.FailNow()
	}

	runtime.GC()
	retainedHeap, _ := heap()
	for _, s := range streams {
		h.StopStream(s.id)
		_ = s.conn.CloseNow()
	}
	bgStop()
	background.Wait()
	srv.Client().CloseIdleConnections()
	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > baseGoroutines+4 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > baseGoroutines+4 {
		t.Errorf("goroutines %d after teardown, baseline %d", n, baseGoroutines)
	}
	runtime.GC()
	afterHeap, _ := heap()

	slices.Sort(latencies)
	pct := func(p int) time.Duration { return latencies[(len(latencies)-1)*p/100].Round(time.Millisecond) }
	mib := func(b uint64) float64 { return float64(b) / (1 << 20) }
	t.Logf("load: %d streams x %d viewers, %d frames/stream x %dB every %v, delay %v, flush %v, elapsed %v",
		loadStreams, loadViewers, loadFrames, loadPayload, loadInterval, loadDelay, loadFlush, elapsed.Round(time.Millisecond))
	t.Logf("latency over delay: n=%d p50=%v p95=%v p99=%v max=%v; viewers with history from seq 1: %d/%d",
		len(latencies), pct(50), pct(95), pct(99), pct(100), fromStart, loadStreams*loadViewers)
	t.Logf("memory MiB: heap base=%.1f peak=%.1f retained(post-GC, streams resident)=%.1f after-stop=%.1f; sys base=%.1f peak=%.1f",
		mib(baseHeap), mib(peakHeap.Load()), mib(retainedHeap), mib(afterHeap), mib(baseSys), mib(peakSys.Load()))
}
