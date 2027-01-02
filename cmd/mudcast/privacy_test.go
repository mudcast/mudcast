package main

import (
	"bytes"
	"net"
	"strings"
	"testing"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestGMCPFieldAllowlist(t *testing.T) {
	f := NewTelnetFilter("utf-8")
	evs := f.Feed(gmcpPacket("Char.Status", `{"level":3,"name":"Secretname","fullname":"Sir Secretname","gold":9}`))
	if len(evs) != 1 || string(evs[0].Data) != `{"level":3}` {
		t.Fatalf("private Char.Status members leaked: %+v", evs)
	}
	for _, payload := range []string{`{"name":"Secretname"}`, `["Secretname"]`, `"Secretname"`, `{}`} {
		if evs := f.Feed(gmcpPacket("Char.Status", payload)); len(evs) != 0 {
			t.Errorf("payload %s should be dropped, got %s", payload, evs[0].Data)
		}
	}
}

func TestExtendedPrivateAndSecretLines(t *testing.T) {
	for _, line := range []string{
		"Bob tells you telepathically: x", "[tell] Bob: x", "Bob (private): x", "Group: meet north",
		"You say to the party, 'x'", "Email address: ", "Password> ", "What is your e-mail? ",
		"token mc_ingest_abc123", "Authorization: Bearer abcdefghijklmnop1234",
	} {
		if !isPrivateLine(line) && !isPasswordPrompt(line) {
			t.Errorf("not filtered: %q", line)
		}
	}
	for _, line := range []string{"The standard bearer waves.", "A group of orcs arrives.", "You read the mail."} {
		if isPrivateLine(line) || isPasswordPrompt(line) {
			t.Errorf("over-filtered: %q", line)
		}
	}
}

func TestLocalRehearsalAndBlackoutClip(t *testing.T) {
	client := &bufConn{}
	s := &proxySession{cfg: ProxyConfig{MUD: "m", HubURL: "http://127.0.0.1:1", AllowClips: true}, client: client, ctrlCh: make(chan controlAction, 1)}

	s.handleLocalCommand("##preview My title")
	s.handleLocalCommand("##test Bob tells you: hi")
	s.handleLocalCommand("##test The sun rises.")
	s.live, s.mask = true, mudcast.MaskBlackout
	s.handleLocalCommand("##clip x")

	out := client.out.String()
	for _, want := range []string{`title "My title"`, "nothing was sent", "FILTERED", "SHARED", "blackout is active"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if len(s.ctrlCh) != 0 {
		t.Error("clip marker queued during blackout")
	}
}

// bufConn captures local proxy messages; only Write is used.
type bufConn struct {
	net.Conn
	out bytes.Buffer
}

func (b *bufConn) Write(p []byte) (int, error) { return b.out.Write(p) }

func TestPunctuationOutgoingAndNonEnglishFiltered(t *testing.T) {
	for _, line := range []string{
		"Party—Ana: hi", "PARTY: Ana says hi", "[Party—] Ana: hi", "Ana [Guild] : hi",
		"You whisper to Bob, 'x'", "You page Bob: x", "You reply to Bob: x",
		"You send Bob a tell: x", "You say to the clan, 'x'",
		"Anna sagt dir: 'geheim'", "Anna flüstert dir zu: 'geheim'", "Du sagst zu Anna: 'x'",
		"Marie te dit : secret", "Marie chuchote à ton oreille : secret",
		"Ana te dice: secreto", "Le dices a Ana: secreto",
		"Anna ti dice: segreto", "Anna sussurra: segreto",
	} {
		if got := filtered(NewTelnetFilter("utf-8"), line+"\r\n"); got != "" {
			t.Errorf("%q leaked as %q", line, got)
		}
	}
	for _, line := range []string{
		"The guide says the road is safe.", "You say hello to the guard.",
		"Ana dice que el camino es seguro.", "A group of orcs arrives.",
	} {
		if got := filtered(NewTelnetFilter("utf-8"), line+"\r\n"); got == "" {
			t.Errorf("public %q over-filtered", line)
		}
	}
}

func TestANSISplitAcrossChunksStillFiltered(t *testing.T) {
	f := NewTelnetFilter("latin1")
	filtered(f, "\x1b[3")
	filtered(f, "1mBob tells")
	if got := filtered(f, "\x1b[0m you: secret\r\n"); got != "" {
		t.Fatalf("ANSI-split tell leaked: %q", got)
	}
}

func TestPrivacyProfileResolutionAndFilter(t *testing.T) {
	for _, c := range []struct{ mud, explicit, want string }{
		{"aardmud.org:4000", "", "groupchat"},
		{"darkpawns.org", "", "groupchat"},
		{"mud.example:4000", "", "generic"},
		{"mud.example", "clan", "clan"},
		{"mud.example", "GroupChat", "groupchat"},
		{"", "default", "generic"},
	} {
		p, err := resolvePrivacyProfile(c.mud, c.explicit)
		if err != nil || p.Name != c.want {
			t.Errorf("resolve(%q,%q) = %q,%v want %q", c.mud, c.explicit, p.Name, err, c.want)
		}
	}
	if _, err := resolvePrivacyProfile("mud.example", "nope"); err == nil {
		t.Fatal("unknown profile accepted")
	}
	if _, err := NewProxy(ProxyConfig{UpstreamAddr: "mud.example:4000", HubURL: "http://127.0.0.1:8787", PrivacyProfile: "nope"}); err == nil {
		t.Fatal("NewProxy accepted unknown privacy profile")
	}
	f, err := NewTelnetFilterWithProfile("utf-8", "aardmud.org:4000", "")
	if err != nil || f.PrivacyProfileName() != "groupchat" {
		t.Fatalf("auto profile: %v %q", err, f.PrivacyProfileName())
	}
	for _, line := range []string{"[Fellowship] A: hi", "Fellowship—A: hi", "You say to the fellowship, 'x'"} {
		if got := filtered(f, line+"\r\n"); got != "" {
			t.Errorf("profile line %q leaked as %q", line, got)
		}
	}
	if got := filtered(NewTelnetFilter("utf-8"), "[Fellowship] A: hi\r\n"); got == "" {
		t.Error("generic filter should share [Fellowship] (profile-only vocabulary)")
	}
}

func TestLostFramingWarnsPlayerOnce(t *testing.T) {
	client := &bufConn{}
	s := &proxySession{
		cfg:     ProxyConfig{MUD: "m", HubURL: "http://127.0.0.1:1"},
		client:  client,
		filter:  NewTelnetFilter("latin1"),
		eventCh: make(chan capturedEvent, 16),
		ctrlCh:  make(chan controlAction, 1),
	}
	s.capture([]byte{telnetIAC, telnetSB, teloptMCCP2, telnetIAC, telnetSE})
	s.capture([]byte("more\r\n"))
	out := client.out.String()
	if !strings.Contains(out, "capture paused: compression/framing lost; NOTHING is being broadcast") {
		t.Fatalf("missing lost-framing warning: %q", out)
	}
	if n := strings.Count(out, "capture paused"); n != 1 {
		t.Fatalf("warning repeated %d times: %q", n, out)
	}
	if !s.filter.Lost() {
		t.Fatal("Lost() is false after MCCP subnegotiation")
	}
}

func TestRehearsalClassification(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runRehearsal([]string{"-privacy-profile", "groupchat"}, strings.NewReader("Bob tells you: x\nThe sun rises.\n[Fellowship] A: hi\n"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("rehearsal exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"nothing is sent", "heuristic", "cannot be recalled", `privacy profile "groupchat"`, "PRIVATE: Bob tells you: x", "PUBLIC: The sun rises. (unclassified)", "PRIVATE: [Fellowship] A: hi"} {
		if !strings.Contains(out, want) {
			t.Errorf("rehearsal output missing %q:\n%s", want, out)
		}
	}
	if code := runRehearsal([]string{"-privacy-profile", "nope"}, strings.NewReader("x\n"), &bytes.Buffer{}, &bytes.Buffer{}); code != 2 {
		t.Errorf("unknown profile rehearsal exit = %d, want 2", code)
	}
	if rest, found := extractRehearsalFlag([]string{"-hub", "x", "--rehearsal", "-privacy-profile", "clan"}); !found || len(rest) != 4 {
		t.Errorf("extractRehearsalFlag = %v,%v", rest, found)
	}
	client := &bufConn{}
	s := &proxySession{cfg: ProxyConfig{MUD: "m", HubURL: "http://127.0.0.1:1"}, client: client, ctrlCh: make(chan controlAction, 1)}
	s.handleLocalCommand("##rehearsal Bob tells you: x")
	s.handleLocalCommand("##rehearsal The sun rises.")
	loc := client.out.String()
	for _, want := range []string{"PRIVATE", "FILTERED", "PUBLIC (unclassified)", "SHARED", "cannot be recalled"} {
		if !strings.Contains(loc, want) {
			t.Errorf("##rehearsal output missing %q:\n%s", want, loc)
		}
	}
}

// The consent text before pairing states that the broadcast is public and
// listed by default: anyone can watch, and the stream appears in the hub's
// live channel list. The unlisted choice is named as a choice made in the
// browser, after the public default, never as what approval does.
func TestConsentStatesPublicListing(t *testing.T) {
	client := &bufConn{}
	s := &proxySession{cfg: ProxyConfig{MUD: "m", HubURL: "http://127.0.0.1:1", Char: "Hero", DelaySec: 30}, client: client, ctrlCh: make(chan controlAction, 1)}

	s.handleLocalCommand("##preview My title")

	out := client.out.String()
	for _, want := range []string{
		"Before you approve, this will be public on http://127.0.0.1:1",
		"Visibility: PUBLIC by default. Anyone can watch, and the stream is listed on the hub's live channels and public stream list while it is live.",
		"choose Unlisted instead: only people with the link can watch, and nothing is listed",
		"cannot be recalled",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if strings.Index(out, "PUBLIC by default") > strings.Index(out, "choose Unlisted instead") {
		t.Error("the public default must be stated before the unlisted choice")
	}
	if strings.Contains(out, "anyone with the link") {
		t.Error("consent text understates listing as link-only")
	}
}

// The line printed when the hub accepts the stream reports the visibility the
// hub approved: an unlisted stream says it is link-only and unlisted.
func TestLiveLineReportsApprovedVisibility(t *testing.T) {
	client := &bufConn{}
	s := &proxySession{cfg: ProxyConfig{MUD: "m", HubURL: "http://127.0.0.1:1", Char: "Hero", DelaySec: 30}, client: client, ctrlCh: make(chan controlAction, 1)}
	s.sendLiveLine(mudcast.VisibilityUnlisted, "http://127.0.0.1:1/?stream=x", 30)
	s.sendLiveLine(mudcast.VisibilityPublic, "http://127.0.0.1:1/?stream=y", 30)
	s.sendLiveLine("", "http://127.0.0.1:1/?stream=z", 30)
	out := client.out.String()
	if !strings.Contains(out, "● LIVE, unlisted — Watch: http://127.0.0.1:1/?stream=x (delay 30s)") ||
		!strings.Contains(out, "Only people with this link can watch. It is not on the hub's live channels, stream list, clips or announcements.") {
		t.Errorf("unlisted live line missing in %q", out)
	}
	if strings.Count(out, "● LIVE — Watch:") != 2 {
		t.Errorf("public/unknown visibility should print the plain live line twice: %q", out)
	}
}
