package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

type wellKnownSigningKey struct {
	KeyID string `json:"kid"`
	Alg   string `json:"alg"`
	Pub   string `json:"pub"`
}

type wellKnownSigningKeysSnippet struct {
	SigningKeys []wellKnownSigningKey `json:"signing_keys"`
}

func runKeygen(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(stderr)

	defaultKID := fmt.Sprintf("mudcast-%s", time.Now().UTC().Format("2006-01"))
	var kid string
	fs.StringVar(&kid, "kid", defaultKID, "key ID to embed in the /.well-known/mudcast.json snippet")

	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: mudcast keygen [--kid <id>]\n\nGenerate an Ed25519 signing keypair for /.well-known/mudcast.json attestation.\n\nFlags:\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "mudcast keygen: unexpected positional arguments")
		fs.Usage()
		return 2
	}

	kid = strings.TrimSpace(kid)
	if kid == "" {
		_, _ = fmt.Fprintln(stderr, "mudcast keygen: --kid must not be empty")
		return 2
	}

	pubB64, priv, err := mudcast.GenerateSigningKey()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mudcast keygen: %v\n", err)
		return 1
	}

	snippet := wellKnownSigningKeysSnippet{
		SigningKeys: []wellKnownSigningKey{
			{
				KeyID: kid,
				Alg:   "Ed25519",
				Pub:   pubB64,
			},
		},
	}
	encoded, err := json.MarshalIndent(snippet, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mudcast keygen: marshal json: %v\n", err)
		return 1
	}

	_, _ = fmt.Fprintf(stdout, "%s\n", encoded)

	seedB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())
	_, _ = fmt.Fprintf(stderr, "MUDCAST_SIGNING_KEY=%s\n", seedB64)
	_, _ = fmt.Fprintln(stderr, "# Keep MUDCAST_SIGNING_KEY secret! Store it in your MUD server's environment or secrets manager and never commit it to git.")
	return 0
}
