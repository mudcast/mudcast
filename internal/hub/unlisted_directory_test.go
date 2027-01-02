package hub

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Merged privacy semantics: the directory integration (ranking by hub-observed
// broadcast activity, docs/LAUNCH-DECISIONS.md) must not become a promotion
// surface for an unlisted broadcast. The "recently streamed" tier and the
// "Streamed <date>" pill both read MUDRecord.LastBroadcastAt, which the hub
// writes from Flush for verified streams that published frames. An unlisted
// stream is verified and publishes like any other, so without the visibility
// check it would record that its game was broadcast, and when, on a public
// surface the broadcaster never agreed to. Synthetic streams only.

// pairedAttestedBatch approves a pairing for slug/character with the given
// visibility (dev hub: typed broadcaster name, no session) and opens the
// grant's stream through the batch transport with a signed attestation, so
// the hub marks it verified_mud. The one frame is published by the Flush
// that follows.
func pairedAttestedBatch(t *testing.T, h *Hub, clk *fakeClock, priv ed25519.PrivateKey, broadcaster, slug, character, visibility, text string) string {
	t.Helper()
	dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: slug, Character: character, Title: "Quiet practice"}, "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := h.Pairing().ApproveWithVisibility(dc.UserCode, broadcaster, visibility); err != nil {
		t.Fatalf("ApproveWithVisibility: %v", err)
	}
	tok, status := h.Pairing().Poll(dc.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("Poll status %d", status)
	}
	att := signTestAttestation(t, priv, slug+".example", slug, character, 0, clk.Now())
	body, err := json.Marshal(mudcast.BatchRequest{
		BatchID:   "b-" + tok.StreamID,
		StreamID:  tok.StreamID,
		SessionID: "sess-" + tok.StreamID,
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta: mudcast.StreamMeta{
				StreamID:  tok.StreamID,
				SessionID: "sess-" + tok.StreamID,
				Title:     "Quiet practice",
				MUD:       slug,
				Character: character,
			},
			Attestation: att,
		},
		Frames: []mudcast.Frame{{Seq: 1, DtMS: 0, Code: mudcast.CodeOutput, Data: mustJSON(t, text)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/ingest/batch", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	r.RemoteAddr = "192.0.2.9:1"
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("attested batch %s: %d %s", tok.StreamID, w.Code, w.Body)
	}
	return tok.StreamID
}

// directoryMUDs returns GET /v1/muds decoded, in display order.
func directoryMUDs(t *testing.T, h *Hub) []directory.MUDRecord {
	t.Helper()
	w := serveAdmission(h, http.MethodGet, "/v1/muds", "", "192.0.2.9:1")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /v1/muds: %d %s", w.Code, w.Body)
	}
	var list []directory.MUDRecord
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode /v1/muds: %v %s", err, w.Body)
	}
	return list
}

