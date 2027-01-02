package hub

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Directory ranking at the HTTP surface (docs/LAUNCH-DECISIONS.md):
// verified games streaming now first, then recently streamed, then
// alphabetical. Only hub-attributed published activity counts — an
// unverified producer typing a game's slug, and a delayed stream that has
// not published yet, promote nothing. Synthetic streams only.

func rankingStore(t *testing.T, t0 time.Time) directory.Store {
	t.Helper()
	store, err := directory.OpenFileStore(filepath.Join(t.TempDir(), "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	seed := func(slug, name string, verified bool, lastBroadcast time.Time) {
		t.Helper()
		rec := directory.MUDRecord{
			Slug: slug, Domain: slug + ".example", Name: name,
			Verified: verified, SupportsMUDcast: verified,
			LastBroadcastAt: lastBroadcast,
			PolicyCheckedAt: t0, UpdatedAt: t0,
		}
		if err := store.UpsertMUD(rec); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ReviewMUD(slug, directory.StatusListed, "tester", t0); err != nil {
			t.Fatal(err)
		}
	}
	seed("alpha", "Alpha", true, time.Time{})
	seed("beta", "Beta", true, t0.Add(-time.Hour))
	seed("gamma", "Gamma", true, time.Time{})
	seed("delta", "Delta", false, t0) // newest time, but unverified: never ranks by it
	seed("epsilon", "Epsilon", true, time.Time{})
	return store
}

func rankedSlugs(t *testing.T, h *Hub) []string {
	t.Helper()
	w := serveAdmission(h, http.MethodGet, "/v1/muds", "", "192.0.2.9:1")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /v1/muds: %d %s", w.Code, w.Body)
	}
	var list []directory.MUDRecord
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode /v1/muds: %v %s", err, w.Body)
	}
	slugs := make([]string, len(list))
	for i, rec := range list {
		slugs[i] = rec.Slug
	}
	return slugs
}

