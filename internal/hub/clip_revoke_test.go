package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// queuedDispatcher has no delivery goroutine, so tests decide when a job is sent.
func queuedDispatcher(t *testing.T) (*webhookDispatcher, *int) {
	t.Helper()
	hits := new(int)
	sink := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { *hits++ }))
	t.Cleanup(sink.Close)
	return &webhookDispatcher{
		targets: []validatedWebhook{{WebhookConfig: WebhookConfig{URL: sink.URL}, resolvedFormat: "json"}},
		client:  sink.Client(),
		queue:   make(chan webhookJob, 4),
	}, hits
}

func TestQueuedClipWebhookRevalidated(t *testing.T) {
	for name, tc := range map[string]struct {
		withdraw func(t *testing.T, h *Hub, clipID string)
		want     int
	}{
		"unchanged": {func(*testing.T, *Hub, string) {}, 1},
		"panic": {func(t *testing.T, h *Hub, _ string) {
			if _, _, err := h.IngestFrame("q", "sess-1", mudcast.Frame{Seq: 2, Code: mudcast.CodePanic}); err != nil {
				t.Fatal(err)
			}
		}, 0},
		"stop": {func(_ *testing.T, h *Hub, _ string) { h.StopStream("q") }, 0},
		"delete": {func(t *testing.T, h *Hub, id string) {
			if err := h.DeleteSavedClip(id); err != nil {
				t.Fatal(err)
			}
		}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			h, srv, _, _ := setupClipTestHub(t, "q", reviewRetention, []mudcast.Frame{outputFrame(t, 1, 10, "hi\n")})
			d, hits := queuedDispatcher(t)
			h.webhooks = d
			id, _, _ := createClipHTTP(t, srv, "q")
			tc.withdraw(t, h, id)
			d.deliver(<-d.queue)
			if *hits != tc.want {
				t.Fatalf("deliveries = %d, want %d", *hits, tc.want)
			}
		})
	}
}

func TestClipDiscardedWhenWithdrawnDuringSave(t *testing.T) {
	for name, tc := range map[string]struct {
		withdraw func(h *Hub)
		want     int
	}{
		"stop": {func(h *Hub) { h.StopStream("race") }, http.StatusNotFound},
		"consent": {func(h *Hub) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.streams["race"].meta.Retention.AllowClips = false
		}, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			h, srv, _, dir := setupClipTestHub(t, "race", reviewRetention, []mudcast.Frame{outputFrame(t, 1, 10, "hi\n")})
			d, _ := queuedDispatcher(t)
			h.webhooks = d
			prev := clipAvailableBytes
			t.Cleanup(func() { clipAvailableBytes = prev })
			// The disk probe runs between export and write.
			clipAvailableBytes = func(string) (int64, bool) {
				tc.withdraw(h)
				return 1 << 40, true
			}
			resp, err := srv.Client().Post(srv.URL+"/v1/streams/race/clips", "application/json", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.want)
			}
			clips, err := h.directory.ListClips("", 0)
			if err != nil || len(clips) != 0 || len(d.queue) != 0 {
				t.Fatalf("records=%d jobs=%d err=%v", len(clips), len(d.queue), err)
			}
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if clipFileName.MatchString(f.Name()) {
					t.Fatalf("media left behind: %s", f.Name())
				}
			}
		})
	}
}

func TestCardPNGNotCachedAfterConcurrentDelete(t *testing.T) {
	h, srv, _, _ := setupClipTestHub(t, "png-race", reviewRetention, []mudcast.Frame{outputFrame(t, 1, 10, "hi\n")})
	id, _, _ := createClipHTTP(t, srv, "png-race")
	prev := clipPNGBeforeCache
	t.Cleanup(func() { clipPNGBeforeCache = prev })
	clipPNGBeforeCache = func() {
		if err := h.DeleteSavedClip(id); err != nil {
			t.Error(err)
		}
	}
	resp, err := srv.Client().Get(srv.URL + "/v1/clips/" + id + "/card.png")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
	if _, err := os.Stat(h.clipPNGCachePath(id)); !os.IsNotExist(err) {
		t.Errorf("preview survived takedown: %v", err)
	}
}

func TestQueuedLiveWebhookOmitsLocationAndExpires(t *testing.T) {
	d, hits := queuedDispatcher(t)
	d.EmitStreamLive(mudcast.StreamSummary{StreamID: "s", RoomName: "Secret Room", ZoneName: "Secret Zone"}, "", time.Now())
	job := <-d.queue
	if body := string(job.body); strings.Contains(body, "Secret") {
		t.Errorf("location queued: %s", body)
	}
	job.expires = time.Now().Add(-time.Second)
	d.deliver(job)
	if *hits != 0 {
		t.Error("stale live announcement delivered")
	}
}
