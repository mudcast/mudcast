package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const maxAvatarURLBytes = 2048

// sanitizeAvatarURL returns raw only if it is a bounded, absolute https URL
// without embedded credentials. Anything else yields "" (no avatar).
func sanitizeAvatarURL(raw string) string {
	if len(raw) > maxAvatarURLBytes {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	// Re-serialize so unsafe characters are escaped, then re-check the length.
	if s := u.String(); len(s) <= maxAvatarURLBytes {
		return s
	}
	return ""
}

// isPathToken reports whether s is safe to interpolate as one URL path segment.
func isPathToken(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) < 0
}

// revocationKey identifies a session by its signed payload only. The signature
// text is excluded because base64 allows more than one spelling of the same MAC.
// The caller must have verified the token.
func revocationKey(token string) string {
	sum := sha256.Sum256([]byte(token[:strings.LastIndexByte(token, '.')]))
	return hex.EncodeToString(sum[:])
}

// RevokeSession invalidates every validly signed, unexpired session cookie on r
// so that copies of it stop working. It does not check the request origin: call
// it only for a logout that has already passed that check.
//
// With Config.RevocationFile set, the revocation survives restarts. On a write
// error the session is still rejected by this process, and the call may be
// retried. The file must not be shared between processes.
func (m *Manager) RevokeSession(r *http.Request) error {
	now := m.now().Unix()
	m.mu.Lock()
	defer m.mu.Unlock()

	found := false
	for _, c := range r.CookiesNamed(SessionCookieName) {
		var p sessionPayload
		if m.verifyJSON(c.Value, &p) != nil || now >= p.Exp {
			continue
		}
		m.revoked[revocationKey(c.Value)] = p.Exp
		found = true
	}
	if !found {
		return nil
	}
	for key, exp := range m.revoked {
		if now >= exp {
			delete(m.revoked, key)
		}
	}
	return m.saveRevocations()
}

func (m *Manager) isRevoked(token string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.revoked[revocationKey(token)]
	return ok
}

func (m *Manager) loadRevocations() error {
	if m.revocationFile == "" {
		return nil
	}
	raw, err := os.ReadFile(m.revocationFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &m.revoked)
	}
	if err != nil {
		// Fail closed: starting empty would revive logged-out sessions.
		return fmt.Errorf("auth: load revocation file: %w", err)
	}
	if m.revoked == nil {
		m.revoked = map[string]int64{}
	}
	return nil
}

// saveRevocations atomically replaces the revocation file. m.mu must be held.
func (m *Manager) saveRevocations() error {
	if m.revocationFile == "" {
		return nil
	}
	raw, err := json.Marshal(m.revoked)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(m.revocationFile), ".revoked-*") // mode 0600
	if err != nil {
		return fmt.Errorf("auth: save revocations: %w", err)
	}
	defer os.Remove(f.Name()) // no-op after a successful rename
	_, err = f.Write(raw)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), m.revocationFile)
	}
	if err != nil {
		return fmt.Errorf("auth: save revocations: %w", err)
	}
	return nil
}
