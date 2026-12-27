package attest

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// WellKnownSpec is the required spec identifier for /.well-known/mudcast.json.
	WellKnownSpec = "mudcast-wellknown/1"

	// WellKnownPath is the fixed well-known path hosted by participating MUDs.
	WellKnownPath = "/.well-known/mudcast.json"

	// MaxWellKnownBytes is the hard cap (64 KiB) on /.well-known/mudcast.json responses.
	MaxWellKnownBytes = 64 * 1024

	// AlgEd25519 is the supported signing algorithm for MUDcast attestation keys.
	AlgEd25519 = "Ed25519"

	// DefaultMaxSkew is the default allowed clock skew when verifying attestations.
	DefaultMaxSkew = 5 * time.Minute

	// MaxMinDelaySec bounds published delay floors so duration arithmetic cannot overflow.
	MaxMinDelaySec = 24 * 60 * 60

	attestationDomainSeparator = "mudcast-attestation/1\n"
)

var (
	ErrInvalidDomain     = errors.New("attest: invalid domain")
	ErrCrossHostRedirect = errors.New("attest: cross-host redirect forbidden")
	ErrResponseTooLarge  = errors.New("attest: well-known response exceeds 64 KiB limit")
	ErrInvalidSpec       = errors.New("attest: invalid well-known spec")
	ErrUnknownKeyID      = errors.New("attest: unknown signing key id")
	ErrUnsupportedAlg    = errors.New("attest: unsupported signing algorithm")
	ErrInvalidPublicKey  = errors.New("attest: invalid ed25519 public key")
	ErrInvalidSignature  = errors.New("attest: invalid attestation signature")
	ErrAttestationSkew   = errors.New("attest: attestation timestamp outside allowed skew")
	ErrMUDMismatch       = errors.New("attest: attestation mud does not match well-known slug")
)

// ConnectInfo describes how players can connect directly to the MUD.
type ConnectInfo struct {
	TelnetTLS     string `json:"telnet_tls,omitempty"`
	Telnet        string `json:"telnet,omitempty"`
	MudletPackage string `json:"mudlet_package,omitempty"`
}

// PolicyInfo describes server-side streaming policy advertised by the MUD.
type PolicyInfo struct {
	StopStreams        []string `json:"stop_streams,omitempty"`
	MinDelaySec        int      `json:"min_delay_sec,omitempty"`
	AllowClientStreams bool     `json:"allow_client_streams"`
}

// SigningKey is a single public key published in /.well-known/mudcast.json.
type SigningKey struct {
	KeyID string `json:"kid"`
	Alg   string `json:"alg"`
	Pub   string `json:"pub"`
}

// WellKnownDoc models https://<domain>/.well-known/mudcast.json (mudcast-wellknown/1).
type WellKnownDoc struct {
	Spec        string       `json:"spec"`
	Name        string       `json:"name"`
	Slug        string       `json:"slug"`
	PlayURL     string       `json:"play_url,omitempty"`
	LiveURL     string       `json:"live_url,omitempty"`
	Connect     ConnectInfo  `json:"connect,omitempty"`
	Policy      PolicyInfo   `json:"policy,omitempty"`
	SigningKeys []SigningKey `json:"signing_keys,omitempty"`
}

// FindSigningKey resolves a key ID in the document to a validated Ed25519 public key.
func (d *WellKnownDoc) FindSigningKey(kid string) (ed25519.PublicKey, error) {
	if d == nil || kid == "" {
		return nil, ErrUnknownKeyID
	}
	for _, k := range d.SigningKeys {
		if k.KeyID != kid {
			continue
		}
		if k.Alg != AlgEd25519 {
			return nil, fmt.Errorf("%w: %q", ErrUnsupportedAlg, k.Alg)
		}
		raw, err := decodeBase64Flexible(k.Pub)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, ErrInvalidPublicKey
		}
		return ed25519.PublicKey(raw), nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownKeyID, kid)
}

// FetchWellKnown fetches and validates https://<domain>/.well-known/mudcast.json.
// A nil client only connects to public addresses; a non-nil client is an
// explicit caller policy and is used as configured.
func FetchWellKnown(ctx context.Context, client *http.Client, domain string) (*WellKnownDoc, error) {
	host := strings.TrimSpace(domain)
	if host == "" || strings.ContainsAny(host, "/\\?# \t\r\n@") {
		return nil, fmt.Errorf("%w: %q", ErrInvalidDomain, domain)
	}
	u := &url.URL{
		Scheme: "https",
		Host:   host,
		Path:   WellKnownPath,
	}
	return FetchWellKnownURL(ctx, client, u.String())
}

