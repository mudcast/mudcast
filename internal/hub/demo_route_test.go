package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeWebIndex(t *testing.T, body string) string {
	t.Helper()
	web := t.TempDir()
	if err := os.WriteFile(filepath.Join(web, "index.html"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return web
}

func serveDemoTarget(t *testing.T, handler http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// The staged app shell carries the #app mount point the app requires.
const demoAppShell = `<!doctype html><html><body><div id="app"></div></body></html>`

// A stand-in for the source-only legacy viewer in web/: a player page with no
// #app mount, which would auto-join a live stream if served at /demo.
const demoLegacyShell = `<!doctype html><html><body><mudcast-player id="player"></mudcast-player><script>player.loadStream("x", location.origin)</script></body></html>`

func TestDemoRoute(t *testing.T) {
	handler := (&Hub{webDir: writeWebIndex(t, demoAppShell)}).Handler()
	serve := func(method, target string) *httptest.ResponseRecorder {
		return serveDemoTarget(t, handler, method, target)
	}

	// Canonical /demo and the legacy /?demo=1 alias both serve the app shell,
	// whatever campaign parameters a shared link carries.
	for _, target := range []string{
		"/demo", "/demo?a=1", "/demo?utm_source=discord",
		"/?demo=1", "/?demo=1&utm_source=discord", "/?fbclid=1&demo=1",
	} {
		rec := serve(http.MethodGet, target)
		if rec.Code != http.StatusOK || rec.Body.String() != demoAppShell {
			t.Errorf("GET %s = %d %q", target, rec.Code, rec.Body.String())
		}
	}
	if rec := serve(http.MethodHead, "/demo"); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD /demo = %d, %d body bytes", rec.Code, rec.Body.Len())
	}
	for from, to := range map[string]string{"/demo/": "/demo", "/demo/?a=1&b=2": "/demo?a=1&b=2"} {
		rec := serve(http.MethodGet, from)
		if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != to {
			t.Errorf("GET %s = %d %q, want 308 %q", from, rec.Code, rec.Header().Get("Location"), to)
		}
	}
	for _, target := range []string{"/demo/missing", "/demoted"} {
		if rec := serve(http.MethodGet, target); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
	// The root itself is unchanged: the app, not the hub, picks the view.
	for _, target := range []string{"/", "/?stream=synth", "/?demo=0"} {
		if rec := serve(http.MethodGet, target); rec.Code != http.StatusOK || rec.Body.String() != demoAppShell {
			t.Errorf("GET %s = %d %q, want app shell", target, rec.Code, rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	(&Hub{}).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demo", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /demo without a web dir = %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	(&Hub{}).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?demo=1", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /?demo=1 without a web dir = %d, want 404", rec.Code)
	}
}

// On a source-only web dir, neither demo URL may present the legacy viewer:
// it would auto-join a real stream. Both serve a script-free fallback that
// says how to build the site, and the viewer keeps working at / itself.
func TestDemoRouteSourceOnlyFallback(t *testing.T) {
	handler := (&Hub{webDir: writeWebIndex(t, demoLegacyShell)}).Handler()
	serve := func(method, target string) *httptest.ResponseRecorder {
		return serveDemoTarget(t, handler, method, target)
	}

	for _, target := range []string{
		"/demo", "/demo?utm_source=discord", "/demo?stream=synth",
		"/?demo=1", "/?demo=1&utm_source=discord", "/?fbclid=1&demo=1", "/?demo=1&stream=synth",
	} {
		rec := serve(http.MethodGet, target)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200 fallback", target, rec.Code)
			continue
		}
		if !strings.Contains(body, "Build the site") || !strings.Contains(body, "make site") {
			t.Errorf("GET %s fallback does not say how to build the site: %q", target, body)
		}
		for _, banned := range []string{"<script", "mudcast-player", "loadStream", "/v1/watch", demoLegacyShell} {
			if strings.Contains(body, banned) {
				t.Errorf("GET %s fallback contains %q; it must be unable to connect to a stream", target, banned)
			}
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s content-type = %q, want text/html", target, ct)
		}
	}
	if rec := serve(http.MethodHead, "/demo"); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD /demo (source-only) = %d, %d body bytes", rec.Code, rec.Body.Len())
	}
	if rec := serve(http.MethodGet, "/demo/"); rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/demo" {
		t.Errorf("GET /demo/ (source-only) = %d %q, want 308 /demo", rec.Code, rec.Header().Get("Location"))
	}

	// The legacy viewer itself is untouched at the root, including an
	// explicit stream link and a non-demo root visit.
	for _, target := range []string{"/", "/?stream=synth", "/?demo=0", "/?utm_source=x"} {
		if rec := serve(http.MethodGet, target); rec.Code != http.StatusOK || rec.Body.String() != demoLegacyShell {
			t.Errorf("GET %s = %d %q, want legacy viewer", target, rec.Code, rec.Body.String())
		}
	}
}
