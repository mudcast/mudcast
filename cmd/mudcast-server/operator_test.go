package main

import (
	"bytes"
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	"github.com/mudcast/mudcast/internal/hub"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestPrivateControl(t *testing.T) {
	if _, err := net.ResolveUnixAddr("unix", "control.sock"); err != nil {
		t.Skip(err)
	}
	dir, err := os.MkdirTemp("", "mco")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := hub.New(hub.Config{})
	_, err = h.RegisterStream(mudcast.HelloMessage{Meta: mudcast.StreamMeta{StreamID: "pilot", SessionID: "session"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := operatorServer(ctx, dir, h, &serverCounters{}, false, true); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "operator", "control.sock")
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	defer client.CloseIdleConnections()
	for _, status := range []int{204, 404} {
		req, _ := http.NewRequest("DELETE", "http://local/streams/pilot", nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("expected %d got %d", status, resp.StatusCode)
		}
	}
}

// Missing clips are 404 (hub.ErrClipNotFound), other removal failures stay
// 409, and successful stop/delete actions leave an audit log line with the
// ID only — never secrets or other request data.
func TestOperatorClipDeleteStatusAndAuditLog(t *testing.T) {
	if _, err := net.ResolveUnixAddr("unix", "control.sock"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	clipsDir := filepath.Join(dir, "clips")
	if err := os.MkdirAll(clipsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirStore, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clipsDir, "clip1.mcast"), []byte("synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(clipsDir, "clipblocked.mcast")
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "inner"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUDCAST_SESSION_SECRET", "canary-secret-value")

	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := hub.New(hub.Config{Directory: dirStore, ClipsDir: clipsDir})
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: mudcast.StreamMeta{StreamID: "pilot2", SessionID: "session2"}}); err != nil {
		t.Fatal(err)
	}
	if err := operatorServer(ctx, dir, h, &serverCounters{}, false, true); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "operator", "control.sock")
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	defer client.CloseIdleConnections()
	delete := func(path string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodDelete, "http://local"+path, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if got := delete("/clips/clip1"); got != http.StatusNoContent {
		t.Fatalf("delete existing clip: got %d, want 204", got)
	}
	if _, err := os.Stat(filepath.Join(clipsDir, "clip1.mcast")); !os.IsNotExist(err) {
		t.Fatalf("clip1.mcast should be removed, stat err = %v", err)
	}
	if got := delete("/clips/clip1"); got != http.StatusNotFound {
		t.Fatalf("delete missing clip: got %d, want 404", got)
	}
	if got := delete("/clips/clipblocked"); got != http.StatusConflict {
		t.Fatalf("delete unremovable clip: got %d, want 409", got)
	}
	if got := delete("/streams/pilot2"); got != http.StatusNoContent {
		t.Fatalf("stop stream: got %d, want 204", got)
	}
	out := logs.String()
	for _, want := range []string{"operator: deleted clip clip1", "operator: stopped stream pilot2"} {
		if !strings.Contains(out, want) {
			t.Errorf("audit log missing %q; logs:\n%s", want, out)
		}
	}
	if strings.Contains(out, "canary-secret-value") {
		t.Errorf("audit log leaked the session secret:\n%s", out)
	}
}
