package hub

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

type capturedWebhook struct {
	Path      string
	Signature string
	Body      []byte
}

type webhookRecorder struct {
	mu   sync.Mutex
	reqs []capturedWebhook
	ch   chan capturedWebhook
}

func newWebhookRecorder() *webhookRecorder {
	return &webhookRecorder{
		ch: make(chan capturedWebhook, 32),
	}
}

func (r *webhookRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	_ = req.Body.Close()
	c := capturedWebhook{
		Path:      req.URL.Path,
		Signature: req.Header.Get("X-MUDcast-Signature"),
		Body:      body,
	}
	r.mu.Lock()
	r.reqs = append(r.reqs, c)
	r.mu.Unlock()
	select {
	case r.ch <- c:
	default:
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r *webhookRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

func (r *webhookRecorder) waitFor(t *testing.T, n int, timeout time.Duration) []capturedWebhook {
	t.Helper()
	deadline := time.After(timeout)
	for {
		r.mu.Lock()
		if len(r.reqs) >= n {
			out := make([]capturedWebhook, len(r.reqs))
			copy(out, r.reqs)
			r.mu.Unlock()
			return out
		}
		r.mu.Unlock()
		select {
		case <-r.ch:
		case <-deadline:
			t.Fatalf("timed out waiting for %d webhook deliveries (got %d)", n, r.count())
		}
	}
}

func verifyHMAC(t *testing.T, body []byte, secret, gotHeader string) {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotHeader != want {
		t.Fatalf("HMAC mismatch: got %q, want %q", gotHeader, want)
	}
}

func TestClipCardPNGAndOGTags(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC))
	tmp := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(tmp, "directory.json"))
	if err != nil {
		t.Fatalf("OpenFileStore: %v", err)
	}
	clipsDir := filepath.Join(tmp, "clips")

	h := New(Config{
		Directory:     store,
		ClipsDir:      clipsDir,
		PublicBaseURL: "https://mudcast.org",
		Now:           clk.Now,
	})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	_, err = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta: mudcast.StreamMeta{
			StreamID:        "dp-pippin",
			SessionID:       "sess-png",
			Title:           "Dragon Ambush at Dawn",
			MUD:             "darkpawns",
			MUDName:         "Dark Pawns",
			Broadcaster:     "pawn",
			BroadcasterType: mudcast.BroadcasterAI,
			Character:       "Pippin",
			DelaySec:        0,
			Retention:       mudcast.RetentionPolicy{AllowClips: true},
		},
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	lineData, _ := json.Marshal("\x1b[31mA crimson dragon swoops over the bazaar!\x1b[0m\n\nYou draw your iron dagger.\n")
	if _, _, err := h.IngestFrame("dp-pippin", "sess-png", mudcast.Frame{
		Seq:  1,
		DtMS: 250,
		Code: mudcast.CodeOutput,
		Data: lineData,
	}); err != nil {
		t.Fatalf("IngestFrame: %v", err)
	}
	h.Flush(clk.Now())

	createResp, err := srv.Client().Post(srv.URL+"/v1/streams/dp-pippin/clips", "application/json", strings.NewReader(`{"title":"Dragon Ambush"}`))
	if err != nil {
		t.Fatalf("POST create clip: %v", err)
	}
	defer createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", createResp.StatusCode)
	}
	var created struct {
		ClipID     string `json:"clip_id"`
		ClipURL    string `json:"clip_url"`
		CardURL    string `json:"card_url"`
		CardPNGURL string `json:"card_png_url"`
	}
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.CardPNGURL != "/v1/clips/"+created.ClipID+"/card.png" {
		t.Fatalf("unexpected card_png_url: %q", created.CardPNGURL)
	}

	// GET /v1/clips/{id}/card.png returns a valid 1200x630 PNG without wildcard CORS and with Cache-Control.
	pngResp, err := srv.Client().Get(srv.URL + created.CardPNGURL)
	if err != nil {
		t.Fatalf("GET card.png: %v", err)
	}
	pngBytes, _ := io.ReadAll(pngResp.Body)
	pngResp.Body.Close()

	if pngResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for card.png, got %d", pngResp.StatusCode)
	}
	if pngResp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("expected Content-Type image/png, got %q", pngResp.Header.Get("Content-Type"))
	}
	if pngResp.Header.Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("expected Cache-Control public, max-age=300 (matching card.svg), got %q", pngResp.Header.Get("Cache-Control"))
	}
	if pngResp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected CORS * on card.png, got %q", pngResp.Header.Get("Access-Control-Allow-Origin"))
	}

	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode failed: %v", err)
	}
	if img.Bounds().Dx() != 1200 || img.Bounds().Dy() != 630 {
		t.Fatalf("expected 1200x630 PNG, got %dx%d", img.Bounds().Dx(), img.Bounds().Dy())
	}

	// GET /v1/clips/{id}/card.svg still works.
	svgResp, err := srv.Client().Get(srv.URL + created.CardURL)
	if err != nil {
		t.Fatalf("GET card.svg: %v", err)
	}
	svgResp.Body.Close()
	if svgResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for card.svg, got %d", svgResp.StatusCode)
	}

	// GET /clip/{id} references card.png in og:image and twitter:image.
	pageResp, err := srv.Client().Get(srv.URL + created.ClipURL)
	if err != nil {
		t.Fatalf("GET /clip/{id}: %v", err)
	}
	pageBytes, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	page := string(pageBytes)
	wantOG := `<meta property="og:image" content="https://mudcast.org/v1/clips/` + created.ClipID + `/card.png">`
	wantTW := `<meta name="twitter:image" content="https://mudcast.org/v1/clips/` + created.ClipID + `/card.png">`
	if !strings.Contains(page, wantOG) {
		t.Fatalf("clip page missing og:image card.png: want %s", wantOG)
	}
	if !strings.Contains(page, wantTW) {
		t.Fatalf("clip page missing twitter:image card.png: want %s", wantTW)
	}
}

