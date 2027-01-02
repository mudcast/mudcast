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
	"unicode"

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

	// Sharing is opt-in; GMCP (allowlisted packages only) can be excluded.
	AllowClips bool
	AllowVOD   bool
	NoGMCP     bool

	// PrivacyProfile selects extra private-channel vocabulary on top of the
	// heuristic base (generic, groupchat, clan). Empty auto-selects from
	// MUD by slug, falling back to generic. withDefaults rewrites it to the
	// resolved name.
	PrivacyProfile string

	// Optional overrides for testing.
	HTTPClient   *http.Client
	PollInterval time.Duration
	PromptFlush  time.Duration
	PanicTimeout time.Duration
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
	if u, err := url.Parse(cfg.HubURL); err == nil && u.User != nil {
		return cfg, fmt.Errorf("invalid -hub URL %q: credentials in the hub URL are not allowed", cfg.HubURL)
	}
	if err := checkHubTransport(cfg.HubURL); err != nil {
		return cfg, fmt.Errorf("invalid -hub URL %q: %w", cfg.HubURL, err)
	}
	cfg.HTTPClient = secureHTTPClient(cfg.HTTPClient)
	if cfg.PanicTimeout <= 0 {
		cfg.PanicTimeout = 10 * time.Second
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
	profile, err := resolvePrivacyProfile(cfg.MUD, cfg.PrivacyProfile)
	if err != nil {
		return cfg, fmt.Errorf("invalid -privacy-profile: %w", err)
	}
	cfg.PrivacyProfile = profile.Name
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

// checkHubTransport requires TLS for any hub that is not on the loopback
// interface: pairing codes and bearer tokens must not cross a network in clear.
func checkHubTransport(hubURL string) error {
	u, err := url.Parse(hubURL)
	if err != nil {
		return err
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		return nil
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()) {
		return nil
	}
	return errors.New("remote hubs require https:// (plaintext is allowed only for loopback)")
}

// secureHTTPClient refuses redirects that would downgrade to remote plaintext.
func secureHTTPClient(base *http.Client) *http.Client {
	c := http.Client{Timeout: 15 * time.Second}
	if base != nil {
		c = *base
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return checkHubTransport(req.URL.String())
	}
	return &c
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

// hubProducer is the part of mudcast.Producer the proxy uses.
type hubProducer interface {
	EmitOutput(ctx context.Context, raw []byte, pane string) error
	EmitGMCP(ctx context.Context, pkg string, data any, pane string) error
	EmitMarker(ctx context.Context, label, kind string) error
	EmitMask(ctx context.Context, mode string) error
	EmitPanic(ctx context.Context, reason string) error
	Close(ctx context.Context, reason string) error
	Done() <-chan struct{}
	Err() error
}

// capturedEvent is a sanitized event tagged with the capture epoch it was read in.
// Panic and stop advance the epoch, which voids everything still queued.
type capturedEvent struct {
	ev    FilterEvent
	epoch uint64
}

type controlAction struct {
	mask  string // mask change when non-empty
	clip  string // clip marker label otherwise
	prod  hubProducer
	epoch uint64
}

type panicState int

const (
	panicNone panicState = iota
	panicPending
	panicUnconfirmed
	panicConfirmed
)

type proxySession struct {
	ctx      context.Context
	cancel   context.CancelFunc
	cfg      ProxyConfig
	client   net.Conn
	upstream net.Conn

	clientWriteMu sync.Mutex
	eventCh       chan capturedEvent
	ctrlCh        chan controlAction
	quit          chan struct{}
	background    sync.WaitGroup // panic requests and producer shutdown

	// filterMu guards the filter and prompt timer. Lock order: filterMu, ctrlMu.
	filterMu    sync.Mutex
	filter      *TelnetFilter
	promptTimer *time.Timer
	congested   bool
	lostWarned  bool // filterMu; set once the player has been told capture is paused

	ctrlMu        sync.Mutex
	gen           uint64
	epoch         uint64
	pairingActive bool
	pairingCancel context.CancelFunc
	userCode      string
	verifyURI     string
	live          bool
	prod          hubProducer
	ingestToken   string
	streamID      string
	watchURL      string
	delaySec      int
	mask          string
	panicState    panicState
	restartWarned bool
}

// newFilterForConfig builds the session filter from (possibly unresolved)
// config. Real proxy runs go through withDefaults, which already rejected
// unknown profiles; a hand-built config in tests falls back to generic.
func newFilterForConfig(cfg ProxyConfig) *TelnetFilter {
	f, err := NewTelnetFilterWithProfile(cfg.Encoding, cfg.MUD, cfg.PrivacyProfile)
	if err != nil {
		return NewTelnetFilter(cfg.Encoding)
	}
	return f
}

func newProxySession(parentCtx context.Context, cfg ProxyConfig, client, upstream net.Conn) *proxySession {
	ctx, cancel := context.WithCancel(parentCtx)
	return &proxySession{
		ctx:      ctx,
		cancel:   cancel,
		cfg:      cfg,
		client:   client,
		upstream: upstream,
		eventCh:  make(chan capturedEvent, emitQueueCap),
		ctrlCh:   make(chan controlAction, 16),
		quit:     make(chan struct{}),
		filter:   newFilterForConfig(cfg),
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

	s.filterMu.Lock()
	if s.promptTimer != nil {
		s.promptTimer.Stop()
	}
	s.filterMu.Unlock()

	close(s.quit)
	<-emitterDone
	s.background.Wait()

	s.ctrlMu.Lock()
	prod := s.prod
	s.prod, s.live = nil, false
	s.ctrlMu.Unlock()
	closeProducer(prod, "disconnect")
}

func closeProducer(prod hubProducer, reason string) {
	if prod == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = prod.Close(ctx, reason)
}

func (s *proxySession) sendLocal(format string, args ...any) {
	// Hub-supplied strings must not inject terminal control sequences.
	msg := strings.Map(func(r rune) rune {
		if r != '\n' && r != '\r' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, fmt.Sprintf(format, args...))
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
			// Parse every byte here, before anything can be dropped, so Telnet
			// framing and ECHO state never desynchronize when the hub stalls.
			s.capture(chunk)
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

// capture runs the privacy filter and queues what may be broadcast.
func (s *proxySession) capture(chunk []byte) {
	s.filterMu.Lock()
	dropped := s.queueLocked(s.filter.Feed(chunk))
	// A lost-framing transition must be visible, not silent: capture has
	// stopped publishing and the player may believe they are still live.
	lostNow := s.filter.Lost() && !s.lostWarned
	if lostNow {
		s.lostWarned = true
	}
	if s.promptTimer != nil {
		s.promptTimer.Stop()
	}
	if s.filter.HasPendingLine() {
		s.promptTimer = time.AfterFunc(s.cfg.PromptFlush, s.flushIdlePrompt)
	}
	s.filterMu.Unlock()
	if lostNow {
		s.sendLocal("[mudcast] capture paused: compression/framing lost; NOTHING is being broadcast")
	}
	s.reportCongestion(dropped)
}

func (s *proxySession) flushIdlePrompt() {
	s.filterMu.Lock()
	dropped := s.queueLocked(s.filter.FlushIdle())
	s.filterMu.Unlock()
	s.reportCongestion(dropped)
}

// queueLocked never blocks. It reports true when congestion first drops events.
// The caller holds filterMu.
func (s *proxySession) queueLocked(events []FilterEvent) bool {
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	// The local gate closes before the hub hears about blackout or panic.
	if !s.live || s.mask == mudcast.MaskBlackout {
		return false
	}
	for _, ev := range events {
		if ev.Kind == EventGMCP && (s.cfg.NoGMCP || (s.mask == mudcast.MaskMap && ev.Pkg == "Room.Info")) {
			continue
		}
		select {
		case s.eventCh <- capturedEvent{ev: ev, epoch: s.epoch}:
			s.congested = false
		default:
			first := !s.congested
			s.congested = true
			return first
		}
	}
	return false
}

func (s *proxySession) reportCongestion(dropped bool) {
	if dropped {
		s.sendLocal("[mudcast] Hub is slow: some output is not being broadcast. Your MUD connection is unaffected.")
	}
}

func (s *proxySession) emitterLoop() {
	for {
		// Controls go ahead of queued output.
		select {
		case act := <-s.ctrlCh:
			s.sendControl(act)
			continue
		default:
		}
		select {
		case <-s.quit:
			return
		case act := <-s.ctrlCh:
			s.sendControl(act)
		case item := <-s.eventCh:
			s.sendEvent(item)
		}
	}
}

func (s *proxySession) sendEvent(item capturedEvent) {
	s.ctrlMu.Lock()
	prod, stale := s.prod, item.epoch != s.epoch
	s.ctrlMu.Unlock()
	if prod == nil || stale {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	switch item.ev.Kind {
	case EventOutput:
		_ = prod.EmitOutput(ctx, item.ev.Raw, "")
	case EventGMCP:
		_ = prod.EmitGMCP(ctx, item.ev.Pkg, item.ev.Data, "")
	}
}

func (s *proxySession) sendControl(act controlAction) {
	s.ctrlMu.Lock()
	stale := act.epoch != s.epoch
	delay := s.delaySec
	watchURL := s.watchURL
	if watchURL == "" && s.streamID != "" {
		watchURL = resolveWatchURL(s.cfg.HubURL, "", s.streamID)
	}
	s.ctrlMu.Unlock()
	if stale || act.prod == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()

	if act.mask == "" {
		if err := act.prod.EmitMarker(ctx, act.clip, "clip"); err != nil {
			s.sendLocal("[mudcast] Clip marker was NOT sent: %v", err)
			return
		}
		// The proxy cannot save a clip locally: the marker only takes effect
		// at the publication horizon, and saving happens on the watch page.
		s.sendLocal("[mudcast] Clip marker sent (%q). It is not saved — save it from the viewer's published window after the %ds delay: %s", act.clip, delay, watchURL)
		return
	}

	if err := act.prod.EmitMask(ctx, act.mask); err != nil {
		s.sendLocal("[mudcast] Mask %s was NOT sent to the hub: %v. Local capture stays at its more private setting.", act.mask, err)
		return
	}
	// A less private mask takes effect locally only after it was sent to the hub.
	s.filterMu.Lock()
	s.ctrlMu.Lock()
	if act.epoch == s.epoch && maskRank(act.mask) < maskRank(s.mask) {
		s.filter.DiscardLine()
		s.mask = act.mask
		// The player lifted the panic blackout; the mask toggles work normally again.
		if act.mask == mudcast.MaskNone && s.panicState == panicConfirmed {
			s.panicState = panicNone
		}
	}
	s.ctrlMu.Unlock()
	s.filterMu.Unlock()
	note := ""
	if act.mask == mudcast.MaskMap {
		note = " (Room.Info is withheld; terminal text, including room names, is still shared)"
	}
	s.sendLocal("[mudcast] Mask mode: %s%s", act.mask, note)
}

func maskRank(mask string) int {
	switch mask {
	case mudcast.MaskBlackout:
		return 2
	case mudcast.MaskMap:
		return 1
	}
	return 0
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
	case "revoke":
		s.cmdRevoke()
	case "status":
		s.cmdStatus()
	case "preview":
		s.sendConsent(s.streamTitle(arg))
		s.sendLocal("[mudcast] Preview only: nothing was sent.")
	case "test":
		s.cmdTest(arg)
	case "rehearsal", "rehearse":
		s.cmdRehearsal(arg)
	case "help", "":
		s.cmdHelp()
	default:
		s.sendLocal("[mudcast] Unknown command ##%s. Type ##help for available commands.", cmd)
	}
}

func (s *proxySession) cmdHelp() {
	s.sendLocal("%s", strings.Join([]string{
		"[mudcast] Local commands (swallowed before reaching the MUD):",
		"  ##preview [title]  Show what would be public; sends nothing",
		"  ##test <line>      Classify a line PRIVATE (filtered) or PUBLIC (unclassified)",
		"  ##rehearsal <line>  Same classification with the blanket heuristic warning",
		"  ##live [title]     Start device pairing and go live",
		"  ##mask             Toggle room/map masking (map / none)",
		"  ##blackout         Toggle full blackout masking (blackout / none)",
		"  ##unmask           Clear masking (none)",
		"  ##panic            Stop capture now and ask the hub to purge unpublished output",
		"  ##clip [title]     Send a clip marker (needs --allow-clips)",
		"  ##status           Show live, mask, delay and panic state",
		"  ##stop             Stop streaming or cancel pairing",
		"  ##revoke           Revoke your ingest token at the hub (pair again to resume)",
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
	if s.panicState == panicPending {
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] A panic is still awaiting hub confirmation. Try ##live again after it reports.")
		return
	}
	if s.panicState == panicUnconfirmed && !s.restartWarned {
		s.restartWarned = true
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] WARNING: your last panic was never confirmed; earlier output may still publish. Type ##live again to start anyway.")
		return
	}
	s.gen++
	myGen := s.gen
	s.pairingActive = true
	pairCtx, pairCancel := context.WithCancel(s.ctx)
	s.pairingCancel = pairCancel
	s.ctrlMu.Unlock()

	title := s.streamTitle(titleArg)
	s.sendConsent(title)

	reqCtx, reqCancel := context.WithTimeout(pairCtx, 10*time.Second)
	codeResp, err := mudcast.RequestDeviceCode(reqCtx, s.cfg.HTTPClient, s.cfg.HubURL, mudcast.DeviceCodeRequest{
		MUD:             s.cfg.MUD,
		MUDName:         s.cfg.MUDName,
		Character:       s.cfg.Char,
		Title:           title,
		BroadcasterType: mudcast.BroadcasterHuman,
		// Client-reported disclosure for the hub pairing page, matching
		// sendConsent and the ingest hello below. The proxy holds no
		// origin attestation, so VerifiedMUD stays false (the hub also
		// forces it false for every device-code request).
		DelaySec:    s.cfg.DelaySec,
		DelaySecSet: true, // disclose explicit 0 as requested, never omit it
		PrivacyMode: mudcast.PrivacyHeuristic,
		VerifiedMUD: false,
		AllowClips:  s.cfg.AllowClips,
		AllowVOD:    s.cfg.AllowVOD,
		GMCP:        !s.cfg.NoGMCP,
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

func (s *proxySession) streamTitle(titleArg string) string {
	if title := strings.TrimSpace(titleArg); title != "" {
		return title
	}
	if title := strings.TrimSpace(s.cfg.Title); title != "" {
		return title
	}
	mudLabel := s.cfg.MUDName
	if mudLabel == "" {
		mudLabel = s.cfg.MUD
	}
	return fmt.Sprintf("%s via mudcast proxy", mudLabel)
}

// classifySessionLine rehearses one line against this session's filter
// (base heuristic plus its privacy profile). profilePattern is immutable, so
// no filterMu is needed here.
func (s *proxySession) classifySessionLine(line string) (LineVerdict, string) {
	if s.filter != nil {
		return s.filter.ClassifyLine(line)
	}
	return classifyLine(line, nil)
}

func (s *proxySession) privacyProfileName() string {
	if s.filter != nil {
		return s.filter.PrivacyProfileName()
	}
	if s.cfg.PrivacyProfile != "" {
		return s.cfg.PrivacyProfile
	}
	return "generic"
}

// verdictLine formats one rehearsal verdict. PUBLIC lines are explicitly
// marked unclassified: the heuristic not recognizing a line is not proof the
// line is safe to publish.
func verdictLine(prefix string, verdict LineVerdict, reason string) string {
	if verdict == VerdictPrivate {
		return fmt.Sprintf("[mudcast] %s: PRIVATE (%s) — this line would be FILTERED while live and unmasked.", prefix, reason)
	}
	return fmt.Sprintf("[mudcast] %s: PUBLIC (unclassified) — this line would be SHARED while live and unmasked. Unclassified text can still be private.", prefix)
}

// cmdTest rehearses the line filter without capturing or sending anything.
func (s *proxySession) cmdTest(line string) {
	if line == "" {
		s.sendLocal("[mudcast] Usage: ##test <line>")
		return
	}
	verdict, reason := s.classifySessionLine(line)
	s.sendLocal("%s", verdictLine("Test", verdict, reason))
}

// cmdRehearsal is ##test with the blanket consent warning: classifying a
// line selects nothing and proves nothing about unrecognized private chat.
func (s *proxySession) cmdRehearsal(line string) {
	if line == "" {
		s.sendLocal("[mudcast] Usage: ##rehearsal <line>")
		return
	}
	s.sendLocal("[mudcast] Rehearsal only (privacy profile %q): nothing was sent. Privacy filtering is heuristic: unrecognized private chat CAN be broadcast. Published output cannot be recalled.", s.privacyProfileName())
	verdict, reason := s.classifySessionLine(line)
	s.sendLocal("%s", verdictLine("Rehearsal", verdict, reason))
}

// sendConsent states what becomes public before the player approves pairing.
func (s *proxySession) sendConsent(title string) {
	onOff := map[bool]string{true: "ALLOWED", false: "off"}
	char := s.cfg.Char
	if char == "" {
		char = "(not shared)"
	}
	s.sendLocal("[mudcast] Before you approve, this will be public on %s:", s.cfg.HubURL)
	s.sendLocal("[mudcast]   MUD %s, character %s, title %q, delay %ds, clips %s, VOD %s, GMCP %s.",
		s.cfg.MUD, char, title, s.cfg.DelaySec, onOff[s.cfg.AllowClips], onOff[s.cfg.AllowVOD], onOff[!s.cfg.NoGMCP])
	s.sendLocal("[mudcast]   Visibility: PUBLIC by default. Anyone can watch, and the stream is listed on the hub's live channels and public stream list while it is live.")
	s.sendLocal("[mudcast]   When you approve in the browser you can choose Unlisted instead: only people with the link can watch, and nothing is listed.")
	s.sendLocal("[mudcast]   Privacy filtering is heuristic: unrecognized private chat CAN be broadcast. Published output cannot be recalled.")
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

	s.ctrlMu.Lock()
	if s.gen == myGen {
		s.ingestToken = tokResp.AccessToken
	}
	s.ctrlMu.Unlock()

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
			AllowClips: s.cfg.AllowClips,
			AllowVOD:   s.cfg.AllowVOD,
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

	if pairCtx.Err() != nil || !s.goLive(myGen, prod, welcome.StreamID, watchURL, welcome.EffectiveDelay) {
		closeProducer(prod, "stopped")
		return
	}

	s.sendLiveLine(tokResp.Visibility, watchURL, welcome.EffectiveDelay)

	go s.watchProducerDone(prod, myGen)
}

// sendLiveLine reports that the hub accepted the stream, with the visibility
// the hub approved (an older hub that names none approved public): an unlisted
// stream is link-only and on no list, so the player is told so, with the link.
func (s *proxySession) sendLiveLine(visibility, watchURL string, delaySec int) {
	if mudcast.NormalizeVisibility(visibility) == mudcast.VisibilityUnlisted {
		s.sendLocal("[mudcast] ● LIVE, unlisted — Watch: %s (delay %ds)", watchURL, delaySec)
		s.sendLocal("[mudcast]   Only people with this link can watch. It is not on the hub's live channels, stream list, clips or announcements. Anyone you give the link to can pass it on.")
		return
	}
	s.sendLocal("[mudcast] ● LIVE — Watch: %s (delay %ds)", watchURL, delaySec)
}

// goLive installs prod and opens capture, discarding any partial line.
func (s *proxySession) goLive(myGen uint64, prod hubProducer, streamID, watchURL string, delaySec int) bool {
	s.filterMu.Lock()
	defer s.filterMu.Unlock()
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	if s.gen != myGen || s.ctx.Err() != nil {
		return false
	}
	s.filter.DiscardLine()
	s.lostWarned = false // warn again if this new live session's capture pauses
	s.epoch++
	s.pairingActive = false
	s.pairingCancel = nil
	s.live = true
	s.prod = prod
	s.streamID = streamID
	s.watchURL = watchURL
	s.delaySec = delaySec
	s.mask = mudcast.MaskNone
	s.panicState = panicNone
	s.restartWarned = false
	return true
}

func (s *proxySession) watchProducerDone(prod hubProducer, myGen uint64) {
	select {
	case <-s.ctx.Done():
		return
	case <-prod.Done():
	}

	s.ctrlMu.Lock()
	wasUnexpected := s.live && s.gen == myGen
	if wasUnexpected {
		s.live = false
		s.prod = nil
		s.gen++
		s.epoch++
	}
	s.ctrlMu.Unlock()

	if wasUnexpected {
		reason := ""
		if err := prod.Err(); err != nil {
			reason = fmt.Sprintf(" (%v)", err)
		}
		s.sendLocal("[mudcast] Hub disconnected%s. Stream ended; output already sent may still publish. Type ##live to reconnect.", reason)
	}
}

func (s *proxySession) cmdMask(target string, toggle bool) {
	s.filterMu.Lock()
	s.ctrlMu.Lock()
	refusal := ""
	switch {
	case !s.live:
		refusal = "Not live. Type ##live to start streaming."
	case s.panicState == panicPending || s.panicState == panicUnconfirmed:
		refusal = "Mask is locked in blackout until the hub confirms your panic. Type ##panic to retry."
	}
	next := target
	if toggle && s.mask == target {
		next = mudcast.MaskNone
	}
	// After a confirmed panic only an explicit ##unmask may lift blackout:
	// toggle commands must not reopen capture by accident.
	if refusal == "" && s.panicState == panicConfirmed && s.mask == mudcast.MaskBlackout &&
		next != mudcast.MaskBlackout && !(target == mudcast.MaskNone && !toggle) {
		refusal = "Blackout from your confirmed panic stays until you type ##unmask."
	}
	if refusal != "" {
		s.ctrlMu.Unlock()
		s.filterMu.Unlock()
		s.sendLocal("[mudcast] %s", refusal)
		return
	}
	// A more private mask gates local capture at once and voids queued output,
	// so pre-mask text cannot reach the hub behind the mask change.
	if maskRank(next) > maskRank(s.mask) {
		s.filter.DiscardLine()
		s.mask = next
		s.epoch++
	}
	act := controlAction{mask: next, prod: s.prod, epoch: s.epoch}
	s.ctrlMu.Unlock()
	s.filterMu.Unlock()
	s.enqueueControl(act)
}

// enqueueControl never blocks the player's input.
func (s *proxySession) enqueueControl(act controlAction) {
	select {
	case s.ctrlCh <- act:
	default:
		s.sendLocal("[mudcast] Hub is not keeping up; command NOT sent. Try again, or use ##panic.")
	}
}

// cmdPanic closes local capture immediately and sends the panic ahead of any
// queued output. Success is reported only when the producer confirms it.
func (s *proxySession) cmdPanic() {
	s.filterMu.Lock()
	s.ctrlMu.Lock()
	if !s.live {
		pairing := s.pairingActive
		s.ctrlMu.Unlock()
		s.filterMu.Unlock()
		if pairing {
			s.cmdStop()
			return
		}
		s.sendLocal("[mudcast] Not live, so no purge can be requested. Output sent by an earlier stream may still publish.")
		return
	}
	s.filter.DiscardLine()
	s.mask = mudcast.MaskBlackout
	s.epoch++
	if s.panicState == panicPending {
		s.ctrlMu.Unlock()
		s.filterMu.Unlock()
		s.sendLocal("[mudcast] PANIC already requested; still awaiting hub confirmation.")
		return
	}
	s.panicState = panicPending
	prod := s.prod
	s.background.Add(1)
	s.ctrlMu.Unlock()
	s.filterMu.Unlock()

	s.sendLocal("[mudcast] PANIC requested: local capture stopped. NOT yet confirmed; earlier output may still publish.")

	go func() {
		defer s.background.Done()
		ctx, cancel := context.WithTimeout(context.Background(), s.cfg.PanicTimeout)
		defer cancel()
		err := prod.EmitPanic(ctx, "user panic")

		s.ctrlMu.Lock()
		if err == nil {
			s.panicState = panicConfirmed
		} else {
			s.panicState = panicUnconfirmed
		}
		s.ctrlMu.Unlock()

		if err != nil {
			s.sendLocal("[mudcast] PANIC NOT CONFIRMED: %v. Earlier buffered output may still publish. Type ##panic to retry.", err)
			return
		}
		s.sendLocal("[mudcast] PANIC confirmed: hub purged unpublished output and is in blackout. Published output cannot be recalled. Type ##unmask when safe.")
	}()
}

func (s *proxySession) cmdClip(title string) {
	label := strings.TrimSpace(title)
	if label == "" {
		label = "Highlight"
	}
	s.ctrlMu.Lock()
	live, blackout := s.live, s.mask == mudcast.MaskBlackout
	act := controlAction{clip: label, prod: s.prod, epoch: s.epoch}
	s.ctrlMu.Unlock()
	switch {
	case !live:
		s.sendLocal("[mudcast] Not live. Type ##live to start streaming.")
	case blackout:
		// The hub suppresses markers under blackout, so do not report one as sent.
		s.sendLocal("[mudcast] Clip marker not sent: blackout is active.")
	case !s.cfg.AllowClips:
		s.sendLocal("[mudcast] Clips are off. Restart the proxy with --allow-clips to permit them.")
	default:
		s.enqueueControl(act)
	}
}

func (s *proxySession) cmdStatus() {
	s.ctrlMu.Lock()
	live, pairing, mask, delay, watch, ps := s.live, s.pairingActive, s.mask, s.delaySec, s.watchURL, s.panicState
	s.ctrlMu.Unlock()
	switch {
	case live:
		s.sendLocal("[mudcast] Live at %s. Mask %s, delay %ds.", watch, mask, delay)
	case pairing:
		s.sendLocal("[mudcast] Waiting for pairing approval. Nothing is being broadcast.")
	default:
		s.sendLocal("[mudcast] Not live. Nothing is being captured.")
	}
	if ps == panicPending || ps == panicUnconfirmed {
		s.sendLocal("[mudcast] Last panic is NOT confirmed by the hub.")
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
	if s.panicState == panicPending {
		// Closing now could cut off the panic before it is acknowledged.
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Capture is already stopped. Panic is awaiting confirmation; type ##stop again after it reports.")
		return
	}
	prod := s.prod
	s.live, s.prod = false, nil
	s.gen++
	s.epoch++
	s.background.Add(1)
	s.ctrlMu.Unlock()

	go func() {
		defer s.background.Done()
		closeProducer(prod, "stopped")
		s.sendLocal("[mudcast] Stream stopped. Output already sent may still publish after the delay. Type ##revoke to also revoke the 24-hour token at the hub.")
	}()
}

// cmdRevoke revokes the session's ingest token at the hub. Unlike
// ##stop (which only ends this session and leaves the 24-hour token
// usable), revocation kills the token and stops the stream hub-side.
// The token travels only in the Authorization header, never in a URL.
func (s *proxySession) cmdRevoke() {
	s.ctrlMu.Lock()
	if s.pairingActive {
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Pairing is still in progress and no token has been issued yet. Type ##stop to cancel it.")
		return
	}
	token := s.ingestToken
	if token == "" {
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] No ingest token to revoke. Type ##live to pair first. (##stop alone does not revoke the 24-hour token.)")
		return
	}
	if s.panicState == panicPending {
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] A panic is awaiting hub confirmation. Wait for it to report, then type ##revoke; revoking now could cut the panic off.")
		return
	}
	var prod hubProducer
	if s.live {
		prod = s.prod
		s.live, s.prod = false, nil
		s.gen++
		s.epoch++
	}
	s.background.Add(1)
	s.ctrlMu.Unlock()

	go func() {
		defer s.background.Done()
		if prod != nil {
			closeProducer(prod, "stopped")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := mudcast.RevokeDeviceToken(ctx, s.cfg.HTTPClient, s.cfg.HubURL, token)
		cancel()
		if err != nil {
			s.sendLocal("[mudcast] Token revocation FAILED: %v. The token may still be valid at the hub until it expires (24 hours after approval); type ##revoke to retry.", err)
			return
		}
		s.ctrlMu.Lock()
		if s.ingestToken == token {
			s.ingestToken = ""
		}
		s.ctrlMu.Unlock()
		s.sendLocal("[mudcast] Ingest token revoked at the hub. This stream can no longer publish; type ##live to pair again.")
	}()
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
	clLeadWS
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
	leadBuf   []byte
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
			case ' ', '\t':
				// Leading blanks may precede a local command (" ##panic");
				// hold them until the line's intent is known.
				f.leadBuf = append(f.leadBuf, b)
				f.state = clLeadWS
			case '#':
				f.state = clSawOneHash
			default:
				f.outBuf.WriteByte(b)
				f.state = clPassthrough
			}

		case clLeadWS:
			switch {
			case b == ' ' || b == '\t':
				f.leadBuf = append(f.leadBuf, b)
			case b == '#':
				f.state = clSawOneHash
			case b == telnetIAC:
				f.outBuf.Write(f.leadBuf)
				f.leadBuf = f.leadBuf[:0]
				f.iacReturn = clPassthrough
				f.state = clIAC
			case b == '\r' || b == '\n':
				f.outBuf.Write(f.leadBuf)
				f.leadBuf = f.leadBuf[:0]
				f.outBuf.WriteByte(b)
				f.state = clLineStart
			default:
				f.outBuf.Write(f.leadBuf)
				f.leadBuf = f.leadBuf[:0]
				f.outBuf.WriteByte(b)
				f.state = clPassthrough
			}

		case clSawOneHash:
			if b == '#' {
				f.cmdBuf = f.cmdBuf[:0]
				f.leadBuf = f.leadBuf[:0]
				f.state = clLocalCmd
				continue
			}
			f.outBuf.Write(f.leadBuf)
			f.leadBuf = f.leadBuf[:0]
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
	if f.state == clLeadWS {
		f.outBuf.Write(f.leadBuf)
		f.leadBuf = f.leadBuf[:0]
		f.state = clLineStart
	}
	if f.state == clSawOneHash {
		f.outBuf.Write(f.leadBuf)
		f.leadBuf = f.leadBuf[:0]
		f.outBuf.WriteByte('#')
		f.state = clLineStart
	}
	return f.flushOut()
}
