package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	mux.HandleFunc("GET /v1/ingest/stats", h.handleIngestStats)
	mux.HandleFunc("GET /v1/watch/{id}", h.handleWatchWS)
	mux.HandleFunc("GET /v1/streams", h.handleStreams)
	mux.HandleFunc("GET /v1/streams/{id}", h.handleStreamByID)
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
	mux.HandleFunc("POST /v1/device/revoke", h.handleDeviceRevoke)
	mux.HandleFunc("GET /pair", h.handlePairPage)
	mux.HandleFunc("GET /demo", h.handleDemoPage)
	mux.HandleFunc("GET /demo/{$}", redirectDemoSlash)
	mux.HandleFunc("GET /auth/me", h.handleAuthMe)
	mux.HandleFunc("GET /auth/{provider}/login", h.handleAuthLogin)
	mux.HandleFunc("GET /auth/{provider}/callback", h.handleAuthCallback)
	mux.HandleFunc("POST /auth/logout", h.handleAuthLogout)

	if h.packagesDir != "" {
		mux.Handle("/packages/", http.StripPrefix("/packages/", http.FileServer(http.Dir(h.packagesDir))))
	}
	if h.webDir != "" {
		// Exact root only, so /?demo=1 can be kept off a real stream on a
		// source-only web dir (see handleRootPage); everything else still
		// falls through to the file server.
		mux.HandleFunc("GET /{$}", h.handleRootPage)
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
	case strings.HasPrefix(p, "/v1/streams/") && isStreamIDPath(strings.TrimPrefix(p, "/v1/streams/")):
		// The by-id summary is a consumer read, like the list and the clip export.
		return true
	case strings.HasPrefix(p, "/v1/watch/"):
		return true
	case strings.HasPrefix(p, "/packages/"):
		return true
	default:
		return false
	}
}

// isStreamIDPath reports whether rest is a lone stream id path segment (the
// /v1/streams/{id} summary), not a sub-resource such as the clip export.
func isStreamIDPath(rest string) bool {
	return rest != "" && !strings.Contains(rest, "/")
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

// pairingQuotaForPath returns the independent token-bucket parameters for
// a route class, so one flow (or one shared proxy address) cannot starve
// another. Token polling gets a larger budget: clients poll every 2s and
// many may share one server's address.
func pairingQuotaForPath(path string) (class string, burst, refillPer float64) {
	switch path {
	case "/v1/device/code":
		return "code", 10, 20.0 / 60.0
	case "/v1/device/token":
		return "token", 60, 5
	case "/v1/device/lookup":
		return "lookup", 10, 20.0 / 60.0
	case "/v1/device/approve":
		return "approve", 10, 20.0 / 60.0
	case "/v1/muds/verify":
		// Each request causes an outbound fetch.
		return "verify", 5, 10.0 / 60.0
	default:
		return "clips", 10, 20.0 / 60.0
	}
}

func (h *Hub) allowPairingRate(r *http.Request) bool {
	ok, _ := h.allowPairingRateRetry(r)
	return ok
}

func (h *Hub) allowPairingRateRetry(r *http.Request) (bool, time.Duration) {
	class, burst, refillPer := pairingQuotaForPath(r.URL.Path)
	return h.allowRateRetry(r, class, burst, refillPer)
}

func (h *Hub) allowRate(r *http.Request, class string, burst, refillPer float64) bool {
	ok, _ := h.allowRateRetry(r, class, burst, refillPer)
	return ok
}

// rateRetryAfter converts a token deficit into a whole-second wait.
func rateRetryAfter(tokens, refillPer float64) time.Duration {
	if refillPer <= 0 {
		return time.Minute
	}
	secs := int(math.Ceil((1.0 - tokens) / refillPer))
	if secs < 1 {
		secs = 1
	}
	return time.Duration(secs) * time.Second
}

func retryAfterSeconds(d time.Duration) int {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		secs = 1
	}
	return secs
}

