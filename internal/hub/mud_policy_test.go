package hub

import (
	"context"
	"errors"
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

func policyStore(t *testing.T, recs ...directory.MUDRecord) *directory.FileStore {
	t.Helper()
	s, err := directory.OpenFileStore(filepath.Join(t.TempDir(), "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if err := s.UpsertMUD(r); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestClientStreamPolicy(t *testing.T) {
	h := New(Config{Directory: policyStore(t,
		directory.MUDRecord{Slug: "slow", Name: "Slow MUD", Domain: "slow.org", Telnet: "play.slow.org:4000", MinDelaySec: 90},
		directory.MUDRecord{Slug: "closed", Domain: "closed.org", TelnetTLS: "closed.org:7778", ClientStreamsDisabled: true},
		directory.MUDRecord{Slug: "squat", Domain: "squat.org", Telnet: "slow.org:1", ClientStreamsDisabled: true},
	)})
	check := func(mud string) (mudcast.HelloMessage, attestResult, error) {
		hello := mudcast.HelloMessage{Meta: mudcast.StreamMeta{MUD: mud, DelaySec: 5}}
		res, err := h.verifyHelloAttestation(context.Background(), &hello)
		return hello, res, err
	}
	for _, claim := range []string{"slow", "SLOW.ORG.", "slow.org:1", "play.slow.org", "play.slow.org:4000", "Slow MUD"} {
		hello, res, err := check(claim)
		if err != nil || res.verified || res.minDelaySec != 90 || hello.Meta.DelaySec != 90 {
			t.Fatalf("%q: %+v %d %v", claim, res, hello.Meta.DelaySec, err)
		}
	}
	for _, claim := range []string{"closed", "closed.org", "closed.org:7778"} {
		if _, _, err := check(claim); !errors.Is(err, ErrClientStreamsDisabled) {
			t.Fatalf("%q: %v", claim, err)
		}
	}
	if _, res, err := check("unlisted.org"); err != nil || res.minDelaySec != 0 {
		t.Fatalf("unlisted: %+v %v", res, err)
	}
}

func TestAttestationCannotTakeListedSlugAndVerifyConflicts(t *testing.T) {
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	doc, priv := makeTestWellKnown(t, "darkpawns", 0)
	store := policyStore(t, directory.MUDRecord{Slug: "darkpawns", Domain: "darkpawns.org", Name: "Real"})
	h := New(Config{
		Now:              func() time.Time { return now },
		Directory:        store,
		WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) { return doc, nil },
	})
	hello := mudcast.HelloMessage{Attestation: signTestAttestation(t, priv, "evil.org", "darkpawns", "A", 0, now)}
	if _, err := h.verifyHelloAttestation(context.Background(), &hello); !errors.Is(err, ErrInvalidAttestation) {
		t.Fatalf("impostor attestation: %v", err)
	}

	w := httptest.NewRecorder()
	h.handleVerifyMUD(w, httptest.NewRequest(http.MethodPost, "/v1/muds/verify", strings.NewReader(`{"domain":"evil.org"}`)))
	if w.Code != http.StatusConflict {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if rec, _, _ := store.GetMUD("darkpawns"); rec.Name != "Real" || rec.Domain != "darkpawns.org" {
		t.Fatalf("listing changed: %+v", rec)
	}
}
