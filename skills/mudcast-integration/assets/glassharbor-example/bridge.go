package main

// Minimal MCSP v0.2 bridge lifecycle for the fictional game Glassharbor.
//
// Safety boundary: NewBridge accepts only loopback hubs, and this example never
// reads real gameplay, Telnet credentials, or production data. Production code
// should reuse the state-machine rules with the SDK's normal TLS enforcement
// (https/wss to remote hubs, http/ws on loopback only) and an explicit game-server
// privacy classification boundary.
//
// Privacy boundary: this generic bridge forwards whatever OutputClass its
// caller assigns, so it cannot verify a classifier and refuses privacy_mode
// "structural" (only a native server adapter that allowlists typed output
// before it is formatted may declare that). Non-public classes never reach the
// hub; the tap.go pipeline only ever assigns a public class on an explicit
// allowlist match.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	panicNone        = "none"
	panicPending     = "pending"
	panicConfirmed   = "confirmed"
	panicUnconfirmed = "unconfirmed"

	// DefaultExamplePanicAckTimeout bounds one EmitPanic acknowledgement wait
	// in this example even when the caller passes a long-lived session context
	// (SDK's 10s default only applies when ctx has NO deadline at all).
	DefaultExamplePanicAckTimeout = 3 * time.Second
)

// OutputClass is assigned by the game/bridge before text enters the bridge.
// Unknown fails closed; it is never treated as public. Only ClassPublicRoom and
// ClassPublicCombat are forwarded, and the bridge trusts the caller's classifier
// for that decision — which is exactly why it refuses privacy_mode "structural".
type OutputClass int

const (
	ClassUnknown OutputClass = iota
	ClassPublicRoom
	ClassPublicCombat
	ClassPrivate
	ClassParty
	ClassSecret
)

// Options is shared by Preview, Pair, and GoLive so the approval-page
// disclosure matches the stream hello. Retention, GMCP, and character fields
// stay at their zero (off/omitted) values unless the user opts in.
type Options struct {
	Consented      bool
	MUD            string
	MUDName        string
	Title          string
	Character      string
	DelaySec       int
	PrivacyMode    string
	SourceEncoding string
	Cols           int
	Rows           int
	ShareGMCP      bool
	AllowClips     bool
	AllowVOD       bool
}

func DefaultOptions() Options {
	return Options{
		MUD:            "glassharbor",
		MUDName:        "Glassharbor (synthetic)",
		Title:          "Glassharbor lantern rehearsal",
		DelaySec:       30,
		PrivacyMode:    mudcast.PrivacyHeuristic,
		SourceEncoding: "utf-8",
		Cols:           80,
		Rows:           24,
	}
}

func normalizeOptions(o Options) (Options, error) {
	d := DefaultOptions()
	if o.MUD == "" {
		o.MUD = d.MUD
	}
	if o.MUDName == "" {
		o.MUDName = d.MUDName
	}
	if o.Title == "" {
		o.Title = d.Title
	}
	if o.PrivacyMode == "" {
		o.PrivacyMode = d.PrivacyMode
	}
	switch o.PrivacyMode {
	case mudcast.PrivacyHeuristic, mudcast.PrivacyNone:
	case mudcast.PrivacyStructural:
		// Refused before any hub contact: a caller-supplied line/prompt
		// classifier (heuristic by construction) must never be labelled
		// structural. Fail closed rather than warn and proceed.
		return o, errors.New(`privacy_mode "structural" is refused by this generic bridge: OutputClass values come from a caller-supplied line/prompt classifier, which is heuristic; only a native server adapter that allowlists typed output before it is formatted can declare structural`)
	default:
		// Exact match only: the hub normalizes unknown values to "none"
		// (privacyRank 0), so a typo must fail here instead of silently
		// publishing the weakest label.
		return o, fmt.Errorf("invalid privacy_mode %q", o.PrivacyMode)
	}
	if o.DelaySec < 0 {
		return o, errors.New("delay must not be negative")
	}
	if o.SourceEncoding == "" {
		o.SourceEncoding = d.SourceEncoding
	}
	switch strings.ToLower(o.SourceEncoding) {
	case "utf-8", "utf8", "latin1", "iso-8859-1", "cp1252", "windows-1252":
	default:
		return o, fmt.Errorf("unsupported source encoding %q", o.SourceEncoding)
	}
	if o.Cols <= 0 {
		o.Cols = d.Cols
	}
	if o.Rows <= 0 {
		o.Rows = d.Rows
	}
	return o, nil
}

