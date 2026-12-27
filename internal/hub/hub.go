package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/auth"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	// MaxScrollbackLines is the maximum number of published terminal lines retained for late-joiner snapshots.
	MaxScrollbackLines = 150
	// MaxScrollbackPartialBytes is the maximum byte length retained for an incomplete trailing prompt line.
	MaxScrollbackPartialBytes = 4096
	// MaxRecentAgent is the maximum number of published AI decision traces retained for late-joiner snapshots.
	MaxRecentAgent = 25
	// MaxSeenBatches is the bounded per-stream cache of processed HTTP batch IDs for idempotency.
	MaxSeenBatches = 1024
	// MaxPendingFrames is the maximum number of unpublished frames buffered per stream.
	MaxPendingFrames = 4096
	// MaxPublishedFrames is the maximum number of published frames kept in memory for .mcast clip export.
	MaxPublishedFrames = 50000
	// MaxPublishedBytes is the maximum total payload byte size kept in memory for .mcast clip export.
	MaxPublishedBytes = 16 * 1024 * 1024
	// MaxGMCPKeys is the maximum number of distinct GMCP package keys retained per stream.
	MaxGMCPKeys = 64
	// MaxIngestPanes is the maximum number of distinct pane sequence trackers retained per stream.
	MaxIngestPanes = 16
	// ViewerBufferCap is the buffered outbound channel capacity per connected viewer WebSocket.
	ViewerBufferCap = 256
)

// Sentinel errors returned by Hub operations.
var (
	ErrStreamNotFound     = errors.New("hub: stream not found")
	ErrClipsDisabled      = errors.New("hub: clips disabled by stream retention policy")
	ErrFrameTooLarge      = errors.New("hub: frame payload exceeds max frame bytes")
	ErrInvalidHello       = errors.New("hub: invalid hello metadata")
	ErrStaleSession       = errors.New("hub: stale or mismatched producer session")
	ErrUnauthorized       = errors.New("hub: unauthorized to modify authenticated stream")
	ErrInvalidAttestation = errors.New("hub: invalid mud session attestation")
)

const wellKnownCacheTTL = 5 * time.Minute

// Config configures a Hub instance.
type Config struct {
	// MinDelaySec is the hub-enforced minimum delay floor in seconds.
	MinDelaySec int
	// AllowDevVerified allows producers to self-assert capabilities.verified_mud (dev only).
	AllowDevVerified bool
	// RequireAuth requires a valid Bearer ingest token on /v1/ingest and /v1/ingest/batch.
	RequireAuth bool
	// PublicBaseURL, when set, is used for verification_uri and WatchURL instead of request Host headers.
	PublicBaseURL string
	// WebDir is the static directory served at /.
	WebDir string
	// PackagesDir is the static directory served at /packages/.
	PackagesDir string
	// WellKnownFetcher fetches /.well-known/mudcast.json for a domain. Defaults to attest.FetchWellKnown.
	WellKnownFetcher func(ctx context.Context, domain string) (*attest.WellKnownDoc, error)
	// Auth enables OAuth2 login and authenticated device pairing approval when non-nil.
	Auth *auth.Manager
	// Directory stores MUD directory entries and saved clip metadata.
	Directory directory.Store
	// ClipsDir is the filesystem directory where saved .mcast clips are stored.
	ClipsDir string
	// Webhooks configures outbound HTTP webhooks for stream.live and clip.created events.
	Webhooks []WebhookConfig
	// WebhookHTTPClient overrides the HTTP client used for webhook delivery (defaults to a 5s timeout client).
	WebhookHTTPClient *http.Client
	// Now returns the current clock time. Defaults to time.Now when nil.
	Now func() time.Time
}

type statusWire struct {
	Mask     string `json:"mask,omitempty"`
	DelaySec *int   `json:"delay_sec,omitempty"`
	State    string `json:"state,omitempty"`
}

type pendingFrame struct {
	publishAt time.Time
	frame     mudcast.Frame
}

// Viewer represents a subscribed viewer WebSocket consumer.
type Viewer struct {
	id          uint64
	streamID    string
	ch          chan mudcast.WatchEnvelope
	needsResync atomic.Bool
	closed      bool
}

// C returns the viewer's buffered outbound envelope channel.
func (v *Viewer) C() <-chan mudcast.WatchEnvelope {
	return v.ch
}

// NeedsResync reports whether this viewer's channel overflowed and needs an atomic Resync.
func (v *Viewer) NeedsResync() bool {
	return v.needsResync.Load()
}

// TakeResync returns true and clears the resync flag if this viewer's channel overflowed.
func (v *Viewer) TakeResync() bool {
	return v.needsResync.Swap(false)
}

