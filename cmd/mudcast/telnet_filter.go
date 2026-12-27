package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	telnetIAC  byte = 255 // 0xFF
	telnetDONT byte = 254 // 0xFE
	telnetDO   byte = 253 // 0xFD
	telnetWONT byte = 252 // 0xFC
	telnetWILL byte = 251 // 0xFB
	telnetSB   byte = 250 // 0xFA
	telnetGA   byte = 249 // 0xF9
	telnetSE   byte = 240 // 0xF0
	telnetEOR  byte = 239 // 0xEF

	teloptEcho  byte = 1   // RFC 857
	teloptMCCP1 byte = 85  // MUD Client Compression Protocol v1
	teloptMCCP2 byte = 86  // MUD Client Compression Protocol v2
	teloptMCCP3 byte = 87  // MUD Client Compression Protocol v3 (client->server)
	teloptGMCP  byte = 201 // 0xC9

	maxFilterLineBytes = 16 * 1024
	maxFilterSBBytes   = 64 * 1024
)

type telnetState int

const (
	stateText telnetState = iota
	stateIAC
	stateNegotiate
	stateSBOpt
	stateSBData
	stateSBIAC
)

// FilterEventKind identifies the kind of sanitized event emitted by TelnetFilter.
type FilterEventKind int

const (
	EventOutput FilterEventKind = iota
	EventGMCP
)

// FilterEvent represents a filtered server->client event ready for MCSP ingest.
type FilterEvent struct {
	Kind FilterEventKind
	Raw  []byte
	Pkg  string
	Data json.RawMessage
}

var privateLinePatterns = []string{
	"tells you,",
	"You tell ",
	"whispers to you",
	"You whisper to ",
	"tells your clan",
	"You tell your clan",
}

// TelnetFilter parses a raw server->client byte stream without modifying the
// bytes forwarded to the local MUD client. It tracks RFC 857 ECHO suppression,
// password prompt heuristics, private-line filtering, and GMCP subnegotiations.
type TelnetFilter struct {
	encoding string

	state  telnetState
	negCmd byte
	sbOpt  byte
	sbBuf  []byte

	lineBuf                []byte
	echoSuppressed         bool
	heuristicPasswordPause bool
}

// NewTelnetFilter creates a new server->client Telnet/GMCP filter.
func NewTelnetFilter(encoding string) *TelnetFilter {
	return &TelnetFilter{
		encoding: encoding,
	}
}

// EchoSuppressed reports whether the upstream MUD currently has IAC WILL ECHO active.
func (f *TelnetFilter) EchoSuppressed() bool {
	return f.echoSuppressed
}

// HasPendingLine reports whether there are buffered bytes awaiting a newline or prompt flush.
func (f *TelnetFilter) HasPendingLine() bool {
	return len(f.lineBuf) > 0
}

// Feed consumes raw server->client bytes and returns sanitized events for broadcast.
// The caller forwards the original raw bytes untouched to the MUD client.
func (f *TelnetFilter) Feed(chunk []byte) []FilterEvent {
	var events []FilterEvent

	for _, b := range chunk {
		switch f.state {
		case stateText:
			if b == telnetIAC {
				f.state = stateIAC
				continue
			}
			f.lineBuf = append(f.lineBuf, b)
			if b == '\n' || len(f.lineBuf) >= maxFilterLineBytes {
				f.flushLine(&events, true)
			}

		case stateIAC:
			switch b {
			case telnetIAC:
				f.lineBuf = append(f.lineBuf, telnetIAC)
				f.state = stateText
				if len(f.lineBuf) >= maxFilterLineBytes {
					f.flushLine(&events, true)
				}
			case telnetWILL, telnetWONT, telnetDO, telnetDONT:
				f.negCmd = b
				f.state = stateNegotiate
			case telnetSB:
				f.sbBuf = f.sbBuf[:0]
				f.state = stateSBOpt
			case telnetGA, telnetEOR:
				// Go-Ahead / End-of-Record often terminates a MUD prompt without '\n'.
				f.flushPrompt(&events)
				f.state = stateText
			default:
				f.state = stateText
			}

		case stateNegotiate:
			f.handleNegotiate(f.negCmd, b)
			f.state = stateText

		case stateSBOpt:
			f.sbOpt = b
			f.sbBuf = f.sbBuf[:0]
			f.state = stateSBData

		case stateSBData:
			if b == telnetIAC {
				f.state = stateSBIAC
				continue
			}
			if len(f.sbBuf) < maxFilterSBBytes {
				f.sbBuf = append(f.sbBuf, b)
			}

		case stateSBIAC:
			switch b {
			case telnetSE:
				f.handleSubneg(&events)
				f.sbBuf = f.sbBuf[:0]
				f.state = stateText
			case telnetIAC:
				if len(f.sbBuf) < maxFilterSBBytes {
					f.sbBuf = append(f.sbBuf, telnetIAC)
				}
				f.state = stateSBData
			default:
				// Unexpected Telnet command inside SB; reset cleanly.
				f.sbBuf = f.sbBuf[:0]
				f.state = stateText
			}
		}
	}

	return events
}

