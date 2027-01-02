package hub

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

var errClipBlackout = errors.New("hub: clips withdrawn during blackout")

const (
	defaultClipsLimit = 50
	maxClipsLimit     = 200
	maxClipTitleLen   = 200
	maxClipIDLen      = 64
	svgCardLines      = 10
	svgCardLineCols   = 86
)

func (h *Hub) handleListClips(w http.ResponseWriter, r *http.Request) {
	// Clip lists change with every save, expiry sweep and operator takedown.
	w.Header().Set("Cache-Control", "no-store")
	if h.directory == nil {
		writeJSON(w, http.StatusOK, []directory.ClipRecord{})
		return
	}

	q := r.URL.Query()
	mud := strings.TrimSpace(q.Get("mud"))
	limit := defaultClipsLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > maxClipsLimit {
		limit = maxClipsLimit
	}

	list, err := h.directory.ListClips(mud, limit)
	if err != nil {
		writeClipInternalError(w, "clips_error", err)
		return
	}
	live := make([]directory.ClipRecord, 0, len(list))
	ttl := currentClipLimits().ttl
	for _, rec := range list {
		// The store already holds unlisted clips back; a store that does not
		// must not let one reach the public list either.
		if rec.Unlisted || h.clipRecordExpired(rec, ttl) {
			continue
		}
		rec.FilePath = ""
		live = append(live, rec)
	}
	writeJSON(w, http.StatusOK, live)
}

// writeClipInternalError logs the detail locally; OS errors carry server
// filesystem paths that must not reach public clients.
func writeClipInternalError(w http.ResponseWriter, code string, err error) {
	log.Printf("clips: %s: %v", code, err)
	writeJSONError(w, http.StatusInternalServerError, code, "internal clip error", true)
}

// streamBlackedOut reports whether the stream is currently under blackout, and
// its directory slug for webhook filtering.
func (h *Hub) streamBlackedOut(streamID string) (bool, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.streams[streamID]
	if !ok {
		return false, ""
	}
	return s.mask == mudcast.MaskBlackout, s.meta.Slug
}

// streamForClip returns the broadcast currently registered as streamID.
func (h *Hub) streamForClip(streamID string) *stream {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.streams[streamID]
}

// clipWithdrawn reports why a clip taken from origin may no longer be saved or
// announced, or nil. A broadcast that ended normally stays permitted after it is
// evicted; one stopped or replaced while still running does not.
func (h *Hub) clipWithdrawn(streamID string, origin *stream) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if origin == nil {
		return ErrStreamNotFound
	}
	if !origin.meta.Retention.AllowClips {
		return ErrClipsDisabled
	}
	if origin.mask == mudcast.MaskBlackout {
		return errClipBlackout
	}
	if h.streams[streamID] != origin && origin.state != StateEnded {
		return ErrStreamNotFound
	}
	return nil
}

// webhookBaseURL returns the base URL safe to announce to third parties. The
// request Host header is client-controlled, so without a configured public URL
// only loopback hosts are trusted and links are otherwise relative.
func (h *Hub) webhookBaseURL(r *http.Request) string {
	if h.publicBaseURL != "" {
		return h.publicBaseURL
	}
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()) {
		return h.baseURLForRequest(r)
	}
	return ""
}

