package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestDirectoryMUDsAndVerifyEndpoints(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))
	tmp := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(tmp, "directory.json"))
	if err != nil {
		t.Fatalf("OpenFileStore: %v", err)
	}

	h := New(Config{
		Directory: store,
		Now:       clk.Now,
		WellKnownFetcher: func(ctx context.Context, domain string) (*attest.WellKnownDoc, error) {
			if domain == "darkpawns.org" {
				return &attest.WellKnownDoc{
					Spec:    attest.WellKnownSpec,
					Name:    "Dark Pawns",
					Slug:    "darkpawns",
					PlayURL: "https://darkpawns.org/play",
					LiveURL: "https://darkpawns.org/live",
					Connect: attest.ConnectInfo{
						Telnet:    "darkpawns.org:7777",
						TelnetTLS: "darkpawns.org:7778",
					},
					Policy: attest.PolicyInfo{MinDelaySec: 90, AllowClientStreams: true},
				}, nil
			}
			return nil, attest.ErrInvalidDomain
		},
	})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	// 1. Empty GET /v1/muds returns [] (not null) without wildcard CORS.
	resp, err := srv.Client().Get(srv.URL + "/v1/muds")
	if err != nil {
		t.Fatalf("GET /v1/muds: %v", err)
	}
	rawBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if strings.TrimSpace(string(rawBody)) != "[]" {
		t.Fatalf("expected empty JSON array [], got %q", string(rawBody))
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected Access-Control-Allow-Origin: * on GET /v1/muds")
	}

	// 2. POST /v1/muds/verify files the MUD as pending (never public by
	// itself) and NEVER sets CORS *; the response is never cached.
	vResp, err := srv.Client().Post(srv.URL+"/v1/muds/verify", "application/json", strings.NewReader(`{"domain":"darkpawns.org"}`))
	if err != nil {
		t.Fatalf("POST /v1/muds/verify: %v", err)
	}
	defer vResp.Body.Close()
	if vResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from verify, got %d", vResp.StatusCode)
	}
	if vResp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("POST /v1/muds/verify must NOT set Access-Control-Allow-Origin")
	}
	if cc := vResp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("verify Cache-Control = %q, want no-store", cc)
	}
	var rec directory.MUDRecord
	if err := json.NewDecoder(vResp.Body).Decode(&rec); err != nil {
		t.Fatalf("decode verify response: %v", err)
	}
	if !rec.Verified || !rec.SupportsMUDcast || rec.Slug != "darkpawns" || rec.MinDelaySec != 90 {
		t.Fatalf("unexpected verified MUDRecord: %+v", rec)
	}
	if rec.Status != directory.StatusPending {
		t.Fatalf("verification published the MUD itself: status %q", rec.Status)
	}

	// 2b. Until an operator lists it, the public directory stays empty.
	listResp, err := srv.Client().Get(srv.URL + "/v1/muds")
	if err != nil {
		t.Fatalf("GET /v1/muds: %v", err)
	}
	rawList, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || strings.TrimSpace(string(rawList)) != "[]" || listResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("pending MUD is public: %d %q Cache-Control=%q", listResp.StatusCode, rawList, listResp.Header.Get("Cache-Control"))
	}
	if _, err := store.ReviewMUD("darkpawns", directory.StatusListed, "tester", clk.Now()); err != nil {
		t.Fatalf("list darkpawns: %v", err)
	}

	// 3. GET /v1/muds?verified=true&supports_mudcast=true&q=pawns returns the listed MUD.
	listResp, err = srv.Client().Get(srv.URL + "/v1/muds?verified=true&supports_mudcast=true&q=pawns")
	if err != nil {
		t.Fatalf("GET /v1/muds filtered: %v", err)
	}
	defer listResp.Body.Close()
	var muds []directory.MUDRecord
	if err := json.NewDecoder(listResp.Body).Decode(&muds); err != nil {
		t.Fatalf("decode /v1/muds: %v", err)
	}
	if len(muds) != 1 || muds[0].Slug != "darkpawns" || muds[0].Status != directory.StatusListed {
		t.Fatalf("unexpected filtered muds: %+v", muds)
	}
}

