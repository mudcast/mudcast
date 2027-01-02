package directory

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mudcast/mudcast/internal/attest"
)

// Listing lifecycle. A record is pending from submission until an operator
// lists it, and hidden once an operator removes it. Only ReviewMUD moves a
// record between these states: UpsertMUD — the path every public submission
// and crawl takes — carries the stored status forward and files new records
// as pending, so nothing an anonymous caller sends can publish or republish
// a listing. An empty status means pending (records written before the
// lifecycle existed are therefore never public until reviewed).
const (
	StatusPending = "pending"
	StatusListed  = "listed"
	StatusHidden  = "hidden"
)

var (
	// ErrSlugOwned reports an upsert that would move a listing to another domain.
	ErrSlugOwned = errors.New("directory: mud slug belongs to another domain")
	// ErrDomainBound reports a domain that already owns a different slug.
	ErrDomainBound = errors.New("directory: domain already owns another mud slug")
	// ErrStaleUpdate reports a write built from a snapshot older than the
	// stored record. Policy fields from such a write are never applied.
	ErrStaleUpdate = errors.New("directory: stale record update")
	// ErrMUDNotFound reports a review of a slug no record owns.
	ErrMUDNotFound = errors.New("directory: mud not found")
	// ErrInvalidStatus reports a lifecycle state an operator cannot set.
	ErrInvalidStatus = errors.New("directory: invalid listing status")
)

// normalizeStatus maps an absent or unknown status to pending. It is the
// fail-safe reading of on-disk data: anything but an explicit listed is
// private, and anything but an explicit hidden is still awaiting review.
func normalizeStatus(status string) string {
	switch status {
	case StatusListed:
		return StatusListed
	case StatusHidden:
		return StatusHidden
	default:
		return StatusPending
	}
}

// MUDRecord describes a MUD listed in the MUDcast directory.
type MUDRecord struct {
	StopStreams     []string          `json:"stop_streams,omitempty"`
	Slug            string            `json:"slug"`
	Domain          string            `json:"domain,omitempty"`
	Name            string            `json:"name"`
	PlayURL         string            `json:"play_url,omitempty"`
	LiveURL         string            `json:"live_url,omitempty"`
	TelnetTLS       string            `json:"telnet_tls,omitempty"`
	Telnet          string            `json:"telnet,omitempty"`
	MudletPackage   string            `json:"mudlet_package,omitempty"`
	Verified        bool              `json:"verified"`
	SupportsMUDcast bool              `json:"supports_mudcast"`
	MinDelaySec     int               `json:"min_delay_sec,omitempty"`
	MSSP            map[string]string `json:"mssp,omitempty"`
	PlayersOnline   int               `json:"players_online"`
	LastCrawled     time.Time         `json:"last_crawled,omitempty"`
	// PolicyCheckedAt is when the hub last applied policy from the MUD's
	// signed /.well-known/mudcast.json document. Zero for listings that
	// have never been verified through the hub.
	PolicyCheckedAt time.Time `json:"policy_checked_at,omitempty"`
	// LastBroadcastAt is the hub-clock time of this listing's last published
	// verified broadcast activity. The hub records it (RecordBroadcast) only
	// when a verified_mud stream actually publishes frames; it is never
	// caller-asserted. Zero means no published broadcast is on record, and
	// directory ranking ("recently streamed", docs/LAUNCH-DECISIONS.md)
	// treats such listings as never-published.
	LastBroadcastAt time.Time `json:"last_broadcast_at,omitempty"`
	// DeclarationCheckedAt, DeclarationFailures and DeclarationNeedsReview
	// track the daily recheck of the MUD's well-known declaration (see
	// DeclarationCheckDue). They are store-owned: UpsertMUD carries them
	// forward from the stored record, and only RecordDeclarationResult (a
	// hub-run check) or ReviewMUD (an operator decision clearing the flag)
	// changes them. A failed check never changes Status — three consecutive
	// failures set DeclarationNeedsReview for a human; nothing here delists.
	DeclarationCheckedAt   time.Time `json:"declaration_checked_at,omitempty"`
	DeclarationFailures    int       `json:"declaration_failures,omitempty"`
	DeclarationNeedsReview bool      `json:"declaration_needs_review,omitempty"`
	UpdatedAt              time.Time `json:"updated_at"`

	// ClientStreamsDisabled is stored negatively so older records stay permissive.
	ClientStreamsDisabled bool `json:"client_streams_disabled,omitempty"`

	// Status is the listing lifecycle: StatusPending, StatusListed or
	// StatusHidden. Only ReviewMUD changes it. Empty reads as pending.
	Status string `json:"status"`
	// CreatedAt is when the record was first submitted. It survives every
	// refresh, so the review queue can be ordered by wait time.
	CreatedAt time.Time `json:"created_at,omitempty"`
	// ReviewedBy and ReviewedAt record the operator decision that last moved
	// the status. Both stay zero until the first review.
	ReviewedBy string    `json:"reviewed_by,omitempty"`
	ReviewedAt time.Time `json:"reviewed_at,omitempty"`
}

