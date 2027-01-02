package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCanonicalPrincipalValidation(t *testing.T) {
	valid := []struct{ provider, subject, want string }{
		{ProviderGoogle, "1017542834", "google:1017542834"},
		{ProviderDiscord, "998877665544", "discord:998877665544"},
		{ProviderGitHub, "424242", "github:424242"},
		{"GitHub", "42", "github:42"},
	}
	for _, tc := range valid {
		got, err := CanonicalPrincipal(tc.provider, tc.subject)
		if err != nil || got != tc.want {
			t.Fatalf("CanonicalPrincipal(%q,%q) = %q, %v; want %q", tc.provider, tc.subject, got, err, tc.want)
		}
		p, s, err := ParsePrincipal(got)
		rt, rtErr := CanonicalPrincipal(p, s)
		if err != nil || rtErr != nil || rt != got {
			t.Fatalf("ParsePrincipal(%q) roundtrip failed: %q %q %v", got, p, s, err)
		}
	}
	invalid := []struct{ provider, subject string }{
		{"gitlab", "123"},
		{"github", ""},
		{"github", "has space"},
		{"github", "line\nbreak"},
		{"github", "two:colons"},
		{"github", strings.Repeat("a", MaxPrincipalSubjectLen+1)},
	}
	for _, tc := range invalid {
		if got, err := CanonicalPrincipal(tc.provider, tc.subject); err == nil {
			t.Fatalf("accepted invalid principal %q/%q -> %q", tc.provider, tc.subject, got)
		}
	}
	for _, raw := range []string{"GitHub:42", "github:42:extra", "unknown:42", "github:", ":42", "github:42 "} {
		if _, _, err := ParsePrincipal(raw); err == nil {
			t.Fatalf("ParsePrincipal accepted non-canonical %q", raw)
		}
	}
	u := UserIdentity{Provider: ProviderDiscord, Subject: "777", Handle: "renamed"}
	p, err := u.Principal()
	if err != nil || p != "discord:777" {
		t.Fatalf("UserIdentity.Principal = %q, %v", p, err)
	}
	u.Handle = "new-name"
	p2, _ := u.Principal()
	if p2 != p {
		t.Fatal("principal changed with display handle")
	}
}

func TestGoogleHandleIndependentOfSessionKeyRotation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-rotate"})
		case "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"sub": "google-sub-777", "name": "Real Name", "picture": "https://example.com/p.png"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	keyA := []byte("session-key-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	keyB := []byte("session-key-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	identityKey := []byte("identity-hmac-key-independent-0123456789abcdef")

	providers := map[string]ProviderConfig{
		ProviderGoogle: {
			ClientID: "cid", ClientSecret: "sec", RedirectURL: "https://cast.example/auth/google/callback",
			AuthURL: srv.URL + "/auth", TokenURL: srv.URL + "/token", UserInfoURL: srv.URL + "/userinfo",
		},
	}
	mA, err := NewManager(Config{SessionSecret: keyA, IdentitySecret: identityKey, HTTPClient: srv.Client(), Providers: providers})
	if err != nil {
		t.Fatal(err)
	}
	loginA := func(m *Manager) (*UserIdentity, *http.Cookie) {
		t.Helper()
		redirect, sc, err := m.StartLogin(ProviderGoogle, true)
		if err != nil {
			t.Fatal(err)
		}
		state := mustQuery(t, redirect).Get("state")
		id, sessionCookie, err := m.HandleCallback(context.Background(), ProviderGoogle, "code-1", state, sc, true)
		if err != nil {
			t.Fatalf("HandleCallback: %v", err)
		}
		return id, sessionCookie
	}
	idA, cookieA := loginA(mA)

	mB, err := NewManager(Config{SessionSecret: keyB, IdentitySecret: identityKey, HTTPClient: srv.Client(), Providers: providers})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://cast.example/auth/me", nil)
	req.AddCookie(cookieA)
	if _, ok := mB.VerifySession(req); ok {
		t.Fatal("rotated session secret must reject old session cookie")
	}
	idB, _ := loginA(mB)
	if idA.Handle != idB.Handle || idB.Handle != mB.googleHandle("google-sub-777") {
		t.Fatalf("Google handle changed across session key rotation: %s -> %s", idA.Handle, idB.Handle)
	}
	if idB.Subject != "google-sub-777" {
		t.Fatalf("unexpected subject %q", idB.Subject)
	}

	// Without an independent identity key (explicit dev fallback), rotation renames.
	mC, err := NewManager(Config{SessionSecret: keyB, HTTPClient: srv.Client(), Providers: providers})
	if err != nil {
		t.Fatal(err)
	}
	idC, _ := loginA(mC)
	if idC.Handle == idA.Handle {
		t.Fatal("session-secret fallback should be distinguishable from independent-key mode")
	}
}

