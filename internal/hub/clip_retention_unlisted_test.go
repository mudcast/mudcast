package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Unlisted clips obey retention, TTL and the storage budgets. An unlisted clip
// takes the same bytes under clips/ as a public one, so the sweep must see it
// — which it did not while it iterated the public list (an unlisted clip was
// refused by TTL on read, yet stayed on disk forever and never counted). What
// must not change is the visibility rule: the sweep, its log lines and the
// budgets' outcomes may never put an unlisted clip on a public surface or name
// one in the journal. Synthetic streams only; the clock is the hub's fake.

// setupVisibilityClipHub is setupClipTestHub for any number of streams, each
// with the visibility an approved pairing binds to its grant (public or
// unlisted), all published and past the delay, ready to save clips from.
func setupVisibilityClipHub(t *testing.T, streams map[string]string, frames []mudcast.Frame) (*Hub, *httptest.Server, *fakeClock, string) {
	t.Helper()
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	tmp := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(tmp, "directory.json"))
	if err != nil {
		t.Fatalf("OpenFileStore: %v", err)
	}
	clipsDir := filepath.Join(tmp, "clips")
	h := New(Config{Directory: store, ClipsDir: clipsDir, Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)

	for streamID, visibility := range streams {
		meta := testMeta(streamID, 30, true)
		meta.Title = "Clip retention test"
		if _, err := h.registerProducer(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: meta},
			true, false, 0, visibility, nil); err != nil {
			t.Fatalf("registerProducer(%s): %v", streamID, err)
		}
		s := h.streams[streamID]
		if s == nil || s.visibility != visibility {
			t.Fatalf("stream %s is missing or bound to the wrong visibility, want %s", streamID, visibility)
		}
		for _, f := range frames {
			if _, _, err := h.IngestFrame(streamID, meta.SessionID, f); err != nil {
				t.Fatalf("IngestFrame %s seq=%d: %v", streamID, f.Seq, err)
			}
		}
	}
	clk.Advance(31 * time.Second)
	h.Flush(clk.Now())
	return h, srv, clk, clipsDir
}

