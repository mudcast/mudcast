package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	defaultListenAddr = "127.0.0.1:7777"
	defaultHubURL     = "http://127.0.0.1:8787"
	defaultDelaySec   = 30
	defaultEncoding   = "latin1"
	defaultPromptWait = 150 * time.Millisecond
	emitQueueCap      = 1024
)

// ProxyConfig configures a mudcast local Telnet/TLS proxy instance.
type ProxyConfig struct {
	ListenAddr   string
	UpstreamAddr string
	TLS          bool
	HubURL       string
	MUD          string
	MUDName      string
	Char         string
	Title        string
	DelaySec     int
	Encoding     string

	// Optional overrides for testing.
	HTTPClient   *http.Client
	PollInterval time.Duration
	PromptFlush  time.Duration
	StatusOut    io.Writer
}

func (c *ProxyConfig) withDefaults() (ProxyConfig, error) {
	cfg := *c
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = defaultListenAddr
	}
	if strings.TrimSpace(cfg.HubURL) == "" {
		cfg.HubURL = defaultHubURL
	}
	cfg.HubURL = strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	if _, err := ingestWSURL(cfg.HubURL); err != nil {
		return cfg, fmt.Errorf("invalid -hub URL %q: %w", cfg.HubURL, err)
	}

	host, port, err := net.SplitHostPort(strings.TrimSpace(cfg.UpstreamAddr))
	if err != nil || host == "" || port == "" {
		return cfg, fmt.Errorf("upstream address must be <host:port>, got %q", cfg.UpstreamAddr)
	}
	cfg.UpstreamAddr = net.JoinHostPort(host, port)
	if strings.TrimSpace(cfg.MUD) == "" {
		cfg.MUD = host
	}
	if cfg.DelaySec < 0 {
		cfg.DelaySec = 0
	}
	enc, ok := normalizeEncoding(cfg.Encoding)
	if !ok {
		return cfg, fmt.Errorf("unsupported -encoding %q (use latin1 or utf-8)", cfg.Encoding)
	}
	cfg.Encoding = enc
	if cfg.PromptFlush <= 0 {
		cfg.PromptFlush = defaultPromptWait
	}
	if cfg.StatusOut == nil {
		cfg.StatusOut = os.Stderr
	}
	return cfg, nil
}

func normalizeEncoding(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "latin1", "iso-8859-1":
		return "latin1", true
	case "utf-8", "utf8":
		return "utf-8", true
	case "cp1252":
		return "cp1252", true
	default:
		return "", false
	}
}

func ingestWSURL(hubURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(hubURL))
	if err != nil {
		return "", err
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("missing host")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/ingest"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// Proxy accepts local MUD client connections, relays transparently to an upstream MUD,
// intercepts local ## commands, and streams sanitized output/GMCP to a MUDcast hub.
type Proxy struct {
	cfg ProxyConfig
}

// NewProxy validates cfg and constructs a Proxy.
func NewProxy(cfg ProxyConfig) (*Proxy, error) {
	norm, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	return &Proxy{cfg: norm}, nil
}

// ListenAndServe binds cfg.ListenAddr and serves local client connections until ctx is cancelled.
func (p *Proxy) ListenAndServe(ctx context.Context) error {
	ln, err := net.Listen("tcp", p.cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", p.cfg.ListenAddr, err)
	}
	return p.Serve(ctx, ln)
}

// Serve accepts local MUD client connections on ln until ctx is cancelled.
func (p *Proxy) Serve(ctx context.Context, ln net.Listener) error {
	defer ln.Close()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		clientConn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return fmt.Errorf("accept on %s: %w", ln.Addr(), err)
		}

		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			p.handleClient(ctx, c)
		}(clientConn)
	}
}

func (p *Proxy) handleClient(parentCtx context.Context, clientConn net.Conn) {
	defer clientConn.Close()

	dialCtx, dialCancel := context.WithTimeout(parentCtx, 10*time.Second)
	upstreamConn, err := p.dialUpstream(dialCtx)
	dialCancel()
	if err != nil {
		_, _ = fmt.Fprintf(clientConn, "\r\n[mudcast] Failed to connect to %s: %v\r\n", p.cfg.UpstreamAddr, err)
		return
	}
	defer upstreamConn.Close()

	sess := newProxySession(parentCtx, p.cfg, clientConn, upstreamConn)
	sess.run()
}

