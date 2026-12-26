package hub

import (
	"errors"
	"net/http"
	"strings"

	"github.com/mudcast/mudcast/internal/auth"
)

const returnToCookieName = "mudcast_return_to"

type authMeResponse struct {
	Authenticated bool               `json:"authenticated"`
	Providers     []string           `json:"providers"`
	DevFallback   bool               `json:"dev_fallback"`
	User          *auth.UserIdentity `json:"user,omitempty"`
}

func (h *Hub) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	providers := []string{}
	if h.auth != nil {
		if enabled := h.auth.EnabledProviders(); len(enabled) > 0 {
			providers = enabled
		}
	}

	resp := authMeResponse{
		Authenticated: false,
		Providers:     providers,
		DevFallback:   len(providers) == 0,
	}

	if h.auth != nil {
		if user, ok := h.auth.VerifySession(r); ok {
			resp.Authenticated = true
			resp.User = user
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Hub) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.auth == nil {
		writeJSONError(w, http.StatusNotFound, "provider_not_enabled", "oauth is not configured on this hub", false)
		return
	}

	provider := r.PathValue("provider")
	isHTTPS := auth.IsHTTPS(r)

	redirectURL, stateCookie, err := h.auth.StartLogin(provider, isHTTPS)
	if err != nil {
		if errors.Is(err, auth.ErrProviderNotEnabled) {
			writeJSONError(w, http.StatusNotFound, "provider_not_enabled", err.Error(), false)
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "auth_start_failed", err.Error(), true)
		return
	}

	returnTo := sanitizeReturnTo(r.URL.Query().Get("return_to"))
	http.SetCookie(w, &http.Cookie{
		Name:     returnToCookieName,
		Value:    returnTo,
		Path:     "/",
		MaxAge:   int(auth.DefaultStateTTL.Seconds()),
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, stateCookie)
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func (h *Hub) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.auth == nil {
		writeJSONError(w, http.StatusNotFound, "provider_not_enabled", "oauth is not configured on this hub", false)
		return
	}

	provider := r.PathValue("provider")
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	stateCookie, _ := r.Cookie(auth.StateCookieName)
	isHTTPS := auth.IsHTTPS(r)

	returnTo := "/"
	if rc, err := r.Cookie(returnToCookieName); err == nil {
		returnTo = sanitizeReturnTo(rc.Value)
	}

	// Always clear transient state and return_to cookies.
	http.SetCookie(w, h.auth.ClearStateCookie(isHTTPS))
	http.SetCookie(w, clearReturnToCookie(isHTTPS))

	_, sessionCookie, err := h.auth.HandleCallback(r.Context(), provider, code, state, stateCookie, isHTTPS)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrProviderNotEnabled):
			writeJSONError(w, http.StatusNotFound, "provider_not_enabled", err.Error(), false)
		case errors.Is(err, auth.ErrMissingCode), errors.Is(err, auth.ErrInvalidState):
			writeJSONError(w, http.StatusBadRequest, "invalid_oauth_state", err.Error(), false)
		default:
			writeJSONError(w, http.StatusBadGateway, "oauth_callback_failed", err.Error(), true)
		}
		return
	}

	http.SetCookie(w, sessionCookie)
	http.Redirect(w, r, returnTo, http.StatusFound)
}

func (h *Hub) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if !isStrictSameOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "same-origin logout required", false)
		return
	}

	isHTTPS := auth.IsHTTPS(r)
	if h.auth != nil {
		http.SetCookie(w, h.auth.ClearSessionCookie(isHTTPS))
	} else {
		http.SetCookie(w, &http.Cookie{
			Name:     auth.SessionCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   isHTTPS,
			SameSite: http.SameSiteLaxMode,
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func sanitizeReturnTo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return "/"
	}
	if strings.ContainsAny(s, "\r\n\\") {
		return "/"
	}
	return s
}

func clearReturnToCookie(isHTTPS bool) *http.Cookie {
	return &http.Cookie{
		Name:     returnToCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteLaxMode,
	}
}