// rateLimitedErrorBody adds retry_after_sec to the structured error body
// (sdk ErrorMessage has no such field).
type rateLimitedErrorBody struct {
	mudcast.ErrorMessage
	RetryAfterSec int `json:"retry_after_sec"`
}

type slowDownBody struct {
	mudcast.DeviceTokenResponse
	RetryAfterSec int `json:"retry_after_sec"`
}

// batchErrorBody is the HTTP batch error shape: the flat ErrorMessage
// (including its dropped_frames cumulative count) plus the partial
// BatchAck counts for batches that reached frame processing. A 429
// overflow response therefore still tells the producer how many frames
// were accepted, deduplicated and dropped (held for retry), instead of
// discarding the ack. Fields are omitempty so pre-ingest rejections
// (auth, stale session, not found) keep the plain error shape.
type batchErrorBody struct {
	mudcast.ErrorMessage
	BatchID        string `json:"batch_id,omitempty"`
	Accepted       int    `json:"accepted,omitempty"`
	Deduplicated   int    `json:"deduplicated,omitempty"`
	Dropped        int    `json:"dropped,omitempty"`
	HighestSeq     uint64 `json:"highest_seq,omitempty"`
	EffectiveDelay int    `json:"effective_delay_sec,omitempty"`
}

// unsupportedHelloProtocol reports a present-but-unsupported hello
// protocol. An absent/empty protocol is tolerated for compatibility:
// the golden fixtures and all in-repo producers send "mcsp/0.2", but
// older or minimal producers omit the field, and the Go struct cannot
// distinguish absent from "" without breaking the wire type. The
// client side mirrors this: only a present, unsupported welcome
// protocol is rejected (sdk producer handshake). Spec 6.3 requires a
// hub to reject an unsupported hello.protocol with
// unsupported_protocol instead of answering welcome.
func unsupportedHelloProtocol(proto string) (string, bool) {
	if proto == "" || proto == mudcast.ProtocolVersion {
		return "", false
	}
	return proto, true
}

func unsupportedProtocolMessage(proto string) string {
	return fmt.Sprintf("unsupported protocol %q", proto)
}

// ingestCounters snapshots the stream's cumulative dropped-frame count
// and current ingest delay under the hub lock.
func (h *Hub) ingestCounters(streamID string) (dropped uint64, effectiveDelay int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.streams[streamID]
	if !ok {
		return 0, 0
	}
	return s.droppedFrames, s.ingestDelay
}

// ingestErrorRetryable mirrors batch backpressure: pending-overflow
// and capacity errors (including ErrPaneRateLimited, which wraps
// ErrCapacity) are retryable, because the frame's seq was not consumed
// and a retry after refill/backoff can succeed.
func ingestErrorRetryable(err error) bool {
	return errors.Is(err, ErrPendingOverflow) || errors.Is(err, ErrCapacity)
}

// isCriticalAckCode reports frame codes whose application the hub
// acknowledges on ingest WS: panic, status (mask/delay) and exit.
func isCriticalAckCode(code string) bool {
	return code == mudcast.CodePanic || code == mudcast.CodeStatus || code == mudcast.CodeExit
}

// writeRateLimitedError emits a 429 with Retry-After header and
// retry_after_sec in the body, keeping retryable: true.
func writeRateLimitedError(w http.ResponseWriter, code, msg string, retryAfter time.Duration) {
	secs := retryAfterSeconds(retryAfter)
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusTooManyRequests, rateLimitedErrorBody{
		ErrorMessage:  mudcast.ErrorMessage{Type: "error", Code: code, Message: msg, Retryable: true},
		RetryAfterSec: secs,
	})
}

// allowRate takes one token from the caller's bucket for class.
func (h *Hub) rateKey(r *http.Request, class string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if host == "" {
		host = "unknown"
	}
	// One IPv6 subscriber controls a whole /64.
	if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() && !ip.Is4In6() {
		if p, err := ip.Prefix(64); err == nil {
			host = p.String()
		}
	}
	return class + "|" + host
}

