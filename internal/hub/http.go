package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	maxBatchBodyBytes  = 4 << 20 // 4 MiB
	viewerWriteTimeout = 5 * time.Second
	wsReadTimeout      = 60 * time.Second
)

// Handler returns the HTTP handler serving all MCSP v0.2 API routes and static assets.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ingest", h.handleIngestWS)
	mux.HandleFunc("POST /v1/ingest/batch", h.handleIngestBatch)
	mux.HandleFunc("GET /v1/watch/{id}", h.handleWatchWS)
	mux.HandleFunc("GET /v1/streams", h.handleStreams)
	mux.HandleFunc("GET /v1/streams/{id}/clip.mcast", h.handleClipMcast)

	if h.packagesDir != "" {
		mux.Handle("/packages/", http.StripPrefix("/packages/", http.FileServer(http.Dir(h.packagesDir))))
	}
	if h.webDir != "" {
		mux.Handle("/", http.FileServer(http.Dir(h.webDir)))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/streams") || strings.HasPrefix(r.URL.Path, "/v1/watch/") {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func isSameOriginOrEmpty(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (h *Hub) handleIngestWS(w http.ResponseWriter, r *http.Request) {
	if !isSameOriginOrEmpty(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "cross-origin ingest rejected", false)
		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")
	conn.SetReadLimit(mudcast.MaxFrameBytes * 4)

	ctx := r.Context()

	var helloEnv mudcast.IngestEnvelope
	if err := readWSJSONWithTimeout(ctx, conn, wsReadTimeout, &helloEnv); err != nil {
		_ = writeWSError(ctx, conn, "bad_hello", "failed to read hello message", false)
		return
	}
	if helloEnv.Type != "hello" || helloEnv.Hello == nil {
		_ = writeWSError(ctx, conn, "expected_hello", "first message must be a hello envelope", false)
		return
	}

	welcome, err := h.RegisterStream(*helloEnv.Hello)
	if err != nil {
		_ = writeWSError(ctx, conn, "invalid_hello", err.Error(), false)
		return
	}
	if err := wsjson.Write(ctx, conn, welcome); err != nil {
		return
	}

	streamID := welcome.StreamID
	sessionID := welcome.SessionID
	defer h.MarkProducerDisconnected(streamID, sessionID)

	for {
		var env mudcast.IngestEnvelope
		if err := readWSJSONWithTimeout(ctx, conn, wsReadTimeout, &env); err != nil {
			return
		}
		switch env.Type {
		case "frame":
			if env.Frame == nil {
				_ = writeWSError(ctx, conn, "missing_frame", "frame envelope missing frame payload", true)
				continue
			}
			if _, _, err := h.IngestFrame(streamID, sessionID, *env.Frame); err != nil {
				if errors.Is(err, ErrStaleSession) {
					_ = writeWSError(ctx, conn, "stale_session", err.Error(), false)
					return
				}
				_ = writeWSError(ctx, conn, "ingest_error", err.Error(), errors.Is(err, ErrFrameTooLarge))
			}
		case "ping":
			if err := wsjson.Write(ctx, conn, map[string]string{"type": "pong"}); err != nil {
				return
			}
		default:
			_ = writeWSError(ctx, conn, "unknown_type", fmt.Sprintf("unknown ingest message type %q", env.Type), true)
		}
	}
}

func (h *Hub) handleIngestBatch(w http.ResponseWriter, r *http.Request) {
	if !isSameOriginOrEmpty(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "cross-origin ingest rejected", false)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBatchBodyBytes)
	defer r.Body.Close()

	var req mudcast.BatchRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "bad_json", "invalid batch JSON body", false)
		return
	}

	ack, err := h.IngestBatch(req)
	if err != nil {
		switch {
		case errors.Is(err, ErrStreamNotFound):
			writeJSONError(w, http.StatusNotFound, "stream_not_found", err.Error(), false)
		case errors.Is(err, ErrFrameTooLarge):
			writeJSONError(w, http.StatusRequestEntityTooLarge, "frame_too_large", err.Error(), false)
		case errors.Is(err, ErrInvalidHello):
			writeJSONError(w, http.StatusBadRequest, "invalid_request", err.Error(), false)
		case errors.Is(err, ErrStaleSession):
			writeJSONError(w, http.StatusConflict, "stale_session", err.Error(), false)
		default:
			writeJSONError(w, http.StatusInternalServerError, "ingest_failed", err.Error(), true)
		}
		return
	}

	writeJSON(w, http.StatusOK, ack)
}

