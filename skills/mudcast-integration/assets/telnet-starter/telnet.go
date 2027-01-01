// Package telnetstarter provides a minimal server->client Telnet byte-stream
// decoder for bridge/sidecar taps. It strips IAC framing across arbitrary TCP
// chunk boundaries, unescapes IAC IAC to a single 0xFF data byte, pauses local
// capture during RFC 857 IAC WILL ECHO..IAC WONT ECHO, declines MCCP compression
// and fails closed if compression starts anyway, swallows subnegotiations from
// text, and bounds line buffering.
//
// It is deliberately NOT a privacy classifier: callers must still classify
// each logical line/prompt before EmitOutput, and must do so fail closed —
// forward only units whose classification copy matches an explicit public
// allowlist and drop everything else (privacy_mode stays "heuristic"; a line
// allowlist over Telnet bytes is never "structural"). PlainText and
// FoldForMatch build that classification copy so styling cannot hide a keyword.
// Callers also handle encoding normalization, CRLF normalization, and
// local-command handling.
// Always forward the original raw socket bytes to the local player's terminal
// untouched; never run player keystrokes or this parser's Reply bytes into
// MCSP output.
package telnetstarter

import (
	"strings"
	"unicode/utf8"
)

const (
	iac   byte = 255 // 0xFF command introducer
	dont  byte = 254 // 0xFE
	doCmd byte = 253 // 0xFD
	wont  byte = 252 // 0xFC
	will  byte = 251 // 0xFB
	sb    byte = 250 // 0xFA subnegotiation begin
	ga    byte = 249 // 0xF9 go ahead
	se    byte = 240 // 0xF0 subnegotiation end
	eor   byte = 239 // 0xEF end of record

	// Telnet option numbers (IANA / RFC 857): option 0 is BINARY, option 1 is
	// ECHO, option 3 is SGA. Matches cmd/mudcast/telnet_filter.go (teloptEcho=1).
	optEcho  byte = 1
	optMCCP1 byte = 85
	optMCCP2 byte = 86
	optMCCP3 byte = 87

	// DefaultMaxLineBytes bounds a single line awaiting newline/prompt flush
	// (same bound as cmd/mudcast/telnet_filter.go). Overlong lines are dropped
	// whole up to the next '\n' so partial unclassified text is never emitted.
	DefaultMaxLineBytes = 16 * 1024
)

type state uint8

const (
	stText state = iota
	stIAC
	stNeg
	stSBOpt
	stSBData
	stSBIAC
)

// Result holds the outputs of one Feed call. Slices are fresh per call and may
// be retained by the caller.
type Result struct {
	// Data contains raw unescaped bytes in the MUD's source encoding (e.g.
	// latin1/cp1252/utf-8), with Telnet commands/subnegotiations removed and
	// ECHO-paused or dropped lines excluded. No newline or SGR reset is added.
	// Normalize to UTF-8 (mudcast.NormalizeUTF8) only after completing partial
	// UTF-8 runes across chunks (see CompleteUTF8Prefix) and classify each
	// logical line/prompt before EmitOutput.
	Data []byte

	// Reply contains Telnet negotiation replies declining MCCP. Write these
	// ONLY to the MUD TCP socket — never to the MCSP hub, never to the player
	// terminal, and never treat them as game text.
	Reply []byte

	// Paused reports the IAC WILL ECHO capture pause state after this Feed.
	// Local capture only: the player's own session must not be paused.
	Paused bool

	// Lost is sticky. It becomes true if the server starts MCCP1/MCCP2 despite
	// refusal or sends malformed IAC inside a subnegotiation. Once Lost is
	// true, Data is empty on every subsequent Feed; surface an alert and start
	// a fresh connection/session rather than feeding compressed bytes as text.
	Lost bool

	// DroppedLine is true if an overlong line was discarded in this Feed.
	DroppedLine bool
}

// Decoder is a single-stream server->client Telnet framing and ECHO state
// machine. It is not safe for concurrent use; feed it from one read goroutine.
type Decoder struct {
	state    state
	negCmd   byte
	sbOpt    byte
	echoOff  bool
	lost     bool
	lineBuf  []byte
	dropLine bool
	maxLine  int
}