// privacyWarning is the consent-screen sentence for a privacy mode. It must
// never understate what can leak.
func privacyWarning(mode string) string {
	if mode == mudcast.PrivacyNone {
		return "privacy_mode none: NO private-line filtering — everything the bridge emits is published as-is and cannot be recalled."
	}
	return "Heuristic filters can miss unfamiliar private text; published text cannot be recalled."
}

// PairPrompt contains only public pairing values safe to show to a player.
// The device_code and access_token never appear in this type.
type PairPrompt struct {
	UserCode        string
	VerificationURI string
	ExpiresIn       int
}

type StatusReport struct {
	HubURL            string
	Live              bool // ingest session attached locally (NOT proof o text is capturing; see Capturing)
	Capturing         bool // local gate currently open for public o text (false under blackout/panic)
	Pairing           bool
	StreamID          string
	SessionID         string
	WatchURL          string
	RequestedDelaySec int
	EffectiveDelaySec int
	DelayAckPending   bool   // EmitDelay written, waiting for matching-seq s ack
	LastDelayAckSeq   uint64 // seq of last s ack matched to a SetDelay request
	Mask              string
	PanicState        string
	PrivacyMode       string
	VerifiedMUD       bool
	TokenHeld         bool
	LastStatusAckSeq  uint64
	LastHubError      string
}

func (s StatusReport) String() string {
	state := "stopped locally (nothing captured; local capture OFF)"
	if s.Pairing {
		state = "pairing (nothing captured; local capture OFF)"
	} else if s.Capturing {
		state = "local capture ON for permitted o text (viewer delivery follows effective delay)"
	} else if s.Live {
		state = "local capture OFF (blackout mask or panic hold; ingest socket still open)"
	}
	panicNote := s.PanicState
	switch s.PanicState {
	case panicPending:
		panicNote = "PENDING / NOT CONFIRMED — unpublished text may still publish; local capture is OFF; waiting on bounded hub ack"
	case panicUnconfirmed:
		panicNote = "UNCONFIRMED — unpublished text may still publish; local capture is OFF; retry Panic or Revoke"
	case panicConfirmed:
		panicNote = "CONFIRMED by hub; blackout hold remains until explicit Unmask"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "state: %s\nhub: %s\nwatch: %s\n", state, s.HubURL, orDash(s.WatchURL))
	fmt.Fprintf(&b, "mask: %s | delay requested/effective: %ds/%ds | delay_ack_pending: %t\n", s.Mask, s.RequestedDelaySec, s.EffectiveDelaySec, s.DelayAckPending)
	fmt.Fprintf(&b, "panic: %s\nprivacy_mode: %s | verified_mud: %t (hub-derived) | token held: %t", panicNote, s.PrivacyMode, s.VerifiedMUD, s.TokenHeld)
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

type Bridge struct {
	// Call methods from one bridge/TUI worker goroutine so an output frame
	// cannot overtake a control decision. Network waits never hold mu, and
	// game-loop callers should hand pre-classified events to that worker.
	hubURL          string
	client          *http.Client
	sleep           func(context.Context, time.Duration) error // injectable for tests
	panicAckTimeout time.Duration

	mu               sync.Mutex
	token            string // memory only; never logged or sent over Telnet
	broadcaster      string
	pairing          bool
	pairingCancel    context.CancelFunc
	gen              uint64
	prod             *mudcast.Producer
	live             bool
	streamID         string
	sessionID        string
	watchURL         string
	opts             Options
	requestedDelay   int
	effectiveDelay   int
	pendingDelaySeq  uint64
	lastDelayAckSeq  uint64
	mask             string
	panicState       string
	lastStatusAckSeq uint64
	lastHubError     string
}

func NewBridge(hubURL string, client *http.Client) (*Bridge, error) {
	base, err := validateExampleHubURL(hubURL)
	if err != nil {
		return nil, err
	}
	return &Bridge{
		hubURL:          base,
		client:          client,
		sleep:           timerSleep,
		panicAckTimeout: DefaultExamplePanicAckTimeout,
		opts:            DefaultOptions(),
		requestedDelay:  DefaultOptions().DelaySec,
		mask:            mudcast.MaskNone,
		panicState:      panicNone,
	}, nil
}

func timerSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// validateExampleHubURL rejects URLs that could carry tokens to an unintended
// origin. It is deliberately stricter than production: loopback only.
func validateExampleHubURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", errors.New("hub URL must be an absolute http(s) URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("hub scheme %q must be http or https", u.Scheme)
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("hub URL must not contain userinfo, query, or fragment")
	}
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", errors.New("synthetic example refuses non-loopback hubs")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