func (p *Proxy) dialUpstream(ctx context.Context) (net.Conn, error) {
	netDialer := &net.Dialer{Timeout: 10 * time.Second}
	if p.cfg.TLS {
		tlsDialer := &tls.Dialer{NetDialer: netDialer}
		return tlsDialer.DialContext(ctx, "tcp", p.cfg.UpstreamAddr)
	}
	return netDialer.DialContext(ctx, "tcp", p.cfg.UpstreamAddr)
}

type emitterActionKind int

const (
	actRawBytes emitterActionKind = iota
	actSetProducer
	actClearProducer
	actMask
	actMarker
	actPanic
	actStop
)

type emitterAction struct {
	kind     emitterActionKind
	raw      []byte
	prod     *mudcast.Producer
	gen      uint64
	mask     string
	label    string
	markKind string
	reason   string
	done     chan struct{}
}

type proxySession struct {
	ctx      context.Context
	cancel   context.CancelFunc
	cfg      ProxyConfig
	client   net.Conn
	upstream net.Conn

	clientWriteMu sync.Mutex
	emitCh        chan emitterAction

	ctrlMu        sync.Mutex
	gen           uint64
	pairingActive bool
	pairingCancel context.CancelFunc
	userCode      string
	verifyURI     string
	live          bool
	streamID      string
	watchURL      string
	mask          string
}

func newProxySession(parentCtx context.Context, cfg ProxyConfig, client, upstream net.Conn) *proxySession {
	ctx, cancel := context.WithCancel(parentCtx)
	return &proxySession{
		ctx:      ctx,
		cancel:   cancel,
		cfg:      cfg,
		client:   client,
		upstream: upstream,
		emitCh:   make(chan emitterAction, emitQueueCap),
		mask:     mudcast.MaskNone,
	}
}

func (s *proxySession) run() {
	defer s.cancel()

	// Close sockets when session context ends to unblock Read loops.
	go func() {
		<-s.ctx.Done()
		_ = s.client.Close()
		_ = s.upstream.Close()
	}()

	emitterDone := make(chan struct{})
	go func() {
		defer close(emitterDone)
		s.emitterLoop()
	}()

	var relayWG sync.WaitGroup
	relayWG.Add(2)

	// Server -> Client: forward exact bytes untouched, copy to FIFO filter/emitter.
	go func() {
		defer relayWG.Done()
		defer s.cancel()
		s.pumpServerToClient()
	}()

	// Client -> Server: intercept ## commands on line boundaries; never capture stdin for broadcast.
	go func() {
		defer relayWG.Done()
		defer s.cancel()
		s.pumpClientToServer()
	}()

	relayWG.Wait()

	s.ctrlMu.Lock()
	if s.pairingCancel != nil {
		s.pairingCancel()
	}
	s.ctrlMu.Unlock()

	close(s.emitCh)
	<-emitterDone
}

func (s *proxySession) sendLocal(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	msg = strings.ReplaceAll(msg, "\r\n", "\n")
	msg = strings.ReplaceAll(msg, "\n", "\r\n")
	if !strings.HasSuffix(msg, "\r\n") {
		msg += "\r\n"
	}
	s.clientWriteMu.Lock()
	_, _ = io.WriteString(s.client, msg)
	s.clientWriteMu.Unlock()
}

