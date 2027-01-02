package hub

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mudcast/mudcast/internal/auth"
)

// ErrBlocked reports a broadcast the hub operator has refused. It is returned
// to producers at hello and to the pairing approval, and never carries the
// operator's reason: that note is served only on the operator socket.
var ErrBlocked = errors.New("hub: this broadcast is blocked by the hub operator; contact the hub operator")

var (
	// ErrInvalidBlockTarget reports a block whose kind or target is not a
	// stream ID or broadcaster handle the hub can key on.
	ErrInvalidBlockTarget = errors.New("hub: block target must be a stream id or a broadcaster handle")
	// ErrBlockNotFound reports lifting a block that is not in force.
	ErrBlockNotFound = errors.New("hub: no such block")
	// ErrInvalidBlockTTL reports a block duration the hub cannot record:
	// negative, not a duration, or beyond maxBlockTTL. Zero is not an error:
	// it is a block without expiry.
	ErrInvalidBlockTTL = errors.New("hub: block ttl must be a positive duration such as 30m, 12h, 7d or 2w, at most 10 years")
)

// BlockKind names what a Block refuses.
type BlockKind string

const (
	// BlockStream refuses one stream ID.
	BlockStream BlockKind = "stream"
	// BlockBroadcaster refuses every broadcast of one broadcaster target.
	// The target is either a principal target ("principal:<provider>:<subject>",
	// keyed on the immutable provider-scoped account principal, immune to
	// username changes and session-key rotation) or a legacy public handle
	// target (lower-cased handle, matched case-insensitively). Legacy handle
	// blocks remain in force so pre-existing protection is never dropped.
	BlockBroadcaster BlockKind = "broadcaster"
)

// BlockState says whether a block record is in force and, when it is not,
// how it stopped.
type BlockState string

const (
	// BlockActive is a block in force (until its expiry, when it has one).
	BlockActive BlockState = "active"
	// BlockLifted is a block the operator lifted.
	BlockLifted BlockState = "lifted"
	// BlockExpired is a time-limited block that ran to its expiry.
	BlockExpired BlockState = "expired"
)

const (
	maxBlockStreamID           = 256
	maxBlockHandle             = 64
	maxBlockPrincipalTarget    = 160
	principalBlockPrefix       = "principal:"
	principalBlockStoreVersion = 3
	maxBlockReason             = 200
	maxBlockReviewer           = 64
	// blockStoreVersion (2) is the blocks.json format written when every target
	// is a legacy stream ID or handle; principalBlockStoreVersion (3) is written
	// whenever any principal target (in force or retained in lifted) exists, so
	// a handle-only block release refuses version 3 at startup instead of
	// treating "principal:..." as a handle and silently dropping protection.
	// Both carry blocks in force plus retained records (lifted) and state,
	// expires_at, lifted_at, lifted_by and purge_at. OpenBlockStore also reads
	// legacyBlockStoreVersion (1, pre-retention). legacyBlockStoreVersion
	// is what releases without retention wrote and read; those releases refuse
	// any other version. Writing 2 therefore makes a release with blocks but
	// without retention stop at start ("block store version 2 not supported")
	// instead of silently enforcing expired or lifted records, turning
	// time-limited blocks into permanent ones and dropping the history on its
	// next write. The release actually in production before this one has no
	// block code at all: it ignores blocks.json entirely, enforces nothing and
	// refuses nothing (NOTES/HANDOFF-LOCAL.md §30–§32), so for it that refusal
	// does not exist and no version check can be the gate. Rolling back goes
	// through deploy/rollback/rollback_guard.py, which writes a version 1 file
	// such a release can serve honestly and keeps the rest for the roll-forward,
	// and the older binary is started only through
	// deploy/rollback/rollback_launch.py, which refuses unless apply ran, the
	// data is unchanged since, the binary is a rehearsed one and -read-only is
	// in effect (docs/PREDEPLOY.md "Rollback").
	blockStoreVersion       = 2
	legacyBlockStoreVersion = 1

	// BlockRetention is how long a block record is kept after it stops
	// being in force — lifted by the operator, or run to its expiry — before
	// the retention sweep (SweepBlocks) deletes it from memory and from
	// blocks.json. A block in force is never purged.
	BlockRetention = 90 * 24 * time.Hour
	// maxBlockTTL bounds a time-limited block; anything longer is a
	// permanent block, which is what no ttl records.
	maxBlockTTL = 10 * 365 * 24 * time.Hour
)

