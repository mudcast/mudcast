package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// listMUD marks seeded records listed, as an operator does through the
// socket. UpsertMUD alone files them as pending, so tests that expect a
// public listing must say so.
func listMUD(t *testing.T, s directory.Store, slugs ...string) {
	t.Helper()
	for _, slug := range slugs {
		if _, err := s.ReviewMUD(slug, directory.StatusListed, "test", time.Now().UTC()); err != nil {
			t.Fatalf("list %s: %v", slug, err)
		}
	}
}

func decodeMUD(t *testing.T, body string) directory.MUDRecord {
	t.Helper()
	var rec directory.MUDRecord
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		t.Fatalf("decode MUDRecord from %s: %v", body, err)
	}
	return rec
}

func listedMUDs(t *testing.T, h *Hub) []directory.MUDRecord {
	t.Helper()
	w := serveAdmission(h, http.MethodGet, "/v1/muds", "", "192.0.2.9:1")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /v1/muds: %d %s", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /v1/muds Cache-Control = %q, want no-store", cc)
	}
	var list []directory.MUDRecord
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode /v1/muds: %v %s", err, w.Body)
	}
	return list
}

func redirectFor(t *testing.T, h *Hub, target string) string {
	t.Helper()
	w := serveAdmission(h, http.MethodGet, target, "", "192.0.2.9:1")
	if w.Code != http.StatusFound {
		t.Fatalf("GET %s: %d %s", target, w.Code, w.Body)
	}
	return w.Header().Get("Location")
}

// marketDoc is the well-known document market.example serves in these tests.
func marketDoc() *attest.WellKnownDoc {
	return &attest.WellKnownDoc{
		Spec: attest.WellKnownSpec, Slug: "market", Name: "Market",
		Connect: attest.ConnectInfo{Telnet: "play.market.example:4000"},
		Policy:  attest.PolicyInfo{AllowClientStreams: true},
	}
}

