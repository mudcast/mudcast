package directory

import (
	"testing"
	"time"
)

// Ranking and freshness regression tests for the approved directory rules
// (docs/LAUNCH-DECISIONS.md): verified games streaming now first, then
// recently streamed, then alphabetical; daily declaration checks flag
// human review after three consecutive failures and never delist. All
// data is synthetic and offline.

func seedListed(t *testing.T, s *FileStore, slug, name string, verified bool) MUDRecord {
	t.Helper()
	rec := MUDRecord{
		Slug: slug, Domain: slug + ".example", Name: name,
		Verified: verified, SupportsMUDcast: verified,
		MinDelaySec: 90, StopStreams: []string{"stop-me"},
		PolicyCheckedAt: policyAt(0), UpdatedAt: policyAt(0),
	}
	if err := s.UpsertMUD(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewMUD(slug, StatusListed, "tester", policyAt(1)); err != nil {
		t.Fatal(err)
	}
	stored, ok, err := s.GetMUD(slug)
	if err != nil || !ok {
		t.Fatalf("seeded %q: ok=%v err=%v", slug, ok, err)
	}
	return stored
}

func TestRecordBroadcastMonotonicAndNeverCreates(t *testing.T) {
	s, _ := openPolicyStore(t)

	// Activity for an unknown slug creates nothing: a broadcast alone must
	// never file a listing.
	if _, found, err := s.RecordBroadcast("ghost", policyAt(5)); err != nil || found {
		t.Fatalf("RecordBroadcast(ghost): found=%v err=%v", found, err)
	}
	if _, ok, err := s.GetMUD("ghost"); err != nil || ok {
		t.Fatalf("ghost record exists after activity: ok=%v err=%v", ok, err)
	}

	seedListed(t, s, "game", "Game", true)
	rec, found, err := s.RecordBroadcast("game", policyAt(10))
	if err != nil || !found || !rec.LastBroadcastAt.Equal(policyAt(10)) || rec.Status != StatusListed {
		t.Fatalf("RecordBroadcast: %+v found=%v err=%v", rec, found, err)
	}
	// An older report never rewinds the activity time.
	rec, found, err = s.RecordBroadcast("GAME", policyAt(4))
	if err != nil || !found || !rec.LastBroadcastAt.Equal(policyAt(10)) {
		t.Fatalf("older RecordBroadcast rewound activity: %+v found=%v err=%v", rec, found, err)
	}
	rec, _, err = s.RecordBroadcast("game", policyAt(20))
	if err != nil || !rec.LastBroadcastAt.Equal(policyAt(20)) {
		t.Fatalf("newer RecordBroadcast: %+v err=%v", rec, err)
	}
}

func TestRecordDeclarationResultFlagsAtThreeAndNeverDelists(t *testing.T) {
	s, _ := openPolicyStore(t)
	seedListed(t, s, "game", "Game", true)

	fail := func(at time.Time) MUDRecord {
		t.Helper()
		rec, found, err := s.RecordDeclarationResult("game", false, at)
		if err != nil || !found {
			t.Fatalf("RecordDeclarationResult(fail): found=%v err=%v", found, err)
		}
		return rec
	}
	if rec := fail(policyAt(10)); rec.DeclarationFailures != 1 || rec.DeclarationNeedsReview {
		t.Fatalf("1 failure: %+v", rec)
	}
	if rec := fail(policyAt(11)); rec.DeclarationFailures != 2 || rec.DeclarationNeedsReview {
		t.Fatalf("2 failures: %+v", rec)
	}
	rec := fail(policyAt(12))
	if rec.DeclarationFailures != 3 || !rec.DeclarationNeedsReview {
		t.Fatalf("3 failures must flag review: %+v", rec)
	}
	// Flagged, not delisted: status, policy and ownership are untouched.
	if rec.Status != StatusListed || !rec.IsListed() {
		t.Fatalf("failed checks changed status: %+v", rec)
	}
	if rec.MinDelaySec != 90 || len(rec.StopStreams) != 1 || rec.Slug != "game" || rec.Domain != "game.example" {
		t.Fatalf("failed checks relaxed policy or ownership: %+v", rec)
	}
	if list, err := s.ListMUDs(MUDFilter{}); err != nil || len(list) != 1 {
		t.Fatalf("flagged listing left the public directory: %v err=%v", list, err)
	}

	// A human decision clears the flag but keeps the failure history, so a
	// still-broken declaration re-flags on its next failure.
	if _, err := s.ReviewMUD("game", StatusListed, "operator", policyAt(13)); err != nil {
		t.Fatal(err)
	}
	stored, _, _ := s.GetMUD("game")
	if stored.DeclarationNeedsReview || stored.DeclarationFailures != 3 {
		t.Fatalf("review must clear flag, keep count: %+v", stored)
	}
	if rec := fail(policyAt(14)); !rec.DeclarationNeedsReview || rec.DeclarationFailures != 4 {
		t.Fatalf("failure after review must re-flag: %+v", rec)
	}

	// Success resets the count and clears the flag.
	rec, found, err := s.RecordDeclarationResult("game", true, policyAt(15))
	if err != nil || !found || rec.DeclarationFailures != 0 || rec.DeclarationNeedsReview ||
		!rec.DeclarationCheckedAt.Equal(policyAt(15)) || rec.Status != StatusListed {
		t.Fatalf("success reset: %+v found=%v err=%v", rec, found, err)
	}

	// Unknown slug: no record is created by a check result.
	if _, found, err := s.RecordDeclarationResult("ghost", false, policyAt(16)); err != nil || found {
		t.Fatalf("RecordDeclarationResult(ghost): found=%v err=%v", found, err)
	}
	if _, ok, _ := s.GetMUD("ghost"); ok {
		t.Fatal("ghost record created by declaration result")
	}
}

func TestUpsertPreservesStoreOwnedActivityAndFreshness(t *testing.T) {
	s, _ := openPolicyStore(t)
	seedListed(t, s, "game", "Game", true)
	if _, _, err := s.RecordBroadcast("game", policyAt(10)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, _, err := s.RecordDeclarationResult("game", false, policyAt(11+i)); err != nil {
			t.Fatal(err)
		}
	}

	// A caller snapshot from before those facts — fresh PolicyCheckedAt so
	// it takes the policy path — must not rewind activity or clear the flag.
	stale, _, _ := s.GetMUD("game")
	stale.LastBroadcastAt = time.Time{}
	stale.DeclarationCheckedAt = time.Time{}
	stale.DeclarationFailures = 0
	stale.DeclarationNeedsReview = false
	stale.MinDelaySec = 120
	stale.PolicyCheckedAt = policyAt(30)
	stale.UpdatedAt = policyAt(30)
	if err := s.UpsertMUD(stale); err != nil {
		t.Fatal(err)
	}
	stored, _, _ := s.GetMUD("game")
	if !stored.LastBroadcastAt.Equal(policyAt(10)) {
		t.Fatalf("upsert rewound LastBroadcastAt: %+v", stored)
	}
	if stored.DeclarationFailures != 3 || !stored.DeclarationNeedsReview ||
		!stored.DeclarationCheckedAt.Equal(policyAt(13)) {
		t.Fatalf("upsert cleared freshness state: %+v", stored)
	}
	if stored.MinDelaySec != 120 {
		t.Fatalf("fresh policy write must still apply: %+v", stored)
	}
}

// A declaration result stamped before the stored check is stale: a slow
// sweep finishing after a newer result landed must neither rewind
// DeclarationCheckedAt nor touch the failure count or review flag.
// Results stamped at exactly the stored check time still apply.
func TestRecordDeclarationResultStaleStampIgnored(t *testing.T) {
	s, _ := openPolicyStore(t)
	seedListed(t, s, "game", "Game", true)

	if _, _, err := s.RecordDeclarationResult("game", true, policyAt(50)); err != nil {
		t.Fatal(err)
	}
	rec, found, err := s.RecordDeclarationResult("game", false, policyAt(10))
	if err != nil || !found || rec.DeclarationFailures != 0 || !rec.DeclarationCheckedAt.Equal(policyAt(50)) {
		t.Fatalf("older failure after newer success applied: %+v found=%v err=%v", rec, found, err)
	}

	for i := 0; i < 3; i++ {
		if _, _, err := s.RecordDeclarationResult("game", false, policyAt(60)); err != nil {
			t.Fatal(err)
		}
	}
	rec, _, err = s.RecordDeclarationResult("game", true, policyAt(55))
	if err != nil || rec.DeclarationFailures != 3 || !rec.DeclarationNeedsReview ||
		!rec.DeclarationCheckedAt.Equal(policyAt(60)) {
		t.Fatalf("older success after newer failures applied: %+v err=%v", rec, err)
	}
	if got := mustGetMUD(t, s, "game"); got.DeclarationFailures != 3 || !got.DeclarationNeedsReview {
		t.Fatalf("stale results mutated the stored record: %+v", got)
	}
}

func TestDeclarationCheckDueEligibility(t *testing.T) {
	now := policyAt(100)
	due := MUDRecord{Status: StatusListed, Verified: true, Domain: "game.example"}
	if !due.DeclarationCheckDue(now) {
		t.Fatal("listed+verified never-checked must be due")
	}
	recent := due
	recent.DeclarationCheckedAt = now.Add(-time.Hour)
	if recent.DeclarationCheckDue(now) {
		t.Fatal("checked an hour ago must not be due")
	}
	old := due
	old.DeclarationCheckedAt = now.Add(-DeclarationCheckInterval)
	if !old.DeclarationCheckDue(now) {
		t.Fatal("checked exactly one interval ago must be due")
	}
	for name, rec := range map[string]MUDRecord{
		"pending":    {Status: StatusPending, Verified: true, Domain: "g.example"},
		"hidden":     {Status: StatusHidden, Verified: true, Domain: "g.example"},
		"unverified": {Status: StatusListed, Verified: false, Domain: "g.example"},
		"no domain":  {Status: StatusListed, Verified: true},
		"empty stat": {Status: "", Verified: true, Domain: "g.example"},
	} {
		if rec.DeclarationCheckDue(now) {
			t.Fatalf("%s record must never be due", name)
		}
	}
}

func TestRankForDisplayLiveRecentThenName(t *testing.T) {
	at := func(sec int) time.Time { return policyAt(sec) }
	recs := []MUDRecord{
		{Slug: "never-b", Name: "Beta Never", Verified: true, PlayersOnline: 100000},
		{Slug: "recent-old", Name: "Recent Old", Verified: true, LastBroadcastAt: at(10)},
		{Slug: "live-old", Name: "Live Old", Verified: true, LastBroadcastAt: at(5)},
		{Slug: "unverified", Name: "AAA Unverified", Verified: false, LastBroadcastAt: at(1000)},
		{Slug: "live-new", Name: "Live New", Verified: true},
		{Slug: "never-a", Name: "Alpha Never", Verified: true},
		{Slug: "recent-new", Name: "Recent New", Verified: true, LastBroadcastAt: at(50)},
		{Slug: "live-unknown", Name: "Live Unknown", Verified: true},
		// Same live start as live-new; recorded activity breaks the tie even
		// though its name sorts later.
		{Slug: "live-tied", Name: "ZZZ Live Tied", Verified: true, LastBroadcastAt: at(60)},
	}
	liveSince := map[string]time.Time{
		"live-old":     at(20),
		"live-new":     at(30),
		"live-tied":    at(30),
		"live-unknown": {},
		"unverified":   at(999), // a live claim on an unverified listing counts for nothing
	}
	got := RankForDisplay(recs, liveSince)
	want := []string{
		"live-tied",    // live start tie won on most recent recorded activity
		"live-new",     // same live start, no recorded activity
		"live-old",     // earlier live start
		"live-unknown", // live, start unknown: last in the live group
		"recent-new",   // most recently streamed before now
		"recent-old",
		"unverified", // unverified: alphabetical tier despite times and players
		"never-a",
		"never-b", // 100000 players never promote
	}
	if gotSlugs := slugsOf(got); len(gotSlugs) != len(want) {
		t.Fatalf("ranked %v, want %v", gotSlugs, want)
	} else {
		for i, slug := range want {
			if gotSlugs[i] != slug {
				t.Fatalf("ranked order %v, want %v", gotSlugs, want)
			}
		}
	}
}