// IsListed reports whether the record may appear on a public surface.
func (m MUDRecord) IsListed() bool { return m.Status == StatusListed }

// DeclarationFailureLimit is the number of consecutive daily declaration
// check failures that flags a listing for human review
// (docs/LAUNCH-DECISIONS.md). Reaching it never hides or removes the
// listing by itself; an operator decides through ReviewMUD.
const DeclarationFailureLimit = 3

// DeclarationCheckInterval is how often an approved listing's well-known
// declaration is rechecked. A check is due once this much time has passed
// since the last recorded attempt (successful or not).
const DeclarationCheckInterval = 24 * time.Hour

// DeclarationCheckDue reports whether the daily declaration recheck applies
// to this record at now. Only approved (listed), verified listings with a
// domain are checked: submitting a domain for verification is the game
// admin's declaration and request for hub checks, and operator listing is
// the approval step that confirms permission for scheduled checks
// (docs/PUBLIC-OPENING.md §1–3). Pending and hidden records are never
// polled, and an unverified record has no declaration to recheck.
func (m MUDRecord) DeclarationCheckDue(now time.Time) bool {
	if !m.IsListed() || !m.Verified || strings.TrimSpace(m.Domain) == "" {
		return false
	}
	if m.DeclarationCheckedAt.IsZero() {
		return true
	}
	return !now.Before(m.DeclarationCheckedAt.Add(DeclarationCheckInterval))
}

// ClipRecord describes a saved .mcast clip in the directory.
//
// Unlisted marks a clip cut from an unlisted stream. It inherits the stream's
// visibility: reachable through its own link, never returned by the public
// clip list, never announced. A record without the flag is a public clip (all
// records saved before unlisted streams existed read as public).
type ClipRecord struct {
	ClipID          string    `json:"clip_id"`
	StreamID        string    `json:"stream_id,omitempty"`
	MUD             string    `json:"mud"`
	Broadcaster     string    `json:"broadcaster"`
	BroadcasterType string    `json:"broadcaster_type"`
	Character       string    `json:"character,omitempty"`
	Title           string    `json:"title"`
	DurationMS      int64     `json:"duration_ms"`
	FrameCount      int       `json:"frame_count"`
	FilePath        string    `json:"file_path"`
	CreatedAt       time.Time `json:"created_at"`
	Unlisted        bool      `json:"unlisted,omitempty"`
}

// MUDFilter narrows ListMUDs results.
type MUDFilter struct {
	VerifiedOnly        bool
	SupportsMUDcastOnly bool
	Query               string
	// IncludeUnlisted also returns pending and hidden records. Without it only
	// listed records are returned, so the zero-value filter — what every
	// public listing and badge uses — can never serve an unreviewed or hidden
	// listing. Policy enforcement sets it: slug ownership, delay floors, stop
	// lists and the client-stream switch bind in every state.
	IncludeUnlisted bool
}

