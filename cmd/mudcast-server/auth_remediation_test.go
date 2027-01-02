package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mudcast/mudcast/internal/auth"
	"github.com/mudcast/mudcast/internal/hub"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestProductionSecretMatrixGoAndShellParity(t *testing.T) {
	const (
		sess = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
		idn  = "afe51e4c3867d6509a722fde62d251b6a31b4aaa8082cd9bc3d178da97fbda89"
	)
	shellPath := filepath.Join("..", "..", "scripts", "preflight-env.sh")
	if _, err := os.Stat(shellPath); err != nil {
		t.Skipf("preflight script not found: %v", err)
	}

	cases := []struct {
		name           string
		session, ident string
		wantOK         bool
	}{
		{"both strong independent", sess, idn, true},
		{"empty session", "", idn, false},
		{"31-byte session", sess[:31], idn, false},
		{"uniform session", strings.Repeat("x", 32), idn, false},
		{"period-2 session", strings.Repeat("ab", 16), idn, false},
		{"period-8 session", strings.Repeat("abcd1234", 4), idn, false},
		{"exact example", exampleSecret, idn, false},
		{"mixed-case changeme", "ChangeMe_" + sess[:20], idn, false},
		{"padded password", "9f-password-" + sess[:20], idn, false},
		{"empty identity", sess, "", false},
		{"short identity", sess, idn[:20], false},
		{"uniform identity", sess, strings.Repeat("y", 32), false},
		{"exact example identity", sess, exampleSecret, false},
		{"period-4 identity", sess, strings.Repeat("1234abcd", 4), false},
		{"identity equals session", sess, sess, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MUDCAST_SESSION_SECRET", tc.session)
			t.Setenv("MUDCAST_IDENTITY_SECRET", tc.ident)
			_, goErr := configureEdge(true, "127.0.0.1", "https://cast.example", true, false, 30)
			goOK := goErr == nil
			if goOK != tc.wantOK {
				t.Fatalf("configureEdge ok=%v (err=%v), want %v", goOK, goErr, tc.wantOK)
			}

			cmd := exec.Command("sh", shellPath)
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				"MUDCAST_SESSION_SECRET=" + tc.session,
				"MUDCAST_IDENTITY_SECRET=" + tc.ident,
				"MUDCAST_GITHUB_CLIENT_ID=synthetic-id",
				"MUDCAST_GITHUB_CLIENT_SECRET=synthetic-secret",
			}
			out, shErr := cmd.CombinedOutput()
			shOK := shErr == nil
			if shOK != goOK {
				t.Fatalf("shell/Go parity mismatch: shell ok=%v (%s), go ok=%v", shOK, strings.TrimSpace(string(out)), goOK)
			}
			if tc.session != "" && strings.Contains(string(out)+errString(goErr), tc.session) {
				t.Fatalf("secret value leaked in preflight output: %s", string(out))
			}
		})
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestPartialAndZeroOAuthPairsParity(t *testing.T) {
	const sess = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	const idn = "afe51e4c3867d6509a722fde62d251b6a31b4aaa8082cd9bc3d178da97fbda89"
	shellPath := filepath.Join("..", "..", "scripts", "preflight-env.sh")

	cases := []struct {
		name                     string
		ghID, ghSec, dcID, dcSec string
		wantOK                   bool
		wantNilManager           bool
	}{
		{"one complete pair", "id", "sec", "", "", true, false},
		{"two complete pairs", "id", "sec", "d-id", "d-sec", true, false},
		{"github id only", "id", "", "", "", false, false},
		{"github secret only", "", "sec", "", "", false, false},
		{"partial github plus complete discord still refused", "id", "", "d-id", "d-sec", false, false},
		{"zero pairs", "", "", "", "", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MUDCAST_SESSION_SECRET", sess)
			t.Setenv("MUDCAST_IDENTITY_SECRET", idn)
			t.Setenv("MUDCAST_GITHUB_CLIENT_ID", tc.ghID)
			t.Setenv("MUDCAST_GITHUB_CLIENT_SECRET", tc.ghSec)
			t.Setenv("MUDCAST_DISCORD_CLIENT_ID", tc.dcID)
			t.Setenv("MUDCAST_DISCORD_CLIENT_SECRET", tc.dcSec)
			t.Setenv("MUDCAST_GOOGLE_CLIENT_ID", "")
			t.Setenv("MUDCAST_GOOGLE_CLIENT_SECRET", "")

			mgr, goErr := buildAuthManager("https://cast.example", "")
			if tc.wantOK {
				if goErr != nil || mgr == nil {
					t.Fatalf("buildAuthManager failed for valid case: %v", goErr)
				}
			} else if tc.wantNilManager {
				if goErr != nil || mgr != nil {
					t.Fatalf("zero pairs: mgr=%v err=%v, want nil manager (main refuses in production)", mgr, goErr)
				}
			} else if goErr == nil {
				t.Fatal("partial OAuth pair accepted by buildAuthManager")
			}

			cmd := exec.Command("sh", shellPath)
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				"MUDCAST_SESSION_SECRET=" + sess,
				"MUDCAST_IDENTITY_SECRET=" + idn,
				"MUDCAST_GITHUB_CLIENT_ID=" + tc.ghID,
				"MUDCAST_GITHUB_CLIENT_SECRET=" + tc.ghSec,
				"MUDCAST_DISCORD_CLIENT_ID=" + tc.dcID,
				"MUDCAST_DISCORD_CLIENT_SECRET=" + tc.dcSec,
			}
			out, shErr := cmd.CombinedOutput()
			if (shErr == nil) != tc.wantOK {
				t.Fatalf("shell preflight verdict mismatch: rc_err=%v out=%s", shErr, string(out))
			}
		})
	}
}

