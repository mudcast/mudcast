package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ProviderGoogle  = "google"
	ProviderDiscord = "discord"
	ProviderGitHub  = "github"

	SessionCookieName = "mudcast_session"
	StateCookieName   = "mudcast_oauth_state"

	DefaultSessionTTL = 24 * time.Hour
	DefaultStateTTL   = 10 * time.Minute

	maxOAuthResponseBytes = 64 * 1024
)

var (
	ErrProviderNotEnabled = errors.New("auth: oauth provider not configured")
	ErrInvalidState       = errors.New("auth: invalid or expired oauth state")
	ErrMissingCode        = errors.New("auth: missing authorization code")
	ErrTokenExchange      = errors.New("auth: oauth token exchange failed")
	ErrUserInfoFetch      = errors.New("auth: oauth userinfo fetch failed")
)

var providerOrder = []string{ProviderGoogle, ProviderDiscord, ProviderGitHub}

// ProviderConfig configures a single OAuth2/OIDC identity provider.
type ProviderConfig struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string

	// Optional overrides (primarily for testing with httptest.NewServer).
	AuthURL     string
	TokenURL    string
	UserInfoURL string
	Scopes      []string
}

func (p ProviderConfig) enabled() bool {
	return strings.TrimSpace(p.ClientID) != "" && strings.TrimSpace(p.ClientSecret) != ""
}

// UserIdentity is the normalized broadcaster identity returned after OAuth login.
type UserIdentity struct {
	Provider    string `json:"provider"`
	Subject     string `json:"subject"`
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url,omitempty"`
}

// Config configures the OAuth2 + signed session cookie manager.
type Config struct {
	SessionSecret []byte
	SessionTTL    time.Duration
	StateTTL      time.Duration
	SecureCookies bool
	CookieDomain  string
	HTTPClient    *http.Client
	Providers     map[string]ProviderConfig
	Now           func() time.Time
	// RevocationFile persists logged-out sessions. Empty keeps them in memory
	// only, so they become valid again after a restart.
	RevocationFile string
}

// Manager handles OAuth2 PKCE login flows and HMAC-SHA256 signed session cookies.
type Manager struct {
	secret        []byte
	sessionTTL    time.Duration
	stateTTL      time.Duration
	secureCookies bool
	cookieDomain  string
	httpClient    *http.Client
	providers     map[string]ProviderConfig
	now           func() time.Time

	revocationFile string
	mu             sync.Mutex
	revoked        map[string]int64 // revocationKey -> session expiry
}

type oauthStatePayload struct {
	Provider     string `json:"p"`
	State        string `json:"s"`
	CodeVerifier string `json:"v"`
	Exp          int64  `json:"exp"`
}

type sessionPayload struct {
	ID   string       `json:"jti,omitempty"`
	User UserIdentity `json:"u"`
	Iat  int64        `json:"iat"`
	Exp  int64        `json:"exp"`
}

// NewManager constructs an auth Manager with validated defaults for Google, Discord, and GitHub.
func NewManager(cfg Config) (*Manager, error) {
	if len(cfg.SessionSecret) < 16 {
		return nil, errors.New("auth: session secret must be at least 16 bytes")
	}

	sessionTTL := cfg.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = DefaultSessionTTL
	}
	stateTTL := cfg.StateTTL
	if stateTTL <= 0 {
		stateTTL = DefaultStateTTL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	// Never follow redirects: a 307/308 would resend the client secret. Copy so
	// the caller's client is not modified.
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	secretCopy := make([]byte, len(cfg.SessionSecret))
	copy(secretCopy, cfg.SessionSecret)

	providers := make(map[string]ProviderConfig, len(cfg.Providers))
	for name, raw := range cfg.Providers {
		key := strings.ToLower(strings.TrimSpace(name))
		if !raw.enabled() {
			continue
		}
		providers[key] = applyProviderDefaults(key, raw)
	}

	m := &Manager{
		revocationFile: cfg.RevocationFile,
		revoked:        map[string]int64{},

		secret:        secretCopy,
		sessionTTL:    sessionTTL,
		stateTTL:      stateTTL,
		secureCookies: cfg.SecureCookies,
		cookieDomain:  cfg.CookieDomain,
		httpClient:    &noRedirect,
		providers:     providers,
		now:           nowFn,
	}
	if err := m.loadRevocations(); err != nil {
		return nil, err
	}
	return m, nil
}