func (h *Hub) handleWatchWS(w http.ResponseWriter, r *http.Request) {
	streamID := r.PathValue("id")
	if streamID == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_stream_id", "stream id is required", false)
		return
	}

	// Verify stream exists before upgrading so callers get a clean 404.
	if _, err := h.Snapshot(streamID); err != nil {
		if errors.Is(err, ErrStreamNotFound) {
			writeJSONError(w, http.StatusNotFound, "stream_not_found", err.Error(), false)
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "watch_error", err.Error(), true)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	viewer, snap, err := h.Subscribe(streamID)
	if err != nil {
		_ = writeWSError(r.Context(), conn, "stream_not_found", err.Error(), false)
		return
	}
	defer h.Unsubscribe(viewer)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Send delayed t_pub init snapshot immediately.
	if err := writeViewerEnv(ctx, conn, mudcast.WatchEnvelope{Type: "init", Init: &snap}); err != nil {
		return
	}

	// Drain client messages in the background so disconnects and pings are observed promptly.
	pongCh := make(chan struct{}, 4)
	go func() {
		defer cancel()
		conn.SetReadLimit(16 * 1024)
		for {
			var msg struct {
				Type string `json:"type"`
			}
			if err := readWSJSONWithTimeout(ctx, conn, wsReadTimeout, &msg); err != nil {
				return
			}
			if msg.Type == "ping" {
				select {
				case pongCh <- struct{}{}:
				default:
				}
			}
		}
	}()

	for {
		if viewer.NeedsResync() {
			fresh, ok := h.Resync(viewer)
			if !ok {
				return
			}
			if err := writeViewerEnv(ctx, conn, mudcast.WatchEnvelope{Type: "init", Init: &fresh}); err != nil {
				return
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-pongCh:
			if err := writeViewerEnv(ctx, conn, mudcast.WatchEnvelope{Type: "pong"}); err != nil {
				return
			}
		case env, ok := <-viewer.C():
			if !ok {
				return
			}
			if err := writeViewerEnv(ctx, conn, env); err != nil {
				return
			}
		}
	}
}

func (h *Hub) handleStreams(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.Streams())
}

func (h *Hub) handleClipMcast(w http.ResponseWriter, r *http.Request) {
	streamID := r.PathValue("id")
	header, frames, err := h.ExportClip(streamID)
	if err != nil {
		switch {
		case errors.Is(err, ErrStreamNotFound):
			writeJSONError(w, http.StatusNotFound, "stream_not_found", err.Error(), false)
		case errors.Is(err, ErrClipsDisabled):
			writeJSONError(w, http.StatusForbidden, "clips_disabled", err.Error(), false)
		default:
			writeJSONError(w, http.StatusInternalServerError, "clip_error", err.Error(), true)
		}
		return
	}

	body, err := MarshalMcastNDJSON(header, frames)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "marshal_error", err.Error(), true)
		return
	}

	filename := sanitizeFilename(streamID) + ".mcast"
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func readWSJSONWithTimeout(parent context.Context, conn *websocket.Conn, timeout time.Duration, v any) error {
	rctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	return wsjson.Read(rctx, conn, v)
}

func writeViewerEnv(ctx context.Context, conn *websocket.Conn, env mudcast.WatchEnvelope) error {
	wctx, cancel := context.WithTimeout(ctx, viewerWriteTimeout)
	defer cancel()
	return wsjson.Write(wctx, conn, env)
}

func writeWSError(ctx context.Context, conn *websocket.Conn, code, msg string, retryable bool) error {
	wctx, cancel := context.WithTimeout(ctx, viewerWriteTimeout)
	defer cancel()
	return wsjson.Write(wctx, conn, mudcast.WatchEnvelope{
		Type: "error",
		Error: &mudcast.ErrorMessage{
			Type:      "error",
			Code:      code,
			Message:   msg,
			Retryable: retryable,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string, retryable bool) {
	writeJSON(w, status, mudcast.ErrorMessage{
		Type:      "error",
		Code:      code,
		Message:   msg,
		Retryable: retryable,
	})
}

func sanitizeFilename(id string) string {
	var b strings.Builder
	b.Grow(len(id))
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "clip"
	}
	return b.String()
}
