package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/auth"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// cohortNATAddr is one shared egress address (TEST-NET-3). The hub keys its
// per-route rate buckets by RemoteAddr host, so every request below that uses
// it lands in the same bucket, exactly as for clients behind one NAT/proxy.
const cohortNATAddr = "203.0.2.10:443"

func decodeRateLimited(t *testing.T, rec *httptest.ResponseRecorder) (mudcast.ErrorMessage, int) {
	t.Helper()
	var body struct {
		mudcast.ErrorMessage
		RetryAfterSec int `json:"retry_after_sec"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode 429 body %q: %v", rec.Body.String(), err)
	}
	return body.ErrorMessage, body.RetryAfterSec
}

// postClipViaHandler POSTs a clip create through the real handler stack.
func postClipViaHandler(h *Hub, streamID, remoteAddr string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://hub.example/v1/streams/"+streamID+"/clips", strings.NewReader(`{}`))
	r.RemoteAddr = remoteAddr
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	return w
}

// B2/S-28a (clips half): the clips quota class exhausted by one shared
// address must answer 429 with a Retry-After header and retry_after_sec in
// the body, keeping retryable: true. The clips bucket is burst 10 refilling
// at 20/min (one token per 3s), so an empty bucket at a frozen clock waits 3s.
func TestClipCreateRateLimitHasRetryAfter(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC))
	tmp := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(tmp, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Directory: store, ClipsDir: filepath.Join(tmp, "clips"), Now: clk.Now})
	tlRegister(t, h, testMeta("retryclips", 0, true))
	if _, _, err := h.IngestFrame("retryclips", "sess-retryclips", outputFrame(t, 1, 10, "hi\n")); err != nil {
		t.Fatal(err)
	}
	h.Flush(clk.Advance(time.Second))

	for i := 0; i < 10; i++ {
		if w := postClipViaHandler(h, "retryclips", cohortNATAddr); w.Code != http.StatusCreated {
			t.Fatalf("clip %d: got %d, want 201 (%s)", i, w.Code, w.Body.String())
		}
	}
	w := postClipViaHandler(h, "retryclips", cohortNATAddr)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("11th clip: got %d, want 429 (%s)", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Retry-After"); got != "3" {
		t.Fatalf("Retry-After header = %q, want %q", got, "3")
	}
	msg, retryAfterSec := decodeRateLimited(t, w)
	if msg.Type != "error" || msg.Code != "rate_limited" || !msg.Retryable {
		t.Fatalf("429 body = %+v, want error/rate_limited/retryable", msg)
	}
	if retryAfterSec != 3 {
		t.Fatalf("retry_after_sec = %d, want 3 (header/body must agree)", retryAfterSec)
	}

	// Exhausting the clips bucket must not starve the lookup bucket.
	r := httptest.NewRequest(http.MethodGet, "http://hub.example/v1/device/lookup?code=AAAAAA", nil)
	r.RemoteAddr = cohortNATAddr
	lw := httptest.NewRecorder()
	h.Handler().ServeHTTP(lw, r)
	if lw.Code != http.StatusNotFound {
		t.Fatalf("lookup after clips exhaustion: got %d, want 404 (own bucket)", lw.Code)
	}
}

// B4/S-30: a marker (and any frame) ingested at t_now inside a 30s delay is
// beyond t_pub, so POST /v1/streams/{id}/clips must exclude it. Once the
// delay elapses and the frame publishes, a later clip includes it, proving
// the exclusion is the publication horizon rather than marker stripping.
func TestClipExcludesMarkerInsideDelayWindow(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC))
	tmp := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(tmp, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	clipsDir := filepath.Join(tmp, "clips")
	h := New(Config{Directory: store, ClipsDir: clipsDir, Now: clk.Now})
	tlRegister(t, h, testMeta("delaymarker", 30, true))

	// Published line: ingested at t0, publishAt t0+30s.
	if _, _, err := h.IngestFrame("delaymarker", "sess-delaymarker", outputFrame(t, 1, 0, "published-before-marker\n")); err != nil {
		t.Fatal(err)
	}
	h.Flush(clk.Advance(31 * time.Second))

	// Marker + output ingested at t_now=t0+31s; publishAt is t0+61s.
	marker := mudcast.Frame{Seq: 2, DtMS: 1000, Code: mudcast.CodeMarker,
		Data: mustJSON(t, mudcast.MarkerPayload{Label: "inside-delay-marker", Kind: "clip"})}
	if _, _, err := h.IngestFrame("delaymarker", "sess-delaymarker", marker); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.IngestFrame("delaymarker", "sess-delaymarker", outputFrame(t, 3, 1000, "inside-delay-output\n")); err != nil {
		t.Fatal(err)
	}

	createAndRead := func() string {
		t.Helper()
		w := postClipViaHandler(h, "delaymarker", cohortNATAddr)
		if w.Code != http.StatusCreated {
			t.Fatalf("create clip: got %d (%s)", w.Code, w.Body.String())
		}
		var created struct {
			ClipID string `json:"clip_id"`
		}
		if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(clipsDir, created.ClipID+".mcast"))
		if err != nil {
			t.Fatal(err)
		}
		// The served .mcast must be the same artifact.
		gr := httptest.NewRequest(http.MethodGet, "http://hub.example/v1/clips/"+created.ClipID+".mcast", nil)
		gr.RemoteAddr = cohortNATAddr
		gw := httptest.NewRecorder()
		h.Handler().ServeHTTP(gw, gr)
		if gw.Code != http.StatusOK || gw.Body.String() != string(data) {
			t.Fatalf("GET clip mcast: got %d, body matches file=%v", gw.Code, gw.Body.String() == string(data))
		}
		return string(data)
	}
	frameLines := func(body string) int {
		n := 0
		for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
			if strings.TrimSpace(line) != "" {
				n++
			}
		}
		return n
	}

	inside := createAndRead()
	if !strings.Contains(inside, "published-before-marker") {
		t.Fatalf("clip missing published frame:\n%s", inside)
	}
	if strings.Contains(inside, "inside-delay-marker") {
		t.Fatalf("clip leaked marker inside delay window:\n%s", inside)
	}
	if strings.Contains(inside, "inside-delay-output") {
		t.Fatalf("clip leaked output inside delay window:\n%s", inside)
	}
	if got := frameLines(inside); got != 2 {
		t.Fatalf("clip lines = %d, want 2 (header + 1 published frame):\n%s", got, inside)
	}

	// At exactly publishAt (t0+61s) the frames publish; a new clip has them.
	h.Flush(clk.Advance(30 * time.Second))
	after := createAndRead()
	if !strings.Contains(after, "inside-delay-marker") || !strings.Contains(after, "inside-delay-output") {
		t.Fatalf("clip after delay elapsed missing marker/output:\n%s", after)
	}
	if got := frameLines(after); got != 4 {
		t.Fatalf("clip lines after delay = %d, want 4 (header + 3 frames):\n%s", got, after)
	}
}

// serveCohort issues one request through the real handler from the shared
// NAT address. sameOrigin sets the Origin a same-site browser on
// hub.example would send; cookie, when non-nil, is a session cookie minted
// by the auth manager (the handler still verifies it on every request).
func serveCohort(h *Hub, method, path, body string, cookie *http.Cookie, sameOrigin bool) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	r := httptest.NewRequest(method, "http://hub.example"+path, reader)
	r.RemoteAddr = cohortNATAddr
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if sameOrigin {
		r.Header.Set("Origin", "http://hub.example")
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	return w
}

// B2/S-28a (cohort half): ten distinct onboarding clients behind one NAT
// address each complete code -> pending poll -> lookup -> approve -> token
// poll without a 429, because code/lookup/approve have independent per-route
// buckets (burst 10 each) keyed by class+host. Approval is authenticated:
// with a GitHub provider enabled the hub requires a verified session cookie
// and binds the token to the session handle, ignoring the body's
// broadcaster claim. Sessions here are minted with the manager's own
// IssueSessionCookie (the call the OAuth callback makes); no approval path
// is bypassed, and the unauthenticated probe below proves it. Synthetic
// only: no network, no real OAuth provider.
func TestPairingCohortTenClientsOneNATAddress(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC))
	mgr, err := auth.NewManager(auth.Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		Now:           clk.Now,
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {ClientID: "cid", ClientSecret: "csec"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Auth: mgr, Now: clk.Now})
	if got := mgr.EnabledProviders(); len(got) != 1 || got[0] != auth.ProviderGitHub {
		t.Fatalf("EnabledProviders = %v, want [github] so approve requires a session", got)
	}

	handles := make([]string, 10)
	cookies := make([]*http.Cookie, 10)
	for i := 0; i < 10; i++ {
		handles[i] = fmt.Sprintf("cohort-%02d", i)
		c, err := mgr.IssueSessionCookie(auth.UserIdentity{
			Provider: auth.ProviderGitHub,
			Subject:  fmt.Sprintf("cohort-subject-%02d", i),
			Handle:   handles[i],
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		cookies[i] = c
	}

	createCode := func(i int) mudcast.DeviceCodeResponse {
		t.Helper()
		body, _ := json.Marshal(mudcast.DeviceCodeRequest{
			MUD: "darkpawns.org", MUDName: "Dark Pawns",
			Character: fmt.Sprintf("Hero%02d", i), Title: "Cohort onboarding",
			BroadcasterType: mudcast.BroadcasterHuman,
			DelaySec:        30, PrivacyMode: mudcast.PrivacyHeuristic, AllowClips: true,
		})
		w := serveCohort(h, http.MethodPost, "/v1/device/code", string(body), nil, false)
		if w.Code != http.StatusOK {
			t.Fatalf("client %d code: got %d (%s)", i, w.Code, w.Body.String())
		}
		var resp mudcast.DeviceCodeResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("client %d decode code: %v", i, err)
		}
		if resp.DeviceCode == "" || resp.UserCode == "" {
			t.Fatalf("client %d code response incomplete: %+v", i, resp)
		}
		return resp
	}
	poll := func(i int, deviceCode string) (mudcast.DeviceTokenResponse, *httptest.ResponseRecorder) {
		t.Helper()
		body, _ := json.Marshal(mudcast.DeviceTokenRequest{DeviceCode: deviceCode})
		w := serveCohort(h, http.MethodPost, "/v1/device/token", string(body), nil, false)
		var resp mudcast.DeviceTokenResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("client %d decode token poll: %v", i, err)
		}
		return resp, w
	}

	// The whole cohort runs at one frozen instant, so each burst-10 bucket
	// fits exactly the ten clients and no refill hides an over-budget call.
	codes := make([]mudcast.DeviceCodeResponse, 10)
	seenUser, seenDevice, seenStream, seenToken := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	tokens := make([]string, 10)
	streamIDs := make([]string, 10)
	for i := 0; i < 10; i++ {
		codes[i] = createCode(i)
		code := codes[i]
		if seenUser[code.UserCode] || seenDevice[code.DeviceCode] {
			t.Fatalf("client %d: duplicate code issued", i)
		}
		seenUser[code.UserCode], seenDevice[code.DeviceCode] = true, true

		// Client polls before approval: pending, not an error to the cohort.
		pending, pw := poll(i, code.DeviceCode)
		if pw.Code != http.StatusBadRequest || pending.Error != "authorization_pending" {
			t.Fatalf("client %d pending poll: got %d %+v", i, pw.Code, pending)
		}

		// Lookup shows this client's own disclosure and never the device_code.
		lw := serveCohort(h, http.MethodGet, "/v1/device/lookup?code="+url.QueryEscape(code.UserCode), "", nil, false)
		if lw.Code != http.StatusOK {
			t.Fatalf("client %d lookup: got %d (%s)", i, lw.Code, lw.Body.String())
		}
		if strings.Contains(lw.Body.String(), code.DeviceCode) || strings.Contains(lw.Body.String(), `"device_code"`) {
			t.Fatalf("client %d lookup leaked device_code: %s", i, lw.Body.String())
		}
		var info DeviceLookupInfo
		if err := json.NewDecoder(lw.Body).Decode(&info); err != nil {
			t.Fatalf("client %d decode lookup: %v", i, err)
		}
		if info.Character != fmt.Sprintf("Hero%02d", i) || info.VerifiedMUD {
			t.Fatalf("client %d lookup crossed with another client or self-verified: %+v", i, info)
		}

		// Authenticated approve, strict same-origin, session cookie for this
		// client. The body's broadcaster claim must be ignored.
		approveBody, _ := json.Marshal(map[string]string{"user_code": code.UserCode, "broadcaster": "spoofed-handle"})
		aw := serveCohort(h, http.MethodPost, "/v1/device/approve", string(approveBody), cookies[i], true)
		if aw.Code != http.StatusOK {
			t.Fatalf("client %d approve: got %d (%s)", i, aw.Code, aw.Body.String())
		}
		var approved struct {
			OK       bool   `json:"ok"`
			StreamID string `json:"stream_id"`
		}
		if err := json.NewDecoder(aw.Body).Decode(&approved); err != nil || !approved.OK || approved.StreamID == "" {
			t.Fatalf("client %d approve response: %v %+v", i, err, approved)
		}
		if seenStream[approved.StreamID] {
			t.Fatalf("client %d: duplicate stream_id %q", i, approved.StreamID)
		}
		seenStream[approved.StreamID] = true
		streamIDs[i] = approved.StreamID

		// Token poll now yields this client's own ingest token.
		tok, tw := poll(i, code.DeviceCode)
		if tw.Code != http.StatusOK {
			t.Fatalf("client %d token poll: got %d (%s)", i, tw.Code, tw.Body.String())
		}
		if !strings.HasPrefix(tok.AccessToken, "mc_ingest_") || tok.Broadcaster != handles[i] || tok.StreamID != approved.StreamID {
			t.Fatalf("client %d token bound wrong (session handle must win): %+v", i, tok)
		}
		if seenToken[tok.AccessToken] {
			t.Fatalf("client %d: duplicate token issued", i)
		}
		seenToken[tok.AccessToken] = true
		tokens[i] = tok.AccessToken
	}
	if len(seenUser) != 10 || len(seenDevice) != 10 || len(seenStream) != 10 || len(seenToken) != 10 {
		t.Fatalf("cohort issued duplicates: user=%d device=%d stream=%d token=%d",
			len(seenUser), len(seenDevice), len(seenStream), len(seenToken))
	}
	for i, tok := range tokens {
		grant, ok := h.Pairing().ValidateToken(tok)
		if !ok || grant.Broadcaster != handles[i] || grant.StreamID != streamIDs[i] {
			t.Fatalf("client %d token does not validate to its grant: ok=%v grant=%+v", i, ok, grant)
		}
	}

	// The cohort exactly fills the code bucket: an 11th code from the same
	// NAT is limited, with Retry-After (empty bucket, 20/min => 3s).
	body, _ := json.Marshal(mudcast.DeviceCodeRequest{MUD: "darkpawns.org", Character: "HeroExtra"})
	w := serveCohort(h, http.MethodPost, "/v1/device/code", string(body), nil, false)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "3" {
		t.Fatalf("11th code: got %d Retry-After %q, want 429/3", w.Code, w.Header().Get("Retry-After"))
	}
	// Auth is not bypassed: with the approve bucket refilled by 3s (one token
	// at 20/min), an approve carrying no session cookie is refused with 401
	// before any pairing state is consulted, even for a real user code.
	clk.Advance(3 * time.Second)
	probeBody, _ := json.Marshal(map[string]string{"user_code": codes[0].UserCode, "broadcaster": "spoofed-handle"})
	if w := serveCohort(h, http.MethodPost, "/v1/device/approve", string(probeBody), nil, true); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated approve: got %d, want 401 (%s)", w.Code, w.Body.String())
	}
	// ...while the verify route has its own bucket and is not starved by the
	// exhausted code/lookup/approve buckets: it reaches the handler (503 here
	// because this hub has no directory store) instead of answering 429.
	vw := serveCohort(h, http.MethodPost, "/v1/muds/verify", `{"domain":""}`, nil, false)
	if vw.Code == http.StatusTooManyRequests {
		t.Fatalf("verify starved by pairing buckets: got 429 (%s)", vw.Body.String())
	}
	if vw.Code != http.StatusServiceUnavailable {
		t.Fatalf("verify after cohort: got %d, want 503 directory_unavailable (%s)", vw.Code, vw.Body.String())
	}
}