// FlushPrompt flushes any incomplete trailing prompt line if it is safe to broadcast.
func (f *TelnetFilter) FlushPrompt() []FilterEvent {
	var events []FilterEvent
	f.flushPrompt(&events)
	return events
}

func (f *TelnetFilter) handleNegotiate(cmd, opt byte) {
	if opt != teloptEcho {
		return
	}
	switch cmd {
	case telnetWILL:
		// Server will handle echo (client stops echoing): password entry begins.
		// Discard any prompt fragment already sitting on the current line (e.g. "Password: ").
		f.echoSuppressed = true
		f.lineBuf = f.lineBuf[:0]
	case telnetWONT:
		// Server stopped handling echo: discard anything buffered during suppression.
		f.echoSuppressed = false
		f.heuristicPasswordPause = false
		f.lineBuf = f.lineBuf[:0]
	}
}

func (f *TelnetFilter) handleSubneg(events *[]FilterEvent) {
	if f.sbOpt != teloptGMCP {
		return
	}
	pkg, payload, ok := parseAllowlistedGMCP(f.sbBuf, f.encoding)
	if !ok {
		return
	}
	*events = append(*events, FilterEvent{
		Kind: EventGMCP,
		Pkg:  pkg,
		Data: payload,
	})
}

func (f *TelnetFilter) flushPrompt(events *[]FilterEvent) {
	if len(f.lineBuf) == 0 {
		return
	}
	f.flushLine(events, false)
}

func (f *TelnetFilter) flushLine(events *[]FilterEvent, endedByNewline bool) {
	if len(f.lineBuf) == 0 {
		if endedByNewline {
			f.heuristicPasswordPause = false
		}
		return
	}

	raw := f.lineBuf
	f.lineBuf = f.lineBuf[:0]

	if f.echoSuppressed {
		return
	}

	stripped := stripANSI(raw)
	if isPasswordPrompt(stripped) {
		f.heuristicPasswordPause = !endedByNewline
		return
	}

	if f.heuristicPasswordPause {
		if endedByNewline {
			f.heuristicPasswordPause = false
		}
		return
	}

	if isPrivateLine(stripped) {
		return
	}

	cp := make([]byte, len(raw))
	copy(cp, raw)
	*events = append(*events, FilterEvent{
		Kind: EventOutput,
		Raw:  cp,
	})
}

func parseAllowlistedGMCP(raw []byte, encoding string) (string, json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", nil, false
	}

	var pkgBytes, jsonBytes []byte
	idx := bytes.IndexAny(trimmed, " \t")
	if idx < 0 {
		pkgBytes = trimmed
		jsonBytes = []byte("{}")
	} else {
		pkgBytes = trimmed[:idx]
		jsonBytes = bytes.TrimSpace(trimmed[idx+1:])
		if len(jsonBytes) == 0 {
			jsonBytes = []byte("{}")
		}
	}

	pkg, allowed := canonicalAllowlistedGMCP(string(pkgBytes))
	if !allowed {
		return "", nil, false
	}

	if !utf8.Valid(jsonBytes) {
		norm := mudcast.NormalizeUTF8(jsonBytes, encoding)
		jsonBytes = []byte(norm)
	}
	if !json.Valid(jsonBytes) {
		return "", nil, false
	}

	cp := make(json.RawMessage, len(jsonBytes))
	copy(cp, jsonBytes)
	return pkg, cp, true
}

func canonicalAllowlistedGMCP(pkg string) (string, bool) {
	switch {
	case strings.EqualFold(pkg, "Char.Vitals"):
		return "Char.Vitals", true
	case strings.EqualFold(pkg, "Char.Status"):
		return "Char.Status", true
	case strings.EqualFold(pkg, "Room.Info"):
		return "Room.Info", true
	default:
		return "", false
	}
}

func isPrivateLine(stripped string) bool {
	for _, pat := range privateLinePatterns {
		if strings.Contains(stripped, pat) {
			return true
		}
	}
	return false
}

func isPasswordPrompt(stripped string) bool {
	lower := strings.ToLower(strings.TrimSpace(stripped))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "password:") || strings.Contains(lower, "passphrase:")
}

// stripANSI removes ANSI CSI/OSC/ESC sequences and CR/NUL bytes for reliable heuristic matching.
func stripANSI(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw))

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '\r' || c == 0 {
			continue
		}
		if c == 0x1b && i+1 < len(raw) {
			next := raw[i+1]
			switch next {
			case '[':
				// CSI sequence: ESC [ ... <final byte 0x40..0x7E>
				j := i + 2
				for j < len(raw) && (raw[j] < 0x40 || raw[j] > 0x7E) {
					j++
				}
				i = j
				continue
			case ']':
				// OSC sequence: ESC ] ... (BEL or ST)
				j := i + 2
				for j < len(raw) {
					if raw[j] == 0x07 {
						break
					}
					if raw[j] == 0x1b && j+1 < len(raw) && raw[j+1] == '\\' {
						j++
						break
					}
					j++
				}
				i = j
				continue
			default:
				// 2-byte ESC sequence
				i++
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}
