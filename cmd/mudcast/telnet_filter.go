package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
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

	// maxPrivateContinuation bounds suppression of a wrapped, quoted private message.
	maxPrivateContinuation = 8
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

// Heuristic private-communication patterns, matched against lowercased,
// ANSI-stripped text with collapsed whitespace. They over-suppress on purpose:
// a PUBLIC verdict from this filter means "unclassified", never "proven
// public". They cannot recognize every MUD's channel formats or non-English
// output; per-MUD privacy profiles (see privacyProfiles) add channel
// vocabulary on top, never instead of, this base set.
var privateLinePattern = regexp.MustCompile(strings.Join([]string{
	`\btells? you\b`,
	`\byou tell\b`,
	// Outgoing private messages beyond "you tell".
	`\byou (whisper|page|reply|message|msg)\b`,
	`\byou sends?\b[^.]{0,40}\btell\b`,
	`\btells? (the |your )?(group|party|clan|guild|raid)\b`,
	`\b(say|says|chat|chats|whisper|whispers|ask|asks|reply|replies) to (the |your )?(group|party|clan|guild|raid)\b`,
	`\b(group|party|clan|guild|raid)[ -]?(says?|tells?|chats?|asks?|replies|answers?|shouts?)\b`,
	`\b(gtells?|gsays?|gchats?)\b`,
	`^ ?[\[({<] ?(group|party|clan|guild|raid|tell|whisper|private|pm)\b`,
	`\bwhispers?\b`,
	`\bpages? you\b`,
	`\byou page\b`,
	// Sender-side page echo, past tense: PennMUSH "You paged Bob with 'x'" (also
	// "You paged Bob and Carol with 'x'") and Evennia "You paged Bob with: 'x'."
	// (tell is an alias of page). Evennia's page/last echoes the message as
	// "You last paged Bob:<message>". Without this the outgoing half of a private
	// conversation published after the delay.
	`\byou (last )?paged\b`,
	// PennMUSH pose page (page Bob=:waves) sender echo.
	`^long distance to\b`,
	`\bpages ?[:,]`,
	`\byou reply\b`,
	`\breplies to you\b`,
	`\btells? from\b`,
	`\bsends? you a tell\b`,
	`\breceives? a tell\b`,
	`\btelepath`,
	`\bmind-link`,
	`[\[({<] ?(private|tell|gtell|whisper|group|party|clan|guild|raid) ?[\])}>:—–-]`,
	`^ ?(group|party|clan|guild|raid) ?[:>—–-]`,
	`\b(group|party|clan|guild|raid)\s*[—–]\s*\w`,
	// Non-English tell/whisper forms (synthetic examples in the tests).
	// Over-suppression is deliberate: these phrases are private-address forms.
	`sagt dir`,
	`flüstert dir`,
	`schreibt dir`,
	`\bdu (sagst|flüsterst)\b`,
	`\bte dit\b`,
	`\btu dis\b`,
	`\bchuchote\b`,
	`\bte dice\b`,
	`\ble dices\b`,
	`\bsusurra\b`,
	`\bti dice\b`,
	`\ble dici\b`,
	`\bsussurra\b`,
	`\b(gruppe|groupe|grupo|gruppo) (sagt|dit|dice)\b`,
}, "|"))

// privacyProfile is one named set of extra private-channel vocabulary layered
// on top of privateLinePattern. Channels are matched case-insensitively (the
// line is lowercased first) with bracket, colon, em/en-dash and hyphen
// punctuation variants, e.g. "[Party]", "Party:", "Party—" or "Party -".
type privacyProfile struct {
	Name string
	// MUDKeys are normalized -mud/slug fragments that auto-select this
	// profile when no explicit -privacy-profile is given.
	MUDKeys  []string
	Channels []string
	Aliases  []string
}