// A submission is private until an operator lists it, stays listed across
// re-verification, and once hidden stays hidden across re-verification — on
// every public surface: the directory, the badge and the /m/ short link.
func TestDirectorySubmissionStaysPrivateUntilListed(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))
	store := gateStore(t)
	h := New(Config{Now: clk.Now, Directory: store, WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
		return marketDoc(), nil
	}})
	const operator = "192.0.2.2:1"

	// 1. Verification files the record as pending and says so.
	w := serveAdmission(h, http.MethodPost, "/v1/muds/verify", verifyBody, operator)
	if w.Code != http.StatusOK {
		t.Fatalf("verify: %d %s", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("verify Cache-Control = %q, want no-store", cc)
	}
	submitted := decodeMUD(t, w.Body.String())
	if submitted.Status != directory.StatusPending || !submitted.Verified || submitted.Slug != "market" || submitted.Domain != "market.example" {
		t.Fatalf("submitted record: %+v", submitted)
	}
	if stored, _, _ := store.GetMUD("market"); stored.Status != directory.StatusPending || stored.CreatedAt.IsZero() || !stored.ReviewedAt.IsZero() {
		t.Fatalf("stored record not pending: %+v", stored)
	}

	// 2. Pending: absent from the directory, the badge reads as unknown, and
	// the short link does not resolve — even with the MUD's own stream live.
	if got := listedMUDs(t, h); len(got) != 0 {
		t.Fatalf("pending record served publicly: %+v", got)
	}
	registerBadgeStream(t, h, "pending-live", "market")
	for _, needle := range []string{"market", "market.example", "play.market.example:4000"} {
		if body := badgeSVG(t, h, needle); strings.Contains(body, "LIVE") || strings.Contains(body, "policy_checked_at") ||
			!strings.Contains(body, `data-mudcast-status="unlisted"`) || !strings.Contains(body, "last_crawled: unknown (unlisted)") {
			t.Fatalf("pending badge %q leaks the record or its stream:\n%s", needle, body)
		}
	}
	if loc := redirectFor(t, h, "/m/market"); loc != "/" {
		t.Fatalf("/m/market while pending redirects to %q, want /", loc)
	}

	// 3. Listing makes it public everywhere at once.
	if rec, err := h.ReviewMUD("market", directory.StatusListed, "zach"); err != nil || rec.Status != directory.StatusListed || rec.ReviewedBy != "zach" || !rec.ReviewedAt.Equal(clk.Now()) {
		t.Fatalf("list: %+v %v", rec, err)
	}
	got := listedMUDs(t, h)
	if len(got) != 1 || got[0].Slug != "market" || got[0].Status != directory.StatusListed {
		t.Fatalf("listed record not served: %+v", got)
	}
	if strings.Contains(jsonOf(t, got[0]), "reviewed_by") {
		t.Fatalf("public directory names the reviewer: %s", jsonOf(t, got[0]))
	}
	if body := badgeSVG(t, h, "market"); !badgeIsLive(body) || !strings.Contains(body, "policy_checked_at: "+clk.Now().Format(time.RFC3339)) {
		t.Fatalf("listed badge not live and stamped:\n%s", body)
	}
	if loc := redirectFor(t, h, "/m/market"); loc != "/?mud=market" {
		t.Fatalf("/m/market while listed redirects to %q", loc)
	}

	// 4. Re-verification refreshes the record and leaves it listed.
	clk.Advance(time.Minute)
	w = serveAdmission(h, http.MethodPost, "/v1/muds/verify", verifyBody, operator)
	if rec := decodeMUD(t, w.Body.String()); w.Code != http.StatusOK || rec.Status != directory.StatusListed || !rec.PolicyCheckedAt.Equal(clk.Now()) {
		t.Fatalf("re-verify while listed: %d status=%q checked=%s %s", w.Code, rec.Status, rec.PolicyCheckedAt, w.Body)
	}

	// 5. Hiding removes it from every public surface; the stream still runs.
	if rec, err := h.ReviewMUD("market", directory.StatusHidden, "zach"); err != nil || rec.Status != directory.StatusHidden {
		t.Fatalf("hide: %+v %v", rec, err)
	}
	if got := listedMUDs(t, h); len(got) != 0 {
		t.Fatalf("hidden record served publicly: %+v", got)
	}
	if len(h.Streams()) != 1 {
		t.Fatalf("hiding a listing must not stop streams; streams=%d", len(h.Streams()))
	}
	for _, needle := range []string{"market", "market.example", "play.market.example:4000"} {
		if body := badgeSVG(t, h, needle); strings.Contains(body, "LIVE") || strings.Contains(body, "policy_checked_at") ||
			!strings.Contains(body, `data-mudcast-status="unlisted"`) {
			t.Fatalf("hidden badge %q leaks the record or its stream:\n%s", needle, body)
		}
	}
	if loc := redirectFor(t, h, "/m/market"); loc != "/" {
		t.Fatalf("/m/market while hidden redirects to %q, want /", loc)
	}

	// 6. Re-verification cannot republish a hidden listing: the refresh is
	// accepted (200), the facts move forward, the status does not.
	clk.Advance(time.Minute)
	w = serveAdmission(h, http.MethodPost, "/v1/muds/verify", verifyBody, operator)
	refreshed := decodeMUD(t, w.Body.String())
	if w.Code != http.StatusOK || refreshed.Status != directory.StatusHidden || refreshed.ReviewedBy != "" || !refreshed.PolicyCheckedAt.Equal(clk.Now()) {
		t.Fatalf("re-verify while hidden: %d %+v %s", w.Code, refreshed, w.Body)
	}
	if stored, _, _ := store.GetMUD("market"); stored.Status != directory.StatusHidden || stored.ReviewedBy != "zach" || !stored.ReviewedAt.Equal(clk.Now().Add(-time.Minute)) {
		t.Fatalf("hidden record's review changed by re-verify: %+v", stored)
	}
	if got := listedMUDs(t, h); len(got) != 0 {
		t.Fatalf("hidden record re-listed by verification: %+v", got)
	}
	if body := badgeSVG(t, h, "market"); strings.Contains(body, "LIVE") || !strings.Contains(body, `data-mudcast-status="unlisted"`) {
		t.Fatalf("hidden badge lit by re-verification:\n%s", body)
	}

	// 7. The hidden record still owns its slug: another domain's document
	// claiming "market" is refused, and nothing about the hidden record leaks.
	h.wellKnownFetcher = func(_ context.Context, domain string) (*attest.WellKnownDoc, error) {
		doc := marketDoc()
		doc.Name = "Impostor"
		return doc, nil
	}
	w = serveAdmission(h, http.MethodPost, "/v1/muds/verify", `{"domain":"evil.example"}`, operator)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"ownership_conflict"`) {
		t.Fatalf("slug takeover while hidden: %d %s", w.Code, w.Body)
	}
	if stored, _, _ := store.GetMUD("market"); stored.Domain != "market.example" || stored.Name != "Market" {
		t.Fatalf("hidden record overwritten: %+v", stored)
	}

	// 8. Only the operator brings it back.
	if _, err := h.ReviewMUD("market", directory.StatusListed, "zach"); err != nil {
		t.Fatal(err)
	}
	if got := listedMUDs(t, h); len(got) != 1 {
		t.Fatalf("re-listed record not served: %+v", got)
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Hidden is a removal from public surfaces, not a release from policy: the
// record's ownership, delay floor, stop list and client-stream switch keep
// binding unattested streams exactly as they did while it was listed.
func TestHiddenListingKeepsEnforcingPolicy(t *testing.T) {
	store := gateStore(t)
	doc := marketDoc()
	doc.Policy = attest.PolicyInfo{AllowClientStreams: false, MinDelaySec: 45, StopStreams: []string{"s9"}}
	h := New(Config{Directory: store, WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
		return doc, nil
	}})
	if w := serveAdmission(h, http.MethodPost, "/v1/muds/verify", verifyBody, "192.0.2.2:1"); w.Code != http.StatusOK {
		t.Fatalf("verify: %d %s", w.Code, w.Body)
	}
	if _, err := h.ReviewMUD("market", directory.StatusHidden, "zach"); err != nil {
		t.Fatal(err)
	}
	stored, _, _ := store.GetMUD("market")
	if stored.Status != directory.StatusHidden || stored.MinDelaySec != 45 || !stored.ClientStreamsDisabled || len(stored.StopStreams) != 1 || stored.StopStreams[0] != "s9" {
		t.Fatalf("hide dropped policy: %+v", stored)
	}

	admit := func(mud, streamID string, delay int) (mudcast.StreamMeta, error) {
		hello := mudcast.HelloMessage{Meta: mudcast.StreamMeta{StreamID: streamID, SessionID: "sess", MUD: mud, DelaySec: delay}}
		_, err := h.verifyHelloAttestation(context.Background(), &hello)
		return hello.Meta, err
	}
	// Client streams are refused by slug, by domain and by endpoint while hidden.
	for _, claim := range []string{"market", "market.example", "play.market.example:4000"} {
		if _, err := admit(claim, "s1", 5); !errors.Is(err, ErrClientStreamsDisabled) {
			t.Fatalf("%q: %v, want client streams disabled", claim, err)
		}
	}
	// The stop list and the delay floor come from the same record.
	doc.Policy.AllowClientStreams = true
	if w := serveAdmission(h, http.MethodPost, "/v1/muds/verify", verifyBody, "192.0.2.2:1"); w.Code != http.StatusOK {
		t.Fatalf("re-verify: %d %s", w.Code, w.Body)
	}
	if stored, _, _ = store.GetMUD("market"); stored.Status != directory.StatusHidden {
		t.Fatalf("re-verify republished: %+v", stored)
	}
	if _, err := admit("market", "s9", 60); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("stopped stream admitted while hidden: %v", err)
	}
	if meta, err := admit("market", "s1", 5); err != nil || meta.DelaySec != 45 || !meta.Capabilities.DelayEnforced {
		t.Fatalf("delay floor dropped while hidden: %+v %v", meta, err)
	}
	if meta, err := admit("unrelated.example", "s1", 5); err != nil || meta.DelaySec != 5 {
		t.Fatalf("policy leaked to another MUD: %+v %v", meta, err)
	}
}

// POST /v1/muds/verify is a public write like every other: a cross-origin
// request is refused before it causes an outbound fetch or touches the store.
func TestVerifyMUDOriginCheck(t *testing.T) {
	store := gateStore(t)
	fetches := 0
	h := New(Config{Directory: store, WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
		fetches++
		return marketDoc(), nil
	}})
	r := httptest.NewRequest(http.MethodPost, "/v1/muds/verify", strings.NewReader(verifyBody))
	r.RemoteAddr = "192.0.2.2:1"
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"origin_forbidden"`) {
		t.Fatalf("cross-origin verify: %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("cross-origin verify granted CORS")
	}
	if fetches != 0 {
		t.Fatalf("cross-origin verify caused %d fetches", fetches)
	}
	if list, _ := store.ListMUDs(directory.MUDFilter{IncludeUnlisted: true}); len(list) != 0 {
		t.Fatalf("cross-origin verify wrote %+v", list)
	}
	// The refusal itself is never cached, and it costs no rate-limit token:
	// the origin check comes first, as on the other public writes.
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("refusal Cache-Control = %q", cc)
	}
	for i := range 5 {
		r = httptest.NewRequest(http.MethodPost, "/v1/muds/verify", strings.NewReader(verifyBody))
		r.RemoteAddr = "192.0.2.2:1"
		r.Header.Set("Origin", "https://evil.example")
		w = httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("cross-origin verify %d: %d (the burst is 5; the origin check must not consume it)", i, w.Code)
		}
	}
	// Same-origin and origin-less requests (the CLI, curl, the hub's own UI) pass.
	for _, origin := range []string{"", "http://hub.example"} {
		r = httptest.NewRequest(http.MethodPost, "http://hub.example/v1/muds/verify", strings.NewReader(verifyBody))
		r.RemoteAddr = "192.0.2.2:1"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w = httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("verify with Origin %q: %d %s", origin, w.Code, w.Body)
		}
	}
}

