package main

// Telnet tap -> Bridge.EmitOutput pipeline from the generic bridge quickstart
// (skills/mudcast-integration/references/bridge-quickstart.md), which embeds
// this file verbatim; TestQuickstartTapBlockMatchesSource keeps both in sync.
//
// Fail closed by construction: a unit reaches the hub only when the installed
// Classifier returns a public class for the unit's styling-stripped plain copy.
// No classifier, an unclassified line, a private/secret shape, a malformed
// escape sequence, or a string payload the classifier cannot see -> dropped.

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"

	telnetstarter "example.com/mudcast-telnet-starter"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Classifier assigns an OutputClass to one logical unit: a '\n'-terminated
// line, or a prompt flushed without '\n' (prompt=true). plain is the
// styling-stripped UTF-8 classification copy (telnetstarter.PlainText), never
// the bytes that are emitted. Return ClassPublicRoom or ClassPublicCombat only
// for an explicit public-pattern match; every other class, including
// ClassUnknown, is dropped by Bridge.EmitOutput. A nil Classifier drops all.
type Classifier func(plain string, prompt bool) OutputClass

// heuristicClassifier is the placeholder classifier: a private/secret denylist
// (checked first so the drop reason is informative and survives a loosened
// allowlist) plus a public ALLOWLIST that is the only path to the wire.
// Patterns match the folded plain copy (lowercase, whitespace collapsed). It
// is still a line heuristic: keep privacy_mode "heuristic" — an allowlist of
// line shapes over Telnet bytes is never "structural" (that needs a native
// server adapter that allowlists typed output before it is formatted).
type heuristicClassifier struct {
	private *regexp.Regexp
	secret  *regexp.Regexp
	public  []*regexp.Regexp
}

// SYNTHETIC public allowlist for the Glassharbor demo and tests. Replace it
// with your game's public room/combat/prompt shapes. Keep every pattern
// anchored (^...$) so a public-looking prefix cannot carry private text, and
// never add a catch-all: unmatched lines are meant to be dropped.
var syntheticPublicPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^you are in [\p{L} ,'’\-]+\.$`), // synthetic room line
	regexp.MustCompile(`^a lanternfish flickers\.$`),    // synthetic ambient line
	regexp.MustCompile(`^hp: \d+/\d+ *>$`),              // synthetic prompt
	regexp.MustCompile(`^\[exits: [a-z ]+\]$`),          // synthetic exits line
}

var (
	// Private-communication shapes: a subset of cmd/mudcast/telnet_filter.go.
	// Extend from there and from your game's channel vocabulary.
	syntheticPrivatePattern = regexp.MustCompile(strings.Join([]string{
		`\btells? you\b`,
		`\byou tell\b`,
		`\bwhispers?\b`,
		`\bpages? you\b`,
		`\byou (whisper|page|reply|message|msg)\b`,
		`\breplies to you\b`,
		`\b(say|says|chat|chats|ask|asks|reply|replies) to (the |your )?(group|party|clan|guild|raid)\b`,
		`^[\[({<] ?(group|party|clan|guild|raid|tell|whisper|private|pm)\b`,
	}, "|"))
	// Secret prompts and credential shapes: a password prompt on a server that
	// never toggles ECHO, or a token pasted into output, misses the allowlist
	// anyway; this only names the reason.
	syntheticSecretPattern = regexp.MustCompile(`(password|passphrase|passcode)\s*:|\b(password|passphrase|passcode|token|pin|secret)\b[^:?]{0,40}[:?]\s*$|mc_ingest_|\bbearer [a-z0-9._~+/=-]{16,}`)
)

// newHeuristicClassifier returns the placeholder Classifier.
func newHeuristicClassifier() Classifier {
	h := &heuristicClassifier{private: syntheticPrivatePattern, secret: syntheticSecretPattern, public: syntheticPublicPatterns}
	return h.classify
}

func (h *heuristicClassifier) classify(plain string, prompt bool) OutputClass {
	folded := telnetstarter.FoldForMatch(plain)
	if h.secret.MatchString(folded) {
		return ClassSecret
	}
	if h.private.MatchString(folded) {
		return ClassPrivate
	}
	for _, re := range h.public {
		if re.MatchString(folded) {
			return ClassPublicRoom // allowlist hit: heuristic, never proven-public or structural
		}
	}
	return ClassUnknown // fail closed: unclassified text is never forwarded
}

type tap struct {
	dec      *telnetstarter.Decoder
	enc      string // source encoding; set Options.SourceEncoding to the same value
	classify Classifier
	u8       []byte // held partial UTF-8 rune tail (utf-8 sources only)
	nl       NewlineStream
	rest     []byte // CRLF-normalized source bytes after the last '\n'
}

