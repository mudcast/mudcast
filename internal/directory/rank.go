package directory

import (
	"sort"
	"strings"
	"time"
)

// RankForDisplay orders listed records for a public directory surface
// (docs/LAUNCH-DECISIONS.md, docs/PUBLIC-OPENING.md §5):
//
//  1. verified games streaming now, most recently started first;
//  2. then verified games with recorded published broadcast activity
//     (LastBroadcastAt), most recent first;
//  3. then everything else by name, then slug.
//
// liveSince maps a lowercased slug to the hub-clock start of its currently
// live verified broadcast; presence in the map means "streaming now" and a
// zero value means the start is unknown, which sorts last within the live
// group. The hub builds it from published GET /v1/streams state only, so a
// stream still inside its delay ring, an unverified producer, or a typed
// game name can never enter it. Activity counts only for verified records:
// an unverified listing never ranks by a broadcast time it carries, however
// it got there. Player counts, votes and viewer counts never rank.
//
// RankForDisplay sorts recs in place and returns it. Callers pass the
// cloned records ListMUDs returned; the operator review queue keeps its own
// order and does not use this ranking.
func RankForDisplay(recs []MUDRecord, liveSince map[string]time.Time) []MUDRecord {
	type rank struct {
		rec       MUDRecord
		live      bool
		liveAt    time.Time
		recentAt  time.Time
		hasRecent bool
		liveKnown bool
	}
	ranked := make([]rank, len(recs))
	for i, rec := range recs {
		r := rank{rec: rec}
		if rec.Verified {
			slug := strings.ToLower(strings.TrimSpace(rec.Slug))
			if at, live := liveSince[slug]; live {
				r.live, r.liveAt, r.liveKnown = true, at, !at.IsZero()
			}
			if !rec.LastBroadcastAt.IsZero() {
				r.hasRecent, r.recentAt = true, rec.LastBroadcastAt
			}
		}
		ranked[i] = r
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.live != b.live {
			return a.live
		}
		if a.live && b.live {
			// Timed live listings before unknown-start ones, newest first
			// within each subgroup; recorded activity breaks start ties.
			if a.liveKnown != b.liveKnown {
				return a.liveKnown
			}
			if a.liveKnown && !a.liveAt.Equal(b.liveAt) {
				return a.liveAt.After(b.liveAt)
			}
			if a.hasRecent != b.hasRecent {
				return a.hasRecent
			}
			if a.hasRecent && !a.recentAt.Equal(b.recentAt) {
				return a.recentAt.After(b.recentAt)
			}
		} else {
			if a.hasRecent != b.hasRecent {
				return a.hasRecent
			}
			if a.hasRecent && !a.recentAt.Equal(b.recentAt) {
				return a.recentAt.After(b.recentAt)
			}
		}
		na, nb := strings.ToLower(a.rec.Name), strings.ToLower(b.rec.Name)
		if na != nb {
			return na < nb
		}
		return a.rec.Slug < b.rec.Slug
	})
	for i := range ranked {
		recs[i] = ranked[i].rec
	}
	return recs
}