// FetchWellKnownURL fetches and validates a well-known document from an explicit base or full URL.
// It is intended for testing with httptest.Server and custom endpoints.
// If rawURL has an empty or "/" path, WellKnownPath is appended automatically.
func FetchWellKnownURL(ctx context.Context, client *http.Client, rawURL string) (*WellKnownDoc, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, fmt.Errorf("%w: %q", ErrInvalidDomain, rawURL)
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = WellKnownPath
	}

	httpClient := cloneClientNoCrossHostRedirect(client, parsed)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("attest: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("attest: unexpected HTTP status %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, MaxWellKnownBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("attest: read response: %w", err)
	}
	if len(body) > MaxWellKnownBytes {
		return nil, ErrResponseTooLarge
	}

	// Client streams are allowed unless the MUD explicitly disallows them.
	doc := WellKnownDoc{Policy: PolicyInfo{AllowClientStreams: true}}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("attest: decode json: %w", err)
	}
	if doc.Spec != WellKnownSpec {
		return nil, fmt.Errorf("%w: got %q, want %q", ErrInvalidSpec, doc.Spec, WellKnownSpec)
	}
	if doc.Policy.MinDelaySec < 0 {
		return nil, fmt.Errorf("attest: negative min_delay_sec: %d", doc.Policy.MinDelaySec)
	}
	if doc.Policy.MinDelaySec > MaxMinDelaySec {
		return nil, fmt.Errorf("attest: min_delay_sec %d exceeds %d", doc.Policy.MinDelaySec, MaxMinDelaySec)
	}
	for _, link := range []*string{&doc.PlayURL, &doc.LiveURL, &doc.Connect.MudletPackage} {
		if u, err := url.Parse(*link); err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			*link = ""
		}
	}
	return &doc, nil
}

func cloneClientNoCrossHostRedirect(base *http.Client, initial *url.URL) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	} else {
		c.Timeout = 10 * time.Second
		c.Transport = publicTransport
	}
	origCheck := c.CheckRedirect
	initialHost := initial.Hostname()
	initialPort := effectivePort(initial)
	initialScheme := initial.Scheme

	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("attest: stopped after 5 redirects")
		}
		if !strings.EqualFold(req.URL.Hostname(), initialHost) || effectivePort(req.URL) != initialPort {
			return fmt.Errorf("%w: %s -> %s", ErrCrossHostRedirect, initial.Host, req.URL.Host)
		}
		if initialScheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("%w: https downgrade to %s", ErrCrossHostRedirect, req.URL.Scheme)
		}
		if origCheck != nil {
			return origCheck(req, via)
		}
		return nil
	}
	return &c
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

// SessionAttestation is signed by a MUD server to prove a stream belongs to that MUD.
type SessionAttestation struct {
	MUD             string    `json:"mud"`
	Character       string    `json:"character"`
	BroadcasterType string    `json:"broadcaster_type"`
	MinDelaySec     int       `json:"min_delay_sec"`
	IssuedAt        time.Time `json:"issued_at"`
	KeyID           string    `json:"kid"`
}

type canonicalAttestationPayload struct {
	MUD             string `json:"mud"`
	Character       string `json:"character"`
	BroadcasterType string `json:"broadcaster_type"`
	MinDelaySec     int    `json:"min_delay_sec"`
	IssuedAt        string `json:"issued_at"`
	KeyID           string `json:"kid"`
}

// CanonicalBytes returns the deterministic, domain-separated byte sequence signed by Ed25519.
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

// SignAttestation signs a SessionAttestation with an Ed25519 private key and returns base64url (unpadded).
func SignAttestation(priv ed25519.PrivateKey, att SessionAttestation) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("attest: invalid ed25519 private key size")
	}
	if att.MUD == "" {
		return "", errors.New("attest: missing mud")
	}
	if att.KeyID == "" {
		return "", errors.New("attest: missing key id")
	}
	if att.IssuedAt.IsZero() {
		return "", errors.New("attest: missing issued_at")
	}
	sig := ed25519.Sign(priv, att.CanonicalBytes())
	return base64.RawURLEncoding.EncodeToString(sig), nil
}

// VerifyAttestation verifies a SessionAttestation and base64/base64url signature against a WellKnownDoc.
func VerifyAttestation(doc *WellKnownDoc, att SessionAttestation, sigBase64 string, now time.Time, maxSkew time.Duration) error {
	if doc == nil {
		return errors.New("attest: nil well-known document")
	}
	if doc.Spec != WellKnownSpec {
		return fmt.Errorf("%w: got %q, want %q", ErrInvalidSpec, doc.Spec, WellKnownSpec)
	}
	if att.MUD == "" {
		return errors.New("attest: missing mud")
	}
	if doc.Slug != "" && att.MUD != doc.Slug {
		return fmt.Errorf("%w: got %q, want %q", ErrMUDMismatch, att.MUD, doc.Slug)
	}
	if att.IssuedAt.IsZero() {
		return ErrAttestationSkew
	}
	if now.IsZero() {
		now = time.Now()
	}
	if maxSkew <= 0 {
		maxSkew = DefaultMaxSkew
	}

	delta := now.Sub(att.IssuedAt)
	if delta > maxSkew || delta < -maxSkew {
		return fmt.Errorf("%w: delta=%s max=%s", ErrAttestationSkew, delta, maxSkew)
	}

	pub, err := doc.FindSigningKey(att.KeyID)
	if err != nil {
		return err
	}

	sig, err := decodeBase64Flexible(sigBase64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrInvalidSignature
	}

	if !ed25519.Verify(pub, att.CanonicalBytes(), sig) {
		return ErrInvalidSignature
	}
	return nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty base64")
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.StdEncoding.DecodeString(s)
}
