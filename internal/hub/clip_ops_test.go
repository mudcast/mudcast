package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// setupClipTestHub builds a hub with a directory store, clips dir, fake clock
// and one stream that has published frames, ready for clip creation.
func setupClipTestHub(t *testing.T, streamID string, retention mudcast.RetentionPolicy, frames []mudcast.Frame) (*Hub, *httptest.Server, *fakeClock, string) {
	t.Helper()
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))
	tmp := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(tmp, "directory.json"))
	if err != nil {
		t.Fatalf("OpenFileStore: %v", err)
	}
	clipsDir := filepath.Join(tmp, "clips")

	h := New(Config{
		Directory: store,
		ClipsDir:  clipsDir,
		Now:       clk.Now,
	})
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)

	_, err = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta: mudcast.StreamMeta{
			StreamID:    streamID,
			SessionID:   "sess-1",
			Title:       "Clip Bounds Test",
			MUD:         "darkpawns",
			MUDName:     "Dark Pawns",
			Broadcaster: "pawn",
			DelaySec:    30,
			Retention:   retention,
		},
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}
	for _, f := range frames {
		if _, _, err := h.IngestFrame(streamID, "sess-1", f); err != nil {
			t.Fatalf("IngestFrame seq=%d: %v", f.Seq, err)
		}
	}
	clk.Advance(31 * time.Second)
	h.Flush(clk.Now())
	return h, srv, clk, clipsDir
}

func outputFrame(t *testing.T, seq uint64, dtMS int64, text string) mudcast.Frame {
	t.Helper()
	data, _ := json.Marshal(text)
	return mudcast.Frame{Seq: seq, DtMS: dtMS, Code: mudcast.CodeOutput, Data: data}
}

