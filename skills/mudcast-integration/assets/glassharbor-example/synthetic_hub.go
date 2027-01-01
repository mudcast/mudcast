package main

// A deliberately small synthetic hub fixture on httptest (127.0.0.1). It models
// pairing, token-bound ingest auth, welcome floors, critical acks, and an
// unpublished in-memory list so tests can observe panic purge. It is NOT a full
// hub, directory, delay scheduler, or viewer server.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const syntheticToken = "mc_ingest_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type hubView struct {
	codeCalls     int
	tokenPolls    int
	panics        int
	revoked       bool
	lastSeq       uint64
	disclosure    mudcast.DeviceCodeRequest
	hellos        []mudcast.HelloMessage
	frames        []mudcast.Frame
	pendingOutput []string
	dropPanicAck  bool
	dropStatusAck bool
	badVerifyURI  bool
	delayFloor    int // synthetic minimum effective delay (default 5; set 0 to test true zero)
}

type syntheticHub struct {
	mu  sync.Mutex
	v   hubView
	srv *httptest.Server
}

func newSyntheticHub() *syntheticHub {
	h := &syntheticHub{v: hubView{delayFloor: 5}}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/device/code", h.deviceCode)
	mux.HandleFunc("/v1/device/token", h.deviceToken)
	mux.HandleFunc("/v1/device/revoke", h.revoke)
	mux.HandleFunc("/v1/ingest", h.ingest)
	mux.HandleFunc("/pair", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("Synthetic pairing page; tests simulate approval in memory.\n"))
	})
	h.srv = httptest.NewServer(mux)
	return h
}

func (h *syntheticHub) Close()      { h.srv.Close() }
func (h *syntheticHub) URL() string { return h.srv.URL }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *syntheticHub) deviceCode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method"})
		return
	}
	var req mudcast.DeviceCodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_json"})
		return
	}
	h.mu.Lock()
	h.v.codeCalls++
	h.v.disclosure = req
	badVerify := h.v.badVerifyURI
	h.mu.Unlock()
	verify := h.srv.URL + "/pair"
	if badVerify {
		verify = "javascript:alert(1)"
	}
	writeJSON(w, http.StatusOK, mudcast.DeviceCodeResponse{
		DeviceCode:      "synthetic-device-code-never-share-7f2c",
		UserCode:        "GLS-234",
		VerificationURI: verify,
		ExpiresIn:       60,
		Interval:        1,
	})
}

func (h *syntheticHub) deviceToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method"})
		return
	}
	var req mudcast.DeviceTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.DeviceCode != "synthetic-device-code-never-share-7f2c" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	h.mu.Lock()
	h.v.tokenPolls++
	poll := h.v.tokenPolls
	revoked := h.v.revoked
	h.mu.Unlock()
	if revoked {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	switch poll {
	case 1:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "authorization_pending"})
	case 2:
		w.Header().Set("Retry-After", "2")
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "slow_down", "retry_after_sec": 2})
	default:
		writeJSON(w, http.StatusOK, mudcast.DeviceTokenResponse{
			AccessToken: syntheticToken,
			TokenType:   "Bearer",
			Broadcaster: "synthetic_wren",
			StreamID:    "glassharbor-synthetic-wren",
			ExpiresIn:   3600,
		})
	}
}

func (h *syntheticHub) revoke(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+syntheticToken || r.Header.Get("Origin") != h.srv.URL {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized"})
		return
	}
	h.v.revoked = true
	w.WriteHeader(http.StatusNoContent)
}

