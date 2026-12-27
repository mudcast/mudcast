package main

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func filtered(f *TelnetFilter, input string) string {
	var b strings.Builder
	for _, ev := range f.Feed([]byte(input)) {
		b.Write(ev.Raw)
		b.WriteString(ev.Pkg)
	}
	return b.String()
}

func TestPrivateLineVariants(t *testing.T) {
	for _, line := range []string{
		"[Party] A: hi", "(Group) A: hi", "A tells the group 'hi'", "A TELLS YOU 'hi'",
		"A tells you 'hi'", "You tell the party, 'hi'", "Pat tells the group, 'x'",
		"\x1b[31mA tells\x1b[0m  you: hi", "A whispers, 'x'", "Bob pages: x",
	} {
		if got := filtered(NewTelnetFilter("latin1"), line+"\r\n"); got != "" {
			t.Errorf("%q leaked as %q", line, got)
		}
	}
}

func TestFilterSplitWrappedAndOverlong(t *testing.T) {
	f := NewTelnetFilter("latin1")
	filtered(f, "Bob tells ")
	if evs := f.FlushIdle(); len(evs) != 0 {
		t.Fatalf("idle fragment flushed: %+v", evs)
	}
	if got := filtered(f, "you, 'secret\r\n"); got != "" {
		t.Fatalf("split tell leaked: %q", got)
	}
	if got := filtered(f, "wrapped secret'\r\n"); got != "" {
		t.Fatalf("wrapped tell leaked: %q", got)
	}
	if got := filtered(f, "You wave.\r\n"); got == "" {
		t.Fatal("public text did not resume")
	}
	if got := filtered(f, "A tells you "+strings.Repeat("x", 2*maxFilterLineBytes)+" secret\r\n"); got != "" {
		t.Fatalf("overlong private line leaked %d bytes", len(got))
	}
}

func TestEchoMalformedAndCompression(t *testing.T) {
	f := NewTelnetFilter("latin1")
	f.Feed([]byte{telnetIAC, telnetWILL, teloptEcho})
	if evs := f.Feed(gmcpPacket("Room.Info", `{"name":"x"}`)); len(evs) != 0 {
		t.Fatalf("GMCP during ECHO: %+v", evs)
	}
	f.Feed([]byte{telnetIAC, telnetWONT, teloptEcho})

	bad := string([]byte{telnetIAC, telnetSB, teloptGMCP}) + "Comm x" + string([]byte{telnetIAC, telnetGA}) + "secret\r\n"
	if got := filtered(f, bad); got != "" {
		t.Fatalf("malformed subnegotiation leaked %q", got)
	}
	f.Feed([]byte{telnetIAC, telnetSB, teloptMCCP2, telnetIAC, telnetSE})
	if got := filtered(f, "compressed junk\r\n"); got != "" {
		t.Fatalf("capture continued after lost framing: %q", got)
	}
}

type fakeProducer struct {
	mu       sync.Mutex
	sent     []string
	panicErr error
	gate     chan struct{} // EmitPanic waits here
}

func (p *fakeProducer) record(s string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, s)
	return nil
}
func (p *fakeProducer) log() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.sent, "|")
}
func (p *fakeProducer) EmitOutput(_ context.Context, raw []byte, _ string) error {
	return p.record(string(raw))
}
func (p *fakeProducer) EmitGMCP(_ context.Context, pkg string, _ any, _ string) error {
	return p.record(pkg)
}
func (p *fakeProducer) EmitMarker(context.Context, string, string) error { return p.record("marker") }
func (p *fakeProducer) EmitMask(_ context.Context, m string) error       { return p.record("mask:" + m) }
func (p *fakeProducer) EmitPanic(context.Context, string) error {
	<-p.gate
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.panicErr
}
func (p *fakeProducer) Close(context.Context, string) error { return p.record("close") }
func (p *fakeProducer) Done() <-chan struct{}               { return nil }
func (p *fakeProducer) Err() error                          { return nil }

