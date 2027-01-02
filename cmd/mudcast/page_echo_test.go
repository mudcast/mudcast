package main

import (
	"strings"
	"testing"
)

// Regression tests for the sender-side page echo leak reported in
// /tmp/mc-team28/playev/REPORT.md: the generic heuristic profile recognised the
// incoming page ("Bob pages: x") but not the sender's own echo, so a private
// reply published after the delay and landed in late-joiner snapshots.
//
// Every line below is synthesised from the engine sources; no game was
// contacted. The two "run-confirmed" forms are verbatim from the report, the
// rest are variants of the same command's output.
//
//	PennMUSH 1.8.8  src/speech.c do_page, src/bsd.c do_page_port
//	Evennia  6.1.0  evennia/commands/default/comms.py CmdPage
//
// Evennia colour codes (|c..|n) reach the wire as ANSI SGR sequences, and its
// proxy ran --encoding utf8 while the PennMUSH proxy ran --encoding latin1.

// outgoingPageEchoes are sender echoes that carry the private page text.
var outgoingPageEchoes = []struct{ name, line string }{
	// Run-confirmed (REPORT.md tell_reply.outgoing_echo_classified_private_by_filter).
	{"pennmush", "You paged Bob with 'meet me at the fountain'"},
	{"evennia", "You paged Bob with: 'meet me at the fountain'."},
	// PennMUSH itemises the target list ("A", "A and B", "A, B and C").
	{"pennmush two targets", "You paged Bob and Carol with 'meet me at the fountain'"},
	{"pennmush three targets", "You paged Bob, Carol and Dave with 'meet me at the fountain'"},
	// PennMUSH pose pages (page Bob=:waves) echo "Long distance to <targets>: <pose>".
	{"pennmush pose page", "Long distance to Bob: Alice waves"},
	{"pennmush pose page to a connecting player", "Long distance to a connecting player: Alice waves"},
	// Evennia wraps names in |c (online) or |C (offline) colour, comma-joins targets.
	{"evennia ansi name", "You paged \x1b[36mBob\x1b[0m with: 'meet me at the fountain'."},
	{"evennia offline target", "You paged \x1b[96mBob\x1b[0m with: 'meet me at the fountain'."},
	{"evennia two targets", "You paged \x1b[36mBob\x1b[0m, \x1b[36mCarol\x1b[0m with: 'meet me at the fountain'."},
	// Evennia page/last (no space after the colon) and the tell alias of page.
	{"evennia page/last", "You last paged \x1b[36mBob\x1b[0m:meet me at the fountain"},
	{"evennia tell alias", "You paged Bob with: 'meet me at the fountain'."},
}

// publicControls are page-adjacent lines that carry no private text and must
// keep publishing (an unclassified verdict, as everywhere in this filter).
var publicControls = []struct{ name, line string }{
	{"room output", "The sun rises."},
	{"page idiom", "You turn the page."},
	{"page idiom 2", "You read page 3 of the book."},
	{"pages idiom", "The pages of the ancient tome flutter."},
	{"evennia offline note", "Bob is offline. They will see your message if they list their pages later."},
	{"evennia page/last empty", "You haven't paged anyone yet."},
	{"evennia page/list empty", "You haven't sent or received any pages yet."},
	{"long distance, unanchored", "The long distance to the coast took all day."},
}

func TestOutgoingPageEchoFiltered(t *testing.T) {
	for _, c := range outgoingPageEchoes {
		t.Run(c.name, func(t *testing.T) {
			for _, enc := range []string{"latin1", "utf-8"} {
				f := NewTelnetFilter(enc)
				if got := filtered(f, c.line+"\r\n"); got != "" {
					t.Errorf("[%s] outgoing page echo leaked as %q", enc, got)
				}
				// The ##test rehearsal path must agree with live capture.
				if v, _ := f.ClassifyLine(stripANSI([]byte(c.line))); v != VerdictPrivate {
					t.Errorf("[%s] ClassifyLine = %s, want PRIVATE", enc, v)
				}
				// Suppression must not stick: the next public line still publishes.
				if got := filtered(f, publicControls[0].line+"\r\n"); got == "" {
					t.Errorf("[%s] public line suppressed after page echo", enc)
				}
			}
		})
	}
}

func TestOutgoingPageEchoSplitAcrossChunks(t *testing.T) {
	for _, c := range []struct {
		name   string
		chunks []string
	}{
		{"evennia", []string{"You pa", "ged \x1b[3", "6mBob\x1b[0m with", ": 'meet me", " at the foun", "tain'.\r\n"}},
		{"pennmush", []string{"You paged Bob ", "with 'meet me ", "at the fountain'\r\n"}},
		{"pennmush pose", []string{"Long dis", "tance to Bob: Alice ", "waves\r\n"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := NewTelnetFilter("utf-8")
			for _, chunk := range c.chunks {
				if got := filtered(f, chunk); got != "" {
					t.Fatalf("chunk %q leaked %q", chunk, got)
				}
			}
			if got := filtered(f, "The sun rises.\r\n"); got == "" {
				t.Fatal("public line suppressed after split page echo")
			}
		})
	}
}

// TestOutgoingPageEchoNotCapturedBySession mirrors
// tell_reply.outgoing_reply_not_published at the proxy capture boundary: the
// generic (auto-selected) profile must queue nothing for the echo while the
// session is live, and a following public line must still be queued.
func TestOutgoingPageEchoNotCapturedBySession(t *testing.T) {
	for _, c := range []struct{ name, mud, encoding, echo string }{
		{"evennia", "evennia", "utf-8", "You paged \x1b[36mBob\x1b[0m with: 'meet me at the fountain'.\r\n"},
		{"pennmush", "pennmush", "latin1", "You paged Bob with 'meet me at the fountain'\r\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			filter, err := NewTelnetFilterWithProfile(c.encoding, c.mud, "")
			if err != nil {
				t.Fatal(err)
			}
			if filter.PrivacyProfileName() != "generic" {
				t.Fatalf("profile = %q, want generic", filter.PrivacyProfileName())
			}
			s := &proxySession{
				cfg:     ProxyConfig{MUD: c.mud, HubURL: "http://127.0.0.1:1"},
				client:  &bufConn{},
				filter:  filter,
				eventCh: make(chan capturedEvent, 16),
				ctrlCh:  make(chan controlAction, 1),
			}
			s.live = true

			s.capture([]byte(c.echo))
			if n := len(s.eventCh); n != 0 {
				t.Fatalf("%d frame(s) queued for outgoing page echo: %q", n, (<-s.eventCh).ev.Raw)
			}

			s.capture([]byte("The sun rises.\r\n"))
			if n := len(s.eventCh); n != 1 {
				t.Fatalf("public line after page echo: %d frame(s) queued, want 1", n)
			}
			if got := string((<-s.eventCh).ev.Raw); strings.TrimSpace(got) != "The sun rises." {
				t.Fatalf("queued %q", got)
			}
		})
	}
}

func TestOutgoingPageEchoPublicControls(t *testing.T) {
	for _, c := range publicControls {
		t.Run(c.name, func(t *testing.T) {
			f := NewTelnetFilter("utf-8")
			if got := filtered(f, c.line+"\r\n"); got == "" {
				t.Errorf("public control %q over-filtered", c.line)
			}
			if v, reason := f.ClassifyLine(c.line); v != VerdictPublic {
				t.Errorf("public control %q classified %s (%s)", c.line, v, reason)
			}
		})
	}
}