// Block is one operator decision to refuse a broadcast. A block removes
// nothing: stream history, saved clips and directory listings are the
// separate stream, clip and listing actions. It stays in force until the
// operator lifts it or, when it was recorded with a ttl, until it expires,
// and survives a restart when the hub was started with a block store file.
// Once it stops being in force the record is kept for BlockRetention (who
// blocked and who lifted, the note, both times) and then purged
// automatically; a block in force is kept for as long as it is in force.
type Block struct {
	Kind BlockKind `json:"kind"`
	// Target is the stream ID as the producer sends it, a "principal:<provider>:<subject>"
	// account target, or a legacy lower-cased broadcaster handle.
	Target string `json:"target"`
	// Reason is the operator's note. It is kept with the decision, logged
	// and served on the operator socket only.
	Reason string    `json:"reason,omitempty"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`
	// State is active while the block is in force, lifted once the operator
	// lifted it and expired once a time-limited block ran out. Absent in a
	// file written before states existed means active.
	State BlockState `json:"state"`
	// ExpiresAt, when set, is when a time-limited block stops being in
	// force. Refusal ends at that moment; the sweep then records the
	// decision as expired.
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	// LiftedAt is when the block stopped being in force: the operator's
	// lift, or the expiry. LiftedBy is the operator who lifted it; an
	// expired record has none.
	LiftedAt time.Time `json:"lifted_at,omitzero"`
	LiftedBy string    `json:"lifted_by,omitempty"`
	// PurgeAt is LiftedAt plus BlockRetention: when the sweep deletes the
	// record. It is recomputed when the file is loaded, never trusted from
	// it, so the file cannot extend the retention.
	PurgeAt time.Time `json:"purge_at,omitzero"`
}

type blockKey struct {
	kind   BlockKind
	target string
}

func (b Block) key() blockKey { return blockKey{b.Kind, b.Target} }

// unstamped reports whether the record is an in-force block as far as the
// store knows, that is, one the sweep has not yet moved to the history.
func (b Block) unstamped() bool { return b.State == "" || b.State == BlockActive }

// inForceAt reports whether b refuses a broadcast at now. A lifted or
// expired record never does; an active one does until its expiry, if any.
// Expiry takes effect here, at the clock, not when the sweep next runs.
func (b Block) inForceAt(now time.Time) bool {
	return b.unstamped() && (b.ExpiresAt.IsZero() || now.Before(b.ExpiresAt))
}

// effectiveAt returns b as a sweep at now would record it. An active block
// whose expiry has passed becomes the expired record it will be kept as,
// purged BlockRetention after that expiry; every other record is returned
// as it is.
func (b Block) effectiveAt(now time.Time) Block {
	if !b.unstamped() || b.inForceAt(now) {
		return b
	}
	return Block{
		Kind: b.Kind, Target: b.Target, Reason: b.Reason, By: b.By, At: b.At,
		State: BlockExpired, ExpiresAt: b.ExpiresAt, LiftedAt: b.ExpiresAt, PurgeAt: b.ExpiresAt.Add(BlockRetention),
	}
}

// PrincipalBlockTarget maps a canonical "provider:subject" principal to its
// block target form ("principal:provider:subject"). Operators copy these from
// GET /principals on the private operator socket, never from public metadata.
func PrincipalBlockTarget(principal string) (string, error) {
	provider, subject, err := auth.ParsePrincipal(principal)
	if err != nil {
		return "", fmt.Errorf("%w: not a canonical principal", ErrInvalidBlockTarget)
	}
	t := principalBlockPrefix + provider + ":" + subject
	if len(t) > maxBlockPrincipalTarget {
		return "", fmt.Errorf("%w: principal target too long", ErrInvalidBlockTarget)
	}
	return t, nil
}

func isPrincipalTarget(target string) bool {
	return strings.HasPrefix(target, principalBlockPrefix)
}

func principalFromTarget(target string) (string, error) {
	if len(target) > maxBlockPrincipalTarget || !isPrincipalTarget(target) {
		return "", fmt.Errorf("%w: invalid principal target", ErrInvalidBlockTarget)
	}
	p := strings.TrimPrefix(target, principalBlockPrefix)
	if _, _, err := auth.ParsePrincipal(p); err != nil {
		return "", fmt.Errorf("%w: invalid principal target", ErrInvalidBlockTarget)
	}
	return p, nil
}