func bucketTokens(b *ipRateBucket, burst, refillPer float64, now time.Time) float64 {
	tokens := b.tokens
	if elapsed := now.Sub(b.lastSeen).Seconds(); elapsed > 0 {
		tokens += elapsed * refillPer
		if tokens > burst {
			tokens = burst
		}
	}
	return tokens
}

// ipRateIdleTTL is the idle lifetime after which an unreferenced per-client
// rate bucket is evicted from either limiter map. Every configured rate
// bucket refills to its full burst in a few seconds, far less than 15
// minutes, so dropping a bucket idle for 15 minutes never restores tokens
// beyond what an untouched bucket would already hold (limits never relax).
const (
	ipRateIdleTTL     = 15 * time.Minute
	rateSweepInterval = time.Minute
)

// SweepIdleRateBuckets immediately evicts buckets in both the device/pairing
// limiter map and the OAuth auth limiter map that have been idle for at least
// ipRateIdleTTL, and returns the number removed. It runs synchronously with
// bounded map scans under each map's own mutex and spawns no goroutines.
func (h *Hub) SweepIdleRateBuckets(now time.Time) int {
	now = now.UTC()
	removed := 0
	sweep := func(mu *sync.Mutex, m map[string]*ipRateBucket) {
		mu.Lock()
		for k, b := range m {
			if b == nil || now.Sub(b.lastSeen) >= ipRateIdleTTL {
				delete(m, k)
				removed++
			}
		}
		mu.Unlock()
	}
	sweep(&h.rateMu, h.rateBuckets)
	sweep(&h.authRateMu, h.authRateBuckets)
	return removed
}

// maybeSweepIdleRateBuckets runs an idle-bucket sweep at most once per
// rateSweepInterval. It is driven by Flush (which the server ticks every
// 100ms even during quiet periods with no traffic) and by rate-limit checks,
// so idle IP state ages out without needing new background goroutines.
func (h *Hub) maybeSweepIdleRateBuckets(now time.Time) {
	last := h.lastRateSweep.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < rateSweepInterval {
		return
	}
	if h.lastRateSweep.CompareAndSwap(last, now.UnixNano()) {
		h.SweepIdleRateBuckets(now)
	}
}

// peekRateRetryAfter computes the wait for a class without consuming a token.
func (h *Hub) peekRateRetryAfter(r *http.Request, class string, burst, refillPer float64) time.Duration {
	key := h.rateKey(r, class)
	now := h.nowFn().UTC()
	h.maybeSweepIdleRateBuckets(now)
	h.rateMu.Lock()
	defer h.rateMu.Unlock()
	b, ok := h.rateBuckets[key]
	if !ok {
		return time.Second
	}
	if tokens := bucketTokens(b, burst, refillPer, now); tokens < 1 {
		return rateRetryAfter(tokens, refillPer)
	}
	return 0
}

// allowRateRetry takes one token from the caller's bucket for class and,
// on refusal, reports how long to wait for the next token.
func (h *Hub) allowRateRetry(r *http.Request, class string, burst, refillPer float64) (bool, time.Duration) {
	now := h.nowFn().UTC()
	h.maybeSweepIdleRateBuckets(now)
	return takeRateBucket(&h.rateMu, h.rateBuckets, 16384, h.rateKey(r, class), burst, refillPer, now)
}

// allowAuthRateRetry draws from a separate bounded bucket map for OAuth
// login/callback/logout classes so auth traffic can never exhaust or starve
// device-pairing buckets (and vice versa). Keys come from rateKey, which uses
// edge-normalised RemoteAddr (never X-Forwarded-For) and IPv6 /64 grouping.
func (h *Hub) allowAuthRateRetry(r *http.Request, class string, burst, refillPer float64) (bool, time.Duration) {
	now := h.nowFn().UTC()
	h.maybeSweepIdleRateBuckets(now)
	return takeRateBucket(&h.authRateMu, h.authRateBuckets, 8192, h.rateKey(r, class), burst, refillPer, now)
}

