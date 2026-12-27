package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// recordingHandler stands in for the hub handler: it records whether the
// request reached it and answers a fixed 200.
type recordingHandler struct{ called bool }

func (h *recordingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.called = true
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("next"))
}

func readOnlyRequest(method, path string) *http.Request {
	req := httptest.NewRequest(method, "http://mudcast.test"+path, nil)
	req.Header.Set("Origin", "https://elsewhere.example")
	return req
}

// With -read-only on, every public write route is closed with 503 and never
// reaches the hub, and no CORS grant leaks onto the refusal.
func TestReadOnlyClosesPublicWrites(t *testing.T) {
	blocked := []struct{ method, path string }{
		{http.MethodGet, "/v1/ingest"}, // WebSocket ingest handshake
		{http.MethodPost, "/v1/ingest/batch"},
		{http.MethodPost, "/v1/streams/stream-1/clips"},
		{http.MethodPost, "/v1/muds/verify"},
		{http.MethodPost, "/v1/device/code"},
		{http.MethodPost, "/v1/device/token"},
		{http.MethodGet, "/v1/device/lookup"},
		{http.MethodPost, "/v1/device/approve"},
		{http.MethodOptions, "/v1/device/code"},
	}
	for _, tc := range blocked {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			next := &recordingHandler{}
			rec := httptest.NewRecorder()
			wrapReadOnly(next, true).ServeHTTP(rec, readOnlyRequest(tc.method, tc.path))
			if next.called {
				t.Fatalf("request reached the hub handler in read-only mode")
			}
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body %q", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Fatalf("503 carried Access-Control-Allow-Origin %q, want none", got)
			}
			var body struct {
				Type      string `json:"type"`
				Code      string `json:"code"`
				Message   string `json:"message"`
				Retryable bool   `json:"retryable"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("503 body is not the hub error shape: %v (%q)", err, rec.Body.String())
			}
			if body.Type != "error" || body.Code != "read_only" || body.Message == "" || body.Retryable {
				t.Fatalf("unexpected 503 body: %+v", body)
			}
		})
	}
}

// Read endpoints, health, and the two revocation POSTs keep working: reads
// serve the prelaunch preview, /readyz stays the health probe, and a
// broadcaster can still revoke its token (or sign out) while writes are
// closed.
func TestReadOnlyKeepsReadsHealthAndRevocation(t *testing.T) {
	allowed := []struct{ method, path string }{
		{http.MethodGet, "/readyz"},
		{http.MethodGet, "/v1/streams"},
		{http.MethodGet, "/v1/streams/stream-1/clip.mcast"},
		{http.MethodGet, "/v1/watch/stream-1"},
		{http.MethodGet, "/v1/ingest/stats"},
		{http.MethodGet, "/v1/muds"},
		{http.MethodGet, "/v1/muds/yourmud/badge.svg"},
		{http.MethodGet, "/v1/clips"},
		{http.MethodGet, "/v1/clips/clip-1/card.png"},
		{http.MethodGet, "/packages/player/mudcast-player.js"},
		{http.MethodGet, "/"},
		{http.MethodGet, "/pair"},
		{http.MethodGet, "/auth/me"},
		{http.MethodGet, "/auth/google/login"},
		{http.MethodPost, "/v1/device/revoke"}, // revocation is a safety control, not a public write to close
		{http.MethodPost, "/auth/logout"},      // session revocation likewise
	}
	for _, tc := range allowed {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			next := &recordingHandler{}
			rec := httptest.NewRecorder()
			wrapReadOnly(next, true).ServeHTTP(rec, readOnlyRequest(tc.method, tc.path))
			if !next.called {
				t.Fatalf("request was closed in read-only mode, status %d", rec.Code)
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 from the next handler", rec.Code)
			}
		})
	}
}

// Default off: without the flag the wrapper is transparent, so the existing
// launch mode is unchanged.
func TestReadOnlyDefaultOffPassesWritesThrough(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/ingest"},
		{http.MethodPost, "/v1/ingest/batch"},
		{http.MethodPost, "/v1/streams/stream-1/clips"},
		{http.MethodPost, "/v1/muds/verify"},
		{http.MethodPost, "/v1/device/code"},
		{http.MethodGet, "/v1/device/lookup"},
	} {
		next := &recordingHandler{}
		rec := httptest.NewRecorder()
		wrapReadOnly(next, false).ServeHTTP(rec, readOnlyRequest(tc.method, tc.path))
		if !next.called || rec.Code != http.StatusOK {
			t.Fatalf("%s %s with -read-only off: called=%v status=%d, want pass-through",
				tc.method, tc.path, next.called, rec.Code)
		}
	}
}

// Through the real edge chain as wired in main: edge stays outermost, so
// /readyz is answered (204) before the read-only gate and a closed write
// still carries the edge security headers.
func TestReadOnlyBehindEdgeKeepsHealth(t *testing.T) {
	next := &recordingHandler{}
	handler := edgeConfig{}.wrap(wrapReadOnly(next, true))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, readOnlyRequest(http.MethodGet, "/readyz"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("GET /readyz through edge: status = %d, want 204", rec.Code)
	}

	next.called = false
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, readOnlyRequest(http.MethodPost, "/v1/ingest/batch"))
	if next.called || rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /v1/ingest/batch through edge: called=%v status=%d, want closed 503", next.called, rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("503 lost the edge security headers: %v", rec.Header())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" || !strings.Contains(rec.Body.String(), "read_only") {
		t.Fatalf("503 through edge: ACAO=%q body=%q", got, rec.Body.String())
	}
}
