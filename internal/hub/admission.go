package hub

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

var (
	errAttestRate    = errors.New("hub: too many attestation fetches")
	errPolicyChanged = errors.New("hub: mud policy changed during admission, retry")
)

// policyGate makes "read policy, then register" atomic against policy updates
// without holding any lock across network fetches. Lock order: mu, then h.mu.
type policyGate struct {
	mu      sync.RWMutex
	gen     uint64            // bumped when an admission-relevant listing field changes
	nextSeq uint64            // orders explicit verifications by start time
	applied map[string]uint64 // domain -> newest stored verification
	wkGen   uint64            // guarded by Hub.wkMu; bumped on cache invalidation
}

// admitHello verifies hello and, on success, holds off policy updates until the
// caller has registered the producer and called release.
func (h *Hub) admitHello(ctx context.Context, r *http.Request, hello *mudcast.HelloMessage, principal string) (attestResult, func(), error) {
	// An operator block is decided on the stream ID, principal and handle alone,
	// before anything is fetched: a blocked broadcast gets no attestation fetch,
	// no policy read and no well-known cache entry. applyHelloLocked checks again
	// for the paths that never come through here.
	if _, blocked := h.blocks.BlockedIdentity(hello.Meta.StreamID, principal, hello.Meta.Broadcaster); blocked {
		return attestResult{}, nil, ErrBlocked
	}
	// A cache miss makes the hub fetch a caller-chosen domain, so it is metered.
	if att := hello.Attestation; att != nil {
		if domain, err := attest.CanonicalDomain(att.Domain); err == nil && !h.wellKnownCached(domain) &&
			!h.allowRate(r, "attest", 10, 10.0/60.0) {
			return attestResult{}, nil, errAttestRate
		}
	}
	g := &h.pairing.policy
	g.mu.RLock()
	gen := g.gen
	g.mu.RUnlock()

	res, err := h.verifyHelloAttestation(ctx, hello)
	if err != nil {
		return attestResult{}, nil, err
	}
	g.mu.RLock()
	if g.gen != gen {
		g.mu.RUnlock()
		return attestResult{}, nil, errPolicyChanged
	}
	return res, g.mu.RUnlock, nil
}

func (h *Hub) wellKnownCached(domain string) bool {
	h.wkMu.Lock()
	defer h.wkMu.Unlock()
	entry, ok := h.wkCache[strings.ToLower(domain)]
	return ok && h.nowFn().UTC().Sub(entry.fetchedAt) < wellKnownCacheTTL
}

// beginVerify invalidates the cached document, stops older in-flight fetches
// from repopulating it, and returns this verification's order.
func (h *Hub) beginVerify(domain string) uint64 {
	g := &h.pairing.policy
	g.mu.Lock()
	defer g.mu.Unlock()
	h.wkMu.Lock()
	defer h.wkMu.Unlock()
	delete(h.wkCache, domain)
	g.wkGen++
	g.nextSeq++
	return g.nextSeq
}

func admissionPolicyChanged(a, b directory.MUDRecord) bool {
	return a.Slug != b.Slug || a.Domain != b.Domain || a.Name != b.Name ||
		a.Telnet != b.Telnet || a.TelnetTLS != b.TelnetTLS || a.Verified != b.Verified ||
		a.MinDelaySec != b.MinDelaySec || a.ClientStreamsDisabled != b.ClientStreamsDisabled ||
		!slices.Equal(a.StopStreams, b.StopStreams)
}

// handleIngestStats reports the hub's refused-frame count for the stream bound
// to the caller's bearer token. It never takes a stream id from the request.
func (h *Hub) handleIngestStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !isSameOriginOrEmpty(r) {
		writeJSONError(w, http.StatusForbidden, "origin_forbidden", "cross-origin request rejected", false)
		return
	}
	token, _ := extractBearerToken(r)
	grant, ok := h.pairing.ValidateToken(token)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="mudcast"`)
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "bearer token required", false)
		return
	}
	dropped, err := h.DroppedFrames(grant.StreamID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "stream_not_found", err.Error(), false)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stream_id": grant.StreamID, "dropped_frames": dropped})
}
