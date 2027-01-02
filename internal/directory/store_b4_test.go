package directory

import "testing"

// B4 regression: a directory listing's order is name, then slug. An MSSP
// player count — however large, and however it got there — never promotes a
// listing, and no filter combination surfaces a pending or hidden record.
func TestListMUDsOrderIgnoresPlayerCounts(t *testing.T) {
	s, _ := openPolicyStore(t)
	for _, rec := range []MUDRecord{
		{Slug: "zulu", Domain: "zulu.example", Name: "Zulu", Verified: true, SupportsMUDcast: true, PlayersOnline: 9999, MSSP: map[string]string{"PLAYERS": "9999"}, LastCrawled: policyAt(0), UpdatedAt: policyAt(0)},
		{Slug: "alpha", Domain: "alpha.example", Name: "Alpha", Verified: true, SupportsMUDcast: true, UpdatedAt: policyAt(0)},
		{Slug: "beta", Domain: "beta.example", Name: "Beta", Verified: true, SupportsMUDcast: true, PlayersOnline: 50, LastCrawled: policyAt(0), UpdatedAt: policyAt(0)},
		// Same display name as Alpha: slug breaks the tie, not players.
		{Slug: "alpha2", Domain: "alpha2.example", Name: "Alpha", Verified: true, SupportsMUDcast: true, PlayersOnline: 500, LastCrawled: policyAt(0), UpdatedAt: policyAt(0)},
	} {
		if err := s.UpsertMUD(rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, slug := range []string{"zulu", "alpha", "beta", "alpha2"} {
		if _, err := s.ReviewMUD(slug, StatusListed, "tester", policyAt(1)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"alpha", "alpha2", "beta", "zulu"}
	assertOrder := func(filter MUDFilter, stage string) {
		t.Helper()
		list, err := s.ListMUDs(filter)
		if err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		if len(list) != len(want) {
			t.Fatalf("%s: got %d records %+v", stage, len(list), list)
		}
		for i, slug := range want {
			if list[i].Slug != slug {
				t.Fatalf("%s: order[%d] = %q, want %q (full order %v)", stage, i, list[i].Slug, slug, slugsOf(list))
			}
		}
	}
	assertOrder(MUDFilter{}, "public order")

	// Inflating a crawl count after the fact changes no order either.
	if _, ok, err := s.UpdateMSSP("zulu", map[string]string{"PLAYERS": "1000000"}, policyAt(2)); err != nil || !ok {
		t.Fatalf("inflate zulu crawl: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.UpdateMSSP("alpha", map[string]string{"PLAYERS": "0"}, policyAt(2)); err != nil || !ok {
		t.Fatalf("crawl alpha: ok=%v err=%v", ok, err)
	}
	assertOrder(MUDFilter{}, "public order after crawl inflation")
	assertOrder(MUDFilter{VerifiedOnly: true}, "verified-only order")
}

func slugsOf(list []MUDRecord) []string {
	out := make([]string, len(list))
	for i, rec := range list {
		out[i] = rec.Slug
	}
	return out
}

// B4 regression: pending and hidden records stay out of every public filter
// combination — verification flags and free-text query included — and a
// crawl cannot make a pending record public or move it up the order.
func TestListMUDsFiltersNeverSurfaceUnlisted(t *testing.T) {
	s, _ := openPolicyStore(t)
	seed := func(slug, name string) {
		t.Helper()
		rec := MUDRecord{
			Slug: slug, Domain: slug + ".example", Name: name,
			Verified: true, SupportsMUDcast: true,
			PlayersOnline: 100000, MSSP: map[string]string{"PLAYERS": "100000"},
			LastCrawled: policyAt(0), UpdatedAt: policyAt(0), PolicyCheckedAt: policyAt(0),
		}
		if err := s.UpsertMUD(rec); err != nil {
			t.Fatal(err)
		}
	}
	seed("listed", "Listed Game")
	seed("pending", "Pending Game")
	seed("hidden", "Hidden Game")
	if _, err := s.ReviewMUD("listed", StatusListed, "tester", policyAt(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewMUD("hidden", StatusHidden, "tester", policyAt(1)); err != nil {
		t.Fatal(err)
	}

	for _, filter := range []MUDFilter{
		{},
		{VerifiedOnly: true},
		{SupportsMUDcastOnly: true},
		{VerifiedOnly: true, SupportsMUDcastOnly: true},
		{Query: "pending"},
		{Query: "hidden"},
		{Query: "game"},
		{VerifiedOnly: true, Query: "pending.example"},
	} {
		list, err := s.ListMUDs(filter)
		if err != nil {
			t.Fatalf("filter %+v: %v", filter, err)
		}
		for _, rec := range list {
			if rec.Status != StatusListed {
				t.Fatalf("filter %+v surfaced %q with status %q", filter, rec.Slug, rec.Status)
			}
		}
	}

	// A fresh crawl for the pending record updates facts only: it stays
	// pending, stays out of the public list, and its inflated count ranks
	// nothing.
	if crawled, ok, err := s.UpdateMSSP("pending", map[string]string{"PLAYERS": "999999"}, policyAt(3)); err != nil || !ok || crawled.Status != StatusPending {
		t.Fatalf("crawl pending: %+v ok=%v err=%v", crawled, ok, err)
	}
	if list, _ := s.ListMUDs(MUDFilter{}); len(list) != 1 || list[0].Slug != "listed" {
		t.Fatalf("public list after pending crawl: %+v", list)
	}
	// The full (operator) listing orders by name too, pending first-hop
	// name included: Hidden, Listed, Pending.
	all, _ := s.ListMUDs(MUDFilter{IncludeUnlisted: true})
	if got := slugsOf(all); len(got) != 3 || got[0] != "hidden" || got[1] != "listed" || got[2] != "pending" {
		t.Fatalf("full listing order: %v", got)
	}
}