// Store is the persistence contract for MUD directory entries and clips.
type Store interface {
	ListMUDs(filter MUDFilter) ([]MUDRecord, error)
	GetMUD(slug string) (MUDRecord, bool, error)
	UpsertMUD(rec MUDRecord) error
	// UpdateMSSP applies one crawl result to the current record. It never
	// touches policy or identity fields and never resurrects a listing.
	UpdateMSSP(slug string, mssp map[string]string, crawledAt time.Time) (MUDRecord, bool, error)
	// ReviewMUD moves an existing record to status (listed or hidden) and
	// records the reviewer and time. It is the only way a record becomes
	// public. It returns ErrMUDNotFound when no record owns the slug and
	// ErrInvalidStatus for any other target state. The record's identity,
	// ownership and policy are untouched.
	ReviewMUD(slug, status, reviewer string, at time.Time) (MUDRecord, error)
	// RecordBroadcast notes hub-observed published activity for slug at the
	// given hub-clock time. It never creates or publishes a record and never
	// moves LastBroadcastAt backward; found=false when no record owns slug.
	RecordBroadcast(slug string, at time.Time) (MUDRecord, bool, error)
	// RecordDeclarationResult stores one daily declaration check outcome for
	// slug. Success resets the consecutive-failure count and clears the
	// review flag; failure increments the count and sets the flag at
	// DeclarationFailureLimit. It touches no other field — in particular it
	// never changes Status, so checks cannot delist. found=false when no
	// record owns slug.
	RecordDeclarationResult(slug string, ok bool, at time.Time) (MUDRecord, bool, error)
	// DeleteMUD permanently removes the record owning slug and flushes
	// atomically to disk, returning the removed record. It returns
	// ErrMUDNotFound when no record owns slug. Unlike ReviewMUD(…, StatusHidden, …)
	// it releases the slug and domain binding and drops the stored policy; a
	// later verification files a fresh pending record. An in-memory tombstone
	// stops a crawl snapshotted before the deletion from resurrecting it.
	DeleteMUD(slug string) (MUDRecord, error)

	// ListClips returns the public clip list, newest first; unlisted clips are
	// never included (see GetClip for a clip reached through its own link).
	SaveClip(rec ClipRecord) error
	ListClips(mud string, limit int) ([]ClipRecord, error)
	// ListAllClips returns every clip record, unlisted included, newest first:
	// the storage-inventory view for retention and operator surfaces. It is
	// never a listing: a caller that serves its result publicly must filter
	// unlisted records out itself, as the public clip list does.
	ListAllClips() ([]ClipRecord, error)
	GetClip(id string) (ClipRecord, bool, error)
	DeleteClip(id string) error
}

type fileSnapshot struct {
	Version int                   `json:"version"`
	MUDs    map[string]MUDRecord  `json:"muds"`
	Clips   map[string]ClipRecord `json:"clips"`
}

// FileStore is a pure-Go stdlib-only JSON-file-backed implementation of Store
// with atomic temp-file + os.Rename persistence.
type FileStore struct {
	mu    sync.RWMutex
	path  string
	muds  map[string]MUDRecord
	clips map[string]ClipRecord
	// deleted holds in-memory tombstones of permanently deleted listings so a
	// slow MSSP crawl finishing after DeleteMUD cannot resurrect them. Not
	// persisted: protection lasts for the life of this store instance.
	deleted map[string]MUDRecord
}

var _ Store = (*FileStore)(nil)

// OpenFileStore opens or initializes a durable JSON-backed directory store at path.
func OpenFileStore(path string) (*FileStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("directory: empty store path")
	}
	cleanPath := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o755); err != nil {
		return nil, fmt.Errorf("directory: create parent dir: %w", err)
	}

	s := &FileStore{
		path:    cleanPath,
		muds:    make(map[string]MUDRecord),
		clips:   make(map[string]ClipRecord),
		deleted: make(map[string]MUDRecord),
	}

	data, err := os.ReadFile(cleanPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("directory: read store: %w", err)
	}
	if len(data) == 0 {
		return s, nil
	}

	var snap fileSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("directory: decode store: %w", err)
	}
	for k, v := range snap.MUDs {
		v = cloneMUD(v)
		// Records written before the lifecycle existed carry no status; they
		// load as pending and must be reviewed before they are public again.
		// Their creation time is backfilled from the last update so the review
		// queue can still order them.
		v.Status = normalizeStatus(v.Status)
		if v.CreatedAt.IsZero() {
			v.CreatedAt = v.UpdatedAt
		}
		s.muds[k] = v
	}
	for k, v := range snap.Clips {
		s.clips[k] = v
	}
	return s, nil
}

