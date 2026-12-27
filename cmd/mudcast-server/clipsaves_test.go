package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	"github.com/mudcast/mudcast/internal/hub"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func decodeErrorBody(t *testing.T, rec *httptest.ResponseRecorder) readOnlyErrorBody {
	t.Helper()
	var body readOnlyErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body is not JSON: %v (%q)", err, rec.Body.String())
	}
	return body
}

// With -clip-saves=false only the save route is refused: POST
// /v1/streams/{id}/clips answers 403 clips_disabled (the code clients key
// on, never 413 clip_too_large) without reaching the hub or gaining a CORS
// grant, and the refusal is counted. Reads and every other write pass.
func TestClipSavesDisabledRefusesSaveOnly(t *testing.T) {
	counters := &serverCounters{}
	next := &recordingHandler{}
	handler := wrapClipSaves(next, false, counters)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, readOnlyRequest(http.MethodPost, "/v1/streams/stream-1/clips"))
	if next.called {
		t.Fatal("clip save reached the hub handler with saves disabled")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("403 carried Access-Control-Allow-Origin %q, want none", got)
	}
	body := decodeErrorBody(t, rec)
	if body.Type != "error" || body.Code != "clips_disabled" || body.Message == "" || body.Retryable {
		t.Fatalf("unexpected 403 body: %+v", body)
	}
	if got := counters.clipSaveRefusals.Load(); got != 1 {
		t.Fatalf("clip_save_refusals = %d, want 1", got)
	}

	pass := []struct{ method, path string }{
		{http.MethodGet, "/v1/streams/stream-1/clips"},      // not a save
		{http.MethodGet, "/v1/streams/stream-1/clip.mcast"}, // ephemeral export is a read
		{http.MethodPost, "/v1/clips"},                      // not the save route
		{http.MethodGet, "/v1/clips"},
		{http.MethodGet, "/v1/clips/clip-1.mcast"},
		{http.MethodGet, "/v1/clips/clip-1/card.png"},
		{http.MethodPost, "/v1/streams/stream-1/clips/"}, // trailing slash is not the save route
		{http.MethodPost, "/v1/ingest/batch"},
		{http.MethodPost, "/v1/device/code"},
		{http.MethodGet, "/v1/streams"},
	}
	for _, tc := range pass {
		next.called = false
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, readOnlyRequest(tc.method, tc.path))
		if !next.called || rec.Code != http.StatusOK {
			t.Fatalf("%s %s with saves disabled: called=%v status=%d, want pass-through", tc.method, tc.path, next.called, rec.Code)
		}
	}
	if got := counters.clipSaveRefusals.Load(); got != 1 {
		t.Fatalf("pass-through requests moved the counter: %d, want 1", got)
	}
}

// Default on: the gate is transparent and counts nothing.
func TestClipSavesEnabledPassesThrough(t *testing.T) {
	counters := &serverCounters{}
	next := &recordingHandler{}
	rec := httptest.NewRecorder()
	wrapClipSaves(next, true, counters).ServeHTTP(rec, readOnlyRequest(http.MethodPost, "/v1/streams/stream-1/clips"))
	if !next.called || rec.Code != http.StatusOK {
		t.Fatalf("save with saves enabled: called=%v status=%d, want pass-through", next.called, rec.Code)
	}
	if got := counters.clipSaveRefusals.Load(); got != 0 {
		t.Fatalf("clip_save_refusals = %d, want 0", got)
	}
}

// Order: the clip gate sits inside the read-only hold, so with both switches
// set the broader hold answers 503 read_only and the save gate (and its
// counter) is never reached.
func TestClipSavesInsideReadOnlyHold(t *testing.T) {
	counters := &serverCounters{}
	next := &recordingHandler{}
	handler := wrapReadOnly(wrapClipSaves(next, false, counters), true)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, readOnlyRequest(http.MethodPost, "/v1/streams/stream-1/clips"))
	if next.called || rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("both switches: called=%v status=%d, want closed 503", next.called, rec.Code)
	}
	if body := decodeErrorBody(t, rec); body.Code != "read_only" {
		t.Fatalf("both switches: code = %q, want read_only (hold checked first)", body.Code)
	}
	if got := counters.clipSaveRefusals.Load(); got != 0 {
		t.Fatalf("clip gate reached under the hold: refusals = %d, want 0", got)
	}
}

