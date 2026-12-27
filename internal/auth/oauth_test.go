package auth

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func testSecret() []byte {
	return []byte("0123456789abcdef0123456789abcdef")
}

func TestEnabledProviders(t *testing.T) {
	m, err := NewManager(Config{
		SessionSecret: testSecret(),
		Providers: map[string]ProviderConfig{
			ProviderGitHub:  {ClientID: "gh-id", ClientSecret: "gh-secret"},
			ProviderGoogle:  {ClientID: "g-id", ClientSecret: "g-secret"},
			ProviderDiscord: {ClientID: "", ClientSecret: "d-secret"}, // incomplete -> disabled
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	got := m.EnabledProviders()
	want := []string{ProviderGoogle, ProviderGitHub}
	if !slices.Equal(got, want) {
		t.Fatalf("EnabledProviders = %v, want %v", got, want)
	}

	// Empty providers -> dev-mode graceful fallback
	emptyMgr, err := NewManager(Config{SessionSecret: testSecret()})
	if err != nil {
		t.Fatalf("NewManager(empty): %v", err)
	}
	if len(emptyMgr.EnabledProviders()) != 0 {
		t.Fatalf("expected 0 enabled providers, got %v", emptyMgr.EnabledProviders())
	}
}

func TestOAuthFlow_AllProviders(t *testing.T) {
	cases := []struct {
		name            string
		provider        string
		userInfoJSON    string
		wantSubject     string
		wantHandle      string
		wantDisplayName string
		wantAvatarURL   string
	}{
		{
			name:            "Google",
			provider:        ProviderGoogle,
			userInfoJSON:    `{"sub":"google-123","name":"Zach Dev","email":"zach@example.com","picture":"https://example.com/z.png"}`,
			wantSubject:     "google-123",
			wantHandle:      (&Manager{secret: testSecret()}).googleHandle("google-123"), // not from name or email
			wantDisplayName: "Zach Dev",
			wantAvatarURL:   "https://example.com/z.png",
		},
		{
			name:            "Discord",
			provider:        ProviderDiscord,
			userInfoJSON:    `{"id":"99887766","username":"arcanis","global_name":"Arcanis the Wise","avatar":"abc123"}`,
			wantSubject:     "99887766",
			wantHandle:      "arcanis",
			wantDisplayName: "Arcanis the Wise",
			wantAvatarURL:   "https://cdn.discordapp.com/avatars/99887766/abc123.png",
		},
		{
			name:            "GitHub",
			provider:        ProviderGitHub,
			userInfoJSON:    `{"id":424242,"login":"darkpawns-dev","name":"Dark Pawns Dev","avatar_url":"https://avatars.githubusercontent.com/u/424242"}`,
			wantSubject:     "424242",
			wantHandle:      "darkpawns-dev",
			wantDisplayName: "Dark Pawns Dev",
			wantAvatarURL:   "https://avatars.githubusercontent.com/u/424242",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var capturedChallenge string
			var verifiedPKCE bool

			mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					if err := r.ParseForm(); err != nil {
						http.Error(w, "bad form", http.StatusBadRequest)
						return
					}
					if r.FormValue("code") != "auth-code-xyz" {
						http.Error(w, "bad code", http.StatusBadRequest)
						return
					}
					verifier := r.FormValue("code_verifier")
					if verifier == "" || pkceChallengeS256(verifier) != capturedChallenge {
						http.Error(w, "pkce mismatch", http.StatusBadRequest)
						return
					}
					verifiedPKCE = true
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]string{
						"access_token": "tok-" + tc.provider,
						"token_type":   "Bearer",
					})
				case "/userinfo":
					if r.Header.Get("Authorization") != "Bearer tok-"+tc.provider {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(tc.userInfoJSON))
				default:
					http.NotFound(w, r)
				}
			}))
			defer mockServer.Close()

			now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
			mgr, err := NewManager(Config{
				SessionSecret: testSecret(),
				HTTPClient:    mockServer.Client(),
				Now:           func() time.Time { return now },
				Providers: map[string]ProviderConfig{
					tc.provider: {
						ClientID:     "cid-" + tc.provider,
						ClientSecret: "csec-" + tc.provider,
						RedirectURL:  "https://mudcast.org/auth/callback/" + tc.provider,
						AuthURL:      mockServer.URL + "/authorize",
						TokenURL:     mockServer.URL + "/token",
						UserInfoURL:  mockServer.URL + "/userinfo",
					},
				},
			})
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}

			redirectURL, stateCookie, err := mgr.StartLogin(tc.provider, true)
			if err != nil {
				t.Fatalf("StartLogin: %v", err)
			}
			if !stateCookie.HttpOnly || !stateCookie.Secure || stateCookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("unexpected state cookie flags: %+v", stateCookie)
			}

			parsed, err := url.Parse(redirectURL)
			if err != nil {
				t.Fatalf("parse redirectURL: %v", err)
			}
			q := parsed.Query()
			if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
				t.Fatalf("missing PKCE S256 params: %v", q)
			}
			capturedChallenge = q.Get("code_challenge")
			state := q.Get("state")

			identity, sessionCookie, err := mgr.HandleCallback(
				context.Background(),
				tc.provider,
				"auth-code-xyz",
				state,
				stateCookie,
				true,
			)
			if err != nil {
				t.Fatalf("HandleCallback: %v", err)
			}
			if !verifiedPKCE {
				t.Fatalf("PKCE verifier was not validated at token endpoint")
			}

			if identity.Provider != tc.provider ||
				identity.Subject != tc.wantSubject ||
				identity.Handle != tc.wantHandle ||
				identity.DisplayName != tc.wantDisplayName ||
				identity.AvatarURL != tc.wantAvatarURL {
				t.Fatalf("identity mismatch:\ngot:  %+v\nwant: provider=%s subject=%s handle=%s display=%s avatar=%s",
					identity, tc.provider, tc.wantSubject, tc.wantHandle, tc.wantDisplayName, tc.wantAvatarURL)
			}

			if sessionCookie.Name != SessionCookieName || !sessionCookie.HttpOnly || !sessionCookie.Secure {
				t.Fatalf("unexpected session cookie: %+v", sessionCookie)
			}

			req := httptest.NewRequest(http.MethodGet, "https://mudcast.org/v1/me", nil)
			req.AddCookie(sessionCookie)
			verifiedUser, ok := mgr.VerifySession(req)
			if !ok || verifiedUser == nil || verifiedUser.Subject != tc.wantSubject || verifiedUser.Handle != tc.wantHandle {
				t.Fatalf("VerifySession failed: ok=%v user=%+v", ok, verifiedUser)
			}
		})
	}
}

