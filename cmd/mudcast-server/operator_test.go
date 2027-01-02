package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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

// Directory review through the operator mux: the review queue shows every
// record with its lifecycle (pending first, filterable), list/hide are the
// only way on and off the public directory, unknown slugs are 404s, and
// each decision is persisted with its reviewer and logged by slug.
func TestOperatorDirectoryReview(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "directory.json")
	dirStore, err := directory.OpenFileStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []directory.MUDRecord{
		{Slug: "zeta", Name: "Zeta MUD", Domain: "zeta.example", UpdatedAt: time.Now().UTC()},
		{Slug: "alpha", Name: "Alpha MUD", Domain: "alpha.example", UpdatedAt: time.Now().UTC()},
		{Slug: "old", Name: "Old MUD", Domain: "old.example", UpdatedAt: time.Now().UTC()},
	} {
		if err := dirStore.UpsertMUD(rec); err != nil {
			t.Fatal(err)
		}
	}

	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := hub.New(hub.Config{Directory: dirStore})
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

	call := func(method, path string) (int, http.Header, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, "http://local"+path, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q, want no-store", method, path, cc)
		}
		return resp.StatusCode, resp.Header, body
	}
	// queue performs GET /muds and decodes the record array.
	queue := func(path string) (int, []directory.MUDRecord) {
		t.Helper()
		status, _, body := call(http.MethodGet, path)
		var recs []directory.MUDRecord
		if status == http.StatusOK {
			if err := json.Unmarshal(body, &recs); err != nil {
				t.Fatalf("GET %s: decode %s: %v", path, body, err)
			}
		}
		return status, recs
	}
	review := func(path string) (int, directory.MUDRecord) {
		t.Helper()
		status, _, body := call(http.MethodPost, path)
		var rec directory.MUDRecord
		if status == http.StatusOK {
			if err := json.Unmarshal(body, &rec); err != nil {
				t.Fatalf("POST %s: decode %s: %v", path, body, err)
			}
		}
		return status, rec
	}
	slugs := func(recs []directory.MUDRecord) []string {
		out := make([]string, 0, len(recs))
		for _, r := range recs {
			out = append(out, r.Slug)
		}
		return out
	}

	// The queue: every record, pending first, then by name; ?status= narrows.
	status, recs := queue("/muds")
	if status != http.StatusOK || len(recs) != 3 {
		t.Fatalf("GET /muds: %d %+v", status, recs)
	}
	if got := slugs(recs); !strings.EqualFold(strings.Join(got, ","), "alpha,old,zeta") {
		t.Fatalf("queue order = %v, want pending by name alpha,old,zeta", got)
	}
	for _, r := range recs {
		if r.Status != directory.StatusPending || r.CreatedAt.IsZero() {
			t.Fatalf("queue record not pending with a creation time: %+v", r)
		}
	}
	if _, recs = queue("/muds?status=pending"); len(recs) != 3 {
		t.Fatalf("?status=pending: %+v", recs)
	}
	if _, recs = queue("/muds?status=listed"); len(recs) != 0 {
		t.Fatalf("?status=listed before any review: %+v", recs)
	}
	if status, _ = queue("/muds?status=approved"); status != http.StatusBadRequest {
		t.Fatalf("?status=approved: %d, want 400", status)
	}

	// Approve: the record comes back listed with the reviewer, is persisted,
	// and is logged with slug and reviewer only.
	if status, rec := review("/muds/ALPHA/list?by=zach"); status != http.StatusOK || rec.Slug != "alpha" || rec.Status != directory.StatusListed || rec.ReviewedBy != "zach" {
		t.Fatalf("list alpha: %d %+v", status, rec)
	}
	stored, ok, err := dirStore.GetMUD("alpha")
	if err != nil || !ok || stored.Status != directory.StatusListed || stored.ReviewedBy != "zach" || stored.ReviewedAt.IsZero() {
		t.Fatalf("alpha after list: ok=%v err=%v rec=%+v", ok, err, stored)
	}
	if pub, _ := dirStore.ListMUDs(directory.MUDFilter{}); len(pub) != 1 || pub[0].Slug != "alpha" {
		t.Fatalf("public directory after list: %+v", pub)
	}
	if _, recs = queue("/muds?status=listed"); len(recs) != 1 || recs[0].Slug != "alpha" || recs[0].ReviewedBy != "zach" {
		t.Fatalf("?status=listed after list: %+v", recs)
	}

	// Hide: off the public directory, still in the queue under hidden, with
	// ownership and policy intact (the domain stays bound to its slug).
	if status, rec := review("/muds/alpha/hide?by=grace"); status != http.StatusOK || rec.Status != directory.StatusHidden || rec.ReviewedBy != "grace" {
		t.Fatalf("hide alpha: %d %+v", status, rec)
	}
	if pub, _ := dirStore.ListMUDs(directory.MUDFilter{}); len(pub) != 0 {
		t.Fatalf("public directory after hide: %+v", pub)
	}
	if _, recs = queue("/muds?status=hidden"); len(recs) != 1 || recs[0].Slug != "alpha" || recs[0].ReviewedBy != "grace" || recs[0].Domain != "alpha.example" {
		t.Fatalf("?status=hidden after hide: %+v", recs)
	}
	if err := dirStore.UpsertMUD(directory.MUDRecord{Slug: "other", Domain: "alpha.example", Name: "Other"}); !errors.Is(err, directory.ErrDomainBound) {
		t.Fatalf("hidden domain re-listed under another slug: %v", err)
	}

	// Unknown slugs are 404s; a missing reviewer defaults to "operator".
	if status, _ = review("/muds/ghost/list"); status != http.StatusNotFound {
		t.Fatalf("list ghost: %d, want 404", status)
	}
	if status, _ = review("/muds/ghost/hide"); status != http.StatusNotFound {
		t.Fatalf("hide ghost: %d, want 404", status)
	}
	if status, _ = review("/muds/zeta/list"); status != http.StatusOK {
		t.Fatalf("list zeta without by: %d", status)
	}
	if zeta, _, _ := dirStore.GetMUD("zeta"); zeta.Status != directory.StatusListed || zeta.ReviewedBy != "operator" {
		t.Fatalf("default reviewer: %+v", zeta)
	}

	// The decisions survive a restart of the store.
	reloaded, err := directory.OpenFileStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	alpha, _, _ := reloaded.GetMUD("alpha")
	if alpha.Status != directory.StatusHidden || alpha.ReviewedBy != "grace" {
		t.Fatalf("hidden state not persisted: %+v", alpha)
	}

	out := logs.String()
	for _, want := range []string{"operator: listed mud alpha (by zach)", "operator: hid mud alpha (by grace)", "operator: listed mud zeta (by operator)"} {
		if !strings.Contains(out, want) {
			t.Errorf("audit log missing %q; logs:\n%s", want, out)
		}
	}
}