// Through the full edge chain as wired in main: edge stays outermost, so a
// refused save carries the edge security headers and /readyz stays 204.
func TestClipSavesBehindEdge(t *testing.T) {
	counters := &serverCounters{}
	next := &recordingHandler{}
	handler := edgeConfig{}.wrap(wrapReadOnly(wrapClipSaves(next, false, counters), false))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, readOnlyRequest(http.MethodGet, "/readyz"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("GET /readyz through edge: status = %d, want 204", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, readOnlyRequest(http.MethodPost, "/v1/streams/stream-1/clips"))
	if next.called || rec.Code != http.StatusForbidden {
		t.Fatalf("POST clips through edge: called=%v status=%d, want closed 403", next.called, rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("403 lost the edge security headers: %v", rec.Header())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("403 through edge carried ACAO %q, want none", got)
	}
}

// clipGateHub builds a real hub with one public, clips-consenting stream
// that has a published frame, ready for a clip save over HTTP.
func clipGateHub(t *testing.T) (*hub.Hub, string) {
	t.Helper()
	now := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	clipsDir := filepath.Join(dir, "clips")
	h := hub.New(hub.Config{
		Directory: store,
		ClipsDir:  clipsDir,
		Now:       func() time.Time { return now },
	})
	_, err = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta: mudcast.StreamMeta{
			StreamID:    "gate1",
			SessionID:   "sess-1",
			Title:       "Gate Test",
			MUD:         "darkpawns",
			MUDName:     "Dark Pawns",
			Broadcaster: "pawn",
			DelaySec:    30,
			Retention:   mudcast.RetentionPolicy{AllowClips: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal("published line\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.IngestFrame("gate1", "sess-1", mudcast.Frame{Seq: 1, DtMS: 1000, Code: mudcast.CodeOutput, Data: data}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(31 * time.Second)
	h.Flush(now)
	return h, clipsDir
}

func clipFiles(t *testing.T, clipsDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(clipsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".mcast") {
			files = append(files, e.Name())
		}
	}
	return files
}

// End to end against a real hub: saves off refuses the save and persists
// nothing while clip reads and the published export keep serving; saves on
// (the default) creates the clip.
func TestClipSavesGateRealHub(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "enabled"
		if !enabled {
			name = "disabled"
		}
		t.Run(name, func(t *testing.T) {
			h, clipsDir := clipGateHub(t)
			counters := &serverCounters{}
			srv := httptest.NewServer(wrapClipSaves(h.Handler(), enabled, counters))
			defer srv.Close()

			resp, err := srv.Client().Post(srv.URL+"/v1/streams/gate1/clips", "application/json", strings.NewReader(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if enabled {
				if resp.StatusCode != http.StatusCreated {
					t.Fatalf("save: status = %d, want 201; body %s", resp.StatusCode, body)
				}
				if got := clipFiles(t, clipsDir); len(got) != 1 {
					t.Fatalf("saved clip files = %v, want 1", got)
				}
			} else {
				if resp.StatusCode != http.StatusForbidden {
					t.Fatalf("save: status = %d, want 403; body %s", resp.StatusCode, body)
				}
				var errBody readOnlyErrorBody
				if err := json.Unmarshal(body, &errBody); err != nil || errBody.Code != "clips_disabled" || errBody.Retryable {
					t.Fatalf("save refusal = %+v (err %v), want clips_disabled non-retryable", errBody, err)
				}
				if got := clipFiles(t, clipsDir); len(got) != 0 {
					t.Fatalf("refused save persisted files %v, want none", got)
				}
				if got := counters.clipSaveRefusals.Load(); got != 1 {
					t.Fatalf("clip_save_refusals = %d, want 1", got)
				}
				// Reads keep serving while saves are off.
				listResp, err := srv.Client().Get(srv.URL + "/v1/clips")
				if err != nil {
					t.Fatal(err)
				}
				listBody, _ := io.ReadAll(listResp.Body)
				listResp.Body.Close()
				if listResp.StatusCode != http.StatusOK || strings.TrimSpace(string(listBody)) != "[]" {
					t.Fatalf("GET /v1/clips with saves off: status=%d body=%s, want 200 []", listResp.StatusCode, listBody)
				}
				exportResp, err := srv.Client().Get(srv.URL + "/v1/streams/gate1/clip.mcast")
				if err != nil {
					t.Fatal(err)
				}
				exportBody, _ := io.ReadAll(exportResp.Body)
				exportResp.Body.Close()
				if exportResp.StatusCode != http.StatusOK || !strings.Contains(string(exportBody), "published line") {
					t.Fatalf("GET clip.mcast with saves off: status=%d body=%q, want published export", exportResp.StatusCode, exportBody)
				}
			}
		})
	}
}