// ParseBlockTarget validates and normalises a block's kind and target. A
// stream target is the exact stream ID (1–256 ASCII characters). A broadcaster
// target is either a canonical principal target ("principal:<provider>:<subject>"),
// validated strictly so a malformed one is refused rather than treated as a
// handle, or a legacy handle (1–64 ASCII characters), lower-cased. Characters
// are letters, digits and `. _ : @ -` only: never a path or a route.
func ParseBlockTarget(kind, target string) (Block, error) {
	target = strings.TrimSpace(target)
	switch BlockKind(strings.ToLower(strings.TrimSpace(kind))) {
	case BlockStream:
		if isPrincipalTarget(target) || !validBlockTarget(target, maxBlockStreamID) {
			return Block{}, fmt.Errorf("%w: not a stream id", ErrInvalidBlockTarget)
		}
		return Block{Kind: BlockStream, Target: target}, nil
	case BlockBroadcaster:
		if isPrincipalTarget(target) {
			p, err := principalFromTarget(target)
			if err != nil {
				return Block{}, err
			}
			return Block{Kind: BlockBroadcaster, Target: principalBlockPrefix + p}, nil
		}
		if !validBlockTarget(target, maxBlockHandle) {
			return Block{}, fmt.Errorf("%w: not a broadcaster handle", ErrInvalidBlockTarget)
		}
		return Block{Kind: BlockBroadcaster, Target: strings.ToLower(target)}, nil
	}
	return Block{}, fmt.Errorf("%w: kind must be stream or broadcaster", ErrInvalidBlockTarget)
}

// ParseBlockTTL reads the operator's ttl for a time-limited block: a Go
// duration (30m, 12h, 90h, 1h30m) or a whole number of days or weeks (7d,
// 2w), in any letter case. Empty and "0" mean no expiry. Anything else —
// negative, not a duration, longer than maxBlockTTL — is ErrInvalidBlockTTL.
func ParseBlockTTL(s string) (time.Duration, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "0" || s == "0s" || s == "0d" || s == "0w" {
		return 0, nil
	}
	for _, unit := range []struct {
		suffix string
		length time.Duration
	}{{"d", 24 * time.Hour}, {"w", 7 * 24 * time.Hour}} {
		n, ok := strings.CutSuffix(s, unit.suffix)
		if !ok || !allDigits(n) {
			continue
		}
		return ttlUnits(n, unit.length)
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%w: %q", ErrInvalidBlockTTL, s)
	}
	if d == 0 {
		return 0, nil
	}
	if d < 0 || d > maxBlockTTL {
		return 0, fmt.Errorf("%w: %q", ErrInvalidBlockTTL, s)
	}
	return d, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ttlUnits multiplies a whole number of days or weeks into a duration,
// refusing zero, overflow and anything beyond maxBlockTTL.
func ttlUnits(digits string, unit time.Duration) (time.Duration, error) {
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || n == 0 || n > uint64(maxBlockTTL/unit) {
		return 0, fmt.Errorf("%w: %q", ErrInvalidBlockTTL, digits)
	}
	return time.Duration(n) * unit, nil
}

func validBlockTarget(s string, max int) bool {
	if s == "" || len(s) > max || len(s) != utf8.RuneCountInString(s) {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == ':' || r == '@' || r == '-':
		default:
			return false
		}
	}
	return true
}

// sanitizeBlockText keeps one line of at most max runes for the operator's
// note and name: control characters (including the C1 range and bidi
// overrides) become spaces and whitespace is collapsed. Like the directory
// reviewer, it is the identity or note recorded with a decision, not a
// credential.
func sanitizeBlockText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

// SanitizeOperatorText is sanitizeBlockText for the operator surface: the
// one line an operator may leave with a decision (a name or a note), with
// control characters and bidi overrides replaced and whitespace collapsed.
func SanitizeOperatorText(s string, max int) string { return sanitizeBlockText(s, max) }

