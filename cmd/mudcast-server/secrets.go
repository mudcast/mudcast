package main

import (
	"fmt"
	"strings"
)

// placeholderSubstrings are lower-cased markers of documentation/example
// values that must never stand in for a random HMAC key. Hex secrets never
// contain these strings.
var placeholderSubstrings = []string{
	"replace",
	"example",
	"changeme",
	"password",
	"placeholder",
	"letmein",
}

// validateProductionSecret checks the structural floor shared by systemd
// preflight and the binary itself (so Docker gets the same rules): at least
// 32 bytes, not the example value, not a placeholder phrase, and not a short
// repeated pattern (single character or period 2/3/4/6/8). Structural checks
// reduce accidents; they cannot prove random entropy — generation with
// `openssl rand -hex 32` and 0600 root-owned storage remain operator duties.
// Every returned error names MUDCAST_SESSION_SECRET and never the value.
func validateProductionSecret(secret string) error {
	return validateSecretStrength(secret, "MUDCAST_SESSION_SECRET")
}

func validateSecretStrength(secret, envName string) error {
	if len(secret) < 32 {
		return fmt.Errorf("%s must be at least 32 bytes; generate one with: openssl rand -hex 32", envName)
	}
	if secret == exampleSecret {
		return fmt.Errorf("replace the example %s with a random value", envName)
	}
	lower := strings.ToLower(secret)
	for _, bad := range placeholderSubstrings {
		if strings.Contains(lower, bad) {
			return fmt.Errorf("%s looks like a placeholder; set a random value", envName)
		}
	}
	if isRepeatedPattern(secret) {
		return fmt.Errorf("%s has a repeated pattern and is not random", envName)
	}
	return nil
}

func isRepeatedPattern(s string) bool {
	for _, p := range []int{1, 2, 3, 4, 6, 8} {
		if len(s)%p != 0 {
			continue
		}
		prefix := s[:p]
		repeated := true
		for i := p; i < len(s); i += p {
			if s[i:i+p] != prefix {
				repeated = false
				break
			}
		}
		if repeated {
			return true
		}
	}
	return false
}

func validateIdentitySecret(identity, session string) error {
	if err := validateSecretStrength(identity, "MUDCAST_IDENTITY_SECRET"); err != nil {
		return err
	}
	if identity == session {
		return fmt.Errorf("MUDCAST_IDENTITY_SECRET must differ from MUDCAST_SESSION_SECRET")
	}
	return nil
}
