package hub

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// ErrClipNotFound is returned by DeleteSavedClip when neither a directory
// record nor any on-disk media exists for the requested clip id.
var ErrClipNotFound = errors.New("hub: clip not found")

// clipLimits bounds persistent clip storage. Values come from the
// environment so operators can tune them without a rebuild; defaults are
// chosen to keep a small VPS comfortably inside its disk and memory budget.
type clipLimits struct {
	// maxCount is the maximum number of saved clips retained (oldest evicted).
	maxCount int
	// maxBytes is the aggregate on-disk byte budget for saved .mcast media.
	maxBytes int64
	// ttl is the maximum age of a saved clip before it is evicted (0 disables).
	ttl time.Duration
	// minFree is the free disk space that must remain after writing a clip.
	minFree int64
	// noVODWindow caps saved clips to this trailing window when the stream's
	// retention policy allows clips but disallows full VOD retention.
	noVODWindow time.Duration
}

// Default persistent clip storage bounds.
const (
	defaultMaxClipCount    = 500
	defaultMaxClipBytes    = int64(1) << 30 // 1 GiB aggregate
	defaultClipTTL         = 30 * 24 * time.Hour
	defaultClipMinFree     = int64(64) << 20 // 64 MiB must remain free
	defaultNoVODClipWindow = 60 * time.Second

	// maxClipFileBytes rejects absurd single-clip payloads. Published scrollback
	// is already capped at MaxPublishedBytes, so this only guards against a
	// future regression turning clip export into an unbounded disk write.
	maxClipFileBytes = int64(48) << 20 // 48 MiB
)

// clipAvailableBytes reports free bytes on the filesystem holding dir.
// It is a variable so tests can simulate low-disk conditions.
var clipAvailableBytes = availableDiskBytes

func currentClipLimits() clipLimits {
	l := clipLimits{
		maxCount:    defaultMaxClipCount,
		maxBytes:    defaultMaxClipBytes,
		ttl:         defaultClipTTL,
		minFree:     defaultClipMinFree,
		noVODWindow: defaultNoVODClipWindow,
	}
	if v, ok := envInt64("MUDCAST_CLIP_MAX_COUNT"); ok && v >= 0 {
		l.maxCount = int(v)
	}
	if v, ok := envInt64("MUDCAST_CLIP_MAX_BYTES"); ok && v >= 0 {
		l.maxBytes = v
	}
	if v, ok := envInt64("MUDCAST_CLIP_TTL_HOURS"); ok && v >= 0 {
		l.ttl = time.Duration(v) * time.Hour
	}
	if v, ok := envInt64("MUDCAST_CLIP_MIN_FREE_BYTES"); ok && v >= 0 {
		l.minFree = v
	}
	if v, ok := envInt64("MUDCAST_CLIP_NO_VOD_WINDOW_SEC"); ok && v > 0 {
		l.noVODWindow = time.Duration(v) * time.Second
	}
	return l
}