// ListMUDs returns MUD records matching filter, sorted by Name asc, then Slug asc.
// Player counts never rank a listing (PUBLIC-OPENING §5: no votes or
// player-count ranking, and an MSSP count is a crawl fact, not activity).
// The public display order — verified games streaming now first, then
// recently streamed, then alphabetical — layers hub-observed live activity
// over this base order via RankForDisplay; the store alone cannot know what
// is live. Only listed records are returned unless filter.IncludeUnlisted
// is set.
func (s *FileStore) ListMUDs(filter MUDFilter) ([]MUDRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(filter.Query))
	out := make([]MUDRecord, 0, len(s.muds))
	for _, m := range s.muds {
		if !filter.IncludeUnlisted && !m.IsListed() {
			continue
		}
		if filter.VerifiedOnly && !m.Verified {
			continue
		}
		if filter.SupportsMUDcastOnly && !m.SupportsMUDcast {
			continue
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(m.Slug), q) &&
				!strings.Contains(strings.ToLower(m.Name), q) &&
				!strings.Contains(strings.ToLower(m.Domain), q) {
				continue
			}
		}
		out = append(out, cloneMUD(m))
	}

	sort.Slice(out, func(i, j int) bool {
		ni := strings.ToLower(out[i].Name)
		nj := strings.ToLower(out[j].Name)
		if ni != nj {
			return ni < nj
		}
		return out[i].Slug < out[j].Slug
	})
	return out, nil
}

// GetMUD looks up a single MUD record by slug.
func (s *FileStore) GetMUD(slug string) (MUDRecord, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.muds[strings.ToLower(strings.TrimSpace(slug))]
	if !ok {
		return MUDRecord{}, false, nil
	}
	return cloneMUD(rec), true, nil
}