func mustQuery(t *testing.T, rawURL string) url.Values {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func TestExchangeConcurrencyBoundAndRelease(t *testing.T) {
	var tokenCalls atomic.Int32
	started := make(chan struct{}, 16)
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls.Add(1)
			started <- struct{}{}
			<-release
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-concurrent"})
		case "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 42, "login": "concurrent-user"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m, err := NewManager(Config{
		SessionSecret:          []byte("0123456789abcdef0123456789abcdef"),
		MaxConcurrentExchanges: 2,
		HTTPClient:             srv.Client(),
		Providers: map[string]ProviderConfig{
			ProviderGitHub: {
				ClientID: "id", ClientSecret: "sec", RedirectURL: "https://cast.example/auth/github/callback",
				AuthURL: srv.URL + "/authorize", TokenURL: srv.URL + "/token", UserInfoURL: srv.URL + "/userinfo",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	type flow struct {
		state string
		c     *http.Cookie
	}
	newFlow := func() flow {
		raw, c, err := m.StartLogin(ProviderGitHub, false)
		if err != nil {
			t.Fatal(err)
		}
		return flow{state: mustQuery(t, raw).Get("state"), c: c}
	}
	flows := []flow{newFlow(), newFlow(), newFlow()}

	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func(f flow) {
			_, _, err := m.HandleCallback(context.Background(), ProviderGitHub, "code", f.state, f.c, false)
			errs <- err
		}(flows[i])
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("two exchanges did not start concurrently")
		}
	}

	done := make(chan error, 1)
	go func() {
		_, _, err := m.HandleCallback(context.Background(), ProviderGitHub, "code", flows[2].state, flows[2].c, false)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrExchangeBusy) {
			t.Fatalf("third exchange error = %v, want ErrExchangeBusy", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("saturated exchange did not refuse promptly")
	}
	if got := tokenCalls.Load(); got != 2 {
		t.Fatalf("token calls while saturated = %d, want 2 (rejected request must not contact provider)", got)
	}

	releaseOnce.Do(func() { close(release) })
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("first exchange failed after release: %v", err)
		}
	}
	// Slots are released: a subsequent flow can exchange.
	f4 := newFlow()
	if _, _, err := m.HandleCallback(context.Background(), ProviderGitHub, "code", f4.state, f4.c, false); err != nil {
		t.Fatalf("exchange after release failed: %v", err)
	}
}

func TestStateCookieMatchAndNegativePaths(t *testing.T) {
	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-x"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "octo"})
	}))
	defer srv.Close()

	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	m, err := NewManager(Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		Now:           func() time.Time { return now },
		HTTPClient:    srv.Client(),
		Providers: map[string]ProviderConfig{
			ProviderGitHub:  {ClientID: "id", ClientSecret: "sec", RedirectURL: "https://cast.example/cb", AuthURL: srv.URL + "/a", TokenURL: srv.URL + "/token", UserInfoURL: srv.URL + "/u"},
			ProviderDiscord: {ClientID: "id", ClientSecret: "sec", RedirectURL: "https://cast.example/cb", AuthURL: srv.URL + "/a", TokenURL: srv.URL + "/token", UserInfoURL: srv.URL + "/u"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, sc, err := m.StartLoginWithReturnTo(ProviderGitHub, true, "/pair?code=ABC-234")
	if err != nil {
		t.Fatal(err)
	}
	state := mustQuery(t, raw).Get("state")
	if rt, ok := m.MatchStateCookie(ProviderGitHub, state, sc); !ok || rt != "/pair?code=ABC-234" {
		t.Fatalf("MatchStateCookie = %q, %v", rt, ok)
	}
	if _, ok := m.MatchStateCookie(ProviderDiscord, state, sc); ok {
		t.Fatal("cross-provider MatchStateCookie succeeded")
	}
	if _, ok := m.MatchStateCookie(ProviderGitHub, "wrong-state", sc); ok {
		t.Fatal("wrong state MatchStateCookie succeeded")
	}
	// One-byte MAC tamper on state cookie.
	tampered := *sc
	last := tampered.Value[len(tampered.Value)-1]
	if last == 'A' {
		last = 'B'
	} else {
		last = 'A'
	}
	tampered.Value = tampered.Value[:len(tampered.Value)-1] + string(last)
	if _, ok := m.MatchStateCookie(ProviderGitHub, state, &tampered); ok {
		t.Fatal("tampered state cookie accepted")
	}
	if _, _, err := m.HandleCallback(context.Background(), ProviderGitHub, "code", state, &tampered, true); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("tampered HandleCallback err = %v", err)
	}
	// Cross-enabled-provider callback path mismatch.
	if _, _, err := m.HandleCallback(context.Background(), ProviderDiscord, "code", state, sc, true); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("cross-provider HandleCallback err = %v", err)
	}

	// Exact expiry second fails closed.
	now = time.Unix(scMaxAgeExp(t, m, sc.Value), 0)
	if _, ok := m.MatchStateCookie(ProviderGitHub, state, sc); ok {
		t.Fatal("MatchStateCookie accepted expired state")
	}
	if _, _, err := m.HandleCallback(context.Background(), ProviderGitHub, "code", state, sc, true); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expired HandleCallback err = %v", err)
	}
	if tokenCalls.Load() != 0 {
		t.Fatalf("invalid state flows reached token endpoint %d times", tokenCalls.Load())
	}

	// Unsafe or oversized return paths are not bound into state.
	_, sc2, err := m.StartLoginWithReturnTo(ProviderGitHub, true, "https://evil.example/phish")
	if err != nil {
		t.Fatal(err)
	}
	if rt, _ := m.MatchStateCookie(ProviderGitHub, mustStateOfCookie(t, m, sc2.Value), sc2); rt != "" {
		t.Fatalf("unsafe return_to bound into state: %q", rt)
	}
	_, sc3, _ := m.StartLoginWithReturnTo(ProviderGitHub, true, "/"+strings.Repeat("a", 2100))
	if _, ok := m.MatchStateCookie(ProviderGitHub, mustStateOfCookie(t, m, sc3.Value), sc3); !ok {
		t.Fatal("state cookie itself should remain valid")
	}
}

