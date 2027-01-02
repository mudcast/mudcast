package directory

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The lifecycle belongs to the operator: UpsertMUD files new records as
// pending whatever they claim and never moves an existing record's status,
// so the submission path cannot publish or republish. ReviewMUD is the only
// lever, and it changes nothing else about the record.
func TestListingLifecycleIsOperatorOwned(t *testing.T) {
	s, path := openPolicyStore(t)
	at := policyAt(0)

	// A new record is pending even when the caller claims to be listed.
	submitted := listedMarket()
	submitted.Status, submitted.ReviewedBy, submitted.ReviewedAt = StatusListed, "nobody", at
	if err := s.UpsertMUD(submitted); err != nil {
		t.Fatal(err)
	}
	rec := mustGetMUD(t, s, "market")
	if rec.Status != StatusPending || rec.ReviewedBy != "" || !rec.ReviewedAt.IsZero() || !rec.CreatedAt.Equal(at) {
		t.Fatalf("new record not filed pending: %+v", rec)
	}
	if pub, _ := s.ListMUDs(MUDFilter{}); len(pub) != 0 {
		t.Fatalf("pending record in the default listing: %+v", pub)
	}
	if all, _ := s.ListMUDs(MUDFilter{IncludeUnlisted: true}); len(all) != 1 {
		t.Fatalf("pending record missing from the full listing: %+v", all)
	}

	// Only listed/hidden are operator destinations; unknown slugs are 404s.
	for _, status := range []string{"", StatusPending, "approved", "LISTED"} {
		if _, err := s.ReviewMUD("market", status, "zach", at); !errors.Is(err, ErrInvalidStatus) {
			t.Errorf("ReviewMUD(status=%q): %v, want ErrInvalidStatus", status, err)
		}
	}
	for _, slug := range []string{"", "  ", "ghost"} {
		if _, err := s.ReviewMUD(slug, StatusListed, "zach", at); !errors.Is(err, ErrMUDNotFound) {
			t.Errorf("ReviewMUD(%q): %v, want ErrMUDNotFound", slug, err)
		}
	}
	if rec := mustGetMUD(t, s, "market"); rec.Status != StatusPending {
		t.Fatalf("refused review changed the record: %+v", rec)
	}

	// Listing publishes it and records who and when, changing nothing else.
	rec, err := s.ReviewMUD(" MARKET ", StatusListed, "  zach\u2028 ", policyAt(10))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != StatusListed || rec.ReviewedBy != "zach" || !rec.ReviewedAt.Equal(policyAt(10)) || rec.Slug != "market" {
		t.Fatalf("listed record: %+v", rec)
	}
	wantPolicy(t, rec, 0, false, false, policyAt(0))
	if !rec.UpdatedAt.Equal(policyAt(0)) || !rec.CreatedAt.Equal(at) || rec.PlayersOnline != 3 || !rec.LastCrawled.Equal(policyAt(0)) {
		t.Fatalf("review touched data fields: %+v", rec)
	}
	if pub, _ := s.ListMUDs(MUDFilter{}); len(pub) != 1 || pub[0].Status != StatusListed {
		t.Fatalf("listed record not public: %+v", pub)
	}

	// A refresh — verification, a crawl write-back — keeps the status and
	// reviewer even when the caller sends different ones.
	refresh := rec
	refresh.Status, refresh.ReviewedBy, refresh.ReviewedAt = StatusHidden, "attacker", policyAt(20)
	refresh.MinDelaySec, refresh.PolicyCheckedAt, refresh.UpdatedAt = 120, policyAt(20), policyAt(20)
	if err := s.UpsertMUD(refresh); err != nil {
		t.Fatal(err)
	}
	rec = mustGetMUD(t, s, "market")
	wantPolicy(t, rec, 120, false, false, policyAt(20))
	if rec.Status != StatusListed || rec.ReviewedBy != "zach" || !rec.ReviewedAt.Equal(policyAt(10)) {
		t.Fatalf("refresh moved the lifecycle: %+v", rec)
	}

	// Hiding withdraws it from the public listing; the full listing keeps it.
	if rec, err = s.ReviewMUD("market", StatusHidden, "zach", policyAt(30)); err != nil || rec.Status != StatusHidden {
		t.Fatalf("hide: %+v %v", rec, err)
	}
	if pub, _ := s.ListMUDs(MUDFilter{}); len(pub) != 0 {
		t.Fatalf("hidden record still public: %+v", pub)
	}
	if all, _ := s.ListMUDs(MUDFilter{IncludeUnlisted: true}); len(all) != 1 || all[0].Status != StatusHidden {
		t.Fatalf("hidden record missing from the full listing: %+v", all)
	}
	// ... and no later submission republishes it.
	republish := rec
	republish.Status, republish.PolicyCheckedAt, republish.UpdatedAt = StatusListed, policyAt(40), policyAt(40)
	if err := s.UpsertMUD(republish); err != nil {
		t.Fatal(err)
	}
	if rec = mustGetMUD(t, s, "market"); rec.Status != StatusHidden {
		t.Fatalf("hidden record republished by a write: %+v", rec)
	}
	// Re-listing is the operator's call alone.
	if rec, err = s.ReviewMUD("market", StatusListed, "zach", policyAt(50)); err != nil || rec.Status != StatusListed {
		t.Fatalf("re-list: %+v %v", rec, err)
	}

	// Everything survives a reload.
	reloaded, err := OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	rec = mustGetMUD(t, reloaded, "market")
	if rec.Status != StatusListed || rec.ReviewedBy != "zach" || !rec.ReviewedAt.Equal(policyAt(50)) || !rec.CreatedAt.Equal(at) {
		t.Fatalf("lifecycle not persisted: %+v", rec)
	}
	wantPolicy(t, rec, 120, false, false, policyAt(40))
}