func ingestWSURL(hubBase string) (string, error) {
	u, err := url.Parse(hubBase)
	if err != nil {
		return "", err
	}
	if u.Scheme == "http" {
		u.Scheme = "ws"
	} else if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		return "", fmt.Errorf("unsupported hub scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/ingest"
	u.RawPath = ""
	return u.String(), nil
}

// Preview formats the consent screen without performing any I/O.
func (b *Bridge) Preview(opts Options) (string, error) {
	o, err := normalizeOptions(opts)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`MUDcast preview — nothing sent
Hub: %s
MUD: %s (%s), character: %s
Title: %q | requested delay: %ds (hub/MUD minimum may raise effective delay)
privacy_mode: %s | verified_mud: false (only a hub-verified attestation can set true)
retention: clips=%s, VOD=%s | GMCP=%s | party chat=off
%s
Panic purges unpublished output only after hub confirmation. Stop does not purge or revoke.`, b.hubURL, o.MUDName, o.MUD, orNone(o.Character), o.Title, o.DelaySec, o.PrivacyMode, onOff(o.AllowClips), onOff(o.AllowVOD), onOff(o.ShareGMCP), privacyWarning(o.PrivacyMode)), nil
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}
func orNone(s string) string {
	if s == "" {
		return "(not shared)"
	}
	return s
}