func TestPanicRequiresConfirmation(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	out := newLineCollector(peer)
	cfg, err := (&ProxyConfig{UpstreamAddr: "mud.example:4000", StatusOut: io.Discard}).withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	s := newProxySession(context.Background(), cfg, client, nil)
	prod := &fakeProducer{panicErr: errors.New("ack timeout"), gate: make(chan struct{})}
	if !s.goLive(0, prod, "id", "watch", 30) {
		t.Fatal("goLive failed")
	}

	// Queued output is voided and capture closes before the hub answers.
	s.capture([]byte("queued secret\r\n"))
	s.handleLocalCommand("##panic")
	out.WaitFor(t, "NOT yet confirmed")
	s.capture([]byte("after panic\r\n"))
	for len(s.eventCh) > 0 {
		s.sendEvent(<-s.eventCh)
	}
	s.handleLocalCommand("##unmask")
	out.WaitFor(t, "locked in blackout")
	s.handleLocalCommand("##stop")
	out.WaitFor(t, "type ##stop again")

	prod.gate <- struct{}{}
	got := out.WaitFor(t, "PANIC NOT CONFIRMED")
	if strings.Contains(got, "PANIC confirmed") || prod.log() != "" || s.mask != mudcast.MaskBlackout {
		t.Fatalf("unsafe state: mask=%s sent=%q output=%s", s.mask, prod.log(), got)
	}

	prod.mu.Lock()
	prod.panicErr = nil
	prod.mu.Unlock()
	s.handleLocalCommand("##panic")
	prod.gate <- struct{}{}
	out.WaitFor(t, "PANIC confirmed")
	s.background.Wait()
}

func TestHubTransportAndConsentDefaults(t *testing.T) {
	for hubURL, ok := range map[string]bool{
		"http://127.0.0.1:8787": true, "http://[::1]:1": true, "http://localhost:1": true,
		"https://hub.example": true, "http://hub.example": false, "ws://10.0.0.5": false,
		"http://localhost.evil.example": false,
	} {
		p, err := NewProxy(ProxyConfig{UpstreamAddr: "mud.example:4000", HubURL: hubURL})
		if (err == nil) != ok {
			t.Errorf("%s: err=%v", hubURL, err)
		}
		if p != nil && (p.cfg.AllowClips || p.cfg.AllowVOD) {
			t.Error("sharing must be opt-in")
		}
	}
}

func TestEchoOffMidLineDropsRemainder(t *testing.T) {
	f := NewTelnetFilter("latin1")
	f.Feed([]byte{telnetIAC, telnetWILL, teloptEcho})
	f.Feed([]byte("Password: hun"))
	f.Feed([]byte{telnetIAC, telnetWONT, teloptEcho})
	if got := filtered(f, "ter2\r\n"); got != "" {
		t.Fatalf("password remainder leaked after ECHO off: %q", got)
	}
	if got := filtered(f, "You wave.\r\n"); got == "" {
		t.Fatal("public text did not resume after ECHO-off line")
	}
}

func TestDiscardLineAfterPromptFlush(t *testing.T) {
	f := NewTelnetFilter("latin1")
	filtered(f, "Bob is here>")
	f.FlushPrompt()
	f.DiscardLine()
	if got := filtered(f, " tail\r\n"); got != "" {
		t.Fatalf("pre-discard prompt remainder leaked: %q", got)
	}
	if got := filtered(f, "Next line\r\n"); got == "" {
		t.Fatal("public text did not resume after discarded line")
	}
}

func TestTellFromFormsFiltered(t *testing.T) {
	for _, line := range []string{
		"You receive a tell from Alice: 'secret'",
		"Alice sends you a tell: 'x'",
		"A tell from Bob: 'x'",
	} {
		if got := filtered(NewTelnetFilter("latin1"), line+"\r\n"); got != "" {
			t.Errorf("%q leaked as %q", line, got)
		}
	}
}