// privacyProfiles is the shipped profile table. The "groupchat" and "clan"
// entries add generic group-channel vocabulary; the auto-keyed entries reuse
// that same extended vocabulary for the MUD slugs named in repo docs. That
// keying is NOT a verified per-game channel list: it only over-suppresses
// lines whose channel token matches, which is the safe direction.
var privacyProfiles = []privacyProfile{
	{Name: "generic"},
	{
		Name: "groupchat",
		Channels: []string{
			"fellowship", "cohort", "alliance", "company", "squad",
			"team", "order", "house", "covenant", "legion", "chapter",
			"battalion", "troop", "crew", "band",
		},
		Aliases: []string{"gtell", "gsay", "gchat"},
	},
	{
		Name:     "clan",
		Channels: []string{"order", "house", "covenant", "legion", "chapter", "guildhall"},
		Aliases:  []string{"ctell", "csay"},
	},
}

// autoPrivacyProfileKeys maps a normalized -mud slug fragment to a profile.
// Keys are matched against the lowercased upstream host with any port
// stripped, and against its first DNS label.
var autoPrivacyProfileKeys = map[string]string{
	"darkpawns":     "groupchat",
	"darkpawns.org": "groupchat",
	"aardwolf":      "groupchat",
	"aardmud":       "groupchat",
	"aardmud.org":   "groupchat",
}

func privacyProfileByName(name string) (privacyProfile, bool) {
	for _, p := range privacyProfiles {
		if p.Name == name {
			return p, true
		}
	}
	return privacyProfile{}, false
}

// resolvePrivacyProfile picks a profile for a -mud value. An explicit name
// ("generic"/"default", "groupchat", "clan", or an auto-key such as
// "darkpawns") wins; otherwise the -mud slug auto-selects, falling back to
// "generic". Unknown explicit names are rejected, never silently ignored.
func resolvePrivacyProfile(mud, explicit string) (privacyProfile, error) {
	name := strings.ToLower(strings.TrimSpace(explicit))
	if name != "" && name != "default" {
		if p, ok := privacyProfileByName(name); ok {
			return p, nil
		}
		if mapped, ok := autoPrivacyProfileKeys[name]; ok {
			p, _ := privacyProfileByName(mapped)
			return p, nil
		}
		return privacyProfile{}, fmt.Errorf("unknown privacy profile %q (use generic, groupchat or clan)", explicit)
	}
	for _, form := range mudSlugForms(mud) {
		if mapped, ok := autoPrivacyProfileKeys[form]; ok {
			p, _ := privacyProfileByName(mapped)
			return p, nil
		}
	}
	p, _ := privacyProfileByName("generic")
	return p, nil
}