type stream struct {
	meta           mudcast.StreamMeta
	minDelaySec    int
	effectiveDelay int

	// Ingest-only state (never exposed directly to consumers).
	activeSessionID  string
	authBound        bool
	ingestDelay      int
	lastPublishAt    time.Time
	pending          []pendingFrame
	ingestHighestSeq map[string]uint64
	seenBatchSet     map[string]struct{}
	seenBatchOrder   []string
	exitPending      bool

	// Published consumer-facing state (strictly <= t_pub, except immediate panic blackout).
	lastSeq           uint64
	publishedAt       time.Time
	mask              string
	state             string // live | reconnecting | ended
	roomName          string
	zoneName          string
	scrollback        []string
	scrollbackPartial string
	gmcpLatest        map[string]json.RawMessage
	recentAgent       []mudcast.AgentTracePayload
	publishedFrames   []mudcast.Frame
	publishedBytes    int
	liveWebhookSent   bool

	viewers map[uint64]*Viewer
}

type cachedWellKnown struct {
	doc       *attest.WellKnownDoc
	fetchedAt time.Time
}

// Hub manages active MUDcast streams, single-timeline delay queues, privacy masks, and viewer fanout.
type Hub struct {
	mu               sync.Mutex
	nowFn            func() time.Time
	minDelaySec      int
	AllowDevVerified bool
	requireAuth      bool
	publicBaseURL    string
	webDir           string
	packagesDir      string
	wellKnownFetcher func(ctx context.Context, domain string) (*attest.WellKnownDoc, error)
	wkMu             sync.Mutex
	wkCache          map[string]cachedWellKnown
	auth             *auth.Manager
	directory        directory.Store
	clipsDir         string
	webhooks         *webhookDispatcher
	pairing          *PairingStore
	rateMu           sync.Mutex
	rateBuckets      map[string]*ipRateBucket
	streams          map[string]*stream
	nextViewerID     uint64
}

type ipRateBucket struct {
	tokens   float64
	lastSeen time.Time
}

// New creates a new Hub with the provided configuration.
func New(cfg Config) *Hub {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	minDelay := max(cfg.MinDelaySec, 0)
	wkFetcher := cfg.WellKnownFetcher
	if wkFetcher == nil {
		wkFetcher = func(ctx context.Context, domain string) (*attest.WellKnownDoc, error) {
			return attest.FetchWellKnown(ctx, nil, domain)
		}
	}
	return &Hub{
		nowFn:            nowFn,
		minDelaySec:      minDelay,
		AllowDevVerified: cfg.AllowDevVerified,
		requireAuth:      cfg.RequireAuth,
		publicBaseURL:    strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/"),
		webDir:           cfg.WebDir,
		packagesDir:      cfg.PackagesDir,
		wellKnownFetcher: wkFetcher,
		wkCache:          make(map[string]cachedWellKnown),
		auth:             cfg.Auth,
		directory:        cfg.Directory,
		clipsDir:         cfg.ClipsDir,
		webhooks:         newWebhookDispatcher(cfg.Webhooks, cfg.WebhookHTTPClient),
		pairing:          NewPairingStore(nowFn),
		rateBuckets:      make(map[string]*ipRateBucket),
		streams:          make(map[string]*stream),
	}
}

// Pairing returns the hub's RFC 8628 device pairing and Bearer token store.
func (h *Hub) Pairing() *PairingStore {
	return h.pairing
}

// RegisterStream creates or resumes an unauthenticated stream from a producer HelloMessage.
func (h *Hub) RegisterStream(hello mudcast.HelloMessage) (mudcast.WelcomeMessage, error) {
	return h.RegisterStreamAuth(hello, false)
}

// RegisterStreamAuth creates or resumes a stream, marking it authBound when authenticated via Bearer token.
// An unauthenticated caller may never clobber or resume an existing authBound stream.
func (h *Hub) RegisterStreamAuth(hello mudcast.HelloMessage, authBound bool) (mudcast.WelcomeMessage, error) {
	return h.registerStream(hello, authBound, false, 0)
}

