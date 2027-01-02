package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/hub"
)

// testClock is a hub clock the test moves by hand.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Blocks through the operator socket with retention, on a hub clock the
// test moves: ?ttl= records a block that expires on its own and is logged
// with its expiry; GET /blocks lists what is in force and ?state= the
// lifted and expired records still retained, each with who ended it and
// when it will be purged; DELETE lifts a block and keeps the record; an
// expired block is not "in force" from the moment it expires, before any
// sweep; an invalid ttl is a 400 that records nothing; the private metrics
// count both sets; and once the retention period passes, the sweep removes
// the record from the socket and from blocks.json. Moderation keeps working
// under -read-only, and none of it is on the public mux.
func TestOperatorBlockRetention(t *testing.T) {
	if _, err := net.ResolveUnixAddr("unix", "control.sock"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	blocks, err := hub.OpenBlockStore(filepath.Join(dir, "blocks.json"))
	if err != nil {
		t.Fatal(err)
	}
	clk := &testClock{now: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	t0 := clk.Now()
	day := 24 * time.Hour
	logs := captureLogs(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := hub.New(hub.Config{Blocks: blocks, Now: clk.Now})
	if err := operatorServer(ctx, dir, h, &serverCounters{}, true, false); err != nil {
		if errors.Is(err, syscall.EPERM) {
			t.Skipf("unix socket listen not permitted in this environment: %v", err)
		}
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "operator", "control.sock")
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	defer client.CloseIdleConnections()

	call := func(method, path string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, "http://local"+path, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		buf.ReadFrom(resp.Body)
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q, want no-store", method, path, cc)
		}
		return resp.StatusCode, buf.Bytes()
	}
	block := func(path string) (int, hub.Block) {
		t.Helper()
		status, body := call(http.MethodPut, path)
		var b hub.Block
		if status == http.StatusOK {
			if err := json.Unmarshal(body, &b); err != nil {
				t.Fatalf("PUT %s: decode %s: %v", path, body, err)
			}
		}
		return status, b
	}
	// list is GET /blocks with the given ?state= ("" for the default).
	list := func(state string) []hub.Block {
		t.Helper()
		path := "/blocks"
		if state != "" {
			path += "?state=" + state
		}
		status, body := call(http.MethodGet, path)
		var out []hub.Block
		if status != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, status, body)
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("GET %s: decode %s: %v", path, body, err)
		}
		return out
	}
	metrics := func() map[string]any {
		t.Helper()
		status, body := call(http.MethodGet, "/debug/metrics")
		var snap map[string]any
		if status != http.StatusOK || json.Unmarshal(body, &snap) != nil {
			t.Fatalf("GET /debug/metrics: %d %s", status, body)
		}
		return snap
	}
	file := func() (string, map[string]json.RawMessage) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, "blocks.json"))
		if err != nil {
			t.Fatal(err)
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(raw, &top); err != nil {
			t.Fatal(err)
		}
		return string(raw), top
	}

	if got := list(""); len(got) != 0 {
		t.Fatalf("blocks on a fresh hub: %+v", got)
	}

	// A time-limited block is returned as stored, with its expiry.
	status, pilot := block("/blocks/stream/pilot?reason=harassment&by=zach&ttl=7d")
	if status != http.StatusOK || pilot.State != hub.BlockActive || !pilot.ExpiresAt.Equal(t0.Add(7*day)) || pilot.Reason != "harassment" {
		t.Fatalf("block pilot: %d %+v", status, pilot)
	}
	status, alice := block("/blocks/broadcaster/ALICE?by=zach")
	if status != http.StatusOK || alice.State != hub.BlockActive || !alice.ExpiresAt.IsZero() {
		t.Fatalf("block alice: %d %+v", status, alice)
	}
	// An invalid ttl is a 400 that records nothing.
	for _, ttl := range []string{"-1d", "1x", "abc", "3651d", "522w", "1.5d", "7dd"} {
		if status, _ := call(http.MethodPut, "/blocks/stream/never?ttl="+ttl); status != http.StatusBadRequest {
			t.Errorf("PUT with ttl=%s: %d, want 400", ttl, status)
		}
	}
	if raw, _ := file(); strings.Contains(raw, "never") {
		t.Errorf("a refused ttl was recorded:\n%s", raw)
	}
	// ttl=0 is a block without expiry, like no ttl at all.
	if status, b := block("/blocks/stream/zero?ttl=0"); status != http.StatusOK || !b.ExpiresAt.IsZero() {
		t.Fatalf("block zero with ttl=0: %d %+v", status, b)
	}
	if got := list(""); len(got) != 3 {
		t.Fatalf("blocks in force = %+v", got)
	}

	// Lift alice: gone from the default listing, kept as a lifted record
	// with who lifted it and when the record will be purged.
	clk.Advance(day) // t0 + 1d
	if status, _ := call(http.MethodDelete, "/blocks/broadcaster/alice?by=grace"); status != http.StatusNoContent {
		t.Fatalf("DELETE alice: %d, want 204", status)
	}
	if got := list(""); len(got) != 2 {
		t.Fatalf("blocks in force after the lift = %+v", got)
	}
	lifted := list("lifted")
	if len(lifted) != 1 || lifted[0].Target != "alice" || lifted[0].State != hub.BlockLifted || lifted[0].LiftedBy != "grace" || !lifted[0].LiftedAt.Equal(t0.Add(day)) || !lifted[0].PurgeAt.Equal(t0.Add(day+hub.BlockRetention)) {
		t.Fatalf("lifted = %+v", lifted)
	}
	if raw, _ := file(); !strings.Contains(raw, `"lifted_by": "grace"`) || !strings.Contains(raw, `"purge_at"`) {
		t.Errorf("the lifted record is not on file with its purge date:\n%s", raw)
	}
	if got := list("expired"); len(got) != 0 {
		t.Fatalf("expired = %+v", got)
	}
	if got := list("all"); len(got) != 3 || got[0].Target != "pilot" || got[1].Target != "zero" || got[2].Target != "alice" || got[2].State != hub.BlockLifted {
		t.Fatalf("all = %+v", got)
	}
	if status, _ := call(http.MethodGet, "/blocks?state=bogus"); status != http.StatusBadRequest {
		t.Errorf("GET /blocks?state=bogus: %d, want 400", status)
	}
	if snap := metrics(); snap["blocks"] != float64(2) || snap["blocks_retained"] != float64(1) {
		t.Fatalf("metrics: blocks %v, blocks_retained %v; want 2 and 1", snap["blocks"], snap["blocks_retained"])
	}

	// A week later pilot has expired: not in force from that moment, before
	// any sweep; listed as an expired record purged 90 days after the
	// expiry; and there is nothing left to lift.
	clk.Advance(7 * day) // t0 + 8d
	if got := list(""); len(got) != 1 || got[0].Target != "zero" {
		t.Fatalf("blocks in force after pilot expired = %+v", got)
	}
	expired := list("expired")
	if len(expired) != 1 || expired[0].Target != "pilot" || expired[0].State != hub.BlockExpired || expired[0].LiftedBy != "" || !expired[0].LiftedAt.Equal(t0.Add(7*day)) || !expired[0].PurgeAt.Equal(t0.Add(7*day+hub.BlockRetention)) {
		t.Fatalf("expired = %+v", expired)
	}
	if status, _ := call(http.MethodDelete, "/blocks/stream/pilot?by=grace"); status != http.StatusNotFound {
		t.Errorf("DELETE of an expired block: %d, want 404", status)
	}
	// The sweep writes the expiry down; both closed records are on file.
	h.SweepBlocks()
	_, top := file()
	var onFile struct{ Blocks, Lifted []hub.Block }
	if err := json.Unmarshal(top["blocks"], &onFile.Blocks); err != nil || len(onFile.Blocks) != 1 || onFile.Blocks[0].Target != "zero" {
		t.Fatalf("blocks on file: %v %s", err, top["blocks"])
	}
	if err := json.Unmarshal(top["lifted"], &onFile.Lifted); err != nil || len(onFile.Lifted) != 2 || onFile.Lifted[0].State != hub.BlockExpired || onFile.Lifted[1].State != hub.BlockLifted {
		t.Fatalf("lifted on file: %v %s", err, top["lifted"])
	}
	if snap := metrics(); snap["blocks"] != float64(1) || snap["blocks_retained"] != float64(2) {
		t.Fatalf("metrics: blocks %v, blocks_retained %v; want 1 and 2", snap["blocks"], snap["blocks_retained"])
	}

	// 90 days after the lift, the sweep purges alice's record from the
	// socket and from the file; pilot's goes 90 days after it expired.
	clk.Advance(83 * day) // t0 + 91d
	h.SweepBlocks()
	if got := list("lifted"); len(got) != 0 {
		t.Fatalf("lifted after the purge = %+v", got)
	}
	if got := list("expired"); len(got) != 1 || got[0].Target != "pilot" {
		t.Fatalf("expired after the purge = %+v", got)
	}
	if raw, _ := file(); strings.Contains(raw, "alice") {
		t.Errorf("alice's record is still on file after its purge date:\n%s", raw)
	}
	clk.Advance(6 * day) // t0 + 97d
	h.SweepBlocks()
	if raw, _ := file(); strings.Contains(raw, "pilot") || h.BlockHistoryCount() != 0 {
		t.Errorf("pilot's record is still on file after its purge date:\n%s", raw)
	}
	if snap := metrics(); snap["blocks"] != float64(1) || snap["blocks_retained"] != float64(0) {
		t.Fatalf("metrics: blocks %v, blocks_retained %v; want 1 and 0", snap["blocks"], snap["blocks_retained"])
	}

	out := logs.String()
	for _, want := range []string{
		"operator: blocked stream pilot (by zach, until " + t0.Add(7*day).Format(time.RFC3339) + "): harassment",
		"operator: blocked broadcaster alice (by zach)",
		"operator: unblocked broadcaster alice (by grace)",
		"blocks: expired stream pilot (blocked by zach): harassment; record kept until " + t0.Add(7*day+hub.BlockRetention).Format(time.RFC3339),
		"blocks: purged 1 lifted or expired record(s) past " + hub.BlockRetention.String(),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("audit log missing %q; logs:\n%s", want, out)
		}
	}
	// The purge line counts; it does not repeat the purged target.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "purged") && strings.Contains(line, "alice") {
			t.Errorf("a purge line names the purged record: %q", line)
		}
	}

	// None of it, including the history listing, is on the public mux.
	pub := hub.New(hub.Config{}).Handler()
	for _, path := range []string{"/blocks", "/blocks?state=lifted", "/blocks?state=all", "/blocks?state=expired"} {
		rec := httptest.NewRecorder()
		pub.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://local"+path, nil))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s reached a handler on the public mux: %d", path, rec.Code)
		}
	}
}

