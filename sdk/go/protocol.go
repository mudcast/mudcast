package mudcast

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ProtocolVersion = "mcsp/0.2"

	ProfileBasic    = "basic"
	ProfileTerminal = "terminal"

	BroadcasterHuman = "human"
	BroadcasterAI    = "ai"

	PrivacyStructural = "structural"
	PrivacyHeuristic  = "heuristic"
	PrivacyNone       = "none"

	MaskNone     = "none"
	MaskMap      = "map"
	MaskBlackout = "blackout"

	DefaultPane = "main"

	MaxFrameBytes    = 32 * 1024
	MaxSnapshotBytes = 64 * 1024
)

// Frame codes defined by MCSP v0.2.
const (
	CodeOutput     = "o"
	CodeGMCP       = "g"
	CodeMarker     = "m"
	CodeResize     = "r"
	CodeAgentTrace = "a"
	CodeStatus     = "s"
	CodePanic      = "p"
	CodeExit       = "x"
)

// Capabilities describes independent authentication, privacy, delay, and rendering properties.
type Capabilities struct {
	VerifiedMUD    bool     `json:"verified_mud"`
	PrivacyMode    string   `json:"privacy_mode"` // structural | heuristic | none
	DelayEnforced  bool     `json:"delay_enforced"`
	ZoneAwareDelay bool     `json:"zone_aware_delay,omitempty"`
	Profiles       []string `json:"profiles"`
}

// RetentionPolicy declares explicit broadcaster consent for clips and VODs.
type RetentionPolicy struct {
	AllowClips bool `json:"allow_clips"`
	AllowVOD   bool `json:"allow_vod"`
}

// AgentMeta provides optional metadata for autonomous or semi-autonomous AI broadcasters.
type AgentMeta struct {
	Name    string `json:"name"`
	Model   string `json:"model,omitempty"`
	Harness string `json:"harness,omitempty"`
	Goal    string `json:"goal,omitempty"`
}

// TermConfig declares terminal dimensions and original source encoding metadata.
type TermConfig struct {
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
	SourceEncoding string `json:"source_encoding,omitempty"` // utf-8 | latin1
}

// StreamMeta holds immutable and slowly changing session metadata.
type StreamMeta struct {
	StreamID        string          `json:"stream_id"`
	SessionID       string          `json:"session_id"`
	Slug            string          `json:"slug,omitempty"`
	Title           string          `json:"title"`
	MUD             string          `json:"mud"`
	MUDName         string          `json:"mud_name,omitempty"`
	PlayURL         string          `json:"play_url,omitempty"`
	Broadcaster     string          `json:"broadcaster"`
	BroadcasterType string          `json:"broadcaster_type"` // human | ai
	Character       string          `json:"character,omitempty"`
	Agent           *AgentMeta      `json:"agent,omitempty"`
	Capabilities    Capabilities    `json:"capabilities"`
	Retention       RetentionPolicy `json:"retention"`
	Term            TermConfig      `json:"term"`
	DelaySec        int             `json:"delay_sec"`
	StartedAt       time.Time       `json:"started_at"`
}

// SessionAttestation carries a MUD server's Ed25519 signature attesting that a stream belongs to that MUD.
type SessionAttestation struct {
	Domain          string    `json:"domain"`
	MUD             string    `json:"mud"`
	Character       string    `json:"character,omitempty"`
	BroadcasterType string    `json:"broadcaster_type,omitempty"`
	MinDelaySec     int       `json:"min_delay_sec,omitempty"`
	IssuedAt        time.Time `json:"issued_at"`
	KeyID           string    `json:"kid"`
	Signature       string    `json:"sig"`
}

// HelloMessage is sent by a producer to start or resume an ingest session.
type HelloMessage struct {
	Type          string              `json:"type"` // "hello"
	Protocol      string              `json:"protocol"`
	Meta          StreamMeta          `json:"meta"`
	ResumeFromSeq uint64              `json:"resume_from_seq,omitempty"`
	Attestation   *SessionAttestation `json:"attestation,omitempty"`
}

// WelcomeMessage is returned by the hub after accepting a HelloMessage.
type WelcomeMessage struct {
	Type             string `json:"type"` // "welcome"
	Protocol         string `json:"protocol"`
	StreamID         string `json:"stream_id"`
	SessionID        string `json:"session_id"`
	EffectiveDelay   int    `json:"effective_delay_sec"`
	WatchURL         string `json:"watch_url,omitempty"`
	MaxFrameBytes    int    `json:"max_frame_bytes"`
	HeartbeatSec     int    `json:"heartbeat_sec"`
	AcceptedProfiles []string `json:"accepted_profiles"`
}

