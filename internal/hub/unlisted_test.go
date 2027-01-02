package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mudcast/mudcast/internal/auth"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Synthetic end-to-end checks for unlisted visibility: an authenticated
// broadcaster approves a pairing as unlisted, and the broadcast is reachable
// only through its share link — never through the directory, the Watch page,
// handle redirects, badges, clip lists or webhook announcements. Nothing here
// leaves loopback: fake clock, fake OAuth provider, in-memory recorder.

// oauthTestHub is a hub with one fake GitHub provider, a file-backed directory
// and clips dir, and a webhook recorder.
type oauthTestHub struct {
	hub      *Hub
	clk      *fakeClock
	srv      *httptest.Server
	provider *httptest.Server
	rec      *webhookRecorder
}

func newOAuthTestHub(t *testing.T) *oauthTestHub {
	t.Helper()
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "gh-token-123"})
		case "/user":
			if r.Header.Get("Authorization") != "Bearer gh-token-123" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": 42, "login": "zax-gh", "name": "Zax"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)

	mgr, err := auth.NewManager(auth.Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		HTTPClient:    provider.Client(),
		Now:           clk.Now,
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {
				ClientID:     "cid",
				ClientSecret: "csec",
				RedirectURL:  "http://127.0.0.1/auth/github/callback",
				AuthURL:      provider.URL + "/authorize",
				TokenURL:     provider.URL + "/token",
				UserInfoURL:  provider.URL + "/user",
			},
		},
	})
	if err != nil {
		t.Fatalf("auth.NewManager: %v", err)
	}

	tmp := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(tmp, "directory.json"))
	if err != nil {
		t.Fatalf("OpenFileStore: %v", err)
	}
	rec := newWebhookRecorder()
	whSrv := httptest.NewServer(rec)
	t.Cleanup(whSrv.Close)

	h := New(Config{
		Auth:              mgr,
		Directory:         store,
		ClipsDir:          filepath.Join(tmp, "clips"),
		PublicBaseURL:     "https://hub.example",
		Now:               clk.Now,
		RequireAuth:       true,
		Webhooks:          []WebhookConfig{{URL: whSrv.URL + "/json", Format: "json"}},
		WebhookHTTPClient: whSrv.Client(),
	})
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)
	return &oauthTestHub{hub: h, clk: clk, srv: srv, provider: provider, rec: rec}
}

// signIn completes the fake GitHub flow once and returns a client holding the
// session cookie (the same shape as auth_http_test.go).
func (o *oauthTestHub) signIn(t *testing.T) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	loginResp, err := client.Get(o.srv.URL + "/auth/github/login?return_to=%2Fpair")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	loginResp.Body.Close()
	loc, err := url.Parse(loginResp.Header.Get("Location"))
	if err != nil || loc.Query().Get("state") == "" {
		t.Fatalf("login redirect missing state: %v %q", err, loginResp.Header.Get("Location"))
	}
	cbResp, err := client.Get(o.srv.URL + "/auth/github/callback?code=auth-code-xyz&state=" + url.QueryEscape(loc.Query().Get("state")))
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusFound {
		t.Fatalf("callback status %d", cbResp.StatusCode)
	}
	return client
}

type approvedPairing struct {
	lookup  map[string]any
	approve map[string]any
	token   *mudcast.DeviceTokenResponse
}