func createClipHTTP(t *testing.T, srv *httptest.Server, streamID string) (clipID string, rec directory.ClipRecord, trimmed bool) {
	t.Helper()
	resp, err := srv.Client().Post(srv.URL+"/v1/streams/"+streamID+"/clips", "application/json", bytes.NewBufferString(`{}`))
	if err != nil {
		t.Fatalf("POST create clip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}
	var created struct {
		ClipID  string               `json:"clip_id"`
		Trimmed bool                 `json:"trimmed"`
		Record  directory.ClipRecord `json:"record"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode created clip: %v", err)
	}
	if created.ClipID == "" {
		t.Fatalf("empty clip id")
	}
	return created.ClipID, created.Record, created.Trimmed
}

func TestTrimFramesToRecentWindow(t *testing.T) {
	mk := func(dts ...int64) []mudcast.Frame {
		out := make([]mudcast.Frame, len(dts))
		for i, d := range dts {
			out[i] = mudcast.Frame{Seq: uint64(i + 1), DtMS: d}
		}
		return out
	}
	sum := func(frames []mudcast.Frame) int64 {
		var total int64
		for _, f := range frames {
			total += f.DtMS
		}
		return total
	}

	// Empty and under-budget inputs are untouched.
	if got := trimFramesToRecentWindow(nil, 60*time.Second); len(got) != 0 {
		t.Fatalf("nil frames: got %d", len(got))
	}
	under := mk(10_000, 10_000)
	if got := trimFramesToRecentWindow(under, 60*time.Second); len(got) != 2 || sum(got) != 20_000 {
		t.Fatalf("under budget: got %v", got)
	}

	// Exact boundary: trailing frames that fit are kept, earlier dropped.
	exact := mk(10_000, 10_000, 10_000)
	got := trimFramesToRecentWindow(exact, 20*time.Second)
	if len(got) != 2 || got[0].Seq != 2 || got[1].Seq != 3 || sum(got) != 20_000 {
		t.Fatalf("exact boundary: got %+v", got)
	}

	// Boundary frame is clamped, never dropped content mid-order.
	clamped := mk(10_000, 10_000, 10_000)
	got = trimFramesToRecentWindow(clamped, 25*time.Second)
	if len(got) != 3 || got[0].DtMS != 5_000 || sum(got) != 25_000 {
		t.Fatalf("clamped boundary: got %+v", got)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Seq <= got[i-1].Seq {
			t.Fatalf("seq reordered: %+v", got)
		}
	}

	// Negative dt contributes nothing; the boundary frame is clamped.
	neg := mk(-5, 10_000, 10_000)
	got = trimFramesToRecentWindow(neg, 15*time.Second)
	if len(got) != 2 || got[0].DtMS != 5_000 || sum(got) != 15_000 {
		t.Fatalf("negative dt: got %+v", got)
	}

	// Zero window is a no-op.
	all := mk(100_000)
	if got := trimFramesToRecentWindow(all, 0); len(got) != 1 {
		t.Fatalf("zero window: got %d", len(got))
	}
}

func TestClipTrimmedToRecentWindowWhenVODDisallowed(t *testing.T) {
	// 10 published frames of 15s each = 150s of published content.
	var frames []mudcast.Frame
	for i := 1; i <= 10; i++ {
		frames = append(frames, outputFrame(t, uint64(i), 15_000, fmt.Sprintf("line-%d\n", i)))
	}
	_, srv, _, clipsDir := setupClipTestHub(t, "novod-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: false}, frames)

	clipID, rec, trimmed := createClipHTTP(t, srv, "novod-stream")
	if !trimmed {
		t.Fatalf("expected trimmed=true when VOD is disallowed")
	}
	if rec.DurationMS > 60_000 {
		t.Fatalf("clip duration %dms exceeds the 60s no-VOD window", rec.DurationMS)
	}
	if rec.FrameCount != 4 {
		t.Fatalf("expected 4 trailing frames (60s of 15s frames), got %d", rec.FrameCount)
	}

	// The saved media must not contain early lines, and must retain order.
	data, err := os.ReadFile(filepath.Join(clipsDir, clipID+".mcast"))
	if err != nil {
		t.Fatalf("read clip media: %v", err)
	}
	body := string(data)
	if strings.Contains(body, `line-1\n`) || strings.Contains(body, `line-6\n`) {
		t.Fatalf("no-VOD clip leaked frames older than the recent window:\n%s", body)
	}
	i7 := strings.Index(body, `line-7\n`)
	i10 := strings.Index(body, `line-10\n`)
	if i7 < 0 || i10 < 0 || i7 > i10 {
		t.Fatalf("trailing frames missing or reordered:\n%s", body)
	}
}

func TestClipNotTrimmedWhenVODAllowed(t *testing.T) {
	var frames []mudcast.Frame
	for i := 1; i <= 10; i++ {
		frames = append(frames, outputFrame(t, uint64(i), 15_000, "vod-line\n"))
	}
	_, srv, _, _ := setupClipTestHub(t, "vod-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}, frames)

	_, rec, trimmed := createClipHTTP(t, srv, "vod-stream")
	if trimmed {
		t.Fatalf("expected trimmed=false when VOD is allowed")
	}
	if rec.FrameCount != 10 || rec.DurationMS != 150_000 {
		t.Fatalf("expected full 150s/10-frame window, got %+v", rec)
	}
}

func TestClipStorageEvictsOldestBeyondCount(t *testing.T) {
	t.Setenv("MUDCAST_CLIP_MAX_COUNT", "2")
	t.Setenv("MUDCAST_CLIP_TTL_HOURS", "0")

	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "evict me\n")}
	h, srv, clk, clipsDir := setupClipTestHub(t, "evict-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}, frames)

	firstID, _, _ := createClipHTTP(t, srv, "evict-stream")
	clk.Advance(time.Second)
	secondID, _, _ := createClipHTTP(t, srv, "evict-stream")
	clk.Advance(time.Second)
	thirdID, _, _ := createClipHTTP(t, srv, "evict-stream")

	clips, err := h.directory.ListClips("", 0)
	if err != nil {
		t.Fatalf("ListClips: %v", err)
	}
	if len(clips) != 2 || clips[0].ClipID != thirdID || clips[1].ClipID != secondID {
		t.Fatalf("expected newest 2 clips retained, got %+v", clips)
	}
	if _, err := os.Stat(filepath.Join(clipsDir, firstID+".mcast")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evicted clip media still on disk: %v", err)
	}
	if _, _, err := h.directory.GetClip(firstID); err != nil {
		t.Fatalf("GetClip evicted: %v", err)
	}
}

func TestClipStorageTTLExpiry(t *testing.T) {
	t.Setenv("MUDCAST_CLIP_TTL_HOURS", "1")

	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "ttl test\n")}
	h, srv, clk, clipsDir := setupClipTestHub(t, "ttl-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}, frames)

	oldID, _, _ := createClipHTTP(t, srv, "ttl-stream")
	clk.Advance(2 * time.Hour)
	newID, _, _ := createClipHTTP(t, srv, "ttl-stream")

	if _, err := os.Stat(filepath.Join(clipsDir, oldID+".mcast")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired clip media still on disk: %v", err)
	}
	clips, err := h.directory.ListClips("", 0)
	if err != nil {
		t.Fatalf("ListClips: %v", err)
	}
	if len(clips) != 1 || clips[0].ClipID != newID {
		t.Fatalf("expected only the fresh clip, got %+v", clips)
	}
}

func TestClipLowDiskGuardRefusesSave(t *testing.T) {
	defer func() { clipAvailableBytes = availableDiskBytes }()
	clipAvailableBytes = func(dir string) (int64, bool) { return 1024, true }

	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "disk full\n")}
	_, srv, _, _ := setupClipTestHub(t, "full-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}, frames)

	resp, err := srv.Client().Post(srv.URL+"/v1/streams/full-stream/clips", "application/json", bytes.NewBufferString(`{}`))
	if err != nil {
		t.Fatalf("POST create clip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInsufficientStorage {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 507, got %d: %s", resp.StatusCode, body)
	}
	var errBody struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&errBody); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if errBody.Code != "clip_storage_full" {
		t.Fatalf("expected clip_storage_full, got %q", errBody.Code)
	}
}

func TestDeleteSavedClipRemovesMediaRecordAndCache(t *testing.T) {
	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "operator takedown\n")}
	h, srv, _, clipsDir := setupClipTestHub(t, "takedown-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}, frames)

	clipID, _, _ := createClipHTTP(t, srv, "takedown-stream")

	// Populate the cached PNG preview.
	pngResp, err := srv.Client().Get(srv.URL + "/v1/clips/" + clipID + "/card.png")
	if err != nil {
		t.Fatalf("GET card.png: %v", err)
	}
	pngBytes, _ := io.ReadAll(pngResp.Body)
	pngResp.Body.Close()
	if pngResp.StatusCode != http.StatusOK || len(pngBytes) == 0 {
		t.Fatalf("expected 200 PNG, got %d (%d bytes)", pngResp.StatusCode, len(pngBytes))
	}
	if _, err := os.Stat(h.clipPNGCachePath(clipID)); err != nil {
		t.Fatalf("expected cached PNG preview on disk: %v", err)
	}

	if err := h.DeleteSavedClip(clipID); err != nil {
		t.Fatalf("DeleteSavedClip: %v", err)
	}

	if _, err := os.Stat(filepath.Join(clipsDir, clipID+".mcast")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("media file survived deletion: %v", err)
	}
	if _, err := os.Stat(h.clipPNGCachePath(clipID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cached PNG preview survived deletion: %v", err)
	}
	if _, found, err := h.directory.GetClip(clipID); err != nil || found {
		t.Fatalf("directory record survived deletion: found=%v err=%v", found, err)
	}

	// All consumer surfaces now 404.
	for _, path := range []string{
		"/v1/clips/" + clipID + ".mcast",
		"/v1/clips/" + clipID + "/card.png",
		"/v1/clips/" + clipID + "/card.svg",
	} {
		resp, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s after delete: expected 404, got %d", path, resp.StatusCode)
		}
	}

	// Deleting again reports nothing left to delete.
	if err := h.DeleteSavedClip(clipID); !errors.Is(err, ErrClipNotFound) {
		t.Fatalf("second delete: expected ErrClipNotFound, got %v", err)
	}
}

func TestDeleteSavedClipRejectsTraversal(t *testing.T) {
	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "traversal\n")}
	h, _, _, clipsDir := setupClipTestHub(t, "trav-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}, frames)

	// A sentinel file outside clipsDir must never be touched.
	sentinel := filepath.Join(filepath.Dir(clipsDir), "sentinel.mcast")
	if err := os.WriteFile(sentinel, []byte("keep me"), 0o644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	for _, id := range []string{"", "../sentinel", "..%2Fsentinel", "a/b", strings.Repeat("x", 65)} {
		if err := h.DeleteSavedClip(id); !errors.Is(err, ErrClipNotFound) {
			t.Fatalf("DeleteSavedClip(%q): expected ErrClipNotFound, got %v", id, err)
		}
	}
	data, err := os.ReadFile(sentinel)
	if err != nil || string(data) != "keep me" {
		t.Fatalf("sentinel file was modified: data=%q err=%v", data, err)
	}
}

func TestDeleteSavedClipIgnoresEscapingFilePath(t *testing.T) {
	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "escaping path\n")}
	h, srv, _, clipsDir := setupClipTestHub(t, "escape-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}, frames)

	clipID, _, _ := createClipHTTP(t, srv, "escape-stream")

	// Corrupt the record so FilePath points outside clipsDir; deletion must
	// fall back to the canonical derived path and leave outsiders alone.
	rec, found, err := h.directory.GetClip(clipID)
	if err != nil || !found {
		t.Fatalf("GetClip: found=%v err=%v", found, err)
	}
	outside := filepath.Join(filepath.Dir(clipsDir), "outside.mcast")
	if err := os.WriteFile(outside, []byte("keep me"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	rec.FilePath = outside
	if err := h.directory.SaveClip(rec); err != nil {
		t.Fatalf("SaveClip: %v", err)
	}

	if err := h.DeleteSavedClip(clipID); err != nil {
		t.Fatalf("DeleteSavedClip: %v", err)
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "keep me" {
		t.Fatalf("file outside clipsDir was deleted: data=%q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(clipsDir, clipID+".mcast")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canonical media survived deletion: %v", err)
	}
}

func TestClipCardPNGCacheAndCoalescedMiss(t *testing.T) {
	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "png cache test\n")}
	h, srv, _, _ := setupClipTestHub(t, "png-stream",
		mudcast.RetentionPolicy{AllowClips: true, AllowVOD: true}, frames)

	clipID, _, _ := createClipHTTP(t, srv, "png-stream")
	cardURL := srv.URL + "/v1/clips/" + clipID + "/card.png"

	// Coalesce a burst of concurrent misses: every request must succeed and
	// agree on bytes, with exactly one cached preview left behind.
	const concurrency = 8
	results := make([][]byte, concurrency)
	statuses := make([]int, concurrency)
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, err := srv.Client().Get(cardURL)
			if err != nil {
				statuses[i] = -1
				return
			}
			defer resp.Body.Close()
			statuses[i] = resp.StatusCode
			results[i], _ = io.ReadAll(resp.Body)
		}(i)
	}
	wg.Wait()
	for i := 0; i < concurrency; i++ {
		if statuses[i] != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i, statuses[i])
		}
		if !bytes.Equal(results[i], results[0]) {
			t.Fatalf("request %d returned different bytes than request 0", i)
		}
	}
	if _, err := os.Stat(h.clipPNGCachePath(clipID)); err != nil {
		t.Fatalf("expected cached PNG preview after render: %v", err)
	}

	// A subsequent request is served from the same cache bytes.
	resp, err := srv.Client().Get(cardURL)
	if err != nil {
		t.Fatalf("GET cached card.png: %v", err)
	}
	cached, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(cached, results[0]) {
		t.Fatalf("cached response mismatch: status=%d equal=%v", resp.StatusCode, bytes.Equal(cached, results[0]))
	}

	// Deleting the clip purges the cache; a fresh request then 404s.
	if err := h.DeleteSavedClip(clipID); err != nil {
		t.Fatalf("DeleteSavedClip: %v", err)
	}
	if _, err := os.Stat(h.clipPNGCachePath(clipID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cached PNG preview survived deletion: %v", err)
	}
	resp, err = srv.Client().Get(cardURL)
	if err != nil {
		t.Fatalf("GET card.png after delete: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", resp.StatusCode)
	}
}
