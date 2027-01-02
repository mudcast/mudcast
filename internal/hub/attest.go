package hub

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const maxWellKnownCacheEntries = 1024

// ErrClientStreamsDisabled rejects an unattested stream for a MUD whose policy forbids them.
var ErrClientStreamsDisabled = errors.New("hub: client streams disabled by mud policy")

type attestResult struct {
	verified    bool
	minDelaySec int
}

// fetchWellKnown returns a cached or freshly fetched /.well-known/mudcast.json document.
// Network I/O is never performed while holding h.mu or h.wkMu.
func (h *Hub) fetchWellKnown(ctx context.Context, domain string) (*attest.WellKnownDoc, error) {
	key := strings.ToLower(strings.TrimSpace(domain))
	if key == "" {
		return nil, attest.ErrInvalidDomain
	}

	now := h.nowFn().UTC()
	h.wkMu.Lock()
	if entry, ok := h.wkCache[key]; ok && now.Sub(entry.fetchedAt) < wellKnownCacheTTL {
		doc := entry.doc
		h.wkMu.Unlock()
		return doc, nil
	}
	wkGen := h.pairing.policy.wkGen
	h.wkMu.Unlock()

	doc, err := h.wellKnownFetcher(ctx, key)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, fmt.Errorf("%w: empty well-known document", attest.ErrInvalidSpec)
	}

	h.wkMu.Lock()
	defer h.wkMu.Unlock()
	if wkGen != h.pairing.policy.wkGen {
		return doc, nil // an explicit verification started meanwhile
	}
	if len(h.wkCache) >= maxWellKnownCacheEntries {
		for k, v := range h.wkCache {
			if now.Sub(v.fetchedAt) >= wellKnownCacheTTL {
				delete(h.wkCache, k)
			}
		}
		if len(h.wkCache) >= maxWellKnownCacheEntries {
			clear(h.wkCache)
		}
	}
	h.wkCache[key] = cachedWellKnown{
		doc:       doc,
		fetchedAt: h.nowFn().UTC(),
	}

	return doc, nil
}

// verifyHelloAttestation is the admission check for a producer hello on every
// transport. It validates an optional Ed25519 SessionAttestation and applies the
// listed or attested MUD policy to hello.Meta and the returned delay floor.
// Must be called BEFORE acquiring h.mu so network I/O never blocks hub operations.
func (h *Hub) verifyHelloAttestation(ctx context.Context, hello *mudcast.HelloMessage) (attestResult, error) {
	if hello == nil {
		return attestResult{}, nil
	}
	if hello.Attestation == nil {
		return h.applyClientPolicy(hello)
	}

	attWire := hello.Attestation
	domain, err := attest.CanonicalDomain(attWire.Domain)
	if err != nil {
		return attestResult{}, fmt.Errorf("%w: missing or invalid domain", ErrInvalidAttestation)
	}

	doc, err := h.fetchWellKnown(ctx, domain)
	if err != nil {
		return attestResult{}, fmt.Errorf("%w: could not fetch %s", ErrInvalidAttestation, attest.WellKnownPath)
	}

	att := attest.SessionAttestation{
		MUD:             attWire.MUD,
		Character:       attWire.Character,
		BroadcasterType: attWire.BroadcasterType,
		MinDelaySec:     attWire.MinDelaySec,
		IssuedAt:        attWire.IssuedAt,
		KeyID:           attWire.KeyID,
	}
	if err := attest.VerifyAttestation(doc, att, attWire.Signature, h.nowFn().UTC(), attest.DefaultMaxSkew); err != nil {
		return attestResult{}, fmt.Errorf("%w: %v", ErrInvalidAttestation, err)
	}
	if attWire.MinDelaySec > attest.MaxMinDelaySec {
		return attestResult{}, fmt.Errorf("%w: min_delay_sec too large", ErrInvalidAttestation)
	}

	slug := wellKnownSlug(doc, domain)
	if slug == "" || !strings.EqualFold(attWire.MUD, slug) {
		return attestResult{}, fmt.Errorf("%w: attested mud %q is not the domain's slug", ErrInvalidAttestation, attWire.MUD)
	}
	if hello.Meta.MUD != "" && !strings.EqualFold(hello.Meta.MUD, slug) {
		return attestResult{}, fmt.Errorf("%w: mud %q does not match attested %q", ErrInvalidAttestation, hello.Meta.MUD, attWire.MUD)
	}

	// The signed domain's own stop list applies even before it is listed.
	if hello.Meta.StreamID != "" && slices.Contains(doc.Policy.StopStreams, hello.Meta.StreamID) {
		return attestResult{}, ErrUnauthorized
	}

	// A signature only proves control of domain, not of another domain's listing.
	listed, err := h.listedMUDs()
	if err != nil {
		return attestResult{}, err
	}
	listedDelay := 0
	for _, rec := range listed {
		recDomain, err := attest.CanonicalDomain(rec.Domain)
		if err != nil {
			recDomain = ""
		}
		sameSlug := strings.EqualFold(rec.Slug, slug)
		if sameSlug != (recDomain == domain) {
			return attestResult{}, fmt.Errorf("%w: mud slug and domain do not match the directory listing", ErrInvalidAttestation)
		}
		if sameSlug {
			if policyStops(rec, slug, hello.Meta.StreamID) {
				return attestResult{}, ErrUnauthorized
			}
			listedDelay = rec.MinDelaySec
		}
	}
	hello.Meta.MUD = slug

	// Ensure character matches when both are specified.
	if attWire.Character != "" && hello.Meta.Character != "" && !strings.EqualFold(attWire.Character, hello.Meta.Character) {
		return attestResult{}, fmt.Errorf("%w: character %q does not match attested %q", ErrInvalidAttestation, hello.Meta.Character, attWire.Character)
	}

	// The signed character and broadcaster type cannot be relabelled by the client.
	if attWire.BroadcasterType != "" {
		if hello.Meta.BroadcasterType != "" && hello.Meta.BroadcasterType != attWire.BroadcasterType {
			return attestResult{}, fmt.Errorf("%w: broadcaster_type does not match attested value", ErrInvalidAttestation)
		}
		hello.Meta.BroadcasterType = attWire.BroadcasterType
	}
	if hello.Meta.Character == "" {
		hello.Meta.Character = attWire.Character
	}

	minDelay := max(doc.Policy.MinDelaySec, attWire.MinDelaySec, listedDelay, 0)
	applyDelayFloor(hello, minDelay)
	if hello.Meta.PlayURL == "" && doc.PlayURL != "" {
		hello.Meta.PlayURL = doc.PlayURL
	}
	if hello.Meta.MUDName == "" && doc.Name != "" {
		hello.Meta.MUDName = doc.Name
	}

	return attestResult{
		verified:    true,
		minDelaySec: minDelay,
	}, nil
}