// approve requests a device code with req as the client's disclosure, approves
// it in client's signed-in session with the given visibility, and polls the
// token. It returns the lookup body, the approve body and the token response.
func (o *oauthTestHub) approve(t *testing.T, client *http.Client, req mudcast.DeviceCodeRequest, visibility string) approvedPairing {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	codeResp, err := mudcast.RequestDeviceCode(ctx, o.srv.Client(), o.srv.URL, req)
	if err != nil {
		t.Fatalf("RequestDeviceCode: %v", err)
	}

	lookupResp, err := o.srv.Client().Get(o.srv.URL + "/v1/device/lookup?code=" + url.QueryEscape(codeResp.UserCode))
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	defer lookupResp.Body.Close()
	var lookup map[string]any
	if lookupResp.StatusCode != http.StatusOK {
		t.Fatalf("lookup status %d", lookupResp.StatusCode)
	}
	if err := json.NewDecoder(lookupResp.Body).Decode(&lookup); err != nil {
		t.Fatalf("decode lookup: %v", err)
	}

	payload, _ := json.Marshal(map[string]string{
		"user_code":   codeResp.UserCode,
		"broadcaster": "ignored-when-signed-in",
		"visibility":  visibility,
	})
	var approve map[string]any
	if resp := postJSON(t, client, o.srv.URL+"/v1/device/approve", json.RawMessage(payload), &approve); resp.StatusCode != http.StatusOK || approve["ok"] != true {
		t.Fatalf("approve status %d body %+v", resp.StatusCode, approve)
	}

	tokResp, err := mudcast.PollDeviceToken(ctx, o.srv.Client(), o.srv.URL, codeResp.DeviceCode)
	if err != nil {
		t.Fatalf("PollDeviceToken: %v", err)
	}
	if tokResp.AccessToken == "" {
		t.Fatalf("no access token: %+v", tokResp)
	}
	return approvedPairing{lookup: lookup, approve: approve, token: tokResp}
}

// goLive registers the token's stream over the ingest WebSocket, emits one
// output line, advances past the delay and flushes so the line is published.
// The producer is closed when the test ends.
func (o *oauthTestHub) goLive(t *testing.T, tok *mudcast.DeviceTokenResponse, delaySec int) (*mudcast.Producer, string) {
	t.Helper()
	ctx := context.Background()
	meta := testMeta(tok.StreamID, delaySec, true)
	meta.MUD = "darkpawns"
	meta.MUDName = "Dark Pawns"
	meta.Character = "Pippin"
	meta.Title = "Quiet practice"
	p, err := mudcast.DialWSWithToken(ctx, ingestURL(o.srv), tok.AccessToken, meta)
	if err != nil {
		t.Fatalf("DialWSWithToken: %v", err)
	}
	t.Cleanup(func() { _ = p.Close(ctx, "") })
	if err := p.EmitOutput(ctx, []byte("A quiet room.\n"), ""); err != nil {
		t.Fatalf("EmitOutput: %v", err)
	}
	// The producer writes asynchronously: wait until the hub has queued the
	// frame before moving the fake clock, so its publish time is fixed.
	o.awaitPending(t, tok.StreamID)
	o.clk.Advance(time.Duration(delaySec+1) * time.Second)
	o.hub.Flush(o.clk.Now())
	return p, tok.StreamID
}

// awaitPending spins (real time, bounded) until streamID has a queued frame.
func (o *oauthTestHub) awaitPending(t *testing.T, streamID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		o.hub.mu.Lock()
		s := o.hub.streams[streamID]
		n := 0
		if s != nil {
			n = s.pendingLen()
		}
		o.hub.mu.Unlock()
		if n > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("stream %s never queued a frame", streamID)
}

func getJSON(t *testing.T, client *http.Client, url string, out any) *http.Response {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decode %s: %v", url, err)
		}
	}
	return resp
}

// getRaw performs a GET and returns the status and the whole body.
func getRaw(t *testing.T, client *http.Client, url string) (int, http.Header, string) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

// postJSON sends body same-origin (the hub's own origin) and decodes out.
func postJSON(t *testing.T, client *http.Client, url string, body any, out any) *http.Response {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://"+req.Host)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decode %s: %v", url, err)
		}
	}
	return resp
}

// noRedirectGet performs a GET that returns the redirect itself.
func noRedirectGet(t *testing.T, url string) *http.Response {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	resp.Body.Close()
	return resp
}

func wsjsonRead(ctx context.Context, conn *websocket.Conn, v any) error {
	_, reader, err := conn.Reader(ctx)
	if err != nil {
		return err
	}
	return json.NewDecoder(reader).Decode(v)
}

