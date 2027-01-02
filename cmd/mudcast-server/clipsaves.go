package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
)

// serverCounters holds the cmd-layer counters reported on the private
// operator socket (see metrics.go). Hub-internal counters are never counted
// here; only refusals this process's own gates issue.
type serverCounters struct {
	clipSaveRefusals          atomic.Uint64
	logoutPersistenceFailures atomic.Uint64
}

// wrapClipSaves is the hub-wide "public clip saves off" switch (-clip-saves,
// default on). When disabled it refuses only new clip saves — POST
// /v1/streams/{id}/clips — with 403 clips_disabled, the same status and code
// the hub returns when a stream's retention policy forbids clips (clients
// key on that pair), never the misleading 413 clip_too_large that a
// max-count of zero produces. Everything else passes untouched: reads of
// existing clips (/v1/clips, clip media/cards), the ephemeral published
// export (GET /v1/streams/{id}/clip.mcast), ingest, pairing and the rest.
// The operator socket is a separate server and is never wrapped, so an
// operator can still delete saved clips while saves are off.
//
// Order: this gate sits inside wrapReadOnly (see main), so when both
// switches are set the broader prelaunch hold wins and a clip save answers
// 503 read_only; the refusal counter below then does not move.
func wrapClipSaves(next http.Handler, enabled bool, counters *serverCounters) http.Handler {
	if enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isClipSave(r) {
			if counters != nil {
				counters.clipSaveRefusals.Add(1)
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(readOnlyErrorBody{
				Type:      "error",
				Code:      "clips_disabled",
				Message:   "public clip saves are disabled on this hub",
				Retryable: false,
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isClipSave matches the one save route. The path predicate mirrors
// readOnlyClosed's clip arm (readonly.go) so the two gates agree on what a
// clip save is; only POST saves, never reads of the same prefix.
func isClipSave(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	path := r.URL.Path
	return strings.HasPrefix(path, "/v1/streams/") && strings.HasSuffix(path, "/clips")
}