// The hourly loop is what makes the purge automatic: once the hub clock
// passes a record's purge date, the next tick removes it with no operator
// request, while records not yet due survive every tick.
func TestRetentionSweepsRunAutomatically(t *testing.T) {
	logs := captureLogs(t)
	clk := &testClock{now: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	h := hub.New(hub.Config{Now: clk.Now})
	if _, err := h.Block("broadcaster", "alice", "", "zach"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Unblock("broadcaster", "alice", "grace"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Block("broadcaster", "erin", "", "zach"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runRetentionSweeps(ctx, h, 5*time.Millisecond)
	}()
	// stop joins the loop before anything reads the log buffer it writes to.
	stop := func() {
		cancel()
		<-done
	}
	defer stop()

	// Not due yet: several ticks leave the record and the block in force.
	time.Sleep(40 * time.Millisecond)
	if h.BlockHistoryCount() != 1 || h.BlockCount() != 1 {
		t.Fatalf("before the purge date: retained %d, in force %d; want 1 and 1", h.BlockHistoryCount(), h.BlockCount())
	}
	clk.Advance(hub.BlockRetention)
	deadline := time.Now().Add(3 * time.Second)
	for h.BlockHistoryCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if h.BlockHistoryCount() != 0 || h.BlockCount() != 1 {
		t.Fatalf("after the purge date: retained %d, in force %d; want 0 and 1", h.BlockHistoryCount(), h.BlockCount())
	}
	stop()
	if out := logs.String(); !strings.Contains(out, "blocks: purged 1 lifted or expired record(s) past "+hub.BlockRetention.String()) {
		t.Errorf("the automatic purge was not logged: %q", out)
	}
}

// captureLogs redirects the standard logger for the test and returns its
// buffer, restored when the test ends.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

// The operator runbook states the retention the hub applies, the routes that
// expose it and the metric that counts it.
func TestBlockRetentionDocsMatch(t *testing.T) {
	days := int(hub.BlockRetention / (24 * time.Hour))
	if time.Duration(days)*24*time.Hour != hub.BlockRetention {
		t.Fatalf("BlockRetention %v is not a whole number of days; the docs state days", hub.BlockRetention)
	}
	readme := readDeployFile(t, "README.md")
	for _, want := range []string{
		fmt.Sprintf("**%d days after**", days),
		"ttl=", "state=lifted", "state=expired", "state=all", "purge_at", `"lifted"`, "blocks_retained",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("deploy/README.md does not describe %q", want)
		}
	}
}