func firstLine(b string) string {
	if i := strings.IndexByte(b, '\n'); i >= 0 {
		return b[:i]
	}
	return b
}

func TestUnlistedPairingEndToEnd(t *testing.T) {
	o := newOAuthTestHub(t)
	client := o.signIn(t)

	// 1. The client may only hint; the hub normalises it for the page to pre-select,
	//    the broadcaster's approval is what counts, and the token carries it back.
	ap := o.approve(t, client, mudcast.DeviceCodeRequest{
		MUD: "darkpawns", MUDName: "Dark Pawns", Character: "Pippin", Title: "Quiet practice",
		DelaySec: 5, PrivacyMode: "heuristic", AllowClips: true, Visibility: " Unlisted ",
	}, "unlisted")
	if ap.lookup["visibility"] != "unlisted" {
		t.Fatalf("lookup visibility = %v, want the normalised unlisted hint", ap.lookup["visibility"])
	}
	if ap.approve["visibility"] != "unlisted" {
		t.Fatalf("approve visibility = %v, want unlisted", ap.approve["visibility"])
	}
	if ap.token.Visibility != "unlisted" {
		t.Fatalf("token visibility = %q, want unlisted so the client can say so", ap.token.Visibility)
	}
	// Existing consent and delay disclosure are untouched by the new field.
	if ap.lookup["allow_clips"] != true || ap.lookup["delay_sec"] != float64(5) || ap.lookup["privacy_mode"] != "heuristic" || ap.lookup["verified_mud"] != false {
		t.Fatalf("consent/delay disclosure changed: %+v", ap.lookup)
	}
	// The share link is the capability: an unlisted id carries an unguessable suffix.
	if _, suffix, ok := strings.Cut(ap.token.StreamID, "pippin-"); !ok || len(suffix) != unlistedStreamIDBytes*2 {
		t.Fatalf("unlisted stream id %q lacks a %d-hex suffix", ap.token.StreamID, unlistedStreamIDBytes*2)
	}

	_, streamID := o.goLive(t, ap.token, 5)

	// 2. The directory and the Watch page list never include it.
	var listed []map[string]any
	if resp := getJSON(t, o.srv.Client(), o.srv.URL+"/v1/streams", &listed); resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("/v1/streams lost Cache-Control: no-store")
	}
	for _, s := range listed {
		if s["stream_id"] == streamID {
			t.Fatalf("unlisted stream %q appears in /v1/streams", streamID)
		}
	}

	// 3. By id (the share link) it resolves, says it is unlisted, and is a
	//    CORS-enabled consumer read like the list.
	status, hdr, body := getRaw(t, o.srv.Client(), o.srv.URL+"/v1/streams/"+streamID)
	if status != http.StatusOK || !strings.Contains(body, `"visibility":"unlisted"`) || !strings.Contains(body, `"title":"Quiet practice"`) {
		t.Fatalf("by-id summary status %d: %s", status, body)
	}
	// Like the list, it is a wildcard-CORS consumer read (and never cached).
	if hdr.Get("Cache-Control") != "no-store" || hdr.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("by-id headers: %v", hdr)
	}
	corsReq, _ := http.NewRequest(http.MethodOptions, o.srv.URL+"/v1/streams/"+streamID, nil)
	corsReq.Header.Set("Origin", "https://viewer.example")
	corsResp, err := o.srv.Client().Do(corsReq)
	if err != nil {
		t.Fatal(err)
	}
	corsResp.Body.Close()
	if corsResp.StatusCode != http.StatusNoContent || corsResp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("by-id preflight status %d CORS %q", corsResp.StatusCode, corsResp.Header.Get("Access-Control-Allow-Origin"))
	}
	if status, _, _ := getRaw(t, o.srv.Client(), o.srv.URL+"/v1/streams/nope-nope-nope"); status != http.StatusNotFound {
		t.Fatalf("unknown id status %d, want 404", status)
	}

	// 4. The Watch page's socket: reachable by link, and honest about it.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsBase := "ws" + strings.TrimPrefix(o.srv.URL, "http")
	vconn, _, err := websocket.Dial(ctx, wsBase+"/v1/watch/"+streamID, nil)
	if err != nil {
		t.Fatalf("watch dial: %v", err)
	}
	defer vconn.Close(websocket.StatusNormalClosure, "bye")
	var env mudcast.WatchEnvelope
	if err := wsjsonRead(ctx, vconn, &env); err != nil {
		t.Fatalf("watch init: %v", err)
	}
	if env.Type != "init" || env.Init == nil || env.Init.Visibility != "unlisted" || env.Init.Meta.Title != "Quiet practice" {
		t.Fatalf("init envelope = %+v", env)
	}
	if len(env.Init.Scrollback) != 1 || env.Init.Scrollback[0] != "A quiet room.\n" {
		t.Fatalf("scrollback = %q", env.Init.Scrollback)
	}

	// 5. Handle redirects promote listed streams only.
	for _, path := range []string{"/live/zax-gh", "/@zax-gh", "/live/pippin"} {
		r := noRedirectGet(t, o.srv.URL+path)
		if loc := r.Header.Get("Location"); loc != "/" {
			t.Fatalf("%s Location = %q, want / (never the unlisted stream)", path, loc)
		}
	}

	// 6. No announcement: stream.live is held back for an unlisted broadcast.
	o.hub.Flush(o.clk.Now())
	time.Sleep(80 * time.Millisecond)
	if got := o.rec.count(); got != 0 {
		t.Fatalf("stream.live announced an unlisted stream %d time(s)", got)
	}

	// 7. Clips: link-only like the stream, never listed, never announced.
	var created map[string]any
	if resp := postJSON(t, o.srv.Client(), o.srv.URL+"/v1/streams/"+streamID+"/clips", map[string]string{"title": "Quiet clip"}, &created); resp.StatusCode != http.StatusCreated {
		t.Fatalf("clip create status %d: %+v", resp.StatusCode, created)
	}
	clipID, _ := created["clip_id"].(string)
	if created["visibility"] != "unlisted" || clipID == "" {
		t.Fatalf("clip create body = %+v", created)
	}
	if recJSON, _ := created["record"].(map[string]any); recJSON["unlisted"] != true {
		t.Fatalf("clip record not marked unlisted: %+v", created["record"])
	}
	var clips []map[string]any
	getJSON(t, o.srv.Client(), o.srv.URL+"/v1/clips", &clips)
	for _, c := range clips {
		if c["clip_id"] == clipID {
			t.Fatalf("unlisted clip %s appears in /v1/clips", clipID)
		}
	}
	status, _, page := getRaw(t, o.srv.Client(), o.srv.URL+"/clip/"+clipID)
	if status != http.StatusOK || !strings.Contains(page, "Unlisted clip") || !strings.Contains(page, "not shown in Recent Clips") {
		t.Fatalf("clip page status %d; unlisted note present: %v", status, strings.Contains(page, "Unlisted clip"))
	}
	status, _, mcast := getRaw(t, o.srv.Client(), o.srv.URL+"/v1/clips/"+clipID+".mcast")
	if status != http.StatusOK || !strings.Contains(firstLine(mcast), `"visibility":"unlisted"`) {
		t.Fatalf("clip .mcast status %d header %s", status, firstLine(mcast))
	}
	status, _, export := getRaw(t, o.srv.Client(), o.srv.URL+"/v1/streams/"+streamID+"/clip.mcast")
	if status != http.StatusOK || !strings.Contains(firstLine(export), `"visibility":"unlisted"`) {
		t.Fatalf("clip export status %d header %s", status, firstLine(export))
	}
	time.Sleep(80 * time.Millisecond)
	if got := o.rec.count(); got != 0 {
		t.Fatalf("clip.created announced an unlisted clip (%d webhook(s))", got)
	}

	// 8. A later hello under the same grant (resume or restart) stays unlisted,
	//    and an unauthenticated producer cannot take the id over.
	if s := o.hub.streams[streamID]; s == nil || !s.unlisted() {
		t.Fatal("stream is not unlisted")
	}
	p2, err := mudcast.DialWSWithToken(ctx, ingestURL(o.srv), ap.token.AccessToken, testMeta(streamID, 5, true))
	if err != nil {
		t.Fatalf("second dial: %v", err)
	}
	defer p2.Close(ctx, "")
	if s := o.hub.streams[streamID]; s == nil || !s.unlisted() || s.visibility != "unlisted" {
		t.Fatal("restart under the same grant lost the unlisted visibility")
	}
	for _, s := range o.hub.Streams() {
		if s.StreamID == streamID {
			t.Fatal("restart listed the unlisted stream")
		}
	}
	if _, err := o.hub.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: testMeta(streamID, 5, true)}); err != ErrUnauthorized {
		t.Fatalf("unauthenticated hello on an auth-bound stream: %v", err)
	}
}

