package attest

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func generateTestKeypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	return pub, priv
}

func sampleWellKnownDoc(kid string, pub ed25519.PublicKey) WellKnownDoc {
	return WellKnownDoc{
		Spec:    WellKnownSpec,
		Name:    "Dark Pawns",
		Slug:    "darkpawns",
		PlayURL: "https://darkpawns.org/play",
		LiveURL: "https://darkpawns.org/live",
		Connect: ConnectInfo{
			TelnetTLS:     "darkpawns.org:7778",
			Telnet:        "darkpawns.org:7777",
			MudletPackage: "https://darkpawns.org/download/darkpawns.mpackage",
		},
		Policy: PolicyInfo{
			MinDelaySec:        90,
			AllowClientStreams: true,
		},
		SigningKeys: []SigningKey{
			{
				KeyID: kid,
				Alg:   AlgEd25519,
				Pub:   base64.RawURLEncoding.EncodeToString(pub),
			},
		},
	}
}

func TestFetchWellKnown_HTTPSValid(t *testing.T) {
	pub, _ := generateTestKeypair(t)
	want := sampleWellKnownDoc("dp-2026-01", pub)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != WellKnownPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(want)
	}))
	defer srv.Close()

	domain := srv.Listener.Addr().String()
	got, err := FetchWellKnown(context.Background(), srv.Client(), domain)
	if err != nil {
		t.Fatalf("FetchWellKnown failed: %v", err)
	}
	if got.Spec != WellKnownSpec || got.Slug != "darkpawns" || got.Policy.MinDelaySec != 90 {
		t.Fatalf("unexpected doc: %+v", got)
	}
	if len(got.SigningKeys) != 1 || got.SigningKeys[0].KeyID != "dp-2026-01" {
		t.Fatalf("unexpected signing keys: %+v", got.SigningKeys)
	}
}

func TestFetchWellKnown_InvalidSpec(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"spec":"mudcast-wellknown/999","name":"Bad","slug":"bad"}`))
	}))
	defer srv.Close()

	_, err := FetchWellKnownURL(context.Background(), srv.Client(), srv.URL)
	if !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("expected ErrInvalidSpec, got: %v", err)
	}
}

func TestFetchWellKnown_OversizedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Write > 64 KiB
		padding := strings.Repeat("a", MaxWellKnownBytes+1024)
		_, _ = w.Write([]byte(`{"spec":"mudcast-wellknown/1","name":"` + padding + `","slug":"big"}`))
	}))
	defer srv.Close()

	_, err := FetchWellKnownURL(context.Background(), srv.Client(), srv.URL)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("expected ErrResponseTooLarge, got: %v", err)
	}
}

func TestFetchWellKnown_RejectsCrossHostRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"spec":"mudcast-wellknown/1","name":"Evil","slug":"evil"}`))
	}))
	defer other.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+WellKnownPath, http.StatusFound)
	}))
	defer srv.Close()

	_, err := FetchWellKnownURL(context.Background(), srv.Client(), srv.URL)
	if !errors.Is(err, ErrCrossHostRedirect) {
		t.Fatalf("expected ErrCrossHostRedirect, got: %v", err)
	}
}

func TestFetchWellKnown_AllowsSameHostRedirect(t *testing.T) {
	pub, _ := generateTestKeypair(t)
	want := sampleWellKnownDoc("dp-2026-01", pub)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == WellKnownPath {
			http.Redirect(w, r, "/v1/mudcast.json", http.StatusFound)
			return
		}
		if r.URL.Path == "/v1/mudcast.json" {
			_ = json.NewEncoder(w).Encode(want)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	got, err := FetchWellKnownURL(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("same-host redirect should succeed, got: %v", err)
	}
	if got.Slug != "darkpawns" {
		t.Fatalf("unexpected slug: %q", got.Slug)
	}
}

func TestSignAndVerifyAttestation(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	_, wrongPriv := generateTestKeypair(t)

	doc := sampleWellKnownDoc("dp-2026-01", pub)
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)

	att := SessionAttestation{
		MUD:             "darkpawns",
		Character:       "Pippin",
		BroadcasterType: "ai",
		MinDelaySec:     90,
		IssuedAt:        now.Add(-30 * time.Second),
		KeyID:           "dp-2026-01",
	}

	sig, err := SignAttestation(priv, att)
	if err != nil {
		t.Fatalf("SignAttestation failed: %v", err)
	}

	// 1. Valid signature
	if err := VerifyAttestation(&doc, att, sig, now, 5*time.Minute); err != nil {
		t.Fatalf("expected valid attestation, got error: %v", err)
	}

	// 2. Wrong signing key
	wrongSig, err := SignAttestation(wrongPriv, att)
	if err != nil {
		t.Fatalf("SignAttestation(wrongPriv) failed: %v", err)
	}
	if err := VerifyAttestation(&doc, att, wrongSig, now, 5*time.Minute); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong key, got: %v", err)
	}

	// 3. Tampered attestation field
	tampered := att
	tampered.Character = "Arcanis"
	if err := VerifyAttestation(&doc, tampered, sig, now, 5*time.Minute); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered field, got: %v", err)
	}

	// 4. Expired timestamp skew
	expiredAtt := att
	expiredAtt.IssuedAt = now.Add(-10 * time.Minute)
	expiredSig, _ := SignAttestation(priv, expiredAtt)
	if err := VerifyAttestation(&doc, expiredAtt, expiredSig, now, 5*time.Minute); !errors.Is(err, ErrAttestationSkew) {
		t.Fatalf("expected ErrAttestationSkew for expired attestation, got: %v", err)
	}

	// 5. Future timestamp skew
	futureAtt := att
	futureAtt.IssuedAt = now.Add(10 * time.Minute)
	futureSig, _ := SignAttestation(priv, futureAtt)
	if err := VerifyAttestation(&doc, futureAtt, futureSig, now, 5*time.Minute); !errors.Is(err, ErrAttestationSkew) {
		t.Fatalf("expected ErrAttestationSkew for future attestation, got: %v", err)
	}

	// 6. Unknown kid
	unknownKidAtt := att
	unknownKidAtt.KeyID = "dp-unknown"
	unknownKidSig, _ := SignAttestation(priv, unknownKidAtt)
	if err := VerifyAttestation(&doc, unknownKidAtt, unknownKidSig, now, 5*time.Minute); !errors.Is(err, ErrUnknownKeyID) {
		t.Fatalf("expected ErrUnknownKeyID, got: %v", err)
	}

	// 7. Invalid spec in WellKnownDoc
	badDoc := doc
	badDoc.Spec = "mudcast-wellknown/0"
	if err := VerifyAttestation(&badDoc, att, sig, now, 5*time.Minute); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("expected ErrInvalidSpec, got: %v", err)
	}

	// 8. MUD mismatch
	otherMUDAtt := att
	otherMUDAtt.MUD = "other-mud"
	otherMUDSig, _ := SignAttestation(priv, otherMUDAtt)
	if err := VerifyAttestation(&doc, otherMUDAtt, otherMUDSig, now, 5*time.Minute); !errors.Is(err, ErrMUDMismatch) {
		t.Fatalf("expected ErrMUDMismatch, got: %v", err)
	}
}