// applyClientPolicy enforces directory policy on an unattested stream. The
// association rests on the client's own MUD claim and never marks it verified.
func (h *Hub) applyClientPolicy(hello *mudcast.HelloMessage) (attestResult, error) {
	listed, err := h.listedMUDs()
	if err != nil {
		return attestResult{}, err
	}
	minDelay := 0
	for _, rec := range matchListedMUDs(listed, hello.Meta.MUD) {
		if policyStops(rec, hello.Meta.MUD, hello.Meta.StreamID) {
			return attestResult{}, ErrUnauthorized
		}
		if rec.ClientStreamsDisabled {
			return attestResult{}, ErrClientStreamsDisabled
		}
		minDelay = max(minDelay, rec.MinDelaySec)
	}
	applyDelayFloor(hello, minDelay)
	return attestResult{minDelaySec: minDelay}, nil
}

// listedMUDs fails closed: an unreadable directory must not drop delay floors.
// It returns every record whatever its listing status. A pending or hidden
// listing still owns its slug and its policy still binds streams: hiding a
// MUD removes it from public surfaces, it never relaxes its delay floor,
// stop list or client-stream switch.
func (h *Hub) listedMUDs() ([]directory.MUDRecord, error) {
	if h.directory == nil {
		return nil, nil
	}
	list, err := h.directory.ListMUDs(directory.MUDFilter{IncludeUnlisted: true})
	if err != nil {
		return nil, fmt.Errorf("hub: read mud directory: %w", err)
	}
	return list, nil
}

func applyDelayFloor(hello *mudcast.HelloMessage, minDelay int) {
	if minDelay > 0 {
		hello.Meta.DelaySec = max(hello.Meta.DelaySec, minDelay)
		hello.Meta.Capabilities.DelayEnforced = true
	}
}

// matchListedMUDs resolves a client's MUD claim (slug, domain, name, host or
// host:port). Stronger tiers win, so another listing that merely advertises the
// same endpoint or name cannot override a slug or domain owner.
func matchListedMUDs(list []directory.MUDRecord, claim string) []directory.MUDRecord {
	claim = strings.ToLower(strings.TrimSpace(claim))
	if claim == "" {
		return nil
	}
	host, port := splitMUDAddr(claim)
	owner := func(rec directory.MUDRecord) bool {
		return strings.EqualFold(rec.Slug, claim) ||
			(rec.Domain != "" && strings.TrimSuffix(strings.ToLower(rec.Domain), ".") == host)
	}
	endpoint := func(rec directory.MUDRecord) bool {
		for _, addr := range []string{rec.Telnet, rec.TelnetTLS} {
			h, p := splitMUDAddr(strings.ToLower(strings.TrimSpace(addr)))
			if h != "" && h == host && (port == "" || port == p) {
				return true
			}
		}
		return false
	}
	name := func(rec directory.MUDRecord) bool { return strings.EqualFold(rec.Name, claim) }

	for _, match := range []func(directory.MUDRecord) bool{owner, endpoint, name} {
		var out []directory.MUDRecord
		for _, rec := range list {
			if match(rec) {
				out = append(out, rec)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func splitMUDAddr(addr string) (host, port string) {
	if h, p, err := net.SplitHostPort(addr); err == nil {
		return strings.TrimSuffix(h, "."), p
	}
	return strings.TrimSuffix(addr, "."), ""
}

// wellKnownSlug is the directory slug a domain's document claims, or "" if invalid.
func wellKnownSlug(doc *attest.WellKnownDoc, domain string) string {
	slug := strings.ToLower(strings.TrimSpace(doc.Slug))
	if slug == "" {
		slug = slugify(doc.Name)
	}
	if slug == "" {
		slug = slugify(domain)
	}
	if len(slug) > 64 || strings.Trim(slug, "abcdefghijklmnopqrstuvwxyz0123456789-_.") != "" {
		return ""
	}
	// A dotted slug reads as a domain and would gain takedown rights over it.
	if strings.Contains(slug, ".") && slug != domain {
		return ""
	}
	return slug
}
