package directory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// policyClock is a fixed base so every ordering in these tests is explicit.
var policyClock = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func policyAt(sec int) time.Time { return policyClock.Add(time.Duration(sec) * time.Second) }

func openPolicyStore(t *testing.T) (*FileStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "d.json")
	s, err := OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	return s, path
}

func mustGetMUD(t *testing.T, s *FileStore, slug string) MUDRecord {
	t.Helper()
	rec, ok, err := s.GetMUD(slug)
	if err != nil || !ok {
		t.Fatalf("GetMUD(%q): ok=%v err=%v", slug, ok, err)
	}
	return rec
}

// listedMarket is a verified listing as the verify handler writes it.
func listedMarket() MUDRecord {
	return MUDRecord{
		Slug: "market", Domain: "market.example", Name: "Market",
		Verified: true, SupportsMUDcast: true,
		MSSP: map[string]string{"PLAYERS": "3"}, PlayersOnline: 3,
		LastCrawled: policyAt(0), UpdatedAt: policyAt(0), PolicyCheckedAt: policyAt(0),
	}
}

// wantPolicy fails unless got carries exactly the given policy: delay floor,
// number of stopped streams, the client-stream switch and the policy stamp.
func wantPolicy(t *testing.T, got MUDRecord, minDelay int, stopped bool, clientsDisabled bool, checkedAt time.Time) {
	t.Helper()
	wantStops := 0
	if stopped {
		wantStops = 1
	}
	if got.MinDelaySec != minDelay || got.ClientStreamsDisabled != clientsDisabled ||
		len(got.StopStreams) != wantStops || !got.PolicyCheckedAt.Equal(checkedAt) {
		t.Fatalf("policy reverted: %+v", got)
	}
}

// A crawl that snapshotted a listing before a re-verification may only move
// crawl fields forward; the newer policy must survive its blind write-back.
func TestUpsertMUDStaleCrawlKeepsVerifiedPolicy(t *testing.T) {
	s, _ := openPolicyStore(t)
	if err := s.UpsertMUD(listedMarket()); err != nil {
		t.Fatal(err)
	}
	snap, _, err := s.GetMUD("market")
	if err != nil {
		t.Fatal(err)
	}

	// Verification lands while the crawl fetch is in flight.
	verify := listedMarket()
	verify.MinDelaySec, verify.StopStreams, verify.ClientStreamsDisabled = 120, []string{"s1"}, true
	verify.UpdatedAt, verify.PolicyCheckedAt = policyAt(5), policyAt(5)
	if err := s.UpsertMUD(verify); err != nil {
		t.Fatal(err)
	}

	// The crawler writes its pre-verification snapshot back with fresh crawl data.
	stale := snap
	stale.MSSP, stale.PlayersOnline, stale.LastCrawled, stale.UpdatedAt = map[string]string{"PLAYERS": "42"}, 42, policyAt(9), policyAt(9)
	if err := s.UpsertMUD(stale); err != nil {
		t.Fatalf("stale crawl write: %v", err)
	}
	got := mustGetMUD(t, s, "market")
	wantPolicy(t, got, 120, true, true, policyAt(5))
	if got.StopStreams[0] != "s1" {
		t.Fatalf("stop list = %v", got.StopStreams)
	}
	if got.PlayersOnline != 42 || got.MSSP["PLAYERS"] != "42" || !got.LastCrawled.Equal(policyAt(9)) || !got.UpdatedAt.Equal(policyAt(9)) {
		t.Fatalf("crawl fields not advanced: %+v", got)
	}

	// The GetMUD-failure fallback: a record rebuilt from MSSP alone (no policy
	// stamp) is stale too and cannot overwrite identity or policy.
	fallback := MUDRecord{
		Slug: "market", Domain: "market.example", Name: "Market MUD",
		MSSP: map[string]string{"NAME": "Market MUD", "PLAYERS": "7"}, PlayersOnline: 7,
		LastCrawled: policyAt(11), UpdatedAt: policyAt(11),
	}
	if err := s.UpsertMUD(fallback); err != nil {
		t.Fatalf("fallback crawl write: %v", err)
	}
	got = mustGetMUD(t, s, "market")
	wantPolicy(t, got, 120, true, true, policyAt(5))
	if got.Name != "Market" || got.PlayersOnline != 7 || !got.LastCrawled.Equal(policyAt(11)) {
		t.Fatalf("fallback write changed identity or lost crawl: %+v", got)
	}

	// A stale write whose crawl is older than the stored crawl is a no-op: the
	// record, including UpdatedAt, is left exactly as it was.
	older := stale
	older.PlayersOnline, older.LastCrawled, older.UpdatedAt = 1, policyAt(3), policyAt(12)
	if err := s.UpsertMUD(older); err != nil {
		t.Fatalf("older crawl write: %v", err)
	}
	if got = mustGetMUD(t, s, "market"); got.PlayersOnline != 7 || !got.LastCrawled.Equal(policyAt(11)) || !got.UpdatedAt.Equal(policyAt(11)) {
		t.Fatalf("older crawl moved fields backward: %+v", got)
	}

	// Ownership is checked before any merge: a stale write cannot move the slug.
	hijack := stale
	hijack.Domain = "evil.example"
	if err := s.UpsertMUD(hijack); !errors.Is(err, ErrSlugOwned) {
		t.Fatalf("stale domain move: %v", err)
	}
}

