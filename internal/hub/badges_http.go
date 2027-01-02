package hub

import (
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
)

// handleMUDBadgeSVG serves a dynamic SVG status badge for a MUD slug or host.
// It strictly reads published (<= t_pub) streams via h.Streams() so unpublished
// or delayed streams never leak through badges.
//
// Only a listed record may appear: a pending or hidden record that owns the
// requested slug, domain or endpoint reads exactly like an unknown MUD — no
// verified/pending/listed state, no crawl stamps and no live streams — so
// the badge cannot publish an unreviewed submission or an operator removal.
//
// Query parameters:
//   - style: "flat" (default GitHub README shield) or "broadcast" (tally-lamp pill)
//   - label: optional left-side label override (default "MUDcast", max 24 chars)
//
// The SVG root carries data-mudcast-status (live|verified|pending|listed|
// unlisted) and data-last-crawled attributes, and a <desc> with the crawl
// state. "pending" means the MUD is listed but has never been MSSP-crawled
// (LastCrawled is zero); the hub cannot distinguish that from crawling being
// disabled operator-side, so both surface as pending with last_crawled: never.
func (h *Hub) handleMUDBadgeSVG(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	if slug == "" || len(slug) > 96 || strings.ContainsAny(slug, "/\\ \t\r\n") {
		writeJSONError(w, http.StatusBadRequest, "invalid_slug", "invalid mud slug", false)
		return
	}

	style := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("style")))
	if style != "broadcast" {
		style = "flat"
	}

	label := strings.TrimSpace(r.URL.Query().Get("label"))
	if label == "" {
		label = "MUDcast"
	}
	// Truncate by rune and drop controls: either would yield invalid XML.
	label = sanitizePairingText(strings.ToValidUTF8(label, ""), 24)

	needle := strings.ToLower(slug)
	hostOf := func(s string) string {
		host, _ := splitMUDAddr(strings.ToLower(strings.TrimSpace(s)))
		return host
	}

	// muds is the public directory; unlisted holds the pending and hidden
	// records that must read as unknown here.
	var muds, unlisted []directory.MUDRecord
	if h.directory != nil {
		if list, err := h.directory.ListMUDs(directory.MUDFilter{}); err == nil {
			muds = list
		}
		if all, err := h.directory.ListMUDs(directory.MUDFilter{IncludeUnlisted: true}); err == nil {
			for _, rec := range all {
				if !rec.IsListed() {
					unlisted = append(unlisted, rec)
				}
			}
		}
	}

	// Target listing for this badge: slug match wins, then domain/host match.
	find := func(list []directory.MUDRecord) *directory.MUDRecord {
		for i := range list {
			if strings.EqualFold(list[i].Slug, needle) {
				return &list[i]
			}
		}
		for i := range list {
			if list[i].Domain != "" && hostOf(list[i].Domain) == hostOf(needle) {
				return &list[i]
			}
		}
		return nil
	}
	target := find(muds)
	// Resolutions of the needle against the public directory and against the
	// records that are not public.
	listedMatches := matchListedMUDs(muds, needle)
	// A non-listed record owning the needle suppresses the badge — no live
	// stream resolves to it either — so neither the directory state nor the
	// streams of an unreviewed or hidden MUD reach it. A listed record that
	// resolves to the needle (by any tier) keeps precedence, so the public
	// directory behaves exactly as before.
	suppressed := target == nil && len(listedMatches) == 0 && len(matchListedMUDs(unlisted, needle)) > 0

	// Slugs matched when the needle itself is resolved as a client claim
	// (e.g. needle is a domain while the stream claims its slug).
	needleSlugs := map[string]bool{}
	for _, rec := range listedMatches {
		needleSlugs[strings.ToLower(rec.Slug)] = true
	}

	// A stream's MUD claim decides; its free-form name and slug only count
	// without one. Directory tiers resolve slug, domain, Telnet/TelnetTLS
	// host[:port] (proxy sends host, Mudlet sends host:port), then name.
	matches := func(mud, streamSlug, mudName string) bool {
		if suppressed {
			return false
		}
		if mud == "" {
			return strings.EqualFold(streamSlug, needle) || strings.EqualFold(slugifyMUD(mudName), needle)
		}
		if strings.EqualFold(mud, needle) {
			return true
		}
		for _, rec := range matchListedMUDs(muds, mud) {
			if strings.EqualFold(rec.Slug, needle) || strings.EqualFold(rec.Domain, needle) || needleSlugs[strings.ToLower(rec.Slug)] {
				return true
			}
		}
		// Unlisted fallback: no directory record owns this slug, so a live
		// stream claiming the matching host (first DNS label) lights the
		// badge. Blocked when a record owns the slug but the claim does
		// not resolve to it, to avoid false matches.
		if target == nil {
			host := hostOf(mud)
			if i := strings.Index(host, "."); i >= 0 {
				host = host[:i]
			}
			if host != "" && (strings.EqualFold(host, needle) || strings.EqualFold(slugifyMUD(host), needle)) {
				return true
			}
		}
		return false
	}

	liveCount := 0
	liveViewers := 0
	for _, s := range h.Streams() {
		if s.State == "live" && matches(s.MUD, s.Slug, s.MUDName) {
			liveCount++
			liveViewers += s.ViewerCount
		}
	}

	verified := target != nil && target.Verified
	crawled := target != nil && !target.LastCrawled.IsZero()
	lastCrawled := ""
	if crawled {
		lastCrawled = target.LastCrawled.UTC().Format(time.RFC3339)
	}

	var statusText, statusColor, statusKey string
	isLive := liveCount > 0
	switch {
	case isLive && liveCount == 1:
		if liveViewers > 0 {
			statusText = fmt.Sprintf("LIVE · 1 stream (%d watching)", liveViewers)
		} else {
			statusText = "LIVE · 1 stream"
		}
		statusColor = "#d93829"
		statusKey = "live"
	case isLive:
		if liveViewers > 0 {
			statusText = fmt.Sprintf("LIVE · %d streams (%d watching)", liveCount, liveViewers)
		} else {
			statusText = fmt.Sprintf("LIVE · %d streams", liveCount)
		}
		statusColor = "#d93829"
		statusKey = "live"
	case verified:
		statusText = "verified · watch live"
		statusColor = "#1f7a53"
		statusKey = "verified"
	case target != nil && !crawled:
		statusText = "pending · never crawled"
		statusColor = "#8a6d00"
		statusKey = "pending"
	case target != nil:
		statusText = "watch live"
		statusColor = "#3b4754"
		statusKey = "listed"
	default:
		statusText = "watch live"
		statusColor = "#3b4754"
		statusKey = "unlisted"
	}

	desc := "status: " + statusKey
	if crawled {
		desc += "; last_crawled: " + lastCrawled
	} else if target != nil {
		desc += "; last_crawled: never"
	} else {
		desc += "; last_crawled: unknown (unlisted)"
	}
	if target != nil && !target.PolicyCheckedAt.IsZero() {
		desc += "; policy_checked_at: " + target.PolicyCheckedAt.UTC().Format(time.RFC3339)
	}

	var svg string
	if style == "broadcast" {
		svg = renderBroadcastBadgeSVG(label, statusText, statusColor, isLive, statusKey, lastCrawled, desc)
	} else {
		svg = renderFlatBadgeSVG(label, statusText, statusColor, isLive, statusKey, lastCrawled, desc)
	}

	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=30")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(svg))
}

