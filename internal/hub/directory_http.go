package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
)

// publicMUDRecord strips the operator identity from a record before it
// reaches a public surface. The decision itself stays visible (status and
// reviewed_at) so a listing's state is honest without naming the reviewer.
func publicMUDRecord(rec directory.MUDRecord) directory.MUDRecord {
	rec.ReviewedBy = ""
	return rec
}

// handleListMUDs serves the public directory: listed records only. The
// zero-value filter excludes pending and hidden listings (see
// directory.MUDFilter), so an unreviewed submission or an operator removal
// can never appear here whatever this handler is passed.
func (h *Hub) handleListMUDs(w http.ResponseWriter, r *http.Request) {
	// Listing state changes with every review; no shared cache may hold it.
	w.Header().Set("Cache-Control", "no-store")
	if h.directory == nil {
		writeJSON(w, http.StatusOK, []directory.MUDRecord{})
		return
	}

	q := r.URL.Query()
	filter := directory.MUDFilter{
		VerifiedOnly:        parseQueryBool(q.Get("verified")),
		SupportsMUDcastOnly: parseQueryBool(q.Get("supports_mudcast")),
		Query:               q.Get("q"),
	}

	list, err := h.directory.ListMUDs(filter)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "directory_error", err.Error(), true)
		return
	}
	if list == nil {
		list = []directory.MUDRecord{}
	}
	for i := range list {
		list[i] = publicMUDRecord(list[i])
	}
	// Approved display order (docs/LAUNCH-DECISIONS.md): verified games
	// streaming now first, then recently streamed, then alphabetical.
	// Live activity comes from published stream state only; recorded
	// broadcast activity lives on the records themselves. Player counts
	// never rank (directory.RankForDisplay).
	list = directory.RankForDisplay(list, h.liveMudSince())
	writeJSON(w, http.StatusOK, list)
}

// liveMudSince returns, per lowercased slug, the hub-clock start of the
// latest currently-live verified broadcast, from the same published state
// GET /v1/streams serves. Only state "live" counts as streaming now: a
// reconnecting stream is kept in the recent tier by its recorded activity,
// mirroring the web directory. The slug is the hub-attributed one (an
// attested stream's meta.MUD is overwritten with the well-known slug), and
// the verified_mud capability is hub-set, so a typed game name or a
// self-asserted claim can never enter this map.
func (h *Hub) liveMudSince() map[string]time.Time {
	out := make(map[string]time.Time)
	for _, s := range h.Streams() {
		if s.State != StateLive || !s.Capabilities.VerifiedMUD {
			continue
		}
		slug := strings.ToLower(strings.TrimSpace(s.MUD))
		if slug == "" {
			continue
		}
		if prev, ok := out[slug]; !ok || s.StartedAt.After(prev) {
			out[slug] = s.StartedAt
		}
	}
	return out
}

