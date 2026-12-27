package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/mudcast/mudcast/internal/auth"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	maxBatchBodyBytes   = 4 << 20  // 4 MiB
	maxPairingBodyBytes = 64 << 10 // 64 KiB
	viewerWriteTimeout  = 5 * time.Second
	wsReadTimeout       = 60 * time.Second
)

// Handler returns the HTTP handler serving all MCSP v0.2 API routes and static assets.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ingest", h.handleIngestWS)
	mux.HandleFunc("POST /v1/ingest/batch", h.handleIngestBatch)
	mux.HandleFunc("GET /v1/watch/{id}", h.handleWatchWS)
	mux.HandleFunc("GET /v1/streams", h.handleStreams)
	mux.HandleFunc("GET /v1/streams/{id}/clip.mcast", h.handleClipMcast)
	mux.HandleFunc("POST /v1/streams/{id}/clips", h.handleCreateClip)
	mux.HandleFunc("GET /v1/muds", h.handleListMUDs)
	mux.HandleFunc("GET /v1/muds/{slug}/badge.svg", h.handleMUDBadgeSVG)
	mux.HandleFunc("POST /v1/muds/verify", h.handleVerifyMUD)
	mux.HandleFunc("GET /v1/clips", h.handleListClips)
	mux.HandleFunc("GET /v1/clips/{id}/card.svg", h.handleGetClipCardSVG)
	mux.HandleFunc("GET /v1/clips/{id}/card.png", h.handleGetClipCardPNG)
	mux.HandleFunc("GET /v1/clips/{file}", h.handleGetClipMcast)
	mux.HandleFunc("GET /clip/{id}", h.handleClipPage)
	mux.HandleFunc("GET /live/{handle}", h.handleLiveHandle)
	mux.HandleFunc("GET /m/{slug}", h.handleMudSlug)
	mux.HandleFunc("POST /v1/device/code", h.handleDeviceCode)
	mux.HandleFunc("POST /v1/device/token", h.handleDeviceToken)
	mux.HandleFunc("GET /v1/device/lookup", h.handleDeviceLookup)
	mux.HandleFunc("POST /v1/device/approve", h.handleDeviceApprove)
	mux.HandleFunc("GET /pair", h.handlePairPage)
	mux.HandleFunc("GET /auth/me", h.handleAuthMe)
	mux.HandleFunc("GET /auth/{provider}/login", h.handleAuthLogin)
	mux.HandleFunc("GET /auth/{provider}/callback", h.handleAuthCallback)
	mux.HandleFunc("POST /auth/logout", h.handleAuthLogout)

	if h.packagesDir != "" {
		mux.Handle("/packages/", http.StripPrefix("/packages/", http.FileServer(http.Dir(h.packagesDir))))
	}
	if h.webDir != "" {
		mux.Handle("/", http.FileServer(http.Dir(h.webDir)))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/@") {
			handle := r.URL.Path[2:]
			if handle != "" && !strings.Contains(handle, "/") {
				h.redirectLiveHandle(w, r, handle)
				return
			}
		}
		if isPublicCORSRequest(r) {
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

func isPublicCORSRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		return false
	}
	p := r.URL.Path
	switch {
	case p == "/v1/streams":
		return true
	case strings.HasPrefix(p, "/v1/streams/") && strings.HasSuffix(p, "/clip.mcast"):
		return true
	case strings.HasPrefix(p, "/v1/watch/"):
		return true
	case strings.HasPrefix(p, "/packages/"):
		return true
	case p == "/v1/muds" || (strings.HasPrefix(p, "/v1/muds/") && strings.HasSuffix(p, "/badge.svg")):
		return true
	case p == "/v1/clips" || strings.HasPrefix(p, "/v1/clips/"):
		return true
	default:
		return false
	}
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

func isStrictSameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	expectedScheme := "http"
	if auth.IsHTTPS(r) {
		expectedScheme = "https"
	}
	return strings.EqualFold(u.Scheme, expectedScheme) && strings.EqualFold(u.Host, r.Host)
}

