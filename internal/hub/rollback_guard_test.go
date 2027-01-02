package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// The rollback guard (deploy/rollback/rollback_guard.py) against the real
// readers. The tool's own tests model the older release; this test closes the
// loop on the two ends the hub owns: what a hub serves from the directory the
// tool leaves for an older release (the by-file clip handlers are the same
// code the previous release had: they read clips/<id>.mcast without a record),
// and what this release reads back from a restored directory. python3 is the
// only prerequisite; without it the test is skipped, never silently passed.

const rollbackGuardScript = "../../deploy/rollback/rollback_guard.py"

func runRollbackGuard(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH: rollback guard not exercised")
	}
	if _, err := os.Stat(rollbackGuardScript); err != nil {
		t.Skipf("rollback guard script not found at %s", rollbackGuardScript)
	}
	cmd := exec.Command("python3", append([]string{"-B", rollbackGuardScript}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rollback-guard %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// seedRollbackDir writes a data directory as this release leaves it: one
// public and one unlisted clip (record + media + card cache), a listed and a
// hidden MUD record, and a version 2 blocks.json with a permanent block, a
// time-limited block in force, a lifted record and an expired one.
func seedRollbackDir(t *testing.T, dir string, clk *fakeClock) (pubID, hidID string) {
	t.Helper()
	now := clk.Now()
	store, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	for slug, status := range map[string]string{"gamma": directory.StatusListed, "delta": directory.StatusHidden} {
		if err := store.UpsertMUD(directory.MUDRecord{Slug: slug, Domain: slug + ".example", Name: strings.Title(slug), Verified: true,
			SupportsMUDcast: true, PolicyCheckedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ReviewMUD(slug, status, "zach", now); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.RecordBroadcast("gamma", now); err != nil {
		t.Fatal(err)
	}
	pubID, hidID = "a1b2c3d4e5f6", "0badc0ffee00"
	clips := filepath.Join(dir, "clips")
	if err := os.MkdirAll(clips, 0o755); err != nil {
		t.Fatal(err)
	}
	for id, visibility := range map[string]string{pubID: "", hidID: mudcast.VisibilityUnlisted} {
		header := mudcast.McastHeader{Version: 3, Format: "mcast", MUD: "gamma", MUDName: "Gamma", Broadcaster: "quiet",
			Title: "Clip " + id, StartedAt: now, Visibility: visibility}
		body, err := MarshalMcastNDJSON(header, []mudcast.Frame{{Seq: 1, Code: mudcast.CodeOutput, Data: json.RawMessage(`"a line\n"`)}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(clips, id+".mcast"), body, 0o600); err != nil {
			t.Fatal(err)
		}
		rec := directory.ClipRecord{ClipID: id, StreamID: "s-" + id, MUD: "gamma", Broadcaster: "quiet", BroadcasterType: "human",
			Title: "Clip " + id, DurationMS: 1000, FrameCount: 1, FilePath: filepath.Join(clips, id+".mcast"), CreatedAt: now,
			Unlisted: visibility == mudcast.VisibilityUnlisted}
		if err := store.SaveClip(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(clips, hidID+".card.png"), []byte("\x89PNG cache"), 0o600); err != nil {
		t.Fatal(err)
	}

	blocks, err := OpenBlockStore(filepath.Join(dir, "blocks.json"))
	if err != nil {
		t.Fatal(err)
	}
	blocks.setNow(clk.Now)
	if _, err := blocks.Add(BlockStream, "perm-1", "harassment", "zach", now); err != nil {
		t.Fatal(err)
	}
	if _, err := blocks.AddFor(BlockBroadcaster, "spammy", "repeat spam", "zach", now, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := blocks.AddFor(BlockStream, "was-ttl", "old note", "zach", now.Add(-10*24*time.Hour), 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := blocks.Add(BlockBroadcaster, "mallory", "cheating", "zach", now.Add(-2*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := blocks.Remove(BlockBroadcaster, "mallory", "grace"); err != nil {
		t.Fatal(err)
	}
	return pubID, hidID
}

func servePath(t *testing.T, h *Hub, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = "192.0.2.9:1"
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	return w
}

func TestRollbackGuardOlderReleaseServesNothingUnlisted(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	dir := t.TempDir()
	pubID, hidID := seedRollbackDir(t, dir, clk)

	// Before the tool: this release keeps the unlisted clip off the list but
	// serves it by link — the by-file handlers the previous release shares.
	beforeStore, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	before := New(Config{Now: clk.Now, Directory: beforeStore, ClipsDir: filepath.Join(dir, "clips")})
	if w := servePath(t, before, "/v1/clips"); strings.Contains(w.Body.String(), hidID) || !strings.Contains(w.Body.String(), pubID) {
		t.Fatalf("/v1/clips before: %s", w.Body)
	}
	if w := servePath(t, before, "/clip/"+hidID); w.Code != http.StatusOK {
		t.Fatalf("/clip/%s before: %d", hidID, w.Code)
	}

	out := runRollbackGuard(t, "apply", "--data-dir", dir, "--yes", "--accept-ttl-blocks",
		"--now", t0.Format(time.RFC3339))
	if !strings.Contains(out, "quarantined in") || !strings.Contains(out, "LIFT BY HAND at "+t0.Add(7*24*time.Hour).Format(time.RFC3339)) {
		t.Fatalf("apply output:\n%s", out)
	}

	// What an older release serves from this directory: the by-file clip
	// handlers (same code as the previous release) find nothing by the
	// unlisted id, and the record is gone from the list the previous release
	// served unfiltered. The previous release's listing is modelled in the
	// tool's own tests; here the record is simply absent.
	store, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.GetClip(hidID); ok {
		t.Fatal("unlisted clip record still in directory.json")
	}
	if _, ok, _ := store.GetClip(pubID); !ok {
		t.Fatal("public clip record lost")
	}
	// Listings: the older release had no lifecycle filter and served every
	// record it had (modelled here by the unfiltered store listing). The hidden
	// record is not in the file, so there is nothing for it to publish; the
	// listed one is untouched.
	if _, ok, _ := store.GetMUD("delta"); ok {
		t.Fatal("hidden MUD record still in directory.json: an older release would publish it")
	}
	unfiltered, err := store.ListMUDs(directory.MUDFilter{IncludeUnlisted: true})
	if err != nil || len(unfiltered) != 1 || unfiltered[0].Slug != "gamma" || unfiltered[0].Status != directory.StatusListed {
		t.Fatalf("what an older release could list = %+v (%v), want gamma only", unfiltered, err)
	}
	// The quarantine holds the record verbatim for restore.
	qs, _ := filepath.Glob(filepath.Join(dir, "rollback-guard", "*"))
	manifest, err := os.ReadFile(filepath.Join(qs[0], "manifest.json"))
	if err != nil || !strings.Contains(string(manifest), `"listings": [`) || !strings.Contains(string(manifest), `"slug": "delta"`) ||
		!strings.Contains(string(manifest), `"status": "hidden"`) {
		t.Fatalf("manifest does not carry the hidden listing verbatim:\n%s %v", manifest, err)
	}
	older := New(Config{Now: clk.Now, Directory: store, ClipsDir: filepath.Join(dir, "clips")})
	for path, want := range map[string]int{"/clip/" + hidID: 404, "/v1/clips/" + hidID + ".mcast": 404, "/v1/clips/" + hidID + "/card.svg": 404,
		"/v1/clips/" + hidID + "/card.png": 404, "/clip/" + pubID: 200, "/v1/clips/" + pubID + ".mcast": 200} {
		if w := servePath(t, older, path); w.Code != want {
			t.Errorf("older release view: GET %s = %d, want %d", path, w.Code, want)
		}
	}
	if w := servePath(t, older, "/v1/clips"); strings.Contains(w.Body.String(), hidID) {
		t.Fatalf("older release view lists the unlisted clip: %s", w.Body)
	}

	// blocks.json is a version 1 file: only the blocks in force, permanent.
	blocks, err := OpenBlockStore(filepath.Join(dir, "blocks.json"))
	if err != nil {
		t.Fatal(err)
	}
	blocks.setNow(clk.Now)
	if blocks.Count() != 2 {
		t.Fatalf("blocks in force after apply = %d, want 2 (perm-1, spammy)", blocks.Count())
	}
	if _, ok := blocks.blockedStream("perm-1"); !ok {
		t.Error("perm-1 no longer in force")
	}
	if _, ok := blocks.blockedBroadcaster("spammy"); !ok {
		t.Error("spammy no longer in force")
	}
	for _, gone := range []string{"was-ttl", "mallory"} {
		if _, ok := blocks.blockedStream(gone); ok {
			t.Errorf("expired or lifted stream block %s enforced by the version 1 file", gone)
		}
		if _, ok := blocks.blockedBroadcaster(gone); ok {
			t.Errorf("expired or lifted broadcaster block %s enforced by the version 1 file", gone)
		}
	}
	if blocks.HistoryCount() != 0 {
		t.Fatalf("a version 1 file carries no history, got %d", blocks.HistoryCount())
	}
	// The previous release would have dropped the expiry: nothing in the file
	// recalls it except the quarantine.
	raw, _ := os.ReadFile(filepath.Join(dir, "blocks.json"))
	if strings.Contains(string(raw), "expires_at") || strings.Contains(string(raw), "lifted") || !strings.Contains(string(raw), `"version": 1`) {
		t.Fatalf("blocks.json is not a plain version 1 file:\n%s", raw)
	}
}

func TestRollbackGuardRestoreFeedsThisRelease(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	dir := t.TempDir()
	pubID, hidID := seedRollbackDir(t, dir, clk)
	runRollbackGuard(t, "apply", "--data-dir", dir, "--yes", "--accept-ttl-blocks",
		"--now", t0.Format(time.RFC3339))

	// The older release runs for ten days. It lifts perm-1 and adds a block of
	// its own; it saves a public clip; its writes drop the listing status and
	// the recorded broadcast time. (Written by hand in its version 1 shape.)
	later := t0.Add(10 * 24 * time.Hour)
	v1 := `{"version":1,"blocks":[{"kind":"broadcaster","target":"spammy","reason":"repeat spam","by":"zach","at":"` + t0.Format(time.RFC3339) + `"},{"kind":"stream","target":"new-1","reason":"new","by":"zach","at":"` + later.Format(time.RFC3339) + `"}]}`
	if err := os.WriteFile(filepath.Join(dir, "blocks.json"), []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	newClip := directory.ClipRecord{ClipID: "111111111111", StreamID: "s-new", MUD: "gamma", Broadcaster: "loud", BroadcasterType: "human",
		Title: "New", CreatedAt: later, FilePath: filepath.Join(dir, "clips", "111111111111.mcast")}
	if err := store.SaveClip(newClip); err != nil {
		t.Fatal(err)
	}
	// The older release's own flush: no status, no last_broadcast_at.
	olderReleaseFlush(t, dir, "gamma", "delta")
	_ = store

	out := runRollbackGuard(t, "restore", "--data-dir", dir, "--yes", "--now", later.Format(time.RFC3339))
	for _, want := range []string{"put back 1 clip(s)", "put back 1 pending or hidden listing(s) verbatim", "re-attach 2 retained record(s)", "re-attach the expiry of 1 time-limited block(s) (1 already past)",
		"record 1 block(s) lifted meanwhile", "blocks.json version 2", "listing lifecycle and store-owned fields put back"} {
		if !strings.Contains(out, want) {
			t.Errorf("restore output lacks %q:\n%s", want, out)
		}
	}

	// This release reads the restored directory back.
	store, err = directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	hid, ok, _ := store.GetClip(hidID)
	if !ok || !hid.Unlisted || hid.Title != "Clip "+hidID {
		t.Fatalf("restored unlisted record = %+v %v", hid, ok)
	}
	if rec, _, _ := store.GetClip(hidID); rec.CreatedAt != t0 {
		t.Fatalf("restored record created_at = %v, want %v", rec.CreatedAt, t0)
	}
	if list, _ := store.ListClips("", 0); len(list) != 2 {
		t.Fatalf("ListClips after restore = %+v, want the public and the new clip only", list)
	}
	if rec, _, _ := store.GetMUD("delta"); rec.Status != directory.StatusHidden {
		t.Fatalf("hidden listing came back as %q", rec.Status)
	}
	if rec, _, _ := store.GetMUD("delta"); !rec.ReviewedAt.Equal(t0) || rec.ReviewedBy != "zach" {
		t.Errorf("hidden listing's review decision changed: %+v", rec)
	}
	if rec, _, _ := store.GetMUD("gamma"); rec.LastBroadcastAt != t0 {
		t.Fatalf("recorded broadcast time not put back: %v", rec.LastBroadcastAt)
	}
	// Every record is back; only the listed one is on a public surface.
	if all, _ := store.ListMUDs(directory.MUDFilter{IncludeUnlisted: true}); len(all) != 2 {
		t.Fatalf("records after restore = %+v, want gamma and delta", all)
	}
	if public, _ := store.ListMUDs(directory.MUDFilter{}); len(public) != 1 || public[0].Slug != "gamma" {
		t.Fatalf("public listing after restore = %+v, want gamma only", public)
	}
	blocks, err := OpenBlockStore(filepath.Join(dir, "blocks.json"))
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(10 * 24 * time.Hour)
	blocks.setNow(clk.Now)

	// The hub reads it at start: the lift and the new block stand, the vanished
	// lift is history, the re-attached expiry (now past) is recorded as expired
	// by the first sweep, and the retained records keep their purge dates.
	rec := newWebhookRecorder()
	whSrv := httptest.NewServer(rec)
	defer whSrv.Close()
	h := New(Config{Now: clk.Now, Directory: store, ClipsDir: filepath.Join(dir, "clips"), Blocks: blocks,
		PublicBaseURL: "https://hub.example", Webhooks: []WebhookConfig{{URL: whSrv.URL}}, WebhookHTTPClient: whSrv.Client()})
	inForce := map[string]bool{}
	for _, b := range h.Blocks() {
		inForce[b.Target] = true
	}
	// (spammy's original expiry passed during the window, so the sweep just
	// recorded it as expired: only the block the older release added is in force.)
	if !inForce["new-1"] || inForce["perm-1"] || inForce["spammy"] || inForce["was-ttl"] || inForce["mallory"] || len(inForce) != 1 {
		t.Fatalf("blocks in force after restore = %v, want new-1 only", inForce)
	}
	// spammy's expiry passed during the window: the first sweep recorded it as expired.
	if _, ok := blocks.blockedBroadcaster("spammy"); ok {
		t.Fatal("the block whose expiry passed during the rollback window is still enforced")
	}
	history := h.BlockHistory()
	byTarget := map[string]Block{}
	for _, b := range history {
		byTarget[b.Target] = b
	}
	for target, want := range map[string]BlockState{"perm-1": BlockLifted, "mallory": BlockLifted, "was-ttl": BlockExpired, "spammy": BlockExpired} {
		if got := byTarget[target]; got.State != want {
			t.Errorf("history %s = %+v, want state %s", target, got, want)
		}
	}
	if byTarget["spammy"].LiftedAt != t0.Add(7*24*time.Hour) || byTarget["spammy"].PurgeAt != t0.Add(97*24*time.Hour) {
		t.Errorf("expired-on-restore record = %+v, want lifted_at at the original expiry and purge 90 days later", byTarget["spammy"])
	}
	if byTarget["mallory"].LiftedBy != "grace" || !byTarget["mallory"].LiftedAt.Equal(t0) {
		t.Errorf("restored lifted record changed: %+v", byTarget["mallory"])
	}
	if byTarget["perm-1"].LiftedBy != "rollback-guard" || byTarget["perm-1"].Reason != "harassment" {
		t.Errorf("lift-during-rollback record = %+v", byTarget["perm-1"])
	}
	if len(history) != 4 {
		t.Fatalf("history after restore = %d records, want 4: %+v", len(history), history)
	}

	// What the hub then serves: the unlisted clip by its link only, with its
	// metadata intact; the hidden listing on no public surface; nothing
	// announced; the old share link is dead.
	h.Flush(clk.Now())
	if w := servePath(t, h, "/v1/muds"); strings.Contains(w.Body.String(), `"delta"`) || !strings.Contains(w.Body.String(), `"gamma"`) {
		t.Fatalf("public directory after restore serves the hidden listing: %s", w.Body)
	}
	if w := servePath(t, h, "/v1/clips"); strings.Contains(w.Body.String(), hidID) || !strings.Contains(w.Body.String(), pubID) || !strings.Contains(w.Body.String(), "111111111111") {
		t.Fatalf("/v1/clips after restore: %s", w.Body)
	}
	w := servePath(t, h, "/clip/"+hidID)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Unlisted clip") || !strings.Contains(w.Body.String(), "Clip "+hidID) {
		t.Fatalf("/clip/%s after restore: %d", hidID, w.Code)
	}
	w = servePath(t, h, "/v1/clips/"+hidID+".mcast")
	if w.Code != http.StatusOK || !strings.Contains(firstLine(w.Body.String()), `"visibility":"unlisted"`) {
		t.Fatalf("restored .mcast: %d %s", w.Code, firstLine(w.Body.String()))
	}
	if w := servePath(t, h, "/v1/clips/"+hidID+"/card.svg"); w.Code != http.StatusOK {
		t.Fatalf("restored card: %d", w.Code)
	}
	if w := servePath(t, h, "/v1/streams/s-"+hidID); w.Code != http.StatusNotFound {
		t.Fatalf("a stream share link survives a restart: %d, want 404 (broadcasters pair again for a fresh link)", w.Code)
	}
	time.Sleep(50 * time.Millisecond)
	if n := rec.count(); n != 0 {
		t.Fatalf("restoring announced %d webhook(s); nothing is announced on load", n)
	}
	// The quarantine stays intact and is marked restored.
	qs, _ := filepath.Glob(filepath.Join(dir, "rollback-guard", "*"))
	if len(qs) != 1 {
		t.Fatalf("quarantine dirs: %v", qs)
	}
	manifest, _ := os.ReadFile(filepath.Join(qs[0], "manifest.json"))
	if !strings.Contains(string(manifest), `"restored_at": "`) {
		t.Fatalf("manifest not marked restored:\n%s", manifest)
	}
	media, err := os.ReadFile(filepath.Join(qs[0], "clips", hidID+".mcast"))
	if err != nil || !strings.Contains(firstLine(string(media)), `"visibility":"unlisted"`) {
		t.Fatalf("quarantined media changed: %v %s", err, firstLine(string(media)))
	}
}

// A time-limited block that expired during the rollback window and was then lifted by
// hand under the older release (apply's LIFT BY HAND) is gone from the version 1 file
// with no trace of who or when. restore must record it as the expired record the hub's
// own sweep would have written — purge 90 days after the EXPIRY — so the purge date does
// not depend on the day the operator got to it, and this release must read it as such.
func TestRollbackGuardRestoreRecordsHandLiftedExpiredBlockAsExpired(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	dir := t.TempDir()
	store, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	blocks, err := OpenBlockStore(filepath.Join(dir, "blocks.json"))
	if err != nil {
		t.Fatal(err)
	}
	blocks.setNow(clk.Now)
	expiry := t0.Add(2 * 24 * time.Hour)
	for target, ttl := range map[string]time.Duration{"late-lift": 2 * 24 * time.Hour, "early-lift": 40 * 24 * time.Hour} {
		if _, err := blocks.AddFor(BlockBroadcaster, target, "repeat spam", "zach", t0, ttl); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := blocks.Add(BlockStream, "perm-1", "harassment", "zach", t0); err != nil {
		t.Fatal(err)
	}
	out := runRollbackGuard(t, "apply", "--data-dir", dir, "--yes", "--accept-ttl-blocks", "--now", t0.Format(time.RFC3339))
	if !strings.Contains(out, "LIFT BY HAND at "+expiry.Format(time.RFC3339)+": broadcaster late-lift") {
		t.Fatalf("apply output:\n%s", out)
	}

	// Ten days on. The operator lifted late-lift two days in (after its expiry) and
	// early-lift at once (before its expiry); the older release kept no record of either.
	later := t0.Add(10 * 24 * time.Hour)
	v1 := `{"version":1,"blocks":[{"kind":"stream","target":"perm-1","reason":"harassment","by":"zach","at":"` + t0.Format(time.RFC3339) + `"}]}`
	if err := os.WriteFile(filepath.Join(dir, "blocks.json"), []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	out = runRollbackGuard(t, "restore", "--data-dir", dir, "--yes", "--now", later.Format(time.RFC3339))
	if !strings.Contains(out, "1 as expired at their original expiry (lifted by hand after it)") {
		t.Fatalf("restore output:\n%s", out)
	}

	blocks, err = OpenBlockStore(filepath.Join(dir, "blocks.json"))
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(10 * 24 * time.Hour)
	blocks.setNow(clk.Now)
	h := New(Config{Now: clk.Now, Directory: store, Blocks: blocks})
	if inForce := h.Blocks(); len(inForce) != 1 || inForce[0].Target != "perm-1" {
		t.Fatalf("blocks in force after restore = %+v, want perm-1 only", inForce)
	}
	history := h.BlockHistory()
	byTarget := map[string]Block{}
	for _, b := range history {
		byTarget[b.Target] = b
	}
	if len(history) != 2 {
		t.Fatalf("history after restore = %+v, want late-lift and early-lift only", history)
	}
	late := byTarget["late-lift"]
	if late.State != BlockExpired || !late.LiftedAt.Equal(expiry) || !late.ExpiresAt.Equal(expiry) || late.LiftedBy != "" {
		t.Errorf("hand-lifted after expiry = %+v, want expired at %s with no lifter", late, expiry)
	}
	if !late.PurgeAt.Equal(expiry.Add(BlockRetention)) {
		t.Errorf("hand-lifted after expiry purges at %s, want 90 days after the expiry (%s), not after the lift or the restore",
			late.PurgeAt, expiry.Add(BlockRetention))
	}
	early := byTarget["early-lift"]
	if early.State != BlockLifted || early.LiftedBy != "rollback-guard" || !early.LiftedAt.Equal(later) || !early.ExpiresAt.Equal(t0.Add(40*24*time.Hour)) {
		t.Errorf("lifted before expiry = %+v, want lifted by rollback-guard at %s with the original expiry kept on record", early, later)
	}
	if !early.PurgeAt.Equal(later.Add(BlockRetention)) {
		t.Errorf("lifted before expiry purges at %s, want 90 days after the restore", early.PurgeAt)
	}
}

// A hidden listing quarantined by apply, then filed again during the window through the
// older release's public verification (which has no review step, so it published it
// meanwhile), must come back hidden: restore keeps the record filed meanwhile and puts
// the lifecycle from the pre-rollback copy back onto it. This release then shows it on
// no public surface and reads it as the operator's hidden decision.
func TestRollbackGuardRestoreKeepsARefilledListingHidden(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	dir := t.TempDir()
	seedRollbackDir(t, dir, clk) // delta: hidden by zach at t0
	runRollbackGuard(t, "apply", "--data-dir", dir, "--yes", "--accept-ttl-blocks", "--now", t0.Format(time.RFC3339))

	// The window: a verification of delta.example arrives under the older release,
	// which files the record fresh (no status) and publishes it. Modelled with this
	// release's store followed by the older release's field-dropping flush.
	later := t0.Add(10 * 24 * time.Hour)
	store, err := directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertMUD(directory.MUDRecord{Slug: "delta", Domain: "delta.example", Name: "Delta Reborn", Verified: true,
		SupportsMUDcast: true, PlayersOnline: 7, UpdatedAt: later}); err != nil {
		t.Fatal(err)
	}
	olderReleaseFlush(t, dir, "delta")
	store, err = directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if rec, _, _ := store.GetMUD("delta"); rec.Status != directory.StatusPending {
		t.Fatalf("precondition: re-filed record reads as %q until restore", rec.Status)
	}

	out := runRollbackGuard(t, "restore", "--data-dir", dir, "--yes", "--now", later.Format(time.RFC3339))
	for _, want := range []string{"0 pending or hidden listing(s) verbatim (1 filed again meanwhile get their lifecycle back)",
		"listing delta was filed again meanwhile"} {
		if !strings.Contains(out, want) {
			t.Errorf("restore output lacks %q:\n%s", want, out)
		}
	}

	store, err = directory.OpenFileStore(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	rec, _, _ := store.GetMUD("delta")
	if rec.Status != directory.StatusHidden || rec.ReviewedBy != "zach" || !rec.ReviewedAt.Equal(t0) {
		t.Fatalf("re-filed listing after restore = %+v, want the hidden decision back", rec)
	}
	if rec.Name != "Delta Reborn" || rec.PlayersOnline != 7 {
		t.Errorf("the record filed meanwhile was not kept: %+v", rec)
	}
	clk.Advance(10 * 24 * time.Hour)
	h := New(Config{Now: clk.Now, Directory: store, ClipsDir: filepath.Join(dir, "clips")})
	if w := servePath(t, h, "/v1/muds"); strings.Contains(w.Body.String(), "delta") || strings.Contains(w.Body.String(), "Delta Reborn") {
		t.Fatalf("a listing re-filed under the older release is public after restore: %s", w.Body)
	}
	// The badge reads exactly like an unknown MUD's (as for any hidden listing):
	// neither the record nor its verification state reaches it.
	w := servePath(t, h, "/v1/muds/delta/badge.svg")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Delta") || strings.Contains(w.Body.String(), "verified") ||
		!strings.Contains(w.Body.String(), `data-mudcast-status="unlisted"`) {
		t.Fatalf("hidden listing badge after restore = %d: %s", w.Code, w.Body)
	}
}

// olderReleaseFlush rewrites directory.json without the listing fields a
// release before the lifecycle and the directory integration had no place
// for, as its own flush did (encoding/json writes only the struct's fields).
func olderReleaseFlush(t *testing.T, dir string, slugs ...string) {
	t.Helper()
	path := filepath.Join(dir, "directory.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var whole map[string]json.RawMessage
	if err := json.Unmarshal(raw, &whole); err != nil {
		t.Fatal(err)
	}
	var muds map[string]map[string]json.RawMessage
	if err := json.Unmarshal(whole["muds"], &muds); err != nil {
		t.Fatal(err)
	}
	for _, slug := range slugs {
		for _, field := range []string{"status", "reviewed_by", "reviewed_at", "created_at", "last_broadcast_at"} {
			delete(muds[slug], field)
		}
	}
	mudsJSON, _ := json.MarshalIndent(muds, "", "  ")
	whole["muds"] = mudsJSON
	out, _ := json.MarshalIndent(whole, "", "  ")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}
