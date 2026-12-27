package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/hub"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

type mockMUDServer struct {
	ln       net.Listener
	mu       sync.Mutex
	received bytes.Buffer
	conns    []net.Conn
	connCh   chan net.Conn
}

func startMockMUD(t *testing.T) *mockMUDServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock mud: %v", err)
	}
	m := &mockMUDServer{
		ln:     ln,
		connCh: make(chan net.Conn, 4),
	}
	go m.acceptLoop()
	t.Cleanup(func() {
		_ = ln.Close()
		m.mu.Lock()
		for _, c := range m.conns {
			_ = c.Close()
		}
		m.mu.Unlock()
	})
	return m
}

func (m *mockMUDServer) acceptLoop() {
	for {
		c, err := m.ln.Accept()
		if err != nil {
			return
		}
		m.mu.Lock()
		m.conns = append(m.conns, c)
		m.mu.Unlock()
		select {
		case m.connCh <- c:
		default:
		}
		go func(conn net.Conn) {
			buf := make([]byte, 4096)
			for {
				n, err := conn.Read(buf)
				if n > 0 {
					m.mu.Lock()
					m.received.Write(buf[:n])
					m.mu.Unlock()
				}
				if err != nil {
					return
				}
			}
		}(c)
	}
}

func (m *mockMUDServer) Addr() string {
	return m.ln.Addr().String()
}

func (m *mockMUDServer) WaitConn(t *testing.T) net.Conn {
	t.Helper()
	select {
	case c := <-m.connCh:
		return c
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for proxy->MUD connection")
		return nil
	}
}

func (m *mockMUDServer) Received() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.received.String()
}

type lineCollector struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	notif chan struct{}
}

func newLineCollector(conn net.Conn) *lineCollector {
	lc := &lineCollector{
		notif: make(chan struct{}, 64),
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				lc.mu.Lock()
				lc.buf.Write(buf[:n])
				lc.mu.Unlock()
				select {
				case lc.notif <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return lc
}

func (lc *lineCollector) WaitFor(t *testing.T, substr string) string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		lc.mu.Lock()
		s := lc.buf.String()
		lc.mu.Unlock()
		if strings.Contains(s, substr) {
			return s
		}
		select {
		case <-lc.notif:
		case <-deadline:
			t.Fatalf("timed out waiting for %q in client output:\n%s", substr, s)
		}
	}
}

func (lc *lineCollector) Raw() []byte {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	out := make([]byte, lc.buf.Len())
	copy(out, lc.buf.Bytes())
	return out
}

func approveCodeHTTP(t *testing.T, srvURL, userCode, broadcaster string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{
		"user_code":   userCode,
		"broadcaster": broadcaster,
	})
	req, err := http.NewRequest(http.MethodPost, srvURL+"/v1/device/approve", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new approve req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", srvURL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("approve HTTP: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("approve status %d: %s", resp.StatusCode, string(raw))
	}
}