func takeRateBucket(mu *sync.Mutex, buckets map[string]*ipRateBucket, maxBuckets int, key string, burst, refillPer float64, now time.Time) (bool, time.Duration) {
	mu.Lock()
	defer mu.Unlock()
	if len(buckets) >= maxBuckets {
		for k, b := range buckets {
			if b == nil || now.Sub(b.lastSeen) >= ipRateIdleTTL {
				delete(buckets, k)
			}
		}
	}
	b, ok := buckets[key]
	if !ok {
		if len(buckets) >= maxBuckets {
			return false, rateRetryAfter(0, refillPer)
		}
		b = &ipRateBucket{tokens: burst, lastSeen: now}
		buckets[key] = b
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
		return false, rateRetryAfter(b.tokens, refillPer)
	}
	b.tokens -= 1.0
	return true, 0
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

	if ok, retry := h.allowPairingRateRetry(r); !ok {
		writeRateLimitedError(w, "rate_limited", "too many pairing requests", retry)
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

	if ok, retry := h.allowPairingRateRetry(r); !ok {
		// RFC 8628 section 3.5: HTTP 400 slow_down, which pairing clients handle.
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(retry)))
		writeJSON(w, http.StatusBadRequest, slowDownBody{
			DeviceTokenResponse: mudcast.DeviceTokenResponse{
				Error:            "slow_down",
				ErrorDescription: "polling too frequently",
			},
			RetryAfterSec: retryAfterSeconds(retry),
		})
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
	if ok, retry := h.allowPairingRateRetry(r); !ok {
		writeRateLimitedError(w, "rate_limited", "too many lookup requests", retry)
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
	// The hub's configured floor is separate from the client's requested
	// delay claim above (and from the ingest-enforced effective_delay_sec).
	info.HubMinDelaySec = h.minDelaySec
	writeJSON(w, http.StatusOK, info)
}

func (h *Hub) handleDeviceApprove(w http.ResponseWriter, r *http.Request) {
	if !isStrictSameOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "same-origin approval required", false)
		return
	}
	if ok, retry := h.allowPairingRateRetry(r); !ok {
		writeRateLimitedError(w, "rate_limited", "too many approval requests", retry)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPairingBodyBytes)
	defer r.Body.Close()

	var req struct {
		UserCode    string `json:"user_code"`
		Broadcaster string `json:"broadcaster"`
		// Visibility is the broadcaster's choice on the pairing page: "public"
		// (the default when absent) or "unlisted". Anything else is public.
		Visibility string `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "bad_json", "invalid approve JSON body", false)
		return
	}
	// Unlisted keeps a broadcast out of every listing, so it is only ever
	// granted through an approval. Where sign-in is configured the session is
	// required below whatever the choice; a hub without providers (local test
	// use) has no account to bind the choice to and behaves as it does for public.
	visibility := mudcast.NormalizeVisibility(req.Visibility)

	broadcaster := req.Broadcaster
	principal := ""
	if h.auth != nil && len(h.auth.EnabledProviders()) > 0 {
		user, ok := h.auth.VerifySession(r)
		if !ok {
			w.Header().Set("Cache-Control", "no-store")
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", "sign in required to approve device pairing", false)
			return
		}
		broadcaster = user.Handle
		p, err := user.Principal()
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSONError(w, http.StatusBadRequest, "invalid_principal", "session principal is invalid", false)
			return
		}
		principal = p
	}

	streamID, err := h.pairing.ApproveWithPrincipal(req.UserCode, broadcaster, principal, visibility)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidPrincipal):
			writeJSONError(w, http.StatusBadRequest, "invalid_principal", "invalid account principal", false)
		case errors.Is(err, ErrInvalidBroadcaster):
			writeJSONError(w, http.StatusBadRequest, "invalid_broadcaster", err.Error(), false)
		case errors.Is(err, ErrBlocked):
			writeJSONError(w, http.StatusForbidden, "blocked", err.Error(), false)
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
		"ok":         true,
		"stream_id":  streamID,
		"watch_url":  "/?stream=" + url.QueryEscape(streamID),
		"visibility": visibility,
	})
}

func (h *Hub) handlePairPage(w http.ResponseWriter, r *http.Request) {
	if h.webDir == "" {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, filepath.Join(h.webDir, "pair.html"))
}

// appShellMarker is the mount point the built app requires (apps/web mounts
// into #app in main.ts). Its presence is how the hub tells the staged app
// shell from the source-only legacy viewer in web/, which has no #app.
var appShellMarker = []byte(`id="app"`)

// demoFallbackPage is served at both demo URLs when the web dir holds the
// legacy viewer rather than the built app. It carries no script, loads no
// player and makes no request, so it cannot connect to a real stream —
// however the visitor arrived, campaign parameters included. The only way
// onward is the deliberate link to the viewer at /.
const demoFallbackPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Synthetic demo not built — MUDcast</title>
</head>
<body>
<main>
<h1>The synthetic demo is not built on this hub</h1>
<p>This hub is serving the source viewer, not the built site, so there is no
synthetic demo to show at <code>/demo</code> — and no live stream was connected.</p>
<p>Build the site to see the demo: run <code>make site</code> and serve
<code>dist/web</code> (for example <code>mudcast-server -web-dir dist/web</code>).</p>
<p><a href="/">Go to the live viewer</a></p>
</main>
</body>
</html>
`

// webIndex reads webDir/index.html with its modification time.
func (h *Hub) webIndex() (body []byte, modTime time.Time, ok bool) {
	path := filepath.Join(h.webDir, "index.html")
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, time.Time{}, false
	}
	body, err = os.ReadFile(path)
	if err != nil {
		return nil, time.Time{}, false
	}
	return body, info.ModTime(), true
}