// A hub without a directory store answers the directory routes with 503
// rather than pretending the queue is empty.
func TestOperatorDirectoryWithoutStore(t *testing.T) {
	mux := operatorMux(t.TempDir(), hub.New(hub.Config{}), &serverCounters{}, false, true)
	for _, tc := range []struct{ method, path string }{{http.MethodGet, "/muds"}, {http.MethodPost, "/muds/x/list"}, {http.MethodPost, "/muds/x/hide"}, {http.MethodDelete, "/muds/x?confirm=x"}} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tc.method, "http://local"+tc.path, nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s without a store: %d, want 503", tc.method, tc.path, rec.Code)
		}
	}
	// The directory routes are not on the public mux.
	pub := hub.New(hub.Config{}).Handler()
	for _, tc := range []struct{ method, path string }{{http.MethodGet, "/muds"}, {http.MethodPost, "/muds/x/list"}, {http.MethodPost, "/muds/x/hide"}, {http.MethodDelete, "/muds/x?confirm=x"}, {http.MethodDelete, "/v1/muds/x?confirm=x"}, {http.MethodGet, "/debug/metrics"}} {
		rec := httptest.NewRecorder()
		pub.ServeHTTP(rec, httptest.NewRequest(tc.method, "http://local"+tc.path, nil))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s reached a handler on the public mux: %d", tc.method, tc.path, rec.Code)
		}
	}
}

