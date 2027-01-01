package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The shared clip page must hand the saved theme to the player, which otherwise
// resolves its own from the OS preference.
func TestClipPagePlayerUsesSavedTheme(t *testing.T) {
	dir := t.TempDir()
	mcast := `{"mcast":"0.2","title":"Synthetic clip","mud_name":"Synth MUD"}` + "\n" +
		`{"dt_ms":0,"seq":1,"code":"o","data":"A hall.\n"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "synthclip.mcast"), []byte(mcast), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &Hub{clipsDir: dir}
	req := httptest.NewRequest(http.MethodGet, "/clip/synthclip", nil)
	req.SetPathValue("id", "synthclip")
	rec := httptest.NewRecorder()
	h.handleClipPage(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	page := rec.Body.String()
	apply := strings.Index(page, "player.theme = document.documentElement.dataset.theme")
	load := strings.Index(page, "player.loadReplay(")
	if apply < 0 || load < 0 || apply > load {
		t.Fatalf("saved theme must reach the player before the clip loads (apply=%d, load=%d)", apply, load)
	}
}