// BlockStore holds the operator's blocks. It is safe for concurrent use.
// Without a path it lives in memory; with one, every change is flushed
// atomically (temp file + rename, mode 0600) and the file is read once, at
// open. A file that cannot be decoded is an error, so a hub never starts with
// its blocks silently dropped.
//
// The store keeps two sets: the blocks in force (keyed by kind and target,
// so a lookup is one map read) and the history — lifted and expired records
// retained for BlockRetention and purged by Sweep. Reads answer from the
// hub clock: a time-limited block stops being enforced the moment it
// expires and is listed as expired from then on, whether or not a sweep has
// run yet; the sweep only writes that down and deletes what is overdue.
type BlockStore struct {
	mu     sync.Mutex
	path   string
	now    func() time.Time
	blocks map[blockKey]Block // in force, or past its expiry and not yet recorded as expired by a sweep
	lifted []Block            // lifted or expired records, each until its PurgeAt
}

type blockFile struct {
	Version int `json:"version"`
	// Blocks are the blocks in force. Lifted holds the records no longer in
	// force that are still retained. A release without retention refuses a
	// version 2 file outright (see blockStoreVersion); it never serves one.
	Blocks []Block `json:"blocks"`
	Lifted []Block `json:"lifted,omitempty"`
}

// NewBlockStore returns an in-memory block store.
func NewBlockStore() *BlockStore {
	return &BlockStore{now: time.Now, blocks: make(map[blockKey]Block)}
}

// OpenBlockStore returns a block store persisted at path. An empty path gives
// an in-memory store; a missing file an empty one. The file may be in this
// release's format (version 2) or the previous one (version 1: blocks in force
// only); the next write stores version 2 (see blockStoreVersion). What the
// last run left overdue is purged by the hub's first sweep, which has the hub
// clock.
func OpenBlockStore(path string) (*BlockStore, error) {
	s := NewBlockStore()
	path = strings.TrimSpace(path)
	if path == "" {
		return s, nil
	}
	s.path = filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return nil, fmt.Errorf("hub: create block store dir: %w", err)
	}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("hub: read block store: %w", err)
	}
	var file blockFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("hub: decode block store: %w", err)
	}
	// Only the formats this hub knows load: 1 (permanent blocks only), 2
	// (retention, legacy handle/stream targets) and 3 (principal targets,
	// written only when principal blocks exist). Anything else stops the
	// server rather than starting with its blocks dropped or misread.
	if file.Version != blockStoreVersion && file.Version != legacyBlockStoreVersion && file.Version != principalBlockStoreVersion {
		return nil, fmt.Errorf("hub: block store version %d not supported", file.Version)
	}
	// The state decides where a record belongs, not the array it was found
	// in: an operator editing the file by hand (the documented way on a hub
	// without the operator socket) may lift a block by changing its state
	// without moving it.
	for _, b := range file.Blocks {
		norm, err := parseStoredBlock(b)
		if err != nil {
			return nil, fmt.Errorf("hub: block store entry %q: %w", b.Target, err)
		}
		if norm.unstamped() {
			s.blocks[norm.key()] = norm
			continue
		}
		s.lifted = append(s.lifted, closedRecord(norm))
	}
	for _, b := range file.Lifted {
		norm, err := parseStoredBlock(b)
		if err != nil {
			return nil, fmt.Errorf("hub: block store lifted entry %q: %w", b.Target, err)
		}
		s.lifted = append(s.lifted, closedRecord(norm))
	}
	sort.Slice(s.lifted, func(i, j int) bool { return s.lifted[i].LiftedAt.After(s.lifted[j].LiftedAt) })
	return s, nil
}

// parseStoredBlock normalises one record read from the file the way a fresh
// decision is normalised, so a hand-edited entry cannot carry a path, a
// control character or an unknown state into the store.
func parseStoredBlock(b Block) (Block, error) {
	norm, err := ParseBlockTarget(string(b.Kind), b.Target)
	if err != nil {
		return Block{}, err
	}
	norm.Reason = sanitizeBlockText(b.Reason, maxBlockReason)
	norm.By = sanitizeBlockText(b.By, maxBlockReviewer)
	norm.At = b.At.UTC()
	if norm.At.IsZero() {
		norm.At = time.Now().UTC()
	}
	norm.ExpiresAt = b.ExpiresAt.UTC()
	norm.LiftedAt = b.LiftedAt.UTC()
	norm.LiftedBy = sanitizeBlockText(b.LiftedBy, maxBlockReviewer)
	switch BlockState(strings.ToLower(strings.TrimSpace(string(b.State)))) {
	case "", BlockActive:
		norm.State = BlockActive
	case BlockLifted:
		norm.State = BlockLifted
	case BlockExpired:
		norm.State = BlockExpired
	default:
		return Block{}, fmt.Errorf("hub: block state %q is not active, lifted or expired", b.State)
	}
	return norm, nil
}