func (h *Hub) handleCreateClip(w http.ResponseWriter, r *http.Request) {
	if ok, retry := h.allowPairingRateRetry(r); !ok {
		writeRateLimitedError(w, "rate_limited", "too many clip requests", retry)
		return
	}
	if h.directory == nil || h.clipsDir == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "clips_unavailable", "clip storage is not configured", false)
		return
	}

	streamID := r.PathValue("id")
	if streamID == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_stream_id", "stream id is required", false)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPairingBodyBytes)
	defer r.Body.Close()

	var req struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSONError(w, http.StatusBadRequest, "bad_json", "invalid clip request JSON body", false)
		return
	}

	if !isSameOriginOrEmpty(r) {
		writeJSONError(w, 403, "origin_forbidden", "cross-origin clip write rejected", false)
		return
	}
	h.clipWriteMu.Lock()
	defer h.clipWriteMu.Unlock()
	origin := h.streamForClip(streamID) // captured before export to detect stop/replace
	header, frames, trimmed, err := h.exportWindow(streamID)
	// Checked after export: a panic landing in between must still refuse the save.
	// exportWindow has already hidden unknown/not-yet-public streams.
	if err == nil {
		if dark, _ := h.streamBlackedOut(streamID); dark {
			writeJSONError(w, http.StatusConflict, "blackout", "clips cannot be saved during blackout", true)
			return
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, ErrStreamNotFound):
			writeJSONError(w, http.StatusNotFound, "stream_not_found", err.Error(), false)
		case errors.Is(err, ErrClipsDisabled):
			writeJSONError(w, http.StatusForbidden, "clips_disabled", err.Error(), false)
		default:
			writeClipInternalError(w, "clip_error", err)
		}
		return
	}

	limits := currentClipLimits()

	if title := sanitizePairingText(req.Title, maxClipTitleLen); title != "" {
		header.Title = title
	}

	body, err := MarshalMcastNDJSON(header, frames)
	if err != nil {
		writeClipInternalError(w, "marshal_error", err)
		return
	}
	if len(frames) == 0 {
		writeJSONError(w, http.StatusConflict, "empty_clip", "no published frames in the permitted clip window", false)
		return
	}
	if limits.maxCount == 0 || int64(len(body)) > min(limits.maxBytes, maxClipFileBytes) {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "clip_too_large", "clip exceeds maximum storable size", false)
		return
	}

	// The directory must exist before the disk probe, or the first save skips it.
	if err := os.MkdirAll(h.clipsDir, 0o755); err != nil {
		writeClipInternalError(w, "clip_storage_error", err)
		return
	}

	// Low-disk guard: reclaim expired/overflow clips first, then refuse the
	// write when it would push the filesystem below the operator floor.
	if limits.minFree > 0 {
		need := int64(len(body)) + limits.minFree
		if avail, ok := clipAvailableBytes(h.clipsDir); ok && avail < need {
			h.enforceClipLimits()
			if avail, ok := clipAvailableBytes(h.clipsDir); ok && avail < need {
				writeJSONError(w, http.StatusInsufficientStorage, "clip_storage_full", "clip storage is full", true)
				return
			}
		}
	}

	clipID := randomHex(6) // 12 lowercase hex chars
	destPath := filepath.Join(h.clipsDir, clipID+".mcast")
	if err := writeFileAtomic(destPath, body); err != nil {
		writeClipInternalError(w, "clip_storage_error", err)
		return
	}

	rec := directory.ClipRecord{
		ClipID:          clipID,
		StreamID:        streamID,
		MUD:             header.MUD,
		Broadcaster:     header.Broadcaster,
		BroadcasterType: header.BroadcasterType,
		Character:       header.Character,
		Title:           header.Title,
		DurationMS:      clipDurationMS(frames),
		FrameCount:      len(frames),
		FilePath:        destPath,
		CreatedAt:       h.nowFn().UTC(),
		// An unlisted stream's clip is unlisted too: link-only, never on the
		// clip list, never announced.
		Unlisted: header.Visibility == mudcast.VisibilityUnlisted,
	}
	if err := h.directory.SaveClip(rec); err != nil {
		_ = os.Remove(destPath)
		writeClipInternalError(w, "clip_storage_error", err)
		return
	}

	// A panic, operator stop or consent revocation during the disk write
	// discards the clip before anyone is told about it.
	_, slug := h.streamBlackedOut(streamID)
	if reason := h.clipWithdrawn(streamID, origin); reason != nil {
		if err := h.DeleteSavedClip(clipID); err != nil {
			if rec.Unlisted {
				log.Printf("clips: discarding a withdrawn unlisted clip: %v", pathFreeError(err)) // never its id, not even via the path
			} else {
				log.Printf("clips: discarding withdrawn %s: %v", clipID, err)
			}
		}
		switch {
		case errors.Is(reason, errClipBlackout):
			writeJSONError(w, http.StatusConflict, "blackout", "clips cannot be saved during blackout", true)
		case errors.Is(reason, ErrClipsDisabled):
			writeJSONError(w, http.StatusForbidden, "clips_disabled", reason.Error(), false)
		default:
			writeJSONError(w, http.StatusNotFound, "stream_not_found", reason.Error(), false)
		}
		return
	}

	// Bounded storage: evict expired and oldest clips beyond the configured
	// count/byte budgets so public saves can never fill the disk.
	h.enforceClipLimits()
	if _, ok, err := h.directory.GetClip(clipID); err != nil || !ok {
		writeJSONError(w, http.StatusInsufficientStorage, "clip_storage_full", "unable to retain clip", true)
		return
	}
	if h.webhooks != nil && !rec.Unlisted {
		// clip.created announces a new public clip to third parties. An unlisted
		// clip is not announced: its link reaches only the people it is shared with.
		baseURL := h.webhookBaseURL(r)
		h.webhooks.emitClipCreated(
			func() bool {
				_, found, err := h.directory.GetClip(clipID)
				return err == nil && found && !h.clipExpired(clipID) && h.clipWithdrawn(streamID, origin) == nil
			},
			rec,
			header.MUDName,
			baseURL+"/clip/"+clipID,
			baseURL+"/v1/clips/"+clipID+"/card.png",
			rec.CreatedAt,
			slug,
		)
	}

	rec.FilePath = ""
	writeJSON(w, http.StatusCreated, map[string]any{
		"clip_id":      clipID,
		"clip_url":     "/clip/" + clipID,
		"mcast_url":    "/v1/clips/" + clipID + ".mcast",
		"card_url":     "/v1/clips/" + clipID + "/card.svg",
		"card_png_url": "/v1/clips/" + clipID + "/card.png",
		"trimmed":      trimmed,
		"visibility":   mudcast.NormalizeVisibility(header.Visibility),
		"record":       rec,
	})
}