// newTap builds a tap for one MUD->client stream. classify == nil drops every
// unit: start from that and install a classifier you have rehearsed offline.
func newTap(sourceEncoding string, classify Classifier) *tap {
	enc := strings.ToLower(strings.TrimSpace(sourceEncoding))
	if enc == "" {
		enc = "utf-8"
	}
	return &tap{dec: telnetstarter.NewDecoder(), enc: enc, classify: classify}
}

// feed consumes one MUD->client TCP chunk. Caller relays raw chunk unchanged to
// the player's terminal and writes res.Reply only to the MUD TCP socket.
func (t *tap) feed(ctx context.Context, b *Bridge, chunk []byte) (telnetstarter.Result, error) {
	res := t.dec.Feed(chunk)
	if res.Lost { // sticky: MCCP or malformed SB; fail closed
		return res, errors.New("capture lost: telnet compression or malformed SB")
	}
	// Decoder buffers partial lines internally; non-newline trailing bytes in
	// res.Data exist only when IAC GA or IAC EOR flushed a prompt this call.
	prompt := len(res.Data) > 0 && res.Data[len(res.Data)-1] != '\n'
	return res, t.ingest(ctx, b, res.Data, prompt)
}

// flushPrompt emits a quiet-period prompt (same worker as feed). Call it after
// 150-250ms without bytes so a prompt with neither '\n', GA, nor EOR is not
// held forever; it is classified like any other unit.
func (t *tap) flushPrompt(ctx context.Context, b *Bridge) error {
	return t.ingest(ctx, b, t.dec.FlushPrompt(), true)
}

// ingest runs decoder bytes (or FlushPrompt bytes with prompt=true) through
// rune completion (utf-8 only), CRLF normalization, and per-unit classification.
// Only units classified public reach EmitOutput. Producer.EmitOutput applies
// NormalizeUTF8 once using Term.SourceEncoding, so `unit` stays in SOURCE bytes;
// the classifier sees a separate UTF-8 plain copy.
func (t *tap) ingest(ctx context.Context, b *Bridge, raw []byte, prompt bool) error {
	src := raw
	if t.enc == "utf-8" || t.enc == "utf8" {
		in := append(append([]byte(nil), t.u8...), raw...)
		var tail []byte
		src, tail = telnetstarter.CompleteUTF8Prefix(in)
		t.u8 = append(t.u8[:0], tail...) // tail aliases in, not t.u8
	} else {
		t.u8 = nil // latin1/cp1252 are single-byte encodings
	}
	text := t.nl.Feed(string(src)) // NewlineStream inspects ASCII CR/LF only
	buf := append(append([]byte(nil), t.rest...), text...)
	for {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			break
		}
		unit := append([]byte(nil), buf[:i+1]...) // keep '\n' and SGR; never TrimSpace
		buf = buf[i+1:]
		if err := t.emit(ctx, b, unit, false); err != nil {
			return err
		}
	}
	t.rest = append(t.rest[:0], buf...)
	if prompt && len(t.rest) > 0 { // idle or GA/EOR prompt without newline: emit as-is
		unit := append([]byte(nil), t.rest...)
		t.rest = t.rest[:0]
		return t.emit(ctx, b, unit, true)
	}
	return nil
}

// emit is the single choke point to the hub: a unit is forwarded only when the
// installed classifier returns a public class for its plain copy.
func (t *tap) emit(ctx context.Context, b *Bridge, unit []byte, prompt bool) error {
	_, err := b.EmitOutput(ctx, t.classifyUnit(unit, prompt), string(unit))
	return err
}

// classifyUnit is fail closed. ClassUnknown — dropped by EmitOutput — when no
// classifier is installed, the plain copy is malformed (unterminated escape) or
// hides a string payload (OSC/DCS/APC), or the unit carries only escape codes
// the classifier cannot see.
func (t *tap) classifyUnit(unit []byte, prompt bool) OutputClass {
	if t.classify == nil {
		return ClassUnknown
	}
	plain, ok := telnetstarter.PlainText(mudcast.NormalizeUTF8(unit, t.enc))
	if !ok || (strings.TrimSpace(plain) == "" && len(bytes.TrimSpace(unit)) > 0) {
		return ClassUnknown
	}
	return t.classify(plain, prompt)
}

// reset runs on mask tightening, panic, stop, or disconnect. DiscardLine drops
// any partial line and swallows its unread tail up to the next '\n'; we also drop
// held UTF-8/line state so pre-blackout bytes never resume after Unmask.
func (t *tap) reset() {
	t.dec.DiscardLine()
	t.u8 = nil
	t.nl = NewlineStream{}
	t.rest = nil
}