// UpsertMUD creates or updates a MUD record and flushes atomically to disk.
// A slug stays bound to its domain (including none) and a domain owns one slug;
// transferring either requires an explicit DeleteMUD first.
//
// A write built from an older snapshot (PolicyCheckedAt behind the stored
// record, or a legacy caller-supplied UpdatedAt behind it) may only move
// crawl fields forward: its policy and identity fields are discarded, so a
// slow MSSP crawl that snapshotted a listing before a re-verification
// cannot revert StopStreams, MinDelaySec, or ClientStreamsDisabled.
// Crawl fields (MSSP, PlayersOnline, LastCrawled) never move backward.
//
// The lifecycle is never written by this path: a new record is filed as
// pending whatever status the caller supplied, and an existing record keeps
// its status, reviewer and creation time across every refresh. Only
// ReviewMUD changes them.
func (s *FileStore) UpsertMUD(rec MUDRecord) error {
	slug := strings.ToLower(strings.TrimSpace(rec.Slug))
	if slug == "" {
		return errors.New("directory: mud slug is required")
	}
	rec.Slug = slug
	suppliedUpdatedAt := !rec.UpdatedAt.IsZero()
	if !suppliedUpdatedAt {
		rec.UpdatedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed := s.muds[slug]
	domain := domainKey(rec.Domain)
	if existed && domainKey(prev.Domain) != domain {
		return ErrSlugOwned
	}
	if domain != "" && !existed {
		for _, other := range s.muds {
			if domainKey(other.Domain) == domain {
				return ErrDomainBound
			}
		}
	}

	if existed {
		// Operator-owned fields: carry the stored values, whatever the caller sent.
		rec.Status, rec.ReviewedBy, rec.ReviewedAt = normalizeStatus(prev.Status), prev.ReviewedBy, prev.ReviewedAt
		rec.CreatedAt = prev.CreatedAt
		// Hub-observed activity and declaration freshness are store-owned
		// too: a caller snapshot predating a recorded broadcast or a failed
		// check must neither rewind the activity time nor clear the review
		// flag. Only RecordBroadcast / RecordDeclarationResult move them.
		rec.LastBroadcastAt = prev.LastBroadcastAt
		rec.DeclarationCheckedAt, rec.DeclarationFailures, rec.DeclarationNeedsReview =
			prev.DeclarationCheckedAt, prev.DeclarationFailures, prev.DeclarationNeedsReview
		stalePolicy := !prev.PolicyCheckedAt.IsZero() && rec.PolicyCheckedAt.Before(prev.PolicyCheckedAt)
		staleLegacy := prev.PolicyCheckedAt.IsZero() && rec.PolicyCheckedAt.IsZero() &&
			suppliedUpdatedAt && rec.UpdatedAt.Before(prev.UpdatedAt)
		if stalePolicy || staleLegacy {
			merged := mergeCrawlFields(cloneMUD(prev), rec)
			if mudRecordsEqual(merged, prev) {
				return nil
			}
			return s.storeLocked(slug, merged, prev, true)
		}
		// Fresh policy write: still never move crawl fields backward.
		rec = mergeCrawlFields(rec, prev)
		if rec.UpdatedAt.Before(prev.UpdatedAt) {
			rec.UpdatedAt = prev.UpdatedAt
		}
	} else if tomb, deleted := s.deleted[slug]; deleted {
		// A crawl that snapshotted before DeleteMUD must not resurrect the
		// listing. A genuinely newer policy check clears the tombstone.
		// A write whose crawl is newer than the tombstone's but whose
		// policy check is not is a crawl write-back (the snapshot predates
		// the deletion, whatever policy it carries), so it is refused
		// even when its policy differs from the deleted record's.
		resurrects := !rec.PolicyCheckedAt.After(tomb.PolicyCheckedAt) &&
			rec.LastCrawled.After(tomb.LastCrawled)
		if resurrects {
			return ErrStaleUpdate
		}
		delete(s.deleted, slug)
	}
	if !existed {
		// A submission cannot list itself, whatever status it carries.
		rec.Status, rec.ReviewedBy, rec.ReviewedAt = StatusPending, "", time.Time{}
		rec.CreatedAt = rec.UpdatedAt
	}
	return s.storeLocked(slug, cloneMUD(rec), prev, existed)
}

// sanitizeReviewer keeps one line of at most 64 runes: control characters
// (including the C1 range) become spaces and whitespace is collapsed. It
// defaults to "operator". It is the identity recorded with a review, not a
// credential, and is logged by the operator socket.
func sanitizeReviewer(reviewer string) string {
	reviewer = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return ' '
		}
		return r
	}, reviewer)
	reviewer = strings.Join(strings.Fields(reviewer), " ")
	if utf8.RuneCountInString(reviewer) > 64 {
		reviewer = string([]rune(reviewer)[:64])
	}
	if reviewer == "" {
		return "operator"
	}
	return reviewer
}

// ReviewMUD sets the lifecycle of the record owning slug to status (only
// StatusListed or StatusHidden) and records who decided and when, flushing
// atomically. Identity, ownership, policy and crawl fields are returned and
// stored exactly as they were: hiding a MUD removes it from public surfaces
// and keeps binding its streams, so the same domain cannot be re-listed
// anonymously and its policy keeps applying. UpdatedAt is left alone (the
// stale-write logic reads it); ReviewedAt carries the decision time.
func (s *FileStore) ReviewMUD(slug, status, reviewer string, at time.Time) (MUDRecord, error) {
	key := strings.ToLower(strings.TrimSpace(slug))
	if key == "" {
		return MUDRecord{}, ErrMUDNotFound
	}
	if status != StatusListed && status != StatusHidden {
		return MUDRecord{}, ErrInvalidStatus
	}
	reviewer = sanitizeReviewer(reviewer)
	if at.IsZero() {
		at = time.Now().UTC()
	}
	at = at.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, ok := s.muds[key]
	if !ok {
		return MUDRecord{}, ErrMUDNotFound
	}
	rec := cloneMUD(prev)
	rec.Status, rec.ReviewedBy, rec.ReviewedAt = status, reviewer, at
	// A human decision settles any freshness flag: the reviewer has looked
	// at this listing. The failure count and last check stay as history, so
	// a still-broken declaration re-flags on its next failure.
	rec.DeclarationNeedsReview = false
	if err := s.storeLocked(key, rec, prev, true); err != nil {
		return MUDRecord{}, err
	}
	return cloneMUD(rec), nil
}

