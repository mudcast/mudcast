package hub

import (
	"net/http"
)

// handleDeviceRevoke lets a broadcaster revoke their own ingest token
// (POST /v1/device/revoke). It is the user-facing counterpart of the
// operator's stream stop: the caller authenticates with the very
// Bearer token being revoked, sent only in the Authorization header —
// never in the URL — under the same strict same-origin check as
// device approval. On success the token is revoked and its stream is
// stopped (which detaches viewers and disconnects the producer via
// the ingest loop's per-message token revalidation). No CORS is
// granted. Any missing, malformed, or unknown token is a 401 and
// revokes nothing, so the endpoint cannot be used to probe validity
// beyond what presenting the token already proves.
func (h *Hub) handleDeviceRevoke(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !isStrictSameOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "same-origin revocation required", false)
		return
	}
	tok, hasBearer := extractBearerToken(r)
	if !hasBearer {
		w.Header().Set("WWW-Authenticate", `Bearer [REDACTED]"mudcast"`)
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "bearer token required", false)
		return
	}
	grant, ok := h.pairing.ValidateToken(tok)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer [REDACTED]"mudcast", error="invalid_token"`)
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired bearer token", false)
		return
	}
	h.pairing.RevokeToken(tok)
	if grant.StreamID != "" {
		h.StopStream(grant.StreamID)
	}
	w.WriteHeader(http.StatusNoContent)
}
