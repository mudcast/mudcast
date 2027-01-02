package hub

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

var (
	badgeCrawledAt = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	badgeCheckedAt = badgeCrawledAt.Add(5 * time.Minute)
)

// badgeStore lists three MUDs: a verified, crawled one with Telnet and TLS
// endpoints on a play. subdomain; an unverified, never-crawled one that shares
// its display name; and an unverified, crawled one.
func badgeStore(t *testing.T) *directory.FileStore {
	t.Helper()
	s, err := directory.OpenFileStore(filepath.Join(t.TempDir(), "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []directory.MUDRecord{
		{
			Slug: "market", Domain: "market.example", Name: "Market MUD",
			Telnet: "play.market.example:4000", TelnetTLS: "play.market.example:7778",
			Verified: true, SupportsMUDcast: true, PlayersOnline: 12,
			LastCrawled: badgeCrawledAt, UpdatedAt: badgeCrawledAt, PolicyCheckedAt: badgeCheckedAt,
		},
		{Slug: "rival", Domain: "rival.example", Name: "Market MUD", Telnet: "play.rival.example:4000"},
		{Slug: "open", Domain: "open.example", Name: "Open MUD", Telnet: "open.example:4000", LastCrawled: badgeCrawledAt, UpdatedAt: badgeCrawledAt},
	} {
		if err := s.UpsertMUD(rec); err != nil {
			t.Fatal(err)
		}
	}
	listMUD(t, s, "market", "rival", "open")
	return s
}

// Badge needles for a MUD that is in the directory but not listed: every
// resolution tier (slug, domain, Telnet endpoint) must read as unknown, and
// no stream may light it, while a listed record lights as before.
func TestBadgeGatesUnlistedRecords(t *testing.T) {
	s, err := directory.OpenFileStore(filepath.Join(t.TempDir(), "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMUD(directory.MUDRecord{
		Slug: "market", Domain: "market.example", Name: "Market MUD",
		Telnet: "play.market.example:4000", TelnetTLS: "play.market.example:7778",
		Verified: true, SupportsMUDcast: true, PlayersOnline: 12,
		LastCrawled: badgeCrawledAt, UpdatedAt: badgeCrawledAt, PolicyCheckedAt: badgeCheckedAt,
	}); err != nil {
		t.Fatal(err)
	}
	needles := []string{"market", "MARKET.EXAMPLE", "play.market.example:4000", "play.market.example:7778"}
	claims := []string{"market", "market.example", "play.market.example:4000"}
	unlisted := func(t *testing.T) {
		t.Helper()
		h := New(Config{Directory: s})
		for i, mud := range claims {
			registerBadgeStream(t, h, fmt.Sprintf("g%d", i), mud)
		}
		for _, needle := range needles {
			for _, style := range []string{"flat", "broadcast"} {
				body := badgeSVG(t, h, needle, "style="+style)
				if strings.Contains(body, "LIVE") || strings.Contains(body, "policy_checked_at") || strings.Contains(body, "verified") {
					t.Errorf("unlisted badge %q (%s) leaks the record or its streams:\n%s", needle, style, body)
				}
				for _, want := range []string{`data-mudcast-status="unlisted"`, `data-last-crawled=""`, "<desc>status: unlisted; last_crawled: unknown (unlisted)</desc>"} {
					if !strings.Contains(body, want) {
						t.Errorf("unlisted badge %q (%s) lacks %q:\n%s", needle, style, want, body)
					}
				}
			}
		}
	}
	t.Run("pending", unlisted)
	if _, err := s.ReviewMUD("market", directory.StatusHidden, "zach", badgeCheckedAt); err != nil {
		t.Fatal(err)
	}
	t.Run("hidden", unlisted)
	if _, err := s.ReviewMUD("market", directory.StatusListed, "zach", badgeCheckedAt); err != nil {
		t.Fatal(err)
	}
	t.Run("listed", func(t *testing.T) {
		h := New(Config{Directory: s})
		registerBadgeStream(t, h, "g9", "market.example")
		if body := badgeSVG(t, h, "market"); !badgeIsLive(body) {
			t.Fatalf("listed badge not live after re-listing:\n%s", body)
		}
	})

	// Precedence: when a listed record resolves to the needle (here by name)
	// and an unlisted record does too, the listed one keeps the badge lit
	// exactly as before the lifecycle existed.
	if err := s.UpsertMUD(directory.MUDRecord{Slug: "realm", Name: "Avalon", Domain: "realm.example"}); err != nil {
		t.Fatal(err)
	}
	listMUD(t, s, "realm")
	if err := s.UpsertMUD(directory.MUDRecord{Slug: "copy", Name: "Avalon", Domain: "copy.example"}); err != nil {
		t.Fatal(err)
	}
	h := New(Config{Directory: s})
	registerBadgeStream(t, h, "g10", "realm.example")
	if body := badgeSVG(t, h, "avalon"); !badgeIsLive(body) {
		t.Fatalf("listed name match suppressed by an unlisted record:\n%s", body)
	}
}

// badgeSVG fetches the badge for needle (the path segment), with an optional
// raw query string, failing the test unless it renders.
func badgeSVG(t *testing.T, h *Hub, needle string, query ...string) string {
	t.Helper()
	target := "/v1/muds/" + needle + "/badge.svg"
	if len(query) > 0 {
		target += "?" + query[0]
	}
	w := serveAdmission(h, "GET", target, "", "192.0.2.1:1")
	if w.Code != http.StatusOK {
		t.Fatalf("badge %s: %d %s", target, w.Code, w.Body)
	}
	return w.Body.String()
}

func badgeIsLive(body string) bool {
	return strings.Contains(body, `data-mudcast-status="live"`) && strings.Contains(body, "LIVE · 1 stream")
}

// registerBadgeStream registers a published stream whose MUD claim is mud.
// Its display name and slug are set to values no listing uses, so they can
// only produce a match through the paths a case exercises explicitly.
func registerBadgeStream(t *testing.T, h *Hub, id, mud string, meta ...func(*mudcast.StreamMeta)) {
	t.Helper()
	m := testMeta(id, 0, true)
	m.MUD, m.MUDName, m.Slug = mud, "Unrelated Display Name", ""
	for _, f := range meta {
		f(&m)
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: m}); err != nil {
		t.Fatal(err)
	}
}