// storeLocked replaces a listing and flushes, rolling back on flush error.
// Caller holds mu.
func (s *FileStore) storeLocked(slug string, rec, prev MUDRecord, existed bool) error {
	s.muds[slug] = rec
	if err := s.flushLocked(); err != nil {
		if existed {
			s.muds[slug] = prev
		} else {
			delete(s.muds, slug)
		}
		return err
	}
	return nil
}

// mergeCrawlFields copies crawl fields from src onto dst when src was
// crawled after dst, keeping dst's policy and identity fields.
func mergeCrawlFields(dst, src MUDRecord) MUDRecord {
	if src.LastCrawled.After(dst.LastCrawled) {
		dst.MSSP = src.MSSP
		dst.PlayersOnline = src.PlayersOnline
		dst.LastCrawled = src.LastCrawled
		if src.UpdatedAt.After(dst.UpdatedAt) {
			dst.UpdatedAt = src.UpdatedAt
		}
	}
	return dst
}

// UpdateMSSP atomically applies an MSSP crawl result to the current record:
// only MSSP, PlayersOnline, LastCrawled, and UpdatedAt change. A crawl
// older than the stored crawl is rejected with ErrStaleUpdate, and a
// missing or deleted slug is reported found=false without resurrecting it.
func (s *FileStore) UpdateMSSP(slug string, mssp map[string]string, crawledAt time.Time) (MUDRecord, bool, error) {
	key := strings.ToLower(strings.TrimSpace(slug))
	if key == "" {
		return MUDRecord{}, false, nil
	}
	if crawledAt.IsZero() {
		crawledAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, ok := s.muds[key]
	if !ok {
		return MUDRecord{}, false, nil
	}
	if !crawledAt.After(prev.LastCrawled) {
		return cloneMUD(prev), true, ErrStaleUpdate
	}
	merged := cloneMUD(prev)
	merged.MSSP = mssp
	merged.PlayersOnline = ParseMSSPPlayers(mssp)
	merged.LastCrawled = crawledAt
	if crawledAt.After(prev.UpdatedAt) {
		merged.UpdatedAt = crawledAt
	}
	if err := s.storeLocked(key, cloneMUD(merged), prev, true); err != nil {
		return MUDRecord{}, false, err
	}
	return merged, true, nil
}

// RecordBroadcast notes hub-observed published activity for slug. The hub
// calls it only for verified_mud streams that have actually published
// frames, with a hub-clock time; the store itself cannot verify provenance,
// so callers must not pass producer-supplied times or claims. A missing
// slug is reported found=false without creating a record: broadcast
// activity alone must never file a listing. LastBroadcastAt never moves
// backward, and nothing else changes — in particular Status is untouched.
func (s *FileStore) RecordBroadcast(slug string, at time.Time) (MUDRecord, bool, error) {
	key := strings.ToLower(strings.TrimSpace(slug))
	if key == "" {
		return MUDRecord{}, false, nil
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	at = at.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, ok := s.muds[key]
	if !ok {
		return MUDRecord{}, false, nil
	}
	if !at.After(prev.LastBroadcastAt) {
		return cloneMUD(prev), true, nil
	}
	rec := cloneMUD(prev)
	rec.LastBroadcastAt = at
	if err := s.storeLocked(key, rec, prev, true); err != nil {
		return MUDRecord{}, false, err
	}
	return cloneMUD(rec), true, nil
}

// RecordDeclarationResult stores one daily declaration check outcome for
// slug. Success resets the consecutive-failure count and clears the review
// flag; failure increments the count and, at DeclarationFailureLimit,
// flags the listing for human review. Only the three declaration fields
// change: a failed poll makes the declaration fact stale, it cannot relax
// policy, hide the listing or revoke its slug (PUBLIC-OPENING §3–4), and a
// missing slug is reported found=false without creating a record.
func (s *FileStore) RecordDeclarationResult(slug string, ok bool, at time.Time) (MUDRecord, bool, error) {
	key := strings.ToLower(strings.TrimSpace(slug))
	if key == "" {
		return MUDRecord{}, false, nil
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	at = at.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, exists := s.muds[key]
	if !exists {
		return MUDRecord{}, false, nil
	}
	// A result stamped before the stored check is stale (a slow sweep
	// finishing after a newer check landed): it must neither move
	// DeclarationCheckedAt backward nor touch the failure count or flag.
	// Equal stamps still apply, so back-to-back results in one tick count.
	if !prev.DeclarationCheckedAt.IsZero() && at.Before(prev.DeclarationCheckedAt) {
		return cloneMUD(prev), true, nil
	}
	rec := cloneMUD(prev)
	rec.DeclarationCheckedAt = at
	if ok {
		rec.DeclarationFailures = 0
		rec.DeclarationNeedsReview = false
	} else {
		rec.DeclarationFailures++
		if rec.DeclarationFailures >= DeclarationFailureLimit {
			rec.DeclarationNeedsReview = true
		}
	}
	if err := s.storeLocked(key, rec, prev, true); err != nil {
		return MUDRecord{}, false, err
	}
	return cloneMUD(rec), true, nil
}

func mudRecordsEqual(a, b MUDRecord) bool {
	return a.Slug == b.Slug && a.Domain == b.Domain && a.Name == b.Name &&
		a.PlayURL == b.PlayURL && a.LiveURL == b.LiveURL && a.TelnetTLS == b.TelnetTLS &&
		a.Telnet == b.Telnet && a.MudletPackage == b.MudletPackage &&
		a.Verified == b.Verified && a.SupportsMUDcast == b.SupportsMUDcast &&
		a.MinDelaySec == b.MinDelaySec && a.ClientStreamsDisabled == b.ClientStreamsDisabled &&
		a.PolicyCheckedAt.Equal(b.PolicyCheckedAt) && a.LastCrawled.Equal(b.LastCrawled) &&
		a.LastBroadcastAt.Equal(b.LastBroadcastAt) &&
		a.DeclarationCheckedAt.Equal(b.DeclarationCheckedAt) &&
		a.DeclarationFailures == b.DeclarationFailures &&
		a.DeclarationNeedsReview == b.DeclarationNeedsReview &&
		a.PlayersOnline == b.PlayersOnline && a.UpdatedAt.Equal(b.UpdatedAt) &&
		slicesEqual(a.StopStreams, b.StopStreams) && mapsEqual(a.MSSP, b.MSSP)
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

// DeleteMUD permanently removes a MUD record by slug and flushes atomically
// to disk, returning the removed record or ErrMUDNotFound. On flush failure
// both the listing and its prior tombstone are restored so a failed delete
// changes nothing in memory or on disk.
//
// Reversible operator removal from public surfaces is
// ReviewMUD(…, StatusHidden, …), which keeps slug ownership and policy in
// force. DeleteMUD is the separate deliberate permanent deletion reached
// through the hub's operator-only controls.
func (s *FileStore) DeleteMUD(slug string) (MUDRecord, error) {
	key := strings.ToLower(strings.TrimSpace(slug))
	if key == "" {
		return MUDRecord{}, ErrMUDNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed := s.muds[key]
	if !existed {
		return MUDRecord{}, ErrMUDNotFound
	}
	prevTomb, hadTomb := s.deleted[key]
	delete(s.muds, key)
	if s.deleted == nil {
		s.deleted = make(map[string]MUDRecord)
	}
	s.deleted[key] = cloneMUD(prev)
	if err := s.flushLocked(); err != nil {
		s.muds[key] = prev
		if hadTomb {
			s.deleted[key] = prevTomb
		} else {
			delete(s.deleted, key)
		}
		return MUDRecord{}, err
	}
	return cloneMUD(prev), nil
}

// SaveClip creates or updates a clip record and flushes atomically to disk.
func (s *FileStore) SaveClip(rec ClipRecord) error {
	id := strings.TrimSpace(rec.ClipID)
	if id == "" {
		return errors.New("directory: clip_id is required")
	}
	rec.ClipID = id
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed := s.clips[id]
	s.clips[id] = rec
	if err := s.flushLocked(); err != nil {
		if existed {
			s.clips[id] = prev
		} else {
			delete(s.clips, id)
		}
		return err
	}
	return nil
}

// ListClips returns clips optionally filtered by MUD slug, ordered newest-first.
// When limit > 0, at most limit clips are returned. Unlisted clips are never
// returned: the public clip list is a discovery surface, and an unlisted clip is
// reachable only through its own link (GetClip still serves it by id).
func (s *FileStore) ListClips(mud string, limit int) ([]ClipRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	mudFilter := strings.ToLower(strings.TrimSpace(mud))
	out := make([]ClipRecord, 0, len(s.clips))
	for _, c := range s.clips {
		if c.Unlisted {
			continue
		}
		if mudFilter != "" && !strings.EqualFold(c.MUD, mudFilter) {
			continue
		}
		out = append(out, c)
	}

	sortClipsNewestFirst(out)

	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ListAllClips returns every clip record, unlisted included, newest first. It
// exists for storage accounting — retention, budgets and the operator socket —
// so an unlisted clip is bounded and swept exactly like a public one. It is not
// a public listing; nothing that serves an unauthenticated caller may return
// its result unfiltered.
func (s *FileStore) ListAllClips() ([]ClipRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]ClipRecord, 0, len(s.clips))
	for _, c := range s.clips {
		out = append(out, c)
	}
	sortClipsNewestFirst(out)
	return out, nil
}

// sortClipsNewestFirst orders clips by creation time, then id, in place.
func sortClipsNewestFirst(out []ClipRecord) {
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ClipID < out[j].ClipID
	})
}

// GetClip looks up a single clip record by ClipID.
func (s *FileStore) GetClip(id string) (ClipRecord, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.clips[strings.TrimSpace(id)]
	if !ok {
		return ClipRecord{}, false, nil
	}
	return rec, true, nil
}

// DeleteClip removes a clip record by ClipID and flushes atomically to disk.
func (s *FileStore) DeleteClip(id string) error {
	key := strings.TrimSpace(id)
	if key == "" {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed := s.clips[key]
	if !existed {
		return nil
	}
	delete(s.clips, key)
	if err := s.flushLocked(); err != nil {
		s.clips[key] = prev
		return err
	}
	return nil
}

func (s *FileStore) flushLocked() error {
	snap := fileSnapshot{
		Version: 1,
		MUDs:    s.muds,
		Clips:   s.clips,
	}
	encoded, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("directory: encode snapshot: %w", err)
	}
	encoded = append(encoded, '\n')

	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, ".directory-*.tmp")
	if err != nil {
		return fmt.Errorf("directory: create temp file: %w", err)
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
		return fmt.Errorf("directory: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("directory: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("directory: close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return fmt.Errorf("directory: rename temp file: %w", err)
	}
	cleanup = false
	return nil
}

func domainKey(d string) string {
	if c, err := attest.CanonicalDomain(d); err == nil {
		return c
	}
	return strings.ToLower(strings.TrimSpace(d))
}

func cloneMUD(m MUDRecord) MUDRecord {
	m.StopStreams = append([]string(nil), m.StopStreams...)
	if m.MSSP != nil {
		m.MSSP = maps.Clone(m.MSSP)
	}
	return m
}
