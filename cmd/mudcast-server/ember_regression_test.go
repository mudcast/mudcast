package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Ember additions to Kimi's Go/shell secret parity matrix (F-3): the two
// repeat periods and three placeholder substrings the original matrix did
// not cover, asserted identically against configureEdge (Docker path)
// and scripts/preflight-env.sh (systemd path), with no value leakage.

func TestEmberSecretMatrixPeriodsAndPlaceholders(t *testing.T) {
	const (
		sess = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
		idn  = "afe51e4c3867d6509a722fde62d251b6a31b4aaa8082cd9bc3d178da97fbda89"
	)
	shellPath := filepath.Join("..", "..", "scripts", "preflight-env.sh")
	if _, err := os.Stat(shellPath); err != nil {
		t.Skipf("preflight script not found: %v", err)
	}
	cases := []struct {
		name           string
		session, ident string
		wantOK         bool
	}{
		{"period-3 session", strings.Repeat("abc", 12), idn, false},
		{"period-6 session", strings.Repeat("abc123", 6), idn, false},
		{"period-3 identity", sess, strings.Repeat("xyz", 12), false},
		{"period-6 identity", sess, strings.Repeat("xyz789", 6), false},
		{"replace placeholder session", "replace-with-random-" + sess, idn, false},
		{"letmein placeholder session", "letmein-" + sess, idn, false},
		{"example placeholder identity", sess, "example-" + idn, false},
		{"placeholder placeholder identity", sess, "placeholder-" + idn, false},
		{"both strong independent", sess, idn, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.session) < 32 || (tc.ident != "" && len(tc.ident) < 32) {
				t.Fatalf("test case secret too short: session %d identity %d bytes", len(tc.session), len(tc.ident))
			}
			t.Setenv("MUDCAST_SESSION_SECRET", tc.session)
			t.Setenv("MUDCAST_IDENTITY_SECRET", tc.ident)
			_, goErr := configureEdge(true, "127.0.0.1", "https://cast.example", true, false, 30)
			goOK := goErr == nil
			if goOK != tc.wantOK {
				t.Fatalf("configureEdge ok=%v (err=%v), want %v", goOK, goErr, tc.wantOK)
			}
			cmd := exec.Command("sh", shellPath)
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				"MUDCAST_SESSION_SECRET=" + tc.session,
				"MUDCAST_IDENTITY_SECRET=" + tc.ident,
				"MUDCAST_GITHUB_CLIENT_ID=synthetic-id",
				"MUDCAST_GITHUB_CLIENT_SECRET=synthetic-secret",
			}
			out, shErr := cmd.CombinedOutput()
			if (shErr == nil) != goOK {
				t.Fatalf("shell/Go parity mismatch: shell err=%v out=%s goOK=%v", shErr, strings.TrimSpace(string(out)), goOK)
			}
			if strings.Contains(string(out)+errString(goErr), tc.session) ||
				(tc.ident != "" && strings.Contains(string(out)+errString(goErr), tc.ident)) {
				t.Fatal("secret value leaked in preflight/binary output")
			}
		})
	}
}
