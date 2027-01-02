package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func serveAdmission(h *Hub, method, target, body, addr string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = addr
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	return w
}

func TestAdmissionPerRouteQuotas(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	h := New(Config{Now: func() time.Time { return now }})
	const ip = "[2001:db8::1]:1000"
	for i := 0; i < 10; i++ {
		if w := serveAdmission(h, "POST", "/v1/device/code", "{}", ip); w.Code != http.StatusOK {
			t.Fatalf("code %d: %d", i, w.Code)
		}
	}
	// The same /64 shares the bucket.
	if w := serveAdmission(h, "POST", "/v1/device/code", "{}", "[2001:db8::2]:1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("device code not limited: %d", w.Code)
	}
	if w := serveAdmission(h, "GET", "/v1/device/lookup?code=AAAAAA", "", ip); w.Code != http.StatusNotFound {
		t.Fatalf("lookup shares the device code quota: %d", w.Code)
	}
	var last string
	for i := 0; i < 61; i++ {
		last = serveAdmission(h, "POST", "/v1/device/token", `{"device_code":"x"}`, ip).Body.String()
	}
	if !strings.Contains(last, "slow_down") {
		t.Fatalf("token polling not limited: %s", last)
	}
}

func TestAdmissionDottedSlugCannotClaimOtherDomain(t *testing.T) {
	doc := &attest.WellKnownDoc{Slug: "victim.example"}
	if got := wellKnownSlug(doc, "attacker.example"); got != "" {
		t.Fatalf("foreign domain slug accepted: %q", got)
	}
	if got := wellKnownSlug(doc, "victim.example"); got != "victim.example" {
		t.Fatalf("own domain slug rejected: %q", got)
	}
}

func TestAdmissionAttestedIdentityBound(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	pub, priv, err := mudcast.GenerateSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{
		Now: func() time.Time { return now },
		WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
			return &attest.WellKnownDoc{
				Spec: attest.WellKnownSpec, Slug: "market",
				Policy:      attest.PolicyInfo{AllowClientStreams: true},
				SigningKeys: []attest.SigningKey{{KeyID: "k", Alg: attest.AlgEd25519, Pub: pub}},
			}, nil
		},
	})
	att := &mudcast.SessionAttestation{Domain: "market.example", MUD: "market", Character: "Pippin",
		BroadcasterType: mudcast.BroadcasterAI, IssuedAt: now, KeyID: "k"}
	if err := mudcast.SignAttestation(priv, att); err != nil {
		t.Fatal(err)
	}
	hello := &mudcast.HelloMessage{Attestation: att}
	hello.Meta.BroadcasterType = mudcast.BroadcasterHuman
	if _, err := h.verifyHelloAttestation(context.Background(), hello); err == nil {
		t.Fatal("AI attestation accepted for a human label")
	}
	hello.Meta.BroadcasterType = ""
	if _, err := h.verifyHelloAttestation(context.Background(), hello); err != nil {
		t.Fatal(err)
	}
	if hello.Meta.BroadcasterType != mudcast.BroadcasterAI || hello.Meta.Character != "Pippin" {
		t.Fatalf("attested identity not applied: %+v", hello.Meta)
	}
}

func TestAdmissionPairingTextStripsSpoofingRunes(t *testing.T) {
	if got := sanitizePairingText("a‮b\u0085c⁦d", 10); got != "abcd" {
		t.Fatalf("got %q", got)
	}
}

func TestAdmissionBadgeMatchingAndLabel(t *testing.T) {
	store, err := directory.OpenFileStore(t.TempDir() + "/d.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertMUD(directory.MUDRecord{Slug: "market", Domain: "market.example", Name: "Market"}); err != nil {
		t.Fatal(err)
	}
	listMUD(t, store, "market")
	h := New(Config{Directory: store})
	meta := testMeta("other", 0, true)
	meta.MUD, meta.MUDName, meta.Slug = "elsewhere.example", "Market", "market"
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: meta}); err != nil {
		t.Fatal(err)
	}
	get := func() string {
		label := strings.Repeat("%C3%A9", 30) + "%01"
		return serveAdmission(h, "GET", "/v1/muds/market/badge.svg?label="+label, "", "192.0.2.1:1").Body.String()
	}
	if body := get(); strings.Contains(body, "LIVE") || !utf8.ValidString(body) {
		t.Fatalf("false match or invalid label: %s", body)
	}
	meta = testMeta("mine", 0, true)
	meta.MUD = "market.example"
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: meta}); err != nil {
		t.Fatal(err)
	}
	if body := get(); !strings.Contains(body, "LIVE · 1 stream") {
		t.Fatalf("domain claim not counted: %s", body)
	}
}
