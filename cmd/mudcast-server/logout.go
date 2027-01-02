package main

import (
	"log"
	"net/http"

	"github.com/mudcast/mudcast/internal/auth"
)

// revokeOnLogout revokes the session server-side once the hub has accepted a
// logout, so the hub's same-origin check stays the single source of truth.
// The hub's response is held back until the revocation is stored.
func revokeOnLogout(m *auth.Manager, next http.Handler) http.Handler {
	return revokeOnLogoutWithCounters(m, nil, next)
}

func revokeOnLogoutWithCounters(m *auth.Manager, counters *serverCounters, next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/auth/logout" {
			next.ServeHTTP(w, r)
			return
		}
		held := &heldResponse{header: http.Header{}, status: http.StatusOK}
		next.ServeHTTP(held, r)
		if held.status == http.StatusOK {
			if err := m.RevokeSession(r); err != nil {
				if counters != nil {
					counters.logoutPersistenceFailures.Add(1)
				}
				// Keep the browser cookie so that the user can retry.
				log.Printf("logout: %v", err)
				w.Header().Set("Cache-Control", "no-store")
				http.Error(w, "logout failed, please retry", http.StatusInternalServerError)
				return
			}
		}
		for k, v := range held.header {
			w.Header()[k] = v
		}
		w.WriteHeader(held.status)
		_, _ = w.Write(held.body)
	})
}

type heldResponse struct {
	header http.Header
	status int
	body   []byte
}

func (h *heldResponse) Header() http.Header    { return h.header }
func (h *heldResponse) WriteHeader(status int) { h.status = status }
func (h *heldResponse) Write(p []byte) (int, error) {
	h.body = append(h.body, p...)
	return len(p), nil
}