// NewDecoder creates a decoder with DefaultMaxLineBytes line bound.
func NewDecoder() *Decoder {
	return &Decoder{maxLine: DefaultMaxLineBytes}
}

// Feed consumes one raw TCP chunk from the MUD (which may split IAC commands,
// subnegotiations, lines, or multi-byte runes at any byte boundary).
func (d *Decoder) Feed(chunk []byte) Result {
	var out, reply []byte
	res := Result{}
	if d.lost {
		res.Lost = true
		res.Paused = d.echoOff
		return res
	}
	for _, b := range chunk {
		if d.lost {
			break // stop scanning compressed/untrusted bytes immediately
		}
		switch d.state {
		case stText:
			if b == iac {
				d.state = stIAC
				continue
			}
			d.appendData(&out, &res.DroppedLine, b)

		case stIAC:
			switch b {
			case iac:
				d.state = stText
				d.appendData(&out, &res.DroppedLine, iac) // escaped literal 0xFF
			case will, wont, doCmd, dont:
				d.negCmd = b
				d.state = stNeg
			case sb:
				d.sbOpt = 0
				d.state = stSBOpt
			case ga, eor:
				// Prompt boundaries without newline: flush exact partial bytes.
				d.flushPartial(&out)
				d.state = stText
			default:
				// Other 2-byte commands (NOP, AYT, ...) carry no text.
				d.state = stText
			}

		case stNeg:
			opt := b
			d.state = stText
			if opt == optEcho {
				switch d.negCmd {
				case will:
					// Server WILL ECHO: password/no-echo interval begins.
					d.discardTransitionLine()
					d.echoOff = true
				case wont:
					// Server WONT ECHO: no-echo interval ends; discard password tail.
					d.discardTransitionLine()
					d.echoOff = false
				}
				// DO/DONT ECHO do not change capture pause (RFC 857 WILL/WONT).
			}
			// Decline MCCP1/2/3 in either negotiation direction so text stays
			// inspectable. Only answer DO->DONT and WILL->WONT to avoid loops.
			if isMCCP(opt) {
				switch d.negCmd {
				case doCmd:
					reply = append(reply, iac, dont, opt)
				case will:
					reply = append(reply, iac, wont, opt)
				}
			}

		case stSBOpt:
			d.sbOpt = b
			d.state = stSBData

		case stSBData:
			// Subnegotiation payloads (e.g. GMCP) are intentionally swallowed
			// from terminal text without buffering unbounded bytes. An opt-in
			// allowlisted GMCP parser can be layered here if ever needed.
			if b == iac {
				d.state = stSBIAC
			}

		case stSBIAC:
			switch b {
			case se:
				if d.sbOpt == optMCCP1 || d.sbOpt == optMCCP2 {
					// Server began compression despite our refusal: framing is lost.
					d.markLost()
					res.Lost = true
				}
				d.state = stText
			case iac:
				d.state = stSBData // escaped 0xFF inside subnegotiation payload
			default:
				// Malformed SB termination: fail closed rather than risk parsing
				// remaining subnegotiation bytes as public terminal text.
				d.markLost()
				res.Lost = true
				d.state = stText
			}
		}
	}
	res.Data = out
	res.Reply = reply
	res.Paused = d.echoOff
	res.Lost = d.lost
	return res
}

// FlushPrompt returns buffered partial-line bytes when capture is not paused
// and no line drop is active. Call from a quiet-period timer (for example
// 150-250ms without new bytes) to emit prompts that have neither '\n' nor GA/EOR.
// It never appends a newline or SGR reset; classify before EmitOutput.
func (d *Decoder) FlushPrompt() []byte {
	var out []byte
	d.flushPartial(&out)
	return out
}

func (d *Decoder) flushPartial(out *[]byte) {
	if d.lost || d.echoOff || d.dropLine || len(d.lineBuf) == 0 {
		return
	}
	*out = append(*out, d.lineBuf...)
	d.lineBuf = d.lineBuf[:0]
}