// Legacy callers supply UpdatedAt instead of a policy stamp.
func TestUpsertMUDStaleLegacyCrawlKeepsPolicy(t *testing.T) {
	s, _ := openPolicyStore(t)
	if err := s.UpsertMUD(MUDRecord{Slug: "legacy", Name: "Legacy", LastCrawled: policyAt(0), UpdatedAt: policyAt(0)}); err != nil {
		t.Fatal(err)
	}
	snap, _, err := s.GetMUD("legacy")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMUD(MUDRecord{Slug: "legacy", Name: "Legacy Renamed", MinDelaySec: 30, LastCrawled: policyAt(0), UpdatedAt: policyAt(10)}); err != nil {
		t.Fatal(err)
	}

	// Snapshot (UpdatedAt t=0) written back after the edit (t=10): stale.
	stale := snap
	stale.PlayersOnline, stale.LastCrawled, stale.MSSP = 5, policyAt(12), map[string]string{"PLAYERS": "5"}
	if err := s.UpsertMUD(stale); err != nil {
		t.Fatalf("stale legacy crawl write: %v", err)
	}
	got := mustGetMUD(t, s, "legacy")
	if got.Name != "Legacy Renamed" || got.MinDelaySec != 30 {
		t.Fatalf("legacy policy reverted: %+v", got)
	}
	if got.PlayersOnline != 5 || !got.LastCrawled.Equal(policyAt(12)) || !got.UpdatedAt.Equal(policyAt(10)) {
		t.Fatalf("legacy crawl fields: %+v", got)
	}

	// A current legacy write applies its policy but still never moves crawl
	// fields or UpdatedAt backward.
	if err := s.UpsertMUD(MUDRecord{Slug: "legacy", Name: "Third Name", MinDelaySec: 45, LastCrawled: policyAt(0), UpdatedAt: policyAt(20)}); err != nil {
		t.Fatal(err)
	}
	got = mustGetMUD(t, s, "legacy")
	if got.Name != "Third Name" || got.MinDelaySec != 45 || got.PlayersOnline != 5 || !got.LastCrawled.Equal(policyAt(12)) || !got.UpdatedAt.Equal(policyAt(20)) {
		t.Fatalf("fresh legacy write: %+v", got)
	}
}

