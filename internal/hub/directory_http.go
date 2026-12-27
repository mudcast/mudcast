package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
)

func (h *Hub) handleListMUDs(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, list)
}

func (h *Hub) handleVerifyMUD(w http.ResponseWriter, r *http.Request) {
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

	rec, found, err := h.directory.GetMUD(slug)
	if err != nil {
		unlock()
		writeJSONError(w, http.StatusInternalServerError, "directory_error", err.Error(), true)
		return
	}
	if !found {
		rec = directory.MUDRecord{}
	}
	prev := rec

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
	// Stamp the policy check so the directory store can tell this fresh
	// policy write from an older crawl snapshot racing it.
	rec.PolicyCheckedAt = h.nowFn().UTC()
	rec.UpdatedAt = rec.PolicyCheckedAt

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

	if g.applied == nil {
		g.applied = make(map[string]uint64)
	}
	g.applied[domain] = seq
	if !found || admissionPolicyChanged(prev, rec) {
		g.gen++
	}
	h.enforceUpdatedPolicy(rec)
	unlock() // do not hold up admissions on a slow client
	writeJSON(w, http.StatusOK, rec)
}

func parseQueryBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}
