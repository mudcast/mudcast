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

	"github.com/mudcast/mudcast/internal/attest"
)

var (
	// ErrSlugOwned reports an upsert that would move a listing to another domain.
	ErrSlugOwned = errors.New("directory: mud slug belongs to another domain")
	// ErrDomainBound reports a domain that already owns a different slug.
	ErrDomainBound = errors.New("directory: domain already owns another mud slug")
	// ErrStaleUpdate reports a write built from a snapshot older than the
	// stored record. Policy fields from such a write are never applied.
	ErrStaleUpdate = errors.New("directory: stale record update")
)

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
	UpdatedAt       time.Time `json:"updated_at"`

	// ClientStreamsDisabled is stored negatively so older records stay permissive.
	ClientStreamsDisabled bool `json:"client_streams_disabled,omitempty"`
}

// ClipRecord describes a saved .mcast clip in the directory.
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
}

// MUDFilter narrows ListMUDs results.
type MUDFilter struct {
	VerifiedOnly        bool
	SupportsMUDcastOnly bool
	Query               string
}

// Store is the persistence contract for MUD directory entries and clips.
type Store interface {
	ListMUDs(filter MUDFilter) ([]MUDRecord, error)
	GetMUD(slug string) (MUDRecord, bool, error)
	UpsertMUD(rec MUDRecord) error
	// UpdateMSSP applies one crawl result to the current record. It never
	// touches policy or identity fields and never resurrects a listing.
	UpdateMSSP(slug string, mssp map[string]string, crawledAt time.Time) (MUDRecord, bool, error)
	DeleteMUD(slug string) error

	SaveClip(rec ClipRecord) error
	ListClips(mud string, limit int) ([]ClipRecord, error)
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
	// deleted holds in-memory tombstones of removed listings so a slow
	// MSSP crawl finishing after DeleteMUD cannot resurrect them. Not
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
		s.muds[k] = cloneMUD(v)
	}
	for k, v := range snap.Clips {
		s.clips[k] = v
	}
	return s, nil
}

// ListMUDs returns MUD records matching filter, sorted by PlayersOnline desc, Name asc, Slug asc.
func (s *FileStore) ListMUDs(filter MUDFilter) ([]MUDRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(filter.Query))
	out := make([]MUDRecord, 0, len(s.muds))
	for _, m := range s.muds {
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
		if out[i].PlayersOnline != out[j].PlayersOnline {
			return out[i].PlayersOnline > out[j].PlayersOnline
		}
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
		resurrects := !rec.PolicyCheckedAt.After(tomb.PolicyCheckedAt) &&
			samePolicyFields(rec, tomb) && rec.LastCrawled.After(tomb.LastCrawled)
		if resurrects {
			return ErrStaleUpdate
		}
		delete(s.deleted, slug)
	}
	return s.storeLocked(slug, cloneMUD(rec), prev, existed)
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

func mudRecordsEqual(a, b MUDRecord) bool {
	return a.Slug == b.Slug && a.Domain == b.Domain && a.Name == b.Name &&
		a.PlayURL == b.PlayURL && a.LiveURL == b.LiveURL && a.TelnetTLS == b.TelnetTLS &&
		a.Telnet == b.Telnet && a.MudletPackage == b.MudletPackage &&
		a.Verified == b.Verified && a.SupportsMUDcast == b.SupportsMUDcast &&
		a.MinDelaySec == b.MinDelaySec && a.ClientStreamsDisabled == b.ClientStreamsDisabled &&
		a.PolicyCheckedAt.Equal(b.PolicyCheckedAt) && a.LastCrawled.Equal(b.LastCrawled) &&
		a.PlayersOnline == b.PlayersOnline && a.UpdatedAt.Equal(b.UpdatedAt) &&
		slicesEqual(a.StopStreams, b.StopStreams) && mapsEqual(a.MSSP, b.MSSP)
}

// samePolicyFields compares identity and policy fields only (not crawl
// fields or timestamps), for tombstone resurrection detection.
func samePolicyFields(a, b MUDRecord) bool {
	return a.Slug == b.Slug && a.Domain == b.Domain && a.Name == b.Name &&
		a.PlayURL == b.PlayURL && a.LiveURL == b.LiveURL && a.TelnetTLS == b.TelnetTLS &&
		a.Telnet == b.Telnet && a.MudletPackage == b.MudletPackage &&
		a.Verified == b.Verified && a.SupportsMUDcast == b.SupportsMUDcast &&
		a.MinDelaySec == b.MinDelaySec && a.ClientStreamsDisabled == b.ClientStreamsDisabled &&
		slicesEqual(a.StopStreams, b.StopStreams)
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

// DeleteMUD removes a MUD record by slug and flushes atomically to disk.
func (s *FileStore) DeleteMUD(slug string) error {
	key := strings.ToLower(strings.TrimSpace(slug))
	if key == "" {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed := s.muds[key]
	if !existed {
		return nil
	}
	delete(s.muds, key)
	if s.deleted == nil {
		s.deleted = make(map[string]MUDRecord)
	}
	s.deleted[key] = cloneMUD(prev)
	if err := s.flushLocked(); err != nil {
		s.muds[key] = prev
		delete(s.deleted, key)
		return err
	}
	return nil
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
// When limit > 0, at most limit clips are returned.
func (s *FileStore) ListClips(mud string, limit int) ([]ClipRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	mudFilter := strings.ToLower(strings.TrimSpace(mud))
	out := make([]ClipRecord, 0, len(s.clips))
	for _, c := range s.clips {
		if mudFilter != "" && !strings.EqualFold(c.MUD, mudFilter) {
			continue
		}
		out = append(out, c)
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ClipID < out[j].ClipID
	})

	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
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
