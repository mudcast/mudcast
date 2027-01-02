package auth

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

func TestCanonicalBase64URLTokenAcceptance(t *testing.T) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	m, err := NewManager(Config{
		SessionSecret: testSecret(),
		Providers: map[string]ProviderConfig{
			ProviderGitHub: {
				ClientID:     "id",
				ClientSecret: "sec",
				RedirectURL:  "https://cast.example/cb",
				AuthURL:      "https://github.com/login/oauth/authorize",
				TokenURL:     "https://github.com/login/oauth/access_token",
				UserInfoURL:  "https://api.github.com/user",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	sessionCookie, err := m.IssueSessionCookie(UserIdentity{Provider: ProviderGitHub, Subject: "42", Handle: "caster"}, true)
	if err != nil {
		t.Fatal(err)
	}
	_, stateCookie, err := m.StartLoginWithReturnTo(ProviderGitHub, true, "/pair")
	if err != nil {
		t.Fatal(err)
	}
	stateValue := mustStateOfCookie(t, m, stateCookie.Value)

	assertSessionAccepted := func(tok string, want bool) {
		t.Helper()
		r := withCookie(tok)
		if _, ok := m.VerifySession(r); ok != want {
			t.Fatalf("VerifySession(%q) ok = %v, want %v", tok, ok, want)
		}
	}
	assertStateAccepted := func(tok string, want bool) {
		t.Helper()
		c := &http.Cookie{Name: stateCookie.Name, Value: tok}
		if _, ok := m.MatchStateCookie(ProviderGitHub, stateValue, c); ok != want {
			t.Fatalf("MatchStateCookie(%q) ok = %v, want %v", tok, ok, want)
		}
	}

	for _, tc := range []struct {
		name  string
		token string
		check func(string, bool)
	}{
		{"session", sessionCookie.Value, assertSessionAccepted},
		{"state", stateCookie.Value, assertStateAccepted},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			tc.check(tc.token, true)

			dot := strings.LastIndexByte(tc.token, '.')
			sigPart := tc.token[dot+1:]
			// A 32-byte HMAC encodes to 43 unpadded base64url characters; the final
			// character carries 4 significant bits and 2 trailing zero bits. All 4
			// characters sharing those top 4 bits decode to the same MAC, so only
			// the canonical spelling may verify.
			decoded, err := base64.RawURLEncoding.Strict().DecodeString(sigPart)
			if err != nil || len(decoded) != 32 {
				t.Fatalf("signature is not canonical 32-byte raw base64url: %v", err)
			}
			lastIdx := strings.IndexByte(alphabet, sigPart[len(sigPart)-1])
			prefix := tc.token[:dot+1] + sigPart[:len(sigPart)-1]
			for k := 0; k < 4; k++ {
				lastChar := string(alphabet[(lastIdx&0x3C)|k])
				nonStrict, err := base64.RawURLEncoding.DecodeString(sigPart[:len(sigPart)-1] + lastChar)
				if err != nil || string(nonStrict) != string(decoded) {
					t.Fatalf("test setup: variant %d did not decode to same MAC", k)
				}
				tc.check(prefix+lastChar, k == lastIdx&3)
			}

			// Padded or otherwise non-canonical signature/payload spellings fail.
			tc.check(tc.token+"=", false)
			tc.check(tc.token[:dot]+"=."+sigPart, false)
			badFirst := byte('A')
			if tc.token[0] == 'A' {
				badFirst = 'B'
			}
			tc.check(string(badFirst)+tc.token[1:], false) // corrupted payload/MAC still rejected
		})
	}
}