// handleVerifyMUD refreshes a listing from the MUD's own well-known document
// and files it if new. It never publishes: the store enters new records as
// pending and keeps an existing record's status across the refresh, so a
// listed MUD stays listed, a hidden MUD stays hidden and a submission stays
// out of every public surface until an operator lists it through the
// operator socket. The response carries the resulting status so the
// submitter can see which state their listing is in.
func (h *Hub) handleVerifyMUD(w http.ResponseWriter, r *http.Request) {
	// Every response, including errors, reflects moderation state or policy
	// that changes without notice; nothing here may be cached.
	w.Header().Set("Cache-Control", "no-store")
	if !isSameOriginOrEmpty(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "cross-origin verification request rejected", false)
		return
	}
	if ok, retry := h.allowPairingRateRetry(r); !ok {
		writeRateLimitedError(w, "rate_limited", "too many verification requests", retry)
		return
	}
	if h.directory == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "directory_unavailable", "directory store is not configured", false)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPairingBodyBytes)
	defer r.Body.Close()

	var req struct {
		Domain string `json:"domain"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "bad_json", "invalid verify request JSON body", false)
		return
	}

	domain, err := attest.CanonicalDomain(req.Domain)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_domain", "a public DNS domain name is required", false)
		return
	}

	// Explicit verification must observe new policy, including emergency stops.
	seq := h.beginVerify(domain)
	doc, err := h.fetchWellKnown(r.Context(), domain)
	if err != nil {
		// Network errors are not echoed: they would let callers probe the hub's network.
		writeJSONError(w, http.StatusBadRequest, "verification_failed", "could not fetch a valid "+attest.WellKnownPath, false)
		return
	}

	slug := wellKnownSlug(doc, domain)
	if slug == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_wellknown", "well-known document has a missing or invalid slug", false)
		return
	}

	// Read, store and enforce as one step with respect to hello admission.
	g := &h.pairing.policy
	g.mu.Lock()
	unlock := sync.OnceFunc(g.mu.Unlock)
	defer unlock()
	if g.applied[domain] > seq {
		unlock()
		writeJSONError(w, http.StatusConflict, "superseded", "a newer verification of this domain was applied", true)
		return
	}

	prev, rec, found, err := h.verifiedRecordFromDoc(slug, domain, doc)
	if err != nil {
		unlock()
		writeJSONError(w, http.StatusInternalServerError, "directory_error", err.Error(), true)
		return
	}

	// UpsertMUD enforces ownership atomically, so concurrent claims cannot race.
	if err := h.directory.UpsertMUD(rec); err != nil {
		unlock()
		if errors.Is(err, directory.ErrSlugOwned) || errors.Is(err, directory.ErrDomainBound) {
			writeJSONError(w, http.StatusConflict, "ownership_conflict", err.Error(), false)
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "directory_error", err.Error(), true)
		return
	}
	// A successful explicit verification is also a successful declaration
	// check: reset the daily-check failure count. Best-effort — the refresh
	// above already applied, and the next scheduled success resets it too.
	_, _, _ = h.directory.RecordDeclarationResult(slug, true, rec.PolicyCheckedAt)
	// Answer with the record as stored: it carries the lifecycle the store
	// kept (pending for a new submission) and any crawl fields merged in.
	if stored, ok, err := h.directory.GetMUD(slug); err == nil && ok {
		rec = stored
	}

	if g.applied == nil {
		g.applied = make(map[string]uint64)
	}
	g.applied[domain] = seq
	if !found || admissionPolicyChanged(prev, rec) {
		g.gen++
	}
	h.enforceUpdatedPolicy(rec)
	unlock() // do not hold up admissions on a slow client
	writeJSON(w, http.StatusOK, publicMUDRecord(rec))
}

// verifiedRecordFromDoc builds the record a fetched well-known document
// describes: the stored record for slug when one exists (prev, found), with
// the document's identity and policy applied and PolicyCheckedAt stamped
// now so the store can tell this fresh policy write from an older crawl
// snapshot racing it. Status, ReviewedBy, ReviewedAt and CreatedAt are
// deliberately not touched: an existing record keeps them and the store
// files a new one as pending, so applying a document can never publish or
// republish a listing. UpsertMUD additionally carries the store-owned
// broadcast-activity and declaration-freshness fields forward.
func (h *Hub) verifiedRecordFromDoc(slug, domain string, doc *attest.WellKnownDoc) (prev, rec directory.MUDRecord, found bool, err error) {
	rec, found, err = h.directory.GetMUD(slug)
	if err != nil {
		return directory.MUDRecord{}, directory.MUDRecord{}, false, err
	}
	if !found {
		rec = directory.MUDRecord{}
	}
	prev = rec

	rec.Slug = slug
	rec.Domain = domain
	rec.Name = sanitizePairingText(doc.Name, 128)
	if rec.Name == "" {
		rec.Name = slug
	}
	rec.PlayURL = strings.TrimSpace(doc.PlayURL)
	rec.LiveURL = strings.TrimSpace(doc.LiveURL)
	rec.TelnetTLS = strings.TrimSpace(doc.Connect.TelnetTLS)
	rec.Telnet = strings.TrimSpace(doc.Connect.Telnet)
	rec.MudletPackage = strings.TrimSpace(doc.Connect.MudletPackage)
	rec.Verified = true
	rec.SupportsMUDcast = true
	rec.MinDelaySec = doc.Policy.MinDelaySec
	rec.StopStreams = doc.Policy.StopStreams
	rec.ClientStreamsDisabled = !doc.Policy.AllowClientStreams
	rec.PolicyCheckedAt = h.nowFn().UTC()
	rec.UpdatedAt = rec.PolicyCheckedAt
	return prev, rec, found, nil
}

func parseQueryBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}