// A fresh policy write keeps the newer crawl and never rewinds UpdatedAt.
func TestUpsertMUDFreshPolicyKeepsCrawlFields(t *testing.T) {
	s, _ := openPolicyStore(t)
	crawled := listedMarket()
	crawled.MSSP = map[string]string{"PLAYERS": "42"}
	crawled.PlayersOnline, crawled.LastCrawled, crawled.UpdatedAt = 42, policyAt(12), policyAt(12)
	if err := s.UpsertMUD(crawled); err != nil {
		t.Fatal(err)
	}

	verify := listedMarket() // built without crawl data (GetMUD failed)
	verify.MinDelaySec, verify.PolicyCheckedAt, verify.UpdatedAt = 120, policyAt(15), policyAt(15)
	verify.MSSP, verify.PlayersOnline, verify.LastCrawled = nil, 0, time.Time{}
	if err := s.UpsertMUD(verify); err != nil {
		t.Fatal(err)
	}
	got := mustGetMUD(t, s, "market")
	wantPolicy(t, got, 120, false, false, policyAt(15))
	if got.PlayersOnline != 42 || got.MSSP["PLAYERS"] != "42" || !got.LastCrawled.Equal(policyAt(12)) || !got.UpdatedAt.Equal(policyAt(15)) {
		t.Fatalf("fresh policy write lost crawl: %+v", got)
	}

	// Newer policy whose caller-supplied UpdatedAt is older: keep the newer stamp.
	later := verify
	later.MinDelaySec, later.PolicyCheckedAt, later.UpdatedAt = 180, policyAt(18), policyAt(1)
	if err := s.UpsertMUD(later); err != nil {
		t.Fatal(err)
	}
	got = mustGetMUD(t, s, "market")
	wantPolicy(t, got, 180, false, false, policyAt(18))
	if !got.UpdatedAt.Equal(policyAt(15)) || got.PlayersOnline != 42 {
		t.Fatalf("UpdatedAt rewound or crawl lost: %+v", got)
	}

	// Same when the write itself carries the newer crawl (no merge from the
	// stored record): the crawl advances, UpdatedAt still never rewinds.
	carrying := later
	carrying.MinDelaySec, carrying.PolicyCheckedAt = 240, policyAt(19)
	carrying.PlayersOnline, carrying.LastCrawled = 50, policyAt(20)
	if err := s.UpsertMUD(carrying); err != nil {
		t.Fatal(err)
	}
	got = mustGetMUD(t, s, "market")
	wantPolicy(t, got, 240, false, false, policyAt(19))
	if !got.UpdatedAt.Equal(policyAt(15)) || got.PlayersOnline != 50 || !got.LastCrawled.Equal(policyAt(20)) {
		t.Fatalf("UpdatedAt rewound with newer crawl: %+v", got)
	}
}