func (h *Hub) handleGetClipMcast(w http.ResponseWriter, r *http.Request) {
	// A removed clip must disappear from shared caches at once, like the
	// listing that refers to it, and a 404 must not be held either. Only the
	// small preview cards are cacheable.
	w.Header().Set("Cache-Control", "no-store")
	if h.clipsDir == "" {
		writeJSONError(w, http.StatusNotFound, "clip_not_found", "clip not found", false)
		return
	}
	file := r.PathValue("file")
	if !strings.HasSuffix(file, ".mcast") {
		writeJSONError(w, http.StatusNotFound, "clip_not_found", "clip not found", false)
		return
	}
	id := strings.TrimSuffix(file, ".mcast")
	if !isValidClipID(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid_clip_id", "invalid clip id", false)
		return
	}

	if h.clipExpired(id) {
		writeJSONError(w, http.StatusNotFound, "clip_not_found", "clip not found", false)
		return
	}
	data, err := os.ReadFile(filepath.Join(h.clipsDir, id+".mcast"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSONError(w, http.StatusNotFound, "clip_not_found", "clip not found", false)
			return
		}
		writeClipInternalError(w, "clip_read_error", err)
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *Hub) handleGetClipCardSVG(w http.ResponseWriter, r *http.Request) {
	if h.clipsDir == "" {
		writeJSONError(w, http.StatusNotFound, "clip_not_found", "clip not found", false)
		return
	}
	id := r.PathValue("id")
	if !isValidClipID(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid_clip_id", "invalid clip id", false)
		return
	}

	if h.clipExpired(id) {
		writeJSONError(w, http.StatusNotFound, "clip_not_found", "clip not found", false)
		return
	}
	data, err := os.ReadFile(filepath.Join(h.clipsDir, id+".mcast"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSONError(w, http.StatusNotFound, "clip_not_found", "clip not found", false)
			return
		}
		writeClipInternalError(w, "clip_read_error", err)
		return
	}

	header, lines := parseMcastPreview(data, svgCardLines, svgCardLineCols)
	svg := renderClipCardSVG(header, lines)

	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, svg)
}

