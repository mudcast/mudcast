package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/auth"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Ember regression coverage for Kimi's defensive fixes (KIMI-LOCAL.md;
// REVIEW-LOCAL.md LB-1/LB-2/F-1..F-7). Tests only, synthetic and offline:
// loopback fakes, fake clocks and temp files. No load testing: limiter
// recovery is proven with the fake hub clock, not request volume beyond
// the small configured bursts.

// --- Identity separation / stability -------------------------------------

// A principal-bound stream cannot be replaced or resumed by a different
// principal, and the refused hello leaves the live stream untouched. The
// same principal may start a new session on its own stream.
func TestEmberStreamPrincipalHijackRefusedSamePrincipalReplaces(t *testing.T) {
	h := New(Config{})
	// Real pairing grants/tokens: registerProducer requires a still-valid
	// token for an auth-bound hello. The HTTP layer forces hello StreamID
	// from the grant, so this internal check is defence in depth behind it.
	mint := func(handle, principal string) (token, streamID string) {
		dc := mustCreateDevice(t, h.Pairing())
		if _, err := h.Pairing().ApproveWithPrincipal(dc.UserCode, handle, principal, mudcast.VisibilityPublic); err != nil {
			t.Fatal(err)
		}
		res, status := h.Pairing().Poll(dc.DeviceCode)
		if status != http.StatusOK {
			t.Fatalf("poll %d", status)
		}
		return res.AccessToken, res.StreamID
	}
	ownerTok, streamID := mint("owner-handle", "github:42")
	attackerTok, _ := mint("shared-handle", "discord:42")
	mkHello := func(session, title string) mudcast.HelloMessage {
		meta := testMeta(streamID, 0, true)
		meta.SessionID = session
		meta.Title = title
		meta.Broadcaster = "owner-handle"
		return mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: meta}
	}
	if _, err := h.registerProducer(mkHello("sess-a", "Owner stream"),
		true, false, 0, mudcast.VisibilityPublic, &producerLease{token: ownerTok, principal: "github:42"}); err != nil {
		t.Fatal(err)
	}
	// Different principal (same numeric subject, other provider, valid own
	// token), new session aimed at the owner's stream: refused.
	_, err := h.registerProducer(mkHello("sess-b", "Hijack"),
		true, false, 0, mudcast.VisibilityPublic, &producerLease{token: attackerTok, principal: "discord:42"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("cross-principal replace err = %v, want ErrUnauthorized", err)
	}
	// Resume-shaped hello from the wrong principal is refused the same way.
	resume := mkHello("sess-a", "Owner stream")
	resume.ResumeFromSeq = 1
	otherTok, _ := mint("other-handle", "github:43")
	if _, err := h.registerProducer(resume, true, false, 0, mudcast.VisibilityPublic,
		&producerLease{token: otherTok, principal: "github:43"}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("cross-principal resume err = %v, want ErrUnauthorized", err)
	}
	h.mu.Lock()
	s, ok := h.streams[streamID]
	title, principal := "", ""
	if ok {
		title, principal = s.meta.Title, s.principal
	}
	h.mu.Unlock()
	if !ok || title != "Owner stream" || principal != "github:42" {
		t.Fatalf("stream after refused hijack: ok=%v title=%q principal=%q", ok, title, principal)
	}
	// Same principal, fresh session: allowed (replace), principal retained.
	if _, err := h.registerProducer(mkHello("sess-c", "Owner returns"),
		true, false, 0, mudcast.VisibilityPublic, &producerLease{token: ownerTok, principal: "github:42"}); err != nil {
		t.Fatalf("same-principal replace: %v", err)
	}
}

