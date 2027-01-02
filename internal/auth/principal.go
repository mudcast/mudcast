package auth

import (
	"errors"
	"strings"
)

// MaxPrincipalSubjectLen bounds the provider subject portion of a canonical
// principal. Real subjects (Google sub, Discord snowflake, GitHub numeric id)
// are short numeric strings; the bound keeps block targets and in-memory keys
// small.
const MaxPrincipalSubjectLen = 128

var ErrInvalidPrincipal = errors.New("auth: invalid principal")

// CanonicalPrincipal returns the stable account identifier "provider:subject"
// for security decisions (blocks, token quotas, grant ownership). It is derived
// only from a verified session's provider and immutable provider subject, never
// from a mutable display handle, and is independent of session key rotation.
func CanonicalPrincipal(provider, subject string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch p {
	case ProviderGoogle, ProviderDiscord, ProviderGitHub:
	default:
		return "", ErrInvalidPrincipal
	}
	if !validPrincipalSubject(subject) {
		return "", ErrInvalidPrincipal
	}
	return p + ":" + subject, nil
}

// ParsePrincipal parses a canonical "provider:subject" string. Non-canonical
// spellings (uppercase provider, extra colons, whitespace, overlong subjects)
// are refused rather than normalised into a different account key.
func ParsePrincipal(principal string) (provider, subject string, err error) {
	p, s, ok := strings.Cut(principal, ":")
	if !ok {
		return "", "", ErrInvalidPrincipal
	}
	canon, err := CanonicalPrincipal(p, s)
	if err != nil || canon != principal {
		return "", "", ErrInvalidPrincipal
	}
	return p, s, nil
}

func validPrincipalSubject(s string) bool {
	if s == "" || len(s) > MaxPrincipalSubjectLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		// Printable ASCII without space or ':' keeps the pair unambiguous
		// and safe inside a block target and URL path segment.
		if b < 0x21 || b > 0x7e || b == ':' {
			return false
		}
	}
	return true
}

// Principal returns the canonical principal for a verified identity.
func (u UserIdentity) Principal() (string, error) {
	return CanonicalPrincipal(u.Provider, u.Subject)
}
