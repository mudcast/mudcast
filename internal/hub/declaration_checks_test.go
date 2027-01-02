package hub

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
)

// Daily declaration checks (docs/LAUNCH-DECISIONS.md): only approved
// listings are rechecked, a success refreshes policy, and three
// consecutive failures flag the listing for human review — listing state
// is never changed by a check. Offline: the fetcher is a synthetic fake
// and the clock is fake; no live polls.

const (
	declModeError = iota
	declModeWrongSlug
	declModeGood
)

func TestRunDeclarationChecksFlagsAfterThreeFailuresNeverDelists(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	store, err := directory.OpenFileStore(filepath.Join(t.TempDir(), "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	seed := func(slug string, verified bool, status string) {
		t.Helper()
		rec := directory.MUDRecord{
			Slug: slug, Domain: slug + ".example", Name: slug,
			Verified: verified, SupportsMUDcast: verified,
			MinDelaySec: 90, StopStreams: []string{"s1"},
			PolicyCheckedAt: t0, UpdatedAt: t0,
		}
		if err := store.UpsertMUD(rec); err != nil {
			t.Fatal(err)
		}
		if status != "" {
			if _, err := store.ReviewMUD(slug, status, "tester", t0); err != nil {
				t.Fatal(err)
			}
		}
	}
	seed("checkme", true, directory.StatusListed)
	seed("pendingone", true, "")
	seed("hiddenone", true, directory.StatusHidden)
	seed("plain", false, directory.StatusListed)

	var mode atomic.Int32
	var mu sync.Mutex
	var fetched []string
	h := New(Config{
		Now:       clk.Now,
		Directory: store,
		WellKnownFetcher: func(_ context.Context, domain string) (*attest.WellKnownDoc, error) {
			mu.Lock()
			fetched = append(fetched, domain)
			mu.Unlock()
			switch mode.Load() {
			case declModeWrongSlug:
				return &attest.WellKnownDoc{Spec: attest.WellKnownSpec, Slug: "someoneelse", Name: "Other"}, nil
			case declModeGood:
				return &attest.WellKnownDoc{
					Spec: attest.WellKnownSpec, Slug: "checkme", Name: "Check Me",
					Policy: attest.PolicyInfo{MinDelaySec: 120, AllowClientStreams: true},
				}, nil
			default:
				return nil, errors.New("synthetic fetch failure")
			}
		},
	})
	ctx := context.Background()
	sweep := func(wantChecked, wantFlagged int, stage string) {
		t.Helper()
		checked, newlyFlagged, err := h.RunDeclarationChecks(ctx)
		if err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		if checked != wantChecked || newlyFlagged != wantFlagged {
			t.Fatalf("%s: checked=%d flagged=%d, want %d/%d", stage, checked, newlyFlagged, wantChecked, wantFlagged)
		}
	}
	stored := func(stage string) directory.MUDRecord {
		t.Helper()
		rec, ok, err := store.GetMUD("checkme")
		if err != nil || !ok {
			t.Fatalf("%s: GetMUD ok=%v err=%v", stage, ok, err)
		}
		return rec
	}

	// Day 1: fetch error. One failure, not flagged, policy untouched.
	sweep(1, 0, "day1 error")
	if rec := stored("day1"); rec.DeclarationFailures != 1 || rec.DeclarationNeedsReview ||
		rec.Status != directory.StatusListed || rec.MinDelaySec != 90 {
		t.Fatalf("day1: %+v", rec)
	}
	// Same day again: not due (checked less than a day ago).
	sweep(0, 0, "day1 repeat")

	// Day 2: the declaration now names a different slug — a failure that
	// must not be applied to this listing.
	clk.Advance(24 * time.Hour)
	mode.Store(declModeWrongSlug)
	sweep(1, 0, "day2 wrong slug")
	if rec := stored("day2"); rec.DeclarationFailures != 2 || rec.MinDelaySec != 90 || rec.Name != "checkme" {
		t.Fatalf("day2: %+v", rec)
	}

	// Day 3: third consecutive failure flags human review. The listing
	// stays listed with its policy intact — checks never delist.
	clk.Advance(24 * time.Hour)
	mode.Store(declModeError)
	sweep(1, 1, "day3 third failure")
	if rec := stored("day3"); rec.DeclarationFailures != 3 || !rec.DeclarationNeedsReview ||
		rec.Status != directory.StatusListed || rec.MinDelaySec != 90 || len(rec.StopStreams) != 1 {
		t.Fatalf("day3: %+v", rec)
	}

	// Day 4: still failing; already flagged, so no new flag is reported.
	clk.Advance(24 * time.Hour)
	sweep(1, 0, "day4 still failing")
	if rec := stored("day4"); rec.DeclarationFailures != 4 || !rec.DeclarationNeedsReview ||
		rec.Status != directory.StatusListed {
		t.Fatalf("day4: %+v", rec)
	}

	// Day 5: declaration healthy again with tightened policy. Success
	// resets the count, clears the flag and applies the new policy.
	clk.Advance(24 * time.Hour)
	mode.Store(declModeGood)
	sweep(1, 0, "day5 recovery")
	if rec := stored("day5"); rec.DeclarationFailures != 0 || rec.DeclarationNeedsReview ||
		rec.MinDelaySec != 120 || rec.Status != directory.StatusListed {
		t.Fatalf("day5: %+v", rec)
	}

	// Only the approved, verified listing was ever fetched.
	mu.Lock()
	fetchedCopy := append([]string(nil), fetched...)
	mu.Unlock()
	for _, domain := range fetchedCopy {
		if domain != "checkme.example" {
			t.Fatalf("fetched ineligible domain %q (all fetches %v)", domain, fetchedCopy)
		}
	}
	if len(fetchedCopy) == 0 {
		t.Fatal("no fetches recorded")
	}

	// An explicit successful verification also resets the failure state.
	for i := 0; i < 3; i++ {
		if _, _, err := store.RecordDeclarationResult("checkme", false, clk.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if rec := stored("pre-verify"); !rec.DeclarationNeedsReview {
		t.Fatalf("pre-verify setup not flagged: %+v", rec)
	}
	clk.Advance(time.Hour)
	if w := serveAdmission(h, http.MethodPost, "/v1/muds/verify", `{"domain":"checkme.example"}`, "192.0.2.2:1"); w.Code != http.StatusOK {
		t.Fatalf("explicit verify: %d %s", w.Code, w.Body)
	}
	if rec := stored("post-verify"); rec.DeclarationFailures != 0 || rec.DeclarationNeedsReview ||
		rec.Status != directory.StatusListed || !strings.EqualFold(rec.Name, "Check Me") {
		t.Fatalf("post-verify: %+v", rec)
	}
}

func TestRunDeclarationChecksWithoutDirectory(t *testing.T) {
	h := New(Config{})
	checked, flagged, err := h.RunDeclarationChecks(context.Background())
	if err != nil || checked != 0 || flagged != 0 {
		t.Fatalf("no-directory sweep: checked=%d flagged=%d err=%v", checked, flagged, err)
	}
}