func (h *Hub) registerStream(hello mudcast.HelloMessage, authBound, verifiedMUD bool, streamMinDelay int) (mudcast.WelcomeMessage, error) {
	meta := normalizeMeta(hello.Meta, h.nowFn().UTC())
	if meta.StreamID == "" {
		return mudcast.WelcomeMessage{}, ErrInvalidHello
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if verifiedMUD {
		meta.Capabilities.VerifiedMUD = true
	} else if !h.AllowDevVerified {
		meta.Capabilities.VerifiedMUD = false
	}

	now := h.nowFn().UTC()
	floorDelay := max(h.minDelaySec, max(streamMinDelay, 0))
	effDelay := max(max(meta.DelaySec, floorDelay), 0)
	if floorDelay > 0 {
		meta.Capabilities.DelayEnforced = true
	}

	var welcomeDelay int
	s, exists := h.streams[meta.StreamID]
	if exists && s.authBound && !authBound {
		return mudcast.WelcomeMessage{}, ErrUnauthorized
	}
	if !exists {
		s = newStream(meta, floorDelay, effDelay, now)
		s.authBound = authBound
		h.streams[meta.StreamID] = s
		welcomeDelay = s.ingestDelay
	} else {
		isResume := hello.ResumeFromSeq > 0 || (meta.SessionID != "" && meta.SessionID == s.activeSessionID)
		if isResume {
			// Do not overwrite published meta/effectiveDelay/state at t_now; update ingest-only state
			// and enqueue a delayed status frame so resumed state crosses t_pub in order.
			s.activeSessionID = meta.SessionID
			if authBound {
				s.authBound = true
			}
			if floorDelay > s.minDelaySec {
				s.minDelaySec = floorDelay
			}
			effDelay = max(effDelay, s.minDelaySec)
			s.ingestDelay = effDelay
			s.exitPending = false
			if s.ingestDelay > 0 || len(s.pending) > 0 {
				delayCopy := effDelay
				s.enqueueControlStatusLocked(statusWire{DelaySec: &delayCopy, State: "live"}, now)
			} else {
				s.state = "live"
			}
			welcomeDelay = s.ingestDelay
		} else {
			// New broadcast session on the same stream_id: keep connected viewers and resync them.
			existingViewers := s.viewers
			s = newStream(meta, floorDelay, effDelay, now)
			s.authBound = authBound
			s.viewers = existingViewers
			h.streams[meta.StreamID] = s
			snap := s.initSnapshotLocked(now)
			s.broadcastLocked(mudcast.WatchEnvelope{Type: "init", Init: &snap})
			welcomeDelay = s.ingestDelay
		}
	}

	watchURL := "/?stream=" + url.QueryEscape(meta.StreamID)
	if h.publicBaseURL != "" {
		watchURL = h.publicBaseURL + watchURL
	}

	return mudcast.WelcomeMessage{
		Type:             "welcome",
		Protocol:         mudcast.ProtocolVersion,
		StreamID:         meta.StreamID,
		SessionID:        meta.SessionID,
		EffectiveDelay:   welcomeDelay,
		WatchURL:         watchURL,
		MaxFrameBytes:    mudcast.MaxFrameBytes,
		HeartbeatSec:     15,
		AcceptedProfiles: cloneStrings(meta.Capabilities.Profiles),
	}, nil
}

// IngestFrame accepts a single frame into a stream's unpublished pending queue (or triggers immediate panic purge).
// Returns (accepted, deduplicated, error).
func (h *Hub) IngestFrame(streamID, sessionID string, f mudcast.Frame) (bool, bool, error) {
	if len(f.Data) > mudcast.MaxFrameBytes {
		return false, false, ErrFrameTooLarge
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return false, false, ErrStreamNotFound
	}
	if s.activeSessionID != sessionID {
		return false, false, ErrStaleSession
	}
	now := h.nowFn().UTC()
	accepted, dedup := s.ingestFrameLocked(f, now, max(h.minDelaySec, s.minDelaySec))
	return accepted, dedup, nil
}

// IngestBatch atomically processes an idempotent HTTP batch request (unauthenticated wrapper).
func (h *Hub) IngestBatch(req mudcast.BatchRequest) (mudcast.BatchAck, error) {
	return h.IngestBatchAuth(req, false)
}

// IngestBatchAuth atomically processes an idempotent HTTP batch request with authBound protection.
func (h *Hub) IngestBatchAuth(req mudcast.BatchRequest, authBound bool) (mudcast.BatchAck, error) {
	return h.ingestBatch(req, authBound, false, 0)
}

func (h *Hub) ingestBatch(req mudcast.BatchRequest, authBound, verifiedMUD bool, streamMinDelay int) (mudcast.BatchAck, error) {
	for _, f := range req.Frames {
		if len(f.Data) > mudcast.MaxFrameBytes {
			return mudcast.BatchAck{}, ErrFrameTooLarge
		}
	}

	streamID := req.StreamID
	if streamID == "" && req.Hello != nil {
		streamID = req.Hello.Meta.StreamID
	}
	if streamID == "" {
		return mudcast.BatchAck{}, ErrInvalidHello
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.nowFn().UTC()
	s, exists := h.streams[streamID]
	if exists && s.authBound && !authBound {
		return mudcast.BatchAck{}, ErrUnauthorized
	}
	if req.Hello != nil {
		meta := req.Hello.Meta
		if meta.StreamID == "" {
			meta.StreamID = streamID
		}
		if meta.SessionID == "" {
			meta.SessionID = req.SessionID
		}
		meta = normalizeMeta(meta, now)
		if verifiedMUD {
			meta.Capabilities.VerifiedMUD = true
		} else if !h.AllowDevVerified {
			meta.Capabilities.VerifiedMUD = false
		}
		floorDelay := max(h.minDelaySec, max(streamMinDelay, 0))
		effDelay := max(max(meta.DelaySec, floorDelay), 0)
		if floorDelay > 0 {
			meta.Capabilities.DelayEnforced = true
		}

		if !exists {
			s = newStream(meta, floorDelay, effDelay, now)
			s.authBound = authBound
			h.streams[streamID] = s
			exists = true
		} else {
			isResume := req.Hello.ResumeFromSeq > 0 || (meta.SessionID != "" && meta.SessionID == s.activeSessionID)
			if !isResume {
				existingViewers := s.viewers
				s = newStream(meta, floorDelay, effDelay, now)
				s.authBound = authBound
				s.viewers = existingViewers
				h.streams[streamID] = s
				snap := s.initSnapshotLocked(now)
				s.broadcastLocked(mudcast.WatchEnvelope{Type: "init", Init: &snap})
			} else {
				s.activeSessionID = meta.SessionID
				if authBound {
					s.authBound = true
				}
				if floorDelay > s.minDelaySec {
					s.minDelaySec = floorDelay
				}
				effDelay = max(effDelay, s.minDelaySec)
				s.ingestDelay = effDelay
				s.exitPending = false
				if s.ingestDelay > 0 || len(s.pending) > 0 {
					delayCopy := effDelay
					s.enqueueControlStatusLocked(statusWire{DelaySec: &delayCopy, State: "live"}, now)
				} else if s.state == "reconnecting" {
					s.state = "live"
				}
			}
		}
	}
	if !exists {
		return mudcast.BatchAck{}, ErrStreamNotFound
	}
	if req.Hello == nil && s.activeSessionID != req.SessionID {
		return mudcast.BatchAck{}, ErrStaleSession
	}

	ack := mudcast.BatchAck{
		BatchID:        req.BatchID,
		EffectiveDelay: s.ingestDelay,
	}

	if req.BatchID != "" {
		if _, seen := s.seenBatchSet[req.BatchID]; seen {
			ack.Deduplicated = len(req.Frames)
			ack.HighestSeq = s.highestIngestSeqLocked()
			return ack, nil
		}
		s.recordBatchIDLocked(req.BatchID)
	}

	streamFloor := max(h.minDelaySec, s.minDelaySec)
	for _, f := range req.Frames {
		accepted, dedup := s.ingestFrameLocked(f, now, streamFloor)
		if accepted {
			ack.Accepted++
		}
		if dedup {
			ack.Deduplicated++
		}
	}
	ack.EffectiveDelay = s.ingestDelay
	ack.HighestSeq = s.highestIngestSeqLocked()
	return ack, nil
}

// MarkProducerDisconnected marks a stream as reconnecting unless an exit frame has already been received/published
// or sessionID does not match the active producer session. When ingestDelay > 0, the state transition is queued on
// the single publication timeline instead of mutating published state at t_now.
func (h *Hub) MarkProducerDisconnected(streamID, sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return
	}
	if s.activeSessionID != sessionID {
		return
	}
	if s.state == "ended" || s.exitPending {
		return
	}
	if s.ingestDelay > 0 {
		s.enqueueControlStatusLocked(statusWire{State: "reconnecting"}, h.nowFn().UTC())
		return
	}
	s.state = "reconnecting"
}

// Flush advances every stream's single publication timeline to t_pub = now - effective_delay.
// Only frames with publishAt <= now transition into consumer-facing state and fan out to viewers.
func (h *Hub) Flush(now time.Time) {
	now = now.UTC()

	var liveEvents []mudcast.StreamSummary
	var publicBaseURL string

	h.mu.Lock()
	publicBaseURL = h.publicBaseURL
	for _, s := range h.streams {
		s.flushLocked(now, max(h.minDelaySec, s.minDelaySec))
		if h.webhooks != nil && !s.liveWebhookSent && s.state == "live" && s.mask != mudcast.MaskBlackout {
			delayElapsed := s.effectiveDelay == 0 || !now.Before(s.meta.StartedAt.Add(time.Duration(s.effectiveDelay)*time.Second))
			if delayElapsed || len(s.publishedFrames) > 0 {
				s.liveWebhookSent = true
				liveEvents = append(liveEvents, s.summaryLocked())
			}
		}
	}
	h.mu.Unlock()

	for _, ev := range liveEvents {
		h.webhooks.EmitStreamLive(ev, publicBaseURL, now)
	}
}

// Subscribe attaches a new viewer to streamID and returns the viewer handle and its delayed InitSnapshot.
func (h *Hub) Subscribe(streamID string) (*Viewer, mudcast.InitSnapshot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return nil, mudcast.InitSnapshot{}, ErrStreamNotFound
	}

	h.nextViewerID++
	v := &Viewer{
		id:       h.nextViewerID,
		streamID: streamID,
		ch:       make(chan mudcast.WatchEnvelope, ViewerBufferCap),
	}
	s.viewers[v.id] = v

	now := h.nowFn().UTC()
	snap := s.initSnapshotLocked(now)
	count := len(s.viewers)
	s.broadcastLocked(mudcast.WatchEnvelope{Type: "viewers", ViewerCount: &count})
	return v, snap, nil
}

