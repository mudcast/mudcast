package hub

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func isMask(mask string) bool {
	return mask == mudcast.MaskNone || mask == mudcast.MaskMap || mask == mudcast.MaskBlackout
}

// isRoomInfo matches the location package regardless of case, so a differently spelled name cannot slip past
// the map mask.
func isRoomInfo(pkg string) bool {
	return strings.EqualFold(pkg, "Room.Info")
}

func (s *stream) clearRoomLocked() {
	for k := range s.gmcpLatest {
		if isRoomInfo(k) {
			delete(s.gmcpLatest, k)
		}
	}
	s.roomName = ""
	s.zoneName = ""
}

// raiseDelayLocked raises the ingest delay and holds everything still queued to the new horizon, so nothing
// ingested after now-delaySec can be published. Deadlines only move later and stay non-decreasing, preserving
// publication order. A stream that is not public yet also has its publication start moved out. Lower or equal
// values are ignored.
func (s *stream) raiseDelayLocked(delaySec int, now time.Time) {
	if delaySec <= s.ingestDelay {
		return
	}
	s.ingestDelay = delaySec
	delay := time.Duration(delaySec) * time.Second

	var floor time.Time
	if !s.isPublicLocked(now) {
		// publicAt is registration + effectiveDelay, and nothing has been published yet.
		if delaySec > s.effectiveDelay {
			s.publicAt = s.publicAt.Add(time.Duration(delaySec-s.effectiveDelay) * time.Second)
			s.effectiveDelay = delaySec
		}
		floor = s.publicAt
	}
	for i := s.pendingHead; i < len(s.pending); i++ {
		p := &s.pending[i]
		if at := p.ingestedAt.Add(delay); at.After(p.publishAt) {
			p.publishAt = at
		}
		if p.publishAt.Before(floor) {
			p.publishAt = floor
		}
		floor = p.publishAt
	}
	if s.lastPublishAt.Before(floor) {
		s.lastPublishAt = floor
	}
}

// scrubPendingAgentLocked drops unpublished agent frames from the delay ring. Their sequence numbers stay
// consumed at ingest; consumers simply never see them, exactly like ingest-suppressed frames.
func (s *stream) scrubPendingAgentLocked() {
	w := s.pendingHead
	for r := s.pendingHead; r < len(s.pending); r++ {
		f := s.pending[r].frame
		if f.Code == mudcast.CodeAgentTrace {
			s.pendingBytes -= len(f.Data)
			s.pending[r] = pendingFrame{}
			continue
		}
		s.pending[w] = s.pending[r]
		w++
	}
	clear(s.pending[w:])
	s.pending = s.pending[:w]
	if s.pendingBytes < 0 {
		s.pendingBytes = 0
	}
}

// maskClipFrames drops the frames a published mask suppresses: all content under blackout, and under the
// map mask both location data and agent frames (a decision can name the hidden room). Time offsets of
// dropped frames carry over to the next kept frame. frames must be a private slice; payloads are not modified.
func maskClipFrames(frames []mudcast.Frame, mask string) []mudcast.Frame {
	if mask != mudcast.MaskBlackout && mask != mudcast.MaskMap {
		return frames
	}
	out := frames[:0]
	var carry int64
	for _, f := range frames {
		drop := false
		switch f.Code {
		case mudcast.CodeAgentTrace:
			drop = mask == mudcast.MaskBlackout || mask == mudcast.MaskMap
		case mudcast.CodeOutput, mudcast.CodeMarker:
			drop = mask == mudcast.MaskBlackout
		case mudcast.CodeGMCP:
			var gp mudcast.GMCPPayload
			drop = mask == mudcast.MaskBlackout || json.Unmarshal(f.Data, &gp) != nil || isRoomInfo(gp.Pkg)
		}
		if drop {
			carry += f.DtMS
			continue
		}
		f.DtMS += carry
		carry = 0
		out = append(out, f)
	}
	return out
}

// applyRestrictionLocked applies only the tightening part (stricter mask, longer delay) of a status frame that
// follows a rejected frame in the same batch. The hub queues it unnumbered and leaves the pane cursor alone, so
// the producer's retry is neither deduplicated here nor discarded by consumers as stale.
func (s *stream) applyRestrictionLocked(f mudcast.Frame, now time.Time, minDelaySec int) {
	var st, out statusWire
	if f.Code != mudcast.CodeStatus || json.Unmarshal(f.Data, &st) != nil {
		return
	}
	if d := st.DelaySec; d != nil && *d >= 0 && *d <= attest.MaxMinDelaySec {
		if delay := max(*d, minDelaySec); delay > s.ingestDelay {
			s.raiseDelayLocked(delay, now)
			out.DelaySec = &delay
		}
	}
	if isMask(st.Mask) && maskRank(st.Mask) > maskRank(s.ingestMask) {
		s.ingestMask = st.Mask
		out.Mask = st.Mask
		if st.Mask == mudcast.MaskMap || st.Mask == mudcast.MaskBlackout {
			s.scrubPendingAgentLocked()
		}
	}
	if out.Mask != "" || out.DelaySec != nil {
		s.enqueueControlStatusLocked(out, now)
	}
}

// DroppedFrames reports how many frames the hub has refused for streamID (queue or pane limits, including
// frames held back after an overflow in the same batch). Retried frames count each time they are refused.
// It is intended for operator reporting and is not producer content.
func (h *Hub) DroppedFrames(streamID string) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return 0, ErrStreamNotFound
	}
	return s.droppedFrames, nil
}
