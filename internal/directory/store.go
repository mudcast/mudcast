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
)

// MUDRecord describes a MUD listed in the MUDcast directory.
type MUDRecord struct {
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
	UpdatedAt       time.Time         `json:"updated_at"`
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
		path:  cleanPath,
		muds:  make(map[string]MUDRecord),
		clips: make(map[string]ClipRecord),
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
func (s *FileStore) UpsertMUD(rec MUDRecord) error {
	slug := strings.ToLower(strings.TrimSpace(rec.Slug))
	if slug == "" {
		return errors.New("directory: mud slug is required")
	}
	rec.Slug = slug
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed := s.muds[slug]
	s.muds[slug] = cloneMUD(rec)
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
	if err := s.flushLocked(); err != nil {
		s.muds[key] = prev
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

func cloneMUD(m MUDRecord) MUDRecord {
	if m.MSSP != nil {
		m.MSSP = maps.Clone(m.MSSP)
	}
	return m
}