// DiscardLine drops any buffered partial line and suppresses its remainder up
// to the next newline. Call on mask tightening, panic, stop, or disconnect so
// suppressed text or its trailing fragment never resumes into public output.
func (d *Decoder) DiscardLine() {
	if len(d.lineBuf) > 0 {
		d.dropLine = true
	}
	d.lineBuf = d.lineBuf[:0]
}

func (d *Decoder) discardTransitionLine() bool {
	hadPartial := len(d.lineBuf) > 0
	d.lineBuf = d.lineBuf[:0]
	if hadPartial {
		d.dropLine = true
	}
	return hadPartial
}

func (d *Decoder) markLost() {
	d.lost = true
	d.lineBuf = d.lineBuf[:0]
	d.dropLine = true
}

func (d *Decoder) appendData(out *[]byte, droppedLine *bool, b byte) {
	if d.dropLine {
		if b == '\n' {
			d.dropLine = false
		}
		return
	}
	if d.echoOff {
		// Swallow password-entry bytes (and any prompts sent during ECHO off).
		if b == '\n' {
			d.lineBuf = d.lineBuf[:0]
		}
		return
	}
	d.lineBuf = append(d.lineBuf, b)
	if b == '\n' {
		*out = append(*out, d.lineBuf...)
		d.lineBuf = d.lineBuf[:0]
		return
	}
	if len(d.lineBuf) >= d.maxLine {
		d.lineBuf = d.lineBuf[:0]
		d.dropLine = true
		*droppedLine = true
	}
}

func isMCCP(opt byte) bool {
	return opt == optMCCP1 || opt == optMCCP2 || opt == optMCCP3
}

// PlainText converts one UTF-8 logical line or prompt into the plain-text copy
// used ONLY for classification — never for emission (emit the original bytes).
//
// It removes ANSI CSI sequences (SGR and every other CSI), OSC/DCS/SOS/PM/APC
// strings, other ESC sequences, C0 controls other than tab and newline, C1
// controls (including 8-bit CSI once decoded to U+009B), and zero-width or bidi
// format characters, so styling and invisible characters cannot split a
// keyword: "te\x1b[0mlls you", "te\u200blls you" and "te\u009b0mlls you" all read
// as "tells you".
//
// ok is false when the unit must be dropped without classification because the
// classifier cannot see all of it: it ends inside an escape sequence
// (unterminated CSI/OSC/...), or it carries an OSC/DCS/SOS/PM/APC string (window
// titles, clipboard, hyperlinks) whose payload is invisible in the copy. SGR
// alone never makes a unit unsafe. Input must already be valid UTF-8: normalize
// latin1/cp1252 source bytes first (for example mudcast.NormalizeUTF8).
func PlainText(s string) (text string, ok bool) {
	var b strings.Builder
	b.Grow(len(s))
	ok = true
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++ // invalid UTF-8 byte: drop
			continue
		}
		switch {
		case r == 0x1b:
			n, complete, isString := skipEscape(s[i:])
			if !complete || isString {
				ok = false
			}
			i += n
		case r >= 0x80 && r <= 0x9f: // C1 controls as decoded code points
			if r == 0x9b || r == 0x9d || r == 0x90 || r == 0x98 || r == 0x9e || r == 0x9f {
				n, complete := skipC1Sequence(s[i+size:], r) // 8-bit CSI/OSC/DCS/SOS/PM/APC
				if !complete {
					ok = false
				}
				if r != 0x9b {
					ok = false // string payload the classifier cannot see
				}
				i += size + n
			} else {
				i += size // ST and other C1 controls: drop
			}
		case r == '\t' || r == '\n':
			b.WriteString(s[i : i+size])
			i += size
		case r < 0x20 || r == 0x7f:
			i++ // other C0 controls and DEL: drop
		case isInvisible(r):
			i += size
		default:
			b.WriteString(s[i : i+size])
			i += size
		}
	}
	return b.String(), ok
}