func (h *syntheticHub) ingest(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	revoked := h.v.revoked
	h.mu.Unlock()
	if revoked || r.Header.Get("Authorization") != "Bearer "+syntheticToken {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()
	var env mudcast.IngestEnvelope
	if err := wsjson.Read(ctx, c, &env); err != nil || env.Type != "hello" || env.Hello == nil {
		return
	}
	hello := *env.Hello
	if hello.Protocol != mudcast.ProtocolVersion {
		_ = wsjson.Write(ctx, c, mudcast.ErrorMessage{Type: "error", Code: "unsupported_protocol", Message: "unsupported"})
		return
	}
	h.mu.Lock()
	h.v.hellos = append(h.v.hellos, hello)
	lastSeq := h.v.lastSeq
	h.mu.Unlock()
	h.mu.Lock()
	floor := h.v.delayFloor
	h.mu.Unlock()
	eff := max(hello.Meta.DelaySec, floor) // synthetic hub floor (5s by default)
	welcome := mudcast.WelcomeMessage{
		Type:             "welcome",
		Protocol:         mudcast.ProtocolVersion,
		StreamID:         hello.Meta.StreamID,
		SessionID:        hello.Meta.SessionID,
		EffectiveDelay:   eff,
		WatchURL:         "/?stream=" + url.QueryEscape(hello.Meta.StreamID),
		MaxFrameBytes:    mudcast.MaxFrameBytes,
		HeartbeatSec:     15,
		AcceptedProfiles: []string{mudcast.ProfileBasic},
		LastSeq:          lastSeq,
	}
	if err := wsjson.Write(ctx, c, welcome); err != nil {
		return
	}
	ingestMask := mudcast.MaskNone
	for {
		if err := wsjson.Read(ctx, c, &env); err != nil {
			return
		}
		if env.Type == "ping" {
			if err := wsjson.Write(ctx, c, map[string]string{"type": "pong"}); err != nil {
				return
			}
			continue
		}
		if env.Type != "frame" || env.Frame == nil {
			continue
		}
		f := *env.Frame
		// wsjson.Read may reuse buffers on the next read; retain immutable bytes.
		f.Data = append(json.RawMessage(nil), f.Data...)
		h.mu.Lock()
		h.v.frames = append(h.v.frames, f)
		if f.Seq > h.v.lastSeq {
			h.v.lastSeq = f.Seq
		}
		dropAck := h.v.dropPanicAck
		dropStatus := h.v.dropStatusAck
		h.mu.Unlock()

		switch f.Code {
		case mudcast.CodeOutput:
			if ingestMask != mudcast.MaskBlackout {
				var text string
				if json.Unmarshal(f.Data, &text) == nil {
					h.mu.Lock()
					h.v.pendingOutput = append(h.v.pendingOutput, text)
					h.mu.Unlock()
				}
			}
		case mudcast.CodeStatus:
			var st mudcast.StatusPayload
			if err := json.Unmarshal(f.Data, &st); err == nil && st.Mask != "" {
				ingestMask = st.Mask
			}
			if st.DelaySecSet {
				h.mu.Lock()
				floor := h.v.delayFloor
				h.mu.Unlock()
				eff = max(st.DelaySec, floor)
			}
			if !dropStatus {
				_ = wsjson.Write(ctx, c, mudcast.AckMessage{
					Type: "ack", Code: f.Code, Seq: f.Seq, EffectiveDelaySec: eff,
				})
			}
		case mudcast.CodeExit:
			_ = wsjson.Write(ctx, c, mudcast.AckMessage{Type: "ack", Code: f.Code, Seq: f.Seq})
		case mudcast.CodePanic:
			h.mu.Lock()
			h.v.pendingOutput = nil // wipe simulated [t_pub, t_now] ring
			h.v.panics++
			h.mu.Unlock()
			ingestMask = mudcast.MaskBlackout
			if !dropAck {
				if err := wsjson.Write(ctx, c, mudcast.AckMessage{Type: "ack", Code: mudcast.CodePanic, Seq: f.Seq}); err != nil {
					return
				}
			}
		}
	}
}

func (h *syntheticHub) snapshot() hubView {
	h.mu.Lock()
	defer h.mu.Unlock()
	v := h.v
	v.hellos = append([]mudcast.HelloMessage(nil), v.hellos...)
	v.frames = append([]mudcast.Frame(nil), v.frames...)
	v.pendingOutput = append([]string(nil), v.pendingOutput...)
	return v
}

func (h *syntheticHub) setOptions(edit func(*hubView)) {
	h.mu.Lock()
	edit(&h.v)
	h.mu.Unlock()
}

var errFrameNotSeen = errors.New("expected frame not observed before deadline")

func (h *syntheticHub) joinedFrames() string {
	v := h.snapshot()
	var b strings.Builder
	for _, f := range v.frames {
		b.Write(f.Data)
		b.WriteByte('\n')
	}
	return b.String()
}
