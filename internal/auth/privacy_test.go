package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"testing"
)

func TestGooglePrivacy(t *testing.T) {
	m, err := NewManager(Config{SessionSecret: testSecret(), Providers: map[string]ProviderConfig{
		ProviderGoogle: {ClientID: "id", ClientSecret: "sec"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := m.StartLogin(ProviderGoogle, true)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Query().Get("scope") != "openid" {
		t.Fatalf("unexpected scope: %v (err=%v)", u.Query().Get("scope"), err)
	}

	// A session from an earlier release must not keep publishing its old handle.
	// Legacy cookie signed with an old handle and email display name.
	cValue, err := m.signJSON(sessionPayload{
		User: UserIdentity{
			Provider: ProviderGoogle, Subject: "google-123",
			Handle: "jane_doe", DisplayName: "jane@example.com", AvatarURL: "https://example.com/jane.png",
		},
		Exp: m.now().Add(DefaultSessionTTL).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Cookie{Name: SessionCookieName, Value: cValue}
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(c)
	got, ok := m.VerifySession(r)
	want := m.googleHandle("google-123")
	if !ok || got.Handle != want || got.DisplayName != "" || got.AvatarURL != "" {
		t.Fatalf("legacy session not rewritten minimally: %+v", got)
	}
	if !regexp.MustCompile(`^google_[0-9a-f]{24}$`).MatchString(want) {
		t.Fatalf("unexpected handle shape: %q", want)
	}
	if m.googleHandle("google-456") == want {
		t.Fatal("distinct subjects share a handle")
	}
	other := &Manager{secret: []byte("ffffffffffffffffffffffffffffffff")}
	if other.googleHandle("google-123") == want {
		t.Fatal("handle does not depend on the secret")
	}
}

func TestOAuthClientRefusesRedirects(t *testing.T) {
	followed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	client := srv.Client()
	m, err := NewManager(Config{SessionSecret: testSecret(), HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.exchangeCode(context.Background(), ProviderConfig{TokenURL: srv.URL + "/token"}, "code", "verifier")
	if !errors.Is(err, ErrTokenExchange) || followed {
		t.Fatalf("redirect followed=%v err=%v", followed, err)
	}
	if client.CheckRedirect != nil {
		t.Fatal("caller's client was modified")
	}
}

func TestDiscordEmptyUsernameRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"1","username":""}`))
	}))
	defer srv.Close()
	m, err := NewManager(Config{SessionSecret: testSecret()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.fetchUserIdentity(context.Background(), ProviderDiscord, ProviderConfig{UserInfoURL: srv.URL}, "tok")
	if !errors.Is(err, ErrUserInfoFetch) {
		t.Fatalf("expected rejection, got %v", err)
	}
}
