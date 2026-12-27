package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withCookie(value string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: SessionCookieName, Value: value})
	return r
}

func TestRevokeSession(t *testing.T) {
	file := filepath.Join(t.TempDir(), "revoked.json")
	cfg := Config{SessionSecret: testSecret(), RevocationFile: file}
	m, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	id := UserIdentity{Provider: ProviderGitHub, Subject: "1", Handle: "h"}
	a, err := m.IssueSessionCookie(id, true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.IssueSessionCookie(id, true)
	if err != nil {
		t.Fatal(err)
	}
	if a.Value == b.Value {
		t.Fatal("two logins share one session")
	}
	if err := m.RevokeSession(withCookie(a.Value)); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, mgr := range []*Manager{m, restarted} {
		if _, ok := mgr.VerifySession(withCookie(a.Value)); ok {
			t.Fatal("revoked session accepted")
		}
		// No respelling of the signature may revive it.
		for _, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_" {
			if _, ok := mgr.VerifySession(withCookie(a.Value[:len(a.Value)-1] + string(c))); ok {
				t.Fatal("respelled signature accepted")
			}
		}
		if _, ok := mgr.VerifySession(withCookie(b.Value)); !ok {
			t.Fatal("other session revoked")
		}
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("revocation file: %v %v", info, err)
	}
	if err := os.WriteFile(file, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManager(cfg); err == nil {
		t.Fatal("corrupt revocation file ignored")
	}
}

func TestRevokeSessionWriteFailure(t *testing.T) {
	m, err := NewManager(Config{SessionSecret: testSecret(), RevocationFile: filepath.Join(t.TempDir(), "missing", "r.json")})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.IssueSessionCookie(UserIdentity{Provider: ProviderGitHub, Subject: "1"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // a retry must report the failure again
		if m.RevokeSession(withCookie(c.Value)) == nil {
			t.Fatal("write failure hidden")
		}
	}
	if _, ok := m.VerifySession(withCookie(c.Value)); ok {
		t.Fatal("session accepted after failed save")
	}
}

func TestAvatarValidation(t *testing.T) {
	bad := []string{
		"", "javascript:alert(1)", "data:image/png;base64,AA", "http://a.example/x.png",
		"//a.example/x.png", "/x.png", "https:x", "https://:443/x", "https://u:p@a.example/x",
		"https://a.example/" + strings.Repeat("a", maxAvatarURLBytes),
	}
	m, err := NewManager(Config{SessionSecret: testSecret()})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range bad {
		if got := sanitizeAvatarURL(v); got != "" {
			t.Errorf("accepted %.40q", v)
		}
		// Cookies signed by earlier releases are cleaned on read.
		signed, err := m.signJSON(sessionPayload{
			User: UserIdentity{Provider: ProviderGitHub, Subject: "1", AvatarURL: v},
			Exp:  m.now().Unix() + 60,
		})
		if err != nil {
			t.Fatal(err)
		}
		if u, ok := m.VerifySession(withCookie(signed)); !ok || u.AvatarURL != "" {
			t.Errorf("session kept %.40q", v)
		}
	}
	const good = "https://a.example/x.png?s=1"
	if sanitizeAvatarURL(good) != good {
		t.Error("valid avatar dropped")
	}

	for provider, body := range map[string]string{
		ProviderGoogle:  `{"sub":"1","picture":"javascript:alert(1)"}`,
		ProviderGitHub:  `{"id":1,"login":"a","avatar_url":"http://a.example/x"}`,
		ProviderDiscord: `{"id":"1","username":"a","avatar":"../../x?y"}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		id, err := m.fetchUserIdentity(context.Background(), provider, ProviderConfig{UserInfoURL: srv.URL}, "tok")
		srv.Close()
		if err != nil || id.AvatarURL != "" {
			t.Errorf("%s: %v %+v", provider, err, id)
		}
	}
}
