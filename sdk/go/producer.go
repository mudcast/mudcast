package mudcast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Producer emits ordered MCSP v0.2 frames to a MUDcast hub over WebSocket.
type Producer struct {
	writeSem   chan struct{} // serializes writes and seq assignment; acquirable with a context
	mu         sync.Mutex    // guards closed, readErr, hubErr, acks
	conn       *websocket.Conn
	meta       StreamMeta
	welcome    WelcomeMessage
	seq        uint64 // guarded by writeSem
	lastEmit   time.Time
	closed     bool
	readCancel context.CancelFunc
	doneCh     chan struct{}
	readErr    error
	hubErr     error
	acks       map[uint64]ackWaiter
	onError    func(ErrorMessage)
	onAck      func(AckMessage)
}

// ackWaiter is a pending ack-gated emit (currently EmitPanic). Matching
// requires both seq and frame code, so a critical ("s"/"x") ack from
// the hub can never resolve a panic waiter.
type ackWaiter struct {
	code string
	ch   chan error
}

// DialOptions configures optional authentication and attestation for DialWSWithOptions.
type DialOptions struct {
	BearerToken string
	Attestation *SessionAttestation
	// ResumeFromSeq is the last seq this producer emitted for meta.SessionID.
	ResumeFromSeq uint64
	// AllowInsecure permits sending BearerToken over ws:// to a non-loopback host.
	AllowInsecure bool
	// OnError receives asynchronous hub errors. It runs on the read goroutine and
	// must not block or call EmitPanic.
	OnError func(ErrorMessage)
	// OnAck receives hub acknowledgements for critical frames ("p"/"s"/"x")
	// and deduplicated frames. It runs on the read goroutine and must not
	// block or call EmitPanic. EmitPanic does not need it (it waits for its
	// own ack); it exists so mask/delay/exit confirmations, which the
	// fire-and-forget emit methods do not wait for, remain observable.
	OnAck func(AckMessage)
}

// DialWS connects to a MUDcast hub WebSocket ingest endpoint and completes the Hello/Welcome handshake.
func DialWS(ctx context.Context, ingestURL string, meta StreamMeta) (*Producer, error) {
	return DialWSWithOptions(ctx, ingestURL, meta, DialOptions{})
}

// DialWSWithToken connects to a MUDcast hub WebSocket ingest endpoint with an optional Bearer token
// and completes the Hello/Welcome handshake.
func DialWSWithToken(ctx context.Context, ingestURL, bearerToken string, meta StreamMeta) (*Producer, error) {
	return DialWSWithOptions(ctx, ingestURL, meta, DialOptions{BearerToken: bearerToken})
}