// closedRecord is a lifted or expired record read from the file, made
// definite: a record found in the lifted array without a state is lifted,
// an expired one stopped at its expiry, and when the file does not say when
// the block stopped being in force the record is kept BlockRetention from
// when it was blocked. The purge date is always recomputed, never trusted
// from the file, so an edit cannot keep a record longer.
func closedRecord(b Block) Block {
	if b.unstamped() {
		b.State = BlockLifted
	}
	if b.State == BlockExpired && b.LiftedAt.IsZero() {
		b.LiftedAt = b.ExpiresAt
	}
	if b.LiftedAt.IsZero() {
		b.LiftedAt = b.At
	}
	b.PurgeAt = b.LiftedAt.Add(BlockRetention)
	return b
}

// setNow makes the store read the hub clock. The hub calls it while
// constructing, before the store serves anything.
func (s *BlockStore) setNow(now func() time.Time) {
	if now == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// Add records a block without expiry (see AddFor) and flushes.
func (s *BlockStore) Add(kind BlockKind, target, reason, by string, now time.Time) (Block, error) {
	return s.AddFor(kind, target, reason, by, now, 0)
}

// AddFor records a block and flushes: in force until it is lifted or, when
// ttl is positive, until now+ttl, when it expires on its own. The reviewer
// defaults to "operator". Re-recording a target in force replaces it, with a
// fresh note and time and no duplicate; a lifted or expired record of the
// same target stays in the history until its own purge date.
func (s *BlockStore) AddFor(kind BlockKind, target, reason, by string, now time.Time, ttl time.Duration) (Block, error) {
	if ttl < 0 || ttl > maxBlockTTL {
		return Block{}, fmt.Errorf("%w: %s", ErrInvalidBlockTTL, ttl)
	}
	b, err := ParseBlockTarget(string(kind), target)
	if err != nil {
		return Block{}, err
	}
	b.Reason = sanitizeBlockText(reason, maxBlockReason)
	b.By = sanitizeBlockText(by, maxBlockReviewer)
	if b.By == "" {
		b.By = "operator"
	}
	// Bring the store up to date first, on its own: a block that expired
	// since the last sweep goes to the history as expired instead of being
	// overwritten, and nothing overdue survives the write that follows.
	s.Sweep()
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = s.now()
	}
	now = now.UTC()
	b.At = now
	if ttl > 0 {
		b.ExpiresAt = now.Add(ttl)
	}
	b.State = BlockActive
	prev, existed := s.blocks[b.key()]
	s.blocks[b.key()] = b
	if err := s.flushLocked(); err != nil {
		if existed {
			s.blocks[b.key()] = prev
		} else {
			delete(s.blocks, b.key())
		}
		return Block{}, err
	}
	return b, nil
}

// Remove lifts the block on target and flushes. ErrBlockNotFound reports a
// target that is not blocked. The decision is not dropped: it is kept as a
// lifted record — who lifted it (by, "operator" when empty) and when — until
// BlockRetention after now, when the sweep purges it.
func (s *BlockStore) Remove(kind BlockKind, target, by string) (Block, error) {
	b, err := ParseBlockTarget(string(kind), target)
	if err != nil {
		return Block{}, err
	}
	by = sanitizeBlockText(by, maxBlockReviewer)
	if by == "" {
		by = "operator"
	}
	// A block that expired since the last sweep is not in force: the sweep
	// records it as expired, and the lift below is then not found.
	s.Sweep()
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, ok := s.blocks[b.key()]
	if !ok {
		return Block{}, ErrBlockNotFound
	}
	now := s.now().UTC()
	lifted := prev
	lifted.State = BlockLifted
	lifted.LiftedAt = now
	lifted.LiftedBy = by
	lifted.PurgeAt = now.Add(BlockRetention)
	delete(s.blocks, b.key())
	s.lifted = append(s.lifted, lifted)
	if err := s.flushLocked(); err != nil {
		s.blocks[b.key()] = prev
		s.lifted = s.lifted[:len(s.lifted)-1]
		return Block{}, err
	}
	return lifted, nil
}

