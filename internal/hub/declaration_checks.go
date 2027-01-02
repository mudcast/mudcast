package hub

import (
	"context"
	"strings"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
)

// RunDeclarationChecks performs one sweep of the daily well-known
// declaration rechecks for approved listings (docs/LAUNCH-DECISIONS.md:
// "Check approved, opted-in declarations daily. Three consecutive
// failures trigger human review before delisting."). Eligibility and
// due-ness are the store's DeclarationCheckDue rule: listed, verified,
// with a domain, and not successfully or unsuccessfully checked within
// the last DeclarationCheckInterval.
//
// A successful check refreshes the record's facts and policy from the
// fetched document exactly as an explicit verification does (status is
// preserved by the store) and enforces any tightened policy on live
// streams. A failed check — fetch error, invalid document, slug mismatch
// or a rejected store write — records only the failure: it never relaxes
// stored policy, never hides the listing and never revokes its slug. At
// directory.DeclarationFailureLimit consecutive failures the record is
// flagged DeclarationNeedsReview for a human; delisting stays an explicit
// operator ReviewMUD decision.
//
// It returns how many due listings were checked and how many newly
// crossed into the flagged state during this sweep. Network fetches run
// through the same validating fetcher as admissions and explicit
// verification; no player login is ever automated. Cancellation stops the
// sweep between listings.
func (h *Hub) RunDeclarationChecks(ctx context.Context) (checked, newlyFlagged int, err error) {
	if h.directory == nil {
		return 0, 0, nil
	}
	now := h.nowFn().UTC()
	recs, err := h.directory.ListMUDs(directory.MUDFilter{IncludeUnlisted: true})
	if err != nil {
		return 0, 0, err
	}
	for _, rec := range recs {
		if ctx.Err() != nil {
			break
		}
		if !rec.DeclarationCheckDue(now) {
			continue
		}
		wasFlagged := rec.DeclarationNeedsReview
		ok := h.checkDeclaration(ctx, rec.Domain, rec.Slug)
		checked++
		stored, found, err := h.directory.RecordDeclarationResult(rec.Slug, ok, now)
		if err != nil {
			return checked, newlyFlagged, err
		}
		if found && stored.DeclarationNeedsReview && !wasFlagged {
			newlyFlagged++
		}
	}
	return checked, newlyFlagged, nil
}

// checkDeclaration fetches and applies one listing's declaration. It
// reports false for every failure mode without touching stored policy:
// the caller records the failure and the stored record stays as it was.
func (h *Hub) checkDeclaration(ctx context.Context, storedDomain, storedSlug string) bool {
	domain, err := attest.CanonicalDomain(storedDomain)
	if err != nil {
		return false
	}
	doc, err := h.fetchWellKnown(ctx, domain)
	if err != nil {
		return false
	}
	slug := wellKnownSlug(doc, domain)
	if slug == "" || !strings.EqualFold(slug, storedSlug) {
		// The declaration no longer describes this listing. Applying it
		// would move facts or policy to the wrong record, so the check
		// fails and a human reviews the listing.
		return false
	}
	_, refreshed, _, err := h.verifiedRecordFromDoc(slug, domain, doc)
	if err != nil {
		return false
	}
	if err := h.directory.UpsertMUD(refreshed); err != nil {
		return false
	}
	if stored, ok, err := h.directory.GetMUD(slug); err == nil && ok {
		refreshed = stored
	}
	h.enforceUpdatedPolicy(refreshed)
	return true
}