func TestWebhooksStreamLiveAtTPubAndClipCreated(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC))
	tmp := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(tmp, "directory.json"))
	if err != nil {
		t.Fatalf("OpenFileStore: %v", err)
	}
	clipsDir := filepath.Join(tmp, "clips")

	rec := newWebhookRecorder()
	whSrv := httptest.NewServer(rec)
	defer whSrv.Close()

	const hmacSecret = "super-secret-signing-key"

	h := New(Config{
		Directory:     store,
		ClipsDir:      clipsDir,
		PublicBaseURL: "https://mudcast.org",
		Now:           clk.Now,
		Webhooks: []WebhookConfig{
			{
				URL:             whSrv.URL + "/discord",
				Format:          "discord",
				MUD:             "darkpawns",
				LiveURLTemplate: "https://darkpawns.org/live/{broadcaster}",
			},
			{
				URL:    whSrv.URL + "/json",
				Format: "json",
				Secret: hmacSecret,
			},
			{
				URL:    whSrv.URL + "/other-mud",
				Format: "json",
				MUD:    "other-mud",
			},
		},
		WebhookHTTPClient: whSrv.Client(),
	})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	// Register a stream with 30s delay.
	_, err = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta: mudcast.StreamMeta{
			StreamID:    "dp-delayed",
			SessionID:   "sess-1",
			Title:       "Late Night Raid",
			MUD:         "darkpawns",
			MUDName:     "Dark Pawns",
			Broadcaster: "zach",
			Character:   "Vael",
			DelaySec:    30,
			Retention:   mudcast.RetentionPolicy{AllowClips: true},
		},
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	outData, _ := json.Marshal("Entering the catacombs...\n")
	if _, _, err := h.IngestFrame("dp-delayed", "sess-1", mudcast.Frame{
		Seq:  1,
		DtMS: 100,
		Code: mudcast.CodeOutput,
		Data: outData,
	}); err != nil {
		t.Fatalf("IngestFrame: %v", err)
	}

	// Flush at t+10s: delay has NOT elapsed; stream.live MUST NOT fire!
	clk.Advance(10 * time.Second)
	h.Flush(clk.Now())
	time.Sleep(80 * time.Millisecond)
	if got := rec.count(); got != 0 {
		t.Fatalf("expected 0 webhooks before t_pub delay elapsed, got %d", got)
	}

	// Flush at t+31s: delay HAS elapsed; stream.live MUST fire to discord + json (not other-mud).
	clk.Advance(21 * time.Second)
	h.Flush(clk.Now())
	reqs := rec.waitFor(t, 2, 2*time.Second)

	// Flush again at t+35s: must NOT re-fire stream.live for the same session.
	clk.Advance(4 * time.Second)
	h.Flush(clk.Now())
	time.Sleep(80 * time.Millisecond)
	if got := rec.count(); got != 2 {
		t.Fatalf("expected stream.live to fire only once per session, got %d total deliveries", got)
	}

	var sawDiscord, sawJSON bool
	for _, c := range reqs {
		switch c.Path {
		case "/discord":
			sawDiscord = true
			var payload struct {
				Content string `json:"content"`
				Embeds  []struct {
					Title  string `json:"title"`
					URL    string `json:"url"`
					Color  int    `json:"color"`
					Fields []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"fields"`
				} `json:"embeds"`
			}
			if err := json.Unmarshal(c.Body, &payload); err != nil {
				t.Fatalf("decode discord stream.live: %v", err)
			}
			wantURL := "https://darkpawns.org/live/zach"
			if !strings.Contains(payload.Content, "zach is live on Dark Pawns: "+wantURL) {
				t.Fatalf("unexpected discord content: %q", payload.Content)
			}
			if len(payload.Embeds) != 1 || payload.Embeds[0].URL != wantURL || payload.Embeds[0].Color != 0x3b82f6 {
				t.Fatalf("unexpected discord embed: %+v", payload.Embeds)
			}
		case "/json":
			sawJSON = true
			verifyHMAC(t, c.Body, hmacSecret, c.Signature)
			var payload struct {
				Event    string                `json:"event"`
				WatchURL string                `json:"watch_url"`
				Stream   mudcast.StreamSummary `json:"stream"`
			}
			if err := json.Unmarshal(c.Body, &payload); err != nil {
				t.Fatalf("decode json stream.live: %v", err)
			}
			if payload.Event != "stream.live" || payload.Stream.StreamID != "dp-delayed" {
				t.Fatalf("unexpected json stream.live payload: %+v", payload)
			}
		case "/other-mud":
			t.Fatalf("MUD-filtered webhook should not have received darkpawns event")
		}
	}
	if !sawDiscord || !sawJSON {
		t.Fatalf("expected both discord and json webhooks (sawDiscord=%v sawJSON=%v)", sawDiscord, sawJSON)
	}

	// Now create a clip via POST /v1/streams/{id}/clips and verify clip.created webhooks fire.
	createResp, err := srv.Client().Post(srv.URL+"/v1/streams/dp-delayed/clips", "application/json", strings.NewReader(`{"title":"Catacombs Entry"}`))
	if err != nil {
		t.Fatalf("POST create clip: %v", err)
	}
	defer createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", createResp.StatusCode)
	}
	var created struct {
		ClipID string `json:"clip_id"`
	}
	_ = json.NewDecoder(createResp.Body).Decode(&created)

	allReqs := rec.waitFor(t, 4, 2*time.Second)
	clipReqs := allReqs[2:]
	var sawClipDiscord, sawClipJSON bool
	for _, c := range clipReqs {
		switch c.Path {
		case "/discord":
			sawClipDiscord = true
			var payload struct {
				Content string `json:"content"`
				Embeds  []struct {
					Title string `json:"title"`
					URL   string `json:"url"`
					Color int    `json:"color"`
					Image struct {
						URL string `json:"url"`
					} `json:"image"`
				} `json:"embeds"`
			}
			if err := json.Unmarshal(c.Body, &payload); err != nil {
				t.Fatalf("decode discord clip.created: %v", err)
			}
			wantClipURL := "https://mudcast.org/clip/" + created.ClipID
			wantCardURL := "https://mudcast.org/v1/clips/" + created.ClipID + "/card.png"
			if !strings.Contains(payload.Content, wantClipURL) {
				t.Fatalf("unexpected discord clip content: %q", payload.Content)
			}
			if len(payload.Embeds) != 1 || payload.Embeds[0].Color != 0xef4444 || payload.Embeds[0].Image.URL != wantCardURL {
				t.Fatalf("unexpected discord clip embed: %+v", payload.Embeds)
			}
		case "/json":
			sawClipJSON = true
			verifyHMAC(t, c.Body, hmacSecret, c.Signature)
			var payload struct {
				Event string `json:"event"`
				Clip  struct {
					ClipID     string `json:"clip_id"`
					CardPNGURL string `json:"card_png_url"`
				} `json:"clip"`
			}
			if err := json.Unmarshal(c.Body, &payload); err != nil {
				t.Fatalf("decode json clip.created: %v", err)
			}
			if payload.Event != "clip.created" || payload.Clip.ClipID != created.ClipID {
				t.Fatalf("unexpected json clip.created payload: %+v", payload)
			}
		}
	}
	if !sawClipDiscord || !sawClipJSON {
		t.Fatalf("expected both discord and json clip.created webhooks (discord=%v json=%v)", sawClipDiscord, sawClipJSON)
	}
}

func TestStreamLiveWebhookSuppressedDuringBlackout(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC))
	rec := newWebhookRecorder()
	whSrv := httptest.NewServer(rec)
	defer whSrv.Close()

	h := New(Config{
		Now: clk.Now,
		Webhooks: []WebhookConfig{
			{URL: whSrv.URL + "/hook", Format: "json"},
		},
		WebhookHTTPClient: whSrv.Client(),
	})

	_, err := h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta: mudcast.StreamMeta{
			StreamID:    "panic-stream",
			SessionID:   "sess-p",
			MUD:         "darkpawns",
			Broadcaster: "alice",
			DelaySec:    30,
		},
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	// Trigger panic blackout before delay elapses.
	if _, _, err := h.IngestFrame("panic-stream", "sess-p", mudcast.Frame{
		Seq:  1,
		Code: mudcast.CodePanic,
		Data: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("IngestFrame panic: %v", err)
	}

	clk.Advance(35 * time.Second)
	h.Flush(clk.Now())
	time.Sleep(80 * time.Millisecond)
	if got := rec.count(); got != 0 {
		t.Fatalf("expected 0 webhooks while in blackout, got %d", got)
	}
}

func TestVanityWatchURLs(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 5, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	noRedirectClient := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. Offline handle redirects to /.
	for _, path := range []string{"/@pippin", "/live/pippin"} {
		resp, err := noRedirectClient.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
			t.Fatalf("GET %s offline: got %d -> %q, want 302 -> /", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}

	// 2. Register a live stream with broadcaster="pawn" and character="Pippin".
	_, err := h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta: mudcast.StreamMeta{
			StreamID:    "dp-live-1",
			SessionID:   "sess-v",
			MUD:         "darkpawns",
			Broadcaster: "pawn",
			Character:   "Pippin",
		},
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}
	h.Flush(clk.Now())

	// Match by broadcaster and by character (case-insensitive).
	for _, path := range []string{"/@PAWN", "/live/pawn", "/@pippin", "/live/Pippin"} {
		resp, err := noRedirectClient.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/?stream=dp-live-1" {
			t.Fatalf("GET %s live: got %d -> %q, want 302 -> /?stream=dp-live-1", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}

	// 3. /m/{slug} redirects to /?mud={slug}.
	resp, err := noRedirectClient.Get(srv.URL + "/m/darkpawns")
	if err != nil {
		t.Fatalf("GET /m/darkpawns: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/?mud=darkpawns" {
		t.Fatalf("GET /m/darkpawns: got %d -> %q, want 302 -> /?mud=darkpawns", resp.StatusCode, resp.Header.Get("Location"))
	}
}