// Legacy (empty-principal) quota and principal quota are separate ledgers
// in both directions (KIMI-LOCAL §LB-1): principal grants do not count
// toward a handle-keyed legacy holder and vice versa.
func TestEmberLegacyAndPrincipalQuotasAreSeparate(t *testing.T) {
	s := localPairingStore(t)
	approve := func(principal, handle string) error {
		dc := mustCreateDevice(t, s)
		_, err := s.ApproveWithPrincipal(dc.UserCode, handle, principal, mudcast.VisibilityPublic)
		return err
	}
	for i := 0; i < maxTokensPerBroadcaster; i++ {
		if err := approve("github:42", "shared-handle"); err != nil {
			t.Fatalf("principal approve %d: %v", i, err)
		}
	}
	if err := approve("github:42", "shared-handle"); !errors.Is(err, ErrTooManyTokens) {
		t.Fatalf("65th principal token err = %v, want ErrTooManyTokens", err)
	}
	dc := mustCreateDevice(t, s)
	if _, err := s.Approve(dc.UserCode, "shared-handle"); err != nil {
		t.Fatalf("legacy grant counted principal grants toward handle quota: %v", err)
	}
	// Invalid principals are refused before any grant is minted, and the
	// device entry is not consumed by the refused approval.
	bad := mustCreateDevice(t, s)
	if _, err := s.ApproveWithPrincipal(bad.UserCode, "someone", "github:has space", mudcast.VisibilityPublic); !errors.Is(err, ErrInvalidPrincipal) {
		t.Fatalf("invalid principal approve err = %v, want ErrInvalidPrincipal", err)
	}
	if _, err := s.ApproveWithPrincipal(bad.UserCode, "someone", "github:777", mudcast.VisibilityPublic); err != nil {
		t.Fatalf("device consumed by refused approval: %v", err)
	}
}

