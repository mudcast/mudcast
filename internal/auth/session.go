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
	if err != nil {
		return fmt.Errorf("auth: load revocation file: %w", err)
	}
	var decoded map[string]int64
	if err := json.Unmarshal(raw, &decoded); err != nil {
		// Fail closed: starting empty would revive logged-out sessions.
		return fmt.Errorf("auth: load revocation file: %w", err)
	}
	if decoded == nil {
		// JSON literal "null" is valid syntax but carries no revocation map;
		// refuse rather than starting with zero revocations.
		return errors.New("auth: load revocation file: expected a JSON object, got null")
	}
	now := m.now().Unix()
	for k, exp := range decoded {
		if now < exp {
			m.revoked[k] = exp
		}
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
	// Sync the parent directory so the rename itself survives power loss.
	d, err := os.Open(filepath.Dir(m.revocationFile))
	if err != nil {
		return fmt.Errorf("auth: sync revocation dir: %w", err)
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if err := errors.Join(syncErr, closeErr); err != nil {
		return fmt.Errorf("auth: sync revocation dir: %w", err)
	}
	return nil
}