// Pair runs RFC 8628 device flow server-to-hub (or bridge-to-hub) over HTTP/TLS.
// Only the public user code and verification URL cross show(); the token stays
// in memory on this Bridge and is bound to b.hubURL for its lifetime.
func (b *Bridge) Pair(ctx context.Context, opts Options, show func(PairPrompt)) error {
	o, err := normalizeOptions(opts)
	if err != nil {
		return err
	}
	if !o.Consented {
		return errors.New("explicit consent required before pairing; run Preview first")
	}
	b.mu.Lock()
	if b.live || b.prod != nil {
		b.mu.Unlock()
		return errors.New("stop the current stream before pairing again")
	}
	if b.token != "" {
		b.mu.Unlock()
		return errors.New("an ingest token is already held; Revoke it before pairing again")
	}
	if b.pairing {
		b.mu.Unlock()
		return errors.New("pairing is already in progress")
	}
	b.gen++
	myGen := b.gen
	pairCtx, cancel := context.WithCancel(ctx)
	b.pairing = true
	b.pairingCancel = cancel
	b.opts = o // show the same privacy/retention disclosure during pairing
	b.requestedDelay = o.DelaySec
	b.mu.Unlock()

	defer func() {
		cancel()
		b.mu.Lock()
		if b.gen == myGen {
			b.pairing = false
			b.pairingCancel = nil
		}
		b.mu.Unlock()
	}()

	disclosure := mudcast.DeviceCodeRequest{
		MUD:             o.MUD,
		MUDName:         o.MUDName,
		Character:       o.Character,
		Title:           o.Title,
		BroadcasterType: mudcast.BroadcasterHuman,
		DelaySec:        o.DelaySec,
		DelaySecSet:     true, // disclose explicit 0 as requested, never omit it
		PrivacyMode:     o.PrivacyMode,
		VerifiedMUD:     false, // device-code disclosure cannot prove origin
		AllowClips:      o.AllowClips,
		AllowVOD:        o.AllowVOD,
		GMCP:            o.ShareGMCP,
	}
	code, err := mudcast.RequestDeviceCode(pairCtx, b.client, b.hubURL, disclosure)
	if err != nil {
		return err
	}
	if code.DeviceCode == "" || code.UserCode == "" {
		return errors.New("hub pairing response omitted device_code or user_code")
	}
	if err := validateVerifyURL(code.VerificationURI); err != nil {
		return err // never substitute a URL from a different hub
	}
	expires := code.ExpiresIn
	if expires <= 0 {
		expires = 300
	}
	deadlineCtx, deadlineCancel := context.WithTimeout(pairCtx, time.Duration(expires)*time.Second)
	defer deadlineCancel()
	interval := code.Interval
	if interval <= 0 {
		interval = 2
	}
	if show != nil {
		show(PairPrompt{UserCode: code.UserCode, VerificationURI: code.VerificationURI, ExpiresIn: expires})
	}

	for polls := 0; polls < 1000; polls++ {
		if err := b.sleep(deadlineCtx, time.Duration(interval)*time.Second); err != nil {
			return fmt.Errorf("pairing cancelled or expired: %w", err)
		}
		tok, err := mudcast.PollDeviceToken(deadlineCtx, b.client, b.hubURL, code.DeviceCode)
		if err != nil {
			if deadlineCtx.Err() != nil {
				return fmt.Errorf("pairing ended before approval: %w", deadlineCtx.Err())
			}
			continue // transient HTTP/network failure: nothing streams yet
		}
		switch tok.Error {
		case "":
			if tok.AccessToken == "" {
				return errors.New("hub returned a token response without access_token")
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.gen != myGen || pairCtx.Err() != nil {
				return errors.New("pairing was cancelled before approval")
			}
			b.token = tok.AccessToken
			b.broadcaster = tok.Broadcaster
			b.streamID = tok.StreamID // hub-bound grant ID; never reuse an older session's ID
			return nil
		case "authorization_pending":
			// Keep polling at the current interval until expires_in.
		case "slow_down":
			// PollDeviceToken does not surface Retry-After; back off generously.
			interval += 5
		default:
			return fmt.Errorf("pairing failed: %s", cleanLabel(tok.Error))
		}
	}
	return errors.New("pairing poll limit reached before approval")
}

func validateVerifyURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return errors.New("hub returned an invalid verification_uri")
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		h := strings.ToLower(u.Hostname())
		ip := net.ParseIP(h)
		if h == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return errors.New("verification_uri must use https (or http on loopback)")
}