// Public listings and clip media are never cached: a stream stop, a clip
// takedown or a listing review must reach clients on the next request.
func TestPublicListingsAreNeverCached(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))
	tmp := t.TempDir()
	store, err := directory.OpenFileStore(tmp + "/directory.json")
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Directory: store, ClipsDir: tmp + "/clips", Now: clk.Now})
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta("fresh", 30, true)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.IngestFrame("fresh", "sess-fresh", mudcast.Frame{Seq: 1, DtMS: 100, Code: mudcast.CodeOutput, Data: mustJSON(t, "published line\n")}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(31 * time.Second)
	h.Flush(clk.Now())
	w := serveAdmission(h, http.MethodPost, "/v1/streams/fresh/clips", `{"title":"Fresh"}`, "192.0.2.3:1")
	if w.Code != http.StatusCreated {
		t.Fatalf("create clip: %d %s", w.Code, w.Body)
	}
	var created struct {
		ClipID string `json:"clip_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.ClipID == "" {
		t.Fatalf("created clip: %v %s", err, w.Body)
	}

	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, "/v1/streams"},
		{http.MethodGet, "/v1/streams?x=1"},
		{http.MethodGet, "/v1/clips"},
		{http.MethodGet, "/v1/clips?mud=darkpawns"},
		{http.MethodGet, "/v1/muds"},
		{http.MethodGet, "/v1/streams/fresh/clip.mcast"},
		{http.MethodGet, "/v1/clips/" + created.ClipID + ".mcast"},
	} {
		w := serveAdmission(h, tc.method, tc.target, "", "192.0.2.9:1")
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", tc.method, tc.target, w.Code, w.Body)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q, want no-store", tc.method, tc.target, cc)
		}
	}
	// The small preview cards stay cacheable for five minutes, PNG included.
	for _, target := range []string{"/v1/clips/" + created.ClipID + "/card.svg", "/v1/clips/" + created.ClipID + "/card.png"} {
		w := serveAdmission(h, http.MethodGet, target, "", "192.0.2.9:1")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=300" {
			t.Errorf("%s: Cache-Control = %q, want public, max-age=300", target, cc)
		}
	}
	// Errors on these routes carry the same header so a refusal is never
	// held by a shared cache either.
	if w := serveAdmission(h, http.MethodGet, "/v1/streams/ghost/clip.mcast", "", "192.0.2.9:1"); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("missing stream export: %d Cache-Control=%q", w.Code, w.Header().Get("Cache-Control"))
	}
}