// ErrorMessage carries structured protocol errors.
type ErrorMessage struct {
	Type      string `json:"type"` // "error"
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

// Frame is a single ordered MCSP v0.2 event.
type Frame struct {
	Seq  uint64          `json:"seq"`
	DtMS int64           `json:"dt_ms"`
	Code string          `json:"code"`
	Pane string          `json:"pane,omitempty"`
	Data json.RawMessage `json:"data"`
}

// EffectivePane returns the frame's pane or DefaultPane when omitted.
func (f Frame) EffectivePane() string {
	if f.Pane == "" {
		return DefaultPane
	}
	return f.Pane
}

// GMCPPayload is the data payload for CodeGMCP ("g") frames.
type GMCPPayload struct {
	Pkg  string          `json:"pkg"`
	Data json.RawMessage `json:"data"`
}

// MarkerPayload is the data payload for CodeMarker ("m") frames.
type MarkerPayload struct {
	Label string `json:"label"`
	Kind  string `json:"kind"` // clip | chapter
}

// AgentTracePayload is the data payload for CodeAgentTrace ("a") frames.
type AgentTracePayload struct {
	Step       int      `json:"step,omitempty"`
	Choice     string   `json:"choice"`
	Candidates []string `json:"candidates,omitempty"`
	Goal       string   `json:"goal,omitempty"`
	Note       string   `json:"note,omitempty"`
	Timestamp  string   `json:"ts,omitempty"`
}

// StatusPayload is the data payload for CodeStatus ("s") frames.
type StatusPayload struct {
	Mask     string `json:"mask,omitempty"` // none | map | blackout
	DelaySec int    `json:"delay_sec,omitempty"`
	State    string `json:"state,omitempty"` // live | reconnecting | stopped
}

// PanicPayload is the data payload for CodePanic ("p") frames.
type PanicPayload struct {
	Reason string `json:"reason,omitempty"`
}

// ExitPayload is the data payload for CodeExit ("x") frames.
type ExitPayload struct {
	Reason string `json:"reason"` // stopped | disconnect | revoked
}

// IngestEnvelope wraps producer->hub WebSocket messages.
type IngestEnvelope struct {
	Type  string        `json:"type"` // "hello" | "frame" | "ping"
	Hello *HelloMessage `json:"hello,omitempty"`
	Frame *Frame        `json:"frame,omitempty"`
}

// BatchRequest is posted to /v1/ingest/batch for HTTP micro-batching (e.g. Mudlet postHTTP).
type BatchRequest struct {
	BatchID   string       `json:"batch_id"`
	StreamID  string       `json:"stream_id"`
	SessionID string       `json:"session_id"`
	Hello     *HelloMessage `json:"hello,omitempty"`
	Frames    []Frame      `json:"frames"`
}

// BatchAck is returned by /v1/ingest/batch.
type BatchAck struct {
	BatchID        string `json:"batch_id"`
	Accepted       int    `json:"accepted"`
	Deduplicated   int    `json:"deduplicated"`
	HighestSeq     uint64 `json:"highest_seq"`
	EffectiveDelay int    `json:"effective_delay_sec"`
}

// InitSnapshot is delivered to late-joining viewers strictly at the delayed publication horizon t_pub.
type InitSnapshot struct {
	Meta           StreamMeta                 `json:"meta"`
	PublishedAt    time.Time                  `json:"published_at"`
	LastSeq        uint64                     `json:"last_seq"`
	EffectiveDelay int                        `json:"effective_delay_sec"`
	Mask           string                     `json:"mask"`
	State          string                     `json:"state"` // live | reconnecting | ended
	Scrollback     []string                   `json:"scrollback"`
	GMCPLatest     map[string]json.RawMessage `json:"gmcp_latest"`
	RecentAgent    []AgentTracePayload        `json:"recent_agent,omitempty"`
	ViewerCount    int                        `json:"viewer_count"`
}

// WatchEnvelope wraps hub->viewer WebSocket messages.
type WatchEnvelope struct {
	Type        string        `json:"type"` // "init" | "frame" | "viewers" | "error" | "pong"
	Init        *InitSnapshot `json:"init,omitempty"`
	Frame       *Frame        `json:"frame,omitempty"`
	ViewerCount *int          `json:"viewer_count,omitempty"`
	Error       *ErrorMessage `json:"error,omitempty"`
}

// StreamSummary is returned by GET /v1/streams strictly from published (<= t_pub) state.
type StreamSummary struct {
	StreamID        string          `json:"stream_id"`
	Slug            string          `json:"slug,omitempty"`
	Title           string          `json:"title"`
	MUD             string          `json:"mud"`
	MUDName         string          `json:"mud_name,omitempty"`
	PlayURL         string          `json:"play_url,omitempty"`
	Broadcaster     string          `json:"broadcaster"`
	BroadcasterType string          `json:"broadcaster_type"`
	Character       string          `json:"character,omitempty"`
	Agent           *AgentMeta      `json:"agent,omitempty"`
	Capabilities    Capabilities    `json:"capabilities"`
	EffectiveDelay  int             `json:"effective_delay_sec"`
	State           string          `json:"state"`
	ViewerCount     int             `json:"viewer_count"`
	RoomName        string          `json:"room_name,omitempty"`
	ZoneName        string          `json:"zone_name,omitempty"`
	StartedAt       time.Time       `json:"started_at"`
}

// McastHeader is the first line of a .mcast NDJSON replay/clip file.
type McastHeader struct {
	Version         int             `json:"version"`
	Format          string          `json:"format"` // "mcast"
	Protocol        string          `json:"protocol"`
	MUD             string          `json:"mud"`
	MUDName         string          `json:"mud_name,omitempty"`
	PlayURL         string          `json:"play_url,omitempty"`
	Broadcaster     string          `json:"broadcaster"`
	BroadcasterType string          `json:"broadcaster_type"`
	Character       string          `json:"character,omitempty"`
	Agent           *AgentMeta      `json:"agent,omitempty"`
	Capabilities    Capabilities    `json:"capabilities"`
	Term            TermConfig      `json:"term"`
	StartedAt       time.Time       `json:"started_at"`
	Title           string          `json:"title"`
}

// cp1252Table maps Windows-1252 bytes 0x80..0x9F to their Unicode code points.
// Undefined slots (0x81, 0x8D, 0x8F, 0x90, 0x9D) map to U+FFFD so they never become C1 control codes.
var cp1252Table = [32]rune{
	0x20AC, // 0x80 EURO SIGN
	0xFFFD, // 0x81 undefined
	0x201A, // 0x82 SINGLE LOW-9 QUOTATION MARK
	0x0192, // 0x83 LATIN SMALL LETTER F WITH HOOK
	0x201E, // 0x84 DOUBLE LOW-9 QUOTATION MARK
	0x2026, // 0x85 HORIZONTAL ELLIPSIS
	0x2020, // 0x86 DAGGER
	0x2021, // 0x87 DOUBLE DAGGER
	0x02C6, // 0x88 MODIFIER LETTER CIRCUMFLEX ACCENT
	0x2030, // 0x89 PER MILLE SIGN
	0x0160, // 0x8A LATIN CAPITAL LETTER S WITH CARON
	0x2039, // 0x8B SINGLE LEFT-POINTING ANGLE QUOTATION MARK
	0x0152, // 0x8C LATIN CAPITAL LIGATURE OE
	0xFFFD, // 0x8D undefined
	0x017D, // 0x8E LATIN CAPITAL LETTER Z WITH CARON
	0xFFFD, // 0x8F undefined
	0xFFFD, // 0x90 undefined
	0x2018, // 0x91 LEFT SINGLE QUOTATION MARK
	0x2019, // 0x92 RIGHT SINGLE QUOTATION MARK
	0x201C, // 0x93 LEFT DOUBLE QUOTATION MARK
	0x201D, // 0x94 RIGHT DOUBLE QUOTATION MARK
	0x2022, // 0x95 BULLET
	0x2013, // 0x96 EN DASH
	0x2014, // 0x97 EM DASH
	0x02DC, // 0x98 SMALL TILDE
	0x2122, // 0x99 TRADE MARK SIGN
	0x0161, // 0x9A LATIN SMALL LETTER S WITH CARON
	0x203A, // 0x9B SINGLE RIGHT-POINTING ANGLE QUOTATION MARK
	0x0153, // 0x9C LATIN SMALL LIGATURE OE
	0xFFFD, // 0x9D undefined
	0x017E, // 0x9E LATIN SMALL LETTER Z WITH CARON
	0x0178, // 0x9F LATIN CAPITAL LETTER Y WITH DIAERESIS
}

// NormalizeUTF8 converts raw producer bytes to valid UTF-8 at the producer boundary (RFC 8259).
// When sourceEncoding is "latin1" or "iso-8859-1", each byte is mapped 1:1 to its Unicode code point.
// When sourceEncoding is "cp1252", bytes 0x80..0x9F are mapped via the Windows-1252 table.
func NormalizeUTF8(raw []byte, sourceEncoding string) string {
	enc := strings.ToLower(strings.TrimSpace(sourceEncoding))
	if enc == "cp1252" {
		var b strings.Builder
		b.Grow(len(raw))
		for _, c := range raw {
			if c >= 0x80 && c <= 0x9F {
				b.WriteRune(cp1252Table[c-0x80])
			} else {
				b.WriteRune(rune(c))
			}
		}
		return b.String()
	}
	if enc == "latin1" || enc == "iso-8859-1" {
		var b strings.Builder
		b.Grow(len(raw))
		for _, c := range raw {
			b.WriteRune(rune(c))
		}
		return b.String()
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD")
}