// List returns the blocks in force, newest first, then by kind and target.
// A block whose expiry has passed is not in force from that moment on,
// whether or not a sweep has recorded it yet.
func (s *BlockStore) List() []Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	out := make([]Block, 0, len(s.blocks))
	for _, b := range s.blocks {
		if b.inForceAt(now) {
			out = append(out, b)
		}
	}
	sortBlocks(out)
	return out
}

// History returns the lifted and expired records still retained, newest
// first by the time they stopped being in force. A block whose expiry has
// passed is reported as the expired record the next sweep will write, so
// the history is complete without waiting for the sweep.
func (s *BlockStore) History() []Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.historyLocked(s.now().UTC())
}

// historyLocked is History without the lock. Caller holds mu.
func (s *BlockStore) historyLocked(now time.Time) []Block {
	out := make([]Block, 0, len(s.lifted)+len(s.blocks))
	out = append(out, s.lifted...)
	for _, b := range s.blocks {
		if !b.inForceAt(now) {
			out = append(out, b.effectiveAt(now))
		}
	}
	sortHistory(out)
	return out
}

// sortBlocks orders in-force records newest first, then by kind and target.
func sortBlocks(out []Block) {
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.After(out[j].At)
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Target < out[j].Target
	})
}

// sortHistory orders retained records by when they stopped being in force,
// newest first, then by kind, target and the time they were blocked.
func sortHistory(out []Block) {
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LiftedAt.Equal(out[j].LiftedAt) {
			return out[i].LiftedAt.After(out[j].LiftedAt)
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Target != out[j].Target {
			return out[i].Target < out[j].Target
		}
		return out[i].At.After(out[j].At)
	})
}

// Count reports how many blocks are in force.
func (s *BlockStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	n := 0
	for _, b := range s.blocks {
		if b.inForceAt(now) {
			n++
		}
	}
	return n
}

// RedactLogTarget returns a log-safe form of a block target. Canonical
// account principals ("provider:subject") embed the private provider subject,
// so application logs record only a short one-way digest for correlation,
// never the raw subject. Stream ids and public handles pass through unchanged.
func RedactLogTarget(target string) string {
	if p, ok := strings.CutPrefix(target, principalBlockPrefix); ok {
		if _, _, err := auth.ParsePrincipal(p); err == nil {
			sum := sha256.Sum256([]byte(target))
			return fmt.Sprintf("principal:%x", sum[:6])
		}
	}
	if _, _, err := auth.ParsePrincipal(target); err == nil {
		sum := sha256.Sum256([]byte(target))
		return fmt.Sprintf("account:%x", sum[:6])
	}
	return target
}

// HistoryCount reports how many lifted or expired records are still retained.
func (s *BlockStore) HistoryCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.historyLocked(s.now().UTC()))
}

// Sweep applies retention: a block whose expiry has passed is recorded as
// expired, and a lifted or expired record BlockRetention old is deleted.
// It returns the records that just expired and how many were purged, and
// flushes when either is non-zero. Every expiry and the number purged are
// logged here, whichever path ran the sweep; the purged records' targets
// are not, which is the point of purging them. On a write failure the
// in-memory result stands and the error reports it; the file catches up on
// the next write and, after a restart, on the hub's first sweep.
func (s *BlockStore) Sweep() (expired []Block, purged int, err error) {
	s.mu.Lock()
	expired, purged = s.sweepLocked(s.now().UTC())
	if len(expired)+purged > 0 {
		err = s.flushLocked()
	}
	s.mu.Unlock()
	for _, b := range expired {
		note := ""
		if b.Reason != "" {
			note = ": " + b.Reason
		}
		log.Printf("blocks: expired %s %s (blocked by %s)%s; record kept until %s", b.Kind, RedactLogTarget(b.Target), b.By, note, b.PurgeAt.Format(time.RFC3339))
	}
	switch {
	case err != nil:
		log.Printf("blocks: purged %d lifted or expired record(s) in memory but could not write the store: %v", purged, err)
	case purged > 0:
		log.Printf("blocks: purged %d lifted or expired record(s) past %s", purged, BlockRetention)
	}
	return expired, purged, err
}