// Unsubscribe detaches a viewer, closes its channel safely under lock, and broadcasts the updated viewer count.
func (h *Hub) Unsubscribe(v *Viewer) {
	if v == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[v.streamID]
	if !ok {
		if !v.closed {
			v.closed = true
			close(v.ch)
		}
		return
	}
	if _, exists := s.viewers[v.id]; exists {
		delete(s.viewers, v.id)
		if !v.closed {
			v.closed = true
			close(v.ch)
		}
		count := len(s.viewers)
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "viewers", ViewerCount: &count})
	}
}

// Resync atomically drains a viewer's outbound channel, clears its resync flag, and builds a fresh delayed snapshot.
func (h *Hub) Resync(v *Viewer) (mudcast.InitSnapshot, bool) {
	if v == nil {
		return mudcast.InitSnapshot{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	if v.closed {
		return mudcast.InitSnapshot{}, false
	}
	s, ok := h.streams[v.streamID]
	if !ok {
		return mudcast.InitSnapshot{}, false
	}
	if _, exists := s.viewers[v.id]; !exists {
		return mudcast.InitSnapshot{}, false
	}

	for {
		select {
		case <-v.ch:
		default:
			goto drained
		}
	}
drained:
	v.needsResync.Store(false)
	return s.initSnapshotLocked(h.nowFn().UTC()), true
}

// Snapshot returns the current delayed (<= t_pub) InitSnapshot for streamID.
func (h *Hub) Snapshot(streamID string) (mudcast.InitSnapshot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return mudcast.InitSnapshot{}, ErrStreamNotFound
	}
	return s.initSnapshotLocked(h.nowFn().UTC()), nil
}

// Streams returns directory summaries strictly from published (<= t_pub) state.
func (h *Hub) Streams() []mudcast.StreamSummary {
	h.mu.Lock()
	defer h.mu.Unlock()

	out := make([]mudcast.StreamSummary, 0, len(h.streams))
	for _, s := range h.streams {
		out = append(out, s.summaryLocked())
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].StreamID < out[j].StreamID
	})
	return out
}