// Blocks through the operator mux: PUT refuses a stream or broadcaster and
// the hub enforces it at once (the live stream is stopped, re-registration
// is refused), GET lists every block with its operator note, DELETE lifts
// it and nothing restarts by itself. Bad targets are 400s, an unknown block
// is a 404, every response is no-store, the decisions are persisted and
// logged by target with the operator's name and note — and moderation works
// with public writes held (-read-only, -clip-saves=false). None of it is on
// the public mux.
func TestOperatorBlocks(t *testing.T) {
	if _, err := net.ResolveUnixAddr("unix", "control.sock"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	blocks, err := hub.OpenBlockStore(filepath.Join(dir, "blocks.json"))
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	t.Setenv("MUDCAST_SESSION_SECRET", "canary-secret-value")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := hub.New(hub.Config{Blocks: blocks})
	for _, id := range []string{"pilot", "kept"} {
		if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: mudcast.StreamMeta{StreamID: id, SessionID: "s"}}); err != nil {
			t.Fatal(err)
		}
	}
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

	call := func(method, path string) (int, http.Header, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, "http://local"+path, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q, want no-store", method, path, cc)
		}
		return resp.StatusCode, resp.Header, body
	}
	block := func(path string) (int, hub.Block) {
		t.Helper()
		status, _, body := call(http.MethodPut, path)
		var b hub.Block
		if status == http.StatusOK {
			if err := json.Unmarshal(body, &b); err != nil {
				t.Fatalf("PUT %s: decode %s: %v", path, body, err)
			}
		}
		return status, b
	}
	list := func() []hub.Block {
		t.Helper()
		status, _, body := call(http.MethodGet, "/blocks")
		var out []hub.Block
		if status != http.StatusOK {
			t.Fatalf("GET /blocks: %d %s", status, body)
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("GET /blocks: decode %s: %v", body, err)
		}
		return out
	}

	if got := list(); len(got) != 0 {
		t.Fatalf("blocks on a fresh hub: %+v", got)
	}

	// Refuse a stream: stopped at once, refused from now on, decision as stored.
	status, b := block("/blocks/stream/pilot?reason=harassment%20in%20title&by=zach")
	if status != http.StatusOK || b.Kind != hub.BlockStream || b.Target != "pilot" || b.Reason != "harassment in title" || b.By != "zach" || b.At.IsZero() {
		t.Fatalf("block pilot: %d %+v", status, b)
	}
	if _, err := h.Snapshot("pilot"); !errors.Is(err, hub.ErrStreamNotFound) {
		t.Fatalf("pilot still resident after the block: %v", err)
	}
	if _, err := h.Snapshot("kept"); err != nil {
		t.Fatalf("kept touched by a block on pilot: %v", err)
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: mudcast.StreamMeta{StreamID: "pilot", SessionID: "s2"}}); !errors.Is(err, hub.ErrBlocked) {
		t.Fatalf("re-register pilot err = %v, want ErrBlocked", err)
	}
	// A broadcaster handle is normalised; the reviewer defaults to "operator".
	if status, b := block("/blocks/broadcaster/ALICE"); status != http.StatusOK || b.Kind != hub.BlockBroadcaster || b.Target != "alice" || b.By != "operator" || b.Reason != "" {
		t.Fatalf("block alice: %d %+v", status, b)
	}
	if _, err := h.Pairing().Approve("anything", "alice"); !errors.Is(err, hub.ErrBlocked) {
		t.Fatalf("approve for a blocked handle err = %v, want ErrBlocked", err)
	}
	if got := list(); len(got) != 2 || got[0].Target != "alice" || got[1].Reason != "harassment in title" {
		t.Fatalf("blocks = %+v", got)
	}
	// Re-recording replaces, with the new note.
	if status, b := block("/blocks/stream/pilot?reason=re-reviewed&by=grace"); status != http.StatusOK || b.Reason != "re-reviewed" || b.By != "grace" || len(list()) != 2 {
		t.Fatalf("re-block pilot: %d %+v", status, b)
	}
	// Persisted: a fresh store over the same file has both decisions.
	reloaded, err := hub.OpenBlockStore(filepath.Join(dir, "blocks.json"))
	if err != nil || reloaded.Count() != 2 {
		t.Fatalf("reloaded store: %v count=%d", err, reloaded.Count())
	}
	if info, err := os.Stat(filepath.Join(dir, "blocks.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("blocks.json: %v mode=%v", err, info)
	}

	// An empty target does not route at all; invalid targets and kinds are
	// 400s; neither records anything.
	req, _ := http.NewRequest(http.MethodPut, "http://local/blocks/stream/", nil)
	if resp, err := client.Do(req); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("PUT /blocks/stream/: %d, want 404 (unroutable)", resp.StatusCode)
		}
	}
	for _, path := range []string{
		"/blocks/stream/a%2Fb", "/blocks/stream/a%20b", "/blocks/mud/darkpawns",
		"/blocks/broadcaster/%00", "/blocks/stream/%2E%2E%2Fx",
	} {
		if status, _, _ := call(http.MethodPut, path); status != http.StatusBadRequest {
			t.Errorf("PUT %s: %d, want 400", path, status)
		}
	}
	if _, err := h.Pairing().Approve("anything", "x"); err == nil || errors.Is(err, hub.ErrBlocked) {
		t.Fatalf("an invalid block changed pairing: %v", err)
	}
	if got := list(); len(got) != 2 {
		t.Fatalf("a refused block was recorded: %+v", got)
	}
	if status, _, _ := call(http.MethodDelete, "/blocks/stream/never"); status != http.StatusNotFound {
		t.Errorf("DELETE unknown block: %d, want 404", status)
	}

	// Lift: 204, then 404; the stream may be registered again, by hand.
	if status, _, _ := call(http.MethodDelete, "/blocks/stream/pilot?by=grace"); status != http.StatusNoContent {
		t.Fatalf("DELETE pilot: %d, want 204", status)
	}
	if status, _, _ := call(http.MethodDelete, "/blocks/stream/pilot"); status != http.StatusNotFound {
		t.Fatalf("DELETE pilot again: %d, want 404", status)
	}
	if _, err := h.Snapshot("pilot"); !errors.Is(err, hub.ErrStreamNotFound) {
		t.Fatalf("unblock restarted the stream: %v", err)
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: mudcast.StreamMeta{StreamID: "pilot", SessionID: "s3"}}); err != nil {
		t.Fatalf("register after unblock: %v", err)
	}

	// The private snapshot counts what is in force.
	_, _, body := call(http.MethodGet, "/debug/metrics")
	var snap map[string]any
	if err := json.Unmarshal(body, &snap); err != nil || snap["blocks"] != float64(1) {
		t.Fatalf("metrics blocks: %v %s", err, body)
	}

	out := logs.String()
	for _, want := range []string{
		"operator: blocked stream pilot (by zach): harassment in title",
		"operator: blocked broadcaster alice (by operator)",
		"operator: blocked stream pilot (by grace): re-reviewed",
		"operator: unblocked stream pilot (by grace)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("audit log missing %q; logs:\n%s", want, out)
		}
	}
	if strings.Contains(out, "canary-secret-value") {
		t.Errorf("audit log leaked the session secret:\n%s", out)
	}

	// The block routes are not on the public mux.
	pub := hub.New(hub.Config{}).Handler()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/blocks"}, {http.MethodPut, "/blocks/stream/x"}, {http.MethodPut, "/blocks/broadcaster/x"},
		{http.MethodDelete, "/blocks/stream/x"}, {http.MethodPost, "/blocks/stream/x"},
	} {
		rec := httptest.NewRecorder()
		pub.ServeHTTP(rec, httptest.NewRequest(tc.method, "http://local"+tc.path, nil))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s reached a handler on the public mux: %d", tc.method, tc.path, rec.Code)
		}
	}
}