func (h *Hub) baseURLForRequest(r *http.Request) string {
	if h.publicBaseURL != "" {
		return h.publicBaseURL
	}
	scheme := "http"
	if auth.IsHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (h *Hub) allowPairingRate(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if host == "" {
		host = "unknown"
	}
	now := h.nowFn().UTC()

	h.rateMu.Lock()
	defer h.rateMu.Unlock()

	const (
		burst     = 10.0
		refillPer = 20.0 / 60.0 // 20 requests/min
	)
	if len(h.rateBuckets) > 4096 {
		for k, b := range h.rateBuckets {
			if now.Sub(b.lastSeen) > 5*time.Minute {
				delete(h.rateBuckets, k)
			}
		}
	}
	b, ok := h.rateBuckets[host]
	if !ok {
		b = &ipRateBucket{tokens: burst, lastSeen: now}
		h.rateBuckets[host] = b
	}
	elapsed := now.Sub(b.lastSeen).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * refillPer
		if b.tokens > burst {
			b.tokens = burst
		}
		b.lastSeen = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

func extractBearerToken(r *http.Request) (string, bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		return "", false
	}
	parts := strings.Fields(auth)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	return parts[1], true
}

func (h *Hub) authorizeIngest(w http.ResponseWriter, r *http.Request) (*IngestGrant, bool) {
	tok, hasBearer := extractBearerToken(r)
	if hasBearer {
		grant, ok := h.pairing.ValidateToken(tok)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="mudcast", error="invalid_token"`)
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired bearer token", false)
			return nil, false
		}
		return grant, true
	}
	if h.requireAuth {
		w.Header().Set("WWW-Authenticate", `Bearer realm="mudcast"`)
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "bearer token required", false)
		return nil, false
	}
	return nil, true
}

func (h *Hub) handleDeviceCode(w http.ResponseWriter, r *http.Request) {
	if !isSameOriginOrEmpty(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "cross-origin pairing request rejected", false)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPairingBodyBytes)
	defer r.Body.Close()

	var req mudcast.DeviceCodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "bad_json", "invalid device code JSON body", false)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	resp, err := h.pairing.Create(req, h.baseURLForRequest(r))
	if err != nil {
		if errors.Is(err, ErrTooManyPending) {
			writeJSONError(w, http.StatusTooManyRequests, "too_many_pending", err.Error(), true)
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "pairing_failed", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Hub) handleDeviceToken(w http.ResponseWriter, r *http.Request) {
	if !isSameOriginOrEmpty(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "cross-origin token request rejected", false)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPairingBodyBytes)
	defer r.Body.Close()

	var req mudcast.DeviceTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, mudcast.DeviceTokenResponse{
			Error:            "invalid_request",
			ErrorDescription: "invalid token request JSON body",
		})
		return
	}
	if strings.TrimSpace(req.DeviceCode) == "" {
		writeJSON(w, http.StatusBadRequest, mudcast.DeviceTokenResponse{
			Error:            "invalid_request",
			ErrorDescription: "device_code is required",
		})
		return
	}

	resp, status := h.pairing.Poll(req.DeviceCode)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, resp)
}

func (h *Hub) handleDeviceLookup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.allowPairingRate(r) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", "too many lookup requests", true)
		return
	}
	info, err := h.pairing.LookupByUserCode(r.URL.Query().Get("code"))
	if err != nil {
		switch {
		case errors.Is(err, ErrPairingNotFound):
			writeJSONError(w, http.StatusNotFound, "not_found", err.Error(), false)
		case errors.Is(err, ErrPairingExpired):
			writeJSONError(w, http.StatusGone, "expired_token", err.Error(), false)
		case errors.Is(err, ErrPairingUsed):
			writeJSONError(w, http.StatusConflict, "already_approved", err.Error(), false)
		case errors.Is(err, ErrTooManyTokens):
			writeJSONError(w, http.StatusTooManyRequests, "too_many_tokens", err.Error(), true)
		default:
			writeJSONError(w, http.StatusInternalServerError, "lookup_failed", err.Error(), true)
		}
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *Hub) handleDeviceApprove(w http.ResponseWriter, r *http.Request) {
	if !isStrictSameOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "same-origin approval required", false)
		return
	}
	if !h.allowPairingRate(r) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", "too many approval requests", true)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPairingBodyBytes)
	defer r.Body.Close()

	var req struct {
		UserCode    string `json:"user_code"`
		Broadcaster string `json:"broadcaster"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "bad_json", "invalid approve JSON body", false)
		return
	}

	broadcaster := req.Broadcaster
	if h.auth != nil && len(h.auth.EnabledProviders()) > 0 {
		user, ok := h.auth.VerifySession(r)
		if !ok {
			w.Header().Set("Cache-Control", "no-store")
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", "sign in required to approve device pairing", false)
			return
		}
		broadcaster = user.Handle
	}

	streamID, err := h.pairing.Approve(req.UserCode, broadcaster)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidBroadcaster):
			writeJSONError(w, http.StatusBadRequest, "invalid_broadcaster", err.Error(), false)
		case errors.Is(err, ErrPairingNotFound):
			writeJSONError(w, http.StatusNotFound, "not_found", err.Error(), false)
		case errors.Is(err, ErrPairingExpired):
			writeJSONError(w, http.StatusGone, "expired_token", err.Error(), false)
		case errors.Is(err, ErrPairingUsed):
			writeJSONError(w, http.StatusConflict, "already_approved", err.Error(), false)
		case errors.Is(err, ErrTooManyTokens):
			writeJSONError(w, http.StatusTooManyRequests, "too_many_tokens", err.Error(), true)
		default:
			writeJSONError(w, http.StatusInternalServerError, "approve_failed", err.Error(), true)
		}
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"stream_id": streamID,
		"watch_url": "/?stream=" + url.QueryEscape(streamID),
	})
}

