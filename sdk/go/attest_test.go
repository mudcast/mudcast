package mudcast

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestGenerateSigningKeyAndParse(t *testing.T) {
	pubB64, priv, err := GenerateSigningKey()
	if err != nil {
		t.Fatalf("GenerateSigningKey: %v", err)
	}
	if strings.Contains(pubB64, "=") {
		t.Fatalf("expected unpadded base64url public key, got %q", pubB64)
	}
	rawPub, err := base64.RawURLEncoding.DecodeString(pubB64)
	if err != nil {
		t.Fatalf("decode pub: %v", err)
	}
	if len(rawPub) != ed25519.PublicKeySize {
		t.Fatalf("expected %d-byte public key, got %d", ed25519.PublicKeySize, len(rawPub))
	}
	derivedPub := priv.Public().(ed25519.PublicKey)
	if !derivedPub.Equal(ed25519.PublicKey(rawPub)) {
		t.Fatalf("public key mismatch with private key")
	}

	// ParseSigningKey should accept 32-byte seed and 64-byte full key.
	seedB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())
	parsedFromSeed, err := ParseSigningKey(seedB64)
	if err != nil {
		t.Fatalf("ParseSigningKey(seed): %v", err)
	}
	if !parsedFromSeed.Equal(priv) {
		t.Fatalf("parsed seed key does not equal generated key")
	}

	fullB64 := base64.RawURLEncoding.EncodeToString(priv)
	parsedFromFull, err := ParseSigningKey(fullB64)
	if err != nil {
		t.Fatalf("ParseSigningKey(full): %v", err)
	}
	if !parsedFromFull.Equal(priv) {
		t.Fatalf("parsed full key does not equal generated key")
	}

	if _, err := ParseSigningKey(""); err == nil {
		t.Fatalf("expected error on empty signing key")
	}
	if _, err := ParseSigningKey("not-valid-key"); err == nil {
		t.Fatalf("expected error on invalid signing key length")
	}
}

func TestSignAttestation(t *testing.T) {
	pubB64, priv, err := GenerateSigningKey()
	if err != nil {
		t.Fatalf("GenerateSigningKey: %v", err)
	}
	rawPub, _ := base64.RawURLEncoding.DecodeString(pubB64)
	pub := ed25519.PublicKey(rawPub)

	// Zero IssuedAt should be populated automatically in UTC.
	att := &SessionAttestation{
		Domain:          "darkpawns.org",
		MUD:             "darkpawns",
		Character:       "Pippin",
		BroadcasterType: BroadcasterAI,
		MinDelaySec:     90,
		KeyID:           "dp-2026-01",
	}
	before := time.Now().UTC().Add(-time.Second)
	if err := SignAttestation(priv, att); err != nil {
		t.Fatalf("SignAttestation: %v", err)
	}
	after := time.Now().UTC().Add(time.Second)

	if att.IssuedAt.IsZero() || att.IssuedAt.Before(before) || att.IssuedAt.After(after) {
		t.Fatalf("expected IssuedAt near now UTC, got %v", att.IssuedAt)
	}
	if att.Signature == "" || strings.Contains(att.Signature, "=") {
		t.Fatalf("expected unpadded base64url signature, got %q", att.Signature)
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(att.Signature)
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	if !ed25519.Verify(pub, att.CanonicalBytes(), sigBytes) {
		t.Fatalf("ed25519.Verify failed for signed attestation")
	}

	// Explicit IssuedAt should be preserved and formatted as RFC3339Nano UTC in CanonicalBytes.
	fixed := time.Date(2026, 12, 26, 20, 0, 0, 123456000, time.FixedZone("EST", -5*3600))
	att2 := &SessionAttestation{
		Domain:          "darkpawns.org",
		MUD:             "darkpawns",
		Character:       "Arcanis",
		BroadcasterType: BroadcasterHuman,
		MinDelaySec:     60,
		IssuedAt:        fixed,
		KeyID:           "dp-2026-01",
	}
	if err := SignAttestation(priv, att2); err != nil {
		t.Fatalf("SignAttestation(fixed): %v", err)
	}
	if !att2.IssuedAt.Equal(fixed) {
		t.Fatalf("expected IssuedAt preserved, got %v", att2.IssuedAt)
	}
	wantPrefix := "mudcast-attestation/1\n" +
		`{"mud":"darkpawns","character":"Arcanis","broadcaster_type":"human","min_delay_sec":60,"issued_at":"2026-12-27T01:00:00.123456Z","kid":"dp-2026-01"}`
	if got := string(att2.CanonicalBytes()); got != wantPrefix {
		t.Fatalf("CanonicalBytes mismatch:\ngot:  %s\nwant: %s", got, wantPrefix)
	}
}

func TestSignAttestationValidationErrors(t *testing.T) {
	_, priv, err := GenerateSigningKey()
	if err != nil {
		t.Fatalf("GenerateSigningKey: %v", err)
	}

	cases := []struct {
		name string
		priv ed25519.PrivateKey
		att  *SessionAttestation
	}{
		{"nil attestation", priv, nil},
		{"bad private key size", ed25519.PrivateKey("short"), &SessionAttestation{MUD: "dp", KeyID: "k1"}},
		{"missing mud", priv, &SessionAttestation{KeyID: "k1"}},
		{"missing kid", priv, &SessionAttestation{MUD: "dp"}},
		{"negative min_delay_sec", priv, &SessionAttestation{MUD: "dp", KeyID: "k1", MinDelaySec: -1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := SignAttestation(tc.priv, tc.att); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