func applyProviderDefaults(name string, cfg ProviderConfig) ProviderConfig {
	switch name {
	case ProviderGoogle:
		if cfg.AuthURL == "" {
			cfg.AuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
		}
		if cfg.TokenURL == "" {
			cfg.TokenURL = "https://oauth2.googleapis.com/token"
		}
		if cfg.UserInfoURL == "" {
			cfg.UserInfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
		}
		if len(cfg.Scopes) == 0 {
			cfg.Scopes = []string{"openid", "profile"}
		}
	case ProviderDiscord:
		if cfg.AuthURL == "" {
			cfg.AuthURL = "https://discord.com/oauth2/authorize"
		}
		if cfg.TokenURL == "" {
			cfg.TokenURL = "https://discord.com/api/oauth2/token"
		}
		if cfg.UserInfoURL == "" {
			cfg.UserInfoURL = "https://discord.com/api/users/@me"
		}
		if len(cfg.Scopes) == 0 {
			cfg.Scopes = []string{"identify"}
		}
	case ProviderGitHub:
		if cfg.AuthURL == "" {
			cfg.AuthURL = "https://github.com/login/oauth/authorize"
		}
		if cfg.TokenURL == "" {
			cfg.TokenURL = "https://github.com/login/oauth/access_token"
		}
		if cfg.UserInfoURL == "" {
			cfg.UserInfoURL = "https://api.github.com/user"
		}
		if len(cfg.Scopes) == 0 {
			cfg.Scopes = []string{"read:user"}
		}
	}
	return cfg
}

// EnabledProviders returns the configured providers in deterministic display order.
func (m *Manager) EnabledProviders() []string {
	out := make([]string, 0, len(m.providers))
	for _, name := range providerOrder {
		if _, ok := m.providers[name]; ok {
			out = append(out, name)
		}
	}
	return out
}

// StartLogin initiates an OAuth2 + PKCE (S256) flow, returning the provider redirect URL
// and an HMAC-signed state cookie to set on the HTTP response.
func (m *Manager) StartLogin(provider string, isHTTPS bool) (string, *http.Cookie, error) {
	key := strings.ToLower(strings.TrimSpace(provider))
	p, ok := m.providers[key]
	if !ok {
		return "", nil, fmt.Errorf("%w: %q", ErrProviderNotEnabled, provider)
	}

	state, err := randomBase64URL(32)
	if err != nil {
		return "", nil, fmt.Errorf("auth: generate state: %w", err)
	}
	verifier, err := randomBase64URL(32)
	if err != nil {
		return "", nil, fmt.Errorf("auth: generate pkce verifier: %w", err)
	}
	challenge := pkceChallengeS256(verifier)

	u, err := url.Parse(p.AuthURL)
	if err != nil {
		return "", nil, fmt.Errorf("auth: parse auth url: %w", err)
	}
	q := u.Query()
	q.Set("client_id", p.ClientID)
	q.Set("redirect_uri", p.RedirectURL)
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(p.Scopes, " "))
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	now := m.now()
	sp := oauthStatePayload{
		Provider:     key,
		State:        state,
		CodeVerifier: verifier,
		Exp:          now.Add(m.stateTTL).Unix(),
	}
	signedState, err := m.signJSON(sp)
	if err != nil {
		return "", nil, err
	}

	stateCookie := &http.Cookie{
		Name:     StateCookieName,
		Value:    signedState,
		Path:     "/",
		Domain:   m.cookieDomain,
		MaxAge:   int(m.stateTTL.Seconds()),
		HttpOnly: true,
		Secure:   m.secureCookies || isHTTPS,
		SameSite: http.SameSiteLaxMode,
	}
	return u.String(), stateCookie, nil
}

// HandleCallback validates the state cookie, exchanges the authorization code with PKCE,
// fetches the normalized UserIdentity, and issues a signed mudcast_session cookie.
func (m *Manager) HandleCallback(
	ctx context.Context,
	provider, code, state string,
	stateCookie *http.Cookie,
	isHTTPS bool,
) (*UserIdentity, *http.Cookie, error) {
	key := strings.ToLower(strings.TrimSpace(provider))
	p, ok := m.providers[key]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q", ErrProviderNotEnabled, provider)
	}
	if strings.TrimSpace(code) == "" {
		return nil, nil, ErrMissingCode
	}
	if stateCookie == nil || stateCookie.Value == "" || state == "" {
		return nil, nil, ErrInvalidState
	}

	var sp oauthStatePayload
	if err := m.verifyJSON(stateCookie.Value, &sp); err != nil {
		return nil, nil, ErrInvalidState
	}
	if m.now().Unix() >= sp.Exp {
		return nil, nil, ErrInvalidState
	}
	if sp.Provider != key || !hmac.Equal([]byte(sp.State), []byte(state)) {
		return nil, nil, ErrInvalidState
	}

	accessToken, err := m.exchangeCode(ctx, p, code, sp.CodeVerifier)
	if err != nil {
		return nil, nil, err
	}

	identity, err := m.fetchUserIdentity(ctx, key, p, accessToken)
	if err != nil {
		return nil, nil, err
	}

	sessionCookie, err := m.IssueSessionCookie(*identity, isHTTPS)
	if err != nil {
		return nil, nil, err
	}
	return identity, sessionCookie, nil
}