// mudSlugForms returns the lookup forms for a -mud value: the lowercased
// host without port (or the trimmed value when it has no port) and its first
// DNS label, so "aardmud.org:4000" matches the "aardmud" key.
func mudSlugForms(mud string) []string {
	s := strings.ToLower(strings.TrimSpace(mud))
	if s == "" {
		return nil
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.TrimSuffix(s, ".")
	forms := []string{s}
	if label, _, found := strings.Cut(s, "."); found && label != "" && label != s {
		forms = append(forms, label)
	}
	return forms
}

// compile builds the profile's channel pattern, or nil for the generic
// profile. Only internal constant vocabulary is interpolated (quoted).
func (p privacyProfile) compile() *regexp.Regexp {
	tokens := append(append([]string{}, p.Channels...), p.Aliases...)
	if len(tokens) == 0 {
		return nil
	}
	for i, t := range tokens {
		tokens[i] = regexp.QuoteMeta(t)
	}
	alt := strings.Join(tokens, "|")
	return regexp.MustCompile(strings.Join([]string{
		`[\[({<] ?(` + alt + `) ?[\])}>:—–-]`,
		`(^|\s)(` + alt + `)\s*[:>—–-]`,
		`\b(` + alt + `) (says?|tells?|chats?|asks?|replies|whispers?|shouts?)\b`,
		`\b(say|says|tell|tells|chat|chats|whisper|whispers|page|pages|msg|message|ask|asks) to (the |your )?(` + alt + `)\b`,
	}, "|"))
}

var secretPromptPattern = regexp.MustCompile(`(password|passphrase|passcode)\s*:|\b(password|passphrase|passcode|token|pin|secret)\b[^:?]{0,40}[:?]\s*$|\b(password|passphrase|passcode)\s*>\s*$|\be-?mail( address)?\s*[:?]\s*$|mc_ingest_|\bbearer [a-z0-9._~+/=-]{16,}`)

// gmcpFields lists the only members of each allowlisted package that are ever
// broadcast. Servers put names, gold, targets and other private data next to
// them (e.g. Char.Status "fullname"), which would bypass the -char opt-in.
// Keep in step with GMCP_FIELDS in integrations/mudlet/src/mudcast.lua.
var gmcpFields = map[string]map[string]bool{
	"Char.Vitals": fieldSet("hp maxhp max_hp mp maxmp mana maxmana max_mana mv maxmv max_mv move maxmove moves maxmoves sp maxsp ep maxep"),
	"Char.Status": fieldSet("level class race position"),
	"Room.Info":   fieldSet("num vnum name zone area environment terrain exits"),
}

func fieldSet(names string) map[string]bool {
	set := make(map[string]bool)
	for _, name := range strings.Fields(names) {
		set[name] = true
	}
	return set
}

// filterGMCPFields keeps the allowlisted members of a JSON object. The payload
// is returned unchanged when nothing had to be removed.
func filterGMCPFields(pkg string, payload []byte) ([]byte, bool) {
	var members map[string]json.RawMessage
	if json.Unmarshal(payload, &members) != nil {
		return nil, false
	}
	removed := false
	for name := range members {
		if !gmcpFields[pkg][name] {
			delete(members, name)
			removed = true
		}
	}
	if len(members) == 0 {
		return nil, false
	}
	if !removed {
		return payload, true
	}
	out, err := json.Marshal(members)
	return out, err == nil
}

// TelnetFilter parses a raw server->client byte stream without modifying the
// bytes forwarded to the local MUD client. It tracks RFC 857 ECHO suppression,
// password prompt heuristics, private-line filtering, and GMCP subnegotiations.
type TelnetFilter struct {
	encoding string

	// profile and profilePattern are fixed at construction and never mutated,
	// so IsPrivateLine/ClassifyLine are safe to call without filterMu.
	profile        privacyProfile
	profilePattern *regexp.Regexp

	state  telnetState
	negCmd byte
	sbOpt  byte
	sbBuf  []byte

	lineBuf                []byte
	echoSuppressed         bool
	heuristicPasswordPause bool

	linePrefix string // part of the current line already emitted as a prompt
	dropLine   bool   // discard the rest of the current line
	lost       bool   // framing lost (compression): capture nothing more

	privateQuote byte // closing quote awaited from a wrapped private message
	privateLines int
}

// NewTelnetFilter creates a new server->client Telnet/GMCP filter using the
// generic heuristic profile.
func NewTelnetFilter(encoding string) *TelnetFilter {
	f, _ := NewTelnetFilterWithProfile(encoding, "", "")
	return f
}

// NewTelnetFilterWithProfile creates a filter whose extra channel vocabulary
// comes from resolvePrivacyProfile(mud, explicit).
func NewTelnetFilterWithProfile(encoding, mud, explicit string) (*TelnetFilter, error) {
	p, err := resolvePrivacyProfile(mud, explicit)
	if err != nil {
		return nil, err
	}
	return &TelnetFilter{
		encoding:       encoding,
		profile:        p,
		profilePattern: p.compile(),
	}, nil
}

// PrivacyProfileName returns the resolved profile name ("generic" when the
// filter was built without one, e.g. in older tests).
func (f *TelnetFilter) PrivacyProfileName() string {
	if f == nil || f.profile.Name == "" {
		return "generic"
	}
	return f.profile.Name
}

// Lost reports whether framing was lost (server MCCP despite refusal), after
// which capture publishes nothing more. Callers should surface this to the
// player instead of going silent.
func (f *TelnetFilter) Lost() bool {
	return f != nil && f.lost
}

// IsPrivateLine reports whether the heuristic (base patterns plus this
// filter's profile) would suppress the line. It does not consider secret
// prompts; see ClassifyLine.
func (f *TelnetFilter) IsPrivateLine(stripped string) bool {
	if f == nil {
		return isPrivateLine(stripped)
	}
	_, reason := classifyLine(stripped, f.profilePattern)
	return reason == "heuristic match"
}

// ClassifyLine rehearses one line against this filter: PRIVATE for heuristic
// matches and secret prompts, PUBLIC (unclassified) otherwise.
func (f *TelnetFilter) ClassifyLine(line string) (LineVerdict, string) {
	if f == nil {
		return classifyLine(line, nil)
	}
	return classifyLine(line, f.profilePattern)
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
			f.appendText(&events, b)

		case stateIAC:
			switch b {
			case telnetIAC:
				f.appendText(&events, telnetIAC)
				f.state = stateText
			case telnetWILL, telnetWONT, telnetDO, telnetDONT:
				f.negCmd = b
				f.state = stateNegotiate
			case telnetSB:
				f.sbBuf = f.sbBuf[:0]
				f.state = stateSBOpt
			case telnetGA, telnetEOR:
				// Go-Ahead / End-of-Record often terminates a MUD prompt without '\n'.
				f.flushPrompt(&events)
				f.linePrefix, f.dropLine = "", false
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
				// Malformed SB: what follows may be subnegotiation data, not text.
				f.sbBuf = f.sbBuf[:0]
				f.lineBuf = f.lineBuf[:0]
				f.dropLine = true
				f.state = stateText
			}
		}
	}

	if f.lost {
		return nil
	}
	return events
}