// DialWSWithOptions connects to a MUDcast hub WebSocket ingest endpoint with optional Bearer auth
// and Ed25519 session attestation, then completes the Hello/Welcome handshake.
func DialWSWithOptions(ctx context.Context, ingestURL string, meta StreamMeta, opts DialOptions) (*Producer, error) {
	if meta.StreamID == "" {
		return nil, errors.New("mudcast: stream_id is required")
	}
	if meta.SessionID == "" {
		meta.SessionID = fmt.Sprintf("sess-%d", time.Now().UnixNano())
	}
	if meta.StartedAt.IsZero() {
		meta.StartedAt = time.Now().UTC()
	}
	if meta.Term.Cols <= 0 {
		meta.Term.Cols = 80
	}
	if meta.Term.Rows <= 0 {
		meta.Term.Rows = 28
	}
	if len(meta.Capabilities.Profiles) == 0 {
		meta.Capabilities.Profiles = []string{ProfileBasic}
	}
	if meta.Capabilities.PrivacyMode == "" {
		meta.Capabilities.PrivacyMode = PrivacyNone
	}
	if meta.BroadcasterType == "" {
		meta.BroadcasterType = BroadcasterHuman
	}

	var dialOpts *websocket.DialOptions
	if tok := strings.TrimSpace(opts.BearerToken); tok != "" {
		if !opts.AllowInsecure {
			if err := requireSecureURL(ingestURL); err != nil {
				return nil, err
			}
		}
		dialOpts = &websocket.DialOptions{
			HTTPClient: noRedirect(nil),
			HTTPHeader: http.Header{
				"Authorization": []string{"Bearer " + tok},
			},
		}
	}

	ctx, cancel := withDefaultTimeout(ctx, DefaultHandshakeTimeout)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, ingestURL, dialOpts)
	if err != nil {
		return nil, fmt.Errorf("mudcast: dial %s: %w", ingestURL, err)
	}

	hello := HelloMessage{
		Type:          "hello",
		Protocol:      ProtocolVersion,
		Meta:          meta,
		Attestation:   opts.Attestation,
		ResumeFromSeq: opts.ResumeFromSeq,
	}
	if err := wsjson.Write(ctx, conn, IngestEnvelope{Type: "hello", Hello: &hello}); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "hello write failed")
		return nil, fmt.Errorf("mudcast: send hello: %w", err)
	}

	var reply struct {
		WelcomeMessage
		Error   *ErrorMessage `json:"error,omitempty"`
		Code    string        `json:"code,omitempty"`
		Message string        `json:"message,omitempty"`
	}
	if err := wsjson.Read(ctx, conn, &reply); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "welcome read failed")
		return nil, fmt.Errorf("mudcast: read welcome: %w", err)
	}
	if reply.Type == "error" {
		_ = conn.Close(websocket.StatusPolicyViolation, "hello rejected")
		if reply.Error != nil {
			return nil, fmt.Errorf("mudcast: hub error (%s): %s", reply.Error.Code, reply.Error.Message)
		}
		if reply.Code != "" || reply.Message != "" {
			return nil, fmt.Errorf("mudcast: hub error (%s): %s", reply.Code, reply.Message)
		}
		return nil, errors.New("mudcast: hub rejected hello")
	}
	if reply.Type != "welcome" {
		_ = conn.Close(websocket.StatusPolicyViolation, "unexpected handshake reply")
		return nil, fmt.Errorf("mudcast: expected welcome, got %q", reply.Type)
	}
	if reply.Protocol != "" && reply.Protocol != ProtocolVersion {
		_ = conn.Close(websocket.StatusPolicyViolation, "unsupported protocol version")
		return nil, fmt.Errorf("mudcast: hub protocol %q does not match %q", reply.Protocol, ProtocolVersion)
	}

	resumeSeq := max(reply.LastSeq, opts.ResumeFromSeq)
	for _, seq := range reply.LastSeqByPane {
		resumeSeq = max(resumeSeq, seq)
	}
	readCtx, readCancel := context.WithCancel(context.Background())
	p := &Producer{
		writeSem:   make(chan struct{}, 1),
		conn:       conn,
		meta:       meta,
		welcome:    reply.WelcomeMessage,
		seq:        resumeSeq,
		lastEmit:   time.Now(),
		readCancel: readCancel,
		doneCh:     make(chan struct{}),
		acks:       make(map[uint64]ackWaiter),
		onError:    opts.OnError,
		onAck:      opts.OnAck,
	}
	go p.readLoop(readCtx)
	go p.heartbeatLoop(readCtx)
	return p, nil
}

func (p *Producer) readLoop(ctx context.Context) {
	defer close(p.doneCh)
	for {
		_, raw, err := p.conn.Read(ctx)
		if err != nil {
			p.mu.Lock()
			if !p.closed {
				p.readErr = err
			}
			p.mu.Unlock()
			return
		}
		p.handleReply(raw)
	}
}