// Every way a producer names its MUD must light the right badge and no other:
// slug, domain, Telnet host:port (Mudlet), bare host (proxy), TLS port, a
// bare name, or nothing but the stream's own slug/display name.
func TestBadgeMatchingTransportMatrix(t *testing.T) {
	store := badgeStore(t)
	cases := []struct {
		needle, mud string // badge path segment; the stream's mud claim
		slug, name  string // only read when mud is empty
		wantLive    bool
	}{
		{needle: "market", mud: "market", wantLive: true},
		{needle: "market", mud: "MARKET.EXAMPLE.", wantLive: true},
		{needle: "market", mud: "play.market.example:4000", wantLive: true},
		{needle: "market", mud: "Play.Market.Example:4000", wantLive: true},
		{needle: "market", mud: "play.market.example", wantLive: true},
		{needle: "market", mud: "play.market.example:7778", wantLive: true},
		// A port nobody lists is not the MUD. The first-DNS-label fallback
		// must not rescue either claim: the market listing owns this slug.
		{needle: "market", mud: "play.market.example:23"},
		{needle: "market", mud: "market.evil.example"},
		{needle: "market.example", mud: "market.evil.example"},
		// The badge needle may itself be the domain or a Telnet endpoint.
		{needle: "market.example", mud: "market", wantLive: true},
		{needle: "market.example", mud: "play.market.example:4000", wantLive: true},
		{needle: "play.market.example", mud: "market", wantLive: true},
		{needle: "play.market.example", mud: "play.market.example:7778", wantLive: true},
		{needle: "play.market.example:4000", mud: "market", wantLive: true},
		{needle: "play.market.example:4000", mud: "play.market.example", wantLive: true},
		// Another MUD's streams never light the badge.
		{needle: "market", mud: "rival.example"},
		{needle: "market", mud: "play.rival.example:4000"},
		{needle: "rival", mud: "market.example"},
		{needle: "rival", mud: "play.market.example:4000"},
		{needle: "rival", mud: "rival.example", wantLive: true},
		{needle: "rival", mud: "play.rival.example:4000", wantLive: true},
		// A bare display name shared by two listings is ambiguous and lights
		// both, exactly as policy enforcement resolves it.
		{needle: "market", mud: "Market MUD", wantLive: true},
		{needle: "rival", mud: "Market MUD", wantLive: true},
		{needle: "open", mud: "Market MUD"},
		// Without a mud claim only the stream's own slug and name count.
		{needle: "market", slug: "market", wantLive: true},
		{needle: "market", slug: "play.market.example"},
		{needle: "realmsoflegend", name: "Realms of Legend", wantLive: true},
		{needle: "market", name: "Market MUD"},                                      // slugifies to "marketmud"
		{needle: "market", slug: "market", name: "Unrelated", mud: "rival.example"}, // a mud claim decides
	}
	for i, tc := range cases {
		h := New(Config{Directory: store})
		registerBadgeStream(t, h, fmt.Sprintf("s%d", i), tc.mud, func(m *mudcast.StreamMeta) {
			m.Slug, m.MUDName = tc.slug, tc.name
		})
		body := badgeSVG(t, h, tc.needle)
		if got := badgeIsLive(body); got != tc.wantLive {
			t.Errorf("case %d: badge %q for stream mud=%q slug=%q name=%q: live=%v, want %v\n%s",
				i, tc.needle, tc.mud, tc.slug, tc.name, got, tc.wantLive, body)
		}
	}
}

