package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/auth"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestAuthMeDevFallback(t *testing.T) {
	h := New(Config{})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	resp, err := srv.Client().Get(srv.URL + "/auth/me")
	if err != nil {
		t.Fatalf("GET /auth/me: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", resp.Header.Get("Cache-Control"))
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("auth endpoint must never set Access-Control-Allow-Origin")
	}

	var out authMeResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode /auth/me: %v", err)
	}
	if out.Authenticated || !out.DevFallback || len(out.Providers) != 0 || out.User != nil {
		t.Fatalf("unexpected dev fallback /auth/me: %+v", out)
	}
}

func TestOAuthLoginCallbackLogoutAndAuthenticatedDeviceApprove(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))

	// Fake GitHub OAuth provider server.
	oauthProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "gh-token-123"})
		case "/user":
			if r.Header.Get("Authorization") != "Bearer gh-token-123" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"id":         42,
				"login":      "zax-gh",
				"name":       "Zax",
				"avatar_url": "https://avatars.example/42.png",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer oauthProvider.Close()

	var srv *httptest.Server
	mgr, err := auth.NewManager(auth.Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		HTTPClient:    oauthProvider.Client(),
		Now:           clk.Now,
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {
				ClientID:     "cid",
				ClientSecret: "csec",
				RedirectURL:  "http://127.0.0.1/auth/github/callback",
				AuthURL:      oauthProvider.URL + "/authorize",
				TokenURL:     oauthProvider.URL + "/token",
				UserInfoURL:  oauthProvider.URL + "/user",
			},
		},
	})
	if err != nil {
		t.Fatalf("auth.NewManager: %v", err)
	}

	h := New(Config{
		Auth: mgr,
		Now:  clk.Now,
	})
	srv = httptest.NewServer(h.Handler())
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. /auth/me before login reports github provider, dev_fallback=false, authenticated=false.
	meResp, err := client.Get(srv.URL + "/auth/me")
	if err != nil {
		t.Fatalf("GET /auth/me: %v", err)
	}
	var me authMeResponse
	_ = json.NewDecoder(meResp.Body).Decode(&me)
	meResp.Body.Close()
	if me.Authenticated || me.DevFallback || len(me.Providers) != 1 || me.Providers[0] != "github" {
		t.Fatalf("unexpected /auth/me before login: %+v", me)
	}

	// 2. Device approve without session must fail with 401 when OAuth is enabled.
	ctx := context.Background()
	codeResp, err := mudcast.RequestDeviceCode(ctx, srv.Client(), srv.URL, mudcast.DeviceCodeRequest{
		MUD:       "darkpawns",
		Character: "Arcanis",
	})
	if err != nil {
		t.Fatalf("RequestDeviceCode: %v", err)
	}
	approvePayload, _ := json.Marshal(map[string]string{
		"user_code":   codeResp.UserCode,
		"broadcaster": "spoofed-handle",
	})
	unauthReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/device/approve", bytes.NewReader(approvePayload))
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthReq.Header.Set("Origin", srv.URL)
	unauthResp, err := client.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth approve: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated approve with OAuth enabled, got %d", unauthResp.StatusCode)
	}

	// 3. Open-redirect return_to is rejected and falls back to "/".
	badRetResp, err := client.Get(srv.URL + "/auth/github/login?return_to=//evil.example/phish")
	if err != nil {
		t.Fatalf("GET login bad return_to: %v", err)
	}
	badRetResp.Body.Close()
	for _, c := range badRetResp.Cookies() {
		if c.Name == returnToCookieName && c.Value != "/" {
			t.Fatalf("expected sanitized return_to '/', got %q", c.Value)
		}
	}

	// 4. Start login with valid relative return_to.
	loginResp, err := client.Get(srv.URL + "/auth/github/login?return_to=" + url.QueryEscape("/pair?code="+codeResp.UserCode))
	if err != nil {
		t.Fatalf("GET /auth/github/login: %v", err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 from login, got %d", loginResp.StatusCode)
	}
	loc, err := url.Parse(loginResp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	state := loc.Query().Get("state")
	if state == "" {
		t.Fatalf("missing state param in redirect URL %q", loc.String())
	}

	// 5. Complete callback -> issues session cookie and redirects to return_to.
	cbResp, err := client.Get(srv.URL + "/auth/github/callback?code=auth-code-xyz&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatalf("GET callback: %v", err)
	}
	cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 from callback, got %d", cbResp.StatusCode)
	}
	if got := cbResp.Header.Get("Location"); got != "/pair?code="+codeResp.UserCode {
		t.Fatalf("expected redirect to /pair?code=..., got %q", got)
	}

	// 6. /auth/me now reports authenticated=true with user handle "zax-gh".
	meResp2, err := client.Get(srv.URL + "/auth/me")
	if err != nil {
		t.Fatalf("GET /auth/me after login: %v", err)
	}
	var me2 authMeResponse
	_ = json.NewDecoder(meResp2.Body).Decode(&me2)
	meResp2.Body.Close()
	if !me2.Authenticated || me2.User == nil || me2.User.Handle != "zax-gh" {
		t.Fatalf("unexpected /auth/me after login: %+v", me2)
	}

	// 7. Authenticated /v1/device/approve succeeds and uses user.Handle (ignoring req.Broadcaster).
	authApproveReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/device/approve", bytes.NewReader(approvePayload))
	authApproveReq.Header.Set("Content-Type", "application/json")
	authApproveReq.Header.Set("Origin", srv.URL)
	authApproveResp, err := client.Do(authApproveReq)
	if err != nil {
		t.Fatalf("auth approve: %v", err)
	}
	authApproveResp.Body.Close()
	if authApproveResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for authenticated approve, got %d", authApproveResp.StatusCode)
	}

	tokResp, err := mudcast.PollDeviceToken(ctx, srv.Client(), srv.URL, codeResp.DeviceCode)
	if err != nil {
		t.Fatalf("PollDeviceToken: %v", err)
	}
	if tokResp.Broadcaster != "zax-gh" {
		t.Fatalf("expected broadcaster from OAuth session 'zax-gh', got %q", tokResp.Broadcaster)
	}

	// 8. POST /auth/logout requires strict same-origin.
	badLogoutReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/auth/logout", nil)
	badLogoutResp, err := client.Do(badLogoutReq)
	if err != nil {
		t.Fatalf("logout without origin: %v", err)
	}
	badLogoutResp.Body.Close()
	if badLogoutResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for logout without Origin, got %d", badLogoutResp.StatusCode)
	}

	logoutReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/auth/logout", nil)
	logoutReq.Header.Set("Origin", srv.URL)
	logoutResp, err := client.Do(logoutReq)
	if err != nil {
		t.Fatalf("same-origin logout: %v", err)
	}
	logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for same-origin logout, got %d", logoutResp.StatusCode)
	}

	// 9. /auth/me after logout reports authenticated=false.
	meResp3, err := client.Get(srv.URL + "/auth/me")
	if err != nil {
		t.Fatalf("GET /auth/me after logout: %v", err)
	}
	var me3 authMeResponse
	_ = json.NewDecoder(meResp3.Body).Decode(&me3)
	meResp3.Body.Close()
	if me3.Authenticated || me3.User != nil {
		t.Fatalf("expected unauthenticated after logout, got %+v", me3)
	}
}