// IssueSessionCookie mints an HMAC-SHA256 signed mudcast_session cookie for the given identity.
func (m *Manager) IssueSessionCookie(id UserIdentity, isHTTPS bool) (*http.Cookie, error) {
	if id.Provider == "" || id.Subject == "" {
		return nil, errors.New("auth: identity requires provider and subject")
	}
	sessionID, err := randomBase64URL(16)
	if err != nil {
		return nil, fmt.Errorf("auth: generate session id: %w", err)
	}
	id.AvatarURL = sanitizeAvatarURL(id.AvatarURL)
	now := m.now()
	payload := sessionPayload{
		ID:   sessionID,
		User: id,
		Iat:  now.Unix(),
		Exp:  now.Add(m.sessionTTL).Unix(),
	}
	signed, err := m.signJSON(payload)
	if err != nil {
		return nil, err
	}
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    signed,
		Path:     "/",
		Domain:   m.cookieDomain,
		MaxAge:   int(m.sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   m.secureCookies || isHTTPS,
		SameSite: http.SameSiteLaxMode,
	}, nil
}

// VerifySession validates the mudcast_session cookie on r using HMAC-SHA256 and hmac.Equal.
func (m *Manager) VerifySession(r *http.Request) (*UserIdentity, bool) {
	if r == nil {
		return nil, false
	}
	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" {
		return nil, false
	}
	var payload sessionPayload
	if err := m.verifyJSON(c.Value, &payload); err != nil {
		return nil, false
	}
	if m.now().Unix() >= payload.Exp || m.isRevoked(c.Value) {
		return nil, false
	}
	if payload.User.Provider == "" || payload.User.Subject == "" {
		return nil, false
	}
	user := payload.User
	user.AvatarURL = sanitizeAvatarURL(user.AvatarURL)
	// Sessions issued by earlier releases carry an email- or name-derived
	// Google handle, so never trust the cookie's copy.
	if user.Provider == ProviderGoogle {
		m.applyGoogleHandle(&user)
	}
	return &user, true
}

// ClearSessionCookie returns an expired cookie that clears mudcast_session.
func (m *Manager) ClearSessionCookie(isHTTPS bool) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		Domain:   m.cookieDomain,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.secureCookies || isHTTPS,
		SameSite: http.SameSiteLaxMode,
	}
}

// ClearStateCookie returns an expired cookie that clears mudcast_oauth_state.
func (m *Manager) ClearStateCookie(isHTTPS bool) *http.Cookie {
	return &http.Cookie{
		Name:     StateCookieName,
		Value:    "",
		Path:     "/",
		Domain:   m.cookieDomain,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.secureCookies || isHTTPS,
		SameSite: http.SameSiteLaxMode,
	}
}

