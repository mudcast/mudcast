package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/hub"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// The snapshot reports only what the server can state truthfully: webhook
// accounting verbatim, per-public-stream dropped frames from the hub, files
// retained under clips/, disk headroom, and this process's own gate counts.
func TestOperatorSnapshotCounts(t *testing.T) {
	h := hub.New(hub.Config{})
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: mudcast.StreamMeta{StreamID: "m1", SessionID: "sess-m1"}}); err != nil {
		t.Fatal(err)
	}
	// Exhaust the per-pane burst so the hub refuses frames (droppedFrames).
	big, err := json.Marshal(strings.Repeat("x", 30*1024))
	if err != nil {
		t.Fatal(err)
	}
	refused := false
	for seq := uint64(1); seq <= 40 && !refused; seq++ {
		_, _, err := h.IngestFrame("m1", "sess-m1", mudcast.Frame{Seq: seq, Code: mudcast.CodeOutput, Data: big})
		if err != nil {
			refused = true
		}
	}
	if !refused {
		t.Fatal("pane burst never refused a frame; test setup invalid")
	}

	dataDir := t.TempDir()
	clipsDir := filepath.Join(dataDir, "clips")
	if err := os.MkdirAll(filepath.Join(clipsDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{
		"a.mcast":          "12345",
		"a.card.png":       "1234567",
		"sub/nested.mcast": "123",
	} {
		if err := os.WriteFile(filepath.Join(clipsDir, path), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	counters := &serverCounters{}
	counters.clipSaveRefusals.Add(2)

	m := operatorSnapshot(h, dataDir, counters, false, false)
	if m.ReadOnly || m.ClipSaves {
		t.Fatalf("flags = read_only:%v clip_saves:%v, want both false", m.ReadOnly, m.ClipSaves)
	}
	if m.ClipSaveRefusals != 2 {
		t.Fatalf("clip_save_refusals = %d, want 2", m.ClipSaveRefusals)
	}
	if m.Streams != 1 {
		t.Fatalf("streams gauge = %d, want 1", m.Streams)
	}
	if got := m.DroppedFrames["m1"]; got < 1 {
		t.Fatalf("dropped_frames[m1] = %d, want >= 1", got)
	}
	if m.Webhooks != (webhookCounts{}) {
		t.Fatalf("webhooks = %+v, want zero with none configured", m.Webhooks)
	}
	if m.Clips.Files != 3 || m.Clips.Bytes != 15 {
		t.Fatalf("clips usage = %+v, want {files:3 bytes:15}", m.Clips)
	}
	if runtime.GOOS == "linux" {
		if m.Disk == nil {
			t.Fatal("disk headroom missing on linux (statfs)")
		}
		if m.Disk.FreeBytes <= 0 || m.Disk.TotalBytes < m.Disk.FreeBytes {
			t.Fatalf("disk = %+v, want free>0 and total>=free", m.Disk)
		}
	}
}

// The operator mux serves the snapshot at GET /debug/metrics (200,
// no-store), reflects the configured switches and counters, and rejects
// other methods. Exercised through the mux directly so it also runs where
// Unix-socket listens are unavailable; TestOperatorMetricsSocket covers the
// real socket where permitted.
func TestOperatorMetricsMux(t *testing.T) {
	h := hub.New(hub.Config{})
	counters := &serverCounters{}
	counters.clipSaveRefusals.Add(3)
	mux := operatorMux(t.TempDir(), h, counters, true, false)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://local/debug/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /debug/metrics: status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var m operatorMetrics
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if !m.ReadOnly || m.ClipSaves || m.ClipSaveRefusals != 3 {
		t.Fatalf("metrics = read_only:%v clip_saves:%v refusals:%d, want true/false/3", m.ReadOnly, m.ClipSaves, m.ClipSaveRefusals)
	}
	if m.DroppedFrames == nil {
		t.Fatal("dropped_frames decoded nil, want {} for a hub with no streams")
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://local/debug/metrics", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /debug/metrics: status = %d, want 405", rec.Code)
	}
}

func TestOperatorMetricsSocket(t *testing.T) {
	if _, err := net.ResolveUnixAddr("unix", "control.sock"); err != nil {
		t.Skip(err)
	}
	dataDir := t.TempDir()
	h := hub.New(hub.Config{})
	counters := &serverCounters{}
	counters.clipSaveRefusals.Add(3)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := operatorServer(ctx, dataDir, h, counters, true, false); err != nil {
		if errors.Is(err, syscall.EPERM) {
			t.Skipf("unix socket listen not permitted in this environment: %v", err)
		}
		t.Fatal(err)
	}
	socket := filepath.Join(dataDir, "operator", "control.sock")
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	defer client.CloseIdleConnections()

	resp, err := client.Get("http://local/debug/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /debug/metrics: status = %d, want 200; body %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var m operatorMetrics
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	if !m.ReadOnly || m.ClipSaves || m.ClipSaveRefusals != 3 {
		t.Fatalf("metrics = read_only:%v clip_saves:%v refusals:%d, want true/false/3", m.ReadOnly, m.ClipSaves, m.ClipSaveRefusals)
	}
	if m.DroppedFrames == nil {
		t.Fatal("dropped_frames decoded nil, want {} for a hub with no streams")
	}

	req, _ := http.NewRequest(http.MethodPost, "http://local/debug/metrics", nil)
	postResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /debug/metrics: status = %d, want 405", postResp.StatusCode)
	}
}

// The metrics route exists only on the operator socket: the full public
// chain (edge → read-only → clip gate → hub) has no /debug/metrics.
func TestOperatorMetricsNotOnPublicMux(t *testing.T) {
	counters := &serverCounters{}
	h := hub.New(hub.Config{})
	handler := edgeConfig{}.wrap(wrapReadOnly(wrapClipSaves(h.Handler(), true, counters), false))
	srv := httptest.NewServer(handler)
	defer srv.Close()

	resp, err := srv.Client().Get(srv.URL + "/debug/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("public GET /debug/metrics: status = %d, want 404; body %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "clip_save_refusals") || strings.Contains(string(body), "webhooks") {
		t.Fatalf("public /debug/metrics leaked counters: %s", body)
	}
}
