package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// blocks.json carries a format version, and a release with blocks but without
// retention refused any version but 1 (TestBlockStorePersistence's "version" case, and
// the same check in this release for 3). This release writes 2, so such a binary
// stops at start on a file it would misread — enforcing expired or lifted
// records, treating time-limited blocks as permanent and dropping the history
// on its next write — instead of doing so silently. The previous binary that is
// actually in production has no block code at all and refuses nothing (it starts
// on version 2 (and 3) without a word; NOTES/HANDOFF-LOCAL.md §30–§32), so the gate for a
// rollback is not this refusal but deploy/rollback/rollback_launch.py, which
// starts an older binary only after rollback_guard.py apply ran to completion,
// with -read-only in effect and only for a rehearsed binary. The guard writes a
// version 1 file holding only what such a release serves honestly.
func TestBlockStoreWritesVersion2AndReadsVersion1(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	path := filepath.Join(t.TempDir(), "blocks.json")

	// A file as the previous release wrote it: version 1, permanent blocks only.
	legacy := `{"version":1,"blocks":[{"kind":"stream","target":"legacy-1","reason":"r","by":"zach","at":"` + t0.Add(-time.Hour).Format(time.RFC3339) + `"}]}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenBlockStore(path)
	if err != nil {
		t.Fatalf("a version 1 file must load: %v", err)
	}
	s.setNow(clk.Now)
	if _, ok := s.blockedStream("legacy-1"); !ok {
		t.Fatal("legacy block not in force")
	}
	versionOf := func() int {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var head struct {
			Version int `json:"version"`
		}
		if err := json.Unmarshal(raw, &head); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return head.Version
	}
	if v := versionOf(); v != legacyBlockStoreVersion {
		t.Fatalf("untouched file version = %d, want %d (nothing rewritten it)", v, legacyBlockStoreVersion)
	}

	// The next write stores this release's format.
	if _, err := s.AddFor(BlockBroadcaster, "mallory", "spam", "zach", clk.Now(), 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if v := versionOf(); v != blockStoreVersion {
		t.Fatalf("written file version = %d, want %d", v, blockStoreVersion)
	}
	if blockStoreVersion != 2 || legacyBlockStoreVersion != 1 {
		t.Fatalf("format versions: writes %d, reads %d; the rollback gate and the docs say 2 and 1", blockStoreVersion, legacyBlockStoreVersion)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"expires_at"`) {
		t.Fatalf("time-limited block lost its expiry:\n%s", raw)
	}
	// The lift keeps the record and the format.
	if _, err := s.Remove(BlockBroadcaster, "mallory", "grace"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if !strings.Contains(string(raw), `"lifted"`) || !strings.Contains(string(raw), `"lifted_by": "grace"`) {
		t.Fatalf("lifted record not retained:\n%s", raw)
	}
	if v := versionOf(); v != blockStoreVersion {
		t.Fatalf("file after lift version = %d, want %d", v, blockStoreVersion)
	}

	// This release reloads its own file and the previous release's; nothing else.
	if principalBlockStoreVersion != 3 {
		t.Fatalf("principal format version = %d, want 3", principalBlockStoreVersion)
	}
	for name, content := range map[string]string{
		"version 0": `{"version":0,"blocks":[]}`,
		"version 4": `{"version":4,"blocks":[]}`,
		"negative":  `{"version":-1,"blocks":[]}`,
	} {
		bad := filepath.Join(t.TempDir(), "blocks.json")
		if err := os.WriteFile(bad, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenBlockStore(bad); err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Errorf("%s: opened a block store that should fail closed (err=%v)", name, err)
		}
	}
	if _, err := OpenBlockStore(path); err != nil {
		t.Fatalf("this release's own file must reload: %v", err)
	}
}
