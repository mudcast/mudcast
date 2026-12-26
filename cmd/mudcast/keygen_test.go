package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestKeygenSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"keygen", "--kid", "dp-2026-01"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}

	var snippet wellKnownSigningKeysSnippet
	if err := json.Unmarshal(stdout.Bytes(), &snippet); err != nil {
		t.Fatalf("unmarshal stdout json: %v\nstdout:\n%s", err, stdout.String())
	}
	if len(snippet.SigningKeys) != 1 {
		t.Fatalf("expected 1 signing key, got %d", len(snippet.SigningKeys))
	}
	sk := snippet.SigningKeys[0]
	if sk.KeyID != "dp-2026-01" {
		t.Fatalf("expected kid dp-2026-01, got %q", sk.KeyID)
	}
	if sk.Alg != "Ed25519" {
		t.Fatalf("expected alg Ed25519, got %q", sk.Alg)
	}

	// Extract MUDCAST_SIGNING_KEY from stderr and verify it derives the exact public key from stdout.
	var seedB64 string
	for _, line := range strings.Split(stderr.String(), "\n") {
		if strings.HasPrefix(line, "MUDCAST_SIGNING_KEY=") {
			seedB64 = strings.TrimPrefix(line, "MUDCAST_SIGNING_KEY=")
			break
		}
	}
	if seedB64 == "" {
		t.Fatalf("expected MUDCAST_SIGNING_KEY= in stderr, got:\n%s", stderr.String())
	}
	if !strings.Contains(strings.ToLower(stderr.String()), "secret") {
		t.Fatalf("expected secret reminder in stderr, got:\n%s", stderr.String())
	}

	priv, err := mudcast.ParseSigningKey(seedB64)
	if err != nil {
		t.Fatalf("ParseSigningKey: %v", err)
	}
	derivedPubB64 := base64.RawURLEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	if derivedPubB64 != sk.Pub {
		t.Fatalf("public key mismatch: stdout=%q derived=%q", sk.Pub, derivedPubB64)
	}
}
