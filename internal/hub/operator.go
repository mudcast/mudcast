package hub

import (
	"errors"
	"sort"

	"github.com/mudcast/mudcast/internal/directory"
	"slices"
	"strings"
)

// BroadcasterIdentity is a private operator-socket view of an active or paired
// broadcaster's canonical principal and its principal block target. Never
// served on the public HTTP mux.
type BroadcasterIdentity struct {
	StreamID    string `json:"stream_id"`
	Broadcaster string `json:"broadcaster"`
	Principal   string `json:"principal"`
	BlockTarget string `json:"block_target"`
}

// BroadcasterIdentities returns distinct (stream_id, principal) pairs for
// currently registered principal-bound streams and all live ingest grants,
// so operators can copy the exact principal block target without guessing
// from a mutable or colliding public handle.
func (h *Hub) BroadcasterIdentities() []BroadcasterIdentity {
	seen := make(map[string]BroadcasterIdentity)
	add := func(streamID, handle, principal string) {
		if principal == "" {
			return
		}
		key := streamID + "\x00" + principal
		if _, ok := seen[key]; ok {
			return
		}
		target, err := PrincipalBlockTarget(principal)
		if err != nil {
			return
		}
		seen[key] = BroadcasterIdentity{StreamID: streamID, Broadcaster: handle, Principal: principal, BlockTarget: target}
	}

	h.mu.Lock()
	for id, s := range h.streams {
		add(id, s.meta.Broadcaster, s.principal)
	}
	h.mu.Unlock()

	p := h.pairing
	p.mu.Lock()
	for _, g := range p.tokens {
		add(g.StreamID, g.Broadcaster, g.Principal)
	}
	p.mu.Unlock()

	out := make([]BroadcasterIdentity, 0, len(seen))
	for _, v := range seen {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StreamID != out[j].StreamID {
			return out[i].StreamID < out[j].StreamID
		}
		return out[i].Principal < out[j].Principal
	})
	return out
}

// ErrDirectoryUnavailable reports an operator directory action on a hub
// started without a directory store.
var ErrDirectoryUnavailable = errors.New("hub: directory store is not configured")

// MUDRecords serves the operator socket's review queue: every directory
// record with its lifecycle state. includeUnlisted adds the pending and
// hidden listings no public surface serves; without it the result matches
// the public directory.
func (h *Hub) MUDRecords(includeUnlisted bool) ([]directory.MUDRecord, error) {
	if h.directory == nil {
		return nil, ErrDirectoryUnavailable
	}
	list, err := h.directory.ListMUDs(directory.MUDFilter{IncludeUnlisted: includeUnlisted})
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []directory.MUDRecord{}
	}
	return list, nil
}

// ReviewMUD is a local operator action and the only way a listing becomes
// public or is removed from public surfaces. status must be
// directory.StatusListed or directory.StatusHidden; the reviewer is recorded
// with the decision and the hub clock stamps it. The record's identity,
// ownership and policy are untouched, so a hidden MUD keeps its slug bound
// to its domain and its delay floor, stop list and client-stream switch keep
// binding streams. Listing or hiding never stops a stream and never touches
// clips: those are the separate stream and clip actions below.
func (h *Hub) ReviewMUD(slug, status, reviewer string) (directory.MUDRecord, error) {
	if h.directory == nil {
		return directory.MUDRecord{}, ErrDirectoryUnavailable
	}
	return h.directory.ReviewMUD(slug, status, reviewer, h.nowFn().UTC())
}

// DeleteMUD is the deliberate permanent deletion counterpart to hiding. It
// removes the record (releasing its slug/domain binding and stored policy)
// from the durable store first, and only once that flush succeeds clears the
// domain's cached well-known verification document and raises a policy-gate
// barrier: a verification of the same domain that started before this call
// is refused as superseded rather than recreating the deleted record. In-flight
// admissions re-check policy via g.gen. Blocks, streams and clips are separate
// moderation surfaces and are never touched. Safe to run while public writes
// are closed.
func (h *Hub) DeleteMUD(slug string) (directory.MUDRecord, error) {
	if h.directory == nil {
		return directory.MUDRecord{}, ErrDirectoryUnavailable
	}
	// Hold the policy gate across the durable delete and barrier update so
	// handleVerifyMUD (which holds g.mu across its check and UpsertMUD) cannot
	// slip a stale verification in between them. Lock order matches
	// handleVerifyMUD and beginVerify: g.mu, then wkMu / store locks.
	g := &h.pairing.policy
	g.mu.Lock()
	defer g.mu.Unlock()

	deleted, err := h.directory.DeleteMUD(slug)
	if err != nil {
		return directory.MUDRecord{}, err
	}

	if domain := strings.ToLower(strings.TrimSpace(deleted.Domain)); domain != "" {
		h.wkMu.Lock()
		delete(h.wkCache, domain)
		g.wkGen++
		h.wkMu.Unlock()
		if g.applied == nil {
			g.applied = make(map[string]uint64)
		}
		g.nextSeq++
		g.applied[domain] = g.nextSeq
	}
	g.gen++
	return deleted, nil
}

// mudListed reports whether slug names a listing the public directory may
// show. Without a directory store nothing can be gated, so every slug
// passes (the hub then serves no directory data at all).
func (h *Hub) mudListed(slug string) bool {
	if h.directory == nil {
		return true
	}
	rec, ok, err := h.directory.GetMUD(slug)
	return err == nil && ok && rec.IsListed()
}

// StopStream is a local operator action. Purge the unpublished queue and
// history, detach viewers, and revoke every grant for this broadcast.
// Already delivered data and separately saved clips cannot be recalled.
func (h *Hub) StopStream(id string) bool {
	if id == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stopLocked(id)
}

func (h *Hub) stopLocked(id string) bool {
	p := h.pairing
	p.mu.Lock()
	defer p.mu.Unlock()
	found := false
	for key, grant := range p.tokens {
		if grant.StreamID == id {
			delete(p.tokens, key)
			found = true
		}
	}
	for _, d := range p.byDevice {
		if d.streamID == id {
			p.deleteDeviceLocked(d)
			found = true
		}
	}
	if s := h.streams[id]; s != nil {
		for _, v := range s.viewers {
			if !v.closed {
				v.closed = true
			drain:
				for {
					select {
					case <-v.ch:
					default:
						break drain
					}
				}
				close(v.ch)
			}
		}
		delete(h.streams, id)
		found = true
	}
	return found
}

// Names and advertised third-party endpoints alone confer no takedown rights.
func ownsClaim(rec directory.MUDRecord, claim string) bool {
	host, _ := splitMUDAddr(strings.ToLower(strings.TrimSpace(claim)))
	return rec.Verified && (strings.EqualFold(rec.Slug, claim) || (rec.Domain != "" && strings.EqualFold(rec.Domain, host)))
}
func policyStops(rec directory.MUDRecord, claim, id string) bool {
	return id != "" && ownsClaim(rec, claim) && slices.Contains(rec.StopStreams, id)
}

// Stop instead of retroactively modifying an already queued timeline.
// A new grant may start a new session under the updated policy.
func (h *Hub) enforceUpdatedPolicy(rec directory.MUDRecord) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, s := range h.streams {
		if !ownsClaim(rec, s.meta.MUD) {
			continue
		}
		if policyStops(rec, s.meta.MUD, id) || (!s.meta.Capabilities.VerifiedMUD && rec.ClientStreamsDisabled) || s.minDelaySec < rec.MinDelaySec {
			h.stopLocked(id)
		}
	}
}