// A hidden listing keeps its slug bound to its domain and its domain bound
// to its slug, exactly like a listed one, so the domain cannot be re-listed
// under another slug and the slug cannot be taken over.
func TestHiddenListingKeepsOwnership(t *testing.T) {
	s, _ := openPolicyStore(t)
	rec := listedMarket()
	rec.MinDelaySec, rec.StopStreams, rec.ClientStreamsDisabled = 90, []string{"s1"}, true
	if err := s.UpsertMUD(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewMUD("market", StatusHidden, "zach", policyAt(1)); err != nil {
		t.Fatal(err)
	}
	takeover := rec
	takeover.Domain, takeover.Name = "evil.example", "Evil"
	if err := s.UpsertMUD(takeover); !errors.Is(err, ErrSlugOwned) {
		t.Fatalf("hidden slug taken over: %v", err)
	}
	second := MUDRecord{Slug: "other", Domain: "market.example", Name: "Other"}
	if err := s.UpsertMUD(second); !errors.Is(err, ErrDomainBound) {
		t.Fatalf("hidden domain re-listed under another slug: %v", err)
	}
	// The domain's own refresh is still accepted and keeps the policy.
	refresh := rec
	refresh.PolicyCheckedAt, refresh.UpdatedAt = policyAt(2), policyAt(2)
	if err := s.UpsertMUD(refresh); err != nil {
		t.Fatal(err)
	}
	got := mustGetMUD(t, s, "market")
	wantPolicy(t, got, 90, true, true, policyAt(2))
	if got.Status != StatusHidden {
		t.Fatalf("refresh republished: %+v", got)
	}
	// A crawl after hiding updates crawl fields only.
	if crawled, ok, err := s.UpdateMSSP("market", map[string]string{"PLAYERS": "7"}, policyAt(3)); err != nil || !ok || crawled.Status != StatusHidden {
		t.Fatalf("UpdateMSSP after hide: %+v %v", crawled, err)
	}
}

// Records written before the lifecycle existed carry no status. They load
// as pending — never public until reviewed — and an explicit listed or
// hidden survives; any other value reads as pending too.
func TestLegacyRecordsLoadAsPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.json")
	legacy := `{
  "version": 1,
  "muds": {
    "legacy": {"slug": "legacy", "name": "Legacy", "domain": "legacy.example", "verified": true, "updated_at": "2026-12-01T00:00:00Z"},
    "kept": {"slug": "kept", "name": "Kept", "domain": "kept.example", "status": "listed", "reviewed_by": "zach", "reviewed_at": "2026-12-02T00:00:00Z", "updated_at": "2026-12-02T00:00:00Z"},
    "gone": {"slug": "gone", "name": "Gone", "status": "hidden", "updated_at": "2026-12-03T00:00:00Z"},
    "odd": {"slug": "odd", "name": "Odd", "status": "approved", "updated_at": "2026-12-04T00:00:00Z"}
  },
  "clips": {}
}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for slug, want := range map[string]string{
		"legacy": StatusPending, "kept": StatusListed, "gone": StatusHidden, "odd": StatusPending,
	} {
		if got := mustGetMUD(t, s, slug).Status; got != want {
			t.Errorf("%s status = %q, want %q", slug, got, want)
		}
	}
	pub, _ := s.ListMUDs(MUDFilter{})
	if len(pub) != 1 || pub[0].Slug != "kept" {
		t.Fatalf("legacy records public after load: %+v", pub)
	}
	if kept := mustGetMUD(t, s, "kept"); kept.ReviewedBy != "zach" || kept.ReviewedAt.IsZero() {
		t.Fatalf("listed record lost its review on load: %+v", kept)
	}
	// A legacy refresh keeps the record pending and stamps its creation time
	// as the first write after the upgrade.
	if err := s.UpsertMUD(MUDRecord{Slug: "legacy", Domain: "legacy.example", Name: "Legacy", Verified: true, UpdatedAt: policyAt(5)}); err != nil {
		t.Fatal(err)
	}
	if got := mustGetMUD(t, s, "legacy"); got.Status != StatusPending || got.CreatedAt.IsZero() {
		t.Fatalf("legacy refresh: %+v", got)
	}
	// The normalised statuses are what gets flushed back.
	flushed, err := OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGetMUD(t, flushed, "odd").Status; got != StatusPending {
		t.Fatalf("odd status not normalised on flush: %+v", got)
	}
}

// The reviewer is an operator label, not a credential: one line of
// printable text, at most 64 runes, defaulting to "operator".
func TestReviewerIsSanitised(t *testing.T) {
	s, _ := openPolicyStore(t)
	if err := s.UpsertMUD(MUDRecord{Slug: "m", Name: "M", UpdatedAt: policyAt(0)}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ in, want string }{
		{"", "operator"}, {"   ", "operator"}, {"zach", "zach"}, {"  Grace\u0085Hopper  ", "Grace Hopper"},
		{"a\nb\r\nc", "a b c"}, {strings.Repeat("x", 100), strings.Repeat("x", 64)}, {strings.Repeat("é", 70), strings.Repeat("é", 64)},
	} {
		rec, err := s.ReviewMUD("m", StatusListed, tc.in, policyAt(1))
		if err != nil || rec.ReviewedBy != tc.want {
			t.Errorf("ReviewMUD(by=%q): by=%q err=%v, want %q", tc.in, rec.ReviewedBy, err, tc.want)
		}
	}
	// A zero time stamps now, in UTC.
	before := time.Now().UTC().Add(-time.Second)
	if rec, err := s.ReviewMUD("m", StatusHidden, "zach", time.Time{}); err != nil || rec.ReviewedAt.Location() != time.UTC || rec.ReviewedAt.Before(before) {
		t.Fatalf("zero review time: %+v %v", rec.ReviewedAt, err)
	}
}