func (s *stream) summaryLocked() mudcast.StreamSummary {
	roomName := s.roomName
	zoneName := s.zoneName
	if s.mask == mudcast.MaskMap || s.mask == mudcast.MaskBlackout {
		roomName = ""
		zoneName = ""
	}
	return mudcast.StreamSummary{
		StreamID:        s.meta.StreamID,
		Slug:            s.meta.Slug,
		Title:           s.meta.Title,
		MUD:             s.meta.MUD,
		MUDName:         s.meta.MUDName,
		PlayURL:         s.meta.PlayURL,
		Broadcaster:     s.meta.Broadcaster,
		BroadcasterType: s.meta.BroadcasterType,
		Character:       s.meta.Character,
		Agent:           cloneAgentMeta(s.meta.Agent),
		Capabilities:    cloneCapabilities(s.meta.Capabilities),
		EffectiveDelay:  s.effectiveDelay,
		State:           s.state,
		ViewerCount:     len(s.viewers),
		RoomName:        roomName,
		ZoneName:        zoneName,
		StartedAt:       s.meta.StartedAt,
	}
}

// ExportClip returns the .mcast header and published (<= t_pub) frames for streamID.
// Returns ErrClipsDisabled if meta.Retention.AllowClips is false.
func (h *Hub) ExportClip(streamID string) (mudcast.McastHeader, []mudcast.Frame, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return mudcast.McastHeader{}, nil, ErrStreamNotFound
	}
	if !s.meta.Retention.AllowClips {
		return mudcast.McastHeader{}, nil, ErrClipsDisabled
	}

	header := mudcast.McastHeader{
		Version:         3,
		Format:          "mcast",
		Protocol:        mudcast.ProtocolVersion,
		MUD:             s.meta.MUD,
		MUDName:         s.meta.MUDName,
		PlayURL:         s.meta.PlayURL,
		Broadcaster:     s.meta.Broadcaster,
		BroadcasterType: s.meta.BroadcasterType,
		Character:       s.meta.Character,
		Agent:           cloneAgentMeta(s.meta.Agent),
		Capabilities:    cloneCapabilities(s.meta.Capabilities),
		Term:            s.meta.Term,
		StartedAt:       s.meta.StartedAt,
		Title:           s.meta.Title,
	}

	frames := make([]mudcast.Frame, len(s.publishedFrames))
	for i, f := range s.publishedFrames {
		frames[i] = cloneFrame(f)
	}
	return header, frames, nil
}

