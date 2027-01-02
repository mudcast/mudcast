package hub

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
)

// B4 acceptance at the HTTP surface: GET /v1/muds serves listed records in
// name order (player counts never rank), no query filter surfaces a pending
// or hidden listing, and an empty directory is [] rather than null.
func TestDirectoryAPIOrderAndFiltersB4(t *testing.T) {
	store, err := directory.OpenFileStore(filepath.Join(t.TempDir(), "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	seed := func(slug, name string, players int) {
		t.Helper()
		rec := directory.MUDRecord{
			Slug: slug, Domain: slug + ".example", Name: name,
			Verified: true, SupportsMUDcast: true, PlayersOnline: players,
			UpdatedAt: now, PolicyCheckedAt: now,
		}
		if err := store.UpsertMUD(rec); err != nil {
			t.Fatal(err)
		}
	}
	seed("zulu", "Zulu", 9999)
	seed("alpha", "Alpha", 0)
	seed("pending", "Pending Game", 100000)
	seed("hidden", "Hidden Game", 100000)
	listMUD(t, store, "zulu", "alpha", "hidden")
	if _, err := store.ReviewMUD("hidden", directory.StatusHidden, "tester", now); err != nil {
		t.Fatal(err)
	}

	h := New(Config{Directory: store})
	get := func(target string) []directory.MUDRecord {
		t.Helper()
		w := serveAdmission(h, http.MethodGet, target, "", "192.0.2.9:1")
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", target, w.Code, w.Body)
		}
		var list []directory.MUDRecord
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatalf("decode %s: %v %s", target, err, w.Body)
		}
		return list
	}

	// Name order: a 9999-player Zulu never outranks Alpha, and the
	// 100000-player pending/hidden records are absent entirely.
	all := get("/v1/muds")
	wantSlugs := []string{"alpha", "zulu"}
	if len(all) != len(wantSlugs) {
		t.Fatalf("GET /v1/muds: %+v", all)
	}
	for i, slug := range wantSlugs {
		if all[i].Slug != slug || all[i].Status != directory.StatusListed {
			t.Fatalf("GET /v1/muds[%d] = %+v, want listed %q", i, all[i], slug)
		}
	}

	// Filters cannot smuggle an unlisted record in.
	for _, target := range []string{
		"/v1/muds?verified=true&supports_mudcast=true",
		"/v1/muds?q=pending",
		"/v1/muds?q=hidden",
		"/v1/muds?verified=true&q=Pending+Game",
	} {
		for _, rec := range get(target) {
			if rec.Status != directory.StatusListed {
				t.Fatalf("GET %s surfaced unlisted %q (%s)", target, rec.Slug, rec.Status)
			}
		}
	}
	if got := get("/v1/muds?q=pending"); len(got) != 0 {
		t.Fatalf("query for the pending game returned %+v", got)
	}

	// Empty stays an empty array, with filters too.
	empty := New(Config{Directory: func() directory.Store {
		s, err := directory.OpenFileStore(filepath.Join(t.TempDir(), "empty.json"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}()})
	w := serveAdmission(empty, http.MethodGet, "/v1/muds?verified=true&q=nothing", "", "192.0.2.9:1")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty directory: %d %q, want 200 []", w.Code, w.Body.String())
	}
}
