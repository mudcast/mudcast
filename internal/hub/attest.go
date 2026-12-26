package hub

import (
	"context"
	"fmt"
	"strings"

	"github.com/mudcast/mudcast/internal/attest"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const maxWellKnownCacheEntries = 1024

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
	h.wkMu.Unlock()

	doc, err := h.wellKnownFetcher(ctx, key)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, fmt.Errorf("%w: empty well-known document", attest.ErrInvalidSpec)
	}

	h.wkMu.Lock()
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
	h.wkMu.Unlock()

	return doc, nil
}

// verifyHelloAttestation validates an optional Ed25519 SessionAttestation in a producer hello
// and applies verified MUD policy defaults (min delay, play_url) to hello.Meta.
// Must be called BEFORE acquiring h.mu so network I/O never blocks hub operations.
func (h *Hub) verifyHelloAttestation(ctx context.Context, hello *mudcast.HelloMessage) (attestResult, error) {
	if hello == nil || hello.Attestation == nil {
		return attestResult{}, nil
	}

	attWire := hello.Attestation
	domain := strings.TrimSpace(attWire.Domain)
	if domain == "" {
		return attestResult{}, fmt.Errorf("%w: missing domain", ErrInvalidAttestation)
	}

	doc, err := h.fetchWellKnown(ctx, domain)
	if err != nil {
		return attestResult{}, fmt.Errorf("%w: %v", ErrInvalidAttestation, err)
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

	// Ensure attested MUD matches hello.Meta.MUD (or doc.Slug).
	if hello.Meta.MUD != "" {
		mudMatches := strings.EqualFold(attWire.MUD, hello.Meta.MUD) ||
			(doc.Slug != "" && strings.EqualFold(hello.Meta.MUD, doc.Slug))
		if !mudMatches {
			return attestResult{}, fmt.Errorf("%w: mud %q does not match attested %q", ErrInvalidAttestation, hello.Meta.MUD, attWire.MUD)
		}
	} else {
		hello.Meta.MUD = attWire.MUD
	}

	// Ensure character matches when both are specified.
	if attWire.Character != "" && hello.Meta.Character != "" && !strings.EqualFold(attWire.Character, hello.Meta.Character) {
		return attestResult{}, fmt.Errorf("%w: character %q does not match attested %q", ErrInvalidAttestation, hello.Meta.Character, attWire.Character)
	}

	minDelay := max(doc.Policy.MinDelaySec, attWire.MinDelaySec)
	if minDelay < 0 {
		minDelay = 0
	}
	if minDelay > hello.Meta.DelaySec {
		hello.Meta.DelaySec = minDelay
	}
	if minDelay > 0 {
		hello.Meta.Capabilities.DelayEnforced = true
	}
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