func scMaxAgeExp(t *testing.T, m *Manager, token string) int64 {
	t.Helper()
	var sp oauthStatePayload
	if err := m.verifyJSON(token, &sp); err != nil {
		t.Fatal(err)
	}
	return sp.Exp
}

func mustStateOfCookie(t *testing.T, m *Manager, token string) string {
	t.Helper()
	var sp oauthStatePayload
	if err := m.verifyJSON(token, &sp); err != nil {
		t.Fatal(err)
	}
	return sp.State
}

func TestManagerProviderAndEndpointValidation(t *testing.T) {
	base := Config{SessionSecret: []byte("0123456789abcdef0123456789abcdef")}
	for _, tc := range []map[string]ProviderConfig{
		{"gitlab": {ClientID: "id", ClientSecret: "sec"}},
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", TokenURL: "http://tokens.example/token"}},
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", TokenURL: "https://user:pw@tokens.example/token"}},
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", UserInfoURL: "javascript:alert(1)"}},
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", RedirectURL: "//evil.example/cb"}},
	} {
		cfg := base
		cfg.Providers = tc
		if _, err := NewManager(cfg); err == nil {
			t.Fatalf("NewManager accepted invalid config %+v", tc)
		}
	}
	// Loopback http overrides are allowed for local tests/self-host dev.
	m, err := NewManager(Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		Providers: map[string]ProviderConfig{
			ProviderGitHub: {ClientID: "id", ClientSecret: "sec", AuthURL: "http://localhost:9999/a", TokenURL: "http://127.0.0.1:9999/t", UserInfoURL: "http://[::1]:9999/u"},
		},
	})
	if err != nil || len(m.EnabledProviders()) != 1 {
		t.Fatalf("loopback http endpoints rejected: %v", err)
	}
}

func TestRevocationFileNullCorruptAndStartupPrune(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	for name, body := range map[string]string{"null": "null", "array": "[]", "number": "7", "broken": "{not-json"} {
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewManager(Config{SessionSecret: []byte("0123456789abcdef0123456789abcdef"), RevocationFile: path, Now: clock}); err == nil {
			t.Fatalf("revocation file %s (%q) did not fail closed", name, body)
		}
	}

	path := filepath.Join(dir, "prune.json")
	initial := `{"expired-hash":` + jsonInt(now.Add(-time.Hour).Unix()) + `,"live-hash":` + jsonInt(now.Add(time.Hour).Unix()) + `}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(Config{SessionSecret: []byte("0123456789abcdef0123456789abcdef"), RevocationFile: path, Now: clock})
	if err != nil {
		t.Fatalf("valid map with expired entries must load: %v", err)
	}
	// Issue a session, revoke it, and confirm save persists pruned + new entries with 0600 mode.
	c, err := m.IssueSessionCookie(UserIdentity{Provider: ProviderGitHub, Subject: "99", Handle: "x"}, false)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://hub/auth/logout", nil)
	r.AddCookie(c)
	if err := m.RevokeSession(r); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]int64
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if _, ok := saved["expired-hash"]; ok {
		t.Fatal("expired entry survived save after startup pruning")
	}
	if _, ok := saved["live-hash"]; !ok || len(saved) != 2 {
		t.Fatalf("unexpected saved revocation entries: %v", saved)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("revocation file mode = %v, err = %v", info, err)
	}
	// Fresh Manager reload rejects the revoked cookie.
	m2, err := NewManager(Config{SessionSecret: []byte("0123456789abcdef0123456789abcdef"), RevocationFile: path, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m2.VerifySession(r); ok {
		t.Fatal("reloaded Manager accepted revoked session")
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