// FoldForMatch prepares a plain-text copy for pattern matching: lowercase,
// runs of whitespace (tabs, newlines, and Unicode spaces) collapsed to one
// space, ends trimmed. Write private/secret/public patterns against this form.
func FoldForMatch(plain string) string {
	return strings.Join(strings.Fields(strings.ToLower(plain)), " ")
}

// skipEscape consumes the 7-bit escape sequence starting at s[0] == ESC and
// returns its length, whether it is complete, and whether it is a string
// sequence (OSC/DCS/SOS/PM/APC) whose payload is not classification text.
func skipEscape(s string) (n int, complete, isString bool) {
	if len(s) < 2 {
		return 1, false, false // lone ESC
	}
	switch s[1] {
	case '[': // CSI: parameter/intermediate bytes 0x20..0x3F, then a final byte 0x40..0x7E
		j := 2
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j >= len(s) || s[j] < 0x40 || s[j] > 0x7e {
			return j, false, false
		}
		return j + 1, true, false
	case ']', 'P', 'X', '^', '_': // OSC, DCS, SOS, PM, APC: BEL or ST (ESC \) terminated
		for j := 2; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1, true, true
			}
			if s[j] == 0x1b {
				if j+1 < len(s) && s[j+1] == '\\' {
					return j + 2, true, true
				}
				return j, false, true // another ESC aborts the string: malformed
			}
		}
		return len(s), false, true // unterminated: swallow the rest, malformed
	default: // nF forms: ESC, intermediates 0x20..0x2F, final 0x30..0x7E (ESC 7, ESC ( B, ...)
		if s[1] < 0x20 {
			return 1, false, false // ESC followed by a control byte: malformed, do not eat the control
		}
		j := 1
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
			j++
		}
		if j >= len(s) {
			return j, false, false
		}
		return j + 1, true, false
	}
}

// skipC1Sequence consumes the body of an 8-bit C1 sequence whose introducer
// (already consumed by the caller) was kind: 0x9B CSI, 0x9D OSC, 0x90 DCS,
// 0x98 SOS, 0x9E PM, 0x9F APC. Strings end at BEL (OSC), ST (U+009C), or ESC \.
func skipC1Sequence(s string, kind rune) (n int, complete bool) {
	if kind == 0x9b {
		j := 0
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j >= len(s) || s[j] < 0x40 || s[j] > 0x7e {
			return j, false
		}
		return j + 1, true
	}
	for j := 0; j < len(s); j++ {
		if s[j] == 0x07 && kind == 0x9d {
			return j + 1, true
		}
		if strings.HasPrefix(s[j:], "\u009c") {
			return j + len("\u009c"), true
		}
		if strings.HasPrefix(s[j:], "\x1b\\") {
			return j + 2, true
		}
	}
	return len(s), false
}

// isInvisible reports format characters that render as nothing and would
// otherwise split a keyword for a substring match: zero-width spaces and
// joiners, bidi controls, soft hyphen, byte-order mark, interlinear annotation
// marks, and the tag block.
func isInvisible(r rune) bool {
	switch {
	case r == 0x00ad, r == 0x034f, r == 0x061c, r == 0x180e:
		return true
	case r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2060 && r <= 0x206f: // word joiner, invisible operators, bidi isolates, deprecated format chars
		return true
	case r == 0xfeff, r >= 0xfff9 && r <= 0xfffb, r >= 0xe0000 && r <= 0xe007f:
		return true
	}
	return false
}

// CompleteUTF8Prefix splits b at the last complete UTF-8 rune boundary so a
// multi-byte rune split across TCP reads is never converted half-rune by
// NormalizeUTF8 (which would turn each half into U+FFFD). Prepend pending to the
// next raw byte slice and pass complete to encoding normalization / framing.
// Both returned slices alias b's backing array.
func CompleteUTF8Prefix(b []byte) (complete, pending []byte) {
	for i := 0; i < len(b); {
		if !utf8.FullRune(b[i:]) {
			return b[:i], b[i:]
		}
		_, size := utf8.DecodeRune(b[i:])
		i += size
	}
	return b, nil
}