// sweepLocked is Sweep without the lock or the flush. Caller holds mu.
func (s *BlockStore) sweepLocked(now time.Time) (expired []Block, purged int) {
	for key, b := range s.blocks {
		if !b.inForceAt(now) {
			rec := b.effectiveAt(now)
			delete(s.blocks, key)
			s.lifted = append(s.lifted, rec)
			expired = append(expired, rec)
		}
	}
	kept := s.lifted[:0]
	for _, b := range s.lifted {
		if !now.Before(b.PurgeAt) {
			purged++
			continue
		}
		kept = append(kept, b)
	}
	clear(s.lifted[len(kept):])
	s.lifted = kept
	return expired, purged
}

// Blocked reports whether a broadcast with this stream ID and broadcaster
// handle is blocked, without a principal. New callers with an authenticated
// principal use BlockedIdentity so principal blocks apply.
func (s *BlockStore) Blocked(streamID, broadcaster string) (Block, bool) {
	return s.BlockedIdentity(streamID, "", broadcaster)
}

// BlockedIdentity checks principal-scoped broadcaster blocks first (when a
// verified principal is present), then legacy handle blocks, then stream
// blocks. Legacy handle blocks are never ignored.
func (s *BlockStore) BlockedIdentity(streamID, principal, broadcaster string) (Block, bool) {
	if principal != "" {
		if b, ok := s.blockedPrincipal(principal); ok {
			return b, true
		}
	}
	if b, ok := s.blockedBroadcaster(broadcaster); ok {
		return b, true
	}
	if b, ok := s.blockedStream(streamID); ok {
		return b, true
	}
	return Block{}, false
}

func (s *BlockStore) blockedStream(streamID string) (Block, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blocks[blockKey{BlockStream, strings.TrimSpace(streamID)}]
	if !ok || !b.inForceAt(s.now().UTC()) {
		return Block{}, false
	}
	return b, true
}

func (s *BlockStore) blockedBroadcaster(handle string) (Block, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blocks[blockKey{BlockBroadcaster, strings.ToLower(strings.TrimSpace(handle))}]
	if !ok || !b.inForceAt(s.now().UTC()) {
		return Block{}, false
	}
	return b, true
}