func (b *Bridge) GoLive(ctx context.Context, opts Options) error {
	o, err := normalizeOptions(opts)
	if err != nil {
		return err
	}
	if !o.Consented {
		return errors.New("explicit consent required after reviewing Preview")
	}
	b.mu.Lock()
	if b.pairing {
		b.mu.Unlock()
		return errors.New("pairing is still in progress")
	}
	if b.live || b.prod != nil {
		b.mu.Unlock()
		return errors.New("already live")
	}
	if b.panicState == panicPending || b.panicState == panicUnconfirmed {
		b.mu.Unlock()
		return errors.New("resolve the unconfirmed panic before starting a new stream")
	}
	token, streamID, broadcaster := b.token, b.streamID, b.broadcaster
	b.mu.Unlock()
	if token == "" {
		return errors.New("pair first: no ingest token is held")
	}
	if streamID == "" {
		streamID = "glassharbor-" + randomHex(6)
	}
	if broadcaster == "" {
		broadcaster = "glassharbor-broadcaster"
	}
	wsURL, err := ingestWSURL(b.hubURL)
	if err != nil {
		return err
	}
	sessionID := "sess-" + randomHex(8)
	meta := mudcast.StreamMeta{
		StreamID:        streamID,
		SessionID:       sessionID,
		Title:           o.Title,
		MUD:             o.MUD,
		MUDName:         o.MUDName,
		Broadcaster:     broadcaster, // hub-bound grant also enforces this
		BroadcasterType: mudcast.BroadcasterHuman,
		Character:       o.Character,
		Capabilities: mudcast.Capabilities{
			VerifiedMUD:   false,
			PrivacyMode:   o.PrivacyMode,
			DelayEnforced: false, // hub derives enforcement; do not self-claim
			Profiles:      []string{mudcast.ProfileBasic},
		},
		Retention: mudcast.RetentionPolicy{AllowClips: o.AllowClips, AllowVOD: o.AllowVOD},
		Term:      mudcast.TermConfig{Cols: o.Cols, Rows: o.Rows, SourceEncoding: o.SourceEncoding},
		DelaySec:  o.DelaySec,
	}
	p, err := mudcast.DialWSWithOptions(ctx, wsURL, meta, mudcast.DialOptions{
		BearerToken: token,
		OnAck: func(a mudcast.AckMessage) {
			// Runs on the SDK read goroutine: no blocking and no Emit* calls.
			b.mu.Lock()
			if a.Code == mudcast.CodeStatus {
				b.lastStatusAckSeq = a.Seq
				if b.pendingDelaySeq != 0 && a.Seq == b.pendingDelaySeq {
					b.pendingDelaySeq = 0
					b.lastDelayAckSeq = a.Seq
				}
				// AckMessage.EffectiveDelaySec is `json:"effective_delay_sec,omitempty"`:
				// the reference hub itself omits effective_delay_sec from s ack JSON when
				// it is 0. Never overwrite a known non-zero delay with an unconfirmed 0;
				// exact-zero confirmation uses welcome / HTTP 200 batch ack / published
				// init (non-omitempty) — see references/protocol-and-sdk.md.
				if a.EffectiveDelaySec != 0 {
					b.effectiveDelay = a.EffectiveDelaySec
				}
			}
			b.mu.Unlock()
		},
		OnError: func(e mudcast.ErrorMessage) {
			b.mu.Lock()
			b.lastHubError = cleanLabel(e.Code + ": " + e.Message)
			b.mu.Unlock()
		},
	})
	if err != nil {
		return fmt.Errorf("hub ingest handshake failed: %w", err)
	}
	w := p.Welcome()
	if w.StreamID != "" {
		streamID = w.StreamID
	}
	watch := resolveWatchURL(b.hubURL, w.WatchURL, streamID)
	if err := validatePublicWebURL(watch); err != nil {
		_ = p.Close(context.Background(), "disconnect")
		return fmt.Errorf("unsafe watch URL from welcome: %w", err)
	}
	b.mu.Lock()
	b.prod = p
	b.live = true
	b.streamID = streamID
	b.sessionID = sessionID
	b.watchURL = watch
	b.opts = o
	b.requestedDelay = o.DelaySec
	b.effectiveDelay = w.EffectiveDelay
	b.pendingDelaySeq = 0
	b.lastDelayAckSeq = 0
	b.mask = mudcast.MaskNone
	b.panicState = panicNone
	b.lastStatusAckSeq = 0
	b.lastHubError = ""
	b.mu.Unlock()
	return nil
}

