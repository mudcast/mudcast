package main

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudcast/mudcast/internal/hub"
)

func TestOperatorBlockLogsRedactPrincipalTargets(t *testing.T) {
	h := hub.New(hub.Config{})
	mux := operatorMux(t.TempDir(), h, &serverCounters{}, false, true)

	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(old) })

	const target = "principal:github:555666777"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/blocks/broadcaster/"+target+"?by=zach", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("block status = %d body=%s", rec.Code, rec.Body.String())
	}
	// Operator response on the private socket still carries the stored record.
	if !strings.Contains(rec.Body.String(), target) {
		t.Fatalf("operator block response missing stored target: %s", rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodDelete, "/blocks/broadcaster/"+target+"?by=zach", nil))
	if rec2.Code != http.StatusNoContent {
		t.Fatalf("unblock status = %d", rec2.Code)
	}

	out := logs.String()
	if strings.Contains(out, "555666777") || strings.Contains(out, "github:") {
		t.Fatalf("application log leaked provider subject: %s", out)
	}
	if !strings.Contains(out, "operator: blocked broadcaster principal:") || !strings.Contains(out, "operator: unblocked broadcaster principal:") {
		t.Fatalf("redacted operator audit entries missing: %s", out)
	}
}

func TestPrivateMetricsAndPrincipalsNotPublicAndNoAccessLog(t *testing.T) {
	h := hub.New(hub.Config{})
	for _, path := range []string{"/debug/metrics", "/principals"} {
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s exposed on public handler: status %d", path, w.Code)
		}
	}
	srv := newHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	// No access-log middleware or custom logger; stdlib ErrorLog stays nil.
	if srv.ErrorLog != nil {
		t.Fatal("unexpected custom server ErrorLog")
	}
}

func TestBuildAuthManagerUsesMinimalDefaultScopes(t *testing.T) {
	t.Setenv("MUDCAST_GOOGLE_CLIENT_ID", "gid")
	t.Setenv("MUDCAST_GOOGLE_CLIENT_SECRET", "gsec")
	t.Setenv("MUDCAST_GITHUB_CLIENT_ID", "ghid")
	t.Setenv("MUDCAST_GITHUB_CLIENT_SECRET", "ghsec")
	t.Setenv("MUDCAST_SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MUDCAST_IDENTITY_SECRET", "abcdef0123456789abcdef0123456789")

	m, err := buildAuthManager("https://mudcast.example", filepath.Join(t.TempDir(), "revoked.json"))
	if err != nil || m == nil {
		t.Fatalf("buildAuthManager = %v, %v", m, err)
	}
	gRaw, _, err := m.StartLogin("google", true)
	if err != nil {
		t.Fatal(err)
	}
	gu, _ := url.Parse(gRaw)
	if got := gu.Query().Get("scope"); got != "openid" {
		t.Fatalf("hosted Google scope = %q, want openid", got)
	}
	ghRaw, _, err := m.StartLogin("github", true)
	if err != nil {
		t.Fatal(err)
	}
	ghu, _ := url.Parse(ghRaw)
	if ghu.Query().Has("scope") {
		t.Fatalf("hosted GitHub scope should be omitted, got %q", ghu.Query().Get("scope"))
	}
}
