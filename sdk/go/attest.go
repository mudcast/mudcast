package mudcast

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const attestationDomainSeparator = "mudcast-attestation/1\n"

type canonicalAttestationPayload struct {
	MUD             string `json:"mud"`
	Character       string `json:"character"`
	BroadcasterType string `json:"broadcaster_type"`
	MinDelaySec     int    `json:"min_delay_sec"`
	IssuedAt        string `json:"issued_at"`
	KeyID           string `json:"kid"`
}

// CanonicalBytes returns the deterministic, domain-separated byte sequence signed by Ed25519.
// It matches the canonical format verified by /.well-known/mudcast.json hubs.
func (a SessionAttestation) CanonicalBytes() []byte {
	payload := canonicalAttestationPayload{
		MUD:             a.MUD,
		Character:       a.Character,
		BroadcasterType: a.BroadcasterType,
		MinDelaySec:     a.MinDelaySec,
		IssuedAt:        a.IssuedAt.UTC().Format(time.RFC3339Nano),
		KeyID:           a.KeyID,
	}
	encoded, _ := json.Marshal(payload)
	out := make([]byte, 0, len(attestationDomainSeparator)+len(encoded))
	out = append(out, attestationDomainSeparator...)
	out = append(out, encoded...)
	return out
}

// GenerateSigningKey generates a new Ed25519 keypair for MUD session attestation.
// It returns the unpadded base64url-encoded public key (for /.well-known/mudcast.json)
// and the Ed25519 private key.
func GenerateSigningKey() (pubB64URL string, priv ed25519.PrivateKey, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	return base64.RawURLEncoding.EncodeToString(pub), priv, nil
}

// ParseSigningKey decodes a base64url (or standard base64) Ed25519 private key seed (32 bytes)
// or full private key (64 bytes), such as the value of MUDCAST_SIGNING_KEY.
func ParseSigningKey(encoded string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(encoded)
	if s == "" {
		return nil, errors.New("mudcast: empty signing key")
	}
	var raw []byte
	var err error
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	} {
		raw, err = enc.DecodeString(s)
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, errors.New("mudcast: invalid base64 signing key")
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, errors.New("mudcast: invalid ed25519 signing key length")
	}
}

// SignAttestation signs att in place with priv, setting att.Signature to the unpadded
// base64url-encoded Ed25519 signature. If att.IssuedAt is zero, it is set to time.Now().UTC().
func SignAttestation(priv ed25519.PrivateKey, att *SessionAttestation) error {
	if att == nil {
		return errors.New("mudcast: nil session attestation")
	}
	if len(priv) != ed25519.PrivateKeySize {
		return errors.New("mudcast: invalid ed25519 private key size")
	}
	if strings.TrimSpace(att.MUD) == "" {
		return errors.New("mudcast: missing attestation mud")
	}
	if strings.TrimSpace(att.KeyID) == "" {
		return errors.New("mudcast: missing attestation key id")
	}
	if att.MinDelaySec < 0 {
		return errors.New("mudcast: negative attestation min_delay_sec")
	}
	if att.IssuedAt.IsZero() {
		att.IssuedAt = time.Now().UTC()
	}

	sig := ed25519.Sign(priv, att.CanonicalBytes())
	att.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return nil
}
