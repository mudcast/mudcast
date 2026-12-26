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
	mu         sync.Mutex
	conn       *websocket.Conn
	meta       StreamMeta
	welcome    WelcomeMessage
	seq        uint64
	lastEmit   time.Time
	closed     bool
	readCancel context.CancelFunc
	doneCh     chan struct{}
	readErr    error
}

// DialOptions configures optional authentication and attestation for DialWSWithOptions.
type DialOptions struct {
	BearerToken string
	Attestation *SessionAttestation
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
		dialOpts = &websocket.DialOptions{
			HTTPHeader: http.Header{
				"Authorization": []string{"Bearer " + tok},
			},
		}
	}

	conn, _, err := websocket.Dial(ctx, ingestURL, dialOpts)
	if err != nil {
		return nil, fmt.Errorf("mudcast: dial %s: %w", ingestURL, err)
	}

	hello := HelloMessage{
		Type:        "hello",
		Protocol:    ProtocolVersion,
		Meta:        meta,
		Attestation: opts.Attestation,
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

	readCtx, readCancel := context.WithCancel(context.Background())
	p := &Producer{
		conn:       conn,
		meta:       meta,
		welcome:    reply.WelcomeMessage,
		lastEmit:   time.Now(),
		readCancel: readCancel,
		doneCh:     make(chan struct{}),
	}
	go p.readLoop(readCtx)
	go p.heartbeatLoop(readCtx)
	return p, nil
}

func (p *Producer) readLoop(ctx context.Context) {
	defer close(p.doneCh)
	for {
		if _, _, err := p.conn.Read(ctx); err != nil {
			p.mu.Lock()
			if !p.closed {
				p.readErr = err
			}
			p.mu.Unlock()
			return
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
			p.mu.Lock()
			closed := p.closed
			var err error
			if !closed {
				pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err = wsjson.Write(pingCtx, p.conn, IngestEnvelope{Type: "ping"})
				cancel()
			}
			p.mu.Unlock()
			if closed || err != nil {
				return
			}
		}
	}
}

// Done is closed when the producer's underlying WebSocket connection exits.
func (p *Producer) Done() <-chan struct{} {
	return p.doneCh
}

// Err returns the read error that ended the connection, if it did not close cleanly.
func (p *Producer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readErr
}

// Welcome returns the handshake response from the hub.
func (p *Producer) Welcome() WelcomeMessage {
	return p.welcome
}

// EmitOutput sends an ANSI/UTF-8 terminal output frame, normalizing source encoding if needed.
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
func (p *Producer) EmitMask(ctx context.Context, mode string) error {
	return p.emit(ctx, CodeStatus, StatusPayload{Mask: mode}, "")
}

// EmitPanic purges the unpublished delay ring on the hub and enters blackout.
func (p *Producer) EmitPanic(ctx context.Context, reason string) error {
	return p.emit(ctx, CodePanic, PanicPayload{Reason: reason}, "")
}

// Close emits an exit frame and closes the WebSocket cleanly.
func (p *Producer) Close(ctx context.Context, reason string) error {
	if reason == "" {
		reason = "stopped"
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	_ = p.emitLocked(ctx, CodeExit, ExitPayload{Reason: reason}, "")
	readCancel := p.readCancel
	p.mu.Unlock()

	if readCancel != nil {
		readCancel()
	}
	return p.conn.Close(websocket.StatusNormalClosure, reason)
}

func (p *Producer) emit(ctx context.Context, code string, payload any, pane string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("mudcast: producer closed")
	}
	return p.emitLocked(ctx, code, payload, pane)
}

func (p *Producer) emitLocked(ctx context.Context, code string, payload any, pane string) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("mudcast: marshal %s: %w", code, err)
	}
	if len(data) > MaxFrameBytes {
		return fmt.Errorf("mudcast: frame payload %d exceeds max %d", len(data), MaxFrameBytes)
	}

	now := time.Now()
	dt := now.Sub(p.lastEmit).Milliseconds()
	if dt < 0 {
		dt = 0
	}
	p.lastEmit = now
	p.seq++

	f := Frame{
		Seq:  p.seq,
		DtMS: dt,
		Code: code,
		Pane: pane,
		Data: data,
	}
	return wsjson.Write(ctx, p.conn, IngestEnvelope{Type: "frame", Frame: &f})
}

// PostBatch sends an idempotent HTTPS micro-batch to /v1/ingest/batch.
func PostBatch(ctx context.Context, client *http.Client, endpoint string, req BatchRequest) (*BatchAck, error) {
	if client == nil {
		client = http.DefaultClient
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("mudcast: marshal batch: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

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
	if err := json.NewDecoder(resp.Body).Decode(&ack); err != nil {
		return nil, err
	}
	return &ack, nil
}