// serveDemoShell serves the built app shell, or the safe fallback when the
// web dir is source-only. Shared by /demo and the legacy /?demo=1 alias.
func (h *Hub) serveDemoShell(w http.ResponseWriter, r *http.Request) {
	body, modTime, ok := h.webIndex()
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !bytes.Contains(body, appShellMarker) {
		http.ServeContent(w, r, "demo.html", time.Time{}, bytes.NewReader([]byte(demoFallbackPage)))
		return
	}
	http.ServeContent(w, r, "index.html", modTime, bytes.NewReader(body))
}

// handleDemoPage serves the app shell at /demo; the app picks the view from
// the path. On a source-only web dir it serves the no-script fallback instead
// of the legacy viewer, which would otherwise auto-join a live stream.
func (h *Hub) handleDemoPage(w http.ResponseWriter, r *http.Request) {
	if h.webDir == "" {
		http.NotFound(w, r)
		return
	}
	h.serveDemoShell(w, r)
}

// handleRootPage serves index.html at /. The legacy demo alias /?demo=1 (with
// any other parameters) gets the same treatment as /demo; every other root
// visit serves the configured index unchanged, staged app or legacy viewer.
func (h *Hub) handleRootPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("demo") == "1" {
		h.serveDemoShell(w, r)
		return
	}
	body, modTime, ok := h.webIndex()
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, "index.html", modTime, bytes.NewReader(body))
}

