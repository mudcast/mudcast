package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// corsRoutes is every concrete route registered in Handler (http.go),
// plus the conditional /packages/ and / static mounts and the /@{handle}
// redirect wrapper. public is the isPublicCORSRequest verdict for the
// path: wildcard CORS may appear only when public is true AND the method
// is GET, HEAD, or OPTIONS. Q4-03/Q4-04: route x method coverage.
type corsRoute struct {
	path   string
	public bool
}

var corsRoutes = []corsRoute{
	// Public reads: wildcard CORS for GET/HEAD/OPTIONS only.
	{"/v1/streams", true},
	{"/v1/streams/corsprobe/clip.mcast", true},
	{"/v1/watch/corsprobe", true},
	{"/packages/core/index.js", true},
	{"/packages/player/mudcast-player.js", true},
	// Same-origin / authenticated / credential-bearing: never wildcard.
	{"/v1/ingest", false},
	{"/v1/ingest/batch", false},
	{"/v1/ingest/stats", false},
	{"/v1/streams/corsprobe/clips", false},
	{"/v1/muds", false},
	{"/v1/muds/corsprobe/badge.svg", false},
	{"/v1/muds/verify", false},
	{"/v1/clips", false},
	{"/v1/clips/corsprobe/card.svg", false},
	{"/v1/clips/corsprobe/card.png", false},
	{"/v1/clips/corsprobe.mcast", false},
	{"/clip/corsprobe", false},
	{"/live/corsprobe", false},
	{"/m/corsprobe", false},
	{"/@corsprobe", false},
	{"/v1/device/code", false},
	{"/v1/device/token", false},
	{"/v1/device/lookup?code=corsprobe", false},
	{"/v1/device/approve", false},
	{"/v1/device/revoke", false},
	{"/pair", false},
	{"/auth/me", false},
	{"/auth/github/login", false},
	{"/auth/github/callback", false},
	{"/auth/logout", false},
	{"/", false},
}

var corsMethods = []string{
	http.MethodGet,
	http.MethodHead,
	http.MethodOptions,
	http.MethodPost,
	http.MethodPut,
	http.MethodPatch,
	http.MethodDelete,
}

