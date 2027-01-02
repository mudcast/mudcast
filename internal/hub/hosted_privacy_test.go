package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/auth"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func countRateKeys(h *Hub) (int, int) {
	h.rateMu.Lock()
	n1 := len(h.rateBuckets)
	h.rateMu.Unlock()
	h.authRateMu.Lock()
	n2 := len(h.authRateBuckets)
	h.authRateMu.Unlock()
	return n1, n2
}

func TestIdleRateEviction15mInBothMaps(t *testing.T) {
	clk := newFakeClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})

	r1 := httptest.NewRequest(http.MethodPost, "http://hub/v1/device/code", nil)
	r1.RemoteAddr = "203.0.113.11:5000"
	r2 := httptest.NewRequest(http.MethodPost, "http://hub/auth/github/login", nil)
	r2.RemoteAddr = "203.0.113.12:5000"

	if ok, _ := h.allowRateRetry(r1, "pair", 5, 1); !ok {
		t.Fatal("pair rate allowed failed")
	}
	if ok, _ := h.allowAuthRateRetry(r2, "auth_login", 5, 1); !ok {
		t.Fatal("auth rate allowed failed")
	}
	if n1, n2 := countRateKeys(h); n1 != 1 || n2 != 1 {
		t.Fatalf("initial bucket counts = %d, %d; want 1, 1", n1, n2)
	}

	// Just under 15 minutes idle: nothing evicted in either map.
	clk.Advance(ipRateIdleTTL - time.Second)
	if n := h.SweepIdleRateBuckets(clk.Now()); n != 0 {
		t.Fatalf("evicted %d buckets at 14m59s idle", n)
	}
	if n1, n2 := countRateKeys(h); n1 != 1 || n2 != 1 {
		t.Fatalf("14m59s counts = %d, %d", n1, n2)
	}

	// Exactly 15 minutes idle: evicted from both maps.
	clk.Advance(time.Second)
	if n := h.SweepIdleRateBuckets(clk.Now()); n != 2 {
		t.Fatalf("evicted %d buckets at 15m idle, want 2", n)
	}
	if n1, n2 := countRateKeys(h); n1 != 0 || n2 != 0 {
		t.Fatalf("15m counts = %d, %d; want 0, 0", n1, n2)
	}
}

func TestIdleRateAutomaticCleanupDuringQuietPeriodTimer(t *testing.T) {
	h := New(Config{}) // real clock, default interval sweep driven by Flush
	stale := time.Now().UTC().Add(-ipRateIdleTTL - time.Minute)
	fresh := time.Now().UTC()

	h.rateMu.Lock()
	h.rateBuckets["pair|203.0.113.1"] = &ipRateBucket{tokens: 0, lastSeen: stale}
	h.rateBuckets["pair|203.0.113.2"] = &ipRateBucket{tokens: 4, lastSeen: fresh}
	h.rateMu.Unlock()
	h.authRateMu.Lock()
	h.authRateBuckets["auth_login|203.0.113.3"] = &ipRateBucket{tokens: 0, lastSeen: stale}
	h.authRateBuckets["auth_login|203.0.113.4"] = &ipRateBucket{tokens: 4, lastSeen: fresh}
	h.authRateMu.Unlock()

	before := runtime.NumGoroutine()
	stop := make(chan struct{})
	done := make(chan struct{})
	// Mirrors main.go's Flush ticker: ticks continue during quiet periods
	// even when no requests arrive.
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-ticker.C:
				h.Flush(now)
			}
		}
	}()

	deadline := time.After(3 * time.Second)
	for {
		n1, n2 := countRateKeys(h)
		if n1 == 1 && n2 == 1 {
			break
		}
		select {
		case <-deadline:
			close(stop)
			<-done
			t.Fatalf("automatic quiet-period sweep did not clean both maps: got %d, %d", n1, n2)
		case <-time.After(5 * time.Millisecond):
		}
	}
	close(stop)
	<-done
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("goroutine leak after timer cleanup: before=%d after=%d", before, after)
	}
}