func TestBuildAuthManagerIndependentIdentitySecret(t *testing.T) {
	t.Setenv("MUDCAST_GITHUB_CLIENT_ID", "")
	t.Setenv("MUDCAST_GITHUB_CLIENT_SECRET", "")
	t.Setenv("MUDCAST_GOOGLE_CLIENT_ID", "gid")
	t.Setenv("MUDCAST_GOOGLE_CLIENT_SECRET", "gsec")
	t.Setenv("MUDCAST_DISCORD_CLIENT_ID", "")
	t.Setenv("MUDCAST_DISCORD_CLIENT_SECRET", "")

	t.Setenv("MUDCAST_SESSION_SECRET", "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08")
	t.Setenv("MUDCAST_IDENTITY_SECRET", "afe51e4c3867d6509a722fde62d251b6a31b4aaa8082cd9bc3d178da97fbda89")
	mA, err := buildAuthManager("https://cast.example", "")
	if err != nil || mA == nil {
		t.Fatalf("mA: %v", err)
	}
	cookieA, err := mA.IssueSessionCookie(auth.UserIdentity{Provider: auth.ProviderGoogle, Subject: "12345", Handle: "stale"}, true)
	if err != nil {
		t.Fatal(err)
	}

	// Rotate session secret, keep identity secret.
	t.Setenv("MUDCAST_SESSION_SECRET", "3f8a91c04e2b7d6a51f0c3e9b8a742d6c5e1f09a8b7c6d5e4f3a2b1c0d9e8f7a6b")
	mB, err := buildAuthManager("https://cast.example", "")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://cast.example/auth/me", nil)
	req.AddCookie(cookieA)
	if _, ok := mB.VerifySession(req); ok {
		t.Fatal("old session cookie accepted after session secret rotation")
	}
	// Handle for same Google subject under new session secret must match what mA issues for same subject.
	cookieB, err := mB.IssueSessionCookie(auth.UserIdentity{Provider: auth.ProviderGoogle, Subject: "12345"}, true)
	if err != nil {
		t.Fatal(err)
	}
	reqB := httptest.NewRequest(http.MethodGet, "https://cast.example/auth/me", nil)
	reqB.AddCookie(cookieB)
	uB, okB := mB.VerifySession(reqB)
	cookieA2, _ := mA.IssueSessionCookie(auth.UserIdentity{Provider: auth.ProviderGoogle, Subject: "12345"}, true)
	reqA := httptest.NewRequest(http.MethodGet, "https://cast.example/auth/me", nil)
	reqA.AddCookie(cookieA2)
	uA, okA := mA.VerifySession(reqA)
	if !okA || !okB || uA.Handle != uB.Handle {
		t.Fatalf("Google handle not stable across session key rotation: %v %v", uA, uB)
	}
}