func TestUnlistedHiddenBeforePublicationStart(t *testing.T) {
	o := newOAuthTestHub(t)
	ap := o.approve(t, o.signIn(t), mudcast.DeviceCodeRequest{MUD: "m", Character: "c"}, "unlisted")

	ctx := context.Background()
	p, err := mudcast.DialWSWithToken(ctx, ingestURL(o.srv), ap.token.AccessToken, testMeta(ap.token.StreamID, 30, true))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx, "")
	_ = p.EmitOutput(ctx, []byte("hidden until published\n"), "")
	o.awaitPending(t, ap.token.StreamID)

	// Inside the delay: not in the list, not by id, and the watch snapshot is
	// the bare "starting" one (it names only the id, the terminal and the
	// capability labels, plus the honest visibility).
	if status, _, _ := getRaw(t, o.srv.Client(), o.srv.URL+"/v1/streams/"+ap.token.StreamID); status != http.StatusNotFound {
		t.Fatalf("by-id before publication start status %d, want 404", status)
	}
	if _, err := o.hub.StreamByID(ap.token.StreamID); err != ErrStreamNotFound {
		t.Fatalf("StreamByID before publication start: %v", err)
	}
	snap, err := o.hub.Snapshot(ap.token.StreamID)
	if err != nil || snap.State != StateStarting || snap.Meta.Title != "" || snap.Visibility != "unlisted" {
		t.Fatalf("pre-start snapshot = %+v err=%v", snap, err)
	}
	o.hub.Flush(o.clk.Now())
	for _, s := range o.hub.Streams() {
		if s.StreamID == ap.token.StreamID {
			t.Fatal("listed before publication start")
		}
	}
	o.clk.Advance(31 * time.Second)
	o.hub.Flush(o.clk.Now())
	if _, err := o.hub.StreamByID(ap.token.StreamID); err != nil {
		t.Fatalf("StreamByID after publication start: %v", err)
	}
	for _, s := range o.hub.Streams() {
		if s.StreamID == ap.token.StreamID {
			t.Fatal("listed after publication start")
		}
	}
}