// BlockedIdentity precedence: principal block wins over a legacy handle
// block for the same account; an empty principal falls through to the
// handle block; a stream block is last. enforceBlock on a principal block
// stops that principal's live stream but not another principal's stream
// under the same display handle.
func TestEmberBlockedIdentityPrecedenceAndLiveEnforcement(t *testing.T) {
	h := New(Config{})
	if _, err := h.Block("broadcaster", "principal:github:42", "principal note", "op"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Block("broadcaster", "SharedHandle", "legacy note", "op"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Block("stream", "stream-x", "stream note", "op"); err != nil {
		t.Fatal(err)
	}
	b, ok := h.blocks.BlockedIdentity("stream-x", "github:42", "sharedhandle")
	if !ok || b.Target != "principal:github:42" {
		t.Fatalf("principal precedence = %+v, %v", b, ok)
	}
	b, ok = h.blocks.BlockedIdentity("stream-x", "", "sharedhandle")
	if !ok || b.Target != "sharedhandle" {
		t.Fatalf("empty-principal fallthrough = %+v, %v", b, ok)
	}
	b, ok = h.blocks.BlockedIdentity("stream-x", "discord:99", "other-handle")
	if !ok || b.Target != "stream-x" {
		t.Fatalf("stream block = %+v, %v", b, ok)
	}

	h2 := New(Config{})
	for _, tc := range []struct{ id, principal string }{
		{"stream-owner", "github:42"}, {"stream-other", "discord:42"},
	} {
		meta := testMeta(tc.id, 0, true)
		meta.Broadcaster = "shared"
		if _, err := h2.registerProducer(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: meta},
			false, false, 0, mudcast.VisibilityPublic, &producerLease{principal: tc.principal}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h2.Block("broadcaster", "principal:github:42", "note", "op"); err != nil {
		t.Fatal(err)
	}
	live := map[string]bool{}
	for _, s := range h2.Streams() {
		live[s.StreamID] = true
	}
	if live["stream-owner"] {
		t.Fatal("principal block did not stop the blocked principal's live stream")
	}
	if !live["stream-other"] {
		t.Fatal("principal block stopped a different principal's stream under the same handle")
	}
}

// --- Durable block migration ----------------------------------------------

// blocks.json version lifecycle: a hand-written version 1 file loads,
// legacy writes stay version 2, the first principal target moves writes
// to version 3, lifting keeps version 3 while the record is retained,
// and after the 90-day retention purge a write returns to version 2.
// Malformed principal targets in the lifted array, and version 4, refuse
// to load (fail closed, never silently dropped).
func TestEmberBlockStoreVersionLifecycleAndPurge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blocks.json")
	t0 := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	now := t0
	v1 := `{"version":1,"blocks":[{"kind":"broadcaster","target":"legacyuser","state":"active","at":"2027-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(path, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenBlockStore(path)
	if err != nil {
		t.Fatalf("version 1 file must load: %v", err)
	}
	s.setNow(func() time.Time { return now })
	if _, ok := s.blockedBroadcaster("legacyuser"); !ok {
		t.Fatal("legacy block from v1 file not in force after load")
	}
	if _, err := s.Add(BlockStream, "stream-1", "n", "op", now); err != nil {
		t.Fatal(err)
	}
	if v := readBlockVersion(t, path); v != 2 {
		t.Fatalf("legacy write after v1 load = version %d, want 2", v)
	}
	if _, err := s.Add(BlockBroadcaster, "principal:github:4242", "n", "op", now); err != nil {
		t.Fatal(err)
	}
	if v := readBlockVersion(t, path); v != principalBlockStoreVersion {
		t.Fatalf("principal write = version %d, want %d", v, principalBlockStoreVersion)
	}
	if _, err := s.Remove(BlockBroadcaster, "principal:github:4242", "op"); err != nil {
		t.Fatal(err)
	}
	if v := readBlockVersion(t, path); v != 3 {
		t.Fatalf("version after principal lift (retained) = %d, want 3", v)
	}
	if _, ok := s.blockedPrincipal("github:4242"); ok {
		t.Fatal("lifted principal block still in force")
	}
	// Past the 90-day retention from the lift: sweep purges the record
	// and the next write is version 2 again.
	now = now.Add(BlockRetention + time.Hour)
	if _, purged, err := s.Sweep(); err != nil || purged != 1 {
		t.Fatalf("sweep after retention: purged=%d err=%v, want 1/nil", purged, err)
	}
	if v := readBlockVersion(t, path); v != 2 {
		t.Fatalf("version after retention purge = %d, want 2", v)
	}
	if n := s.HistoryCount(); n != 0 {
		t.Fatalf("history after purge = %d, want 0", n)
	}
	// Reopen: legacy blocks survived every transition.
	s2, err := OpenBlockStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.blockedBroadcaster("legacyuser"); !ok {
		t.Fatal("legacy block lost across version transitions")
	}

	// A time-limited principal block stops being enforced at expiry
	// (clock, not sweep) and is recorded expired by the sweep, still v3.
	dir2 := filepath.Join(t.TempDir(), "b.json")
	s3, err := OpenBlockStore(dir2)
	if err != nil {
		t.Fatal(err)
	}
	now3 := t0
	s3.setNow(func() time.Time { return now3 })
	if _, err := s3.AddFor(BlockBroadcaster, "principal:discord:7", "n", "op", now3, time.Hour); err != nil {
		t.Fatal(err)
	}
	now3 = now3.Add(2 * time.Hour)
	if _, ok := s3.blockedPrincipal("discord:7"); ok {
		t.Fatal("expired principal block still enforced")
	}
	if _, _, err := s3.Sweep(); err != nil {
		t.Fatal(err)
	}
	if v := readBlockVersion(t, dir2); v != 3 {
		t.Fatalf("version with expired principal record retained = %d, want 3", v)
	}

	for name, body := range map[string]string{
		"version 4":        `{"version":4,"blocks":[]}`,
		"malformed lifted": `{"version":3,"blocks":[],"lifted":[{"kind":"broadcaster","target":"principal:gitlab:1","state":"lifted","at":"2027-01-01T00:00:00Z","lifted_at":"2027-01-02T00:00:00Z"}]}`,
		"stream principal": `{"version":2,"blocks":[{"kind":"stream","target":"principal:github:1","state":"active","at":"2027-01-01T00:00:00Z"}]}`,
	} {
		p := filepath.Join(t.TempDir(), "blocks.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenBlockStore(p); err == nil {
			t.Fatalf("%s: OpenBlockStore accepted %s", name, body)
		}
	}
}

// --- Limiter recovery and ordinary login -----------------------------------

func emberGithubHub(t *testing.T, clk *fakeClock, maxConcurrent int, tokenHandler http.HandlerFunc) (*Hub, *atomic.Int32) {
	t.Helper()
	var tokenCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls.Add(1)
			tokenHandler(w, r)
		case "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 99, "login": "flowuser"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	mgr, err := auth.NewManager(auth.Config{
		SessionSecret:          []byte("9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"),
		MaxConcurrentExchanges: maxConcurrent,
		HTTPClient:             provider.Client(),
		Now:                    clk.Now,
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {
				ClientID: "id", ClientSecret: "sec", RedirectURL: "http://hub.example/auth/github/callback",
				AuthURL: provider.URL + "/authorize", TokenURL: provider.URL + "/token", UserInfoURL: provider.URL + "/user",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return New(Config{Auth: mgr, Now: clk.Now}), &tokenCalls
}

// After the callback burst is exhausted the next callback is 429 without
// reaching the provider and without clearing the pending state cookie;
// once the fake clock refills the bucket, the same callback reaches the
// provider again. Login refill behaves the same way.
func TestEmberAuthLimiterRecovery(t *testing.T) {
	clk := newFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	h, tokenCalls := emberGithubHub(t, clk, 0, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	})
	handler := h.Handler()
	const ip = "198.51.100.60"
	sc, state := startLoginFlow(t, handler, "github", ip, "/pair", nil)
	cb := "http://hub.example/auth/github/callback?code=bogus&state=" + url.QueryEscape(state)
	for i := 0; i < authCallbackBurst; i++ {
		w := doHubReq(handler, http.MethodGet, cb, fmt.Sprintf("%s:%d", ip, 1000+i), nil, sc)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("callback %d = %d, want 502", i, w.Code)
		}
	}
	w429 := doHubReq(handler, http.MethodGet, cb, ip+":2000", nil, sc)
	if w429.Code != http.StatusTooManyRequests {
		t.Fatalf("burst+1 = %d, want 429", w429.Code)
	}
	if c := findCookie(w429.Result().Cookies(), auth.StateCookieName); c != nil {
		t.Fatalf("429 callback cleared pending state cookie: %+v", c)
	}
	if got := tokenCalls.Load(); got != authCallbackBurst {
		t.Fatalf("token calls = %d, want %d (429 must not reach provider)", got, authCallbackBurst)
	}
	var body map[string]any
	if err := json.Unmarshal(w429.Body.Bytes(), &body); err != nil || body["code"] != "rate_limited" || body["retry_after_sec"] == nil {
		t.Fatalf("429 body = %s (%v)", w429.Body.String(), err)
	}
	// Refill: one minute of fake time restores the callback bucket.
	clk.Advance(61 * time.Second)
	wRetry := doHubReq(handler, http.MethodGet, cb, ip+":2001", nil, sc)
	if wRetry.Code != http.StatusBadGateway {
		t.Fatalf("callback after refill = %d, want 502 (reached provider)", wRetry.Code)
	}
	if got := tokenCalls.Load(); got != authCallbackBurst+1 {
		t.Fatalf("token calls after refill = %d, want %d", got, authCallbackBurst+1)
	}

	// Login bucket: exhaust, 429 with no state cookie issued, refill, 302.
	const ipLogin = "198.51.100.61"
	for i := 0; i < authLoginBurst; i++ {
		w := doHubReq(handler, http.MethodGet, "http://hub.example/auth/github/login", fmt.Sprintf("%s:%d", ipLogin, 3000+i), nil)
		if w.Code != http.StatusFound {
			t.Fatalf("login %d = %d, want 302", i, w.Code)
		}
	}
	wl := doHubReq(handler, http.MethodGet, "http://hub.example/auth/github/login", ipLogin+":3999", nil)
	if wl.Code != http.StatusTooManyRequests || findCookie(wl.Result().Cookies(), auth.StateCookieName) != nil {
		t.Fatalf("login burst+1 = %d with state cookie %v, want 429 without one", wl.Code, wl.Result().Cookies())
	}
	clk.Advance(61 * time.Second)
	wl2 := doHubReq(handler, http.MethodGet, "http://hub.example/auth/github/login", ipLogin+":4000", nil)
	if wl2.Code != http.StatusFound {
		t.Fatalf("login after refill = %d, want 302", wl2.Code)
	}
}

// Ordinary login end to end after a saturated exchange: the held
// callback succeeds after release, a concurrent callback gets a prompt
// 503 (its matching state is cleared, so its recovery is a fresh login),
// and the completed login then works: callback -> session -> /auth/me ->
// device approval bound to the session principal. A brand-new login
// after release also completes (the slot was released, not leaked).
func TestEmberOrdinaryLoginAfterSaturation(t *testing.T) {
	clk := newFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once atomic.Bool
	unlock := func() {
		if once.CompareAndSwap(false, true) {
			close(release)
		}
	}
	defer unlock()
	h, tokenCalls := emberGithubHub(t, clk, 1, func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-ember"})
	})
	handler := h.Handler()
	// First callback occupies the single exchange slot inside the provider.
	sc1, state1 := startLoginFlow(t, handler, "github", "198.51.100.70", "/pair?code=ABC-234", nil)
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- doHubReq(handler, http.MethodGet,
			"http://hub.example/auth/github/callback?code=c1&state="+url.QueryEscape(state1),
			"198.51.100.70:5000", nil, sc1)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first callback did not reach token endpoint")
	}
	// A concurrent ordinary callback is refused 503 promptly; its
	// matching state was cleared, so recovery is a fresh login (below),
	// not a silent retry with the same state.
	sc2, state2 := startLoginFlow(t, handler, "github", "198.51.100.71", "/retry", nil)
	wBusy := doHubReq(handler, http.MethodGet,
		"http://hub.example/auth/github/callback?code=c2&state="+url.QueryEscape(state2),
		"198.51.100.71:5000", nil, sc2)
	if wBusy.Code != http.StatusServiceUnavailable {
		t.Fatalf("saturated callback = %d, want 503", wBusy.Code)
	}
	if c := findCookie(wBusy.Result().Cookies(), auth.StateCookieName); c == nil || c.MaxAge >= 0 {
		t.Fatal("503 callback should clear its matched state cookie")
	}
	if got := tokenCalls.Load(); got != 1 {
		t.Fatalf("token calls while saturated = %d, want 1", got)
	}
	unlock()
	var w *httptest.ResponseRecorder
	select {
	case w = <-firstDone:
	case <-time.After(3 * time.Second):
		t.Fatal("first callback did not finish after release")
	}
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/pair?code=ABC-234" {
		t.Fatalf("ordinary callback after release = %d Location=%q", w.Code, w.Header().Get("Location"))
	}
	session := findCookie(w.Result().Cookies(), auth.SessionCookieName)
	if session == nil || session.Name == "" {
		t.Fatal("ordinary callback issued no session cookie")
	}
	if !session.HttpOnly {
		t.Fatal("session cookie must be HttpOnly")
	}
	me := doHubReq(h.Handler(), http.MethodGet, "http://hub.example/auth/me", "198.51.100.70:5001", nil, session)
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"authenticated":true`) ||
		!strings.Contains(me.Body.String(), `"github"`) {
		t.Fatalf("/auth/me after ordinary login = %d %s", me.Code, me.Body.String())
	}
	assertNoStoreNoCORS(t, me)
	// A brand-new login after release completes too (slot released).
	sc3, state3 := startLoginFlow(t, handler, "github", "198.51.100.72", "/again", nil)
	w3 := doHubReq(handler, http.MethodGet,
		"http://hub.example/auth/github/callback?code=c3&state="+url.QueryEscape(state3),
		"198.51.100.72:5000", nil, sc3)
	if w3.Code != http.StatusFound || w3.Header().Get("Location") != "/again" {
		t.Fatalf("fresh login after release = %d Location=%q", w3.Code, w3.Header().Get("Location"))
	}
	// Session approves a pairing; grant binds session principal github:99.
	dc := mustCreateDevice(t, h.Pairing())
	r := httptest.NewRequest(http.MethodPost, "http://hub.example/v1/device/approve",
		strings.NewReader(fmt.Sprintf(`{"user_code":%q}`, dc.UserCode)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://hub.example")
	r.AddCookie(session)
	r.RemoteAddr = "198.51.100.70:5002"
	rw := httptest.NewRecorder()
	h.Handler().ServeHTTP(rw, r)
	if rw.Code != http.StatusOK {
		t.Fatalf("approve with ordinary session = %d %s", rw.Code, rw.Body.String())
	}
	res, status := h.Pairing().Poll(dc.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("poll = %d", status)
	}
	grant, ok := h.Pairing().ValidateToken(res.AccessToken)
	if !ok || grant.Principal != "github:99" {
		t.Fatalf("grant after ordinary login = %+v, ok=%v", grant, ok)
	}
}
