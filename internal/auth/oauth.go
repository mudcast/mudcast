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
	"net"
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

	// DefaultMaxConcurrentExchanges bounds simultaneous outbound token
	// exchanges + userinfo fetches per Manager. Saturation refuses fast
	// (ErrExchangeBusy) instead of queueing unbounded goroutines.
	DefaultMaxConcurrentExchanges = 8

	maxOAuthResponseBytes = 64 * 1024
	maxReturnToBytes      = 2048
)

var (
	ErrProviderNotEnabled = errors.New("auth: oauth provider not configured")
	ErrInvalidState       = errors.New("auth: invalid or expired oauth state")
	ErrMissingCode        = errors.New("auth: missing authorization code")
	ErrTokenExchange      = errors.New("auth: oauth token exchange failed")
	ErrUserInfoFetch      = errors.New("auth: oauth userinfo fetch failed")
	ErrExchangeBusy       = errors.New("auth: oauth exchange concurrency limit reached")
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
// Only Provider, Subject (private stable provider id, for enforcement), and Handle
// (public display handle) are populated by login; DisplayName and AvatarURL are kept
// on the struct for source compatibility with older callers but are never captured
// from providers or retained in cookies.
type UserIdentity struct {
	Provider    string `json:"provider"`
	Subject     string `json:"subject"`
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name,omitempty"`
	AvatarURL   string `json:"avatar_url,omitempty"`
}

// Config configures the OAuth2 + signed session cookie manager.
type Config struct {
	SessionSecret []byte
	// IdentitySecret keys Google pseudonymous handle derivation independently
	// of SessionSecret, so rotating the session key ends sessions without
	// renaming Google handles. When empty it falls back to SessionSecret (dev
	// and library default); production requires a separate persistent key.
	IdentitySecret []byte
	// MaxConcurrentExchanges bounds in-flight outbound code exchanges and
	// userinfo fetches (0 uses DefaultMaxConcurrentExchanges).
	MaxConcurrentExchanges int
	SessionTTL             time.Duration
	StateTTL               time.Duration
	SecureCookies          bool
	CookieDomain           string
	HTTPClient             *http.Client
	Providers              map[string]ProviderConfig
	Now                    func() time.Time
	// RevocationFile persists logged-out sessions. Empty keeps them in memory
	// only, so they become valid again after a restart.
	RevocationFile string
}

// Manager handles OAuth2 PKCE login flows and HMAC-SHA256 signed session cookies.
type Manager struct {
	secret        []byte
	identityKey   []byte
	exchangeSem   chan struct{}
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
	// ReturnTo is the local post-login path bound to the signed state,
	// rather than an unsigned cookie that another tab or request could swap.
	ReturnTo string `json:"rt,omitempty"`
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
		switch key {
		case ProviderGoogle, ProviderDiscord, ProviderGitHub:
		default:
			return nil, fmt.Errorf("auth: unsupported oauth provider %q", name)
		}
		if !raw.enabled() {
			continue
		}
		resolved := applyProviderDefaults(key, raw)
		if err := validateProviderURLs(resolved); err != nil {
			return nil, err
		}
		providers[key] = resolved
	}

	identityKey := make([]byte, len(cfg.IdentitySecret))
	copy(identityKey, cfg.IdentitySecret)
	if len(identityKey) == 0 {
		identityKey = append([]byte(nil), secretCopy...)
	} else if len(identityKey) < 16 {
		return nil, errors.New("auth: identity secret must be at least 16 bytes")
	}
	maxExch := cfg.MaxConcurrentExchanges
	if maxExch <= 0 {
		maxExch = DefaultMaxConcurrentExchanges
	}

	m := &Manager{
		revocationFile: cfg.RevocationFile,
		revoked:        map[string]int64{},

		secret:        secretCopy,
		identityKey:   identityKey,
		exchangeSem:   make(chan struct{}, maxExch),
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
			// Only OpenID sub is needed; do not request profile/name/picture.
			cfg.Scopes = []string{"openid"}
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
		// GitHub public id and login need no OAuth scope: omitting scope
		// requests only unauthenticated-level public profile visibility and
		// never grants read:user or user:email.
		if cfg.Scopes == nil {
			cfg.Scopes = []string{}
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
	return m.StartLoginWithReturnTo(provider, isHTTPS, "")
}

// StartLoginWithReturnTo is StartLogin with a local post-login return path
// bound inside the signed state payload (capped at 2048 bytes). Starting a
// second flow replaces the single state cookie for the browser; the first
// flow's callback then fails state matching without clearing the second.
func (m *Manager) StartLoginWithReturnTo(provider string, isHTTPS bool, returnTo string) (string, *http.Cookie, error) {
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
	if len(p.Scopes) > 0 {
		q.Set("scope", strings.Join(p.Scopes, " "))
	} else {
		// GitHub treats an omitted scope as no additional permissions.
		q.Del("scope")
	}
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
		ReturnTo:     cleanReturnPath(returnTo),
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

	// Bound outbound token/userinfo fan-out with a fixed-size non-blocking
	// semaphore: saturation fails fast instead of queueing requests.
	select {
	case m.exchangeSem <- struct{}{}:
		defer func() { <-m.exchangeSem }()
	default:
		return nil, nil, ErrExchangeBusy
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

// MatchStateCookie reports whether state and stateCookie form a valid,
// unexpired state pair for provider, without performing any outbound call.
// On match it also returns the return path bound into that signed state
// ("" when the flow should land on "/"). Callers use this to decide whether
// a failed or denied callback may clear pending state cookies.
func (m *Manager) MatchStateCookie(provider, state string, stateCookie *http.Cookie) (returnTo string, ok bool) {
	key := strings.ToLower(strings.TrimSpace(provider))
	if _, enabled := m.providers[key]; !enabled || state == "" || stateCookie == nil || stateCookie.Value == "" {
		return "", false
	}
	var sp oauthStatePayload
	if err := m.verifyJSON(stateCookie.Value, &sp); err != nil {
		return "", false
	}
	if m.now().Unix() >= sp.Exp || sp.Provider != key || sp.State == "" || !hmac.Equal([]byte(sp.State), []byte(state)) {
		return "", false
	}
	return cleanReturnPath(sp.ReturnTo), true
}

// CookieSecure reports whether transient cookies issued for this request
// carry the Secure attribute (configured secure cookies or HTTPS request).
func (m *Manager) CookieSecure(isHTTPS bool) bool {
	return m.secureCookies || isHTTPS
}

func cleanReturnPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "/" || len(s) > maxReturnToBytes || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\r\n\\") {
		return ""
	}
	return s
}

func isLoopbackHostname(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateProviderURLs(p ProviderConfig) error {
	for _, pair := range []struct {
		name, raw string
	}{{"AuthURL", p.AuthURL}, {"TokenURL", p.TokenURL}, {"UserInfoURL", p.UserInfoURL}} {
		u, err := url.Parse(pair.raw)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHostname(u.Hostname()))) {
			return fmt.Errorf("auth: %s must be an https URL (http allowed only on loopback)", pair.name)
		}
	}
	if p.RedirectURL != "" {
		u, err := url.Parse(p.RedirectURL)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return errors.New("auth: RedirectURL must be an absolute http(s) URL")
		}
	}
	return nil
}