// redirectDemoSlash makes /demo the one address for the demo, keeping any query.
func redirectDemoSlash(w http.ResponseWriter, r *http.Request) {
	target := "/demo"
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusPermanentRedirect)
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
	token, _ := extractBearerToken(r)

	var helloEnv mudcast.IngestEnvelope
	if err := readWSJSONWithTimeout(ctx, conn, wsReadTimeout, &helloEnv); err != nil {
		_ = writeWSError(ctx, conn, "bad_hello", "failed to read hello message", false)
		return
	}
	if helloEnv.Type != "hello" || helloEnv.Hello == nil {
		_ = writeWSError(ctx, conn, "expected_hello", "first message must be a hello envelope", false)
		return
	}
	if bad, unsupported := unsupportedHelloProtocol(helloEnv.Hello.Protocol); unsupported {
		_ = writeWSError(ctx, conn, "unsupported_protocol", unsupportedProtocolMessage(bad), false)
		return
	}

	hello := *helloEnv.Hello
	// Identity and visibility come from the approved grant, never from the hello: a
	// producer holding an unlisted token cannot name another stream or make its
	// own listed.
	visibility := mudcast.VisibilityPublic
	principal := ""
	if grant != nil {
		principal = grant.Principal
		hello.Meta.Broadcaster = grant.Broadcaster
		hello.Meta.StreamID = grant.StreamID
		if grant.MUD != "" {
			hello.Meta.MUD = grant.MUD
		}
		if grant.Character != "" {
			hello.Meta.Character = grant.Character
		}
		visibility = mudcast.NormalizeVisibility(grant.Visibility)
	}

	attRes, release, err := h.admitHello(ctx, r, &hello, principal)
	if err != nil {
		switch {
		case errors.Is(err, ErrBlocked):
			_ = writeWSError(ctx, conn, "blocked", err.Error(), false)
		case errors.Is(err, errAttestRate):
			_ = writeWSError(ctx, conn, "rate_limited", err.Error(), true)
		case errors.Is(err, errPolicyChanged):
			_ = writeWSError(ctx, conn, "policy_changed", err.Error(), true)
		default:
			_ = writeWSError(ctx, conn, "invalid_attestation", err.Error(), false)
		}
		return
	}

	lease := &producerLease{token: token, principal: principal}
	welcome, err := h.registerProducer(hello, grant != nil, attRes.verified, attRes.minDelaySec, visibility, lease)
	release()
	if err != nil {
		switch {
		case errors.Is(err, ErrBlocked):
			_ = writeWSError(ctx, conn, "blocked", err.Error(), false)
		case errors.Is(err, ErrUnauthorized):
			_ = writeWSError(ctx, conn, "unauthorized", err.Error(), false)
		default:
			_ = writeWSError(ctx, conn, "invalid_hello", err.Error(), false)
		}
		return
	}
	// Revocation or expiry may have happened while registering. The stream already holds this lease as its live
	// producer, so it must be released here: Flush only retires producers that are nil, so a stranded lease
	// would keep the stream advertised "live" forever and make it ineligible for eviction.
	if grant != nil && !h.tokenStillValid(token) {
		h.disconnectProducer(welcome.StreamID, welcome.SessionID, lease)
		_ = writeWSError(ctx, conn, "unauthorized", "bearer token revoked or expired", false)
		return
	}
	defer h.disconnectProducer(welcome.StreamID, welcome.SessionID, lease)
	if err := writeWSJSON(ctx, conn, welcome); err != nil {
		return
	}

	streamID := welcome.StreamID
	sessionID := welcome.SessionID

	for {
		var env mudcast.IngestEnvelope
		if err := readWSJSONWithTimeout(ctx, conn, wsReadTimeout, &env); err != nil {
			return
		}
		if grant != nil && !h.tokenStillValid(token) {
			_ = writeWSError(ctx, conn, "unauthorized", "bearer token revoked or expired", false)
			return
		}
		switch env.Type {
		case "frame":
			if env.Frame == nil {
				_ = writeWSError(ctx, conn, "missing_frame", "frame envelope missing frame payload", true)
				continue
			}
			f := *env.Frame
			accepted, dedup, err := h.ingestProducerFrame(streamID, sessionID, f, lease)
			dropped, effectiveDelay := h.ingestCounters(streamID)
			if err != nil {
				if errors.Is(err, ErrStaleSession) {
					_ = writeIngestFrameError(ctx, conn, "stale_session", err.Error(), false, f.Seq, dropped)
					return
				}
				_ = writeIngestFrameError(ctx, conn, "ingest_error", err.Error(), ingestErrorRetryable(err), f.Seq, dropped)
				continue
			}
			switch {
			case dedup:
				// Tell the producer instead of silently dropping it: the seq
				// was already applied for this pane, so nothing new was
				// queued by this frame. Applies to every code; accepted
				// non-critical frames stay silent (no per-frame ack flood).
				ack := mudcast.AckMessage{Type: "ack", Code: f.Code, Seq: f.Seq, Deduplicated: true, DroppedFrames: dropped}
				if f.Code == mudcast.CodeStatus {
					ack.EffectiveDelaySec = effectiveDelay
				}
				if err := writeWSJSON(ctx, conn, ack); err != nil {
					return
				}
			case accepted && isCriticalAckCode(f.Code):
				// Critical frames (p panic, s mask/delay, x exit) are acked
				// only after the hub has applied/queued them.
				ack := mudcast.AckMessage{Type: "ack", Code: f.Code, Seq: f.Seq, DroppedFrames: dropped}
				if f.Code == mudcast.CodeStatus {
					ack.EffectiveDelaySec = effectiveDelay
				}
				if err := writeWSJSON(ctx, conn, ack); err != nil {
					return
				}
			}
		case "ping":
			if err := writeWSJSON(ctx, conn, map[string]string{"type": "pong"}); err != nil {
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
	if req.Hello != nil {
		if bad, unsupported := unsupportedHelloProtocol(req.Hello.Protocol); unsupported {
			writeJSONError(w, http.StatusBadRequest, "unsupported_protocol", unsupportedProtocolMessage(bad), false)
			return
		}
	}

	principal := ""
	if grant != nil {
		principal = grant.Principal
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
	// Visibility is the grant's (public without one), never the hello's.
	visibility := mudcast.VisibilityPublic
	if grant != nil {
		visibility = mudcast.NormalizeVisibility(grant.Visibility)
	}

	var attRes attestResult
	release := func() {}
	if req.Hello != nil {
		res, done, err := h.admitHello(r.Context(), r, req.Hello, principal)
		if err != nil {
			switch {
			case errors.Is(err, ErrBlocked):
				writeJSONError(w, http.StatusForbidden, "blocked", err.Error(), false)
			case errors.Is(err, errAttestRate):
				writeRateLimitedError(w, "rate_limited", err.Error(), h.peekRateRetryAfter(r, "attest", 10, 10.0/60.0))
			case errors.Is(err, errPolicyChanged):
				writeJSONError(w, http.StatusServiceUnavailable, "policy_changed", err.Error(), true)
			default:
				writeJSONError(w, http.StatusForbidden, "invalid_attestation", err.Error(), false)
			}
			return
		}
		attRes, release = res, done
	}

	token, _ := extractBearerToken(r)

	ack, err := h.ingestAuthorizedBatch(req, grant != nil, attRes.verified, attRes.minDelaySec, visibility, token, principal)
	release() // before writing to a possibly slow client
	// Surface dropped counts (hub.go constructs BatchAck without them):
	// per-batch dropped is derived only for acks produced by batch
	// processing (success, dedup replay, or a partial-error ack carrying
	// this batch_id); pre-ingest rejections report 0. dropped_frames is
	// the stream cumulative counter, as in GET /v1/ingest/stats.
	batchStreamID := strings.TrimSpace(req.StreamID)
	if batchStreamID == "" && req.Hello != nil {
		batchStreamID = strings.TrimSpace(req.Hello.Meta.StreamID)
	}
	if err == nil || (req.BatchID != "" && ack.BatchID == req.BatchID) {
		if d := len(req.Frames) - ack.Accepted - ack.Deduplicated; d > 0 {
			ack.Dropped = d
		}
	}
	if batchStreamID != "" {
		if total, derr := h.DroppedFrames(batchStreamID); derr == nil {
			ack.DroppedFrames = total
		}
	}
	if err != nil {
		writeBatchErr := func(status int, code string, retryable bool) {
			writeJSON(w, status, batchErrorBody{
				ErrorMessage:   mudcast.ErrorMessage{Type: "error", Code: code, Message: err.Error(), Retryable: retryable, DroppedFrames: ack.DroppedFrames},
				BatchID:        ack.BatchID,
				Accepted:       ack.Accepted,
				Deduplicated:   ack.Deduplicated,
				Dropped:        ack.Dropped,
				HighestSeq:     ack.HighestSeq,
				EffectiveDelay: ack.EffectiveDelay,
			})
		}
		switch {
		case errors.Is(err, ErrBlocked):
			writeBatchErr(http.StatusForbidden, "blocked", false)
		case errors.Is(err, ErrUnauthorized):
			writeBatchErr(http.StatusUnauthorized, "unauthorized", false)
		case errors.Is(err, ErrPendingOverflow), errors.Is(err, ErrCapacity):
			writeBatchErr(http.StatusTooManyRequests, "capacity", true)
		case errors.Is(err, ErrStreamNotFound):
			writeBatchErr(http.StatusNotFound, "stream_not_found", false)
		case errors.Is(err, ErrFrameTooLarge):
			writeBatchErr(http.StatusRequestEntityTooLarge, "frame_too_large", false)
		case errors.Is(err, ErrTooManyPanes), errors.Is(err, ErrInvalidHello):
			writeBatchErr(http.StatusBadRequest, "invalid_request", false)
		case errors.Is(err, ErrStaleSession):
			writeBatchErr(http.StatusConflict, "stale_session", false)
		default:
			writeBatchErr(http.StatusInternalServerError, "ingest_failed", true)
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
	if errors.Is(err, ErrCapacity) {
		_ = writeWSError(r.Context(), conn, "capacity", err.Error(), true)
		return
	}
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
	// The listing follows t_pub and operator stops within a flush; it must
	// always be revalidated, never served from a shared cache.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, h.Streams())
}

// handleStreamByID serves one stream's published summary to a caller who
// holds its id: the share link of an unlisted stream resolves here, so it
// answers for unlisted streams too (with visibility saying so). It is a
// consumer read like the list, never cached.
func (h *Hub) handleStreamByID(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	summary, err := h.StreamByID(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrStreamNotFound) {
			writeJSONError(w, http.StatusNotFound, "stream_not_found", err.Error(), false)
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "stream_error", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, summary)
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

// handleMudSlug is the public short link to a MUD's page. Only a listed
// record resolves: a pending or hidden slug redirects to the front page
// exactly like an unknown one, so the link neither publishes a submission
// nor distinguishes an operator removal from a typo.
func (h *Hub) handleMudSlug(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	if slug == "" || !h.mudListed(slug) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/?mud="+url.QueryEscape(slug), http.StatusFound)
}

func (h *Hub) handleClipMcast(w http.ResponseWriter, r *http.Request) {
	// The export is a snapshot of the published ring at request time, and a
	// refusal must not be held either: nothing here is cacheable.
	w.Header().Set("Cache-Control", "no-store")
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

func writeWSJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	wctx, cancel := context.WithTimeout(ctx, viewerWriteTimeout)
	defer cancel()
	return wsjson.Write(wctx, conn, v)
}

func writeWSError(ctx context.Context, conn *websocket.Conn, code, msg string, retryable bool) error {
	return writeFrameError(ctx, conn, code, msg, retryable, 0)
}

func writeFrameError(ctx context.Context, conn *websocket.Conn, code, msg string, retryable bool, seq uint64) error {
	return writeWSJSON(ctx, conn, mudcast.WatchEnvelope{
		Type: "error",
		Error: &mudcast.ErrorMessage{
			Type:      "error",
			Code:      code,
			Message:   msg,
			Retryable: retryable,
			Seq:       seq,
		},
	})
}

// writeIngestFrameError is writeFrameError plus the stream's cumulative
// dropped_frames count, for producer frame rejections.
func writeIngestFrameError(ctx context.Context, conn *websocket.Conn, code, msg string, retryable bool, seq, dropped uint64) error {
	return writeWSJSON(ctx, conn, mudcast.WatchEnvelope{
		Type: "error",
		Error: &mudcast.ErrorMessage{
			Type:          "error",
			Code:          code,
			Message:       msg,
			Retryable:     retryable,
			Seq:           seq,
			DroppedFrames: dropped,
		},
	})
}

func (h *Hub) tokenStillValid(token string) bool {
	_, ok := h.pairing.ValidateToken(token)
	return ok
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