func (h *Hub) handleClipPage(w http.ResponseWriter, r *http.Request) {
	if h.clipsDir == "" {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	if !isValidClipID(id) || h.clipExpired(id) {
		http.NotFound(w, r)
		return
	}

	data, err := os.ReadFile(filepath.Join(h.clipsDir, id+".mcast"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	header, _ := parseMcastPreview(data, 1, svgCardLineCols)
	mudLabel := header.MUDName
	if mudLabel == "" {
		mudLabel = header.MUD
	}
	if mudLabel == "" {
		mudLabel = "MUDcast"
	}
	title := header.Title
	if title == "" {
		title = "Clip from " + mudLabel
	}
	broadcaster := header.Broadcaster
	if broadcaster == "" {
		broadcaster = "anonymous"
	}
	ogTitle := fmt.Sprintf("%s — %s | MUDcast", title, mudLabel)
	ogDesc := fmt.Sprintf("Watch %s broadcasting %s on MUDcast.", broadcaster, mudLabel)

	baseURL := h.baseURLForRequest(r)
	clipURL := baseURL + "/clip/" + id
	cardURL := baseURL + "/v1/clips/" + id + "/card.png"
	mcastURL := "/v1/clips/" + id + ".mcast"

	// The page is reached through the clip's own link, so an unlisted clip is
	// served here like any other; it says that it is not on the clip list, so a
	// viewer is never left looking for it there.
	visibilityNote := ""
	if header.Visibility == mudcast.VisibilityUnlisted {
		visibilityNote = `<p class="meta meta-visibility">Unlisted clip: it is not shown in Recent Clips. Anyone with this link can watch it.</p>`
	}

	page := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>%s</title>
  <meta property="og:type" content="website">
  <meta property="og:title" content="%s">
  <meta property="og:description" content="%s">
  <meta property="og:url" content="%s">
  <meta property="og:image" content="%s">
  <meta name="twitter:card" content="summary_large_image">
  <meta name="twitter:title" content="%s">
  <meta name="twitter:description" content="%s">
  <meta name="twitter:image" content="%s">
  <script>
    try {
      const saved = localStorage.getItem('mudcast-theme');
      if (['dark', 'light', 'high-contrast'].includes(saved)) document.documentElement.dataset.theme = saved;
    } catch {}
  </script>
  <style>
%s
    *, *::before, *::after { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100dvh;
      display: flex;
      flex-direction: column;
      background: var(--bg);
      color: var(--ink);
      font-family: var(--font-sans);
      font-size: 15px;
      line-height: 1.5;
      -webkit-font-smoothing: antialiased;
    }
    ::selection { background: var(--accent-action); color: var(--accent-ink); }
    * { scrollbar-color: var(--border-strong) var(--bg); scrollbar-width: thin; }
    .skip-link { position: absolute; inset-block-start: -100vh; inset-inline-start: 1rem; z-index: 2; padding: 0.6rem 0.9rem; background: var(--accent-action); color: var(--accent-ink); }
    .skip-link:focus { inset-block-start: 0.5rem; }
    .wrap { flex: 1 0 auto; width: 100%%; max-width: 1440px; margin: 0 auto; padding: 1rem 1.25rem 2.5rem; }
    .wrap > header {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: 0.75rem;
      margin-bottom: 1rem;
    }
    h1 { margin: 0; font-size: 1.45rem; font-weight: 700; letter-spacing: -0.02em; text-wrap: balance; overflow-wrap: anywhere; }
    .meta { color: var(--ink-muted); font-size: 0.9rem; margin-top: 0.25rem; overflow-wrap: anywhere; }
    .actions { display: flex; flex-wrap: wrap; gap: 0 1.25rem; }
    .actions a { display: inline-flex; align-items: center; min-block-size: 44px; color: var(--accent); text-underline-offset: 0.2em; }
    .wrap a:focus-visible, .skip-link:focus-visible { outline: 3px solid var(--accent); outline-offset: 2px; }
    mudcast-player { display: block; min-height: 480px; }
    #clip-status { color: var(--ink-muted); font-size: 0.9rem; margin-top: 0.6rem; }
  </style>
</head>
<body>
  <a class="skip-link" href="#main-content">Skip to clip</a>
%s
  <main class="wrap" id="main-content" tabindex="-1">
    <header>
      <div>
        <h1>%s</h1>
        <div class="meta">%s · Broadcaster: %s</div>
%s
      </div>
      <nav class="actions" aria-label="Clip actions">
        <a href="%s" download="%s.mcast">Download .mcast</a>
        <a href="/">All Streams</a>
      </nav>
    </header>
    <mudcast-player id="clip-player"></mudcast-player>
    <p id="clip-status" role="status" aria-live="polite">Loading clip…</p>
  </main>
%s
  <script type="module">
    import '/packages/player/mudcast-player.js';
    const player = document.getElementById('clip-player');
    const statusEl = document.getElementById('clip-status');
    if (document.documentElement.dataset.theme) player.theme = document.documentElement.dataset.theme;
    // The site menu closes on Escape and when focus or a click leaves it, so it never covers what has focus.
    const menu = document.querySelector('.mc-nav-menu');
    menu?.addEventListener('keydown', (event) => {
      if (event.key !== 'Escape' || !menu.open) return;
      menu.open = false;
      menu.querySelector('summary').focus();
    });
    for (const type of ['click', 'focusin']) document.addEventListener(type, (event) => {
      if (menu?.open && !menu.contains(event.target)) menu.open = false;
    });
    fetch(%q)
      .then((res) => {
        if (!res.ok) throw new Error('HTTP ' + res.status);
        return res.text();
      })
      .then((text) => {
        player.loadReplay(text);
        statusEl.textContent = '';
      })
      .catch((err) => {
        statusEl.textContent = 'Failed to load clip: ' + err.message;
      });
  </script>
</body>
</html>
`,
		html.EscapeString(ogTitle),
		html.EscapeString(ogTitle),
		html.EscapeString(ogDesc),
		html.EscapeString(clipURL),
		html.EscapeString(cardURL),
		html.EscapeString(ogTitle),
		html.EscapeString(ogDesc),
		html.EscapeString(cardURL),
		clipChromeCSS,
		clipChromeHeader,
		html.EscapeString(title),
		html.EscapeString(mudLabel),
		html.EscapeString(broadcaster),
		visibilityNote,
		html.EscapeString(mcastURL),
		html.EscapeString(id),
		clipChromeFooter,
		mcastURL,
	)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, page)
}

func isValidClipID(id string) bool {
	if len(id) == 0 || len(id) > maxClipIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

func writeFileAtomic(destPath string, data []byte) error {
	dir := filepath.Dir(destPath)
	tmp, err := os.CreateTemp(dir, ".clip-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func parseMcastPreview(data []byte, maxLines, maxCols int) (mudcast.McastHeader, []string) {
	var header mudcast.McastHeader
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	firstLine := true
	var textBuf strings.Builder
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if firstLine {
			firstLine = false
			_ = json.Unmarshal([]byte(line), &header)
			continue
		}
		var row []json.RawMessage
		if err := json.Unmarshal([]byte(line), &row); err != nil || len(row) < 3 {
			continue
		}
		var code string
		if err := json.Unmarshal(row[1], &code); err != nil || code != mudcast.CodeOutput {
			continue
		}
		var chunk string
		if err := json.Unmarshal(row[2], &chunk); err != nil {
			continue
		}
		textBuf.WriteString(stripANSIAndControl(chunk))
		if textBuf.Len() > 16*1024 {
			break
		}
	}

	rawLines := strings.Split(textBuf.String(), "\n")
	lines := make([]string, 0, maxLines)
	for _, l := range rawLines {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "" && len(lines) == 0 {
			continue
		}
		lines = append(lines, truncateRunes(l, maxCols))
		if len(lines) >= maxLines {
			break
		}
	}
	return header, lines
}

// stripANSIAndControl removes CSI, OSC, DCS/APC/PM/SOS, single-char ESC, and unsafe control characters.
func stripANSIAndControl(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		c := s[i]
		if c == 0x1b { // ESC
			if i+1 >= len(s) {
				break
			}
			next := s[i+1]
			switch next {
			case '[': // CSI: ESC [ ... final byte 0x40..0x7E
				i += 2
				for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
					i++
				}
				if i < len(s) {
					i++
				}
			case ']': // OSC: ESC ] ... BEL or ST (ESC \)
				i += 2
				for i < len(s) {
					if s[i] == 0x07 {
						i++
						break
					}
					if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
			case 'P', '_', '^', 'X': // DCS, APC, PM, SOS: terminated by ST (ESC \)
				i += 2
				for i < len(s) {
					if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
			default:
				i += 2
			}
			continue
		}
		if c == '\n' || c == '\t' {
			if c == '\t' {
				b.WriteString("    ")
			} else {
				b.WriteByte('\n')
			}
			i++
			continue
		}
		if c < 0x20 || c == 0x7f {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		// Skip C1 control characters (U+0080..U+009F)
		if r >= 0x80 && r <= 0x9f {
			i += size
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}

func truncateRunes(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	count := 0
	for idx := range s {
		if count == maxCols {
			return s[:idx] + "…"
		}
		count++
	}
	return s
}

func xmlEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&#39;")
		default:
			if r >= 0x20 || r == '\t' || r == '\n' {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func renderClipCardSVG(header mudcast.McastHeader, lines []string) string {
	mudLabel := header.MUDName
	if mudLabel == "" {
		mudLabel = header.MUD
	}
	if mudLabel == "" {
		mudLabel = "MUDcast"
	}
	title := header.Title
	if title == "" {
		title = "Live MUD Clip"
	}
	broadcaster := header.Broadcaster
	if broadcaster == "" {
		broadcaster = "anonymous"
	}
	badge := "HUMAN"
	badgeFill := "#1f6feb"
	if header.BroadcasterType == mudcast.BroadcasterAI {
		badge = "AI AGENT"
		badgeFill = "#8957e5"
	}

	var termLines strings.Builder
	if len(lines) == 0 {
		lines = []string{"(no terminal output captured in clip)"}
	}
	y := 228
	for _, l := range lines {
		fmt.Fprintf(&termLines, `  <text x="72" y="%d" fill="#c9d1d9" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="20" xml:space="preserve">%s</text>`+"\n", y, xmlEscape(l))
		y += 34
	}

	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="1200" height="630" viewBox="0 0 1200 630" role="img" aria-label="%s">
  <defs>
    <linearGradient id="bg" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0%%" stop-color="#0b1016"/>
      <stop offset="100%%" stop-color="#111923"/>
    </linearGradient>
  </defs>
  <rect width="1200" height="630" fill="url(#bg)"/>
  <rect x="36" y="32" width="1128" height="566" rx="16" fill="#0d1117" stroke="#30363d" stroke-width="2"/>
  <rect x="36" y="32" width="1128" height="52" rx="16" fill="#161b22"/>
  <rect x="36" y="68" width="1128" height="16" fill="#161b22"/>
  <circle cx="68" cy="58" r="7" fill="#f85149"/>
  <circle cx="92" cy="58" r="7" fill="#d29922"/>
  <circle cx="116" cy="58" r="7" fill="#3fb950"/>
  <text x="148" y="64" fill="#8b949e" font-family="system-ui, -apple-system, sans-serif" font-size="18" font-weight="600">%s</text>
  <text x="1132" y="64" text-anchor="end" fill="#58a6ff" font-family="system-ui, -apple-system, sans-serif" font-size="18" font-weight="700">MUDcast</text>
  <text x="72" y="132" fill="#f0f6fc" font-family="system-ui, -apple-system, sans-serif" font-size="32" font-weight="700">%s</text>
  <rect x="72" y="148" width="112" height="28" rx="14" fill="%s"/>
  <text x="128" y="167" text-anchor="middle" fill="#ffffff" font-family="system-ui, -apple-system, sans-serif" font-size="13" font-weight="700">%s</text>
  <text x="200" y="168" fill="#8b949e" font-family="system-ui, -apple-system, sans-serif" font-size="18">@%s</text>
  <line x1="72" y1="192" x2="1128" y2="192" stroke="#21262d" stroke-width="2"/>
%s</svg>
`,
		xmlEscape(title+" — "+mudLabel),
		xmlEscape(truncateRunes(mudLabel, 48)),
		xmlEscape(truncateRunes(title, 56)),
		badgeFill,
		badge,
		xmlEscape(truncateRunes(broadcaster, 40)),
		termLines.String(),
	)
}