func envInt64(name string) (int64, bool) {
	raw := os.Getenv(name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// clipMediaPath resolves the on-disk .mcast path for a clip record. The
// recorded FilePath is trusted only when it lives directly inside clipsDir;
// otherwise the canonical derived path is used.
func (h *Hub) clipMediaPath(rec directory.ClipRecord) string {
	derived := filepath.Join(h.clipsDir, rec.ClipID+".mcast")
	if rec.FilePath == "" {
		return derived
	}
	clean := filepath.Clean(rec.FilePath)
	if filepath.Dir(clean) == filepath.Clean(h.clipsDir) && filepath.Base(clean) == rec.ClipID+".mcast" {
		return clean
	}
	return derived
}

// clipPNGCachePath returns the on-disk cached PNG preview path for a clip id.
// The caller must have validated id with isValidClipID.
func (h *Hub) clipPNGCachePath(id string) string {
	return filepath.Join(h.clipsDir, id+".card.png")
}

// DeleteSavedClip removes a saved clip for local operator takedown: the
// directory record, the .mcast media file and any cached PNG preview.
// Deletion is idempotent for partially removed clips; ErrClipNotFound is
// returned only when nothing at all existed for id.
func (h *Hub) DeleteSavedClip(id string) error {
	if !isValidClipID(id) || h.directory == nil || h.clipsDir == "" {
		return ErrClipNotFound
	}

	rec, found, err := h.directory.GetClip(id)
	if err != nil {
		return err
	}

	removed := false
	media := filepath.Join(h.clipsDir, id+".mcast")
	if found {
		media = h.clipMediaPath(rec)
	}
	if err := os.Remove(media); err == nil {
		removed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Best-effort removal of the cached PNG preview; a render racing the
	// delete re-validates the .mcast before writing, so no stale preview
	// survives for a clip whose media is gone.
	if err := os.Remove(h.clipPNGCachePath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if err := h.directory.DeleteClip(id); err != nil {
		return err
	}
	if !found && !removed {
		return ErrClipNotFound
	}
	return nil
}

// enforceClipLimits evicts expired clips first, then oldest clips until both
// the count and aggregate-byte budgets are satisfied. Failures are
// best-effort: a failing eviction never blocks new consenting saves, the
// low-disk guard in handleCreateClip provides the hard backstop.
//
// The inventory this runs over is every clip on disk, unlisted included: an
// unlisted clip takes the same bytes as a public one, so it is swept at the
// same TTL and counts against the same budgets, whatever the public list
// shows. Nothing here may name an unlisted clip in a log line — its id is the
// capability its link carries — so evictions are reported as counts, and a
// failed deletion of an unlisted clip is logged without its id.
func (h *Hub) enforceClipLimits() {
	if h.directory == nil || h.clipsDir == "" {
		return
	}
	limits := currentClipLimits()
	clips, err := h.directory.ListAllClips() // newest-first, unlisted included
	if err != nil {
		return
	}

	now := h.nowFn().UTC()
	type keptEntry struct {
		rec  directory.ClipRecord
		size int64
	}
	kept := make([]keptEntry, 0, len(clips))
	var totalBytes int64
	type eviction struct {
		rec    directory.ClipRecord
		reason string // "expired" or "over budget"
	}
	var evict []eviction

	for _, rec := range clips {
		if h.clipRecordExpired(rec, limits.ttl) {
			evict = append(evict, eviction{rec, "expired"})
			continue
		}
		// The cached PNG preview counts against the byte budget too.
		var size int64
		for _, path := range []string{h.clipMediaPath(rec), h.clipPNGCachePath(rec.ClipID)} {
			if st, err := os.Stat(path); err == nil {
				size += st.Size()
			}
		}
		kept = append(kept, keptEntry{rec: rec, size: size})
		totalBytes += size
	}

	// kept is newest-first; evict from the tail (oldest) first.
	evictOldest := func() {
		last := kept[len(kept)-1]
		kept = kept[:len(kept)-1]
		totalBytes -= last.size
		evict = append(evict, eviction{last.rec, "over budget"})
	}
	for limits.maxCount >= 0 && len(kept) > limits.maxCount {
		evictOldest()
	}
	for totalBytes > limits.maxBytes && len(kept) > 0 {
		evictOldest()
	}

	for _, e := range evict {
		id := e.rec.ClipID
		if err := h.DeleteSavedClip(id); err != nil && !errors.Is(err, ErrClipNotFound) {
			if e.rec.Unlisted {
				// Never the id: it is the link. Not even in the operator's log — and
				// the OS error carries the path, which names it, so only the reason.
				log.Printf("clips: retention could not delete an unlisted clip: %v", pathFreeError(err))
			} else {
				log.Printf("clips: retention could not delete %s: %v", id, err)
			}
		}
	}
	if len(evict) > 0 {
		expired := 0
		for _, e := range evict {
			if e.reason == "expired" {
				expired++
			}
		}
		// Counts only, and no visibility breakdown: the journal can reach
		// wider readers than the data directory, and "N of them unlisted" would
		// still say that unlisted clips existed. Storage is observable without
		// it — the private metrics count every file under clips/.
		log.Printf("clips: retention evicted %d clip(s): %d expired, %d over the count or byte budget",
			len(evict), expired, len(evict)-expired)
	}
	h.removeOrphanedClipFiles(now, limits.ttl)
}

// clipFileName matches only files this hub generates, so the orphan sweep never
// touches anything else an operator keeps in the clips directory.
var clipFileName = regexp.MustCompile(`^([0-9a-f]{12})\.(?:mcast|card\.png)$`)

// staleClipTempAge is far longer than any in-progress atomic write.
const staleClipTempAge = time.Hour

// removeOrphanedClipFiles reclaims files no directory record refers to (crash
// between write and save, or a partial delete), which budgets cannot see.
// Media and previews are only removed once older than ttl, so losing the
// directory file does not immediately destroy every clip.
func (h *Hub) removeOrphanedClipFiles(now time.Time, ttl time.Duration) {
	entries, err := os.ReadDir(h.clipsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		maxAge := ttl
		if strings.HasPrefix(name, ".clip-") && strings.HasSuffix(name, ".tmp") {
			maxAge = staleClipTempAge
		} else {
			m := clipFileName.FindStringSubmatch(name)
			if m == nil || ttl <= 0 {
				continue
			}
			if _, found, err := h.directory.GetClip(m[1]); err != nil || found {
				continue
			}
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if err := os.Remove(filepath.Join(h.clipsDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			// An orphan has no record to say whether it was unlisted; on this
			// failure path only, read the header so the id (the link) is named
			// for a public clip and withheld for an unlisted one.
			if clipFileSaysUnlisted(filepath.Join(h.clipsDir, name)) {
				log.Printf("clips: retention could not delete an unlisted orphan clip file: %v", pathFreeError(err))
			} else {
				log.Printf("clips: retention could not delete orphan %s: %v", name, err)
			}
		}
	}
}

// pathFreeError reduces an OS error to its reason, without the path: a clip's
// path names its id, and an unlisted clip's id is the capability its link
// carries, so it must not reach the journal even inside an error message.
func pathFreeError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}

// clipFileSaysUnlisted reports whether a .mcast file's header line carries
// visibility "unlisted". Unreadable or malformed input reads as not unlisted.
func clipFileSaysUnlisted(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	line, err := bufio.NewReaderSize(f, 64*1024).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return false
	}
	var header struct {
		Visibility string `json:"visibility"`
	}
	if json.Unmarshal(line, &header) != nil {
		return false
	}
	return header.Visibility == mudcast.VisibilityUnlisted
}

func (h *Hub) clipRecordExpired(rec directory.ClipRecord, ttl time.Duration) bool {
	return ttl > 0 && !rec.CreatedAt.IsZero() && h.nowFn().UTC().Sub(rec.CreatedAt) > ttl
}

// clipExpired enforces the TTL on reads, so an expired clip is not served while
// it waits for the next periodic sweep.
func (h *Hub) clipExpired(id string) bool {
	if h.directory == nil {
		return false
	}
	rec, found, err := h.directory.GetClip(id)
	return err == nil && found && h.clipRecordExpired(rec, currentClipLimits().ttl)
}

// SweepClips applies retention even when no one creates another clip.
func (h *Hub) SweepClips() {
	h.clipWriteMu.Lock()
	defer h.clipWriteMu.Unlock()
	h.enforceClipLimits()
}

// trimFramesToRecentWindow keeps only the trailing frames whose cumulative
// DtMS fits inside window, clamping the boundary frame's DtMS so the total
// duration never exceeds the window. Frame order and seq are never changed.
// The input slice is modified in place and a sub-slice is returned.
func trimFramesToRecentWindow(frames []mudcast.Frame, window time.Duration) []mudcast.Frame {
	if window <= 0 || len(frames) == 0 {
		return frames
	}
	budget := window.Milliseconds()
	var total int64
	for i := len(frames) - 1; i >= 0; i-- {
		d := frames[i].DtMS
		if d < 0 {
			d = 0
		}
		if total+d > budget {
			if rem := budget - total; rem > 0 {
				frames[i].DtMS = rem
				return frames[i:]
			}
			return frames[i+1:]
		}
		total += d
	}
	return frames
}

func clipDurationMS(frames []mudcast.Frame) int64 {
	var total int64
	for _, f := range frames {
		if f.DtMS > 0 {
			total += f.DtMS
		}
	}
	return total
}
