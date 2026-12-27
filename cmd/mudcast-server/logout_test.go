package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudcast/mudcast/internal/auth"
	"github.com/mudcast/mudcast/internal/hub"
)

func TestLogoutRevokesCopiedCookie(t *testing.T) {
	for _, broken := range []bool{false, true} {
		file := filepath.Join(t.TempDir(), "revoked.json")
		if broken {
			file = filepath.Join(t.TempDir(), "missing", "revoked.json")
		}
		m, err := auth.NewManager(auth.Config{SessionSecret: []byte(strings.Repeat("k", 32)), RevocationFile: file})
		if err != nil {
			t.Fatal(err)
		}
		cookie, err := m.IssueSessionCookie(auth.UserIdentity{Provider: "github", Subject: "1"}, false)
		if err != nil {
			t.Fatal(err)
		}
		handler := revokeOnLogout(m, hub.New(hub.Config{Auth: m}).Handler())
		logout := func(origin string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "http://cast.example/auth/logout", nil)
			r.Header.Set("Origin", origin)
			r.AddCookie(cookie)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			return w
		}
		valid := func() bool {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.AddCookie(cookie)
			_, ok := m.VerifySession(r)
			return ok
		}

		if w := logout("http://evil.example"); w.Code != http.StatusForbidden || !valid() {
			t.Fatalf("cross-origin logout: %d valid=%v", w.Code, valid())
		}
		w := logout("http://cast.example")
		want, cookies := http.StatusOK, 1
		if broken {
			want, cookies = http.StatusInternalServerError, 0
		}
		if w.Code != want || len(w.Result().Cookies()) != cookies || valid() {
			t.Fatalf("broken=%v: %d cookies=%d valid=%v", broken, w.Code, len(w.Result().Cookies()), valid())
		}
	}
}