func TestPublicIsTheDefaultVisibility(t *testing.T) {
	o := newOAuthTestHub(t)
	client := o.signIn(t)

	for _, tc := range []struct {
		name, hint, choice, want string
	}{
		{"no hint, no choice", "", "", "public"},
		{"unlisted hint but approved without a choice", "unlisted", "", "public"},
		{"unknown choice fails closed to public", "", "hidden", "public"},
		{"explicit public", "", "public", "public"},
		{"explicit unlisted", "", "unlisted", "unlisted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ap := o.approve(t, client, mudcast.DeviceCodeRequest{MUD: "m", Character: "c", Visibility: tc.hint}, tc.choice)
			if ap.approve["visibility"] != tc.want || ap.token.Visibility != tc.want {
				t.Fatalf("approve=%v token=%q, want %s", ap.approve["visibility"], ap.token.Visibility, tc.want)
			}
			_, suffix, _ := strings.Cut(ap.token.StreamID, "c-")
			if tc.want == "public" && len(suffix) != 6 {
				t.Fatalf("public stream id %q should keep the short suffix", ap.token.StreamID)
			}
			if tc.want == "unlisted" && len(suffix) != unlistedStreamIDBytes*2 {
				t.Fatalf("unlisted stream id %q should carry the long suffix", ap.token.StreamID)
			}
		})
	}

	// A public approval is listed like every stream before unlisted existed,
	// and it is announced.
	ap := o.approve(t, client, mudcast.DeviceCodeRequest{MUD: "m", Character: "listed"}, "public")
	_, streamID := o.goLive(t, ap.token, 2)
	var listed []map[string]any
	getJSON(t, o.srv.Client(), o.srv.URL+"/v1/streams", &listed)
	found := false
	for _, s := range listed {
		if s["stream_id"] == streamID {
			found = true
			if s["visibility"] != "public" {
				t.Fatalf("listed summary visibility = %v", s["visibility"])
			}
		}
	}
	if !found {
		t.Fatalf("public stream %q missing from /v1/streams", streamID)
	}
	delivered := o.rec.waitFor(t, 1, 3*time.Second)
	if len(delivered) == 0 || !strings.Contains(string(delivered[0].Body), `"event":"stream.live"`) {
		t.Fatalf("public stream was not announced: %+v", delivered)
	}
	// ...and its handle redirect resolves.
	r := noRedirectGet(t, o.srv.URL+"/live/zax-gh")
	if loc := r.Header.Get("Location"); !strings.Contains(loc, streamID) {
		t.Fatalf("public handle redirect = %q, want the stream", loc)
	}
}