func TestRateCapacityEvictionUses15mAndNeverRelaxesLimits(t *testing.T) {
	var mu sync.Mutex
	buckets := map[string]*ipRateBucket{}
	t0 := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	refill := 1.0 / 60.0

	// Two buckets (burst 5) partially depleted at t0.
	for _, k := range []string{"a", "b"} {
		for i := 0; i < 3; i++ {
			if ok, _ := takeRateBucket(&mu, buckets, 2, k, 5, refill, t0); !ok {
				t.Fatalf("initial take %s failed", k)
			}
		}
	}
	// Map full of recent buckets: a 3rd key is refused, existing token counts intact.
	if ok, retry := takeRateBucket(&mu, buckets, 2, "c", 5, refill, t0.Add(time.Minute)); ok || retry <= 0 {
		t.Fatalf("expected refusal when full of active buckets, got ok=%v retry=%v", ok, retry)
	}
	if buckets["a"].tokens != 2 || buckets["b"].tokens != 2 {
		t.Fatalf("existing buckets refilled/relaxed on capacity refusal: a=%v b=%v", buckets["a"].tokens, buckets["b"].tokens)
	}

	// Idle only 5 minutes (the old cleanup window): must NOT be evicted.
	for _, b := range buckets {
		b.lastSeen = t0.Add(time.Minute)
	}
	if ok, _ := takeRateBucket(&mu, buckets, 2, "c", 5, refill, t0.Add(6*time.Minute)); ok {
		t.Fatal("buckets idle 5m were evicted at capacity, relaxing limits")
	}

	// At 15m idle, natural refill would have restored full burst anyway: now evictable.
	if ok, _ := takeRateBucket(&mu, buckets, 2, "c", 5, refill, t0.Add(time.Minute+ipRateIdleTTL)); !ok {
		t.Fatal("15m-idle bucket not evicted at capacity")
	}
	mu.Lock()
	_, aExists := buckets["a"]
	_, bExists := buckets["b"]
	cTokens := buckets["c"].tokens
	mu.Unlock()
	if aExists || bExists || len(buckets) != 1 || cTokens != 4 {
		t.Fatalf("unexpected map contents after 15m eviction: a=%v b=%v cTokens=%v len=%d", aExists, bExists, cTokens, len(buckets))
	}
}

func TestDefaultEndedViewerlessStreamRetention15m(t *testing.T) {
	if DefaultEndedStreamTTL != 15*time.Minute {
		t.Fatalf("DefaultEndedStreamTTL = %v, want 15m", DefaultEndedStreamTTL)
	}
	clk := newFakeClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	tlRegister(t, h, testMeta("ret15", 10, false))
	h.Flush(clk.Advance(15 * time.Second))
	h.MarkProducerDisconnected("ret15", "sess-ret15")

	var endedAt time.Time
	for i := 0; i < 600; i++ {
		h.Flush(clk.Advance(time.Second))
		if snap, err := h.Snapshot("ret15"); err == nil && snap.State == StateEnded {
			h.mu.Lock()
			endedAt = h.streams["ret15"].endedAt
			h.mu.Unlock()
			break
		}
	}
	if endedAt.IsZero() {
		t.Fatal("stream never reached ended state")
	}
	// Advance to 1s short of 15m since endedAt.
	clk.Advance(15*time.Minute - clk.Now().Sub(endedAt) - time.Second)
	h.Flush(clk.Now())
	if _, err := h.Snapshot("ret15"); err != nil {
		t.Fatalf("stream evicted before 15m viewerless retention: %v", err)
	}
	clk.Advance(time.Second)
	h.Flush(clk.Now())
	if _, err := h.Snapshot("ret15"); !errors.Is(err, ErrStreamNotFound) {
		t.Fatalf("viewerless ended stream still present at 15m: err=%v", err)
	}
}

func TestHostedRetentionAndClipConsentDefaults(t *testing.T) {
	if deviceCodeTTL != 5*time.Minute {
		t.Errorf("deviceCodeTTL = %v, want 5m", deviceCodeTTL)
	}
	if ingestTokenTTL != 24*time.Hour {
		t.Errorf("ingestTokenTTL = %v, want 24h", ingestTokenTTL)
	}
	if auth.DefaultSessionTTL != 24*time.Hour {
		t.Errorf("DefaultSessionTTL = %v, want 24h", auth.DefaultSessionTTL)
	}
	if BlockRetention != 90*24*time.Hour {
		t.Errorf("BlockRetention = %v, want 90d", BlockRetention)
	}
	t.Setenv("MUDCAST_CLIP_TTL_HOURS", "")
	if ttl := currentClipLimits().ttl; ttl != 30*24*time.Hour {
		t.Errorf("default clip TTL = %v, want 30d", ttl)
	}

	clk := newFakeClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	ps := NewPairingStore(clk.Now)
	dc, err := ps.Create(mudcast.DeviceCodeRequest{MUD: "m", Character: "c"}, "http://hub.example")
	if err != nil {
		t.Fatal(err)
	}
	if dc.ExpiresIn != 300 {
		t.Errorf("pairing ExpiresIn = %d, want 300s", dc.ExpiresIn)
	}
	info, err := ps.LookupByUserCode(dc.UserCode)
	if err != nil {
		t.Fatal(err)
	}
	if info.AllowClips || info.AllowVOD {
		t.Fatalf("pairing clip/VOD consent must default to opt-in false: %+v", info)
	}
	if _, err := ps.ApproveWithPrincipal(dc.UserCode, "handle", "github:1", mudcast.VisibilityPublic); err != nil {
		t.Fatal(err)
	}
	res, status := ps.Poll(dc.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("poll status %d", status)
	}
	if got := res.ExpiresIn; got != 24*3600 {
		t.Errorf("ingest token ExpiresIn = %d, want 86400", got)
	}

	// Default stream metadata (AllowClips omitted) refuses clip export/save.
	h := New(Config{Now: clk.Now})
	meta := testMeta("noclips", 0, false)
	meta.Retention = mudcast.RetentionPolicy{} // explicit zero default
	tlRegister(t, h, meta)
	if _, _, err := h.ExportClip("noclips"); !errors.Is(err, ErrClipsDisabled) {
		t.Fatalf("default clip policy allowed export: %v", err)
	}
}

