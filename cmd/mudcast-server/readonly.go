package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

// wrapReadOnly is the single prelaunch "public writes closed" switch
// (-read-only, default off). When enabled it refuses new public writes with
// 503 before they reach the hub: ingest (WebSocket handshake and batch),
// clip creation, MUD verification, and the device-pairing flow. Everything
// else passes untouched — read endpoints (streams, watch, packages, static
// preview), health (answered by the edge wrapper outside this one), and the
// revocation POSTs (/v1/device/revoke, /auth/logout), which are safety
// controls an operator still needs while writes are closed. The operator
// socket is a separate server and is never wrapped. Restarting without the
// flag reopens writes; already-established WebSocket connections and the
// MSSP crawler are unaffected — stop the service for a full shutdown.
func wrapReadOnly(next http.Handler, enabled bool) http.Handler {
	if !enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if readOnlyClosed(r.Method, r.URL.Path) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(readOnlyErrorBody{
				Type:      "error",
				Code:      "read_only",
				Message:   "public writes are closed on this prelaunch hub",
				Retryable: false,
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// readOnlyErrorBody mirrors the hub's JSON error shape (sdk ErrorMessage).
type readOnlyErrorBody struct {
	Type      string `json:"type"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func readOnlyClosed(method, path string) bool {
	switch {
	case path == "/v1/ingest", path == "/v1/ingest/batch":
		return true
	case path == "/v1/device/revoke":
		return false
	case strings.HasPrefix(path, "/v1/device/"):
		return true
	case path == "/v1/muds/verify":
		return method == http.MethodPost
	case strings.HasPrefix(path, "/v1/streams/") && strings.HasSuffix(path, "/clips"):
		return method == http.MethodPost
	default:
		return false
	}
}