func (s *BlockStore) blockedPrincipal(principal string) (Block, bool) {
	principal = strings.TrimSpace(principal)
	if principal == "" {
		return Block{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blocks[blockKey{BlockBroadcaster, principalBlockPrefix + principal}]
	if !ok || !b.inForceAt(s.now().UTC()) {
		return Block{}, false
	}
	return b, true
}

// flushLocked writes the store atomically. Caller holds mu.
func (s *BlockStore) flushLocked() error {
	if s.path == "" {
		return nil
	}
	inForce := make([]Block, 0, len(s.blocks))
	for _, b := range s.blocks {
		inForce = append(inForce, b)
	}
	sortBlocks(inForce)
	lifted := append([]Block(nil), s.lifted...)
	sortHistory(lifted)
	version := blockStoreVersion
	for _, b := range inForce {
		if b.Kind == BlockBroadcaster && isPrincipalTarget(b.Target) {
			version = principalBlockStoreVersion
			break
		}
	}
	if version != principalBlockStoreVersion {
		for _, b := range lifted {
			if b.Kind == BlockBroadcaster && isPrincipalTarget(b.Target) {
				version = principalBlockStoreVersion
				break
			}
		}
	}
	file := blockFile{Version: version, Blocks: inForce, Lifted: lifted}
	encoded, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("hub: encode block store: %w", err)
	}
	encoded = append(encoded, '\n')
	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, ".blocks-*.tmp")
	if err != nil {
		return fmt.Errorf("hub: create block store temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("hub: write block store temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("hub: sync block store temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("hub: close block store temp file: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return fmt.Errorf("hub: rename block store temp file: %w", err)
	}
	cleanup = false
	return nil
}

// Blocks lists the operator's blocks in force, newest first. Lifted and
// expired records still retained are BlockHistory.
func (h *Hub) Blocks() []Block { return h.blocks.List() }

// BlockCount reports how many blocks are in force.
func (h *Hub) BlockCount() int { return h.blocks.Count() }

// BlockHistory lists the lifted and expired block records still retained,
// newest first by the time they stopped being in force. Each carries
// lifted_at, lifted_by (empty for an expired block) and purge_at.
func (h *Hub) BlockHistory() []Block { return h.blocks.History() }

// BlockHistoryCount reports how many lifted or expired records are retained.
func (h *Hub) BlockHistoryCount() int { return h.blocks.HistoryCount() }

// Block is a local operator action. It refuses a broadcast — one stream ID,
// or every broadcast of one broadcaster handle — until the operator lifts
// it, and records the decision with the operator's note, name and the hub
// clock. What the block covers and is already live is stopped exactly as
// StopStream does (grants revoked, viewers detached, queued and in-memory
// history dropped); every other grant held by a blocked broadcaster is
// revoked as well. From then on, approval of a pairing for a blocked handle
// and ingest for a blocked stream or broadcaster are refused. Saved clips
// and directory listings are not touched: those are the separate clip and
// listing actions.
func (h *Hub) Block(kind, target, reason, by string) (Block, error) {
	return h.BlockFor(kind, target, reason, by, 0)
}

// BlockFor is Block for a limited time: with a positive ttl the refusal ends
// by itself when the hub clock reaches now+ttl — pairing and ingest are
// allowed again from that moment, nothing restarts — and the sweep records
// the decision as expired, purged BlockRetention later. ttl is validated by
// ParseBlockTTL's rules; zero is a block without expiry.
func (h *Hub) BlockFor(kind, target, reason, by string, ttl time.Duration) (Block, error) {
	b, err := h.blocks.AddFor(BlockKind(kind), target, reason, by, h.nowFn().UTC(), ttl)
	if err != nil {
		return Block{}, err
	}
	h.enforceBlock(b)
	return b, nil
}

// Unblock lifts a block and records who lifted it (by; "operator" when
// empty). Nothing restarts by itself: the former broadcaster may pair again
// and a stopped stream stays stopped. The record is kept as a lifted
// decision for BlockRetention, then purged automatically.
func (h *Hub) Unblock(kind, target, by string) (Block, error) {
	return h.blocks.Remove(BlockKind(kind), target, by)
}

// SweepBlocks applies block retention: blocks whose expiry has passed are
// recorded as expired (they stopped being enforced at the clock, from the
// moment they expired) and lifted or expired records BlockRetention old are
// purged from memory and blocks.json. Blocks in force are never touched.
// The hub runs it at start and hourly, and before every block or lift; each
// expiry and the number purged are logged (see BlockStore.Sweep).
func (h *Hub) SweepBlocks() {
	_, _, _ = h.blocks.Sweep()
}

// blockCovers reports whether b refuses the broadcast with this stream ID
// and broadcaster handle.
func blockCovers(b Block, streamID, principal, broadcaster string) bool {
	switch b.Kind {
	case BlockStream:
		return streamID == b.Target
	case BlockBroadcaster:
		if isPrincipalTarget(b.Target) {
			return principal != "" && principalBlockPrefix+principal == b.Target
		}
		return strings.EqualFold(strings.TrimSpace(broadcaster), b.Target)
	}
	return false
}

// enforceBlock stops and revokes what a just-recorded block covers.
func (h *Hub) enforceBlock(b Block) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, s := range h.streams {
		if blockCovers(b, id, s.principal, s.meta.Broadcaster) {
			h.stopLocked(id)
		}
	}
	if b.Kind != BlockBroadcaster {
		return
	}
	// Grants a blocked broadcaster holds under other stream IDs (one per
	// pairing) go too, and their device entries with them. Principal blocks
	// match the immutable principal only; legacy handle blocks match handles.
	principal := ""
	if isPrincipalTarget(b.Target) {
		principal, _ = principalFromTarget(b.Target)
	}
	p := h.pairing
	p.mu.Lock()
	defer p.mu.Unlock()
	for tok, grant := range p.tokens {
		if principal != "" {
			if grant.Principal != "" && grant.Principal == principal {
				delete(p.tokens, tok)
			}
		} else if strings.EqualFold(grant.Broadcaster, b.Target) {
			delete(p.tokens, tok)
		}
	}
	for _, d := range p.byDevice {
		if principal != "" {
			if d.principal != "" && d.principal == principal {
				p.deleteDeviceLocked(d)
			}
		} else if strings.EqualFold(d.broadcaster, b.Target) {
			p.deleteDeviceLocked(d)
		}
	}
}