func corsTestServer(t *testing.T) (*httptest.Server, *http.Client) {
	t.Helper()
	webDir := t.TempDir()
	for name, body := range map[string]string{
		"index.html": "<!doctype html><title>corsprobe</title>",
		"pair.html":  "<!doctype html><title>pair</title>",
	} {
		if err := os.WriteFile(filepath.Join(webDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pkgDir := t.TempDir()
	for _, rel := range []string{"core/index.js", "player/mudcast-player.js"} {
		p := filepath.Join(pkgDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("// corsprobe\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := New(Config{WebDir: webDir, PackagesDir: pkgDir})
	srv := httptest.NewServer(h.Handler())
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	t.Cleanup(srv.Close)
	return srv, client
}

func doCORSProbe(t *testing.T, srv *httptest.Server, client *http.Client, method, path string) *http.Response {
	t.Helper()
	var body io.Reader
	if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch {
		body = strings.NewReader(`{}`)
	}
	req, err := http.NewRequest(method, srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	// A hostile cross-origin is the point of the probe: public routes
	// still answer "*", every other route must answer nothing.
	req.Header.Set("Origin", "https://evil.example")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp
}

// TestCORSRouteByMethodCoverage asserts, over the real HTTP handler,
// that Access-Control-Allow-Origin: * (with its Allow-Methods /
// Allow-Headers companions) appears exactly on the public,
// GET/HEAD/OPTIONS combinations of the isPublicCORSRequest allow-list
// in http.go, and on no other route or method — including
// /v1/device/revoke, /v1/device/approve, /v1/device/lookup,
// /auth/logout, and /v1/clips/{id}/card.png.
func TestCORSRouteByMethodCoverage(t *testing.T) {
	srv, client := corsTestServer(t)
	for _, route := range corsRoutes {
		for _, method := range corsMethods {
			t.Run(method+" "+route.path, func(t *testing.T) {
				resp := doCORSProbe(t, srv, client, method, route.path)
				wantPublic := route.public &&
					(method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions)
				acao := resp.Header.Get("Access-Control-Allow-Origin")
				acam := resp.Header.Get("Access-Control-Allow-Methods")
				acah := resp.Header.Get("Access-Control-Allow-Headers")
				if wantPublic {
					if acao != "*" || acam != "GET, OPTIONS" || acah != "Content-Type, Authorization" {
						t.Fatalf("%s %s: CORS = %q/%q/%q, want */GET, OPTIONS/Content-Type, Authorization (status %d)",
							method, route.path, acao, acam, acah, resp.StatusCode)
					}
					if method == http.MethodOptions && resp.StatusCode != http.StatusNoContent {
						t.Fatalf("OPTIONS %s: status = %d, want 204 preflight short-circuit", route.path, resp.StatusCode)
					}
				} else {
					if acao != "" || acam != "" || acah != "" {
						t.Fatalf("%s %s: unexpected CORS %q/%q/%q (status %d), want no CORS headers",
							method, route.path, acao, acam, acah, resp.StatusCode)
					}
					if method == http.MethodOptions && resp.StatusCode == http.StatusNoContent {
						t.Fatalf("OPTIONS %s: 204, but only public preflights are short-circuited", route.path)
					}
				}
			})
		}
	}
}

// TestCORSDeviceRevokeNeverWildcard pins the same-origin revoke
// attempts that reach the handler itself: cross-origin and
// unauthenticated same-origin POSTs still carry no CORS headers.
func TestCORSDeviceRevokeNeverWildcard(t *testing.T) {
	srv, client := corsTestServer(t)
	cases := []struct {
		name   string
		origin string
		bearer string
		want   int
	}{
		{"cross-origin", "https://evil.example", "", http.StatusForbidden},
		{"same-origin no bearer", srv.URL, "", http.StatusUnauthorized},
		{"same-origin unknown bearer", srv.URL, "mc_ingest_" + strings.Repeat("0", 64), http.StatusUnauthorized},
	}
	for _, tc := range cases {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/device/revoke", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Content-Type", "application/json")
		if tc.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+tc.bearer)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%s: status = %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("%s: revoke granted CORS %q", tc.name, got)
		}
	}
}

// TestIsPublicCORSRequestBoundaries pins the prefix/suffix/method
// edges of the allow-list that the route table cannot express with a
// registered route alone.
func TestIsPublicCORSRequestBoundaries(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/v1/streams", true},
		{http.MethodHead, "/v1/streams", true},
		{http.MethodOptions, "/v1/streams", true},
		{http.MethodPost, "/v1/streams", false},
		{http.MethodPut, "/v1/streams", false},
		{http.MethodDelete, "/v1/watch/x", false},
		{http.MethodGet, "/v1/streams/", false},
		{http.MethodGet, "/v1/streams/x/clips", false},
		{http.MethodGet, "/v1/streams/x/clip.mcast", true},
		{http.MethodGet, "/v1/streams/x/clip.mcast/extra", false},
		{http.MethodGet, "/v1/streams/x/clip.mcast.evil", false},
		{http.MethodOptions, "/v1/streams/x/clip.mcast", true},
		{http.MethodGet, "/v1/watch/x", true},
		{http.MethodGet, "/v1/watch/", true},
		{http.MethodGet, "/v1/watch", false},
		{http.MethodGet, "/packages/core/index.js", true},
		{http.MethodOptions, "/packages/anything.js", true},
		{http.MethodPost, "/packages/core/index.js", false},
		{http.MethodGet, "/packages", false},
		{http.MethodGet, "/v1/ingest", false},
		{http.MethodOptions, "/v1/ingest", false},
		{http.MethodGet, "/v1/ingest/stats", false},
		{http.MethodGet, "/v1/ingest/batch", false},
		{http.MethodGet, "/v1/device/lookup", false},
		{http.MethodPost, "/v1/device/approve", false},
		{http.MethodPost, "/v1/device/revoke", false},
		{http.MethodOptions, "/v1/device/revoke", false},
		{http.MethodGet, "/v1/clips/x/card.png", false},
		{http.MethodGet, "/v1/clips/x/card.svg", false},
		{http.MethodGet, "/v1/clips/x.mcast", false},
		{http.MethodGet, "/v1/muds", false},
		{http.MethodGet, "/auth/me", false},
		{http.MethodPost, "/auth/logout", false},
		{http.MethodOptions, "/auth/logout", false},
		{http.MethodGet, "/v1/Streams", false},
		{http.MethodGet, "/@someone", false},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(tc.method, "http://hub.example"+tc.path, nil)
		if got := isPublicCORSRequest(r); got != tc.want {
			t.Fatalf("isPublicCORSRequest(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

var muxPatternRE = regexp.MustCompile(`HandleFunc\("(GET|POST) ([^"]+)"`)

// TestLLMSTxtMatchesMuxRoutes keeps the agent-facing endpoint table in
// apps/docs/public/llms.txt in sync with the routes registered in
// http.go: every HandleFunc pattern must appear in llms.txt together
// with its registered method, the conditional mounts (/packages/, /,
// /@{handle}) must be documented, and the stale aggregate auth row and
// theme list must not return.
func TestLLMSTxtMatchesMuxRoutes(t *testing.T) {
	src, err := os.ReadFile("http.go")
	if err != nil {
		t.Fatal(err)
	}
	llmsBytes, err := os.ReadFile(filepath.Join("..", "..", "apps", "docs", "public", "llms.txt"))
	if err != nil {
		t.Fatal(err)
	}
	llms := string(llmsBytes)
	lines := strings.Split(llms, "\n")
	matches := muxPatternRE.FindAllStringSubmatch(string(src), -1)
	if len(matches) == 0 {
		t.Fatal("no mux patterns found in http.go")
	}
	// Every registered route must be listed in llms.txt with its method.
	for _, m := range matches {
		method, pattern := m[1], m[2]
		found := false
		for _, line := range lines {
			if strings.Contains(line, pattern) && strings.Contains(line, method) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("llms.txt omits %s %s (registered in http.go)", method, pattern)
		}
	}
	// Conditional mounts and the /@{handle} wrapper are not HandleFunc
	// registrations; they still need documentation.
	for _, want := range []string{"/packages/", "/@{handle}"} {
		if !strings.Contains(llms, want) {
			t.Fatalf("llms.txt omits conditional mount %s", want)
		}
	}
	// Stale claims from Q4-04 must not return.
	for _, stale := range []string{"| /auth/*", "theme (dark | paperback | high-contrast)"} {
		if strings.Contains(llms, stale) {
			t.Fatalf("llms.txt still contains stale text %q", stale)
		}
	}
	if !strings.Contains(llms, "light") || !strings.Contains(llms, "/v1/device/revoke") {
		t.Fatal("llms.txt must list the light theme and POST /v1/device/revoke")
	}
}
