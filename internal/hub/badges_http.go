package hub

import (
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/mudcast/mudcast/internal/directory"
)

// handleMUDBadgeSVG serves a dynamic SVG status badge for a MUD slug or host.
// It strictly reads published (<= t_pub) streams via h.Streams() so unpublished
// or delayed streams never leak through badges.
//
// Query parameters:
//   - style: "flat" (default GitHub README shield) or "broadcast" (tally-lamp pill)
//   - label: optional left-side label override (default "MUDcast", max 24 chars)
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
	if len(label) > 24 {
		label = label[:24]
	}

	// Count live published streams matching this slug or MUD domain/name.
	liveCount := 0
	liveViewers := 0
	needle := strings.ToLower(slug)
	for _, s := range h.Streams() {
		if s.State != "live" {
			continue
		}
		if strings.EqualFold(s.MUD, needle) || strings.EqualFold(s.Slug, needle) || strings.EqualFold(slugifyMUD(s.MUDName), needle) {
			liveCount++
			liveViewers += s.ViewerCount
		}
	}

	verified := false
	if h.directory != nil {
		if rec, ok, err := h.directory.GetMUD(slug); err == nil && ok {
			verified = rec.Verified
		} else if muds, err := h.directory.ListMUDs(directory.MUDFilter{}); err == nil {
			for _, rec := range muds {
				if strings.EqualFold(rec.Slug, needle) || strings.EqualFold(rec.Domain, needle) {
					verified = rec.Verified
					break
				}
			}
		}
	}

	var statusText, statusColor string
	isLive := liveCount > 0
	switch {
	case isLive && liveCount == 1:
		if liveViewers > 0 {
			statusText = fmt.Sprintf("LIVE · 1 stream (%d watching)", liveViewers)
		} else {
			statusText = "LIVE · 1 stream"
		}
		statusColor = "#d93829"
	case isLive:
		if liveViewers > 0 {
			statusText = fmt.Sprintf("LIVE · %d streams (%d watching)", liveCount, liveViewers)
		} else {
			statusText = fmt.Sprintf("LIVE · %d streams", liveCount)
		}
		statusColor = "#d93829"
	case verified:
		statusText = "verified · watch live"
		statusColor = "#1f7a53"
	default:
		statusText = "watch live"
		statusColor = "#3b4754"
	}

	var svg string
	if style == "broadcast" {
		svg = renderBroadcastBadgeSVG(label, statusText, statusColor, isLive)
	} else {
		svg = renderFlatBadgeSVG(label, statusText, statusColor, isLive)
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

func renderFlatBadgeSVG(label, status, color string, isLive bool) string {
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

	dotSVG := ""
	if isLive {
		dotSVG = fmt.Sprintf(`<circle cx="%d" cy="10" r="3.2" fill="#ffffff"/>`, leftW+10)
	}

	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="20" role="img" aria-label="%s">
  <title>%s</title>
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
		totalW, aria, aria,
		totalW,
		leftW,
		leftW, rightW, color,
		dotSVG,
		leftX, escLabel,
		rightX, escStatus,
	)
}

func renderBroadcastBadgeSVG(label, status, color string, isLive bool) string {
	leftW := estimateBadgeTextWidth(label) + 14
	rightW := estimateBadgeTextWidth(status) + 10
	totalW := leftW + rightW
	aria := html.EscapeString(label + " — " + status)
	escLabel := html.EscapeString(label)
	escStatus := html.EscapeString(status)

	lampFill := "#3fb950"
	if isLive {
		lampFill = "#ff4d42"
	}

	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="28" role="img" aria-label="%s">
  <title>%s</title>
  <rect x="0.5" y="0.5" width="%d" height="27" rx="4" fill="#111419" stroke="#2c3340"/>
  <rect x="%d" y="1" width="%d" height="26" rx="3" fill="%s"/>
  <circle cx="13" cy="14" r="4" fill="%s"/>
  <g font-family="ui-monospace,SFMono-Regular,Menlo,Consolas,monospace" text-rendering="geometricPrecision" font-size="11.5">
    <text x="23" y="18" fill="#eef1f5" font-weight="700">%s</text>
    <text x="%d" y="18" fill="#ffffff" font-weight="700" text-anchor="middle">%s</text>
  </g>
</svg>`,
		totalW, aria, aria,
		totalW-1,
		leftW, rightW-1, color,
		lampFill,
		escLabel,
		leftW+rightW/2, escStatus,
	)
}