func TestPairingLookupNormalisesVisibilityHint(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	store := NewPairingStore(clk.Now)
	for _, tc := range []struct{ hint, want string }{
		{"", "public"}, {"public", "public"}, {"PUBLIC", "public"}, {"unlisted", "unlisted"},
		{"  Unlisted\t", "unlisted"}, {"bogus", "public"}, {"unlisted,public", "public"},
	} {
		dc, err := store.Create(mudcast.DeviceCodeRequest{MUD: "m", Character: "c", Visibility: tc.hint}, "http://127.0.0.1:8787")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		info, err := store.LookupByUserCode(dc.UserCode)
		if err != nil {
			t.Fatalf("LookupByUserCode: %v", err)
		}
		if info.Visibility != tc.want {
			t.Fatalf("hint %q -> lookup visibility %q, want %q", tc.hint, info.Visibility, tc.want)
		}
	}
	// The lookup body always carries the field, so the page never has to guess.
	h := New(Config{Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	dc, _ := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "m", Character: "c"}, srv.URL)
	_, _, body := getRaw(t, srv.Client(), srv.URL+"/v1/device/lookup?code="+url.QueryEscape(dc.UserCode))
	if !strings.Contains(body, `"visibility":"public"`) {
		t.Fatalf("lookup body lacks explicit public visibility: %s", body)
	}
}

func TestUnlistedRequiresSignedInApprovalWhenProvidersConfigured(t *testing.T) {
	o := newOAuthTestHub(t)
	ctx := context.Background()
	codeResp, err := mudcast.RequestDeviceCode(ctx, o.srv.Client(), o.srv.URL, mudcast.DeviceCodeRequest{MUD: "m", Character: "c", Visibility: "unlisted"})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]string{"user_code": codeResp.UserCode, "broadcaster": "anon", "visibility": "unlisted"})
	req, _ := http.NewRequest(http.MethodPost, o.srv.URL+"/v1/device/approve", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", o.srv.URL)
	resp, err := o.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated unlisted approve status %d, want 401", resp.StatusCode)
	}
	// The code is still pending for the signed-in approver.
	tok, _ := mudcast.PollDeviceToken(ctx, o.srv.Client(), o.srv.URL, codeResp.DeviceCode)
	if tok.Error != "authorization_pending" {
		t.Fatalf("poll after refused approve = %+v", tok)
	}
}