func attestedBatch(t *testing.T, h *Hub, clk *fakeClock, domain, slug, streamID string, priv ed25519.PrivateKey, delaySec, attMinDelay int, frameText string) {
	t.Helper()
	att := signTestAttestation(t, priv, domain, slug, "Hero", attMinDelay, clk.Now())
	body, err := json.Marshal(mudcast.BatchRequest{
		BatchID:   "b-" + streamID,
		StreamID:  streamID,
		SessionID: "sess-" + streamID,
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta: mudcast.StreamMeta{
				StreamID:    streamID,
				SessionID:   "sess-" + streamID,
				Title:       "Ranking probe",
				MUD:         slug,
				Broadcaster: "probe",
				Character:   "Hero",
				DelaySec:    delaySec,
			},
			Attestation: att,
		},
		Frames: []mudcast.Frame{{Seq: 1, DtMS: 0, Code: mudcast.CodeOutput, Data: mustJSON(t, frameText)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	w := serveAdmission(h, http.MethodPost, "/v1/ingest/batch", string(body), "192.0.2.9:1")
	if w.Code != http.StatusOK {
		t.Fatalf("attested batch %s: %d %s", streamID, w.Code, w.Body)
	}
}

func TestDirectoryRankingLiveRecentAlphabetical(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	store := rankingStore(t, t0)

	gammaDoc, gammaPriv := makeTestWellKnown(t, "gamma", 0)
	epsDoc, epsPriv := makeTestWellKnown(t, "epsilon", 60)
	docs := map[string]*attest.WellKnownDoc{
		"gamma.example":   gammaDoc,
		"epsilon.example": epsDoc,
	}
	h := New(Config{
		Now:       clk.Now,
		Directory: store,
		WellKnownFetcher: func(_ context.Context, domain string) (*attest.WellKnownDoc, error) {
			if doc, ok := docs[domain]; ok {
				return doc, nil
			}
			return nil, attest.ErrInvalidDomain
		},
	})

	// Gamma: genuinely attested, publishes immediately, stays live.
	attestedBatch(t, h, clk, "gamma.example", "gamma", "gamma-1", gammaPriv, 0, 0, "gamma live\n")
	// Epsilon: attested but held by a 60s policy delay — nothing is
	// published yet at t0, so it must record no activity and rank never.
	attestedBatch(t, h, clk, "epsilon.example", "epsilon", "epsilon-1", epsPriv, 0, 60, "epsilon delayed\n")
	// Alpha: an unverified producer self-asserting verified_mud and typing
	// Alpha's slug. The hub strips the claim; no promotion may follow.
	spoofBody, _ := json.Marshal(mudcast.BatchRequest{
		BatchID: "b-spoof", StreamID: "spoof-1", SessionID: "sess-spoof-1",
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta: mudcast.StreamMeta{
				StreamID: "spoof-1", SessionID: "sess-spoof-1", Title: "Spoof",
				MUD: "alpha", Broadcaster: "mallory", DelaySec: 0,
				Capabilities: mudcast.Capabilities{VerifiedMUD: true},
			},
		},
		Frames: []mudcast.Frame{{Seq: 1, Code: mudcast.CodeOutput, Data: mustJSON(t, "not alpha\n")}},
	})
	if w := serveAdmission(h, http.MethodPost, "/v1/ingest/batch", string(spoofBody), "192.0.2.9:1"); w.Code != http.StatusOK {
		t.Fatalf("spoof batch: %d %s", w.Code, w.Body)
	}

	h.Flush(clk.Now())

	// Recorded activity: gamma yes; alpha (spoof) and epsilon (unpublished) no.
	for slug, wantActivity := range map[string]bool{"gamma": true, "alpha": false, "epsilon": false} {
		rec, ok, err := store.GetMUD(slug)
		if err != nil || !ok {
			t.Fatalf("GetMUD %s: ok=%v err=%v", slug, ok, err)
		}
		if got := !rec.LastBroadcastAt.IsZero(); got != wantActivity {
			t.Fatalf("%s LastBroadcastAt recorded=%v, want %v (%+v)", slug, got, wantActivity, rec)
		}
	}

	want := []string{"gamma", "beta", "alpha", "delta", "epsilon"}
	got := rankedSlugs(t, h)
	if len(got) != len(want) {
		t.Fatalf("GET /v1/muds order %v, want %v", got, want)
	}
	for i, slug := range want {
		if got[i] != slug {
			t.Fatalf("GET /v1/muds order %v, want %v", got, want)
		}
	}
}

// A verified stream records broadcast activity only once frames actually
// publish — first at first publication, then again at its published end —
// and a stream that never publishes leaves no activity behind.
func TestBroadcastActivityRecordedOnlyOnPublish(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	store := rankingStore(t, t0)

	doc, priv := makeTestWellKnown(t, "gamma", 60)
	h := New(Config{
		Now:       clk.Now,
		Directory: store,
		WellKnownFetcher: func(_ context.Context, domain string) (*attest.WellKnownDoc, error) {
			if domain == "gamma.example" {
				return doc, nil
			}
			return nil, attest.ErrInvalidDomain
		},
	})

	attestedBatch(t, h, clk, "gamma.example", "gamma", "gamma-slow", priv, 0, 60, "held line\n")
	h.Flush(clk.Now()) // still inside the 60s delay ring
	rec, _, _ := store.GetMUD("gamma")
	if !rec.LastBroadcastAt.IsZero() {
		t.Fatalf("unpublished stream recorded activity: %+v", rec)
	}

	clk.Advance(61 * time.Second)
	h.Flush(clk.Now())
	rec, _, _ = store.GetMUD("gamma")
	if !rec.LastBroadcastAt.Equal(t0.Add(61 * time.Second)) {
		t.Fatalf("first publication not recorded at publish time: %+v", rec)
	}

	// Published end advances the recorded activity to the end time.
	if _, _, err := h.IngestFrame("gamma-slow", "sess-gamma-slow", mudcast.Frame{Seq: 2, Code: mudcast.CodeExit}); err != nil {
		t.Fatalf("IngestFrame(exit): %v", err)
	}
	clk.Advance(61 * time.Second)
	h.Flush(clk.Now())
	rec, _, _ = store.GetMUD("gamma")
	if !rec.LastBroadcastAt.Equal(t0.Add(122 * time.Second)) {
		t.Fatalf("published end not recorded: %+v", rec)
	}
}