func (h *Hub) handlePairPage(w http.ResponseWriter, r *http.Request) {
	if h.webDir == "" {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, filepath.Join(h.webDir, "pair.html"))
}

func (h *Hub) handleIngestWS(w http.ResponseWriter, r *http.Request) {
	if !isSameOriginOrEmpty(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "cross-origin ingest rejected", false)
		return
	}
	grant, ok := h.authorizeIngest(w, r)
	if !ok {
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

	hello := *helloEnv.Hello
	if grant != nil {
		hello.Meta.Broadcaster = grant.Broadcaster
		hello.Meta.StreamID = grant.StreamID
		if grant.MUD != "" {
			hello.Meta.MUD = grant.MUD
		}
		if grant.Character != "" {
			hello.Meta.Character = grant.Character
		}
	}

	attRes, err := h.verifyHelloAttestation(ctx, &hello)
	if err != nil {
		_ = writeWSError(ctx, conn, "invalid_attestation", err.Error(), false)
		return
	}

	welcome, err := h.registerStream(hello, grant != nil, attRes.verified, attRes.minDelaySec)
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			_ = writeWSError(ctx, conn, "unauthorized", err.Error(), false)
			return
		}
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
	grant, ok := h.authorizeIngest(w, r)
	if !ok {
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

	if grant != nil {
		req.StreamID = grant.StreamID
		if req.Hello != nil {
			req.Hello.Meta.Broadcaster = grant.Broadcaster
			req.Hello.Meta.StreamID = grant.StreamID
			if grant.MUD != "" {
				req.Hello.Meta.MUD = grant.MUD
			}
			if grant.Character != "" {
				req.Hello.Meta.Character = grant.Character
			}
		}
	}

	var attRes attestResult
	if req.Hello != nil {
		var err error
		attRes, err = h.verifyHelloAttestation(r.Context(), req.Hello)
		if err != nil {
			writeJSONError(w, http.StatusForbidden, "invalid_attestation", err.Error(), false)
			return
		}
	}

	ack, err := h.ingestBatch(req, grant != nil, attRes.verified, attRes.minDelaySec)
	if err != nil {
		switch {
		case errors.Is(err, ErrUnauthorized):
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", err.Error(), false)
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

func (h *Hub) handleLiveHandle(w http.ResponseWriter, r *http.Request) {
	h.redirectLiveHandle(w, r, r.PathValue("handle"))
}

func (h *Hub) redirectLiveHandle(w http.ResponseWriter, r *http.Request, handle string) {
	handle = strings.TrimSpace(handle)
	if handle != "" {
		for _, s := range h.Streams() {
			if s.State != "live" {
				continue
			}
			if strings.EqualFold(s.Broadcaster, handle) || strings.EqualFold(s.Character, handle) {
				http.Redirect(w, r, "/?stream="+url.QueryEscape(s.StreamID), http.StatusFound)
				return
			}
		}
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (h *Hub) handleMudSlug(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	if slug == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/?mud="+url.QueryEscape(slug), http.StatusFound)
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