// MarshalMcastNDJSON formats a header and frame slice as .mcast NDJSON bytes.
func MarshalMcastNDJSON(header mudcast.McastHeader, frames []mudcast.Frame) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(header); err != nil {
		return nil, err
	}
	for _, f := range frames {
		data := f.Data
		if len(data) == 0 {
			data = json.RawMessage("null")
		}
		var row []any
		if f.EffectivePane() != mudcast.DefaultPane {
			row = []any{f.DtMS, f.Code, data, f.EffectivePane()}
		} else {
			row = []any{f.DtMS, f.Code, data}
		}
		if err := enc.Encode(row); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (h *Hub) effectiveDelay(streamerDelay int) int {
	d := max(streamerDelay, h.minDelaySec)
	if d < 0 {
		return 0
	}
	return d
}

func newStream(meta mudcast.StreamMeta, minDelaySec, effectiveDelay int, now time.Time) *stream {
	return &stream{
		meta:             meta,
		minDelaySec:      minDelaySec,
		effectiveDelay:   effectiveDelay,
		activeSessionID:  meta.SessionID,
		ingestDelay:      effectiveDelay,
		ingestHighestSeq: make(map[string]uint64),
		seenBatchSet:     make(map[string]struct{}),
		publishedAt:      now.Add(-time.Duration(effectiveDelay) * time.Second),
		mask:             mudcast.MaskNone,
		state:            "live",
		gmcpLatest:       make(map[string]json.RawMessage),
		viewers:          make(map[uint64]*Viewer),
	}
}

func (s *stream) nextPublishAtLocked(now time.Time) time.Time {
	publishAt := now.Add(time.Duration(s.ingestDelay) * time.Second)
	if publishAt.Before(s.lastPublishAt) {
		publishAt = s.lastPublishAt
	}
	s.lastPublishAt = publishAt
	return publishAt
}

func (s *stream) pushPendingLocked(pf pendingFrame) {
	if len(s.pending) >= MaxPendingFrames {
		copy(s.pending, s.pending[1:])
		s.pending[len(s.pending)-1] = pendingFrame{}
		s.pending = s.pending[:len(s.pending)-1]
	}
	s.pending = append(s.pending, pf)
}

func (s *stream) enqueueControlStatusLocked(st statusWire, now time.Time) {
	payload, _ := json.Marshal(st)
	publishAt := s.nextPublishAtLocked(now)
	s.pushPendingLocked(pendingFrame{
		publishAt: publishAt,
		frame: mudcast.Frame{
			Seq:  0,
			DtMS: 0,
			Code: mudcast.CodeStatus,
			Pane: mudcast.DefaultPane,
			Data: payload,
		},
	})
}

func (s *stream) ingestFrameLocked(f mudcast.Frame, now time.Time, minDelaySec int) (accepted bool, dedup bool) {
	pane := f.EffectivePane()
	if f.Seq > 0 {
		highest, ok := s.ingestHighestSeq[pane]
		if !ok && len(s.ingestHighestSeq) >= MaxIngestPanes {
			return false, false
		}
		if ok && f.Seq <= highest {
			return false, true
		}
		s.ingestHighestSeq[pane] = f.Seq
	}

	if f.Code == mudcast.CodePanic {
		// Panic purge immediately wipes the unpublished delay queue [t_pub, t_now],
		// switches published mask to blackout, and notifies viewers directly.
		clear(s.pending)
		s.pending = s.pending[:0]
		s.exitPending = false
		s.mask = mudcast.MaskBlackout
		delete(s.gmcpLatest, "Room.Info")
		s.roomName = ""
		s.zoneName = ""

		payload, _ := json.Marshal(mudcast.StatusPayload{Mask: mudcast.MaskBlackout})
		statusFrame := mudcast.Frame{
			Seq:  f.Seq,
			DtMS: 0,
			Code: mudcast.CodeStatus,
			Pane: mudcast.DefaultPane,
			Data: payload,
		}
		s.appendPublishedFrameLocked(statusFrame)
		if statusFrame.Seq > s.lastSeq {
			s.lastSeq = statusFrame.Seq
		}
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &statusFrame})
		return true, false
	}

	if f.Code == mudcast.CodeStatus {
		var st statusWire
		if err := json.Unmarshal(f.Data, &st); err == nil && st.DelaySec != nil && *st.DelaySec >= 0 {
			s.ingestDelay = max(*st.DelaySec, minDelaySec)
		}
	}

	if f.Code == mudcast.CodeExit {
		s.exitPending = true
	}

	publishAt := s.nextPublishAtLocked(now)
	s.pushPendingLocked(pendingFrame{
		publishAt: publishAt,
		frame:     cloneFrame(f),
	})
	return true, false
}

func (s *stream) flushLocked(now time.Time, minDelaySec int) {
	s.publishedAt = now.Add(-time.Duration(s.effectiveDelay) * time.Second)
	if len(s.pending) == 0 {
		return
	}

	var ready []mudcast.Frame
	kept := s.pending[:0]
	for _, pf := range s.pending {
		if !pf.publishAt.After(now) {
			ready = append(ready, pf.frame)
		} else {
			kept = append(kept, pf)
		}
	}
	for i := len(kept); i < len(s.pending); i++ {
		s.pending[i] = pendingFrame{}
	}
	s.pending = kept

	for i := range ready {
		s.applyPublishedFrameLocked(ready[i], minDelaySec)
	}
	s.publishedAt = now.Add(-time.Duration(s.effectiveDelay) * time.Second)
}