func TestUnlistedStreamRecordsNoDirectoryActivity(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	store := rankingStore(t, t0) // gamma: listed, verified, never broadcast; beta: broadcast an hour ago
	doc, priv := makeTestWellKnown(t, "gamma", 0)
	h := New(Config{
		Now:           clk.Now,
		Directory:     store,
		PublicBaseURL: "https://hub.example",
		RequireAuth:   true,
		WellKnownFetcher: func(_ context.Context, domain string) (*attest.WellKnownDoc, error) {
			if domain == "gamma.example" {
				return doc, nil
			}
			return nil, attest.ErrInvalidDomain
		},
	})

	streamID := pairedAttestedBatch(t, h, clk, priv, "quiet", "gamma", "Hero", "unlisted", "a quiet line\n")
	h.Flush(clk.Now())

	// The broadcast is live and verified, so it would rank — but it is unlisted.
	s, ok := h.streams[streamID]
	if !ok || !s.meta.Capabilities.VerifiedMUD || !s.unlisted() {
		t.Fatalf("stream %s: verified=%v unlisted=%v", streamID, ok && s.meta.Capabilities.VerifiedMUD, ok && s.unlisted())
	}
	if rec, _, _ := store.GetMUD("gamma"); !rec.LastBroadcastAt.IsZero() {
		t.Fatalf("unlisted broadcast recorded directory activity: last_broadcast_at=%s", rec.LastBroadcastAt)
	}

	// Public directory: gamma carries no last_broadcast_at and is not promoted
	// over beta, whose recorded activity is older than this broadcast.
	want := []string{"beta", "alpha", "delta", "epsilon", "gamma"}
	got := rankedSlugs(t, h)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("GET /v1/muds order %v, want %v", got, want)
	}
	for _, rec := range directoryMUDs(t, h) {
		if rec.Slug == "gamma" && !rec.LastBroadcastAt.IsZero() {
			t.Fatalf("GET /v1/muds serves last_broadcast_at %s for the unlisted broadcast's game", rec.LastBroadcastAt)
		}
	}
	w := serveAdmission(h, http.MethodGet, "/v1/muds", "", "192.0.2.9:1")
	if strings.Contains(w.Body.String(), "quiet") || strings.Contains(w.Body.String(), streamID) {
		t.Fatalf("GET /v1/muds names the unlisted broadcaster or stream:\n%s", w.Body)
	}

	// The published end records nothing either.
	if _, _, err := h.IngestFrame(streamID, "sess-"+streamID, mudcast.Frame{Seq: 2, Code: mudcast.CodeExit}); err != nil {
		t.Fatalf("IngestFrame(exit): %v", err)
	}
	clk.Advance(time.Second)
	h.Flush(clk.Now())
	if rec, _, _ := store.GetMUD("gamma"); !rec.LastBroadcastAt.IsZero() {
		t.Fatalf("unlisted broadcast's end recorded directory activity: %+v", rec)
	}

	// Control: the same attested broadcast approved public records activity
	// and promotes its game to the live tier, as the ranking tests describe.
	pubID := pairedAttestedBatch(t, h, clk, priv, "loud", "gamma", "Hero", "public", "a loud line\n")
	h.Flush(clk.Now())
	rec, _, _ := store.GetMUD("gamma")
	if !rec.LastBroadcastAt.Equal(t0.Add(time.Second)) {
		t.Fatalf("public broadcast not recorded: %+v", rec)
	}
	if got := rankedSlugs(t, h); got[0] != "gamma" {
		t.Fatalf("GET /v1/muds order %v, want gamma first while its public verified stream is live", got)
	}
	_ = pubID
}

// The store itself never trusts a caller for activity, and the hub is the only
// writer: an unlisted stream cannot reach RecordBroadcast through any path
// because the only call site is Flush, guarded by visibility. This pins the
// guard at the hub level with a directory that records every call.
func TestRecordBroadcastNeverCalledForUnlistedStream(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	base := rankingStore(t, t0)
	calls := &recordingDirectory{Store: base}
	doc, priv := makeTestWellKnown(t, "gamma", 0)
	h := New(Config{
		Now:       clk.Now,
		Directory: calls,
		WellKnownFetcher: func(_ context.Context, domain string) (*attest.WellKnownDoc, error) {
			if domain == "gamma.example" {
				return doc, nil
			}
			return nil, attest.ErrInvalidDomain
		},
	})
	pairedAttestedBatch(t, h, clk, priv, "quiet", "gamma", "Hero", "unlisted", "a quiet line\n")
	h.Flush(clk.Now())
	h.Flush(clk.Now().Add(time.Minute))
	if len(calls.broadcasts) != 0 {
		t.Fatalf("RecordBroadcast called %d time(s) for an unlisted broadcast: %v", len(calls.broadcasts), calls.broadcasts)
	}
	pairedAttestedBatch(t, h, clk, priv, "loud", "gamma", "Hero", "public", "a loud line\n")
	h.Flush(clk.Now().Add(2 * time.Minute))
	if len(calls.broadcasts) != 1 || calls.broadcasts[0].slug != "gamma" {
		t.Fatalf("RecordBroadcast calls for the public control = %v, want one for gamma", calls.broadcasts)
	}
}

// recordingDirectory wraps a Store and notes every RecordBroadcast call.
type recordingDirectory struct {
	directory.Store
	broadcasts []struct {
		slug string
		at   time.Time
	}
}

func (r *recordingDirectory) RecordBroadcast(slug string, at time.Time) (directory.MUDRecord, bool, error) {
	r.broadcasts = append(r.broadcasts, struct {
		slug string
		at   time.Time
	}{slug, at})
	return r.Store.RecordBroadcast(slug, at)
}