func resolveWatchURL(base, watch, streamID string) string {
	watch = strings.TrimSpace(watch)
	if strings.HasPrefix(watch, "https://") || strings.HasPrefix(watch, "http://") {
		return watch
	}
	if watch == "" {
		return strings.TrimRight(base, "/") + "/?stream=" + url.QueryEscape(streamID)
	}
	if !strings.HasPrefix(watch, "/") {
		watch = "/" + watch
	}
	return strings.TrimRight(base, "/") + watch
}

func validatePublicWebURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("URL must be http(s) without embedded credentials")
	}
	return nil
}

// EmitOutput preserves the supplied public ANSI/UTF-8 bytes. It never adds a
// newline or reset and returns sent=false when policy or local gates suppress it.
// Every class other than ClassPublicRoom/ClassPublicCombat — including
// ClassUnknown, ClassPrivate, ClassParty, ClassSecret, and any out-of-range
// value — is dropped here before any lock is taken.
func (b *Bridge) EmitOutput(ctx context.Context, class OutputClass, text string) (bool, error) {
	if class != ClassPublicRoom && class != ClassPublicCombat {
		return false, nil
	}
	b.mu.Lock()
	if !b.live || b.prod == nil || b.mask == mudcast.MaskBlackout || b.panicState == panicPending || b.panicState == panicUnconfirmed {
		b.mu.Unlock()
		return false, nil
	}
	p := b.prod
	b.mu.Unlock()
	if err := p.EmitOutput(ctx, []byte(text), ""); err != nil {
		return false, err
	}
	return true, nil
}

// EmitVitals constructs a tiny numeric sideband afresh instead of forwarding
// arbitrary GMCP. GMCP is off by default and suppressed under any mask here.
func (b *Bridge) EmitVitals(ctx context.Context, hp, maxHP int) (bool, error) {
	b.mu.Lock()
	if !b.live || b.prod == nil || !b.opts.ShareGMCP || b.mask != mudcast.MaskNone || b.panicState != panicNone {
		b.mu.Unlock()
		return false, nil
	}
	p := b.prod
	b.mu.Unlock()
	if err := p.EmitGMCP(ctx, "Char.Vitals", map[string]int{"hp": hp, "maxhp": maxHP}, ""); err != nil {
		return false, err
	}
	return true, nil
}

// SetMask gates local capture synchronously when tightening. EmitMask returns
// after write; hub status acks arrive later via OnAck.
func (b *Bridge) SetMask(ctx context.Context, mode string) error {
	switch mode {
	case mudcast.MaskNone, mudcast.MaskMap, mudcast.MaskBlackout:
	default:
		return fmt.Errorf("invalid mask %q", mode)
	}
	b.mu.Lock()
	if !b.live || b.prod == nil {
		b.mu.Unlock()
		return errors.New("not live")
	}
	if b.panicState == panicPending || b.panicState == panicUnconfirmed {
		b.mu.Unlock()
		return errors.New("mask is locked in blackout until panic is confirmed and explicitly unmasked")
	}
	if b.panicState == panicConfirmed && mode != mudcast.MaskBlackout {
		b.mu.Unlock()
		return errors.New("use Unmask to lift a confirmed panic blackout explicitly")
	}
	p := b.prod
	if mode == mudcast.MaskMap || mode == mudcast.MaskBlackout {
		b.mask = mode // close local gate before sending the control
	}
	b.mu.Unlock()
	if err := p.EmitMask(ctx, mode); err != nil {
		return err // keep the stricter local gate closed on write failure
	}
	if mode == mudcast.MaskNone {
		b.mu.Lock()
		b.mask = mode
		b.mu.Unlock()
	}
	return nil
}