// IsHTTPS reports whether the incoming request arrived over HTTPS (directly or via proxy).
func IsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func (m *Manager) exchangeCode(ctx context.Context, p ProviderConfig, code, verifier string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", p.RedirectURL)
	form.Set("client_id", p.ClientID)
	form.Set("client_secret", p.ClientSecret)
	form.Set("code_verifier", verifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: build request: %v", ErrTokenExchange, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes))
	if err != nil {
		return "", fmt.Errorf("%w: read body: %v", ErrTokenExchange, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: status %d", ErrTokenExchange, resp.StatusCode)
	}

	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", fmt.Errorf("%w: decode json: %v", ErrTokenExchange, err)
	}
	if tok.Error != "" || tok.AccessToken == "" {
		return "", fmt.Errorf("%w: missing access_token", ErrTokenExchange)
	}
	return tok.AccessToken, nil
}

func (m *Manager) fetchUserIdentity(ctx context.Context, provider string, p ProviderConfig, accessToken string) (*UserIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.UserInfoURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build request: %v", ErrUserInfoFetch, err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "mudcast-hub/0.5")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUserInfoFetch, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: read body: %v", ErrUserInfoFetch, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: status %d", ErrUserInfoFetch, resp.StatusCode)
	}

	switch provider {
	case ProviderGoogle:
		var u struct {
			Sub     string `json:"sub"`
			Name    string `json:"name"`
			Picture string `json:"picture"`
		}
		if err := json.Unmarshal(body, &u); err != nil || u.Sub == "" {
			return nil, fmt.Errorf("%w: invalid google profile", ErrUserInfoFetch)
		}
		id := &UserIdentity{
			Provider:    ProviderGoogle,
			Subject:     u.Sub,
			DisplayName: strings.TrimSpace(u.Name),
			AvatarURL:   sanitizeAvatarURL(u.Picture),
		}
		m.applyGoogleHandle(id)
		return id, nil

	case ProviderDiscord:
		var u struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalName string `json:"global_name"`
			Avatar     string `json:"avatar"`
		}
		if err := json.Unmarshal(body, &u); err != nil || u.ID == "" || strings.TrimSpace(u.Username) == "" {
			return nil, fmt.Errorf("%w: invalid discord profile", ErrUserInfoFetch)
		}
		display := u.GlobalName
		if display == "" {
			display = u.Username
		}
		var avatarURL string
		if isPathToken(u.ID) && isPathToken(u.Avatar) {
			avatarURL = fmt.Sprintf("https://cdn.discordapp.com/avatars/%s/%s.png", u.ID, u.Avatar)
		}
		return &UserIdentity{
			Provider:    ProviderDiscord,
			Subject:     u.ID,
			Handle:      u.Username,
			DisplayName: display,
			AvatarURL:   avatarURL,
		}, nil

	case ProviderGitHub:
		var u struct {
			ID        int64  `json:"id"`
			Login     string `json:"login"`
			Name      string `json:"name"`
			AvatarURL string `json:"avatar_url"`
		}
		if err := json.Unmarshal(body, &u); err != nil || u.ID == 0 || u.Login == "" {
			return nil, fmt.Errorf("%w: invalid github profile", ErrUserInfoFetch)
		}
		display := u.Name
		if display == "" {
			display = u.Login
		}
		return &UserIdentity{
			Provider:    ProviderGitHub,
			Subject:     strconv.FormatInt(u.ID, 10),
			Handle:      u.Login,
			DisplayName: display,
			AvatarURL:   sanitizeAvatarURL(u.AvatarURL),
		}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported provider %q", ErrProviderNotEnabled, provider)
	}
}

func (m *Manager) signJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("auth: marshal payload: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	sig := m.computeMAC(encoded)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (m *Manager) verifyJSON(token string, dst any) error {
	dot := strings.LastIndexByte(token, '.')
	if dot <= 0 || dot == len(token)-1 {
		return errors.New("auth: malformed token")
	}
	encoded := token[:dot]
	sigPart := token[dot+1:]

	gotSig, err := base64.RawURLEncoding.DecodeString(sigPart)
	if err != nil {
		return errors.New("auth: invalid signature encoding")
	}
	wantSig := m.computeMAC(encoded)
	if !hmac.Equal(gotSig, wantSig) {
		return errors.New("auth: signature mismatch")
	}

	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return errors.New("auth: invalid payload encoding")
	}
	return json.Unmarshal(raw, dst)
}

func (m *Manager) computeMAC(encoded string) []byte {
	mac := hmac.New(sha256.New, m.secret)
	_, _ = mac.Write([]byte(encoded))
	return mac.Sum(nil)
}

func pkceChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomBase64URL(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// applyGoogleHandle sets the public broadcaster name to a stable pseudonym. A
// Google profile name may be a real full name, so it is never published; it is
// only shown back to the signed-in user, and dropped if it looks like an address.
func (m *Manager) applyGoogleHandle(u *UserIdentity) {
	u.Handle = m.googleHandle(u.Subject)
	if u.DisplayName == "" || strings.Contains(u.DisplayName, "@") {
		u.DisplayName = u.Handle
	}
}

// googleHandle is HMAC-SHA256(session secret, domain || subject), truncated to
// 96 bits. The NUL separator cannot occur in the base64url input that computeMAC
// signs, so a handle can never double as a token signature. Rotating the secret
// changes every Google handle.
func (m *Manager) googleHandle(subject string) string {
	mac := hmac.New(sha256.New, m.secret)
	_, _ = mac.Write([]byte("mudcast/google-handle/v1\x00" + subject))
	return "google_" + hex.EncodeToString(mac.Sum(nil)[:12])
}