func TestAuthMePublicJSONOmitsPrivateIdentity(t *testing.T) {
	mgr, err := auth.NewManager(auth.Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {ClientID: "id", ClientSecret: "sec"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Auth: mgr})

	for _, tc := range []struct {
		id      auth.UserIdentity
		forbid  []string
		wantHdl string
	}{
		{
			auth.UserIdentity{Provider: auth.ProviderGitHub, Subject: "42424299", Handle: "zax-gh", DisplayName: "Zax Real Name", AvatarURL: "https://avatars.example/42424299.png"},
			[]string{"42424299", "Zax Real Name", "avatars.example", `"subject"`, `"display_name"`, `"avatar_url"`, `"email"`},
			"zax-gh",
		},
	} {
		c, err := mgr.IssueSessionCookie(tc.id, true)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "http://hub.example/auth/me", nil)
		r.AddCookie(c)
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d", w.Code)
		}
		if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Errorf("Cache-Control = %q", cc)
		}
		if acao := w.Header().Get("Access-Control-Allow-Origin"); acao != "" {
			t.Errorf("unexpected ACAO on /auth/me: %q", acao)
		}
		body := w.Body.String()
		var decoded struct {
			Authenticated bool              `json:"authenticated"`
			User          map[string]string `json:"user"`
		}
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			t.Fatal(err)
		}
		if !decoded.Authenticated || decoded.User["handle"] != tc.wantHdl || decoded.User["provider"] != tc.id.Provider || len(decoded.User) != 2 {
			t.Fatalf("public session user not minimal: %+v body=%s", decoded, body)
		}
		for _, bad := range tc.forbid {
			if strings.Contains(body, bad) {
				t.Errorf("/auth/me body leaked %q: %s", bad, body)
			}
		}
	}

	// Google session public handle is a pseudonym, never the subject.
	gc, err := mgr.IssueSessionCookie(auth.UserIdentity{Provider: auth.ProviderGoogle, Subject: "999888777666", DisplayName: "gmail@example.com"}, true)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "http://hub.example/auth/me", nil)
	r.AddCookie(gc)
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	body := w.Body.String()
	if strings.Contains(body, "999888777666") || strings.Contains(body, "gmail@example.com") || !strings.Contains(body, `"handle":"google_`) {
		t.Fatalf("Google /auth/me leaked subject or email: %s", body)
	}
}

func TestBlockPrincipalRedactedInAppLogs(t *testing.T) {
	clk := newFakeClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	if _, err := h.BlockFor("broadcaster", "principal:github:987654321", "private note", "op", time.Minute); err != nil {
		t.Fatal(err)
	}
	buf := captureLogs(t)
	clk.Advance(2 * time.Minute)
	expired, _, err := h.blocks.Sweep()
	if err != nil || len(expired) != 1 {
		t.Fatalf("Sweep = expired %d, err %v; want 1 expiry", len(expired), err)
	}
	out := buf.String()
	if strings.Contains(out, "987654321") || strings.Contains(out, "github:") {
		t.Fatalf("expiry log leaked private provider subject: %s", out)
	}
	if !strings.Contains(out, "blocks: expired broadcaster principal:") {
		t.Fatalf("expiry log missing redacted audit entry: %s", out)
	}
	if got := RedactLogTarget("github:12345"); strings.Contains(got, "12345") || got == "" {
		t.Fatalf("RedactLogTarget bare principal = %q", got)
	}
	if got := RedactLogTarget("alice"); got != "alice" {
		t.Fatalf("public handle changed in log helper: %q", got)
	}
}