func TestVerifySession_TamperAndExpiration(t *testing.T) {
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	mgr, err := NewManager(Config{
		SessionSecret: testSecret(),
		SessionTTL:    24 * time.Hour,
		Now:           func() time.Time { return clock() },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	cookie, err := mgr.IssueSessionCookie(UserIdentity{
		Provider:    ProviderGitHub,
		Subject:     "42",
		Handle:      "zach",
		DisplayName: "Zach",
	}, true)
	if err != nil {
		t.Fatalf("IssueSessionCookie: %v", err)
	}

	// Valid at issuance
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookie)
	if _, ok := mgr.VerifySession(req); !ok {
		t.Fatalf("expected valid session")
	}

	// Tampered payload
	parts := strings.Split(cookie.Value, ".")
	tamperedPayload := &http.Cookie{
		Name:  SessionCookieName,
		Value: "A" + parts[0][1:] + "." + parts[1],
	}
	reqTampered := httptest.NewRequest(http.MethodGet, "/", nil)
	reqTampered.AddCookie(tamperedPayload)
	if _, ok := mgr.VerifySession(reqTampered); ok {
		t.Fatalf("expected tampered payload cookie to be rejected")
	}

	// Tampered signature
	tamperedSig := &http.Cookie{
		Name:  SessionCookieName,
		Value: parts[0] + ".invalid-sig",
	}
	reqBadSig := httptest.NewRequest(http.MethodGet, "/", nil)
	reqBadSig.AddCookie(tamperedSig)
	if _, ok := mgr.VerifySession(reqBadSig); ok {
		t.Fatalf("expected tampered signature cookie to be rejected")
	}

	// Wrong secret manager
	otherMgr, _ := NewManager(Config{
		SessionSecret: []byte("ffffffffffffffffffffffffffffffff"),
		Now:           func() time.Time { return clock() },
	})
	if _, ok := otherMgr.VerifySession(req); ok {
		t.Fatalf("expected session signed with different secret to be rejected")
	}

	// Expired session (after 24h TTL)
	clock = func() time.Time { return now.Add(24*time.Hour + time.Second) }
	if _, ok := mgr.VerifySession(req); ok {
		t.Fatalf("expected expired session to be rejected")
	}
}

func TestHandleCallback_InvalidState(t *testing.T) {
	mgr, err := NewManager(Config{
		SessionSecret: testSecret(),
		Providers: map[string]ProviderConfig{
			ProviderGitHub: {ClientID: "id", ClientSecret: "sec"},
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	_, stateCookie, err := mgr.StartLogin(ProviderGitHub, false)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if stateCookie.Secure {
		t.Fatalf("expected Secure=false when isHTTPS=false and SecureCookies=false")
	}

	// Mismatched state query param
	_, _, err = mgr.HandleCallback(context.Background(), ProviderGitHub, "code", "wrong-state", stateCookie, false)
	if !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState, got: %v", err)
	}

	// Missing state cookie
	_, _, err = mgr.HandleCallback(context.Background(), ProviderGitHub, "code", "any", nil, false)
	if !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState for nil cookie, got: %v", err)
	}

	// Disabled provider
	_, _, err = mgr.HandleCallback(context.Background(), ProviderGoogle, "code", "any", stateCookie, false)
	if !errors.Is(err, ErrProviderNotEnabled) {
		t.Fatalf("expected ErrProviderNotEnabled, got: %v", err)
	}
}

func TestIsHTTPS(t *testing.T) {
	plain := httptest.NewRequest(http.MethodGet, "http://mudcast.org/", nil)
	if IsHTTPS(plain) {
		t.Fatalf("expected plain HTTP request to return false")
	}

	proxied := httptest.NewRequest(http.MethodGet, "http://mudcast.org/", nil)
	proxied.Header.Set("X-Forwarded-Proto", "https")
	if !IsHTTPS(proxied) {
		t.Fatalf("expected X-Forwarded-Proto: https to return true")
	}

	directTLS := httptest.NewRequest(http.MethodGet, "https://mudcast.org/", nil)
	directTLS.TLS = &tls.ConnectionState{}
	if !IsHTTPS(directTLS) {
		t.Fatalf("expected TLS request to return true")
	}
}