func TestShareableClipsOGPageSVGCardAndSecurity(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))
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

	// Register a stream with 30s delay and AllowClips=true.
	_, err = h.RegisterStream(mudcast.HelloMessage{
		Type:     "hello",
		Protocol: mudcast.ProtocolVersion,
		Meta: mudcast.StreamMeta{
			StreamID:        "pippin-live",
			SessionID:       "sess-1",
			Title:           "Bread Quest",
			MUD:             "darkpawns",
			MUDName:         "Dark Pawns & <Shadows>",
			Broadcaster:     "pawn",
			BroadcasterType: mudcast.BroadcasterAI,
			Character:       "Pippin",
			DelaySec:        30,
			Retention:       mudcast.RetentionPolicy{AllowClips: true},
		},
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	// Ingest a published frame (with ANSI SGR, OSC 52, and XML/HTML metacharacters) and an unpublished future frame.
	pubText, _ := json.Marshal("\x1b[32mYou see a <script>alert(1)</script> loaf & butter.\x1b[0m\x1b]52;c;ZXZpbA==\x07\n")
	if _, _, err := h.IngestFrame("pippin-live", "sess-1", mudcast.Frame{
		Seq:  1,
		DtMS: 500,
		Code: mudcast.CodeOutput,
		Data: pubText,
	}); err != nil {
		t.Fatalf("IngestFrame 1: %v", err)
	}
	clk.Advance(31 * time.Second)
	h.Flush(clk.Now())

	// Ingest a second frame that has NOT crossed t_pub yet (should never leak into clip!).
	secretText, _ := json.Marshal("TOP_SECRET_UNPUBLISHED_LINE\n")
	if _, _, err := h.IngestFrame("pippin-live", "sess-1", mudcast.Frame{
		Seq:  2,
		DtMS: 500,
		Code: mudcast.CodeOutput,
		Data: secretText,
	}); err != nil {
		t.Fatalf("IngestFrame 2: %v", err)
	}

	// 1. POST /v1/streams/pippin-live/clips creates saved clip (no CORS *).
	createBody := bytes.NewBufferString(`{"title":"<script>x</script> Bakery Victory"}`)
	createResp, err := srv.Client().Post(srv.URL+"/v1/streams/pippin-live/clips", "application/json", createBody)
	if err != nil {
		t.Fatalf("POST create clip: %v", err)
	}
	defer createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", createResp.StatusCode)
	}
	if createResp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("POST /v1/streams/{id}/clips must NOT set Access-Control-Allow-Origin")
	}
	var created struct {
		ClipID   string               `json:"clip_id"`
		ClipURL  string               `json:"clip_url"`
		McastURL string               `json:"mcast_url"`
		CardURL  string               `json:"card_url"`
		Record   directory.ClipRecord `json:"record"`
	}
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatalf("decode created clip: %v", err)
	}
	if created.ClipID == "" || created.ClipURL != "/clip/"+created.ClipID || created.McastURL != "/v1/clips/"+created.ClipID+".mcast" || created.CardURL != "/v1/clips/"+created.ClipID+"/card.svg" {
		t.Fatalf("unexpected create clip response: %+v", created)
	}

	// 2. GET /v1/clips lists the saved clip without wildcard CORS.
	listResp, err := srv.Client().Get(srv.URL + "/v1/clips?mud=darkpawns&limit=10")
	if err != nil {
		t.Fatalf("GET /v1/clips: %v", err)
	}
	defer listResp.Body.Close()
	if listResp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected CORS * on GET /v1/clips")
	}
	var clips []directory.ClipRecord
	if err := json.NewDecoder(listResp.Body).Decode(&clips); err != nil {
		t.Fatalf("decode clips: %v", err)
	}
	if len(clips) != 1 || clips[0].ClipID != created.ClipID {
		t.Fatalf("unexpected clips list: %+v", clips)
	}

	// 3. GET /v1/clips/{id}.mcast serves NDJSON, contains published line, and does NOT leak unpublished line.
	mcastResp, err := srv.Client().Get(srv.URL + created.McastURL)
	if err != nil {
		t.Fatalf("GET .mcast: %v", err)
	}
	mcastBytes, _ := io.ReadAll(mcastResp.Body)
	mcastResp.Body.Close()
	if mcastResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for .mcast, got %d", mcastResp.StatusCode)
	}
	if !strings.HasPrefix(mcastResp.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("unexpected content-type: %q", mcastResp.Header.Get("Content-Type"))
	}
	if mcastResp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected CORS * on GET /v1/clips/{id}.mcast")
	}
	if strings.Contains(string(mcastBytes), "TOP_SECRET_UNPUBLISHED_LINE") {
		t.Fatalf("clip leaked unpublished frame ahead of t_pub!")
	}

	// 4. Path traversal rejected on .mcast and card.svg.
	travResp, err := srv.Client().Get(srv.URL + "/v1/clips/..%2Fdirectory.json.mcast")
	if err != nil {
		t.Fatalf("GET traversal: %v", err)
	}
	travResp.Body.Close()
	if travResp.StatusCode != http.StatusBadRequest && travResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 400 or 404 for traversal clip id, got %d", travResp.StatusCode)
	}

	// 5. GET /v1/clips/{id}/card.svg strips ANSI/OSC and XML-escapes unsafe tags.
	svgResp, err := srv.Client().Get(srv.URL + created.CardURL)
	if err != nil {
		t.Fatalf("GET card.svg: %v", err)
	}
	svgBytes, _ := io.ReadAll(svgResp.Body)
	svgResp.Body.Close()
	svg := string(svgBytes)
	if svgResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for card.svg, got %d", svgResp.StatusCode)
	}
	if !strings.HasPrefix(svgResp.Header.Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("unexpected svg content-type: %q", svgResp.Header.Get("Content-Type"))
	}
	if svgResp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected CORS * on card.svg")
	}
	if strings.Contains(svg, "<script>") || strings.Contains(svg, "\x1b") || strings.Contains(svg, "ZXZpbA==") {
		t.Fatalf("SVG card contained unescaped script or raw ANSI/OSC sequence:\n%s", svg)
	}
	if !strings.Contains(svg, "&lt;script&gt;") || !strings.Contains(svg, "AI AGENT") {
		t.Fatalf("SVG card missing escaped text or AI badge:\n%s", svg)
	}

	// 6. GET /clip/{id} serves OG HTML with absolute card.png URL and escaped title.
	pageResp, err := srv.Client().Get(srv.URL + created.ClipURL)
	if err != nil {
		t.Fatalf("GET /clip/{id}: %v", err)
	}
	pageBytes, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	page := string(pageBytes)
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /clip/{id}, got %d", pageResp.StatusCode)
	}
	if strings.Contains(page, "<script>x</script>") {
		t.Fatalf("clip HTML page contained unescaped <script> tag")
	}
	wantOGImage := `content="https://mudcast.org/v1/clips/` + created.ClipID + `/card.png"`
	if !strings.Contains(page, wantOGImage) {
		t.Fatalf("clip HTML missing expected og:image %s", wantOGImage)
	}
	if !strings.Contains(page, `name="twitter:card" content="summary_large_image"`) {
		t.Fatalf("clip HTML missing twitter:card summary_large_image")
	}
	if !strings.Contains(page, "<mudcast-player") || !strings.Contains(page, "loadReplay") {
		t.Fatalf("clip HTML missing embedded <mudcast-player> replay loader")
	}
}