func waitEventually(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func gmcpPacket(pkg, jsonBody string) []byte {
	var b bytes.Buffer
	b.Write([]byte{telnetIAC, telnetSB, teloptGMCP})
	b.WriteString(pkg)
	b.WriteByte(' ')
	b.WriteString(jsonBody)
	b.Write([]byte{telnetIAC, telnetSE})
	return b.Bytes()
}

func TestProxyEndToEnd(t *testing.T) {
	h := hub.New(hub.Config{
		RequireAuth: true,
	})
	hubSrv := httptest.NewServer(h.Handler())
	defer hubSrv.Close()

	mudSrv := startMockMUD(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}

	proxy, err := NewProxy(ProxyConfig{
		ListenAddr:   ln.Addr().String(),
		UpstreamAddr: mudSrv.Addr(),
		HubURL:       hubSrv.URL,
		MUDName:      "MockMUD",
		Char:         "Zax",
		Title:        "Default Title",
		AllowClips:   true,
		DelaySec:     0,
		Encoding:     "latin1",
		PollInterval: 20 * time.Millisecond,
		PromptFlush:  30 * time.Millisecond,
		StatusOut:    io.Discard,
	})
	if err != nil {
		t.Fatalf("NewProxy: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proxyDone := make(chan error, 1)
	go func() {
		proxyDone <- proxy.Serve(ctx, ln)
	}()

	clientConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer clientConn.Close()
	collector := newLineCollector(clientConn)

	mudConn := mudSrv.WaitConn(t)

	// Normal client command goes through to MUD, and is never broadcast.
	if _, err := io.WriteString(clientConn, "look\r\n"); err != nil {
		t.Fatalf("write look: %v", err)
	}
	waitEventually(t, "MUD received look", func() bool {
		return strings.Contains(mudSrv.Received(), "look\r\n")
	})

	// ##help works locally and never reaches the MUD.
	if _, err := io.WriteString(clientConn, "##help\r\n"); err != nil {
		t.Fatalf("write ##help: %v", err)
	}
	collector.WaitFor(t, "##panic")

	// Start pairing via ##live.
	if _, err := io.WriteString(clientConn, "##live Exploring ExampleMUD\r\n"); err != nil {
		t.Fatalf("write ##live: %v", err)
	}
	out := collector.WaitFor(t, "Waiting for approval")

	codeRe := regexp.MustCompile(`Enter code: ([A-Z0-9]{3}-[A-Z0-9]{3})`)
	m := codeRe.FindStringSubmatch(out)
	if len(m) != 2 {
		t.Fatalf("failed to parse pairing code from:\n%s", out)
	}
	userCode := m[1]
	if !strings.Contains(out, hubSrv.URL+"/pair") {
		t.Fatalf("expected verification_uri %s/pair in output:\n%s", hubSrv.URL, out)
	}

	approveCodeHTTP(t, hubSrv.URL, userCode, "zax")

	liveOut := collector.WaitFor(t, "● LIVE")
	streamRe := regexp.MustCompile(`\?stream=([A-Za-z0-9_-]+)`)
	sm := streamRe.FindStringSubmatch(liveOut)
	if len(sm) != 2 {
		t.Fatalf("failed to parse WatchURL stream id from:\n%s", liveOut)
	}
	streamID := sm[1]

	// Verify capabilities declared on the hub.
	snap, err := h.Snapshot(streamID)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Meta.Capabilities.VerifiedMUD {
		t.Fatalf("expected VerifiedMUD=false for proxy")
	}
	if snap.Meta.Capabilities.PrivacyMode != mudcast.PrivacyHeuristic {
		t.Fatalf("expected PrivacyMode=%q, got %q", mudcast.PrivacyHeuristic, snap.Meta.Capabilities.PrivacyMode)
	}
	if snap.Meta.Capabilities.DelayEnforced {
		t.Fatalf("expected DelayEnforced=false for proxy")
	}
	if len(snap.Meta.Capabilities.Profiles) != 1 || snap.Meta.Capabilities.Profiles[0] != mudcast.ProfileBasic {
		t.Fatalf("unexpected profiles: %+v", snap.Meta.Capabilities.Profiles)
	}

	// Emit mixed MUD stream: ANSI public text, RFC 857 password prompt, GMCP, and private tells.
	var stream bytes.Buffer
	stream.WriteString("\x1b[1;36mMarket Square\x1b[0m\r\n")
	stream.Write([]byte{telnetIAC, telnetWILL, teloptEcho})
	stream.WriteString("Password: ")
	stream.Write([]byte{telnetIAC, telnetWONT, teloptEcho})
	stream.WriteString("\r\n")
	stream.Write(gmcpPacket("Char.Vitals", `{"hp":120,"maxhp":120,"mana":85}`))
	stream.Write(gmcpPacket("Room.Info", `{"num":3014,"name":"Market Square","zone":"Midgaard"}`))
	stream.Write(gmcpPacket("Comm.Channel", `{"chan":"tell","text":"private gmcp secret"}`))
	stream.WriteString("Alice tells you, 'meet at vault 9'\r\n")
	stream.WriteString("You tell Alice, 'omw'\r\n")
	stream.WriteString("Bob whispers to you, 'hidden phrase'\r\n")
	stream.WriteString("You whisper to Bob, 'acknowledged'\r\n")
	stream.WriteString("Carol tells your clan, 'secret raid'\r\n")
	stream.WriteString("You tell your clan, 'heading out'\r\n")
	stream.WriteString("You hit the goblin very hard.\r\n")

	if _, err := mudConn.Write(stream.Bytes()); err != nil {
		t.Fatalf("mudConn.Write: %v", err)
	}

	// Local client must receive the untouched raw bytes (including Password: and private tells).
	collector.WaitFor(t, "You hit the goblin very hard.")
	rawClient := collector.Raw()
	if !bytes.Contains(rawClient, []byte{telnetIAC, telnetWILL, teloptEcho}) {
		t.Fatalf("client did not receive untouched IAC WILL ECHO")
	}
	if !bytes.Contains(rawClient, []byte("Alice tells you, 'meet at vault 9'")) {
		t.Fatalf("client did not receive untouched private tell")
	}

	// Flush hub timeline and verify sanitized output & GMCP reached hub.
	waitEventually(t, "hub received public output and Char.Vitals", func() bool {
		h.Flush(time.Now().UTC().Add(time.Second))
		s, err := h.Snapshot(streamID)
		if err != nil {
			return false
		}
		joined := strings.Join(s.Scrollback, "")
		_, hasVitals := s.GMCPLatest["Char.Vitals"]
		_, hasRoom := s.GMCPLatest["Room.Info"]
		return strings.Contains(joined, "You hit the goblin very hard.") && hasVitals && hasRoom
	})

	snap, err = h.Snapshot(streamID)
	if err != nil {
		t.Fatalf("Snapshot after output: %v", err)
	}
	scroll := strings.Join(snap.Scrollback, "")
	if !strings.Contains(scroll, "\x1b[1;36mMarket Square\x1b[0m") {
		t.Fatalf("expected ANSI public output in scrollback, got %q", scroll)
	}
	for _, forbidden := range []string{
		"Password:",
		"Alice tells you",
		"You tell Alice",
		"whispers to you",
		"You whisper to Bob",
		"tells your clan",
		"You tell your clan",
		"look",
	} {
		if strings.Contains(scroll, forbidden) {
			t.Fatalf("forbidden text %q leaked into hub scrollback: %q", forbidden, scroll)
		}
	}
	if _, leaked := snap.GMCPLatest["Comm.Channel"]; leaked {
		t.Fatalf("private Comm.Channel GMCP leaked to hub!")
	}
	if string(snap.GMCPLatest["Char.Vitals"]) != `{"hp":120,"maxhp":120,"mana":85}` {
		t.Fatalf("unexpected Char.Vitals: %s", string(snap.GMCPLatest["Char.Vitals"]))
	}

	// Test ##mask toggles map -> none, redacting Room.Info.
	if _, err := io.WriteString(clientConn, "##mask\r\n"); err != nil {
		t.Fatalf("write ##mask: %v", err)
	}
	collector.WaitFor(t, "Mask mode: map")
	waitEventually(t, "hub mask=map", func() bool {
		h.Flush(time.Now().UTC().Add(time.Second))
		s, _ := h.Snapshot(streamID)
		return s.Mask == mudcast.MaskMap
	})
	snap, _ = h.Snapshot(streamID)
	if _, ok := snap.GMCPLatest["Room.Info"]; ok {
		t.Fatalf("expected Room.Info redacted under map mask")
	}

	if _, err := io.WriteString(clientConn, "##mask\r\n"); err != nil {
		t.Fatalf("write ##mask toggle off: %v", err)
	}
	collector.WaitFor(t, "Mask mode: none")
	waitEventually(t, "hub mask=none", func() bool {
		h.Flush(time.Now().UTC().Add(time.Second))
		s, _ := h.Snapshot(streamID)
		return s.Mask == mudcast.MaskNone
	})

	// Test ##clip prints clip URL and adds marker.
	if _, err := io.WriteString(clientConn, "##clip Goblin Victory\r\n"); err != nil {
		t.Fatalf("write ##clip: %v", err)
	}
	clipOut := collector.WaitFor(t, "not saved")
	if !strings.Contains(clipOut, "save it from the viewer's published window") {
		t.Fatalf("clip output must point at the viewer's published window:\n%s", clipOut)
	}
	if !strings.Contains(clipOut, hubSrv.URL+"/?stream="+streamID) {
		t.Fatalf("unexpected clip watch URL output:\n%s", clipOut)
	}
	if strings.Contains(clipOut, "/clip.mcast") {
		t.Fatalf("clip output must not point at the raw .mcast export:\n%s", clipOut)
	}

	// Test ##blackout and ##unmask.
	if _, err := io.WriteString(clientConn, "##blackout\r\n"); err != nil {
		t.Fatalf("write ##blackout: %v", err)
	}
	collector.WaitFor(t, "Mask mode: blackout")
	waitEventually(t, "hub mask=blackout", func() bool {
		h.Flush(time.Now().UTC().Add(time.Second))
		s, _ := h.Snapshot(streamID)
		return s.Mask == mudcast.MaskBlackout
	})

	if _, err := io.WriteString(clientConn, "##unmask\r\n"); err != nil {
		t.Fatalf("write ##unmask: %v", err)
	}
	waitEventually(t, "hub mask=none after unmask", func() bool {
		h.Flush(time.Now().UTC().Add(time.Second))
		s, _ := h.Snapshot(streamID)
		return s.Mask == mudcast.MaskNone
	})

	// Test ##panic enters blackout immediately.
	if _, err := io.WriteString(clientConn, "##panic\r\n"); err != nil {
		t.Fatalf("write ##panic: %v", err)
	}
	collector.WaitFor(t, "PANIC confirmed")
	waitEventually(t, "hub blackout after panic", func() bool {
		s, _ := h.Snapshot(streamID)
		return s.Mask == mudcast.MaskBlackout
	})

	// Test ##stop closes producer cleanly.
	if _, err := io.WriteString(clientConn, "##stop\r\n"); err != nil {
		t.Fatalf("write ##stop: %v", err)
	}
	collector.WaitFor(t, "Stream stopped.")
	waitEventually(t, "hub state=ended", func() bool {
		h.Flush(time.Now().UTC().Add(time.Second))
		s, _ := h.Snapshot(streamID)
		return s.State == "ended"
	})

	// Verify ZERO local ## commands ever reached the mock MUD.
	mudGot := mudSrv.Received()
	for _, cmd := range []string{"##help", "##live", "##mask", "##clip", "##blackout", "##unmask", "##panic", "##stop"} {
		if strings.Contains(mudGot, cmd) {
			t.Fatalf("local command %q leaked to upstream MUD! MUD received:\n%q", cmd, mudGot)
		}
	}
	if mudGot != "look\r\n" {
		t.Fatalf("expected mock MUD to receive only %q, got %q", "look\r\n", mudGot)
	}

	cancel()
	if err := <-proxyDone; err != nil {
		t.Fatalf("proxy.Serve returned error: %v", err)
	}
}

func TestProxyPanicPurgesDelayRing(t *testing.T) {
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	var clkMu sync.Mutex
	clkNow := func() time.Time {
		clkMu.Lock()
		defer clkMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clkMu.Lock()
		now = now.Add(d)
		clkMu.Unlock()
	}

	h := hub.New(hub.Config{
		RequireAuth: true,
		Now:         clkNow,
	})
	hubSrv := httptest.NewServer(h.Handler())
	defer hubSrv.Close()

	mudSrv := startMockMUD(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	proxy, err := NewProxy(ProxyConfig{
		ListenAddr:   ln.Addr().String(),
		UpstreamAddr: mudSrv.Addr(),
		HubURL:       hubSrv.URL,
		DelaySec:     30,
		AllowClips:   true,
		PollInterval: 20 * time.Millisecond,
		PromptFlush:  30 * time.Millisecond,
		StatusOut:    io.Discard,
	})
	if err != nil {
		t.Fatalf("NewProxy: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = proxy.Serve(ctx, ln) }()

	clientConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer clientConn.Close()
	collector := newLineCollector(clientConn)
	mudConn := mudSrv.WaitConn(t)

	_, _ = io.WriteString(clientConn, "##live Delay Test\r\n")
	out := collector.WaitFor(t, "Enter code:")
	m := regexp.MustCompile(`Enter code: ([A-Z0-9]{3}-[A-Z0-9]{3})`).FindStringSubmatch(out)
	if len(m) != 2 {
		t.Fatalf("missing user code in %s", out)
	}
	approveCodeHTTP(t, hubSrv.URL, m[1], "zax")
	liveOut := collector.WaitFor(t, "● LIVE")
	sm := regexp.MustCompile(`\?stream=([A-Za-z0-9_-]+)`).FindStringSubmatch(liveOut)
	if len(sm) != 2 {
		t.Fatalf("missing stream id in %s", liveOut)
	}
	streamID := sm[1]

	// Send sensitive line that sits inside the 30s unpublished delay ring.
	if _, err := io.WriteString(mudConn, "Accidental IP 10.20.30.40 leaked!\r\n"); err != nil {
		t.Fatalf("mudConn.Write: %v", err)
	}
	collector.WaitFor(t, "Accidental IP 10.20.30.40 leaked!")

	// Wait until the frame is in the hub's unpublished ring by giving the emitter a moment,
	// while still at t=0 (unpublished).
	time.Sleep(100 * time.Millisecond)

	// Hit ##panic before 30s elapses.
	if _, err := io.WriteString(clientConn, "##panic\r\n"); err != nil {
		t.Fatalf("write ##panic: %v", err)
	}
	collector.WaitFor(t, "PANIC confirmed")

	waitEventually(t, "hub blackout from panic", func() bool {
		s, _ := h.Snapshot(streamID)
		return s.Mask == mudcast.MaskBlackout
	})

	// Advance past the 30s delay window and flush: the purged line must NEVER appear.
	advance(60 * time.Second)
	h.Flush(clkNow())

	_, frames, err := h.ExportClip(streamID)
	if err != nil {
		t.Fatalf("ExportClip: %v", err)
	}
	for _, f := range frames {
		if strings.Contains(string(f.Data), "10.20.30.40") {
			t.Fatalf("panicked unpublished output leaked into published frames: %s", string(f.Data))
		}
	}
}

func TestTelnetFilterUnit(t *testing.T) {
	f := NewTelnetFilter("latin1")

	// Split private tell across chunks + ANSI colors.
	evs := f.Feed([]byte("\x1b[33mBob tells "))
	if len(evs) != 0 {
		t.Fatalf("expected 0 events before newline, got %d", len(evs))
	}
	evs = f.Feed([]byte("you, 'secret'\x1b[0m\r\n"))
	if len(evs) != 0 {
		t.Fatalf("expected private tell to be dropped, got %d events", len(evs))
	}

	// Heuristic password prompt without IAC WILL ECHO.
	_ = f.Feed([]byte("\x1b[31mPassword:\x1b[0m "))
	evs = f.FlushPrompt()
	if len(evs) != 0 {
		t.Fatalf("expected password prompt to be dropped, got %d", len(evs))
	}
	// Echoed password line right after prompt should also be dropped.
	evs = f.Feed([]byte("hunter2\r\n"))
	if len(evs) != 0 {
		t.Fatalf("expected echoed password line to be dropped, got %d", len(evs))
	}
	// Normal text resumes cleanly.
	evs = f.Feed([]byte("Welcome back!\r\n"))
	if len(evs) != 1 || string(evs[0].Raw) != "Welcome back!\r\n" {
		t.Fatalf("expected normal text after password, got %+v", evs)
	}

	// IAC GA flushes prompt without newline.
	evs = f.Feed([]byte("<100H 50M> \xff\xf9"))
	if len(evs) != 1 || string(evs[0].Raw) != "<100H 50M> " {
		t.Fatalf("expected IAC GA prompt flush, got %+v", evs)
	}

	// Split GMCP with Latin-1 character (0xE9 = 'é').
	evs = f.Feed([]byte{telnetIAC, telnetSB, teloptGMCP})
	evs = append(evs, f.Feed([]byte("Room.Info {\"name\":\"Caf\xe9\"}"))...)
	evs = append(evs, f.Feed([]byte{telnetIAC, telnetSE})...)
	if len(evs) != 1 || evs[0].Kind != EventGMCP || evs[0].Pkg != "Room.Info" {
		t.Fatalf("expected Room.Info GMCP event, got %+v", evs)
	}
	if string(evs[0].Data) != `{"name":"Café"}` {
		t.Fatalf("expected UTF-8 normalized GMCP JSON, got %s", string(evs[0].Data))
	}

	// Char.Status is allowlisted; Comm.Channel is dropped.
	evs = f.Feed(gmcpPacket("Char.Status", `{"level":10}`))
	evs = append(evs, f.Feed(gmcpPacket("Comm.Channel", `{"msg":"hi"}`))...)
	if len(evs) != 1 || evs[0].Pkg != "Char.Status" {
		t.Fatalf("expected only Char.Status, got %+v", evs)
	}
}

func TestClientLineFilterSplitPackets(t *testing.T) {
	var upstream bytes.Buffer
	var cmds []string
	lf := newClientLineFilter(&upstream, func(cmd string) {
		cmds = append(cmds, cmd)
	})

	chunks := [][]byte{
		[]byte("#"),
		[]byte("#li"),
		[]byte("ve My Stream\r"),
		[]byte("\n"),
		[]byte("#1 chat line\r\n"),
		{telnetIAC, telnetDO, teloptGMCP},
		[]byte("##stop\r\n"),
		[]byte("north\r\n"),
	}
	for _, ch := range chunks {
		if err := lf.feed(ch); err != nil {
			t.Fatalf("feed error: %v", err)
		}
	}
	if err := lf.flushEOF(); err != nil {
		t.Fatalf("flushEOF: %v", err)
	}

	if len(cmds) != 2 || cmds[0] != "##live My Stream" || cmds[1] != "##stop" {
		t.Fatalf("unexpected local commands: %+v", cmds)
	}
	expectedUpstream := append([]byte("#1 chat line\r\n"), telnetIAC, telnetDO, teloptGMCP)
	expectedUpstream = append(expectedUpstream, []byte("north\r\n")...)
	if !bytes.Equal(upstream.Bytes(), expectedUpstream) {
		t.Fatalf("unexpected upstream bytes:\ngot:  %x\nwant: %x", upstream.Bytes(), expectedUpstream)
	}
}

func TestClientLineFilterDeclinesMCCP(t *testing.T) {
	var upstream bytes.Buffer
	lf := newClientLineFilter(&upstream, nil)

	// Feed split and inline MCCP1/2/3 negotiations alongside normal options and text.
	chunks := [][]byte{
		{telnetIAC},
		{telnetDO, teloptMCCP2},
		{telnetIAC, telnetDO, teloptMCCP1},
		{telnetIAC, telnetDO, teloptMCCP3},
		{telnetIAC, telnetWILL, teloptMCCP3},
		{telnetIAC, telnetDO, teloptGMCP},
		[]byte("look\r\n"),
	}
	for _, ch := range chunks {
		if err := lf.feed(ch); err != nil {
			t.Fatalf("feed error: %v", err)
		}
	}
	if err := lf.flushEOF(); err != nil {
		t.Fatalf("flushEOF: %v", err)
	}

	want := []byte{
		telnetIAC, telnetDONT, teloptMCCP2,
		telnetIAC, telnetDONT, teloptMCCP1,
		telnetIAC, telnetDONT, teloptMCCP3,
		telnetIAC, telnetWONT, teloptMCCP3,
		telnetIAC, telnetDO, teloptGMCP,
	}
	want = append(want, []byte("look\r\n")...)
	if !bytes.Equal(upstream.Bytes(), want) {
		t.Fatalf("unexpected upstream bytes:\ngot:  %x\nwant: %x", upstream.Bytes(), want)
	}
}

func TestCLISubcommandsAndDefaults(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"version"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "mudcast ") {
		t.Fatalf("version failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"help"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "mudcast proxy") {
		t.Fatalf("help failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"proxy"}, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 on missing host:port, got %d", code)
	}

	p, err := NewProxy(ProxyConfig{UpstreamAddr: "examplemud.org:4000"})
	if err != nil {
		t.Fatalf("NewProxy defaults: %v", err)
	}
	if p.cfg.MUD != "examplemud.org" {
		t.Fatalf("expected default MUD host 'examplemud.org', got %q", p.cfg.MUD)
	}
	if p.cfg.ListenAddr != defaultListenAddr || p.cfg.HubURL != defaultHubURL || p.cfg.Encoding != "latin1" {
		t.Fatalf("unexpected defaults: %+v", p.cfg)
	}
}

func TestProxyTLSUpstream(t *testing.T) {
	// Verify TLS dial path against an in-process self-signed TLS listener or invalid cert check.
	// Using tls.Dialer confirms -tls selects TLS transport cleanly.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// Accept one TCP connection and write plaintext (invalid TLS) so TLS handshake fails cleanly.
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.WriteString(c, "NOT TLS\r\n")
	}()

	p, err := NewProxy(ProxyConfig{
		UpstreamAddr: ln.Addr().String(),
		TLS:          true,
	})
	if err != nil {
		t.Fatalf("NewProxy: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := p.dialUpstream(ctx)
	if err == nil {
		_ = conn.Close()
		t.Fatal("expected TLS handshake error against plaintext server")
	}
	var recErr tls.RecordHeaderError
	_ = fmt.Sprint(recErr)
	_ = bufio.NewReader
}
