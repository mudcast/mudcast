package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

var reviewRetention = mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}

func TestExpiredClipNotServedBeforeSweep(t *testing.T) {
	h, srv, clk, _ := setupClipTestHub(t, "ttl", reviewRetention, []mudcast.Frame{outputFrame(t, 1, 10, "hi\n")})
	id, _, _ := createClipHTTP(t, srv, "ttl")
	clk.Advance(defaultClipTTL + time.Second)

	for _, path := range []string{
		"/v1/clips/" + id + ".mcast",
		"/v1/clips/" + id + "/card.svg",
		"/v1/clips/" + id + "/card.png",
		"/clip/" + id,
	} {
		rec := httptest.NewRecorder()
		h.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: got %d, want 404", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/clips", nil))
	if strings.Contains(rec.Body.String(), id) {
		t.Errorf("expired clip still listed: %s", rec.Body.String())
	}
}

func TestSweepRemovesOnlyStaleOrphans(t *testing.T) {
	h, srv, clk, dir := setupClipTestHub(t, "orphan", reviewRetention, []mudcast.Frame{outputFrame(t, 1, 10, "hi\n")})
	live, _, _ := createClipHTTP(t, srv, "orphan")

	old := clk.Now().Add(-defaultClipTTL - time.Hour)
	write := func(name string, mod time.Time) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
		return p
	}
	gone := []string{
		write("aaaaaaaaaaaa.mcast", old),
		write("aaaaaaaaaaaa.card.png", old),
		write(".clip-1.tmp", clk.Now().Add(-2*time.Hour)),
	}
	kept := []string{
		write("bbbbbbbbbbbb.mcast", clk.Now()),
		write("operator-notes.mcast", old),
		filepath.Join(dir, live+".mcast"),
	}
	h.SweepClips()

	for _, p := range gone {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s not reclaimed: %v", filepath.Base(p), err)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed: %v", filepath.Base(p), err)
		}
	}
}

func TestByteBudgetCountsPNGCache(t *testing.T) {
	h, srv, _, dir := setupClipTestHub(t, "png", reviewRetention, []mudcast.Frame{outputFrame(t, 1, 10, "hi\n")})
	id, _, _ := createClipHTTP(t, srv, "png")
	if err := os.WriteFile(h.clipPNGCachePath(id), make([]byte, 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUDCAST_CLIP_MAX_BYTES", "4096")
	h.SweepClips()
	if _, err := os.Stat(filepath.Join(dir, id+".mcast")); !os.IsNotExist(err) {
		t.Fatalf("clip over budget retained: %v", err)
	}
}

func TestLowDiskGuardAppliesToFirstClip(t *testing.T) {
	_, srv, _, _ := setupClipTestHub(t, "disk", reviewRetention, []mudcast.Frame{outputFrame(t, 1, 10, "hi\n")})
	prev := clipAvailableBytes
	t.Cleanup(func() { clipAvailableBytes = prev })
	clipAvailableBytes = func(dir string) (int64, bool) {
		if _, err := os.Stat(dir); err != nil {
			return 0, false // as statfs does for a missing directory
		}
		return 0, true
	}
	resp, err := srv.Client().Post(srv.URL+"/v1/streams/disk/clips", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("got %d, want 507", resp.StatusCode)
	}
}

func TestClipSaveRefusedDuringBlackout(t *testing.T) {
	h, srv, _, _ := setupClipTestHub(t, "dark", reviewRetention, []mudcast.Frame{outputFrame(t, 1, 10, "hi\n")})
	if _, _, err := h.IngestFrame("dark", "sess-1", mudcast.Frame{Seq: 2, Code: mudcast.CodePanic}); err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Post(srv.URL+"/v1/streams/dark/clips", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("got %d, want 409", resp.StatusCode)
	}
}

func TestWebhookBaseURLIgnoresForeignHost(t *testing.T) {
	h := New(Config{})
	for host, want := range map[string]string{
		"evil.example":   "",
		"127.0.0.1:8080": "http://127.0.0.1:8080",
		"[::1]:8080":     "http://[::1]:8080",
		"localhost":      "http://localhost",
	} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Host = host
		if got := h.webhookBaseURL(r); got != want {
			t.Errorf("host %q: got %q, want %q", host, got, want)
		}
	}
}

func TestDiscordWebhookSafety(t *testing.T) {
	// Built without the delivery goroutine so queued jobs can be inspected.
	d := &webhookDispatcher{
		targets: []validatedWebhook{{WebhookConfig: WebhookConfig{MUD: "my-slug"}, resolvedFormat: "discord"}},
		queue:   make(chan webhookJob, 2),
	}
	rec := directory.ClipRecord{MUD: "host.example", Title: strings.Repeat("@everyone ", 100)}
	d.EmitClipCreated(rec, "", "/clip/x", "/v1/clips/x/card.png", time.Now(), "my-slug")
	if len(d.queue) != 1 {
		t.Fatalf("slug filter did not match: %d jobs", len(d.queue))
	}
	body := (<-d.queue).body
	var got struct {
		Embeds []struct {
			Title string          `json:"title"`
			URL   string          `json:"url"`
			Image json.RawMessage `json:"image"`
		} `json:"embeds"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`"allowed_mentions":{"parse":[]}`)) {
		t.Errorf("mentions not disabled: %s", body)
	}
	e := got.Embeds[0]
	if n := len([]rune(e.Title)); n > 256 {
		t.Errorf("title is %d runes", n)
	}
	if e.URL != "" || e.Image != nil {
		t.Errorf("relative URLs sent to Discord: %s", body)
	}
}

func TestWebhookDoesNotFollowRedirects(t *testing.T) {
	hit := make(chan struct{}, 1)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit <- struct{}{} }))
	defer other.Close()
	first := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer first.Close()

	d := newWebhookDispatcher([]WebhookConfig{{URL: first.URL}}, nil)
	d.deliver(webhookJob{url: first.URL, body: []byte(`{}`)})
	if len(hit) != 0 {
		t.Fatal("redirect was followed")
	}
}