// A crawl finishing after DeleteMUD must not resurrect the listing; only a
// policy check (re-verification) may re-list it.
func TestDeleteMUDTombstoneBlocksStaleCrawl(t *testing.T) {
	s, _ := openPolicyStore(t)
	if err := s.UpsertMUD(listedMarket()); err != nil {
		t.Fatal(err)
	}
	snap, _, err := s.GetMUD("market")
	if err != nil {
		t.Fatal(err)
	}
	stale := snap
	stale.MSSP, stale.PlayersOnline, stale.LastCrawled, stale.UpdatedAt = map[string]string{"PLAYERS": "9"}, 9, policyAt(4), policyAt(4)

	if gone, err := s.DeleteMUD("market"); err != nil || gone.Slug != "market" || gone.Domain != "market.example" {
		t.Fatalf("delete returned %+v, %v", gone, err)
	}
	if _, ok, _ := s.GetMUD("market"); ok {
		t.Fatal("listing still present after delete")
	}
	if err := s.UpsertMUD(stale); !errors.Is(err, ErrStaleUpdate) {
		t.Fatalf("stale crawl after delete: %v", err)
	}
	if rec, ok, err := s.UpdateMSSP("market", map[string]string{"PLAYERS": "9"}, policyAt(5)); ok || err != nil || rec.Slug != "" {
		t.Fatalf("UpdateMSSP resurrected: %+v %v", rec, err)
	}
	if list, _ := s.ListMUDs(MUDFilter{}); len(list) != 0 {
		t.Fatalf("resurrected: %+v", list)
	}

	// Re-verification with the same stamp (frozen hub clock) re-lists the MUD.
	relist := listedMarket()
	relist.MSSP, relist.PlayersOnline, relist.LastCrawled = nil, 0, time.Time{}
	if err := s.UpsertMUD(relist); err != nil {
		t.Fatalf("re-verify after delete: %v", err)
	}
	wantPolicy(t, mustGetMUD(t, s, "market"), 0, false, false, policyAt(0))

	// Deleting again re-arms the tombstone against the same old crawl.
	if _, err := s.DeleteMUD("market"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMUD(stale); !errors.Is(err, ErrStaleUpdate) {
		t.Fatalf("second stale crawl after delete: %v", err)
	}
	if _, ok, _ := s.GetMUD("market"); ok {
		t.Fatal("listing resurrected by stale crawl")
	}

	// A newer policy check clears the tombstone; the old crawl is then merely stale.
	newer := relist
	newer.PolicyCheckedAt, newer.UpdatedAt = policyAt(6), policyAt(6)
	if err := s.UpsertMUD(newer); err != nil {
		t.Fatalf("newer verify after delete: %v", err)
	}
	if err := s.UpsertMUD(stale); err != nil {
		t.Fatalf("stale crawl after re-list: %v", err)
	}
	got := mustGetMUD(t, s, "market")
	wantPolicy(t, got, 0, false, false, policyAt(6))
	if got.PlayersOnline != 9 || !got.LastCrawled.Equal(policyAt(4)) {
		t.Fatalf("crawl fields after re-list: %+v", got)
	}

	// Deleting a missing or blank slug reports ErrMUDNotFound and changes nothing.
	if _, err := s.DeleteMUD("market"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMUD("market"); !errors.Is(err, ErrMUDNotFound) {
		t.Fatalf("second delete err = %v, want ErrMUDNotFound", err)
	}
	if _, err := s.DeleteMUD(""); !errors.Is(err, ErrMUDNotFound) {
		t.Fatalf("blank delete err = %v, want ErrMUDNotFound", err)
	}
}

// A crawl write-back after DeleteMUD is refused whatever policy the
// snapshot carries — including a snapshot that predates a tightening the
// deleted record carried, and a fallback rebuild with no policy stamp.
// Only a genuinely newer policy check (or a fresh verification built
// without crawl data) may file a new record.
func TestDeleteMUDTombstoneBlocksAnyStaleCrawlWriteBack(t *testing.T) {
	s, _ := openPolicyStore(t)
	if err := s.UpsertMUD(listedMarket()); err != nil {
		t.Fatal(err)
	}
	snap, _, err := s.GetMUD("market")
	if err != nil {
		t.Fatal(err)
	}
	// The deleted record carries tightened policy the snapshot predates.
	tight := listedMarket()
	tight.MinDelaySec, tight.StopStreams, tight.ClientStreamsDisabled = 120, []string{"s1"}, true
	tight.PolicyCheckedAt, tight.UpdatedAt = policyAt(5), policyAt(5)
	if err := s.UpsertMUD(tight); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMUD("market"); err != nil {
		t.Fatal(err)
	}

	stale := snap // older policy (MinDelaySec 0), PolicyCheckedAt t0
	stale.MSSP, stale.PlayersOnline, stale.LastCrawled, stale.UpdatedAt = map[string]string{"PLAYERS": "9"}, 9, policyAt(9), policyAt(9)
	if err := s.UpsertMUD(stale); !errors.Is(err, ErrStaleUpdate) {
		t.Fatalf("different-policy stale crawl after delete: %v", err)
	}
	fallback := MUDRecord{
		Slug: "market", Domain: "market.example", Name: "Market MUD",
		MSSP: map[string]string{"NAME": "Market MUD", "PLAYERS": "7"}, PlayersOnline: 7,
		LastCrawled: policyAt(11), UpdatedAt: policyAt(11),
	}
	if err := s.UpsertMUD(fallback); !errors.Is(err, ErrStaleUpdate) {
		t.Fatalf("fallback crawl after delete: %v", err)
	}
	if _, ok, _ := s.GetMUD("market"); ok {
		t.Fatal("deleted listing resurrected by a stale crawl write-back")
	}
	// A fresh verification (newer policy stamp, no crawl data) still files.
	fresh := listedMarket()
	fresh.MSSP, fresh.PlayersOnline, fresh.LastCrawled = nil, 0, time.Time{}
	fresh.PolicyCheckedAt, fresh.UpdatedAt = policyAt(12), policyAt(12)
	if err := s.UpsertMUD(fresh); err != nil {
		t.Fatalf("fresh verify after delete: %v", err)
	}
	if got := mustGetMUD(t, s, "market"); got.Status != StatusPending {
		t.Fatalf("re-filed record must be pending: %+v", got)
	}
}

// A failed flush during permanent deletion rolls back both the listing and
// its tombstone: the record stays readable and on disk, and a later ordinary
// write is not treated as a post-delete resurrection.
func TestDeleteMUDRollsBackOnFlushFailure(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "store")
	path := filepath.Join(dir, "d.json")
	s, err := OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMUD(listedMarket()); err != nil {
		t.Fatal(err)
	}
	// Make CreateTemp inside dir fail without relying on file permissions
	// (which root bypasses): move the directory aside and put a regular file
	// in its place.
	if err := os.Rename(dir, filepath.Join(base, "store-aside")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMUD("market"); err == nil {
		t.Fatal("delete succeeded despite unwritable store path")
	}
	if got := mustGetMUD(t, s, "market"); got.Slug != "market" || got.Domain != "market.example" || !got.Verified {
		t.Fatalf("listing lost after failed delete: %+v", got)
	}
	// The prior tombstone (none) is still absent and the listing map intact;
	// once storage is reachable again, a normal update still works and a
	// fresh delete persists.
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(base, "store-aside"), dir); err != nil {
		t.Fatal(err)
	}
	reloaded, err := OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGetMUD(t, reloaded, "market"); got.Domain != "market.example" {
		t.Fatalf("on-disk record changed by failed delete: %+v", got)
	}
	gone, err := s.DeleteMUD("market")
	if err != nil || gone.Domain != "market.example" {
		t.Fatalf("delete after recovery: %+v %v", gone, err)
	}
	if _, ok, err := s.GetMUD("market"); err != nil || ok {
		t.Fatalf("record still present after recovered delete: ok=%v err=%v", ok, err)
	}
}

func TestUpdateMSSP(t *testing.T) {
	s, path := openPolicyStore(t)

	// Unknown or blank slugs are reported missing without creating anything.
	for _, slug := range []string{"ghost", "  "} {
		if rec, ok, err := s.UpdateMSSP(slug, map[string]string{"PLAYERS": "1"}, policyAt(1)); ok || err != nil || rec.Slug != "" {
			t.Fatalf("UpdateMSSP(%q): %+v %v", slug, rec, err)
		}
	}
	if list, _ := s.ListMUDs(MUDFilter{}); len(list) != 0 {
		t.Fatalf("UpdateMSSP created a listing: %+v", list)
	}

	listed := listedMarket()
	listed.MinDelaySec, listed.StopStreams, listed.ClientStreamsDisabled = 120, []string{"s1"}, true
	listed.MSSP = map[string]string{"PLAYERS": "3", "HOST": "old"}
	if err := s.UpsertMUD(listed); err != nil {
		t.Fatal(err)
	}

	// A newer crawl replaces MSSP wholesale, derives players (case-insensitive
	// key) and leaves policy and identity untouched. Slug lookup is normalized.
	rec, ok, err := s.UpdateMSSP(" Market ", map[string]string{"NAME": "Market", "players": "42", "CODEBASE": "EvenNode"}, policyAt(10))
	if err != nil || !ok {
		t.Fatalf("UpdateMSSP: ok=%v err=%v", ok, err)
	}
	wantPolicy(t, rec, 120, true, true, policyAt(0))
	if rec.Name != "Market" || rec.Domain != "market.example" {
		t.Fatalf("identity changed: %+v", rec)
	}
	if rec.StopStreams[0] != "s1" {
		t.Fatalf("stop list = %v", rec.StopStreams)
	}
	if rec.PlayersOnline != 42 || rec.MSSP["CODEBASE"] != "EvenNode" || rec.MSSP["HOST"] != "" {
		t.Fatalf("crawl fields: %+v", rec)
	}
	if !rec.LastCrawled.Equal(policyAt(10)) || !rec.UpdatedAt.Equal(policyAt(10)) {
		t.Fatalf("timestamps: %+v", rec)
	}
	// Mutating the returned map must not leak into the store.
	rec.MSSP["PLAYERS"] = "999"
	if got := mustGetMUD(t, s, "market"); got.MSSP["players"] != "42" || got.MSSP["PLAYERS"] != "" {
		t.Fatalf("returned map aliases the store: %+v", got)
	}

	// Ordering: an older or equal crawl is rejected with the current record and
	// changes nothing on disk.
	for _, ts := range []time.Time{policyAt(4), policyAt(10)} {
		cur, ok, err := s.UpdateMSSP("market", map[string]string{"PLAYERS": "100"}, ts)
		if !ok || !errors.Is(err, ErrStaleUpdate) {
			t.Fatalf("crawl at %s: ok=%v err=%v", ts, ok, err)
		}
		wantPolicy(t, cur, 120, true, true, policyAt(0))
		if cur.PlayersOnline != 42 {
			t.Fatalf("stale crawl returned altered record: %+v", cur)
		}
		if got := mustGetMUD(t, s, "market"); got.PlayersOnline != 42 || !got.LastCrawled.Equal(policyAt(10)) {
			t.Fatalf("stale crawl at %s mutated store: %+v", ts, got)
		}
	}

	// Invalid player counts parse as 0.
	if rec, ok, err := s.UpdateMSSP("market", map[string]string{"PLAYERS": "many"}, policyAt(11)); err != nil || !ok || rec.PlayersOnline != 0 {
		t.Fatalf("invalid PLAYERS: %+v %v", rec, err)
	}

	// The update is flushed to disk.
	reloaded, err := OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got := mustGetMUD(t, reloaded, "market")
	wantPolicy(t, got, 120, true, true, policyAt(0))
	if got.PlayersOnline != 0 || !got.LastCrawled.Equal(policyAt(11)) {
		t.Fatalf("not persisted: %+v", got)
	}

	// Deleted listings are never resurrected by a crawl.
	if _, err := s.DeleteMUD("market"); err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := s.UpdateMSSP("market", map[string]string{"PLAYERS": "5"}, policyAt(12)); ok || err != nil || rec.Slug != "" {
		t.Fatalf("crawl after delete: %+v %v", rec, err)
	}
	if _, ok, _ := s.GetMUD("market"); ok {
		t.Fatal("UpdateMSSP resurrected a deleted listing")
	}
}

// Concurrent verifications and crawl write-backs, in any interleaving, leave
// the policy of the newest verification and the crawl of the newest crawl.
func TestUpsertMUDConcurrentVerifyAndCrawl(t *testing.T) {
	s, _ := openPolicyStore(t)
	if err := s.UpsertMUD(listedMarket()); err != nil {
		t.Fatal(err)
	}
	const n = 8
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			verify := listedMarket()
			verify.MinDelaySec, verify.StopStreams = i, []string{fmt.Sprintf("s%d", i)}
			verify.PolicyCheckedAt, verify.UpdatedAt = policyAt(20+i), policyAt(20+i)
			verify.MSSP, verify.PlayersOnline, verify.LastCrawled = nil, 0, time.Time{}
			if err := s.UpsertMUD(verify); err != nil {
				t.Errorf("verify %d: %v", i, err)
			}
		}(i)
		go func(i int) {
			defer wg.Done()
			crawl := listedMarket() // snapshot taken at t=0
			crawl.PlayersOnline, crawl.LastCrawled = i*10, policyAt(40+i)
			crawl.UpdatedAt = policyAt(40 + i)
			if err := s.UpsertMUD(crawl); err != nil {
				t.Errorf("crawl %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	// One more pre-verification snapshot finishes after everything else.
	final := listedMarket()
	final.PlayersOnline, final.LastCrawled, final.UpdatedAt = 99, policyAt(60), policyAt(60)
	if err := s.UpsertMUD(final); err != nil {
		t.Fatal(err)
	}
	got := mustGetMUD(t, s, "market")
	wantPolicy(t, got, n-1, true, false, policyAt(20+n-1))
	if got.StopStreams[0] != fmt.Sprintf("s%d", n-1) {
		t.Fatalf("stop list = %v", got.StopStreams)
	}
	if got.PlayersOnline != 99 || !got.LastCrawled.Equal(policyAt(60)) {
		t.Fatalf("crawl fields: %+v", got)
	}
	if !got.UpdatedAt.Equal(policyAt(60)) {
		t.Fatalf("UpdatedAt = %s", got.UpdatedAt)
	}
}