// With no listing owning the slug, a stream whose claim starts with that
// label lights the badge; deeper labels and the TLD do not count.
func TestBadgeUnlistedFirstLabelFallback(t *testing.T) {
	h := New(Config{Directory: badgeStore(t)})
	registerBadgeStream(t, h, "u1", "avalon.example")
	registerBadgeStream(t, h, "u2", "Realms-of-Legend.example")
	for needle, wantLive := range map[string]bool{
		"avalon": true, "Avalon": true, "realmsoflegend": true,
		"legend": false, "example": false, "open": false,
	} {
		if got := badgeIsLive(badgeSVG(t, h, needle)); got != wantLive {
			t.Errorf("unlisted badge %q: live=%v, want %v", needle, got, wantLive)
		}
	}
}

// Badges read published state only: a delayed stream lights nothing before
// its publication start, then every matching transport and viewer counts.
func TestBadgeDelayedStreamNotLive(t *testing.T) {
	clk := newFakeClock(badgeCrawledAt)
	h := New(Config{Now: clk.Now, Directory: badgeStore(t)})
	registerBadgeStream(t, h, "delayed", "market", func(m *mudcast.StreamMeta) { m.DelaySec = 60 })

	clk.Advance(59 * time.Second)
	if body := badgeSVG(t, h, "market"); strings.Contains(body, "LIVE") || !strings.Contains(body, `data-mudcast-status="verified"`) {
		t.Fatalf("delayed stream lit the badge 1s before t_pub:\n%s", body)
	}
	if body := badgeSVG(t, h, "play.market.example:4000"); strings.Contains(body, "LIVE") {
		t.Fatalf("delayed stream lit the Telnet-endpoint badge 1s before t_pub:\n%s", body)
	}

	clk.Advance(time.Second)
	if body := badgeSVG(t, h, "market"); !badgeIsLive(body) {
		t.Fatalf("stream not live at its publication start:\n%s", body)
	}

	viewer, _, err := h.Subscribe("delayed")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Unsubscribe(viewer)
	registerBadgeStream(t, h, "proxy", "play.market.example")
	if body := badgeSVG(t, h, "market.example"); !strings.Contains(body, "LIVE · 2 streams (1 watching)") {
		t.Fatalf("streams and viewers not aggregated:\n%s", body)
	}
}

// Every badge carries a machine-readable status and crawl state in both
// styles, and the desc adds policy_checked_at when the hub has verified it.
func TestBadgeStatesAndMetadata(t *testing.T) {
	h := New(Config{Directory: badgeStore(t)})
	crawled := badgeCrawledAt.Format(time.RFC3339)
	checked := badgeCheckedAt.Format(time.RFC3339)
	cases := []struct {
		needle, wantStatus, wantText, wantCrawled, wantDesc string
		wantPolicyChecked                                   bool
	}{
		{needle: "market", wantStatus: "verified", wantText: "verified · watch live", wantCrawled: crawled,
			wantDesc: "last_crawled: " + crawled + "; policy_checked_at: " + checked, wantPolicyChecked: true},
		{needle: "market.example", wantStatus: "verified", wantText: "verified · watch live", wantCrawled: crawled,
			wantDesc: "last_crawled: " + crawled + "; policy_checked_at: " + checked, wantPolicyChecked: true},
		{needle: "open", wantStatus: "listed", wantText: "watch live", wantCrawled: crawled,
			wantDesc: "last_crawled: " + crawled},
		{needle: "rival", wantStatus: "pending", wantText: "pending · never crawled", wantCrawled: "",
			wantDesc: "last_crawled: never"},
		{needle: "ghost", wantStatus: "unlisted", wantText: "watch live", wantCrawled: "",
			wantDesc: "last_crawled: unknown (unlisted)"},
	}
	for _, tc := range cases {
		for _, style := range []string{"flat", "broadcast"} {
			body := badgeSVG(t, h, tc.needle, "style="+style)
			for _, want := range []string{
				`data-mudcast-status="` + tc.wantStatus + `"`,
				`data-last-crawled="` + tc.wantCrawled + `"`,
				`>` + tc.wantText + `<`,
				`<desc>status: ` + tc.wantStatus + "; " + tc.wantDesc + `</desc>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("badge %q (%s) lacks %q:\n%s", tc.needle, style, want, body)
				}
			}
			if has := strings.Contains(body, "policy_checked_at"); has != tc.wantPolicyChecked {
				t.Errorf("badge %q (%s) policy_checked_at present=%v, want %v", tc.needle, style, has, tc.wantPolicyChecked)
			}
		}
	}

	// The flat shield is the default style.
	if body := badgeSVG(t, h, "rival"); !strings.Contains(body, `height="20"`) || strings.Contains(body, `height="28"`) {
		t.Fatalf("default style is not flat:\n%s", body)
	}

	// Malformed slugs are refused before any lookup.
	w := serveAdmission(h, "GET", "/v1/muds/a%20b/badge.svg", "", "192.0.2.1:1")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"invalid_slug"`) {
		t.Fatalf("invalid slug: %d %s", w.Code, w.Body)
	}
}