func (p *Producer) handleReply(raw []byte) {
	var msg struct {
		Type              string        `json:"type"`
		Seq               uint64        `json:"seq"`
		Code              string        `json:"code"`
		Deduplicated      bool          `json:"deduplicated"`
		DroppedFrames     uint64        `json:"dropped_frames"`
		EffectiveDelaySec int           `json:"effective_delay_sec"`
		Error             *ErrorMessage `json:"error"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	switch {
	case msg.Type == "ack":
		// Keep reading past every ack. Only a waiter registered for the
		// same seq and code (EmitPanic) resolves; critical acks for
		// fire-and-forget frames are observed via OnAck and otherwise
		// ignored, so a hub that acks "s"/"x" cannot stall or falsely
		// confirm a panic. Older hubs that ack only "p" behave as before.
		p.mu.Lock()
		if w, ok := p.acks[msg.Seq]; ok && w.code == msg.Code {
			delete(p.acks, msg.Seq)
			w.ch <- nil
		}
		p.mu.Unlock()
		if p.onAck != nil {
			p.onAck(AckMessage{
				Type:              "ack",
				Code:              msg.Code,
				Seq:               msg.Seq,
				Deduplicated:      msg.Deduplicated,
				DroppedFrames:     msg.DroppedFrames,
				EffectiveDelaySec: msg.EffectiveDelaySec,
			})
		}
	case msg.Type == "error" && msg.Error != nil:
		e := *msg.Error
		err := fmt.Errorf("mudcast: hub error (%s): %s", e.Code, e.Message)
		p.mu.Lock()
		p.hubErr = err
		for seq, w := range p.acks {
			if e.Seq == seq || (e.Seq == 0 && !e.Retryable) {
				delete(p.acks, seq)
				w.ch <- err
			}
		}
		p.mu.Unlock()
		if p.onError != nil {
			p.onError(e)
		}
	}
}

func (p *Producer) heartbeatLoop(ctx context.Context) {
	sec := p.welcome.HeartbeatSec
	if sec <= 0 {
		sec = 15
	}
	ticker := time.NewTicker(time.Duration(sec) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.doneCh:
			return
		case <-ticker.C:
			if err := p.ping(ctx); err != nil {
				return
			}
		}
	}
}

func (p *Producer) ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := p.lockWrite(ctx); err != nil {
		return err
	}
	defer p.unlockWrite()
	if p.isClosed() {
		return errors.New("mudcast: producer closed")
	}
	return wsjson.Write(ctx, p.conn, IngestEnvelope{Type: "ping"})
}

func (p *Producer) lockWrite(ctx context.Context) error {
	select {
	case p.writeSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("mudcast: waiting to write: %w", ctx.Err())
	}
}

func (p *Producer) unlockWrite() { <-p.writeSem }

func (p *Producer) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d)
}

// Done is closed when the producer's underlying WebSocket connection exits.
func (p *Producer) Done() <-chan struct{} {
	return p.doneCh
}

// Err returns the latest asynchronous hub error, or else the read error that ended
// the connection if it did not close cleanly.
func (p *Producer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hubErr != nil {
		return p.hubErr
	}
	return p.readErr
}

// LastSeq returns the last frame seq assigned; pass it as DialOptions.ResumeFromSeq
// with the same SessionID to resume.
func (p *Producer) LastSeq() uint64 {
	p.writeSem <- struct{}{}
	defer p.unlockWrite()
	return p.seq
}

// Welcome returns the handshake response from the hub.
func (p *Producer) Welcome() WelcomeMessage {
	return p.welcome
}

// EmitOutput sends an "o" terminal output frame whose data is UTF-8 JSON text
// (RFC 8259). raw must be in the original source encoding declared by
// Term.SourceEncoding: "latin1"/"iso-8859-1", "cp1252"/"windows-1252", or
// UTF-8 when "utf-8", empty, or unrecognized. EmitOutput converts raw once
// with NormalizeUTF8 and leaves Term.SourceEncoding unchanged, so hello and
// stream metadata keep e.g. "source_encoding": "latin1" while frame data is UTF-8.
//
// Callers must pass raw source bytes, not text already converted to UTF-8,
// unless Term.SourceEncoding is "utf-8" (or empty): passing UTF-8 bytes with
// a latin1/cp1252 SourceEncoding double-encodes them (mojibake such as "Ã©").
// NormalizeUTF8 is stateless, so when feeding arbitrary byte chunks of a
// multi-byte UTF-8 stream, callers must carry incomplete trailing runes
// (e.g. via utf8.FullRune) into the next chunk; partial sequences passed to
// EmitOutput on their own are replaced with U+FFFD.
func (p *Producer) EmitOutput(ctx context.Context, raw []byte, pane string) error {
	text := NormalizeUTF8(raw, p.meta.Term.SourceEncoding)
	return p.emit(ctx, CodeOutput, text, pane)
}

// EmitGMCP sends a structured GMCP state update frame.
func (p *Producer) EmitGMCP(ctx context.Context, pkg string, data any, pane string) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("mudcast: marshal gmcp %s: %w", pkg, err)
	}
	return p.emit(ctx, CodeGMCP, GMCPPayload{Pkg: pkg, Data: raw}, pane)
}

// EmitAgentTrace sends an AI broadcaster decision-trace frame.
func (p *Producer) EmitAgentTrace(ctx context.Context, trace AgentTracePayload, pane string) error {
	if trace.Timestamp == "" {
		trace.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	return p.emit(ctx, CodeAgentTrace, trace, pane)
}

// EmitMarker records a bookmark or clip marker.
func (p *Producer) EmitMarker(ctx context.Context, label, kind string) error {
	return p.emit(ctx, CodeMarker, MarkerPayload{Label: label, Kind: kind}, "")
}

// EmitMask updates the stream masking mode ("none", "map", "blackout").
// It returns after the frame is written; the hub's "s" ack (when received)
// is delivered to OnAck. Unlike EmitPanic it does not wait for that ack,
// so it also works against older hubs that ack only "p".
func (p *Producer) EmitMask(ctx context.Context, mode string) error {
	return p.emit(ctx, CodeStatus, StatusPayload{Mask: mode}, "")
}

// EmitDelay changes the streamer delay. It can request zero; the hub still
// applies any MUD or hub minimum. Struct users get the same explicit-zero
// wire form from DelayPayload (see StatusPayload). Like EmitMask it
// returns after the write; the hub's "s" ack arrives via OnAck.
func (p *Producer) EmitDelay(ctx context.Context, seconds int) error {
	if seconds < 0 {
		return errors.New("mudcast: delay must not be negative")
	}
	return p.emit(ctx, CodeStatus, DelayPayload(seconds), "")
}

// EmitPanic purges the unpublished delay ring on the hub and enters blackout.
// It returns nil only after the hub acknowledges the purge. A context without a
// deadline is bounded by DefaultPanicAckTimeout. Failures wrap ErrPanicUnconfirmed.
func (p *Producer) EmitPanic(ctx context.Context, reason string) error {
	ctx, cancel := withDefaultTimeout(ctx, DefaultPanicAckTimeout)
	defer cancel()

	ack := make(chan error, 1)
	var seq uint64
	err := p.send(ctx, CodePanic, PanicPayload{Reason: reason}, "", func(s uint64) {
		seq = s
		p.mu.Lock()
		p.acks[s] = ackWaiter{code: CodePanic, ch: ack}
		p.mu.Unlock()
	})
	defer func() {
		p.mu.Lock()
		delete(p.acks, seq)
		p.mu.Unlock()
	}()
	if err == nil {
		select {
		case err = <-ack:
		case <-ctx.Done():
			err = ctx.Err()
		case <-p.doneCh:
			select {
			case err = <-ack: // ack raced with connection close
			default:
				err = errors.New("mudcast: connection closed before acknowledgement")
			}
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPanicUnconfirmed, err)
	}
	return nil
}

// Close emits an exit frame and closes the WebSocket cleanly.
func (p *Producer) Close(ctx context.Context, reason string) error {
	if reason == "" {
		reason = "stopped"
	}
	ctx, cancel := withDefaultTimeout(ctx, DefaultWriteTimeout)
	defer cancel()

	lockErr := p.lockWrite(ctx)
	p.mu.Lock()
	wasClosed := p.closed
	p.closed = true
	p.mu.Unlock()
	if lockErr == nil {
		if !wasClosed {
			_ = p.writeFrameLocked(ctx, CodeExit, ExitPayload{Reason: reason}, "", nil)
		}
		p.unlockWrite()
	}
	if wasClosed {
		return nil
	}

	defer p.readCancel()
	if lockErr != nil {
		_ = p.conn.CloseNow()
		return lockErr
	}
	// Close before cancelling the reader: cancelling a read drops the connection.
	return p.conn.Close(websocket.StatusNormalClosure, reason)
}

func (p *Producer) emit(ctx context.Context, code string, payload any, pane string) error {
	ctx, cancel := withDefaultTimeout(ctx, DefaultWriteTimeout)
	defer cancel()
	return p.send(ctx, code, payload, pane, nil)
}

func (p *Producer) send(ctx context.Context, code string, payload any, pane string, onSeq func(uint64)) error {
	if err := p.lockWrite(ctx); err != nil {
		return err
	}
	defer p.unlockWrite()
	if p.isClosed() {
		return errors.New("mudcast: producer closed")
	}
	return p.writeFrameLocked(ctx, code, payload, pane, onSeq)
}

// writeFrameLocked requires writeSem. onSeq runs before the frame is written.
func (p *Producer) writeFrameLocked(ctx context.Context, code string, payload any, pane string, onSeq func(uint64)) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("mudcast: marshal %s: %w", code, err)
	}
	// The hub may advertise a lower limit than the protocol maximum, never a higher one.
	// Panic is exempt: a privacy control must not be withheld by a size negotiation.
	limit := MaxFrameBytes
	if n := p.welcome.MaxFrameBytes; n > 0 && n < limit && code != CodePanic {
		limit = n
	}
	if len(data) > limit {
		return fmt.Errorf("mudcast: frame payload %d exceeds max %d", len(data), limit)
	}

	now := time.Now()
	dt := now.Sub(p.lastEmit).Milliseconds()
	if dt < 0 {
		dt = 0
	}
	p.lastEmit = now
	p.seq++
	if onSeq != nil {
		onSeq(p.seq)
	}

	f := Frame{
		Seq:  p.seq,
		DtMS: dt,
		Code: code,
		Pane: pane,
		Data: data,
	}
	return wsjson.Write(ctx, p.conn, IngestEnvelope{Type: "frame", Frame: &f})
}

// BatchOptions configures authentication for PostBatchWithOptions.
type BatchOptions struct {
	BearerToken string
	// Attestation is attached to req.Hello when the batch carries one.
	Attestation *SessionAttestation
	// AllowInsecure permits sending BearerToken over http:// to a non-loopback host.
	AllowInsecure bool
}

// PostBatch sends an idempotent HTTPS micro-batch to /v1/ingest/batch.
func PostBatch(ctx context.Context, client *http.Client, endpoint string, req BatchRequest) (*BatchAck, error) {
	return PostBatchWithOptions(ctx, client, endpoint, req, BatchOptions{})
}

// PostBatchWithOptions is PostBatch with Bearer auth and session attestation.
// A panic frame in the batch is confirmed only when the returned error is nil.
// Confirmation needs a nonempty BatchID and an ack covering every frame; any
// failure of a batch carrying a panic wraps ErrPanicUnconfirmed.
func PostBatchWithOptions(ctx context.Context, client *http.Client, endpoint string, req BatchRequest, opts BatchOptions) (*BatchAck, error) {
	panics := false
	for _, f := range req.Frames {
		panics = panics || f.Code == CodePanic
	}
	ack, err := postBatch(ctx, client, endpoint, req, opts)
	if !panics {
		return ack, err
	}
	switch {
	case err != nil:
	case req.BatchID == "":
		err = errors.New("mudcast: batch_id is required to correlate a panic acknowledgement")
	case ack.Accepted+ack.Deduplicated < len(req.Frames):
		err = errors.New("mudcast: batch ack does not cover every frame")
	default:
		return ack, nil
	}
	return nil, fmt.Errorf("%w: %w", ErrPanicUnconfirmed, err)
}

func postBatch(ctx context.Context, client *http.Client, endpoint string, req BatchRequest, opts BatchOptions) (*BatchAck, error) {
	tok := strings.TrimSpace(opts.BearerToken)
	if tok != "" {
		if !opts.AllowInsecure {
			if err := requireSecureURL(endpoint); err != nil {
				return nil, err
			}
		}
		client = noRedirect(client)
	}
	if client == nil {
		client = http.DefaultClient
	}
	if opts.Attestation != nil && req.Hello != nil {
		hello := *req.Hello
		hello.Attestation = opts.Attestation
		req.Hello = &hello
	}
	ctx, cancel := withDefaultTimeout(ctx, DefaultHTTPTimeout)
	defer cancel()

	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("mudcast: marshal batch: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if tok != "" {
		httpReq.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("mudcast: batch status %d: %s", resp.StatusCode, string(msg))
	}
	var ack BatchAck
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&ack); err != nil {
		return nil, err
	}
	if ack.BatchID != req.BatchID {
		return nil, fmt.Errorf("mudcast: batch ack id %q does not match %q", ack.BatchID, req.BatchID)
	}
	return &ack, nil
}
