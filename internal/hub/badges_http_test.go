package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestMUDBadgeSVG(t *testing.T) {
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	store, err := directory.OpenFileStore(filepath.Join(t.TempDir(), "directory.json"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.UpsertMUD(directory.MUDRecord{
		Slug:            "darkpawns",
		Domain:          "darkpawns.org",
		Name:            "Dark Pawns",
		Verified:        true,
		SupportsMUDcast: true,
	}); err != nil {
		t.Fatalf("upsert mud: %v", err)
	}
	listMUD(t, store, "darkpawns")

	h := New(Config{
		Now:       func() time.Time { return now },
		Directory: store,
	})
	ts := httptest.NewServer(h.Handler())
	defer ts.Close()

	// 1. Offline verified MUD badge (flat)
	resp, err := http.Get(ts.URL + "/v1/muds/darkpawns/badge.svg")
	if err != nil {
		t.Fatalf("get badge: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "image/svg+xml") {
		t.Fatalf("Content-Type = %q, want image/svg+xml", ct)
	}
	if cors := resp.Header.Get("Access-Control-Allow-Origin"); cors != "" {
		t.Fatalf("unexpected wildcard CORS: %q", cors)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "public, max-age=30" {
		t.Fatalf("badge Cache-Control = %q, want public, max-age=30", cc)
	}
	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	body := string(rawBody)
	if !strings.Contains(body, "verified · watch live") {
		t.Fatalf("expected verified badge text, got: %s", body)
	}

	// 2. Register a live stream for darkpawns
	_, err = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta: mudcast.StreamMeta{
			StreamID:        "dp-live-1",
			MUD:             "darkpawns",
			MUDName:         "Dark Pawns",
			Broadcaster:     "zach",
			BroadcasterType: mudcast.BroadcasterHuman,
			Title:           "Exploring",
		},
	})
	if err != nil {
		t.Fatalf("register stream: %v", err)
	}

	// Broadcast style with custom label containing XML chars (must be escaped!)
	resp2, err := http.Get(ts.URL + "/v1/muds/darkpawns/badge.svg?style=broadcast&label=DP+%3Cscript%3E")
	if err != nil {
		t.Fatalf("get live badge: %v", err)
	}
	defer resp2.Body.Close()
	rawBody2, err := io.ReadAll(resp2.Body)
	if err != nil {
		t.Fatalf("read body2: %v", err)
	}
	body2 := string(rawBody2)
	if !strings.Contains(body2, "LIVE · 1 stream") {
		t.Fatalf("expected LIVE badge text, got: %s", body2)
	}
	if strings.Contains(body2, "<script>") {
		t.Fatalf("unescaped XML in badge: %s", body2)
	}
}