func (f *TelnetFilter) appendText(events *[]FilterEvent, b byte) {
	if f.dropLine {
		if b == '\n' {
			f.dropLine, f.linePrefix, f.heuristicPasswordPause = false, "", false
		}
		return
	}
	f.lineBuf = append(f.lineBuf, b)
	switch {
	case b == '\n':
		f.flushLine(events, true)
		f.linePrefix = ""
	case len(f.lineBuf) >= maxFilterLineBytes:
		// Too long to classify as a whole, so publish none of it.
		f.lineBuf = f.lineBuf[:0]
		f.dropLine = true
	}
}

// DiscardLine drops a partially received line, for use when capture state changes.
// A line already flushed as a prompt (linePrefix) counts as received: its
// remainder belongs to the old capture state and must not publish.
func (f *TelnetFilter) DiscardLine() {
	if len(f.lineBuf) > 0 || f.linePrefix != "" {
		f.lineBuf = f.lineBuf[:0]
		f.linePrefix = ""
		f.dropLine = true
	}
}

// discardTransitionLine drops the remainder of the line on which an ECHO
// transition arrived mid-line; at a clean line boundary nothing is dropped.
func (f *TelnetFilter) discardTransitionLine() {
	if len(f.lineBuf) > 0 || f.linePrefix != "" {
		f.lineBuf = f.lineBuf[:0]
		f.linePrefix = ""
		f.dropLine = true
	}
}

// FlushIdle flushes a quiet partial line only if it looks like a prompt. Other
// fragments wait for the rest of the line so they can be classified whole.
func (f *TelnetFilter) FlushIdle() []FilterEvent {
	s := strings.TrimSpace(stripANSI(f.lineBuf))
	if s == "" || !strings.ContainsRune(">:?])", rune(s[len(s)-1])) {
		return nil
	}
	return f.FlushPrompt()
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
		// Discard any prompt fragment already sitting on the current line (e.g. "Password: "),
		// and drop the remainder of that transitional line.
		f.echoSuppressed = true
		f.discardTransitionLine()
	case telnetWONT:
		// Server stopped handling echo: discard anything buffered during suppression,
		// and drop the remainder of that transitional line (it may be password tail).
		f.echoSuppressed = false
		f.heuristicPasswordPause = false
		f.discardTransitionLine()
	}
}