// IssueSessionCookie mints an HMAC-SHA256 signed mudcast_session cookie for the given identity.
func (m *Manager) IssueSessionCookie(id UserIdentity, isHTTPS bool) (*http.Cookie, error) {
	if _, err := id.Principal(); err != nil {
		return nil, errors.New("auth: identity requires a valid provider and subject")
	}
	id.Provider = strings.ToLower(strings.TrimSpace(id.Provider))
	// Cookies carry only the minimum needed to verify the principal on later
	// requests: never names, emails or remote avatar URLs. Public handle for
	// Google is always re-derived from the stable subject.
	id.DisplayName = ""
	id.AvatarURL = ""
	if id.Provider == ProviderGoogle {
		m.applyGoogleHandle(&id)
	}
	sessionID, err := randomBase64URL(16)
	if err != nil {
		return nil, fmt.Errorf("auth: generate session id: %w", err)
	}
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
	if _, err := payload.User.Principal(); err != nil {
		return nil, false
	}
	user := payload.User
	user.Provider = strings.ToLower(strings.TrimSpace(user.Provider))
	// Drop names/avatars carried by cookies from earlier releases so they
	// never re-enter memory or public session JSON.
	user.DisplayName = ""
	user.AvatarURL = ""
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

	// Decode only the stable subject and public handle fields. Names, emails,
	// global display names and avatar URLs returned by providers are ignored.
	switch provider {
	case ProviderGoogle:
		var u struct {
			Sub string `json:"sub"`
		}
		if err := json.Unmarshal(body, &u); err != nil || u.Sub == "" {
			return nil, fmt.Errorf("%w: invalid google profile", ErrUserInfoFetch)
		}
		id := &UserIdentity{
			Provider: ProviderGoogle,
			Subject:  u.Sub,
		}
		m.applyGoogleHandle(id)
		return id, nil

	case ProviderDiscord:
		var u struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		}
		if err := json.Unmarshal(body, &u); err != nil || u.ID == "" || strings.TrimSpace(u.Username) == "" {
			return nil, fmt.Errorf("%w: invalid discord profile", ErrUserInfoFetch)
		}
		return &UserIdentity{
			Provider: ProviderDiscord,
			Subject:  u.ID,
			Handle:   u.Username,
		}, nil

	case ProviderGitHub:
		var u struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
		}
		if err := json.Unmarshal(body, &u); err != nil || u.ID == 0 || strings.TrimSpace(u.Login) == "" {
			return nil, fmt.Errorf("%w: invalid github profile", ErrUserInfoFetch)
		}
		return &UserIdentity{
			Provider: ProviderGitHub,
			Subject:  strconv.FormatInt(u.ID, 10),
			Handle:   u.Login,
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

	gotSig, err := base64.RawURLEncoding.Strict().DecodeString(sigPart)
	if err != nil || base64.RawURLEncoding.EncodeToString(gotSig) != sigPart {
		return errors.New("auth: non-canonical signature encoding")
	}
	wantSig := m.computeMAC(encoded)
	if !hmac.Equal(gotSig, wantSig) {
		return errors.New("auth: signature mismatch")
	}

	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.RawURLEncoding.EncodeToString(raw) != encoded {
		return errors.New("auth: non-canonical payload encoding")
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

// applyGoogleHandle sets the public broadcaster name to a stable pseudonym and
// never retains a Google profile name or email as a display name.
func (m *Manager) applyGoogleHandle(u *UserIdentity) {
	u.Handle = m.googleHandle(u.Subject)
	u.DisplayName = ""
}

// handleKey returns the independent identity HMAC key, or the session key
// when no separate key was configured (dev/test fallback only).
func (m *Manager) handleKey() []byte {
	if len(m.identityKey) > 0 {
		return m.identityKey
	}
	return m.secret
}

// googleHandle is HMAC-SHA256(identity key, domain || subject), truncated to
// 96 bits. The NUL separator cannot occur in the base64url input that computeMAC
// signs, so a handle can never double as a token signature. When a separate
// IdentitySecret is configured (required in production), rotating the session
// secret leaves Google handles unchanged.
func (m *Manager) googleHandle(subject string) string {
	mac := hmac.New(sha256.New, m.handleKey())
	_, _ = mac.Write([]byte("mudcast/google-handle/v1\x00" + subject))
	return "google_" + hex.EncodeToString(mac.Sum(nil)[:12])
}