// SetDelay requests a streamer delay, including explicit zero. Effective delay
// remains max(policy floors, request). EmitDelay is write-complete only; we record
// its assigned seq (single-worker assumption, using Producer.LastSeq right after
// the write) and clear DelayAckPending only when an s ack with that exact seq
// arrives, not an unrelated mask s ack.
func (b *Bridge) SetDelay(ctx context.Context, seconds int) error {
	if seconds < 0 {
		return errors.New("delay must not be negative")
	}
	b.mu.Lock()
	if !b.live || b.prod == nil || b.panicState == panicPending || b.panicState == panicUnconfirmed {
		b.mu.Unlock()
		return errors.New("cannot change delay while not live or panic is unresolved")
	}
	p := b.prod
	b.mu.Unlock()
	if err := p.EmitDelay(ctx, seconds); err != nil {
		return err
	}
	seq := p.LastSeq()
	b.mu.Lock()
	b.requestedDelay = seconds
	b.pendingDelaySeq = seq
	b.mu.Unlock()
	return nil
}

// SetPanicAckTimeout sets the maximum wait per Panic attempt for the hub's
// matching "p" ack. Must be positive. Useful to make synthetic tests fast and
// to size operator-facing unconfirmed-panic reporting budgets explicitly.
func (b *Bridge) SetPanicAckTimeout(d time.Duration) error {
	if d <= 0 {
		return errors.New("panic ack timeout must be positive")
	}
	b.mu.Lock()
	b.panicAckTimeout = d
	b.mu.Unlock()
	return nil
}

// Panic closes local capture before sending and keeps blackout locked until
// EmitPanic gets the hub's matching acknowledgement. The WS stays open for retry.
// Each attempt is bounded by min(ctx deadline, panicAckTimeout); if a hub drops
// the ack, EmitPanic still blocks for that duration before returning an error
// wrapping ErrPanicUnconfirmed, while Status() concurrently reports panicPending
// and Capturing=false (local capture OFF) — not a hung bridge.
func (b *Bridge) Panic(ctx context.Context, reason string) error {
	b.mu.Lock()
	if b.prod == nil || b.sessionID == "" {
		b.mu.Unlock()
		return errors.New("no active ingest session to purge; no purge was requested")
	}
	p := b.prod
	timeout := b.panicAckTimeout
	if timeout <= 0 {
		timeout = DefaultExamplePanicAckTimeout
	}
	b.mask = mudcast.MaskBlackout
	if b.panicState != panicPending {
		b.panicState = panicPending
	}
	b.mu.Unlock()

	if reason == "" {
		reason = "user_panic"
	}
	panicCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := p.EmitPanic(panicCtx, cleanLabel(reason))
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.prod != p {
		return errors.New("ingest session changed while panic was in flight")
	}
	if err != nil {
		b.panicState = panicUnconfirmed // stays dark locally
		return err                      // wraps mudcast.ErrPanicUnconfirmed
	}
	b.panicState = panicConfirmed // mask stays blackout
	return nil
}

// Unmask is the only method that lifts a confirmed panic hold, besides a brand
// new consented session. It never resumes automatically on a timer or toggle.
func (b *Bridge) Unmask(ctx context.Context) error {
	b.mu.Lock()
	if !b.live || b.prod == nil {
		b.mu.Unlock()
		return errors.New("not live")
	}
	if b.panicState == panicPending || b.panicState == panicUnconfirmed {
		b.mu.Unlock()
		return errors.New("cannot unmask before panic is confirmed")
	}
	p := b.prod
	b.mu.Unlock()
	if err := p.EmitMask(ctx, mudcast.MaskNone); err != nil {
		return err
	}
	b.mu.Lock()
	b.mask = mudcast.MaskNone
	b.panicState = panicNone
	b.mu.Unlock()
	return nil
}

