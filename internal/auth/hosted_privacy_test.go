package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHostedMinimalOAuthScopes(t *testing.T) {
	m, err := NewManager(Config{
		SessionSecret: testSecret(),
		Providers: map[string]ProviderConfig{
			ProviderGoogle:  {ClientID: "id", ClientSecret: "sec"},
			ProviderDiscord: {ClientID: "id", ClientSecret: "sec"},
			ProviderGitHub:  {ClientID: "id", ClientSecret: "sec"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for provider, wantScope := range map[string]string{
		ProviderGoogle:  "openid",
		ProviderDiscord: "identify",
		ProviderGitHub:  "", // no scope param: public id/login only
	} {
		raw, _, err := m.StartLogin(provider, true)
		if err != nil {
			t.Fatalf("%s StartLogin: %v", provider, err)
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if provider == ProviderGitHub {
			if q.Has("scope") {
				t.Fatalf("GitHub scope param should be omitted for public-only login, got %q", q.Get("scope"))
			}
			continue
		}
		if got := q.Get("scope"); got != wantScope || strings.Contains(got, "email") {
			t.Fatalf("%s scope = %q, want %q (no email/profile scope)", provider, got, wantScope)
		}
	}

	// Explicit operator override still works when supported.
	custom, err := NewManager(Config{
		SessionSecret: testSecret(),
		Providers: map[string]ProviderConfig{
			ProviderGitHub: {ClientID: "id", ClientSecret: "sec", Scopes: []string{"read:user"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := custom.StartLogin(ProviderGitHub, true)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	if got := u.Query().Get("scope"); got != "read:user" {
		t.Fatalf("custom GitHub scope = %q", got)
	}
}

func TestProviderProfileDataNotCaptured(t *testing.T) {
	cases := []struct {
		provider   string
		userInfo   string
		wantSub    string
		wantHandle string // "" for Google (pseudonym checked separately)
	}{
		{
			ProviderGoogle,
			`{"sub":"google-sub-9","name":"Jane Realname","given_name":"Jane","email":"jane@example.com","picture":"https://lh3.googleusercontent.com/a/jane"}`,
			"google-sub-9", "",
		},
		{
			ProviderDiscord,
			`{"id":"99887766","username":"handle_user","global_name":"Real Person","avatar":"deadbeef","email":"disc@example.com"}`,
			"99887766", "handle_user",
		},
		{
			ProviderGitHub,
			`{"id":424242,"login":"gh-handle","name":"Real Person","avatar_url":"https://avatars.githubusercontent.com/u/424242","email":"gh@example.com"}`,
			"424242", "gh-handle",
		},
	}
	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok", "token_type": "Bearer"})
				case "/userinfo":
					_, _ = w.Write([]byte(tc.userInfo))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
			m, err := NewManager(Config{
				SessionSecret: testSecret(),
				HTTPClient:    srv.Client(),
				Now:           func() time.Time { return now },
				Providers: map[string]ProviderConfig{
					tc.provider: {
						ClientID: "id", ClientSecret: "sec", RedirectURL: "https://hub.example/cb",
						AuthURL: srv.URL + "/auth", TokenURL: srv.URL + "/token", UserInfoURL: srv.URL + "/userinfo",
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			_, stateCookie, err := m.StartLogin(tc.provider, true)
			if err != nil {
				t.Fatal(err)
			}
			// Extract state from cookie by verifying it.
			var sp oauthStatePayload
			if err := m.verifyJSON(stateCookie.Value, &sp); err != nil {
				t.Fatal(err)
			}
			id, sessionCookie, err := m.HandleCallback(context.Background(), tc.provider, "code", sp.State, stateCookie, true)
			if err != nil {
				t.Fatalf("HandleCallback: %v", err)
			}
			wantHandle := tc.wantHandle
			if tc.provider == ProviderGoogle {
				wantHandle = m.googleHandle(tc.wantSub)
			}
			if id.Subject != tc.wantSub || id.Handle != wantHandle || id.DisplayName != "" || id.AvatarURL != "" {
				t.Fatalf("identity captured extra profile data: %+v", id)
			}
			p, err := id.Principal()
			if err != nil || p != tc.provider+":"+tc.wantSub {
				t.Fatalf("Principal = %q, %v", p, err)
			}

			// Decoded session cookie must carry only minimal fields.
			var payload sessionPayload
			if err := m.verifyJSON(sessionCookie.Value, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.User.DisplayName != "" || payload.User.AvatarURL != "" || payload.User.Handle != wantHandle {
				t.Fatalf("session cookie retained profile fields: %+v", payload.User)
			}
			rawPayload, _ := decodeRawSegment(sessionCookie.Value)
			for _, leaked := range []string{"example.com", "lh3.googleusercontent.com", "avatars.githubusercontent.com", "Real Person", "Jane"} {
				if strings.Contains(string(rawPayload), leaked) {
					t.Fatalf("cookie payload leaked %q: %s", leaked, rawPayload)
				}
			}
			if !sessionCookie.HttpOnly || !sessionCookie.Secure || sessionCookie.MaxAge != int((24*time.Hour).Seconds()) {
				t.Fatalf("unexpected session cookie attributes: %+v", sessionCookie)
			}

			req := httptest.NewRequest(http.MethodGet, "https://hub.example/", nil)
			req.AddCookie(sessionCookie)
			got, ok := m.VerifySession(req)
			if !ok || got.Subject != tc.wantSub || got.Handle != wantHandle || got.DisplayName != "" || got.AvatarURL != "" {
				t.Fatalf("VerifySession = %+v ok=%v", got, ok)
			}
			gotP, err := got.Principal()
			if err != nil || gotP != p {
				t.Fatalf("verified principal = %q, %v; want %q", gotP, err, p)
			}
		})
	}
}

func decodeRawSegment(token string) ([]byte, error) {
	dot := strings.IndexByte(token, '.')
	return base64.RawURLEncoding.DecodeString(token[:dot])
}

func TestSubjectStableAcrossPublicHandleChange(t *testing.T) {
	logins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok"})
		case "/userinfo":
			logins++
			// Same immutable numeric GitHub id, renamed public login on second login.
			if logins == 1 {
				_, _ = w.Write([]byte(`{"id":424242,"login":"old-login","name":"First"}`))
			} else {
				_, _ = w.Write([]byte(`{"id":424242,"login":"new-login","name":"Second"}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m, err := NewManager(Config{
		SessionSecret: testSecret(), HTTPClient: srv.Client(),
		Providers: map[string]ProviderConfig{
			ProviderGitHub: {ClientID: "id", ClientSecret: "sec", RedirectURL: "https://hub.example/cb",
				AuthURL: srv.URL + "/auth", TokenURL: srv.URL + "/token", UserInfoURL: srv.URL + "/userinfo"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	login := func() (*UserIdentity, string) {
		_, sc, err := m.StartLogin(ProviderGitHub, true)
		if err != nil {
			t.Fatal(err)
		}
		var sp oauthStatePayload
		if err := m.verifyJSON(sc.Value, &sp); err != nil {
			t.Fatal(err)
		}
		id, _, err := m.HandleCallback(context.Background(), ProviderGitHub, "c", sp.State, sc, true)
		if err != nil {
			t.Fatal(err)
		}
		p, err := id.Principal()
		if err != nil {
			t.Fatal(err)
		}
		return id, p
	}
	id1, p1 := login()
	id2, p2 := login()
	if id1.Handle != "old-login" || id2.Handle != "new-login" {
		t.Fatalf("unexpected handles: %q, %q", id1.Handle, id2.Handle)
	}
	if p1 != "github:424242" || p2 != p1 || id1.Subject != id2.Subject {
		t.Fatalf("principal changed across handle rename: %q -> %q", p1, p2)
	}
}