func (s *stream) applyPublishedFrameLocked(f mudcast.Frame, minDelaySec int) {
	if f.Seq > s.lastSeq {
		s.lastSeq = f.Seq
	}

	switch f.Code {
	case mudcast.CodeStatus:
		var st statusWire
		if err := json.Unmarshal(f.Data, &st); err == nil {
			modified := false
			if st.Mask == mudcast.MaskNone || st.Mask == mudcast.MaskMap || st.Mask == mudcast.MaskBlackout {
				s.mask = st.Mask
				if s.mask == mudcast.MaskMap || s.mask == mudcast.MaskBlackout {
					delete(s.gmcpLatest, "Room.Info")
					s.roomName = ""
					s.zoneName = ""
				}
			}
			if st.DelaySec != nil && *st.DelaySec >= 0 {
				clamped := max(*st.DelaySec, minDelaySec)
				s.effectiveDelay = clamped
				if *st.DelaySec != clamped {
					*st.DelaySec = clamped
					modified = true
				}
			}
			if st.State == "stopped" {
				s.state = "ended"
				st.State = "ended"
				modified = true
			} else if st.State == "live" || st.State == "reconnecting" || st.State == "ended" {
				s.state = st.State
			}
			if modified {
				if b, err := json.Marshal(st); err == nil {
					f.Data = b
				}
			}
		}
		s.appendPublishedFrameLocked(f)
		fc := cloneFrame(f)
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &fc})

	case mudcast.CodeOutput:
		if s.mask == mudcast.MaskBlackout {
			return
		}
		var text string
		if err := json.Unmarshal(f.Data, &text); err == nil {
			s.appendScrollbackLocked(text)
		}
		s.appendPublishedFrameLocked(f)
		fc := cloneFrame(f)
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &fc})

	case mudcast.CodeGMCP:
		if s.mask == mudcast.MaskBlackout {
			return
		}
		var gp mudcast.GMCPPayload
		if err := json.Unmarshal(f.Data, &gp); err != nil {
			return
		}
		if s.mask == mudcast.MaskMap && gp.Pkg == "Room.Info" {
			return
		}
		if gp.Pkg != "" {
			if _, exists := s.gmcpLatest[gp.Pkg]; exists || len(s.gmcpLatest) < MaxGMCPKeys {
				s.gmcpLatest[gp.Pkg] = cloneRaw(gp.Data)
				if gp.Pkg == "Room.Info" {
					var room struct {
						Name string `json:"name"`
						Zone string `json:"zone"`
						Area string `json:"area"`
					}
					if err := json.Unmarshal(gp.Data, &room); err == nil {
						s.roomName = room.Name
						if room.Zone != "" {
							s.zoneName = room.Zone
						} else if room.Area != "" {
							s.zoneName = room.Area
						}
					}
				}
			}
		}
		s.appendPublishedFrameLocked(f)
		fc := cloneFrame(f)
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &fc})

	case mudcast.CodeAgentTrace:
		if s.mask == mudcast.MaskBlackout {
			return
		}
		var tr mudcast.AgentTracePayload
		if err := json.Unmarshal(f.Data, &tr); err == nil {
			s.recentAgent = append(s.recentAgent, tr)
			if len(s.recentAgent) > MaxRecentAgent {
				copy(s.recentAgent, s.recentAgent[len(s.recentAgent)-MaxRecentAgent:])
				s.recentAgent = s.recentAgent[:MaxRecentAgent]
			}
		}
		s.appendPublishedFrameLocked(f)
		fc := cloneFrame(f)
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &fc})

	case mudcast.CodeMarker:
		if s.mask == mudcast.MaskBlackout {
			return
		}
		s.appendPublishedFrameLocked(f)
		fc := cloneFrame(f)
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &fc})

	case mudcast.CodeExit:
		s.state = "ended"
		s.exitPending = false
		s.appendPublishedFrameLocked(f)
		fc := cloneFrame(f)
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &fc})

	default:
		// Resize and unknown optional frame codes pass through cleanly.
		s.appendPublishedFrameLocked(f)
		fc := cloneFrame(f)
		s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &fc})
	}
}

func (s *stream) appendScrollbackLocked(chunk string) {
	if chunk == "" {
		return
	}
	combined := s.scrollbackPartial + chunk
	parts := strings.Split(combined, "\n")
	// Everything before the final element is a complete line terminated by '\n'.
	for i := 0; i < len(parts)-1; i++ {
		line := strings.TrimSuffix(parts[i], "\r") + "\n"
		s.scrollback = append(s.scrollback, line)
	}
	partial := parts[len(parts)-1]
	if len(partial) > MaxScrollbackPartialBytes {
		start := len(partial) - MaxScrollbackPartialBytes
		for start < len(partial) && !utf8.RuneStart(partial[start]) {
			start++
		}
		partial = partial[start:]
	}
	s.scrollbackPartial = partial

	if len(s.scrollback) > MaxScrollbackLines {
		drop := len(s.scrollback) - MaxScrollbackLines
		copy(s.scrollback, s.scrollback[drop:])
		s.scrollback = s.scrollback[:MaxScrollbackLines]
	}
}

