package hub

import (
	"encoding/json"
	"net/http"
	"strings"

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
	if !h.allowPairingRate(r) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", "too many verification requests", true)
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

	domain := strings.ToLower(strings.TrimSpace(req.Domain))
	if domain == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_domain", "domain is required", false)
		return
	}

	doc, err := h.fetchWellKnown(r.Context(), domain)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "verification_failed", err.Error(), false)
		return
	}

	slug := strings.ToLower(strings.TrimSpace(doc.Slug))
	if slug == "" {
		slug = slugify(doc.Name)
	}
	if slug == "" {
		slug = slugify(domain)
	}
	if slug == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_wellknown", "well-known document missing slug", false)
		return
	}

	var rec directory.MUDRecord
	if existing, ok, err := h.directory.GetMUD(slug); err == nil && ok {
		rec = existing
	}

	rec.Slug = slug
	rec.Domain = domain
	rec.Name = strings.TrimSpace(doc.Name)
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
	rec.UpdatedAt = h.nowFn().UTC()

	if err := h.directory.UpsertMUD(rec); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "directory_error", err.Error(), true)
		return
	}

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