func (f *TelnetFilter) handleSubneg(events *[]FilterEvent) {
	if f.sbOpt == teloptMCCP1 || f.sbOpt == teloptMCCP2 {
		// Everything after this is compressed despite our refusal.
		f.lost = true
		f.lineBuf = f.lineBuf[:0]
		return
	}
	if f.sbOpt != teloptGMCP || f.echoSuppressed || f.heuristicPasswordPause {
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
	partial := stripANSI(f.lineBuf)
	f.flushLine(events, false)
	f.linePrefix += partial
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

	part := stripANSI(raw)
	if isPasswordPrompt(part) {
		f.heuristicPasswordPause = !endedByNewline
		return
	}

	if f.heuristicPasswordPause {
		if endedByNewline {
			f.heuristicPasswordPause = false
		}
		return
	}

	if f.privateLines > 0 {
		f.privateLines--
		if closesQuote(part, f.privateQuote) {
			f.privateLines = 0
		}
		return
	}

	if f.IsPrivateLine(f.linePrefix+part) || f.IsPrivateLine(part) {
		f.notePrivateContinuation(part)
		return
	}

	cp := make([]byte, len(raw))
	copy(cp, raw)
	*events = append(*events, FilterEvent{
		Kind: EventOutput,
		Raw:  cp,
	})
}

// notePrivateContinuation arms suppression when a private message opens a quote
// that does not close on the same line.
func (f *TelnetFilter) notePrivateContinuation(line string) {
	line = strings.TrimSpace(line)
	i := strings.IndexByte(line, '"')
	if i < 0 {
		if i = strings.Index(line, " '"); i >= 0 {
			i++
		}
	}
	if i < 0 {
		return
	}
	// Only a quote after the opening one closes the message; an opening quote
	// that ends the line means the message wraps onto the next line.
	if closesQuote(line[i+1:], line[i]) {
		return
	}
	f.privateQuote, f.privateLines = line[i], maxPrivateContinuation
}

// closesQuote reports whether a line ends with the closing quote q, allowing
// one trailing punctuation mark after it: Evennia echoes pages as
// "You paged Bob with: 'x'.", whose quote is closed even though the line ends
// in a period. A quote that only opens (the message wraps) does not close.
func closesQuote(line string, q byte) bool {
	line = strings.TrimSpace(line)
	if strings.HasSuffix(line, string(q)) {
		return true
	}
	return len(line) >= 2 && line[len(line)-2] == q &&
		strings.IndexByte(".,!?;:)]", line[len(line)-1]) >= 0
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
	jsonBytes, ok := filterGMCPFields(pkg, jsonBytes)
	if !ok {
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

func normalizeForMatch(stripped string) string {
	return strings.Join(strings.Fields(strings.ToLower(stripped)), " ")
}

// isPrivateLine applies only the base heuristic (generic profile). Per-filter
// profile vocabulary is applied by (*TelnetFilter).IsPrivateLine.
func isPrivateLine(stripped string) bool {
	return privateLinePattern.MatchString(normalizeForMatch(stripped))
}

// LineVerdict is the rehearsal classification of one line.
type LineVerdict int

const (
	// VerdictPublic means the heuristic did not recognize the line. It is
	// unclassified text, not proven-public text.
	VerdictPublic LineVerdict = iota
	VerdictPrivate
)

func (v LineVerdict) String() string {
	if v == VerdictPrivate {
		return "PRIVATE"
	}
	return "PUBLIC"
}

// classifyLine rehearses one line: PRIVATE (heuristic match or secret
// prompt) or PUBLIC (unclassified). profilePattern may be nil (generic).
func classifyLine(line string, profilePattern *regexp.Regexp) (LineVerdict, string) {
	normalized := normalizeForMatch(line)
	if isPasswordPrompt(line) {
		return VerdictPrivate, "secret prompt"
	}
	if privateLinePattern.MatchString(normalized) ||
		(profilePattern != nil && profilePattern.MatchString(normalized)) {
		return VerdictPrivate, "heuristic match"
	}
	return VerdictPublic, ""
}

func isPasswordPrompt(stripped string) bool {
	return secretPromptPattern.MatchString(strings.ToLower(strings.TrimSpace(stripped)))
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