func (s *proxySession) writeClientRaw(b []byte) error {
	s.clientWriteMu.Lock()
	defer s.clientWriteMu.Unlock()
	for len(b) > 0 {
		n, err := s.client.Write(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func (s *proxySession) pumpServerToClient() {
	buf := make([]byte, 8192)
	for {
		n, err := s.upstream.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if werr := s.writeClientRaw(chunk); werr != nil {
				return
			}
			cp := make([]byte, n)
			copy(cp, chunk)
			select {
			case s.emitCh <- emitterAction{kind: actRawBytes, raw: cp}:
			default:
				// Never block the TCP relay if the hub WebSocket stalls.
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *proxySession) pumpClientToServer() {
	lf := newClientLineFilter(s.upstream, s.handleLocalCommand)
	buf := make([]byte, 4096)
	for {
		n, err := s.client.Read(buf)
		if n > 0 {
			if ferr := lf.feed(buf[:n]); ferr != nil {
				return
			}
		}
		if err != nil {
			_ = lf.flushEOF()
			return
		}
	}
}

func (s *proxySession) emitterLoop() {
	filter := NewTelnetFilter(s.cfg.Encoding)
	var activeProd *mudcast.Producer
	var activeGen uint64

	promptTimer := time.NewTimer(s.cfg.PromptFlush)
	if !promptTimer.Stop() {
		select {
		case <-promptTimer.C:
		default:
		}
	}
	defer promptTimer.Stop()

	resetPromptTimer := func() {
		if !promptTimer.Stop() {
			select {
			case <-promptTimer.C:
			default:
			}
		}
		if filter.HasPendingLine() {
			promptTimer.Reset(s.cfg.PromptFlush)
		}
	}

	emitEvents := func(events []FilterEvent) {
		if activeProd == nil || len(events) == 0 {
			return
		}
		for _, ev := range events {
			emitCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			var err error
			switch ev.Kind {
			case EventOutput:
				err = activeProd.EmitOutput(emitCtx, ev.Raw, "")
			case EventGMCP:
				err = activeProd.EmitGMCP(emitCtx, ev.Pkg, ev.Data, "")
			}
			cancel()
			if err != nil {
				return
			}
		}
	}

	closeActive := func(reason string) {
		if activeProd == nil {
			return
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = activeProd.Close(closeCtx, reason)
		cancel()
		activeProd = nil
	}

	for {
		select {
		case act, ok := <-s.emitCh:
			if !ok {
				closeActive("disconnect")
				return
			}
			switch act.kind {
			case actRawBytes:
				events := filter.Feed(act.raw)
				emitEvents(events)
				resetPromptTimer()

			case actSetProducer:
				closeActive("stopped")
				activeProd = act.prod
				activeGen = act.gen

			case actClearProducer:
				if act.gen == activeGen {
					activeProd = nil
				}

			case actMask:
				if activeProd != nil && act.gen == activeGen {
					emitCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
					_ = activeProd.EmitMask(emitCtx, act.mask)
					cancel()
				}

			case actMarker:
				if activeProd != nil && act.gen == activeGen {
					emitCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
					_ = activeProd.EmitMarker(emitCtx, act.label, act.markKind)
					cancel()
				}

			case actPanic:
				if activeProd != nil && act.gen == activeGen {
					emitCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
					_ = activeProd.EmitPanic(emitCtx, act.reason)
					cancel()
				}

			case actStop:
				if act.gen == activeGen {
					closeActive("stopped")
				}
				if act.done != nil {
					close(act.done)
				}
			}

		case <-promptTimer.C:
			events := filter.FlushPrompt()
			emitEvents(events)
		}
	}
}

func (s *proxySession) enqueueControl(act emitterAction) bool {
	select {
	case s.emitCh <- act:
		return true
	case <-s.ctx.Done():
		return false
	}
}

func (s *proxySession) handleLocalCommand(rawLine string) {
	line := strings.TrimSpace(rawLine)
	if !strings.HasPrefix(line, "##") {
		return
	}
	body := strings.TrimSpace(strings.TrimPrefix(line, "##"))
	cmd, arg, _ := strings.Cut(body, " ")
	cmd = strings.ToLower(strings.TrimSpace(cmd))
	arg = strings.TrimSpace(arg)

	switch cmd {
	case "live":
		s.cmdLive(arg)
	case "mask":
		s.cmdMask(mudcast.MaskMap, true)
	case "blackout":
		s.cmdMask(mudcast.MaskBlackout, true)
	case "unmask":
		s.cmdMask(mudcast.MaskNone, false)
	case "panic":
		s.cmdPanic()
	case "clip":
		s.cmdClip(arg)
	case "stop":
		s.cmdStop()
	case "help", "":
		s.cmdHelp()
	default:
		s.sendLocal("[mudcast] Unknown command ##%s. Type ##help for available commands.", cmd)
	}
}

func (s *proxySession) cmdHelp() {
	s.sendLocal("%s", strings.Join([]string{
		"[mudcast] Local commands (swallowed before reaching the MUD):",
		"  ##live [title]     Start device pairing and go live",
		"  ##mask             Toggle room/map masking (map / none)",
		"  ##blackout         Toggle full blackout masking (blackout / none)",
		"  ##unmask           Clear masking (none)",
		"  ##panic            Purge unpublished delay buffer and enter blackout",
		"  ##clip [title]     Save a clip marker and show clip URL",
		"  ##stop             Stop streaming or cancel pairing",
		"  ##help             Show this help",
	}, "\n"))
}

func (s *proxySession) cmdLive(titleArg string) {
	s.ctrlMu.Lock()
	if s.live {
		watch := s.watchURL
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Already live: %s", watch)
		return
	}
	if s.pairingActive {
		code := s.userCode
		uri := s.verifyURI
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Pairing already in progress. Enter code %s at %s", code, uri)
		return
	}
	s.gen++
	myGen := s.gen
	s.pairingActive = true
	pairCtx, pairCancel := context.WithCancel(s.ctx)
	s.pairingCancel = pairCancel
	s.ctrlMu.Unlock()

	title := strings.TrimSpace(titleArg)
	if title == "" {
		title = strings.TrimSpace(s.cfg.Title)
	}
	if title == "" {
		mudLabel := s.cfg.MUDName
		if mudLabel == "" {
			mudLabel = s.cfg.MUD
		}
		title = fmt.Sprintf("%s via mudcast proxy", mudLabel)
	}

	reqCtx, reqCancel := context.WithTimeout(pairCtx, 10*time.Second)
	codeResp, err := mudcast.RequestDeviceCode(reqCtx, s.cfg.HTTPClient, s.cfg.HubURL, mudcast.DeviceCodeRequest{
		MUD:             s.cfg.MUD,
		MUDName:         s.cfg.MUDName,
		Character:       s.cfg.Char,
		Title:           title,
		BroadcasterType: mudcast.BroadcasterHuman,
	})
	reqCancel()
	if err != nil {
		s.clearPairing(myGen)
		s.sendLocal("[mudcast] Pairing failed: %v", err)
		return
	}

	s.ctrlMu.Lock()
	if s.gen == myGen && s.pairingActive {
		s.userCode = codeResp.UserCode
		s.verifyURI = codeResp.VerificationURI
	}
	s.ctrlMu.Unlock()

	s.sendLocal("[mudcast] Pair your stream at: %s", codeResp.VerificationURI)
	s.sendLocal("[mudcast] Enter code: %s (expires in %ds)", codeResp.UserCode, codeResp.ExpiresIn)
	if codeResp.VerificationURIComplete != "" {
		s.sendLocal("[mudcast] Direct link: %s", codeResp.VerificationURIComplete)
	}
	s.sendLocal("[mudcast] Waiting for approval...")

	go s.pollAndConnect(pairCtx, myGen, title, codeResp)
}

func (s *proxySession) clearPairing(myGen uint64) {
	s.ctrlMu.Lock()
	if s.gen == myGen {
		s.pairingActive = false
		if s.pairingCancel != nil {
			s.pairingCancel()
			s.pairingCancel = nil
		}
		s.userCode = ""
		s.verifyURI = ""
	}
	s.ctrlMu.Unlock()
}

func (s *proxySession) pollAndConnect(pairCtx context.Context, myGen uint64, title string, codeResp *mudcast.DeviceCodeResponse) {
	defer func() {
		s.ctrlMu.Lock()
		if s.gen == myGen {
			s.pairingActive = false
			s.pairingCancel = nil
		}
		s.ctrlMu.Unlock()
	}()

	interval := s.cfg.PollInterval
	if interval <= 0 {
		sec := codeResp.Interval
		if sec <= 0 {
			sec = 2
		}
		interval = time.Duration(sec) * time.Second
	}

	expiresIn := codeResp.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 300
	}
	deadline := time.Now().Add(time.Duration(expiresIn) * time.Second)

	var tokResp *mudcast.DeviceTokenResponse
	for {
		if time.Now().After(deadline) {
			s.sendLocal("[mudcast] Pairing code expired. Type ##live to try again.")
			return
		}
		timer := time.NewTimer(interval)
		select {
		case <-pairCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		pollCtx, cancel := context.WithTimeout(pairCtx, 10*time.Second)
		resp, err := mudcast.PollDeviceToken(pollCtx, s.cfg.HTTPClient, s.cfg.HubURL, codeResp.DeviceCode)
		cancel()
		if err != nil {
			if pairCtx.Err() != nil {
				return
			}
			continue
		}
		if resp.AccessToken != "" {
			tokResp = resp
			break
		}
		switch resp.Error {
		case "", "authorization_pending":
			continue
		case "slow_down":
			interval += time.Second
			continue
		default:
			s.sendLocal("[mudcast] Pairing failed (%s): %s", resp.Error, resp.ErrorDescription)
			return
		}
	}

	wsURL, err := ingestWSURL(s.cfg.HubURL)
	if err != nil {
		s.sendLocal("[mudcast] Invalid hub URL: %v", err)
		return
	}

	streamID := tokResp.StreamID
	if streamID == "" {
		streamID = fmt.Sprintf("proxy-%d", time.Now().UnixNano())
	}

	meta := mudcast.StreamMeta{
		StreamID:        streamID,
		Title:           title,
		MUD:             s.cfg.MUD,
		MUDName:         s.cfg.MUDName,
		Broadcaster:     tokResp.Broadcaster,
		BroadcasterType: mudcast.BroadcasterHuman,
		Character:       s.cfg.Char,
		Capabilities: mudcast.Capabilities{
			VerifiedMUD:   false,
			PrivacyMode:   mudcast.PrivacyHeuristic,
			DelayEnforced: false,
			Profiles:      []string{mudcast.ProfileBasic},
		},
		Retention: mudcast.RetentionPolicy{
			AllowClips: true,
			AllowVOD:   true,
		},
		Term: mudcast.TermConfig{
			Cols:           80,
			Rows:           28,
			SourceEncoding: s.cfg.Encoding,
		},
		DelaySec: s.cfg.DelaySec,
	}

	dialCtx, dialCancel := context.WithTimeout(pairCtx, 10*time.Second)
	prod, err := mudcast.DialWSWithToken(dialCtx, wsURL, tokResp.AccessToken, meta)
	dialCancel()
	if err != nil {
		if pairCtx.Err() != nil {
			return
		}
		s.sendLocal("[mudcast] Failed to connect to hub ingest: %v", err)
		return
	}

	welcome := prod.Welcome()
	watchURL := resolveWatchURL(s.cfg.HubURL, welcome.WatchURL, welcome.StreamID)

	s.ctrlMu.Lock()
	if pairCtx.Err() != nil || s.gen != myGen {
		s.ctrlMu.Unlock()
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = prod.Close(closeCtx, "stopped")
		cancel()
		return
	}
	s.pairingActive = false
	s.pairingCancel = nil
	s.live = true
	s.streamID = welcome.StreamID
	s.watchURL = watchURL
	s.mask = mudcast.MaskNone
	s.ctrlMu.Unlock()

	if !s.enqueueControl(emitterAction{kind: actSetProducer, prod: prod, gen: myGen}) {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = prod.Close(closeCtx, "stopped")
		cancel()
		return
	}

	s.sendLocal("[mudcast] ● LIVE — Watch: %s (delay %ds)", watchURL, welcome.EffectiveDelay)

	go s.watchProducerDone(prod, myGen)
}

func (s *proxySession) watchProducerDone(prod *mudcast.Producer, myGen uint64) {
	select {
	case <-s.ctx.Done():
		return
	case <-prod.Done():
	}

	s.ctrlMu.Lock()
	wasUnexpected := s.live && s.gen == myGen
	if wasUnexpected {
		s.live = false
		s.gen++
	}
	s.ctrlMu.Unlock()

	if wasUnexpected {
		_ = s.enqueueControl(emitterAction{kind: actClearProducer, gen: myGen})
		if err := prod.Err(); err != nil {
			s.sendLocal("[mudcast] Hub disconnected (%v). Stream ended; type ##live to reconnect.", err)
		} else {
			s.sendLocal("[mudcast] Hub disconnected. Stream ended; type ##live to reconnect.")
		}
	}
}

func (s *proxySession) cmdMask(target string, toggle bool) {
	s.ctrlMu.Lock()
	if !s.live {
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Not live. Type ##live to start streaming.")
		return
	}
	next := target
	if toggle && s.mask == target {
		next = mudcast.MaskNone
	}
	s.mask = next
	myGen := s.gen
	s.ctrlMu.Unlock()

	if s.enqueueControl(emitterAction{kind: actMask, mask: next, gen: myGen}) {
		s.sendLocal("[mudcast] Mask mode: %s", next)
	}
}

func (s *proxySession) cmdPanic() {
	s.ctrlMu.Lock()
	if !s.live {
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Not live. Type ##live to start streaming.")
		return
	}
	s.mask = mudcast.MaskBlackout
	myGen := s.gen
	s.ctrlMu.Unlock()

	if s.enqueueControl(emitterAction{kind: actPanic, reason: "user panic", gen: myGen}) {
		s.sendLocal("[mudcast] PANIC: unpublished delay buffer purged; stream is now in blackout. Type ##unmask when safe.")
	}
}

func (s *proxySession) cmdClip(title string) {
	s.ctrlMu.Lock()
	if !s.live {
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Not live. Type ##live to start streaming.")
		return
	}
	streamID := s.streamID
	myGen := s.gen
	s.ctrlMu.Unlock()

	label := strings.TrimSpace(title)
	if label == "" {
		label = "Highlight"
	}
	if s.enqueueControl(emitterAction{kind: actMarker, label: label, markKind: "clip", gen: myGen}) {
		clipURL := s.cfg.HubURL + "/v1/streams/" + url.PathEscape(streamID) + "/clip.mcast"
		s.sendLocal("[mudcast] Clip marker saved (%q): %s", label, clipURL)
	}
}

func (s *proxySession) cmdStop() {
	s.ctrlMu.Lock()
	if s.pairingActive {
		cancel := s.pairingCancel
		s.pairingActive = false
		s.pairingCancel = nil
		s.gen++
		s.ctrlMu.Unlock()
		if cancel != nil {
			cancel()
		}
		s.sendLocal("[mudcast] Pairing cancelled.")
		return
	}
	if !s.live {
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Not currently streaming.")
		return
	}
	myGen := s.gen
	s.live = false
	s.gen++
	s.ctrlMu.Unlock()

	done := make(chan struct{})
	if s.enqueueControl(emitterAction{kind: actStop, gen: myGen, done: done}) {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		case <-s.ctx.Done():
		}
		s.sendLocal("[mudcast] Stream stopped.")
	}
}

func resolveWatchURL(hubURL, watchURL, streamID string) string {
	base := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	w := strings.TrimSpace(watchURL)
	if w == "" {
		return base + "/?stream=" + url.QueryEscape(streamID)
	}
	if strings.HasPrefix(w, "http://") || strings.HasPrefix(w, "https://") {
		return w
	}
	if !strings.HasPrefix(w, "/") {
		w = "/" + w
	}
	return base + w
}

type clientLineState int

const (
	clLineStart clientLineState = iota
	clSawOneHash
	clLocalCmd
	clPassthrough
	clIAC
	clIACNeg
	clIACSB
	clIACSBIAC
)

const maxLocalCmdBytes = 4096

// clientLineFilter forwards client->server bytes transparently while intercepting
// line-initial ## commands before a single byte can reach the upstream MUD.
type clientLineFilter struct {
	upstream io.Writer
	onCmd    func(string)

	state     clientLineState
	iacReturn clientLineState
	iacCmd    byte
	skipLF    bool
	cmdBuf    []byte
	outBuf    bytes.Buffer
}

func newClientLineFilter(upstream io.Writer, onCmd func(string)) *clientLineFilter {
	return &clientLineFilter{
		upstream: upstream,
		onCmd:    onCmd,
		state:    clLineStart,
	}
}

func (f *clientLineFilter) feed(chunk []byte) error {
	f.outBuf.Reset()

	for _, b := range chunk {
		switch f.state {
		case clLineStart:
			if f.skipLF && b == '\n' {
				f.skipLF = false
				continue
			}
			f.skipLF = false

			switch b {
			case telnetIAC:
				f.iacReturn = clLineStart
				f.state = clIAC
			case '\r', '\n':
				f.outBuf.WriteByte(b)
			case '#':
				f.state = clSawOneHash
			default:
				f.outBuf.WriteByte(b)
				f.state = clPassthrough
			}

		case clSawOneHash:
			if b == '#' {
				f.cmdBuf = f.cmdBuf[:0]
				f.state = clLocalCmd
				continue
			}
			f.outBuf.WriteByte('#')
			switch b {
			case telnetIAC:
				f.iacReturn = clPassthrough
				f.state = clIAC
			case '\r', '\n':
				f.outBuf.WriteByte(b)
				f.state = clLineStart
			default:
				f.outBuf.WriteByte(b)
				f.state = clPassthrough
			}

		case clLocalCmd:
			switch b {
			case '\n':
				if err := f.flushOut(); err != nil {
					return err
				}
				cmd := "##" + string(f.cmdBuf)
				f.cmdBuf = f.cmdBuf[:0]
				f.state = clLineStart
				if f.onCmd != nil {
					f.onCmd(cmd)
				}
			case '\r':
				if err := f.flushOut(); err != nil {
					return err
				}
				cmd := "##" + string(f.cmdBuf)
				f.cmdBuf = f.cmdBuf[:0]
				f.skipLF = true
				f.state = clLineStart
				if f.onCmd != nil {
					f.onCmd(cmd)
				}
			default:
				if len(f.cmdBuf) < maxLocalCmdBytes {
					f.cmdBuf = append(f.cmdBuf, b)
				}
			}

		case clPassthrough:
			switch b {
			case telnetIAC:
				f.iacReturn = clPassthrough
				f.state = clIAC
			case '\r', '\n':
				f.outBuf.WriteByte(b)
				f.state = clLineStart
			default:
				f.outBuf.WriteByte(b)
			}

		case clIAC:
			switch b {
			case telnetWILL, telnetWONT, telnetDO, telnetDONT:
				f.iacCmd = b
				f.state = clIACNeg
			case telnetSB:
				f.outBuf.WriteByte(telnetIAC)
				f.outBuf.WriteByte(b)
				f.state = clIACSB
			default:
				f.outBuf.WriteByte(telnetIAC)
				f.outBuf.WriteByte(b)
				f.state = f.iacReturn
			}

		case clIACNeg:
			cmd := f.iacCmd
			// Decline MCCP1/2/3 compression so the proxy can inspect Telnet/ECHO/GMCP
			// and inject local [mudcast] status lines without corrupting a zlib stream.
			if cmd == telnetDO && (b == teloptMCCP1 || b == teloptMCCP2 || b == teloptMCCP3) {
				cmd = telnetDONT
			} else if cmd == telnetWILL && b == teloptMCCP3 {
				cmd = telnetWONT
			}
			f.outBuf.WriteByte(telnetIAC)
			f.outBuf.WriteByte(cmd)
			f.outBuf.WriteByte(b)
			f.state = f.iacReturn

		case clIACSB:
			f.outBuf.WriteByte(b)
			if b == telnetIAC {
				f.state = clIACSBIAC
			}

		case clIACSBIAC:
			f.outBuf.WriteByte(b)
			switch b {
			case telnetSE:
				f.state = f.iacReturn
			case telnetIAC:
				f.state = clIACSB
			default:
				f.state = f.iacReturn
			}
		}
	}

	return f.flushOut()
}

func (f *clientLineFilter) flushOut() error {
	if f.outBuf.Len() == 0 {
		return nil
	}
	b := f.outBuf.Bytes()
	for len(b) > 0 {
		n, err := f.upstream.Write(b)
		if err != nil {
			f.outBuf.Reset()
			return err
		}
		b = b[n:]
	}
	f.outBuf.Reset()
	return nil
}

func (f *clientLineFilter) flushEOF() error {
	if f.state == clSawOneHash {
		f.outBuf.WriteByte('#')
		f.state = clLineStart
	}
	return f.flushOut()
}
