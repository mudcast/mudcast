package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Ember regression coverage for Kimi's defensive auth fixes (see
// KIMI-LOCAL.md and REVIEW-LOCAL.md LB-1/F-1/F-6). Tests only: no
// production behaviour is defined here.

// Identity separation/stability boundaries that Kimi's table did not pin:
// the exact length bound, the printable-range edges, and the distinction
// between CanonicalPrincipal (normalising) and ParsePrincipal (strict).
func TestEmberPrincipalBoundaries(t *testing.T) {
	at128 := strings.Repeat("a", MaxPrincipalSubjectLen)
	if _, err := CanonicalPrincipal(ProviderGitHub, at128); err != nil {
		t.Fatalf("128-byte subject must be accepted: %v", err)
	}
	for _, bad := range []string{
		strings.Repeat("a", MaxPrincipalSubjectLen+1),
		"tab\tsubject",
		"del\x7fsubject",
		"ünïcode",
		" leadingspace",
		"trailingspace ",
	} {
		if _, err := CanonicalPrincipal(ProviderGitHub, bad); err == nil {
			t.Fatalf("CanonicalPrincipal accepted subject %q", bad)
		}
	}
	// Punctuation inside the printable range (except ':') is accepted: real
	// provider subjects are numeric, but the helper's contract is the range.
	if p, err := CanonicalPrincipal(ProviderDiscord, "a_b-c.d@e!f~g"); err != nil || p != "discord:a_b-c.d@e!f~g" {
		t.Fatalf("punctuation subject = %q, %v", p, err)
	}
	// CanonicalPrincipal normalises provider case/space; ParsePrincipal must
	// refuse those non-canonical spellings instead of re-keying an account.
	canon, err := CanonicalPrincipal(" GitHub ", "42")
	if err != nil || canon != "github:42" {
		t.Fatalf("CanonicalPrincipal normalisation = %q, %v", canon, err)
	}
	for _, raw := range []string{" github:42", "github:42 ", "GITHUB:42", "github :42"} {
		if _, _, err := ParsePrincipal(raw); err == nil {
			t.Fatalf("ParsePrincipal accepted non-canonical %q", raw)
		}
	}
	// The same numeric subject under different providers is a different
	// account principal (the cross-provider collision LB-1 was about).
	a, _ := CanonicalPrincipal(ProviderGitHub, "42")
	b, _ := CanonicalPrincipal(ProviderDiscord, "42")
	if a == b {
		t.Fatal("github:42 and discord:42 collapsed to one principal")
	}
}