func TestEdgeWrapAuthRateLimitTrustedProxyAndNoStore(t *testing.T) {
	t.Setenv("MUDCAST_SESSION_SECRET", edgeTestSessionSecret)
	t.Setenv("MUDCAST_IDENTITY_SECRET", edgeTestIdentitySecret)
	e, err := configureEdge(true, "127.0.0.1", "https://cast.example", true, false, 30)
	if err != nil {
		t.Fatal(err)
	}

	var tokenCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer provider.Close()

	mgr, err := auth.NewManager(auth.Config{
		SessionSecret: []byte(edgeTestSessionSecret),
		HTTPClient:    provider.Client(),
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {
				ClientID: "id", ClientSecret: "sec", RedirectURL: "https://cast.example/auth/github/callback",
				AuthURL: provider.URL + "/authorize", TokenURL: provider.URL + "/token", UserInfoURL: provider.URL + "/user",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(hub.Config{Auth: mgr})
	full := e.wrap(h.Handler())

	// Untrusted direct peers (spoofing XFF or not) fail 403 at edge before hub buckets.
	for i := 0; i < 25; i++ {
		r := httptest.NewRequest(http.MethodGet, "https://cast.example/auth/github/login", nil)
		r.RemoteAddr = "192.0.2.50:1234"
		r.Header.Set("X-Forwarded-For", "198.51.100.77")
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		full.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("untrusted peer status = %d, want 403", w.Code)
		}
	}

	doViaProxy := func(method, path, xff string, extra ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://cast.example"+path, nil)
		r.Host = "cast.example"
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("X-Forwarded-Proto", "https")
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		for i := 0; i+1 < len(extra); i += 2 {
			r.Header.Set(extra[i], extra[i+1])
		}
		w := httptest.NewRecorder()
		full.ServeHTTP(w, r)
		return w
	}

	// Comma-chain XFF from proxy is rejected 400 before reaching hub.
	badChain := doViaProxy(http.MethodGet, "/auth/github/login", "198.51.100.1, 198.51.100.2")
	if badChain.Code != http.StatusBadRequest {
		t.Fatalf("comma-chain XFF status = %d, want 400", badChain.Code)
	}

	// Real login through edge for client A gives state cookie + state param.
	loginW := doViaProxy(http.MethodGet, "/auth/github/login?return_to=/pair", "198.51.100.77")
	if loginW.Code != http.StatusFound {
		t.Fatalf("proxy login = %d", loginW.Code)
	}
	u, _ := url.Parse(loginW.Header().Get("Location"))
	state := u.Query().Get("state")
	var stateCookie *http.Cookie
	for _, c := range loginW.Result().Cookies() {
		if c.Name == auth.StateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("no state cookie through edge")
	}
	cbPath := "/auth/github/callback?code=bogus&state=" + url.QueryEscape(state)
	cookieHdr := auth.StateCookieName + "=" + stateCookie.Value
	for i := 0; i < 10; i++ {
		w := doViaProxy(http.MethodGet, cbPath, "198.51.100.77", "Cookie", cookieHdr)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("client A callback %d = %d, want 502", i, w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("callback headers wrong: %v", w.Header())
		}
	}
	w429 := doViaProxy(http.MethodGet, cbPath, "198.51.100.77", "Cookie", cookieHdr)
	if w429.Code != http.StatusTooManyRequests || w429.Header().Get("Retry-After") == "" || w429.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("client A burst+1 through edge = %d headers %v", w429.Code, w429.Header())
	}
	wOtherClient := doViaProxy(http.MethodGet, cbPath, "198.51.100.78", "Cookie", cookieHdr)
	if wOtherClient.Code != http.StatusBadGateway {
		t.Fatalf("client B behind same proxy starved = %d, want 502", wOtherClient.Code)
	}
	if tokenCalls.Load() != 11 {
		t.Fatalf("token server calls = %d, want 11 (429s never reached provider)", tokenCalls.Load())
	}
}

func TestHTTPLogoutPersistenceReloadAndRateLimitSemantics(t *testing.T) {
	dir := t.TempDir()
	revFile := filepath.Join(dir, "revoked-sessions.json")
	mgr, err := auth.NewManager(auth.Config{
		SessionSecret:  []byte(edgeTestSessionSecret),
		IdentitySecret: []byte(edgeTestIdentitySecret),
		RevocationFile: revFile,
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {ClientID: "id", ClientSecret: "sec"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mkCookie := func(sub string) *http.Cookie {
		c, err := mgr.IssueSessionCookie(auth.UserIdentity{Provider: auth.ProviderGitHub, Subject: sub, Handle: "u" + sub}, false)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	cookieA, cookieB, cookieC := mkCookie("1"), mkCookie("2"), mkCookie("3")

	h := hub.New(hub.Config{Auth: mgr})
	counters := &serverCounters{}
	srv := httptest.NewServer(revokeOnLogoutWithCounters(mgr, counters, h.Handler()))
	defer srv.Close()

	// Duplicate named cookies on one request: both distinct session payloads revoked.
	r, _ := http.NewRequest(http.MethodPost, srv.URL+"/auth/logout", nil)
	r.Header.Set("Origin", srv.URL)
	r.Header.Add("Cookie", cookieA.Name+"="+cookieA.Value)
	r.Header.Add("Cookie", cookieB.Name+"="+cookieB.Value)
	resp, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d", resp.StatusCode)
	}
	for name, c := range map[string]*http.Cookie{"A": cookieA, "B": cookieB} {
		req := httptest.NewRequest(http.MethodGet, "http://hub/", nil)
		req.AddCookie(c)
		if _, ok := mgr.VerifySession(req); ok {
			t.Fatalf("cookie %s still valid after logout", name)
		}
	}

	// Brand-new Manager from disk rejects revoked sessions and keeps unrevoked C.
	reloaded, err := auth.NewManager(auth.Config{
		SessionSecret:  []byte(edgeTestSessionSecret),
		RevocationFile: revFile,
		Providers:      map[string]auth.ProviderConfig{auth.ProviderGitHub: {ClientID: "id", ClientSecret: "sec"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		c  *http.Cookie
		ok bool
	}{"A": {cookieA, false}, "B": {cookieB, false}, "C": {cookieC, true}} {
		req := httptest.NewRequest(http.MethodGet, "http://hub/", nil)
		req.AddCookie(tc.c)
		if _, ok := reloaded.VerifySession(req); ok != tc.ok {
			t.Fatalf("reloaded manager cookie %s ok=%v, want %v", name, ok, tc.ok)
		}
	}

	// Exhaust logout per-IP budget with cookie-less same-origin POSTs: 429 must NOT revoke or write.
	for i := 0; i < 30; i++ {
		rr, _ := http.NewRequest(http.MethodPost, srv.URL+"/auth/logout", nil)
		rr.Header.Set("Origin", srv.URL)
		rresp, err := srv.Client().Do(rr)
		if err != nil {
			t.Fatal(err)
		}
		rresp.Body.Close()
	}
	cookieD := mkCookie("4")
	rd, _ := http.NewRequest(http.MethodPost, srv.URL+"/auth/logout", nil)
	rd.Header.Set("Origin", srv.URL)
	rd.AddCookie(cookieD)
	rdr, err := srv.Client().Do(rd)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, rdr.Body)
	rdr.Body.Close()
	if rdr.StatusCode != http.StatusTooManyRequests || rdr.Header.Get("Retry-After") == "" || rdr.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("rate-limited logout status=%d headers=%v", rdr.StatusCode, rdr.Header)
	}
	reqD := httptest.NewRequest(http.MethodGet, "http://hub/", nil)
	reqD.AddCookie(cookieD)
	if _, ok := mgr.VerifySession(reqD); !ok {
		t.Fatal("429 logout revoked the session cookie")
	}
	if counters.logoutPersistenceFailures.Load() != 0 {
		t.Fatal("429 logout attempted persistence")
	}

	// Failed revocation write keeps cookie (no Set-Cookie), returns 500 and increments private counter.
	badDir := filepath.Join(dir, "no-such-subdir")
	mgrBad, err := auth.NewManager(auth.Config{
		SessionSecret:  []byte(edgeTestSessionSecret),
		RevocationFile: filepath.Join(badDir, "rev.json"),
		Providers:      map[string]auth.ProviderConfig{auth.ProviderGitHub: {ClientID: "id", ClientSecret: "sec"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	hBad := hub.New(hub.Config{Auth: mgrBad})
	countersBad := &serverCounters{}
	srvBad := httptest.NewServer(revokeOnLogoutWithCounters(mgrBad, countersBad, hBad.Handler()))
	defer srvBad.Close()
	cE, _ := mgrBad.IssueSessionCookie(auth.UserIdentity{Provider: auth.ProviderGitHub, Subject: "9", Handle: "u9"}, false)
	rE, _ := http.NewRequest(http.MethodPost, srvBad.URL+"/auth/logout", nil)
	rE.Header.Set("Origin", srvBad.URL)
	rE.AddCookie(cE)
	respE, err := srvBad.Client().Do(rE)
	if err != nil {
		t.Fatal(err)
	}
	bodyE, _ := io.ReadAll(respE.Body)
	respE.Body.Close()
	if respE.StatusCode != http.StatusInternalServerError || len(respE.Header.Values("Set-Cookie")) != 0 || strings.Contains(string(bodyE), cE.Value) {
		t.Fatalf("write-failure logout status=%d set-cookie=%v", respE.StatusCode, respE.Header.Values("Set-Cookie"))
	}
	if countersBad.logoutPersistenceFailures.Load() != 1 {
		t.Fatalf("logout failure counter = %d, want 1", countersBad.logoutPersistenceFailures.Load())
	}

	// Private /debug/metrics includes auth counters and logout failures; /principals only on operator mux.
	mux := operatorMux(dir, hub.New(hub.Config{}), countersBad, false, true)
	mw := httptest.NewRecorder()
	mux.ServeHTTP(mw, httptest.NewRequest(http.MethodGet, "/debug/metrics", nil))
	if mw.Code != http.StatusOK || !bytes.Contains(mw.Body.Bytes(), []byte(`"logout_persistence_failures":1`)) {
		t.Fatalf("metrics auth counters missing: %d %s", mw.Code, mw.Body.String())
	}
	// Operator /principals returns canonical block target privately; public mux 404s both routes.
	pubW := httptest.NewRecorder()
	hBad.Handler().ServeHTTP(pubW, httptest.NewRequest(http.MethodGet, "/principals", nil))
	if pubW.Code != http.StatusNotFound {
		t.Fatalf("public /principals status = %d, want 404", pubW.Code)
	}
	// Seed a principal identity via pairing grant and verify operator endpoint serves block target.
	hOp := hub.New(hub.Config{})
	dc, err := hOp.Pairing().Create(mudcastDeviceReq(), "http://local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hOp.Pairing().ApproveWithPrincipal(dc.UserCode, "op-user", "github:555", "public"); err != nil {
		t.Fatal(err)
	}
	mux2 := operatorMux(dir, hOp, &serverCounters{}, false, true)
	pw := httptest.NewRecorder()
	mux2.ServeHTTP(pw, httptest.NewRequest(http.MethodGet, "/principals", nil))
	if pw.Code != http.StatusOK || pw.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(pw.Body.String(), `"block_target":"principal:github:555"`) ||
		!strings.Contains(pw.Body.String(), `"principal":"github:555"`) {
		t.Fatalf("operator /principals = %d %s", pw.Code, pw.Body.String())
	}
	pubW2 := httptest.NewRecorder()
	hOp.Handler().ServeHTTP(pubW2, httptest.NewRequest(http.MethodGet, "/principals", nil))
	if pubW2.Code != http.StatusNotFound {
		t.Fatalf("public /principals leaked: %d", pubW2.Code)
	}
}

func mudcastDeviceReq() mudcast.DeviceCodeRequest { return mudcast.DeviceCodeRequest{MUD: "test"} }

func TestEdgeWrapAuthAndDeviceRoutesAlwaysNoStoreNoCORS(t *testing.T) {
	t.Setenv("MUDCAST_SESSION_SECRET", edgeTestSessionSecret)
	t.Setenv("MUDCAST_IDENTITY_SECRET", edgeTestIdentitySecret)
	e, err := configureEdge(true, "127.0.0.1", "https://cast.example", true, false, 30)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(hub.Config{RequireAuth: true})
	full := e.wrap(h.Handler())
	routes := []struct{ method, path string }{
		{http.MethodGet, "/auth/me"},
		{http.MethodGet, "/auth/github/login"},
		{http.MethodGet, "/auth/github/callback?code=x&state=y"},
		{http.MethodGet, "/auth/unknown/login"},
		{http.MethodGet, "/auth/unknown/callback"},
		{http.MethodPost, "/auth/logout"},
		{http.MethodPost, "/v1/device/code"},
		{http.MethodPost, "/v1/device/token"},
		{http.MethodGet, "/v1/device/lookup?code=ABC234"},
		{http.MethodPost, "/v1/device/approve"},
		{http.MethodPost, "/v1/device/revoke"},
	}
	for _, rt := range routes {
		r := httptest.NewRequest(rt.method, "https://cast.example"+rt.path, strings.NewReader("{}"))
		r.Host = "cast.example"
		r.RemoteAddr = "127.0.0.1:50000"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", "198.51.100.200")
		w := httptest.NewRecorder()
		full.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s through edge: Cache-Control = %q", rt.method, rt.path, w.Header().Get("Cache-Control"))
		}
		if w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s %s through edge: wildcard ACAO leaked", rt.method, rt.path)
		}
	}
}