func (s *stream) appendPublishedFrameLocked(f mudcast.Frame) {
	cf := cloneFrame(f)
	s.publishedFrames = append(s.publishedFrames, cf)
	s.publishedBytes += len(cf.Data)

	drop := 0
	for len(s.publishedFrames)-drop > MaxPublishedFrames || (s.publishedBytes > MaxPublishedBytes && len(s.publishedFrames)-drop > 0) {
		s.publishedBytes -= len(s.publishedFrames[drop].Data)
		drop++
	}
	if drop > 0 {
		rem := copy(s.publishedFrames, s.publishedFrames[drop:])
		clear(s.publishedFrames[rem:])
		s.publishedFrames = s.publishedFrames[:rem]
	}
	if s.publishedBytes < 0 {
		s.publishedBytes = 0
	}
}

func (s *stream) initSnapshotLocked(now time.Time) mudcast.InitSnapshot {
	scrollback := []string{}
	gmcpCopy := map[string]json.RawMessage{}

	if s.mask != mudcast.MaskBlackout {
		n := len(s.scrollback)
		if s.scrollbackPartial != "" {
			n++
		}
		if n > 0 {
			scrollback = make([]string, 0, n)
			scrollback = append(scrollback, s.scrollback...)
			if s.scrollbackPartial != "" {
				scrollback = append(scrollback, s.scrollbackPartial)
			}
			if len(scrollback) > MaxScrollbackLines {
				scrollback = scrollback[len(scrollback)-MaxScrollbackLines:]
			}
		}

		for k, v := range s.gmcpLatest {
			if s.mask == mudcast.MaskMap && k == "Room.Info" {
				continue
			}
			gmcpCopy[k] = cloneRaw(v)
		}
	}

	var agentCopy []mudcast.AgentTracePayload
	if len(s.recentAgent) > 0 && s.mask != mudcast.MaskBlackout {
		agentCopy = make([]mudcast.AgentTracePayload, len(s.recentAgent))
		for i, tr := range s.recentAgent {
			tr.Candidates = cloneStrings(tr.Candidates)
			agentCopy[i] = tr
		}
	}

	meta := s.meta
	meta.Capabilities = cloneCapabilities(s.meta.Capabilities)
	meta.Agent = cloneAgentMeta(s.meta.Agent)

	return mudcast.InitSnapshot{
		Meta:           meta,
		PublishedAt:    now.Add(-time.Duration(s.effectiveDelay) * time.Second),
		LastSeq:        s.lastSeq,
		EffectiveDelay: s.effectiveDelay,
		Mask:           s.mask,
		State:          s.state,
		Scrollback:     scrollback,
		GMCPLatest:     gmcpCopy,
		RecentAgent:    agentCopy,
		ViewerCount:    len(s.viewers),
	}
}

func (s *stream) broadcastLocked(env mudcast.WatchEnvelope) {
	for _, v := range s.viewers {
		if v.closed {
			continue
		}
		select {
		case v.ch <- env:
		default:
			v.needsResync.Store(true)
		}
	}
}

func (s *stream) recordBatchIDLocked(batchID string) {
	if len(s.seenBatchOrder) >= MaxSeenBatches {
		oldest := s.seenBatchOrder[0]
		delete(s.seenBatchSet, oldest)
		copy(s.seenBatchOrder, s.seenBatchOrder[1:])
		s.seenBatchOrder = s.seenBatchOrder[:len(s.seenBatchOrder)-1]
	}
	s.seenBatchSet[batchID] = struct{}{}
	s.seenBatchOrder = append(s.seenBatchOrder, batchID)
}

func (s *stream) highestIngestSeqLocked() uint64 {
	var highest uint64
	for _, seq := range s.ingestHighestSeq {
		if seq > highest {
			highest = seq
		}
	}
	return highest
}

func normalizeMeta(meta mudcast.StreamMeta, now time.Time) mudcast.StreamMeta {
	meta.StreamID = strings.TrimSpace(meta.StreamID)
	if meta.SessionID == "" {
		meta.SessionID = fmt.Sprintf("sess-%d", now.UnixNano())
	}
	if meta.StartedAt.IsZero() {
		meta.StartedAt = now
	}
	if meta.Term.Cols <= 0 {
		meta.Term.Cols = 80
	}
	if meta.Term.Rows <= 0 {
		meta.Term.Rows = 28
	}
	if len(meta.Capabilities.Profiles) == 0 {
		meta.Capabilities.Profiles = []string{mudcast.ProfileBasic}
	} else {
		meta.Capabilities.Profiles = cloneStrings(meta.Capabilities.Profiles)
	}
	if meta.Capabilities.PrivacyMode == "" {
		meta.Capabilities.PrivacyMode = mudcast.PrivacyNone
	}
	if meta.BroadcasterType == "" {
		meta.BroadcasterType = mudcast.BroadcasterHuman
	}
	meta.Agent = cloneAgentMeta(meta.Agent)
	return meta
}

func cloneFrame(f mudcast.Frame) mudcast.Frame {
	f.Data = cloneRaw(f.Data)
	return f
}

func cloneRaw(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	out := make(json.RawMessage, len(raw))
	copy(out, raw)
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneAgentMeta(in *mudcast.AgentMeta) *mudcast.AgentMeta {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}

func cloneCapabilities(in mudcast.Capabilities) mudcast.Capabilities {
	in.Profiles = cloneStrings(in.Profiles)
	return in
}