// Stop cancels pairing, or disables local capture immediately and closes ingest
// with an x ("stopped") frame. It neither purges already-sent delay-ring content
// nor revokes the token. During unresolved panic it refuses to close the socket.
func (b *Bridge) Stop(ctx context.Context) error {
	b.mu.Lock()
	if b.pairing {
		b.gen++
		b.pairing = false
		cancel := b.pairingCancel
		b.pairingCancel = nil
		b.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}
	if b.panicState == panicPending || b.panicState == panicUnconfirmed {
		b.mu.Unlock()
		return errors.New("local capture is OFF, but closing now could lose panic confirmation; retry Panic or use Revoke")
	}
	p := b.prod
	b.live = false // local gate off before Close can block
	b.prod = nil
	b.mu.Unlock()
	if p == nil {
		return nil
	}
	return p.Close(ctx, "stopped")
}

// Revoke stops local capture, revokes the Bearer grant hub-side, and drops the
// in-memory token. A failed revoke keeps the token for an explicit retry and
// does not claim the token is dead.
func (b *Bridge) Revoke(ctx context.Context) error {
	b.mu.Lock()
	if b.panicState == panicPending {
		b.mu.Unlock()
		return errors.New("wait for pending panic to report before revoking")
	}
	token := b.token
	p := b.prod
	b.live = false
	b.prod = nil
	b.mu.Unlock()
	if p != nil {
		_ = p.Close(ctx, "stopped")
	}
	if token == "" {
		return nil
	}
	if err := mudcast.RevokeDeviceToken(ctx, b.client, b.hubURL, token); err != nil {
		return fmt.Errorf("token revoke NOT confirmed (local capture is still off): %w", err)
	}
	b.mu.Lock()
	if b.token == token {
		b.token = ""
	}
	b.mu.Unlock()
	return nil
}

func (b *Bridge) Status() StatusReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	return StatusReport{
		HubURL:            b.hubURL,
		Live:              b.live,
		Capturing:         b.live && b.mask != mudcast.MaskBlackout && b.panicState != panicPending && b.panicState != panicUnconfirmed,
		Pairing:           b.pairing,
		StreamID:          b.streamID,
		SessionID:         b.sessionID,
		WatchURL:          b.watchURL,
		RequestedDelaySec: b.requestedDelay,
		EffectiveDelaySec: b.effectiveDelay,
		DelayAckPending:   b.pendingDelaySeq != 0,
		LastDelayAckSeq:   b.lastDelayAckSeq,
		Mask:              b.mask,
		PanicState:        b.panicState,
		PrivacyMode:       b.opts.PrivacyMode,
		VerifiedMUD:       false, // set only after verified hub state is read; never assumed
		TokenHeld:         b.token != "",
		LastStatusAckSeq:  b.lastStatusAckSeq,
		LastHubError:      b.lastHubError,
	}
}

// NewlineStream normalizes CRLF to one LF even when CR and LF arrive in
// different reads/frames. It holds a trailing CR until the next chunk, preserves
// UTF-8 bytes and SGR, and leaves lone CR untouched for the caller to document.
type NewlineStream struct{ pendingCR bool }

func (n *NewlineStream) Feed(s string) string {
	var out strings.Builder
	out.Grow(len(s) + 1)
	if n.pendingCR {
		n.pendingCR = false
		if strings.HasPrefix(s, "\n") {
			out.WriteByte('\n')
			s = s[1:]
		} else {
			out.WriteByte('\r')
		}
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '\r' {
			out.WriteByte(s[i])
			continue
		}
		if i+1 == len(s) {
			n.pendingCR = true
			continue
		}
		if s[i+1] == '\n' {
			out.WriteByte('\n')
			i++
		} else {
			out.WriteByte('\r')
		}
	}
	return out.String()
}

func (n *NewlineStream) Flush() string {
	if !n.pendingCR {
		return ""
	}
	n.pendingCR = false
	return "\r"
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func cleanLabel(s string) string {
	var out []rune
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		out = append(out, r)
		if len(out) >= 200 {
			break
		}
	}
	return strings.TrimSpace(string(out))
}