func slugifyMUD(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func estimateBadgeTextWidth(s string) int {
	// Monospace/sans approximation in px for 11px font-size.
	return len(s)*7 + 16
}

func renderFlatBadgeSVG(label, status, color string, isLive bool, statusKey, lastCrawled, desc string) string {
	leftW := estimateBadgeTextWidth(label)
	dotPad := 0
	if isLive {
		dotPad = 12
	}
	rightW := estimateBadgeTextWidth(status) + dotPad
	totalW := leftW + rightW
	leftX := leftW / 2
	rightX := leftW + (rightW+dotPad)/2

	escLabel := html.EscapeString(label)
	escStatus := html.EscapeString(status)
	aria := html.EscapeString(label + ": " + status)
	escDesc := html.EscapeString(desc)

	dotSVG := ""
	if isLive {
		dotSVG = fmt.Sprintf(`<circle cx="%d" cy="10" r="3.2" fill="#ffffff"/>`, leftW+10)
	}

	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="20" role="img" aria-label="%s" data-mudcast-status="%s" data-last-crawled="%s">
  <title>%s</title>
  <desc>%s</desc>
  <clipPath id="r"><rect width="%d" height="20" rx="3" fill="#fff"/></clipPath>
  <g clip-path="url(#r)">
    <rect width="%d" height="20" fill="#181c22"/>
    <rect x="%d" width="%d" height="20" fill="%s"/>
  </g>
  %s
  <g fill="#ffffff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" text-rendering="geometricPrecision" font-size="11">
    <text x="%d" y="14" font-weight="600">%s</text>
    <text x="%d" y="14" font-weight="700">%s</text>
  </g>
</svg>`,
		totalW, aria, html.EscapeString(statusKey), html.EscapeString(lastCrawled), aria, escDesc,
		totalW,
		leftW,
		leftW, rightW, color,
		dotSVG,
		leftX, escLabel,
		rightX, escStatus,
	)
}

func renderBroadcastBadgeSVG(label, status, color string, isLive bool, statusKey, lastCrawled, desc string) string {
	leftW := estimateBadgeTextWidth(label) + 14
	rightW := estimateBadgeTextWidth(status) + 10
	totalW := leftW + rightW
	aria := html.EscapeString(label + " — " + status)
	escLabel := html.EscapeString(label)
	escStatus := html.EscapeString(status)
	escDesc := html.EscapeString(desc)

	lampFill := "#3fb950"
	if isLive {
		lampFill = "#ff4d42"
	}

	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="28" role="img" aria-label="%s" data-mudcast-status="%s" data-last-crawled="%s">
  <title>%s</title>
  <desc>%s</desc>
  <rect x="0.5" y="0.5" width="%d" height="27" rx="4" fill="#111419" stroke="#2c3340"/>
  <rect x="%d" y="1" width="%d" height="26" rx="3" fill="%s"/>
  <circle cx="13" cy="14" r="4" fill="%s"/>
  <g font-family="ui-monospace,SFMono-Regular,Menlo,Consolas,monospace" text-rendering="geometricPrecision" font-size="11.5">
    <text x="23" y="18" fill="#eef1f5" font-weight="700">%s</text>
    <text x="%d" y="18" fill="#ffffff" font-weight="700" text-anchor="middle">%s</text>
  </g>
</svg>`,
		totalW, aria, html.EscapeString(statusKey), html.EscapeString(lastCrawled), aria, escDesc,
		totalW-1,
		leftW, rightW-1, color,
		lampFill,
		escLabel,
		leftW+rightW/2, escStatus,
	)
}
