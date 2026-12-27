package hub

import (
	"github.com/mudcast/mudcast/internal/directory"
	"slices"
	"strings"
)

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
