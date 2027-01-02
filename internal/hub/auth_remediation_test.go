package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/auth"
)

func doHubReq(h http.Handler, method, target, remoteAddr string, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.RemoteAddr = remoteAddr
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		if c != nil {
			r.AddCookie(c)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func startLoginFlow(t *testing.T, handler http.Handler, provider, remoteIP, returnTo string, extraHeaders map[string]string) (*http.Cookie, string) {
	t.Helper()
	path := "http://hub.example/auth/" + provider + "/login"
	if returnTo != "" {
		path += "?return_to=" + url.QueryEscape(returnTo)
	}
	w := doHubReq(handler, http.MethodGet, path, remoteIP+":12345", extraHeaders)
	if w.Code != http.StatusFound {
		t.Fatalf("login status = %d, body = %s", w.Code, w.Body.String())
	}
	state := mustURLQuery(t, w.Header().Get("Location")).Get("state")
	sc := findCookie(w.Result().Cookies(), auth.StateCookieName)
	if sc == nil || state == "" {
		t.Fatal("login missing state cookie or state")
	}
	return sc, state
}

func mustURLQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func assertNoStoreNoCORS(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", w.Header().Get("Cache-Control"))
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("unexpected ACAO header %q", w.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestOAuthLoginCallbackRateLimitsAndTrustedAddr(t *testing.T) {
	clk := newFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	var tokenCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenCalls.Add(1)
			// Bogus codes from the attacker fail at the provider: every allowed
			// callback costs exactly one outbound token POST.
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer provider.Close()

	mgr, err := auth.NewManager(auth.Config{
		SessionSecret: []byte("9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"),
		HTTPClient:    provider.Client(),
		Now:           clk.Now,
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {
				ClientID: "id", ClientSecret: "sec", RedirectURL: "http://hub.example/auth/github/callback",
				AuthURL: provider.URL + "/authorize", TokenURL: provider.URL + "/token", UserInfoURL: provider.URL + "/user",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Auth: mgr, Now: clk.Now})
	handler := h.Handler()

	const ip1 = "198.51.100.20"
	sc, state := startLoginFlow(t, handler, "github", ip1, "/pair", nil)
	callbackPath := "http://hub.example/auth/github/callback?code=bogus&state=" + url.QueryEscape(state)
	cookies := []*http.Cookie{sc}

	for i := 0; i < authCallbackBurst; i++ {
		w := doHubReq(handler, http.MethodGet, callbackPath, fmt.Sprintf("%s:%d", ip1, 20000+i), nil, cookies...)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("burst callback %d status = %d, want 502 (reached fake token server)", i, w.Code)
		}
		assertNoStoreNoCORS(t, w)
	}
	if got := tokenCalls.Load(); got != authCallbackBurst {
		t.Fatalf("token calls after burst = %d, want %d", got, authCallbackBurst)
	}

	// burst+1 is 429 before HandleCallback / token exchange, even with spoofed XFF.
	w := doHubReq(handler, http.MethodGet, callbackPath, ip1+":30000", map[string]string{"X-Forwarded-For": "203.0.113.99"}, cookies...)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("burst+1 status = %d, want 429", w.Code)
	}
	assertNoStoreNoCORS(t, w)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("429 missing Retry-After header")
	}
	var rl map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rl); err != nil || rl["retry_after_sec"] == nil || rl["code"] != "rate_limited" {
		t.Fatalf("429 body shape wrong: %s (%v)", w.Body.String(), err)
	}
	if got := tokenCalls.Load(); got != authCallbackBurst {
		t.Fatalf("429 request contacted token server (calls=%d)", got)
	}

	// Distinct client IP has an independent bucket; auth buckets never starve pairing buckets.
	wOther := doHubReq(handler, http.MethodGet, callbackPath, "198.51.100.21:12345", nil, cookies...)
	if wOther.Code != http.StatusBadGateway {
		t.Fatalf("independent IP callback = %d, want 502", wOther.Code)
	}
	// Callback exhaustion does not block login or device lookup from same IP.
	wLoginSameIP := doHubReq(handler, http.MethodGet, "http://hub.example/auth/github/login", ip1+":31000", nil)
	if wLoginSameIP.Code != http.StatusFound {
		t.Fatalf("login starved by callback bucket: %d", wLoginSameIP.Code)
	}
	wLookup := doHubReq(handler, http.MethodGet, "http://hub.example/v1/device/lookup?code=ZZZ999", ip1+":31001", nil)
	if wLookup.Code == http.StatusTooManyRequests {
		t.Fatal("device lookup starved by auth callback buckets")
	}

	// Login burst limit (fresh IP).
	const ipLogin = "198.51.100.30"
	for i := 0; i < authLoginBurst; i++ {
		wl := doHubReq(handler, http.MethodGet, "http://hub.example/auth/github/login", fmt.Sprintf("%s:%d", ipLogin, i+1), nil)
		if wl.Code != http.StatusFound {
			t.Fatalf("login burst %d = %d", i, wl.Code)
		}
	}
	wl429 := doHubReq(handler, http.MethodGet, "http://hub.example/auth/github/login", ipLogin+":9999", nil)
	if wl429.Code != http.StatusTooManyRequests || wl429.Header().Get("Retry-After") == "" {
		t.Fatalf("login burst+1 = %d (Retry-After %q)", wl429.Code, wl429.Header().Get("Retry-After"))
	}
	assertNoStoreNoCORS(t, wl429)

	// Logout: cross-origin 403s do not drain bucket; valid same-origin burst hits limit and refills.
	const ipLogout = "198.51.100.40"
	for i := 0; i < 40; i++ {
		wc := doHubReq(handler, http.MethodPost, "http://hub.example/auth/logout", ipLogout+":12345", map[string]string{"Origin": "http://evil.example"})
		if wc.Code != http.StatusForbidden {
			t.Fatalf("cross-origin logout = %d, want 403", wc.Code)
		}
	}
	for i := 0; i < authLogoutBurst; i++ {
		wl := doHubReq(handler, http.MethodPost, "http://hub.example/auth/logout", fmt.Sprintf("%s:%d", ipLogout, i+1), map[string]string{"Origin": "http://hub.example"})
		if wl.Code != http.StatusOK {
			t.Fatalf("valid logout %d = %d", i, wl.Code)
		}
	}
	wlOut := doHubReq(handler, http.MethodPost, "http://hub.example/auth/logout", ipLogout+":5555", map[string]string{"Origin": "http://hub.example"})
	if wlOut.Code != http.StatusTooManyRequests {
		t.Fatalf("logout burst+1 = %d, want 429", wlOut.Code)
	}
	assertNoStoreNoCORS(t, wlOut)
	if wlOut.Header().Get("Retry-After") == "" {
		t.Fatal("logout 429 missing Retry-After")
	}
	clk.Advance(3 * time.Second)
	wRetry := doHubReq(handler, http.MethodPost, "http://hub.example/auth/logout", ipLogout+":5556", map[string]string{"Origin": "http://hub.example"})
	if wRetry.Code != http.StatusOK {
		t.Fatalf("logout retry after refill = %d, want 200", wRetry.Code)
	}

	// IPv6 buckets group by /64 so a subscriber cannot rotate addresses inside one prefix.
	r1 := httptest.NewRequest("GET", "/auth/github/login", nil)
	r1.RemoteAddr = "[2001:db8:1:2::1]:1234"
	r2 := httptest.NewRequest("GET", "/auth/github/login", nil)
	r2.RemoteAddr = "[2001:db8:1:2::ffff]:9999"
	if h.rateKey(r1, "auth_login") != h.rateKey(r2, "auth_login") {
		t.Fatal("IPv6 addresses in same /64 produced different rate keys")
	}

	m := h.AuthMetrics()
	if m.CallbackRateLimited == 0 || m.LoginRateLimited == 0 || m.LogoutRateLimited == 0 {
		t.Fatalf("auth 429 metrics not recorded: %+v", m)
	}
}

func TestOAuthCallbackGlobalConcurrencyHTTPSaturation(t *testing.T) {
	started := make(chan struct{}, 4)
	releaseCh := make(chan struct{})
	var closeOnce atomic.Bool
	unlock := func() {
		if closeOnce.CompareAndSwap(false, true) {
			close(releaseCh)
		}
	}
	defer unlock()

	var tokenCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls.Add(1)
			started <- struct{}{}
			<-releaseCh
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-sat"})
		case "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 5, "login": "sat-user"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	mgr, err := auth.NewManager(auth.Config{
		SessionSecret:          []byte("9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"),
		MaxConcurrentExchanges: 1,
		HTTPClient:             provider.Client(),
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {
				ClientID: "id", ClientSecret: "sec", RedirectURL: "http://hub.example/auth/github/callback",
				AuthURL: provider.URL + "/authorize", TokenURL: provider.URL + "/token", UserInfoURL: provider.URL + "/user",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Auth: mgr})
	handler := h.Handler()

	sc1, state1 := startLoginFlow(t, handler, "github", "198.51.100.1", "", nil)
	sc2, state2 := startLoginFlow(t, handler, "github", "198.51.100.2", "/pair", nil)

	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- doHubReq(handler, http.MethodGet, "http://hub.example/auth/github/callback?code=c1&state="+url.QueryEscape(state1), "198.51.100.1:20001", nil, sc1)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first exchange did not start")
	}

	secondRes := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		secondRes <- doHubReq(handler, http.MethodGet, "http://hub.example/auth/github/callback?code=c2&state="+url.QueryEscape(state2), "198.51.100.2:20002", nil, sc2)
	}()
	select {
	case w := <-secondRes:
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("saturated callback status = %d, want 503", w.Code)
		}
		assertNoStoreNoCORS(t, w)
		if w.Header().Get("Retry-After") != "2" {
			t.Fatalf("saturated Retry-After = %q, want 2", w.Header().Get("Retry-After"))
		}
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body["code"] != "oauth_busy" || body["retry_after_sec"] != float64(2) {
			t.Fatalf("saturated body = %v", body)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("saturated callback queued instead of refusing promptly")
	}
	if got := tokenCalls.Load(); got != 1 {
		t.Fatalf("token server called %d times while saturated, want 1", got)
	}

	unlock()
	select {
	case w := <-firstDone:
		if w.Code != http.StatusFound {
			t.Fatalf("first callback status after release = %d, body %s", w.Code, w.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first callback did not finish after release")
	}
	if h.AuthMetrics().CallbackExchangeBusy != 1 {
		t.Fatalf("exchange busy metric = %d", h.AuthMetrics().CallbackExchangeBusy)
	}
}

func TestOAuthCallbackStateCookieLifecycleF1(t *testing.T) {
	var tokenCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-f1"})
		case "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 99, "login": "flowuser"})
		}
	}))
	defer provider.Close()

	mk := func(secure bool) *Hub {
		mgr, err := auth.NewManager(auth.Config{
			SessionSecret: []byte("9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"),
			HTTPClient:    provider.Client(),
			SecureCookies: secure,
			Providers: map[string]auth.ProviderConfig{
				auth.ProviderGitHub: {
					ClientID: "id", ClientSecret: "sec", RedirectURL: "http://hub.example/auth/github/callback",
					AuthURL: provider.URL + "/authorize", TokenURL: provider.URL + "/token", UserInfoURL: provider.URL + "/user",
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return New(Config{Auth: mgr})
	}

	t.Run("forged callback does not clear pending state and return path comes from signed state", func(t *testing.T) {
		h := mk(false)
		sc, state := startLoginFlow(t, h.Handler(), "github", "203.0.113.10", "/pair?code=ABC-234", nil)

		bad := doHubReq(h.Handler(), http.MethodGet, "http://hub.example/auth/github/callback?code=x&state=forged", "203.0.113.10:1001", nil, sc)
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("forged callback = %d", bad.Code)
		}
		assertNoStoreNoCORS(t, bad)
		if c := findCookie(bad.Result().Cookies(), auth.StateCookieName); c != nil {
			t.Fatalf("forged callback touched state cookie: %+v", c)
		}

		// Attacker also tries to plant an unsigned return_to cookie.
		evilRT := &http.Cookie{Name: returnToCookieName, Value: "https://evil.example"}
		okW := doHubReq(h.Handler(), http.MethodGet, "http://hub.example/auth/github/callback?code=good&state="+url.QueryEscape(state), "203.0.113.10:1002", nil, sc, evilRT)
		if okW.Code != http.StatusFound || okW.Header().Get("Location") != "/pair?code=ABC-234" {
			t.Fatalf("valid callback = %d Location=%q", okW.Code, okW.Header().Get("Location"))
		}
		cleared := findCookie(okW.Result().Cookies(), auth.StateCookieName)
		if cleared == nil || cleared.MaxAge >= 0 {
			t.Fatalf("success did not clear state cookie: %+v", cleared)
		}
	})

	t.Run("parallel tabs do not clear the newer flow state", func(t *testing.T) {
		h := mk(false)
		_, stateA := startLoginFlow(t, h.Handler(), "github", "203.0.113.11", "/a", nil)
		scB, stateB := startLoginFlow(t, h.Handler(), "github", "203.0.113.11", "/b", nil)

		mismatch := doHubReq(h.Handler(), http.MethodGet, "http://hub.example/auth/github/callback?code=x&state="+url.QueryEscape(stateA), "203.0.113.11:2001", nil, scB)
		if mismatch.Code != http.StatusBadRequest {
			t.Fatalf("mismatched tab callback = %d", mismatch.Code)
		}
		if findCookie(mismatch.Result().Cookies(), auth.StateCookieName) != nil {
			t.Fatal("mismatched tab callback cleared current state cookie")
		}
		okB := doHubReq(h.Handler(), http.MethodGet, "http://hub.example/auth/github/callback?code=y&state="+url.QueryEscape(stateB), "203.0.113.11:2002", nil, scB)
		if okB.Code != http.StatusFound || okB.Header().Get("Location") != "/b" {
			t.Fatalf("flow B callback = %d Location=%q", okB.Code, okB.Header().Get("Location"))
		}
	})

	t.Run("matching provider denial clears state without token exchange", func(t *testing.T) {
		h := mk(false)
		sc, state := startLoginFlow(t, h.Handler(), "github", "203.0.113.12", "/denied", nil)
		before := tokenCalls.Load()
		den := doHubReq(h.Handler(), http.MethodGet, "http://hub.example/auth/github/callback?error=access_denied&state="+url.QueryEscape(state), "203.0.113.12:3001", nil, sc)
		if den.Code != http.StatusBadRequest {
			t.Fatalf("denial status = %d", den.Code)
		}
		cleared := findCookie(den.Result().Cookies(), auth.StateCookieName)
		if cleared == nil || cleared.MaxAge >= 0 {
			t.Fatal("matching denial did not clear state cookie")
		}
		if tokenCalls.Load() != before {
			t.Fatal("provider denial triggered token exchange")
		}
	})

	t.Run("Secure flag uses configured SecureCookies on plain HTTP and caps return_to", func(t *testing.T) {
		h2 := mk(true)
		scHTTPS, _ := startLoginFlow(t, h2.Handler(), "github", "203.0.113.13", "/ok", nil)
		if !scHTTPS.Secure {
			t.Fatal("state cookie Secure=false despite SecureCookies=true")
		}
		// Oversized return_to (>2048) falls back to "/".
		longRT := strings.Repeat("x", 2050)
		scLong, stateLong2 := startLoginFlow(t, h2.Handler(), "github", "203.0.113.15", "/"+longRT, nil)
		wLong := doHubReq(h2.Handler(), http.MethodGet, "http://hub.example/auth/github/callback?code=c&state="+url.QueryEscape(stateLong2), "203.0.113.15:4001", map[string]string{"Cookie": returnToCookieName + "=/legacy"}, scLong)
		if wLong.Code != http.StatusFound || wLong.Header().Get("Location") != "/" {
			t.Fatalf("oversized return_to redirect = %d %q, want /", wLong.Code, wLong.Header().Get("Location"))
		}
		for _, c := range wLong.Result().Cookies() {
			if (c.Name == auth.StateCookieName || c.Name == returnToCookieName) && !c.Secure {
				t.Fatalf("cleared cookie %s Secure=false with SecureCookies=true", c.Name)
			}
		}
	})
}

func TestOAuthFailureSecretRedactionMarkers(t *testing.T) {
	const (
		clientSecret = "canary_client_secret_8f71c0"
		accessToken  = "canary_access_token_62bd91"
		authCode     = "canary_auth_code_40aa77"
	)
	markers := []string{clientSecret, accessToken, authCode}
	markersBuf := strings.Join(markers, " ")

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(markersBuf))
			return
		}
		http.Error(w, markersBuf, http.StatusUnauthorized)
	}))
	defer provider.Close()

	mgr, err := auth.NewManager(auth.Config{
		SessionSecret:  []byte("9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"),
		HTTPClient:     provider.Client(),
		RevocationFile: filepath.Join(t.TempDir(), "missing-subdir", "revocations.json"),
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {
				ClientID: "id", ClientSecret: clientSecret, RedirectURL: "http://hub.example/auth/github/callback",
				AuthURL: provider.URL + "/a", TokenURL: provider.URL + "/token", UserInfoURL: provider.URL + "/u",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Auth: mgr})

	var logBuf bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(oldLog)

	sc, state := startLoginFlow(t, h.Handler(), "github", "192.0.2.55", "", nil)
	markers = append(markers, sc.Value)
	w1 := doHubReq(h.Handler(), http.MethodGet, "http://hub.example/auth/github/callback?code="+authCode+"&state="+url.QueryEscape(state), "192.0.2.55:1", nil, sc)
	if w1.Code != http.StatusBadGateway {
		t.Fatalf("exchange failure status = %d", w1.Code)
	}
	w2 := doHubReq(h.Handler(), http.MethodGet, "http://hub.example/auth/github/callback?code="+authCode+"&state=bad-state", "192.0.2.55:1", nil, sc)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("bad state status = %d", w2.Code)
	}

	// Failed revocation file write returns error naming path only, never cookie value.
	sessionCookie, err := mgr.IssueSessionCookie(auth.UserIdentity{Provider: auth.ProviderGitHub, Subject: "1", Handle: "h"}, false)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://hub.example/auth/logout", nil)
	req.AddCookie(sessionCookie)
	revErr := mgr.RevokeSession(req)
	if revErr == nil {
		t.Fatal("expected revocation write failure")
	}
	markers = append(markers, sessionCookie.Value)

	combined := w1.Body.String() + w2.Body.String() + revErr.Error() + logBuf.String()
	for _, m := range markers {
		if strings.Contains(combined, m) {
			t.Fatalf("marker %q leaked in response/log output: %s", m, combined)
		}
	}
}
