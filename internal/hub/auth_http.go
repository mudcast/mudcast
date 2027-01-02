package hub

import (
	"errors"
	"net/http"
	"strings"

	"github.com/mudcast/mudcast/internal/auth"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const returnToCookieName = "mudcast_return_to"

// Independent per-client OAuth rate buckets (class, burst, refill/sec). These
// live in h.authRateBuckets, separate from device-pairing buckets.
const (
	authLoginBurst     = 20
	authLoginRefill    = 20.0 / 60.0
	authCallbackBurst  = 10
	authCallbackRefill = 10.0 / 60.0
	authLogoutBurst    = 30
	authLogoutRefill   = 30.0 / 60.0
)

// AuthMetricsSnapshot is a fixed-label aggregate counter snapshot for the
// private operator socket. It never carries labels for IPs, handles, subjects,
// URLs, codes or provider error strings.
type AuthMetricsSnapshot struct {
	LoginStarts           uint64 `json:"login_starts"`
	LoginRateLimited      uint64 `json:"login_rate_limited"`
	CallbackStateFailures uint64 `json:"callback_state_failures"`
	CallbackDenials       uint64 `json:"callback_denials"`
	CallbackTokenFailures uint64 `json:"callback_token_failures"`
	CallbackRateLimited   uint64 `json:"callback_rate_limited"`
	CallbackExchangeBusy  uint64 `json:"callback_exchange_busy"`
	LogoutRateLimited     uint64 `json:"logout_rate_limited"`
}

// AuthMetrics returns the hub's aggregate OAuth counters.
func (h *Hub) AuthMetrics() AuthMetricsSnapshot {
	return AuthMetricsSnapshot{
		LoginStarts:           h.mAuthLogins.Load(),
		LoginRateLimited:      h.mAuthLoginRate429.Load(),
		CallbackStateFailures: h.mAuthCallbackState.Load(),
		CallbackDenials:       h.mAuthCallbackDenied.Load(),
		CallbackTokenFailures: h.mAuthTokenFailures.Load(),
		CallbackRateLimited:   h.mAuthCallbackRate429.Load(),
		CallbackExchangeBusy:  h.mAuthExchangeBusy.Load(),
		LogoutRateLimited:     h.mAuthLogoutRate429.Load(),
	}
}

// publicSessionUser is the minimal public session identity returned by
// /auth/me: public handle and provider label only. The stable provider
// subject is private and used solely for server-side enforcement; names,
// emails and remote avatars are never served.
type publicSessionUser struct {
	Provider string `json:"provider"`
	Handle   string `json:"handle"`
}

type authMeResponse struct {
	Authenticated bool               `json:"authenticated"`
	Providers     []string           `json:"providers"`
	DevFallback   bool               `json:"dev_fallback"`
	User          *publicSessionUser `json:"user,omitempty"`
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
			resp.User = &publicSessionUser{Provider: user.Provider, Handle: user.Handle}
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
	if ok, retry := h.allowAuthRateRetry(r, "auth_login", authLoginBurst, authLoginRefill); !ok {
		h.mAuthLoginRate429.Add(1)
		writeRateLimitedError(w, "rate_limited", "too many sign-in requests", retry)
		return
	}

	provider := r.PathValue("provider")
	isHTTPS := auth.IsHTTPS(r)
	returnTo := sanitizeReturnTo(r.URL.Query().Get("return_to"))

	redirectURL, stateCookie, err := h.auth.StartLoginWithReturnTo(provider, isHTTPS, returnTo)
	if err != nil {
		if errors.Is(err, auth.ErrProviderNotEnabled) {
			writeJSONError(w, http.StatusNotFound, "provider_not_enabled", err.Error(), false)
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "auth_start_failed", err.Error(), true)
		return
	}

	// The return path is bound inside the signed state cookie; clear any
	// legacy unsigned mudcast_return_to cookie still present in the browser.
	if _, err := r.Cookie(returnToCookieName); err == nil {
		http.SetCookie(w, clearReturnToCookie(h.auth.CookieSecure(isHTTPS)))
	}
	http.SetCookie(w, stateCookie)
	h.mAuthLogins.Add(1)
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func (h *Hub) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.auth == nil {
		writeJSONError(w, http.StatusNotFound, "provider_not_enabled", "oauth is not configured on this hub", false)
		return
	}

	// Meter before any state work or outbound token exchange.
	if ok, retry := h.allowAuthRateRetry(r, "auth_callback", authCallbackBurst, authCallbackRefill); !ok {
		h.mAuthCallbackRate429.Add(1)
		writeRateLimitedError(w, "rate_limited", "too many sign-in callback requests", retry)
		return
	}

	provider := r.PathValue("provider")
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	stateCookie, _ := r.Cookie(auth.StateCookieName)
	isHTTPS := auth.IsHTTPS(r)

	// Only a matching, unexpired signed state pair may clear the browser's
	// pending state cookies. A forged or cross-site callback with bogus state
	// must not destroy an in-progress login. The return path comes from that
	// signed state, never from the unsigned cookie.
	boundReturnTo, stateOK := h.auth.MatchStateCookie(provider, state, stateCookie)
	if stateOK {
		if r.URL.Query().Get("error") != "" {
			h.mAuthCallbackDenied.Add(1)
		}
		http.SetCookie(w, h.auth.ClearStateCookie(isHTTPS))
		if _, err := r.Cookie(returnToCookieName); err == nil {
			http.SetCookie(w, clearReturnToCookie(h.auth.CookieSecure(isHTTPS)))
		}
	}

	_, sessionCookie, err := h.auth.HandleCallback(r.Context(), provider, code, state, stateCookie, isHTTPS)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrProviderNotEnabled):
			writeJSONError(w, http.StatusNotFound, "provider_not_enabled", err.Error(), false)
		case errors.Is(err, auth.ErrExchangeBusy):
			h.mAuthExchangeBusy.Add(1)
			w.Header().Set("Retry-After", "2")
			writeJSON(w, http.StatusServiceUnavailable, rateLimitedErrorBody{
				ErrorMessage: mudcast.ErrorMessage{
					Type:      "error",
					Code:      "oauth_busy",
					Message:   "sign-in capacity temporarily full, retry shortly",
					Retryable: true,
				},
				RetryAfterSec: 2,
			})
		case errors.Is(err, auth.ErrMissingCode), errors.Is(err, auth.ErrInvalidState):
			h.mAuthCallbackState.Add(1)
			writeJSONError(w, http.StatusBadRequest, "invalid_oauth_state", err.Error(), false)
		default:
			if errors.Is(err, auth.ErrTokenExchange) || errors.Is(err, auth.ErrUserInfoFetch) {
				h.mAuthTokenFailures.Add(1)
			}
			writeJSONError(w, http.StatusBadGateway, "oauth_callback_failed", err.Error(), true)
		}
		return
	}

	returnTo := boundReturnTo
	if returnTo == "" {
		returnTo = "/"
	}
	http.SetCookie(w, sessionCookie)
	http.Redirect(w, r, returnTo, http.StatusFound)
}

func (h *Hub) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !isStrictSameOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "same-origin logout required", false)
		return
	}
	if ok, retry := h.allowAuthRateRetry(r, "auth_logout", authLogoutBurst, authLogoutRefill); !ok {
		h.mAuthLogoutRate429.Add(1)
		writeRateLimitedError(w, "rate_limited", "too many logout requests", retry)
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
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func sanitizeReturnTo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 2048 || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return "/"
	}
	if strings.ContainsAny(s, "\r\n\\") || strings.Contains(s, "://") {
		return "/"
	}
	return s
}

func clearReturnToCookie(secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     returnToCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
}