// saveClipWithTitle saves a clip through the public route with a title, so a
// test can check the title never reaches the journal either.
func saveClipWithTitle(t *testing.T, srv *httptest.Server, streamID, title string) (string, directory.ClipRecord) {
	t.Helper()
	resp, err := srv.Client().Post(srv.URL+"/v1/streams/"+streamID+"/clips", "application/json",
		strings.NewReader(`{"title":`+strconv.Quote(title)+`}`))
	if err != nil {
		t.Fatalf("POST create clip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create clip on %s: %d", streamID, resp.StatusCode)
	}
	var created struct {
		ClipID string               `json:"clip_id"`
		Record directory.ClipRecord `json:"record"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil || created.ClipID == "" {
		t.Fatalf("create clip body: %v", err)
	}
	return created.ClipID, created.Record
}

func clipOnDisk(clipsDir, id string) bool {
	_, err := os.Stat(filepath.Join(clipsDir, id+".mcast"))
	return err == nil
}

func listedClipIDs(t *testing.T, srv *httptest.Server) []string {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + "/v1/clips")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list []directory.ClipRecord
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("/v1/clips: %v", err)
	}
	out := make([]string, 0, len(list))
	for _, rec := range list {
		out = append(out, rec.ClipID)
	}
	return out
}

func statusOf(t *testing.T, srv *httptest.Server, path string) int {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func allClipIDs(t *testing.T, h *Hub) []string {
	t.Helper()
	all, err := h.directory.ListAllClips()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(all))
	for _, rec := range all {
		out = append(out, rec.ClipID)
	}
	return out
}

// An unlisted clip past its TTL is deleted from disk by the sweep like any
// other: record, media and PNG cache. Before this, it was refused on read but
// kept forever, counted by nothing.
func TestUnlistedClipIsSweptAtTheTTL(t *testing.T) {
	t.Setenv("MUDCAST_CLIP_TTL_HOURS", "1")
	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "a quiet line\n")}
	h, srv, clk, clipsDir := setupVisibilityClipHub(t,
		map[string]string{"quiet-stream": mudcast.VisibilityUnlisted, "loud-stream": mudcast.VisibilityPublic}, frames)

	quietID, quiet := saveClipWithTitle(t, srv, "quiet-stream", "Quiet practice clip")
	loudID, loud := saveClipWithTitle(t, srv, "loud-stream", "Loud practice clip")
	if !quiet.Unlisted || loud.Unlisted {
		t.Fatalf("visibility: quiet=%v loud=%v", quiet.Unlisted, loud.Unlisted)
	}
	if got := listedClipIDs(t, srv); len(got) != 1 || got[0] != loudID {
		t.Fatalf("public list = %v, want only %s", got, loudID)
	}
	// The unlisted clip gets a PNG cache too (a viewer opened its link).
	if statusOf(t, srv, "/v1/clips/"+quietID+"/card.png") != http.StatusOK {
		t.Fatal("unlisted card.png before TTL")
	}

	clk.Advance(2 * time.Hour)
	// Reads refuse both at the clock, before any sweep (unchanged behaviour).
	for _, path := range []string{"/clip/" + quietID, "/v1/clips/" + quietID + ".mcast", "/v1/clips/" + quietID + "/card.png",
		"/clip/" + loudID, "/v1/clips/" + loudID + ".mcast"} {
		if got := statusOf(t, srv, path); got != http.StatusNotFound {
			t.Errorf("past the TTL, before the sweep: GET %s = %d, want 404", path, got)
		}
	}
	if !clipOnDisk(clipsDir, quietID) || !clipOnDisk(clipsDir, loudID) {
		t.Fatal("precondition: both clips still on disk before the sweep")
	}

	logs := captureLogs(t)
	h.SweepClips()

	for _, id := range []string{quietID, loudID} {
		if clipOnDisk(clipsDir, id) {
			t.Errorf("clip %s still on disk after the sweep", id)
		}
		if _, err := os.Stat(h.clipPNGCachePath(id)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("clip %s PNG cache survived the sweep: %v", id, err)
		}
		if _, found, err := h.directory.GetClip(id); err != nil || found {
			t.Errorf("clip %s record survived the sweep: found=%v err=%v", id, found, err)
		}
	}
	if got := allClipIDs(t, h); len(got) != 0 {
		t.Errorf("inventory after the sweep = %v, want empty", got)
	}
	if got := logs.String(); !strings.Contains(got, "retention evicted 2 clip(s): 2 expired, 0 over the count or byte budget") {
		t.Errorf("sweep log lacks the eviction count:\n%s", got)
	}
	if got := logs.String(); strings.Contains(got, quietID) || strings.Contains(got, "Quiet practice clip") {
		t.Errorf("sweep log names the unlisted clip:\n%s", got)
	}
	// Reopened from disk: nothing left, unlisted or public.
	reopened, err := directory.OpenFileStore(filepath.Join(filepath.Dir(clipsDir), "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if all, _ := reopened.ListAllClips(); len(all) != 0 {
		t.Errorf("reopened inventory = %+v", all)
	}
}

// Unlisted clips count toward the count budget: with room for two, the oldest
// clip goes whether it is public or unlisted, and the newest two stay,
// whatever the public list shows.
func TestUnlistedClipsCountTowardTheCountBudget(t *testing.T) {
	t.Setenv("MUDCAST_CLIP_MAX_COUNT", "2")
	t.Setenv("MUDCAST_CLIP_TTL_HOURS", "0")
	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "a line\n")}
	h, srv, clk, clipsDir := setupVisibilityClipHub(t,
		map[string]string{"quiet-stream": mudcast.VisibilityUnlisted, "loud-stream": mudcast.VisibilityPublic}, frames)

	pub1, _ := saveClipWithTitle(t, srv, "loud-stream", "first")
	clk.Advance(time.Second)
	quiet1, _ := saveClipWithTitle(t, srv, "quiet-stream", "second")
	clk.Advance(time.Second)
	pub2, _ := saveClipWithTitle(t, srv, "loud-stream", "third")

	// newest-first: pub2, quiet1, pub1 — the oldest goes, and the unlisted one counts.
	if got := allClipIDs(t, h); strings.Join(got, ",") != pub2+","+quiet1 {
		t.Fatalf("inventory = %v, want [%s %s]: unlisted clips must count against the budget", got, pub2, quiet1)
	}
	if clipOnDisk(clipsDir, pub1) {
		t.Errorf("the oldest clip %s survived a budget of two", pub1)
	}

	clk.Advance(time.Second)
	quiet2, _ := saveClipWithTitle(t, srv, "quiet-stream", "fourth")
	// newest-first: quiet2, pub2, quiet1 — now the oldest is the unlisted one, and it goes too.
	if got := allClipIDs(t, h); strings.Join(got, ",") != quiet2+","+pub2 {
		t.Fatalf("inventory = %v, want [%s %s]: the oldest clip goes, unlisted or not", got, quiet2, pub2)
	}
	for _, gone := range []string{pub1, quiet1} {
		if clipOnDisk(clipsDir, gone) {
			t.Errorf("evicted clip %s still on disk", gone)
		}
		if _, found, _ := h.directory.GetClip(gone); found {
			t.Errorf("evicted clip %s still has a record", gone)
		}
	}
	// Visibility held throughout: the list shows public clips only, the unlisted one is by link only.
	if got := listedClipIDs(t, srv); strings.Join(got, ",") != pub2 {
		t.Errorf("public list = %v, want [%s]", got, pub2)
	}
	if got := statusOf(t, srv, "/clip/"+quiet2); got != http.StatusOK {
		t.Errorf("unlisted clip by link = %d", got)
	}
	if got := statusOf(t, srv, "/clip/"+quiet1); got != http.StatusNotFound {
		t.Errorf("evicted unlisted clip by link = %d, want 404", got)
	}
}

// Unlisted clips count toward the byte budget: once two clips exceed it, the
// oldest — here the unlisted one — is evicted to fit.
func TestUnlistedClipsCountTowardTheByteBudget(t *testing.T) {
	t.Setenv("MUDCAST_CLIP_TTL_HOURS", "0")
	t.Setenv("MUDCAST_CLIP_MAX_BYTES", strconv.FormatInt(1<<30, 10)) // room for the first clip; tightened below
	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "a line\n")}
	h, srv, clk, clipsDir := setupVisibilityClipHub(t,
		map[string]string{"quiet-stream": mudcast.VisibilityUnlisted, "loud-stream": mudcast.VisibilityPublic}, frames)

	quietID, _ := saveClipWithTitle(t, srv, "quiet-stream", "same body")
	info, err := os.Stat(filepath.Join(clipsDir, quietID+".mcast"))
	if err != nil {
		t.Fatal(err)
	}
	// One clip fits; two identical ones do not.
	t.Setenv("MUDCAST_CLIP_MAX_BYTES", strconv.FormatInt(info.Size()+64, 10))
	clk.Advance(time.Second)
	loudID, _ := saveClipWithTitle(t, srv, "loud-stream", "same body")

	if got := allClipIDs(t, h); strings.Join(got, ",") != loudID {
		t.Fatalf("inventory = %v, want [%s]: the unlisted clip's bytes must count against the budget", got, loudID)
	}
	if clipOnDisk(clipsDir, quietID) {
		t.Errorf("the unlisted clip survived the byte budget")
	}
	if !clipOnDisk(clipsDir, loudID) {
		t.Errorf("the newest clip was evicted instead")
	}
	if got := statusOf(t, srv, "/clip/"+quietID); got != http.StatusNotFound {
		t.Errorf("evicted unlisted clip by link = %d, want 404", got)
	}
}

// The journal never names an unlisted clip: not its id (the link), not its
// title, not the word unlisted in a per-clip line. A public clip in the same
// situation is still named, so the operator can act on it. Counts alone are
// logged for the eviction itself.
func TestRetentionLogNeverNamesAnUnlistedClip(t *testing.T) {
	t.Setenv("MUDCAST_CLIP_TTL_HOURS", "1")
	frames := []mudcast.Frame{outputFrame(t, 1, 1_000, "a line\n")}
	h, srv, clk, clipsDir := setupVisibilityClipHub(t,
		map[string]string{"quiet-stream": mudcast.VisibilityUnlisted, "loud-stream": mudcast.VisibilityPublic}, frames)

	quietID, _ := saveClipWithTitle(t, srv, "quiet-stream", "Quiet-Title-Secret")
	loudID, _ := saveClipWithTitle(t, srv, "loud-stream", "Loud-Title")
	// Make both clips undeletable: the media becomes a non-empty directory, so
	// os.Remove fails and the retention failure path runs for each.
	for _, id := range []string{quietID, loudID} {
		path := filepath.Join(clipsDir, id+".mcast")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "keep"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	clk.Advance(2 * time.Hour)

	logs := captureLogs(t)
	h.SweepClips()
	out := logs.String()

	for _, want := range []string{"retention evicted 2 clip(s): 2 expired, 0 over the count or byte budget",
		"could not delete an unlisted clip", "could not delete " + loudID} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{quietID, "Quiet-Title-Secret", "quiet-stream"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("log names the unlisted clip: %q in\n%s", forbidden, out)
		}
	}
	// The per-clip failure lines: one names the public clip, one names none.
	if n := strings.Count(out, "could not delete"); n != 2 {
		t.Errorf("failure lines = %d, want 2:\n%s", n, out)
	}

	// Same rule for an orphan: media with no record, past the TTL, that cannot
	// be removed. Its header decides whether it may be named.
	t.Setenv("MUDCAST_CLIP_TTL_HOURS", "1")
	orphanQuiet, orphanLoud := "0badc0ffee00", "111111111111"
	body := func(visibility string) string {
		return `{"version":3,"format":"mcast","mud":"m","broadcaster":"b","title":"Orphan ` + visibility + `","visibility":"` + visibility + `"}` + "\n"
	}
	for id, visibility := range map[string]string{orphanQuiet: mudcast.VisibilityUnlisted, orphanLoud: mudcast.VisibilityPublic} {
		path := filepath.Join(clipsDir, id+".mcast")
		if err := os.WriteFile(path, []byte(body(visibility)), 0o600); err != nil {
			t.Fatal(err)
		}
		old := clk.Now().Add(-2 * time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// The directory is made read-only so the orphan removals fail; restored
	// before the temp dir is cleaned up.
	if err := os.Chmod(clipsDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(clipsDir, 0o755) })
	logs.Reset()
	h.SweepClips()
	_ = os.Chmod(clipsDir, 0o755)
	out = logs.String()
	if !strings.Contains(out, "could not delete an unlisted orphan clip file") || !strings.Contains(out, "could not delete orphan "+orphanLoud+".mcast") {
		t.Errorf("orphan failure lines:\n%s", out)
	}
	if strings.Contains(out, orphanQuiet) || strings.Contains(out, "Orphan unlisted") {
		t.Errorf("log names the unlisted orphan:\n%s", out)
	}
}

// The store's inventory view is not a listing: ListAllClips is what retention
// reads, ListClips is what the public list reads, and only the former has the
// unlisted records.
func TestListAllClipsIsTheInventoryNotTheListing(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "directory.json")
	store, err := directory.OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for i, unlisted := range []bool{false, true, false, true} {
		id := "c" + strconv.Itoa(i)
		ids[id] = unlisted
		rec := directory.ClipRecord{ClipID: id, MUD: "m", Broadcaster: "b", CreatedAt: now.Add(time.Duration(i) * time.Minute), Unlisted: unlisted}
		if err := store.SaveClip(rec); err != nil {
			t.Fatal(err)
		}
	}
	all, err := store.ListAllClips()
	if err != nil || len(all) != 4 {
		t.Fatalf("ListAllClips = %+v, %v", all, err)
	}
	for i, rec := range all { // newest first
		if want := "c" + strconv.Itoa(3-i); rec.ClipID != want || rec.Unlisted != ids[want] {
			t.Errorf("ListAllClips[%d] = %+v, want %s", i, rec, want)
		}
	}
	public, err := store.ListClips("", 0)
	if err != nil || len(public) != 2 || public[0].ClipID != "c2" || public[1].ClipID != "c0" {
		t.Fatalf("ListClips = %+v, %v; the public list must stay public-only", public, err)
	}
	reopened, err := directory.OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := reopened.ListAllClips(); len(again) != 4 || !again[0].Unlisted || again[0].ClipID != "c3" {
		t.Fatalf("reopened ListAllClips = %+v", again)
	}
}