func TestUnlistedOnHubWithoutProvidersAndOnUnauthenticatedIngest(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	// Dev hub (no sign-in configured): the choice is honoured with a typed name.
	dc, _ := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "m", Character: "c"}, srv.URL)
	if _, err := h.Pairing().ApproveWithVisibility(dc.UserCode, "tester", "unlisted"); err != nil {
		t.Fatalf("ApproveWithVisibility: %v", err)
	}
	tok, status := h.Pairing().Poll(dc.DeviceCode)
	if status != http.StatusOK || tok.Visibility != "unlisted" {
		t.Fatalf("poll status %d visibility %q", status, tok.Visibility)
	}
	// Approve without a choice stays public, as every existing caller expects.
	dc2, _ := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "m", Character: "c"}, srv.URL)
	if _, err := h.Pairing().Approve(dc2.UserCode, "tester"); err != nil {
		t.Fatal(err)
	}
	if tok2, status := h.Pairing().Poll(dc2.DeviceCode); status != http.StatusOK || tok2.Visibility != "public" {
		t.Fatalf("Approve poll status %d visibility %q", status, tok2.Visibility)
	}
	// Unauthenticated ingest (no token) is listed, as before: visibility is
	// only ever bound through an approved grant.
	if _, err := h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: testMeta("anon-stream", 0, true)}); err != nil {
		t.Fatal(err)
	}
	h.Flush(clk.Now())
	ids := map[string]bool{}
	for _, s := range h.Streams() {
		ids[s.StreamID] = true
		if s.Visibility != "public" {
			t.Fatalf("unauthenticated stream visibility = %q", s.Visibility)
		}
	}
	if !ids["anon-stream"] {
		t.Fatal("unauthenticated stream not listed")
	}
	snap, _ := h.Snapshot("anon-stream")
	if snap.Visibility != "public" {
		t.Fatalf("snapshot visibility = %q", snap.Visibility)
	}
}

func TestClipStoreHoldsUnlistedClipsBack(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "directory.json")
	store, err := directory.OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, rec := range []directory.ClipRecord{
		{ClipID: "pub1", MUD: "m", Title: "Public", CreatedAt: now.Add(-time.Minute)},
		{ClipID: "hid1", MUD: "m", Title: "Hidden", CreatedAt: now, Unlisted: true},
	} {
		if err := store.SaveClip(rec); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.ListClips("", 10)
	if err != nil || len(list) != 1 || list[0].ClipID != "pub1" {
		t.Fatalf("ListClips = %+v err=%v, want only pub1", list, err)
	}
	if limited, _ := store.ListClips("", 1); len(limited) != 1 || limited[0].ClipID != "pub1" {
		t.Fatalf("ListClips limit 1 = %+v, want pub1 (unlisted must not consume the limit)", limited)
	}
	if got, ok, _ := store.GetClip("hid1"); !ok || !got.Unlisted {
		t.Fatalf("GetClip(hid1) = %+v %v, want the unlisted record by id", got, ok)
	}
	// Persistence round-trips the flag.
	reopened, err := directory.OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := reopened.GetClip("hid1"); !ok || !got.Unlisted {
		t.Fatalf("reopened GetClip(hid1) = %+v %v", got, ok)
	}
	if list, _ := reopened.ListClips("", 10); len(list) != 1 {
		t.Fatalf("reopened ListClips = %+v", list)
	}
}