// IssueSessionCookie must refuse identities that cannot form a canonical
// principal, and VerifySession must refuse a (forged-with-the-key) cookie
// carrying one: a session that cannot be keyed for blocks/quotas must never
// authenticate.
func TestEmberSessionRejectsNonCanonicalPrincipal(t *testing.T) {
	m, err := NewManager(Config{SessionSecret: []byte("0123456789abcdef0123456789abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]UserIdentity{
		"unknown provider": {Provider: "gitlab", Subject: "1", Handle: "x"},
		"space in subject": {Provider: ProviderGitHub, Subject: "a b", Handle: "x"},
		"colon in subject": {Provider: ProviderGitHub, Subject: "a:b", Handle: "x"},
		"empty subject":    {Provider: ProviderGitHub, Subject: "", Handle: "x"},
		"empty provider":   {Provider: "", Subject: "1", Handle: "x"},
	} {
		if _, err := m.IssueSessionCookie(id, false); err == nil {
			t.Fatalf("%s: IssueSessionCookie accepted %+v", name, id)
		}
	}
	// Hand-signed payload bypassing IssueSessionCookie's guard: VerifySession
	// is the second line and must still refuse it.
	signed, err := m.signJSON(sessionPayload{
		ID:  "jti-forged-principal",
		Exp: time.Now().Add(time.Hour).Unix(),
		User: UserIdentity{
			Provider: ProviderGitHub, Subject: "bad subject", Handle: "x",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://hub/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: signed})
	if _, ok := m.VerifySession(req); ok {
		t.Fatal("VerifySession accepted session with non-canonical principal")
	}
}

// The Google public handle is keyed by IdentitySecret: rotating the
// identity key renames the handle (documented), but the canonical
// principal for the same provider subject never changes under either
// rotation. This pins the distinction operators rely on: principal blocks
// survive both rotations even though handle labels may not.
func TestEmberGooglePrincipalStableAcrossIdentityKeyRotation(t *testing.T) {
	providers := map[string]ProviderConfig{
		ProviderGoogle: {ClientID: "id", ClientSecret: "sec"},
	}
	mk := func(sessionKey, identityKey string) *Manager {
		m, err := NewManager(Config{
			SessionSecret: []byte(sessionKey), IdentitySecret: []byte(identityKey),
			Providers: providers,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m1 := mk("session-key-one-0123456789abcdef0123", "identity-key-one-0123456789abcdef")
	m2 := mk("session-key-one-0123456789abcdef0123", "identity-key-two-0123456789abcdef")
	login := func(m *Manager) *UserIdentity {
		c, err := m.IssueSessionCookie(UserIdentity{Provider: ProviderGoogle, Subject: "sub-777"}, true)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "https://cast.example/auth/me", nil)
		req.AddCookie(c)
		u, ok := m.VerifySession(req)
		if !ok {
			t.Fatal("VerifySession rejected freshly issued cookie")
		}
		return u
	}
	u1, u2 := login(m1), login(m2)
	if u1.Handle == u2.Handle {
		t.Fatal("identity-key rotation should rename the Google handle (documented cutover behaviour)")
	}
	if u1.Handle == "" || u2.Handle == "" {
		t.Fatal("Google handle must be recomputed on verify, not left empty")
	}
	p1, err1 := u1.Principal()
	p2, err2 := u2.Principal()
	if err1 != nil || err2 != nil || p1 != "google:sub-777" || p2 != p1 {
		t.Fatalf("principal across identity rotation = %q/%q (%v/%v)", p1, p2, err1, err2)
	}
}

// F-1 deploy compatibility: a state cookie minted before the ReturnTo
// field existed (no "rt" in the signed payload) must still match and land
// on "/", not strand users mid-login at rollout.
func TestEmberPreUpgradeStateCookieWithoutReturnToStillMatches(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	m, err := NewManager(Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		Now:           func() time.Time { return now },
		Providers: map[string]ProviderConfig{
			ProviderGitHub: {ClientID: "id", ClientSecret: "sec"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Signed payload in the pre-upgrade shape: no rt key at all.
	signed, err := m.signJSON(oauthStatePayload{
		Provider: ProviderGitHub, State: "legacy-state", CodeVerifier: "verifier",
		Exp: now.Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: StateCookieName, Value: signed}
	rt, ok := m.MatchStateCookie(ProviderGitHub, "legacy-state", cookie)
	if !ok || rt != "" {
		t.Fatalf("pre-upgrade state cookie match = %q, %v; want \"\", true", rt, ok)
	}
}

// F-6 endpoint validation edges beyond Kimi's table: userinfo/relative
// AuthURL and userinfo RedirectURL are refused at construction, while
// ordinary https provider URLs (the production defaults' shape) construct.
func TestEmberManagerEndpointValidationEdges(t *testing.T) {
	base := Config{SessionSecret: []byte("0123456789abcdef0123456789abcdef")}
	bad := []map[string]ProviderConfig{
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", AuthURL: "https://user:pw@auth.example/authorize"}},
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", AuthURL: "/relative/authorize"}},
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", RedirectURL: "https://user:pw@cast.example/cb"}},
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", UserInfoURL: "http://userinfo.example/u"}},
		{ProviderGitHub: {ClientID: "id", ClientSecret: "sec", TokenURL: "ftp://tokens.example/token"}},
	}
	for i, provs := range bad {
		cfg := base
		cfg.Providers = provs
		if _, err := NewManager(cfg); err == nil {
			t.Fatalf("case %d: NewManager accepted %+v", i, provs)
		}
	}
	good := base
	good.Providers = map[string]ProviderConfig{
		ProviderGitHub: {
			ClientID: "id", ClientSecret: "sec",
			AuthURL: "https://github.example/login", TokenURL: "https://github.example/token",
			UserInfoURL: "https://api.example/user", RedirectURL: "https://cast.example/auth/github/callback",
		},
	}
	if _, err := NewManager(good); err != nil {
		t.Fatalf("ordinary https endpoints rejected: %v", err)
	}
}