func TestHubURLUserinfoRejected(t *testing.T) {
	for _, u := range []string{"https://user:pass@hub.example", "http://user@127.0.0.1:8787"} {
		if _, err := NewProxy(ProxyConfig{UpstreamAddr: "mud.example:4000", HubURL: u}); err == nil {
			t.Errorf("%s: expected error", u)
		}
	}
}

func TestClientLineFilterLeadingSpaceCommand(t *testing.T) {
	var upstream strings.Builder
	var cmds []string
	lf := newClientLineFilter(&upstream, func(cmd string) { cmds = append(cmds, cmd) })
	feed := func(s string) {
		t.Helper()
		if err := lf.feed([]byte(s)); err != nil {
			t.Fatalf("feed %q: %v", s, err)
		}
	}
	feed(" ##panic\r\n")
	if len(cmds) != 1 || cmds[0] != "##panic" || upstream.String() != "" {
		t.Fatalf("leading-space panic not intercepted: cmds=%v upstream=%q", cmds, upstream.String())
	}
	feed(" look\r\n")
	if upstream.String() != " look\r\n" {
		t.Fatalf("leading-space public line mangled: %q", upstream.String())
	}
	feed(" # not a command\r\n")
	if upstream.String() != " look\r\n # not a command\r\n" {
		t.Fatalf("single-hash line mangled: %q", upstream.String())
	}
	feed(" ")
	feed("##stop\n")
	if len(cmds) != 2 || cmds[1] != "##stop" {
		t.Fatalf("chunk-split leading-space command missed: cmds=%v", cmds)
	}
}

func TestBlackoutVoidsQueuedAndPanicGuard(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	out := newLineCollector(peer)
	cfg, err := (&ProxyConfig{UpstreamAddr: "mud.example:4000", StatusOut: io.Discard}).withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	s := newProxySession(context.Background(), cfg, client, nil)
	prod := &fakeProducer{gate: make(chan struct{})}
	if !s.goLive(0, prod, "id", "watch", 30) {
		t.Fatal("goLive failed")
	}

	// Text queued before ##blackout must not reach the hub behind the mask.
	s.capture([]byte("queued secret\r\n"))
	s.handleLocalCommand("##blackout")
	select {
	case act := <-s.ctrlCh:
		s.sendControl(act)
	default:
		t.Fatal("blackout control not queued")
	}
	for len(s.eventCh) > 0 {
		s.sendEvent(<-s.eventCh)
	}
	if strings.Contains(prod.log(), "queued secret") {
		t.Fatalf("queued text leaked past blackout: %q", prod.log())
	}
	if s.mask != mudcast.MaskBlackout {
		t.Fatalf("mask=%s, want blackout", s.mask)
	}

	// Confirmed panic: toggles must not reopen capture; only ##unmask may.
	s.handleLocalCommand("##unmask")
	select {
	case act := <-s.ctrlCh:
		s.sendControl(act)
	default:
		t.Fatal("unmask control not queued")
	}
	s.handleLocalCommand("##panic")
	prod.gate <- struct{}{}
	out.WaitFor(t, "PANIC confirmed")
	s.background.Wait()

	s.handleLocalCommand("##mask")
	if len(s.ctrlCh) != 0 {
		t.Fatal("##mask after confirmed panic queued a mask change")
	}
	s.handleLocalCommand("##blackout")
	if len(s.ctrlCh) != 0 {
		t.Fatal("##blackout toggle after confirmed panic queued unmask")
	}
	out.WaitFor(t, "stays until you type ##unmask")
	s.handleLocalCommand("##unmask")
	select {
	case act := <-s.ctrlCh:
		if act.mask != mudcast.MaskNone {
			t.Fatalf("explicit unmask queued mask %q", act.mask)
		}
	default:
		t.Fatal("explicit ##unmask after confirmed panic was refused")
	}
}