func TestBadgeIgnoresUnlistedStreams(t *testing.T) {
	o := newOAuthTestHub(t)
	ap := o.approve(t, o.signIn(t), mudcast.DeviceCodeRequest{MUD: "badge.example", Character: "c"}, "unlisted")
	o.goLive(t, ap.token, 1)
	status, _, body := getRaw(t, o.srv.Client(), o.srv.URL+"/v1/muds/badge/badge.svg")
	if status != http.StatusOK {
		t.Fatalf("badge status %d", status)
	}
	if strings.Contains(body, "LIVE ·") || strings.Contains(body, `status: live`) {
		t.Fatalf("badge announces an unlisted stream:\n%s", body)
	}
	// Control: the same hub does light up for a public stream on the same MUD.
	ap2 := o.approve(t, o.signIn(t), mudcast.DeviceCodeRequest{MUD: "public.example", Character: "c"}, "public")
	o.goLive(t, ap2.token, 1)
	_, _, body = getRaw(t, o.srv.Client(), o.srv.URL+"/v1/muds/public/badge.svg")
	if !strings.Contains(body, "LIVE ·") {
		t.Fatalf("control: public stream not shown live on its badge:\n%s", body)
	}
}

func TestWebhookDispatcherRefusesUnlisted(t *testing.T) {
	rec := newWebhookRecorder()
	whSrv := httptest.NewServer(rec)
	defer whSrv.Close()
	d := newWebhookDispatcher([]WebhookConfig{{URL: whSrv.URL}}, whSrv.Client())
	defer close(d.queue)
	d.EmitStreamLive(mudcast.StreamSummary{StreamID: "u", Visibility: "unlisted"}, "", time.Now())
	d.EmitClipCreated(directory.ClipRecord{ClipID: "c", Unlisted: true}, "MUD", "https://hub.example/clip/c", "", time.Now())
	d.EmitStreamLive(mudcast.StreamSummary{StreamID: "p", Visibility: "public"}, "", time.Now())
	delivered := rec.waitFor(t, 1, 3*time.Second)
	time.Sleep(50 * time.Millisecond)
	if n := rec.count(); n != 1 {
		t.Fatalf("webhooks = %d, want only the public stream", n)
	}
	if len(delivered) == 0 || !strings.Contains(string(delivered[0].Body), `"stream_id":"p"`) {
		t.Fatalf("the one delivery was not the public stream: %+v", delivered)
	}
}

func TestApproveBodyVisibilityIsNormalisedOnTheWire(t *testing.T) {
	// The approve handler normalises whatever JSON shape arrives: absent, null,
	// wrong type or garbage all mean public — never a 500, never unlisted by accident.
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	for _, tc := range []struct {
		body   string
		status int
		want   string
	}{
		{`{"user_code":"%s","broadcaster":"t"}`, http.StatusOK, "public"},
		{`{"user_code":"%s","broadcaster":"t","visibility":null}`, http.StatusOK, "public"},
		{`{"user_code":"%s","broadcaster":"t","visibility":"hidden","broadcaster":"t"}`, http.StatusOK, "public"},
		{`{"user_code":"%s","broadcaster":"t","visibility":" UNLISTED "}`, http.StatusOK, "unlisted"},
		// A wrong type is malformed input, refused as such (the code stays pending).
		{`{"user_code":"%s","broadcaster":"t","visibility":123}`, http.StatusBadRequest, ""},
	} {
		dc, _ := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "m", Character: "c"}, srv.URL)
		payload := fmt.Sprintf(tc.body, dc.UserCode)
		var out map[string]any
		resp := postJSON(t, srv.Client(), srv.URL+"/v1/device/approve", json.RawMessage(payload), &out)
		if resp.StatusCode != tc.status || (tc.want != "" && out["visibility"] != tc.want) {
			t.Fatalf("body %s -> status %d %+v", payload, resp.StatusCode, out)
		}
	}
}

func TestExportClipHeaderCarriesUnlistedOnlyWhenUnlisted(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	if _, err := h.RegisterStream(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: testMeta("public-export", 0, true)}); err != nil {
		t.Fatal(err)
	}
	h.Flush(clk.Now())
	header, _, err := h.ExportClip("public-export")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(header)
	if strings.Contains(string(raw), "visibility") || header.Visibility != "" {
		t.Fatalf("public clip header carries visibility: %s", raw)
	}
}
