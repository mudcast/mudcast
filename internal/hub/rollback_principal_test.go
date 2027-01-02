package hub

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Principal blocks survive the real rollback guard apply/restore cycle with
// this release's real OpenBlockStore reader at both ends, and an unacknowledged
// apply refuses to touch the file.
func TestRollbackGuardPrincipalBlocksEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH")
	}
	if _, err := os.Stat(rollbackGuardScript); err != nil {
		t.Skipf("rollback guard not found: %v", err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "blocks.json")
	s, err := OpenBlockStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := s.Add(BlockBroadcaster, "principal:github:4242", "principal block", "op", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(BlockBroadcaster, "legacyname", "legacy block", "op", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(BlockStream, "perm-stream", "stream block", "op", now); err != nil {
		t.Fatal(err)
	}
	if v := readBlockVersion(t, path); v != principalBlockStoreVersion {
		t.Fatalf("seeded blocks version = %d, want 3", v)
	}
	orig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// Unacknowledged principal blocks in force: apply refuses (exit 3) without writing.
	cmd := exec.Command("python3", "-B", rollbackGuardScript, "apply", "--data-dir", dir, "--yes")
	out, err := cmd.CombinedOutput()
	if err == nil || cmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("unacknowledged apply err=%v out=%s, want exit 3", err, out)
	}
	afterRefusal, _ := os.ReadFile(path)
	if !bytes.Equal(orig, afterRefusal) {
		t.Fatal("refused apply modified blocks.json")
	}

	// Acknowledged apply writes version 1 with only legacy blocks; principal block held in quarantine.
	runRollbackGuard(t, "apply", "--data-dir", dir, "--yes", "--accept-principal-blocks")
	liveStore, err := OpenBlockStore(path)
	if err != nil {
		t.Fatalf("reopen legacy v1 file after apply: %v", err)
	}
	if v := readBlockVersion(t, path); v != legacyBlockStoreVersion {
		t.Fatalf("post-apply blocks version = %d, want 1", v)
	}
	if _, ok := liveStore.blockedPrincipal("github:4242"); ok {
		t.Fatal("principal target leaked into legacy v1 blocks.json")
	}
	if _, ok := liveStore.blockedBroadcaster("legacyname"); !ok {
		t.Fatal("legacy handle block lost during apply")
	}
	if _, ok := liveStore.blockedStream("perm-stream"); !ok {
		t.Fatal("legacy stream block lost during apply")
	}

	// Restore puts the principal block back alongside what is in the live file.
	runRollbackGuard(t, "restore", "--data-dir", dir, "--yes")
	restored, err := OpenBlockStore(path)
	if err != nil {
		t.Fatalf("reopen restored blocks store: %v", err)
	}
	if v := readBlockVersion(t, path); v != principalBlockStoreVersion {
		t.Fatalf("restored blocks version = %d, want 3", v)
	}
	if got := restored.List(); len(got) != 3 {
		t.Fatalf("restored in-force count = %d (%+v), want exactly 3 (no duplicates)", len(got), got)
	}
	if _, ok := restored.blockedPrincipal("github:4242"); !ok {
		t.Fatal("restored principal block not in force")
	}
	// Restored principal block follows principal across handle rename and legacy blocks still match.
	if b, ok := restored.BlockedIdentity("any-stream-id", "github:4242", "brand-new-handle"); !ok || b.Target != "principal:github:4242" {
		t.Fatalf("BlockedIdentity after restore = %+v, %v", b, ok)
	}
	if _, ok := restored.blockedBroadcaster("legacyname"); !ok {
		t.Fatal("legacy handle block not enforced after restore")
	}
}
