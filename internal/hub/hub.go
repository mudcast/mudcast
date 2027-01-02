package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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
	// MaxScrollbackBytes is the maximum total byte length of published terminal lines retained for late-joiner
	// snapshots. The oldest complete lines are dropped first; individual lines are never truncated.
	MaxScrollbackBytes = 256 * 1024
	// MaxRecentAgent is the maximum number of published AI decision traces retained for late-joiner snapshots.
	MaxRecentAgent = 25
	// MaxSeenBatches is the bounded per-stream cache of processed HTTP batch IDs for idempotency.
	MaxSeenBatches = 1024
	// MaxPendingFrames is the maximum number of unpublished content frames buffered per stream.
	MaxPendingFrames = 4096
	// MaxPendingControlReserve is extra pending capacity reserved for ordered control frames (status, exit,
	// resize) so lifecycle transitions are not displaced by content when the content budget is full.
	MaxPendingControlReserve = 256
	// MaxPublishedFrames is the maximum number of published frames kept in memory for .mcast clip export.
	MaxPublishedFrames = 50000
	// MaxPublishedBytes is the maximum total payload byte size kept in memory for .mcast clip export.
	MaxPublishedBytes = 16 * 1024 * 1024
	// MaxGMCPKeys is the maximum number of distinct GMCP package keys retained per stream.
	MaxGMCPKeys = 64
	// MaxGMCPValueBytes is the largest GMCP payload value retained for late-joiner snapshots; larger values are
	// still published live and in clips but not retained.
	MaxGMCPValueBytes = 8 * 1024
	// MaxAgentTraceBytes is the largest AI decision trace retained for late-joiner snapshots.
	MaxAgentTraceBytes = 8 * 1024
	// MaxIngestPanes is the maximum number of distinct pane sequence trackers retained per stream.
	MaxIngestPanes = 16
	// DefaultPaneRateBytesPerSec is the default sustained per-pane content rate budget (64 KiB/s, the MCSP
	// v1 interoperability target). Content frames (o/g/a/m and unknown codes) that would exceed their pane's
	// token bucket are rejected fail-closed with ErrPaneRateLimited; privacy controls, panic, exit and resize
	// are never rate-limited.
	DefaultPaneRateBytesPerSec = 64 << 10
	// DefaultPaneBurstBytes is the default per-pane token-bucket capacity (8s of the rate budget).
	// MUD output legitimately bursts (room and map dumps) far above the sustained rate; the burst
	// absorbs that while the sustained 64 KiB/s budget bounds a flooding producer. The pending queue
	// caps (MaxPendingFrames / maxPendingBytes) bound memory independently of the burst size.
	DefaultPaneBurstBytes = 8 * 64 << 10
	// MaxCompressedSnapshotBytes bounds a gzip-compressed InitSnapshot (64 KiB, the MCSP v1 target).
	// initSnapshotLocked trims oldest scrollback, then oldest agent traces, then largest GMCP values
	// until the snapshot fits; metadata, mask and state are never trimmed.
	MaxCompressedSnapshotBytes = 64 << 10
	// ViewerBufferCap is the buffered outbound channel capacity per connected viewer WebSocket.
	ViewerBufferCap = 256
	// DefaultReconnectGrace is how long a disconnected producer may stay "reconnecting" before the stream ends.
	// The spec's 45-second grace remains a DEFERRED v1 target: batch producers are only detected idle after
	// batchIdleTimeout (5m), so a 45s grace would rarely apply to them. Confirm before changing the promise.
	DefaultReconnectGrace = 5 * time.Minute
	// DefaultEndedStreamTTL is how long an ended stream with no viewers is retained before eviction.
	DefaultEndedStreamTTL = 15 * time.Minute
)

// Stream states reported to consumers. StateStarting is reported before the hub-clock publication start
// (registration + effective delay); no producer metadata is exposed in that state.
const (
	StateStarting     = "starting"
	StateLive         = "live"
	StateReconnecting = "reconnecting"
	StateEnded        = "ended"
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
	// ErrPendingOverflow is returned when the unpublished delay queue is full. The hub fails closed: the
	// rejected frame is not queued, older frames and ordered controls are never evicted, and the producer
	// should back off and retry. Privacy-tightening controls and panic are always accepted.
	ErrCapacity        = errors.New("hub: capacity reached; retry later")
	ErrPendingOverflow = errors.New("hub: unpublished delay queue full; frame rejected")
	// ErrTooManyPanes is returned when a frame introduces a new pane beyond MaxIngestPanes.
	ErrTooManyPanes = errors.New("hub: too many ingest panes")
	// ErrPaneRateLimited is returned when a content frame exceeds its pane's byte-rate budget. It wraps
	// ErrCapacity so existing capacity handling (retryable backpressure) applies. The frame's seq is not
	// consumed, so the producer may retry it after the bucket refills.
	ErrPaneRateLimited = fmt.Errorf("%w: per-pane rate budget exceeded", ErrCapacity)
	// ErrInconsistentResume is returned when a resume hello changes stream identity (MUD, broadcaster,
	// broadcaster type or character). It wraps ErrInvalidHello.
	ErrInconsistentResume = fmt.Errorf("%w: resume changes stream identity", ErrInvalidHello)
)

const (
	maxStreamViewers = 256
	maxPendingBytes  = 8 << 20
	batchIdleTimeout = 5 * time.Minute
	// maxPaneBytes and maxCodeBytes bound the per-frame string fields that become map keys or are stored
	// verbatim; they are checked before anything from the frame is retained (including on the panic path).
	maxPaneBytes = 128
	maxCodeBytes = 32
	// maxGMCPPkgBytes bounds a GMCP package name used as a gmcp_latest key.
	maxGMCPPkgBytes = 128
)
const wellKnownCacheTTL = 5 * time.Minute

// Config configures a Hub instance.
type Config struct {
	// MaxStreams bounds resident stream histories. Zero defaults to 128.
	MaxStreams int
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
	// Blocks holds the operator's broadcast blocks and enforces them at
	// pairing approval and ingest. Nil uses an in-memory store.
	Blocks *BlockStore
	// Webhooks configures outbound HTTP webhooks for stream.live and clip.created events.
	Webhooks []WebhookConfig
	// WebhookHTTPClient overrides the HTTP client used for webhook delivery (defaults to a 5s timeout client).
	WebhookHTTPClient *http.Client
	// Now returns the current clock time. Defaults to time.Now when nil.
	Now func() time.Time
	// ReconnectGrace bounds how long a disconnected producer may remain "reconnecting" before the hub queues
	// an "ended" status on the publication timeline. Zero uses DefaultReconnectGrace; negative disables.
	ReconnectGrace time.Duration
	// EndedStreamTTL bounds how long an ended stream with no viewers and no pending frames is retained.
	// Zero uses DefaultEndedStreamTTL; negative disables eviction.
	EndedStreamTTL time.Duration
	// PaneRateBytesPerSec bounds sustained content bytes per pane. Zero uses
	// DefaultPaneRateBytesPerSec (64 KiB/s); negative disables the limiter.
	PaneRateBytesPerSec int
	// PaneBurstBytes is the per-pane token-bucket capacity. Zero or negative uses
	// DefaultPaneBurstBytes when the limiter is enabled.
	PaneBurstBytes int
}

type statusWire struct {
	Mask     string `json:"mask,omitempty"`
	DelaySec *int   `json:"delay_sec,omitempty"`
	State    string `json:"state,omitempty"`
}

// paneRateBucket is a per-pane token bucket for content-frame ingest (hub clock).
type paneRateBucket struct {
	tokens float64
	last   time.Time
}

type pendingFrame struct {
	ingestedAt time.Time // hub clock; lets a later delay increase move publishAt out
	publishAt  time.Time
	frame      mudcast.Frame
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
	pendingBytes    int
	lastActive      time.Time
	needsPublicInit bool
	producer        *producerLease

	meta           mudcast.StreamMeta
	minDelaySec    int
	effectiveDelay int

	// Ingest-only state (never exposed directly to consumers).
	activeSessionID string
	authBound       bool
	// principal is the canonical account principal ("provider:subject") bound
	// to the ingest grant for this stream. Private moderation/quota state only:
	// never included in StreamSummary, snapshots, clips or any public payload.
	principal        string
	ingestDelay      int
	lastPublishAt    time.Time
	pending          []pendingFrame // FIFO deque from pendingHead; publishAt is non-decreasing
	pendingHead      int
	ingestHighestSeq map[string]uint64
	paneRates        map[string]*paneRateBucket
	paneRatePerSec   int // <=0 disables the per-pane rate limiter
	paneBurstBytes   int
	seenBatchSet     map[string]struct{}
	seenBatchOrder   []string
	exitPending      bool
	// ingestMask is the privacy mask in ingest order. Ingest order equals publication order, so content it
	// suppresses is never queued and an overflow can never drop a mask transition and expose hidden content.
	ingestMask     string
	ingestState    string // live | reconnecting | ended, in ingest order
	disconnectedAt time.Time
	droppedFrames  uint64
	// publicAt is the hub-clock publication start (registration + effective delay). Before it, consumers
	// see no producer metadata and the stream is excluded from directory listings, clips and webhooks.
	publicAt time.Time
	// visibility is the broadcaster's approved publication visibility (public | unlisted), bound to the
	// ingest grant at registration. Empty means public: unauthenticated (dev) hubs have no approval step
	// and every stream there is listed, as before. An unlisted stream is reachable only through its
	// share link (by stream id) and is kept out of every listing, redirect, badge and announcement.
	visibility string

	// Published consumer-facing state (strictly <= t_pub, except immediate panic blackout).
	lastSeq           uint64
	publishedAt       time.Time
	mask              string
	state             string // live | reconnecting | ended
	roomName          string
	zoneName          string
	scrollback        []string
	scrollbackBytes   int
	scrollbackPartial string
	gmcpLatest        map[string]json.RawMessage
	recentAgent       []mudcast.AgentTracePayload
	publishedTimes    []int64         // UTC publication milliseconds parallel to publishedFrames
	publishedFrames   []mudcast.Frame // deque from publishedHead; Data is immutable once published
	publishedHead     int
	publishedBytes    int
	liveWebhookSent   bool
	// Directory-ranking activity flags (see Hub.recordBroadcastActivity):
	// each is set once this stream object has reported its first published
	// frame / its published end to the directory store. A new session
	// replaces the stream object, so the flags reset per broadcast.
	broadcastRecorded bool
	endRecorded       bool
	endedAt           time.Time
	flushNow          time.Time // hub clock of the flush currently publishing frames

	viewers map[uint64]*Viewer
}

type cachedWellKnown struct {
	doc       *attest.WellKnownDoc
	fetchedAt time.Time
}

// Hub manages active MUDcast streams, single-timeline delay queues, privacy masks, and viewer fanout.
type producerLease struct {
	token     string
	principal string
}

type Hub struct {
	clipWriteMu      sync.Mutex
	maxStreams       int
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
	blocks           *BlockStore
	webhooks         *webhookDispatcher
	pairing          *PairingStore
	rateMu           sync.Mutex
	rateBuckets      map[string]*ipRateBucket
	authRateMu       sync.Mutex
	authRateBuckets  map[string]*ipRateBucket
	lastRateSweep    atomic.Int64 // unix nano of last idle-bucket sweep (0 = none yet)

	// Fixed-label aggregate auth counters (never labelled by IP, handle,
	// subject or URL), read by AuthMetrics for the operator socket only.
	mAuthLogins           atomic.Uint64
	mAuthCallbackState    atomic.Uint64
	mAuthCallbackDenied   atomic.Uint64
	mAuthCallbackExchange atomic.Uint64
	mAuthCallbackRate429  atomic.Uint64
	mAuthLoginRate429     atomic.Uint64
	mAuthLogoutRate429    atomic.Uint64
	mAuthExchangeBusy     atomic.Uint64
	mAuthTokenFailures    atomic.Uint64
	streams               map[string]*stream
	sessionKey            [32]byte // HMAC key for session IDs derived from sessionless batch hellos
	nextViewerID          uint64
	reconnectGrace        time.Duration
	endedStreamTTL        time.Duration
	paneRatePerSec        int // resolved: 0 = disabled, >0 = bytes/sec budget
	paneBurstBytes        int // resolved token-bucket capacity when enabled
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
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = 128
	}
	var sessionKey [32]byte
	if _, err := rand.Read(sessionKey[:]); err != nil {
		sessionKey = sha256.Sum256([]byte("mudcast-session-key:" + nowFn().UTC().Format(time.RFC3339Nano)))
	}
	h := &Hub{
		maxStreams:       cfg.MaxStreams,
		sessionKey:       sessionKey,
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
		authRateBuckets:  make(map[string]*ipRateBucket),
		streams:          make(map[string]*stream),
		reconnectGrace:   durationOrDefault(cfg.ReconnectGrace, DefaultReconnectGrace),
		endedStreamTTL:   durationOrDefault(cfg.EndedStreamTTL, DefaultEndedStreamTTL),
		paneRatePerSec:   paneRateOrDefault(cfg.PaneRateBytesPerSec),
		paneBurstBytes:   paneBurstOrDefault(cfg.PaneBurstBytes, cfg.PaneRateBytesPerSec),
	}
	h.blocks = cfg.Blocks
	if h.blocks == nil {
		h.blocks = NewBlockStore()
	}
	// The store reads the hub clock, so expiry and retention follow it, and
	// what the last run left overdue is purged before the first request.
	h.blocks.setNow(nowFn)
	h.SweepBlocks()
	// Pairing approval refuses a blocked principal or handle before it mints a token.
	h.pairing.blockedPairing = func(principal, handle string) (Block, bool) {
		return h.blocks.BlockedIdentity("", principal, handle)
	}
	return h
}

// paneRateOrDefault resolves Config.PaneRateBytesPerSec: zero defaults to 64 KiB/s, negative disables (0).
func paneRateOrDefault(rate int) int {
	if rate == 0 {
		return DefaultPaneRateBytesPerSec
	}
	if rate < 0 {
		return 0
	}
	return rate
}

// paneBurstOrDefault resolves Config.PaneBurstBytes: non-positive uses the default burst, raised to the
// resolved rate so a sustained-rate second always fits.
func paneBurstOrDefault(burst, rate int) int {
	if burst <= 0 {
		burst = DefaultPaneBurstBytes
	}
	if r := paneRateOrDefault(rate); r > 0 && burst < r {
		burst = r
	}
	return burst
}

func durationOrDefault(d, def time.Duration) time.Duration {
	if d == 0 {
		return def
	}
	return d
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
	return h.registerProducer(hello, authBound, verifiedMUD, streamMinDelay, mudcast.VisibilityPublic, nil)
}

// registerProducer registers or resumes a stream with the visibility bound to the
// caller's grant. visibility is hub-side publication state: it comes from the
// approved pairing grant (public for an unauthenticated hub), never from the
// producer's hello, and a resume keeps the stream's existing visibility.
func (h *Hub) registerProducer(hello mudcast.HelloMessage, authBound, verifiedMUD bool, streamMinDelay int, visibility string, lease *producerLease) (mudcast.WelcomeMessage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if lease != nil && authBound && !h.tokenStillValid(lease.token) {
		return mudcast.WelcomeMessage{}, ErrUnauthorized
	}
	principal := ""
	if lease != nil {
		principal = lease.principal
	}
	now := h.nowFn().UTC()
	s, err := h.applyHelloLocked(hello, hello.Meta.StreamID, authBound, verifiedMUD, streamMinDelay, mudcast.NormalizeVisibility(visibility), principal, now)
	if err != nil {
		return mudcast.WelcomeMessage{}, err
	}

	s.producer = lease
	watchURL := "/?stream=" + url.QueryEscape(s.meta.StreamID)
	if h.publicBaseURL != "" {
		watchURL = h.publicBaseURL + watchURL
	}

	return mudcast.WelcomeMessage{
		Type:             "welcome",
		LastSeq:          s.highestIngestSeqLocked(),
		Protocol:         mudcast.ProtocolVersion,
		StreamID:         s.meta.StreamID,
		SessionID:        s.activeSessionID,
		EffectiveDelay:   s.ingestDelay,
		WatchURL:         watchURL,
		MaxFrameBytes:    mudcast.MaxFrameBytes,
		HeartbeatSec:     15,
		AcceptedProfiles: cloneStrings(s.meta.Capabilities.Profiles),
	}, nil
}

// applyHelloLocked creates, replaces or resumes a stream for both WS and batch transports.
// It validates everything before mutating so a rejected hello leaves the stream untouched.
// visibility applies to a new or replaced stream only (a resume keeps the stream's own).
func (h *Hub) applyHelloLocked(hello mudcast.HelloMessage, streamID string, authBound, verifiedMUD bool, streamMinDelay int, visibility, principal string, now time.Time) (*stream, error) {
	meta := hello.Meta
	if strings.TrimSpace(meta.StreamID) == "" {
		meta.StreamID = streamID
	}
	meta = normalizeMeta(meta, now)
	// The operator's block is the first refusal after normalisation: nothing
	// below creates, replaces or resumes a blocked broadcast, whatever path
	// (public API, WS hello or batch) reached this point.
	if _, blocked := h.blocks.BlockedIdentity(meta.StreamID, principal, meta.Broadcaster); blocked {
		return nil, ErrBlocked
	}
	if meta.StreamID == "" || len(meta.StreamID) > 256 || len(meta.SessionID) > 256 || meta.DelaySec > attest.MaxMinDelaySec || meta.DelaySec < 0 || streamMinDelay > attest.MaxMinDelaySec || h.minDelaySec > attest.MaxMinDelaySec {
		return nil, ErrInvalidHello
	}
	if err := validateMetaSizes(meta, hello.Attestation); err != nil {
		return nil, err
	}

	verified := verifiedMUD || (h.AllowDevVerified && meta.Capabilities.VerifiedMUD)
	meta.Capabilities.VerifiedMUD = verified

	floorDelay := max(h.minDelaySec, max(streamMinDelay, 0))
	effDelay := max(meta.DelaySec, floorDelay, 0)

	s, exists := h.streams[meta.StreamID]
	if !exists && len(h.streams) >= h.maxStreams {
		return nil, ErrCapacity
	}
	if exists && s.authBound && !authBound {
		return nil, ErrUnauthorized
	}
	if exists && principal != "" && s.principal != "" && s.principal != principal {
		return nil, ErrUnauthorized
	}

	isResume := exists && (hello.ResumeFromSeq > 0 || (hello.Meta.SessionID != "" && meta.SessionID == s.activeSessionID))
	if !isResume {
		meta.Capabilities.DelayEnforced = floorDelay > 0
		ns := newStream(meta, floorDelay, effDelay, now, h.paneRatePerSec, h.paneBurstBytes)
		ns.authBound = authBound
		ns.principal = principal
		ns.visibility = visibility
		if exists {
			// New broadcast session on the same stream_id: keep viewers and resync them. The old session's
			// unpublished content is discarded, never published under the new session's metadata.
			ns.viewers = s.viewers
		}
		h.streams[meta.StreamID] = ns
		if exists {
			snap := ns.initSnapshotLocked(now)
			ns.broadcastLocked(mudcast.WatchEnvelope{Type: "init", Init: &snap})
		}
		return ns, nil
	}

	// Resume: identity must be unchanged.
	if !sameIdentity(s.meta, meta) {
		return nil, ErrInconsistentResume
	}

	s.lastActive = now
	if hello.Meta.SessionID != "" {
		s.activeSessionID = meta.SessionID
	}
	// A sessionless hello keeps the stream's existing session, so a later identical opening batch (whose
	// derived session is the active one) still resumes instead of replacing the stream.
	if authBound {
		s.authBound = true
		if s.principal == "" {
			s.principal = principal
		}
	}
	s.minDelaySec = max(s.minDelaySec, floorDelay)

	// More restrictive consent, privacy labels and identity downgrades apply immediately; less restrictive
	// changes are never granted by a resume (the producer must start a new session).
	s.meta.Retention.AllowClips = s.meta.Retention.AllowClips && meta.Retention.AllowClips
	s.meta.Retention.AllowVOD = s.meta.Retention.AllowVOD && meta.Retention.AllowVOD
	s.meta.Capabilities.VerifiedMUD = s.meta.Capabilities.VerifiedMUD && verified
	s.meta.Capabilities.PrivacyMode = weakerPrivacy(s.meta.Capabilities.PrivacyMode, meta.Capabilities.PrivacyMode)
	s.meta.Capabilities.DelayEnforced = s.minDelaySec > 0

	// A resume may raise but never lower the ingest delay (decreases require an explicit status frame), so a
	// repeated or retried hello cannot undo a delay raised mid-stream.
	newDelay := max(s.ingestDelay, effDelay, s.minDelaySec)
	delayChanged := newDelay != s.ingestDelay
	s.raiseDelayLocked(newDelay, now)
	s.exitPending = false
	wasLive := s.ingestState == StateLive
	s.ingestState = StateLive
	s.disconnectedAt = time.Time{}
	if delayChanged || !wasLive {
		if s.ingestDelay > 0 || s.pendingLen() > 0 {
			delayCopy := s.ingestDelay
			s.enqueueControlStatusLocked(statusWire{DelaySec: &delayCopy, State: StateLive}, now)
		} else {
			s.state = StateLive
			s.endedAt = time.Time{}
			s.endRecorded = false
		}
	}
	return s, nil
}

func sameIdentity(a, b mudcast.StreamMeta) bool {
	return strings.EqualFold(a.MUD, b.MUD) &&
		strings.EqualFold(a.Broadcaster, b.Broadcaster) &&
		a.BroadcasterType == b.BroadcasterType &&
		strings.EqualFold(a.Character, b.Character)
}

func privacyRank(mode string) int {
	switch mode {
	case mudcast.PrivacyStructural:
		return 2
	case mudcast.PrivacyHeuristic:
		return 1
	default:
		return 0
	}
}

func weakerPrivacy(a, b string) string {
	if privacyRank(b) < privacyRank(a) {
		if b == "" {
			return mudcast.PrivacyNone
		}
		return b
	}
	return a
}

func maskRank(mask string) int {
	switch mask {
	case mudcast.MaskBlackout:
		return 2
	case mudcast.MaskMap:
		return 1
	default:
		return 0
	}
}

// IngestFrame accepts a single frame into a stream's unpublished pending queue (or triggers immediate panic purge).
// Returns (accepted, deduplicated, error). ErrPendingOverflow reports a frame rejected (fail-closed) because the
// delay queue is full; the producer should retry later.
func (h *Hub) IngestFrame(streamID, sessionID string, f mudcast.Frame) (bool, bool, error) {
	return h.ingestProducerFrame(streamID, sessionID, f, nil)
}

func (h *Hub) ingestProducerFrame(streamID, sessionID string, f mudcast.Frame, lease *producerLease) (bool, bool, error) {
	if len(f.Data) > mudcast.MaxFrameBytes {
		return false, false, ErrFrameTooLarge
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return false, false, ErrStreamNotFound
	}
	if s.activeSessionID != sessionID || (lease != nil && lease != s.producer) {
		return false, false, ErrStaleSession
	}
	now := h.nowFn().UTC()
	return s.ingestFrameLocked(f, now, max(h.minDelaySec, s.minDelaySec))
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
	return h.ingestAuthorizedBatch(req, authBound, verifiedMUD, streamMinDelay, mudcast.VisibilityPublic, "", "")
}

// ingestAuthorizedBatch is ingestBatch for a bearer-authenticated producer: visibility is
// the grant's (public when there is no grant), so an unlisted token can only ever
// register unlisted streams whatever its hello claims.
func (h *Hub) ingestAuthorizedBatch(req mudcast.BatchRequest, authBound, verifiedMUD bool, streamMinDelay int, visibility, token, principal string) (mudcast.BatchAck, error) {
	for _, f := range req.Frames {
		if len(f.Data) > mudcast.MaxFrameBytes {
			return mudcast.BatchAck{}, ErrFrameTooLarge
		}
	}

	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" && req.Hello != nil {
		streamID = strings.TrimSpace(req.Hello.Meta.StreamID)
	}
	if streamID == "" || len(req.BatchID) > 256 || (req.Hello != nil && req.Hello.Meta.StreamID != "" && req.Hello.Meta.StreamID != streamID) {
		return mudcast.BatchAck{}, ErrInvalidHello
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if token != "" && !h.tokenStillValid(token) {
		return mudcast.BatchAck{}, ErrUnauthorized
	}
	now := h.nowFn().UTC()
	s, exists := h.streams[streamID]
	if exists && s.authBound && !authBound {
		return mudcast.BatchAck{}, ErrUnauthorized
	}
	if exists && principal != "" && s.principal != "" && s.principal != principal {
		return mudcast.BatchAck{}, ErrUnauthorized
	}

	// Deduplicate retried batches BEFORE any hello mutation. The retry key is (stream, session, batch_id);
	// a hello without any session id uses the batch id alone as the retry key.
	if exists && req.BatchID != "" {
		if _, seen := s.seenBatchSet[req.BatchID]; seen {
			sess := req.SessionID
			if sess == "" && req.Hello != nil {
				sess = req.Hello.Meta.SessionID
			}
			if sess == "" || sess == s.activeSessionID {
				return mudcast.BatchAck{
					BatchID:        req.BatchID,
					Deduplicated:   len(req.Frames),
					HighestSeq:     s.highestIngestSeqLocked(),
					EffectiveDelay: s.ingestDelay,
				}, nil
			}
		}
	}

	if req.Hello != nil {
		hello := *req.Hello
		if hello.Meta.SessionID == "" {
			hello.Meta.SessionID = req.SessionID
		}
		if hello.Meta.SessionID == "" && req.BatchID != "" && hello.ResumeFromSeq == 0 {
			// Sessionless opening batch: derive a stable session from the whole request so that retrying the
			// identical body resumes the stream. A partially rejected opening batch is deliberately not recorded
			// as seen (so it stays retryable); without a stable session its retry was treated as a new broadcast:
			// the stream was replaced, its published history dropped and its already-queued frames re-queued
			// from scratch under a fresh mask.
			hello.Meta.SessionID = h.derivedSessionID(&req)
		}
		ns, err := h.applyHelloLocked(hello, streamID, authBound, verifiedMUD, streamMinDelay, mudcast.NormalizeVisibility(visibility), principal, now)
		if err != nil {
			return mudcast.BatchAck{}, err
		}
		s, exists = ns, true
	}
	if !exists {
		return mudcast.BatchAck{}, ErrStreamNotFound
	}
	if req.Hello == nil && s.activeSessionID != req.SessionID {
		return mudcast.BatchAck{}, ErrStaleSession
	}

	s.lastActive = now
	ack := mudcast.BatchAck{BatchID: req.BatchID}
	streamFloor := max(h.minDelaySec, s.minDelaySec)
	var firstErr error
	// After a retryable overflow, later frames must not advance any pane cursor, or the retry would deduplicate
	// (and silently lose) the rejected frame. Only restrictions and panic are still applied.
	var overflowErr error
	for _, f := range req.Frames {
		if overflowErr != nil && f.Code != mudcast.CodePanic {
			s.droppedFrames++
			s.applyRestrictionLocked(f, now, streamFloor)
			continue
		}
		accepted, dedup, err := s.ingestFrameLocked(f, now, streamFloor)
		if accepted {
			ack.Accepted++
		}
		if dedup {
			ack.Deduplicated++
		}
		switch {
		case f.Code == mudcast.CodePanic && accepted:
			overflowErr = nil // the panic purged the rejected content too; it must not be retried
		case errors.Is(err, ErrPendingOverflow), errors.Is(err, ErrPaneRateLimited):
			overflowErr = err // hold later frames too, so a rate-rejected seq is not skipped by a gap
		case err != nil && firstErr == nil:
			firstErr = err
		}
	}
	if overflowErr != nil {
		firstErr = overflowErr // report as retryable; permanent errors resurface on the retry
	}
	// Only remember fully accepted batches: a partially rejected batch must be retryable (accepted frames
	// with seq > 0 are then deduplicated per pane).
	if req.BatchID != "" && firstErr == nil {
		s.recordBatchIDLocked(req.BatchID)
	}
	ack.EffectiveDelay = s.ingestDelay
	ack.HighestSeq = s.highestIngestSeqLocked()
	return ack, firstErr
}

// MarkProducerDisconnected marks a stream as reconnecting unless an exit frame has already been received/published
// or sessionID does not match the active producer session. When ingestDelay > 0, the state transition is queued on
// the single publication timeline instead of mutating published state at t_now.
func (h *Hub) MarkProducerDisconnected(streamID, sessionID string) {
	h.disconnectProducer(streamID, sessionID, nil)
}

func (h *Hub) disconnectProducer(streamID, sessionID string, lease *producerLease) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return
	}
	if s.activeSessionID != sessionID || (lease != nil && lease != s.producer) {
		return
	}
	s.producer = nil
	if s.state == StateEnded || s.exitPending || s.ingestState != StateLive {
		return
	}
	now := h.nowFn().UTC()
	s.ingestState = StateReconnecting
	s.disconnectedAt = now
	if s.ingestDelay > 0 || s.pendingLen() > 0 {
		s.enqueueControlStatusLocked(statusWire{State: StateReconnecting}, now)
		return
	}
	s.state = StateReconnecting
}

// Flush advances every stream's single publication timeline to t_pub = now - effective_delay.
// Only frames with publishAt <= now transition into consumer-facing state and fan out to viewers.
// It also ends streams whose producer exceeded the reconnect grace and evicts long-ended streams.
func (h *Hub) Flush(now time.Time) {
	now = now.UTC()
	h.maybeSweepIdleRateBuckets(now)

	var liveEvents []mudcast.StreamSummary
	var activities []broadcastActivity
	var publicBaseURL string

	h.mu.Lock()
	publicBaseURL = h.publicBaseURL
	for id, s := range h.streams {
		if s.needsPublicInit && s.isPublicLocked(now) {
			s.needsPublicInit = false
			if len(s.viewers) > 0 {
				snap := s.initSnapshotLocked(now)
				s.broadcastLocked(mudcast.WatchEnvelope{Type: "init", Init: &snap})
			}
		}
		if s.ingestState == StateLive && s.producer == nil && now.Sub(s.lastActive) >= batchIdleTimeout {
			s.ingestState = StateReconnecting
			s.disconnectedAt = now
			s.enqueueControlStatusLocked(statusWire{State: StateReconnecting}, now)
		}
		if h.reconnectGrace > 0 && s.ingestState == StateReconnecting && !s.disconnectedAt.IsZero() &&
			now.Sub(s.disconnectedAt) >= h.reconnectGrace {
			s.ingestState = StateEnded
			s.exitPending = true
			s.enqueueControlStatusLocked(statusWire{State: StateEnded}, now)
		}

		s.flushLocked(now, max(h.minDelaySec, s.minDelaySec))

		if h.endedStreamTTL > 0 && s.state == StateEnded && s.pendingLen() == 0 && len(s.viewers) == 0 &&
			!s.endedAt.IsZero() && now.Sub(s.endedAt) >= h.endedStreamTTL {
			delete(h.streams, id)
			continue
		}

		if h.webhooks != nil && !s.liveWebhookSent && s.state == StateLive && s.mask != mudcast.MaskBlackout &&
			s.isPublicLocked(now) && !s.unlisted() {
			s.liveWebhookSent = true
			liveEvents = append(liveEvents, s.summaryLocked())
		}

		// Directory ranking activity: a verified stream that has actually
		// published frames counts as broadcast activity for its game — at
		// its first publication and again at its published end, so the
		// recorded time tracks the latest broadcast. Streams that never
		// publish (still in the delay ring, panicked unpublished, or ended
		// frame-less) record nothing. Neither does an unlisted stream: the
		// recorded time is served by GET /v1/muds and promotes the game in
		// the directory's "recently streamed" tier (RankForDisplay), so
		// recording it would publish that someone broadcast that game, and
		// when, against the broadcaster's unlisted choice. Like the webhook
		// above, activity is a promotion surface and unlisted stays off it.
		// Collected here, written after unlock.
		if h.directory != nil && s.meta.Capabilities.VerifiedMUD && s.isPublicLocked(now) && !s.unlisted() &&
			len(s.publishedFrames)-s.publishedHead > 0 {
			if slug := strings.ToLower(strings.TrimSpace(s.meta.MUD)); slug != "" {
				if !s.broadcastRecorded {
					s.broadcastRecorded = true
					activities = append(activities, broadcastActivity{
						slug: slug,
						at:   time.UnixMilli(s.publishedTimes[s.publishedHead]).UTC(),
					})
				}
				if s.state == StateEnded && !s.endRecorded && !s.endedAt.IsZero() {
					s.endRecorded = true
					activities = append(activities, broadcastActivity{slug: slug, at: s.endedAt})
				}
			}
		}
	}
	h.mu.Unlock()

	for _, ev := range liveEvents {
		h.webhooks.EmitStreamLive(ev, publicBaseURL, now)
	}
	h.recordBroadcastActivity(activities)
}

// broadcastActivity is one hub-observed published-broadcast fact queued by
// Flush for the directory store. Times are hub-clock publication times,
// never producer-supplied.
type broadcastActivity struct {
	slug string
	at   time.Time
}

// recordBroadcastActivity persists collected activity after the hub lock is
// released (the store flushes to disk). It is best-effort ranking data: a
// store failure must never delay or fail publication, and the per-stream
// flags in Flush already prevent a retry storm — the next broadcast of the
// same game records again.
func (h *Hub) recordBroadcastActivity(activities []broadcastActivity) {
	if h.directory == nil {
		return
	}
	for _, a := range activities {
		_, _, _ = h.directory.RecordBroadcast(a.slug, a.at)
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

	if len(s.viewers) >= maxStreamViewers {
		return nil, mudcast.InitSnapshot{}, ErrCapacity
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
	if s.viewers[v.id] != v {
		return mudcast.InitSnapshot{}, false
	}

	for drained := false; !drained; {
		select {
		case <-v.ch:
		default:
			drained = true
		}
	}
	v.needsResync.Store(false)
	return s.initSnapshotLocked(h.nowFn().UTC()), true
}

// Snapshot returns the current delayed (<= t_pub) InitSnapshot for streamID. Before the stream's hub-clock
// publication start the snapshot carries only the stream id, terminal size and capability labels with
// state "starting".
func (h *Hub) Snapshot(streamID string) (mudcast.InitSnapshot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok {
		return mudcast.InitSnapshot{}, ErrStreamNotFound
	}
	return s.initSnapshotLocked(h.nowFn().UTC()), nil
}

// Streams returns directory summaries strictly from published (<= t_pub) state. Streams that have not reached
// their hub-clock publication start are omitted, and so is every unlisted stream: the directory, the Watch
// page, the live badge and the /live and /@ redirects all read this list, so an unlisted broadcast never
// reaches a discovery or promotion surface through it.
func (h *Hub) Streams() []mudcast.StreamSummary {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.nowFn().UTC()
	out := make([]mudcast.StreamSummary, 0, len(h.streams))
	for _, s := range h.streams {
		if !s.isPublicLocked(now) || s.unlisted() {
			continue
		}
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

func (s *stream) isPublicLocked(now time.Time) bool {
	return !now.Before(s.publicAt)
}

// unlisted reports whether the broadcast was approved as unlisted (link-only).
func (s *stream) unlisted() bool {
	return s.visibility == mudcast.VisibilityUnlisted
}

// StreamByID returns the published (<= t_pub) summary of one stream its caller
// already holds the id of. Unlike Streams it includes an unlisted stream: the
// share link is the capability, and a viewer following it needs the title,
// retention and visibility the Watch page shows. Before the publication start
// the stream does not exist to consumers (ErrStreamNotFound).
func (h *Hub) StreamByID(streamID string) (mudcast.StreamSummary, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s, ok := h.streams[streamID]
	if !ok || !s.isPublicLocked(h.nowFn().UTC()) {
		return mudcast.StreamSummary{}, ErrStreamNotFound
	}
	return s.summaryLocked(), nil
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
		Agent:           maskedAgentMeta(s.meta.Agent, s.mask),
		Capabilities:    cloneCapabilities(s.meta.Capabilities),
		EffectiveDelay:  s.effectiveDelay,
		State:           s.state,
		ViewerCount:     len(s.viewers),
		RoomName:        roomName,
		ZoneName:        zoneName,
		StartedAt:       s.meta.StartedAt,
		Visibility:      s.visibilityLabel(),
	}
}

// visibilityLabel is the honest consumer-facing visibility: public unless the
// stream was approved unlisted. Empty (pre-approval / dev hub) reads as public.
func (s *stream) visibilityLabel() string {
	if s.unlisted() {
		return mudcast.VisibilityUnlisted
	}
	return mudcast.VisibilityPublic
}

// ExportClip returns the .mcast header and published (<= t_pub) frames for streamID.
// Returns ErrClipsDisabled if meta.Retention.AllowClips is false, and ErrStreamNotFound before the stream's
// hub-clock publication start. Returned frames share immutable payload bytes with the hub's ring and must
// not be modified in place.
func (h *Hub) ExportClip(streamID string) (mudcast.McastHeader, []mudcast.Frame, error) {
	header, frames, _, err := h.exportWindow(streamID)
	return header, frames, err
}

// Resolve consent and history in one lock acquisition for both downloads
// and saves. Producer delta timestamps alone cannot enforce retention.
func (h *Hub) exportWindow(streamID string) (mudcast.McastHeader, []mudcast.Frame, bool, error) {
	window := currentClipLimits().noVODWindow

	h.mu.Lock()

	s, ok := h.streams[streamID]
	if !ok || !s.isPublicLocked(h.nowFn().UTC()) {
		h.mu.Unlock()
		return mudcast.McastHeader{}, nil, false, ErrStreamNotFound
	}
	if !s.meta.Retention.AllowClips {
		h.mu.Unlock()
		return mudcast.McastHeader{}, nil, false, ErrClipsDisabled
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
		Agent:           maskedAgentMeta(s.meta.Agent, s.mask),
		Capabilities:    cloneCapabilities(s.meta.Capabilities),
		Term:            s.meta.Term,
		StartedAt:       s.meta.StartedAt,
		Title:           s.meta.Title,
	}
	if s.unlisted() {
		// The file says where it came from: a clip cut from an unlisted stream is
		// itself unlisted and is never placed on a clip list.
		header.Visibility = mudcast.VisibilityUnlisted
	}

	start := s.publishedHead
	allowVOD := s.meta.Retention.AllowVOD
	if !allowVOD {
		cutoff := h.nowFn().UTC().Add(-window).UnixMilli()
		for start < len(s.publishedTimes) && s.publishedTimes[start] < cutoff {
			start++
		}
	}
	// Copy the frame structs (payloads are immutable and shared) under the lock, then release it for the
	// O(n) window trim and mask filter below. A bare slice header cannot be taken outside the lock: the
	// published ring mutates its backing array in place on eviction and compaction, which would corrupt
	// or race with an exported view.
	frames := append([]mudcast.Frame(nil), s.publishedFrames[start:]...)
	live := len(s.publishedFrames) - s.publishedHead
	mask := s.mask
	h.mu.Unlock()

	if !allowVOD {
		frames = trimFramesToRecentWindow(frames, window)
	}
	// trimmed reports only the retention window, so it is computed before masking.
	trimmed := len(frames) != live
	// The current published mask also covers history: a clip never shows what a late joiner cannot see.
	return header, maskClipFrames(frames, mask), trimmed, nil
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

func newStream(meta mudcast.StreamMeta, minDelaySec, effectiveDelay int, now time.Time, paneRatePerSec, paneBurstBytes int) *stream {
	publicAt := now.Add(time.Duration(effectiveDelay) * time.Second)
	return &stream{
		meta:             meta,
		minDelaySec:      minDelaySec,
		effectiveDelay:   effectiveDelay,
		activeSessionID:  meta.SessionID,
		ingestDelay:      effectiveDelay,
		lastPublishAt:    publicAt,
		ingestHighestSeq: make(map[string]uint64),
		paneRatePerSec:   paneRatePerSec,
		paneBurstBytes:   paneBurstBytes,
		seenBatchSet:     make(map[string]struct{}),
		ingestMask:       mudcast.MaskNone,
		ingestState:      StateLive,
		publicAt:         publicAt, lastActive: now, needsPublicInit: effectiveDelay > 0,
		publishedAt: now.Add(-time.Duration(effectiveDelay) * time.Second),
		mask:        mudcast.MaskNone,
		state:       StateLive,
		gmcpLatest:  make(map[string]json.RawMessage),
		viewers:     make(map[uint64]*Viewer),
	}
}

func (s *stream) pendingLen() int {
	return len(s.pending) - s.pendingHead
}

// paneRateAllowLocked charges n content bytes to pane's token bucket (hub clock, lazily refilled).
// Callers invoke it only for frames that will actually be queued: blackout/map-suppressed content,
// privacy controls, panic, exit and resize are exempt and never charged. A rejection is fail-closed:
// droppedFrames is incremented and the caller must not consume the frame's seq, so a retry after refill
// is accepted rather than deduplicated. The bucket map is bounded by MaxIngestPanes like the seq trackers.
func (s *stream) paneRateAllowLocked(pane string, n int, now time.Time) error {
	if s.paneRatePerSec <= 0 {
		return nil
	}
	burst := s.paneBurstBytes
	if burst <= 0 {
		burst = s.paneRatePerSec
	}
	if s.paneRates == nil {
		s.paneRates = make(map[string]*paneRateBucket)
	}
	b, ok := s.paneRates[pane]
	if !ok {
		if len(s.paneRates) >= MaxIngestPanes {
			s.droppedFrames++
			return ErrTooManyPanes
		}
		b = &paneRateBucket{tokens: float64(burst), last: now}
		s.paneRates[pane] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = min(float64(burst), b.tokens+elapsed*float64(s.paneRatePerSec))
		b.last = now
	}
	if float64(n) > b.tokens {
		s.droppedFrames++
		return ErrPaneRateLimited
	}
	b.tokens -= float64(n)
	return nil
}

func (s *stream) nextPublishAtLocked(now time.Time) time.Time {
	publishAt := now.Add(time.Duration(s.ingestDelay) * time.Second)
	if publishAt.Before(s.lastPublishAt) {
		publishAt = s.lastPublishAt
	}
	s.lastPublishAt = publishAt
	return publishAt
}

func (s *stream) enqueueLocked(f mudcast.Frame, now time.Time) {
	s.pendingBytes += len(f.Data)
	s.pending = append(s.pending, pendingFrame{ingestedAt: now, publishAt: s.nextPublishAtLocked(now), frame: f})
}

// enqueueControlStatusLocked queues a hub-generated status on the publication timeline. Hub controls are
// bounded by construction (state transitions) and are never rejected.
func (s *stream) enqueueControlStatusLocked(st statusWire, now time.Time) {
	payload, _ := json.Marshal(st)
	if s.pendingLen() >= MaxPendingFrames+MaxPendingControlReserve {
		// A producer repeatedly reconnecting cannot grow the reserved control queue.
		// Discard unpublished content and fail closed instead of evicting a mask.
		s.purgePendingLocked()
		s.ingestMask = mudcast.MaskBlackout
		st.Mask = mudcast.MaskBlackout
		payload, _ = json.Marshal(st)
	}
	s.enqueueLocked(mudcast.Frame{
		Code: mudcast.CodeStatus,
		Pane: mudcast.DefaultPane,
		Data: payload,
	}, now)
}

func (s *stream) purgePendingLocked() {
	s.pendingBytes = 0
	clear(s.pending)
	s.pending = s.pending[:0]
	s.pendingHead = 0
}

// ingestFrameLocked applies ingest-side privacy state, then queues the frame on the publication timeline.
func (s *stream) ingestFrameLocked(f mudcast.Frame, now time.Time, minDelaySec int) (accepted bool, dedup bool, err error) {
	pane := f.EffectivePane()

	if f.Code == mudcast.CodePanic {
		// Panic is never deduplicated or pane-limited: a reused session or restarted producer may resend a low
		// seq, and re-purging is always safe. It immediately wipes the unpublished queue [t_pub, t_now],
		// switches the published mask to blackout, and notifies viewers directly. The purge is global, so an
		// oversized pane name is never retained as a sequence key; it simply does not advance the cursor.
		if f.Seq > s.ingestHighestSeq[pane] && len(pane) <= maxPaneBytes {
			if _, ok := s.ingestHighestSeq[pane]; ok || len(s.ingestHighestSeq) < MaxIngestPanes {
				s.ingestHighestSeq[pane] = f.Seq
			}
		}
		s.purgePendingLocked()
		s.flushNow = now
		s.exitPending = false
		s.ingestMask = mudcast.MaskBlackout
		s.mask = mudcast.MaskBlackout
		s.clearRoomLocked()
		s.recentAgent = nil

		payload, _ := json.Marshal(mudcast.StatusPayload{Mask: mudcast.MaskBlackout})
		// This status bypasses the publication horizon, so it is entirely hub-generated: no producer seq, pane,
		// time offset or reason. Seq 0 ("unnumbered") is always applied by consumers, and the published cursor
		// does not move. The producer ack still echoes the original seq.
		s.publishFrameLocked(mudcast.Frame{
			Code: mudcast.CodeStatus,
			Pane: mudcast.DefaultPane,
			Data: payload,
		})
		// The purge may have dropped a queued lifecycle or delay transition. Queue a content-free replacement
		// so published state still catches up (otherwise a purged exit leaves the stream "live" forever).
		if s.ingestState != s.state || s.ingestDelay != s.effectiveDelay {
			delayCopy := s.ingestDelay
			s.exitPending = s.ingestState == StateEnded
			s.enqueueControlStatusLocked(statusWire{DelaySec: &delayCopy, State: s.ingestState}, now)
		}
		return true, false, nil
	}

	if f.Seq > 0 {
		highest, ok := s.ingestHighestSeq[pane]
		if !ok && len(s.ingestHighestSeq) >= MaxIngestPanes {
			s.droppedFrames++
			return false, false, ErrTooManyPanes
		}
		if ok && f.Seq <= highest {
			return false, true, nil
		}
	}
	markSeq := func() {
		if f.Seq > 0 {
			s.ingestHighestSeq[pane] = f.Seq
		}
	}

	s.lastActive = now
	if len(f.Pane) > maxPaneBytes || len(f.Code) > maxCodeBytes || f.DtMS < 0 || f.DtMS > 86400000 {
		return false, false, ErrInvalidHello
	}
	pendingN := s.pendingLen()
	controlCapFull := pendingN >= MaxPendingFrames+MaxPendingControlReserve || s.pendingBytes+len(f.Data) > maxPendingBytes+65536

	switch f.Code {
	case mudcast.CodeStatus:
		var st statusWire
		// Fail closed: a control the hub cannot interpret (bad JSON, wrong type, unknown mask) must not be
		// acknowledged, or the producer would believe a privacy change took effect.
		if json.Unmarshal(f.Data, &st) != nil {
			return false, false, ErrInvalidHello
		}
		if st.DelaySec != nil && (*st.DelaySec < 0 || *st.DelaySec > attest.MaxMinDelaySec) {
			return false, false, ErrInvalidHello
		}
		validMask := isMask(st.Mask)
		if st.Mask != "" && !validMask {
			return false, false, ErrInvalidHello
		}
		tightens := validMask && maskRank(st.Mask) > maskRank(s.ingestMask)
		// Delay increases take effect at ingest even if the frame itself cannot be queued (fail closed).
		if st.DelaySec != nil && *st.DelaySec >= 0 {
			s.raiseDelayLocked(max(*st.DelaySec, minDelaySec), now)
		}
		if tightens {
			// Privacy-tightening transitions are always queued (bounded: each one must be preceded by a
			// loosening transition, which is subject to the cap).
			s.ingestMask = st.Mask
			if st.Mask == mudcast.MaskMap || st.Mask == mudcast.MaskBlackout {
				// Agent frames still in the delay ring were queued before the
				// tightening and may name the room being hidden; drop them now
				// rather than publish them ahead of this status frame.
				s.scrubPendingAgentLocked()
			}
		} else if controlCapFull {
			s.droppedFrames++
			return false, false, ErrPendingOverflow
		} else if validMask {
			s.ingestMask = st.Mask
		}
		if st.DelaySec != nil && *st.DelaySec >= 0 {
			s.ingestDelay = max(*st.DelaySec, minDelaySec)
		}
		switch st.State {
		case "stopped", StateEnded:
			s.ingestState = StateEnded
			s.exitPending = true
		case StateLive:
			s.ingestState = StateLive
		}
		markSeq()
		s.enqueueLocked(cloneFrame(f), now)
		return true, false, nil

	case mudcast.CodeExit, mudcast.CodeResize:
		if controlCapFull {
			s.droppedFrames++
			return false, false, ErrPendingOverflow
		}
		if f.Code == mudcast.CodeExit {
			s.exitPending = true
			s.ingestState = StateEnded
		}
		markSeq()
		s.enqueueLocked(cloneFrame(f), now)
		return true, false, nil

	case mudcast.CodeOutput, mudcast.CodeAgentTrace, mudcast.CodeMarker:
		if s.ingestMask == mudcast.MaskBlackout {
			markSeq() // consumed and intentionally suppressed; never queued
			return true, false, nil
		}
		if s.ingestMask == mudcast.MaskMap && f.Code == mudcast.CodeAgentTrace {
			// Stricter map rule: an agent decision can name the hidden room in
			// choice/candidates/goal/note, so the whole frame is suppressed at
			// ingest and never enters the pending ring. Output keeps flowing.
			markSeq()
			return true, false, nil
		}

	case mudcast.CodeGMCP:
		if s.ingestMask == mudcast.MaskBlackout {
			markSeq()
			return true, false, nil
		}
		if s.ingestMask == mudcast.MaskMap {
			var gp mudcast.GMCPPayload
			if json.Unmarshal(f.Data, &gp) == nil && isRoomInfo(gp.Pkg) {
				markSeq()
				return true, false, nil
			}
		}
	}

	if pendingN >= MaxPendingFrames || s.pendingBytes+len(f.Data) > maxPendingBytes {
		s.droppedFrames++
		return false, false, ErrPendingOverflow
	}
	// Per-pane byte-rate budget (after suppression and pending-capacity checks, so neither suppressed
	// nor overflow-rejected frames are charged). Rejection leaves the seq unconsumed for retry.
	if err := s.paneRateAllowLocked(pane, len(f.Data), now); err != nil {
		return false, false, err
	}
	markSeq()
	s.enqueueLocked(cloneFrame(f), now)
	return true, false, nil
}

func (s *stream) flushLocked(now time.Time, minDelaySec int) {
	s.flushNow = now
	// Pending publishAt is non-decreasing, so stop at the first future deadline.
	for s.pendingHead < len(s.pending) {
		pf := &s.pending[s.pendingHead]
		if pf.publishAt.After(now) {
			break
		}
		f := pf.frame
		s.pendingBytes -= len(f.Data)
		*pf = pendingFrame{}
		s.pendingHead++
		s.applyPublishedFrameLocked(f, minDelaySec)
	}
	if s.pendingHead == len(s.pending) {
		s.pending = s.pending[:0]
		s.pendingHead = 0
	} else if s.pendingHead >= 1024 && s.pendingHead*2 >= len(s.pending) {
		n := copy(s.pending, s.pending[s.pendingHead:])
		clear(s.pending[n:])
		s.pending = s.pending[:n]
		s.pendingHead = 0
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
					s.clearRoomLocked()
					// The published mask covers history: traces published before
					// the tightening may name the hidden room, so no late
					// joiner (or clip) may still receive them under this mask.
					s.recentAgent = nil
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
				st.State = StateEnded
				modified = true
			}
			if st.State == StateLive || st.State == StateReconnecting || st.State == StateEnded {
				s.setStateLocked(st.State)
			}
			if modified {
				if b, err := json.Marshal(st); err == nil {
					f.Data = b
				}
			}
		}
		s.publishFrameLocked(f)

	case mudcast.CodeOutput:
		if s.mask == mudcast.MaskBlackout {
			return
		}
		var text string
		if err := json.Unmarshal(f.Data, &text); err == nil {
			s.appendScrollbackLocked(text)
		}
		s.publishFrameLocked(f)

	case mudcast.CodeGMCP:
		if s.mask == mudcast.MaskBlackout {
			return
		}
		var gp mudcast.GMCPPayload
		if err := json.Unmarshal(f.Data, &gp); err != nil {
			return
		}
		if s.mask == mudcast.MaskMap && isRoomInfo(gp.Pkg) {
			return
		}
		if len(gp.Data) > MaxGMCPValueBytes {
			// Too large to retain: drop the superseded value rather than serve it to late joiners as current.
			delete(s.gmcpLatest, gp.Pkg)
			if isRoomInfo(gp.Pkg) {
				s.clearRoomLocked()
			}
		} else if gp.Pkg != "" && len(gp.Pkg) <= maxGMCPPkgBytes {
			if isRoomInfo(gp.Pkg) {
				s.clearRoomLocked() // replaces any earlier spelling, name and zone
			}
			if _, exists := s.gmcpLatest[gp.Pkg]; exists || len(s.gmcpLatest) < MaxGMCPKeys {
				s.gmcpLatest[gp.Pkg] = cloneRaw(gp.Data)
				if isRoomInfo(gp.Pkg) {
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
		s.publishFrameLocked(f)

	case mudcast.CodeAgentTrace:
		if s.mask == mudcast.MaskBlackout || s.mask == mudcast.MaskMap {
			// Never stored, fanned out or clipped while location is masked.
			return
		}
		var tr mudcast.AgentTracePayload
		if len(f.Data) <= MaxAgentTraceBytes && json.Unmarshal(f.Data, &tr) == nil {
			s.recentAgent = append(s.recentAgent, tr)
			if len(s.recentAgent) > MaxRecentAgent {
				copy(s.recentAgent, s.recentAgent[len(s.recentAgent)-MaxRecentAgent:])
				s.recentAgent = s.recentAgent[:MaxRecentAgent]
			}
		}
		s.publishFrameLocked(f)

	case mudcast.CodeMarker:
		if s.mask == mudcast.MaskBlackout {
			return
		}
		s.publishFrameLocked(f)

	case mudcast.CodeExit:
		s.setStateLocked(StateEnded)
		s.exitPending = false
		s.publishFrameLocked(f)

	default:
		// Resize and unknown optional frame codes pass through cleanly.
		s.publishFrameLocked(f)
	}
}

func (s *stream) setStateLocked(state string) {
	if state == StateEnded && s.state != StateEnded {
		s.endedAt = s.flushNow
	}
	if state != StateEnded {
		s.endedAt = time.Time{}
		// A resumed broadcast may publish a fresh end later.
		s.endRecorded = false
	}
	s.state = state
}

// publishFrameLocked appends a frame (whose Data the caller no longer mutates) to the clip ring and fans it
// out. The stored and broadcast frames share immutable payload bytes.
func (s *stream) publishFrameLocked(f mudcast.Frame) {
	s.appendPublishedFrameLocked(f)
	fc := f
	s.broadcastLocked(mudcast.WatchEnvelope{Type: "frame", Frame: &fc})
}

func (s *stream) appendScrollbackLocked(chunk string) {
	if chunk == "" {
		return
	}
	combined := s.scrollbackPartial + chunk
	parts := strings.Split(combined, "\n")
	// Everything before the final element is a complete line terminated by '\n'.
	// A chunk with more lines than the history holds replaces it outright, so lines that would be dropped at
	// once are never appended (and do not leave a huge backing array behind).
	first := max(len(parts)-1-MaxScrollbackLines, 0)
	if first > 0 {
		clear(s.scrollback)
		s.scrollback, s.scrollbackBytes = s.scrollback[:0], 0
	}
	for i := first; i < len(parts)-1; i++ {
		line := strings.TrimSuffix(parts[i], "\r") + "\n"
		s.scrollback = append(s.scrollback, line)
		s.scrollbackBytes += len(line)
	}
	partial := parts[len(parts)-1]
	if len(partial) > MaxScrollbackPartialBytes {
		start := len(partial) - MaxScrollbackPartialBytes
		for start < len(partial) && !utf8.RuneStart(partial[start]) {
			start++
		}
		partial = partial[start:]
	}
	s.scrollbackPartial = strings.Clone(partial) // do not pin the whole chunk in memory

	// Bound the retained history by line count and by total bytes; the oldest complete lines go first.
	drop := 0
	for drop < len(s.scrollback)-1 && (len(s.scrollback)-drop > MaxScrollbackLines || s.scrollbackBytes > MaxScrollbackBytes) {
		s.scrollbackBytes -= len(s.scrollback[drop])
		drop++
	}
	if drop > 0 {
		copy(s.scrollback, s.scrollback[drop:])
		clear(s.scrollback[len(s.scrollback)-drop:])
		s.scrollback = s.scrollback[:len(s.scrollback)-drop]
	}
}

func (s *stream) appendPublishedFrameLocked(f mudcast.Frame) {
	s.publishedTimes = append(s.publishedTimes, s.flushNow.UnixMilli())
	s.publishedFrames = append(s.publishedFrames, f)
	s.publishedBytes += len(f.Data)

	for n := len(s.publishedFrames) - s.publishedHead; n > 0 && (n > MaxPublishedFrames || s.publishedBytes > MaxPublishedBytes); n-- {
		s.publishedBytes -= len(s.publishedFrames[s.publishedHead].Data)
		s.publishedFrames[s.publishedHead] = mudcast.Frame{}
		s.publishedHead++
	}
	// Amortized O(1) compaction instead of shifting the whole ring on every eviction.
	if s.publishedHead > 0 && s.publishedHead*2 >= len(s.publishedFrames) {
		n := copy(s.publishedFrames, s.publishedFrames[s.publishedHead:])
		copy(s.publishedTimes, s.publishedTimes[s.publishedHead:])
		s.publishedTimes = s.publishedTimes[:n]
		clear(s.publishedFrames[n:])
		s.publishedFrames = s.publishedFrames[:n]
		s.publishedHead = 0
	}
	if s.publishedBytes < 0 {
		s.publishedBytes = 0
	}
}

func (s *stream) initSnapshotLocked(now time.Time) mudcast.InitSnapshot {
	if !s.isPublicLocked(now) {
		// Before the hub-clock publication start nothing about the broadcast is public.
		return mudcast.InitSnapshot{
			Meta: mudcast.StreamMeta{
				StreamID:     s.meta.StreamID,
				Term:         s.meta.Term,
				Capabilities: cloneCapabilities(s.meta.Capabilities),
			},
			PublishedAt: now.Add(-time.Duration(s.effectiveDelay) * time.Second),
			// LastSeq stays zero: the producer's cursor is not public yet.
			EffectiveDelay: s.effectiveDelay,
			Mask:           s.mask,
			State:          StateStarting,
			Visibility:     s.visibilityLabel(),
			Scrollback:     []string{},
			GMCPLatest:     map[string]json.RawMessage{},
			ViewerCount:    len(s.viewers),
		}
	}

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
			if s.mask == mudcast.MaskMap && isRoomInfo(k) {
				continue
			}
			gmcpCopy[k] = cloneRaw(v)
		}
	}

	var agentCopy []mudcast.AgentTracePayload
	if len(s.recentAgent) > 0 && s.mask != mudcast.MaskBlackout && s.mask != mudcast.MaskMap {
		agentCopy = make([]mudcast.AgentTracePayload, len(s.recentAgent))
		for i, tr := range s.recentAgent {
			tr.Candidates = cloneStrings(tr.Candidates)
			agentCopy[i] = tr
		}
	}

	meta := s.meta
	meta.Capabilities = cloneCapabilities(s.meta.Capabilities)
	meta.Agent = maskedAgentMeta(s.meta.Agent, s.mask)

	snap := mudcast.InitSnapshot{
		Meta:           meta,
		PublishedAt:    now.Add(-time.Duration(s.effectiveDelay) * time.Second),
		LastSeq:        s.lastSeq,
		EffectiveDelay: s.effectiveDelay,
		Mask:           s.mask,
		State:          s.state,
		Visibility:     s.visibilityLabel(),
		Scrollback:     scrollback,
		GMCPLatest:     gmcpCopy,
		RecentAgent:    agentCopy,
		ViewerCount:    len(s.viewers),
	}
	s.fitSnapshotToBudgetLocked(&snap)
	return snap
}

// snapshotCompressedBytes returns the gzip size of snap marshaled as JSON (0 if it cannot be marshaled).
func snapshotCompressedBytes(snap mudcast.InitSnapshot) int {
	raw, err := json.Marshal(snap)
	if err != nil {
		return 0
	}
	var buf bytes.Buffer
	buf.Grow(len(raw))
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write(raw)
	_ = gw.Close()
	return buf.Len()
}

// fitSnapshotToBudgetLocked trims a snapshot copy until its gzip-compressed JSON fits
// MaxCompressedSnapshotBytes: oldest scrollback lines first (newest retained), then oldest agent
// traces, then largest GMCP values (ties by key, for determinism). Meta, mask and state are never
// trimmed; their producer-supplied sizes are bounded at registration, so the budget is always reachable.
func (s *stream) fitSnapshotToBudgetLocked(snap *mudcast.InitSnapshot) {
	over := func() bool { return snapshotCompressedBytes(*snap) > MaxCompressedSnapshotBytes }
	if !over() {
		return
	}
	for len(snap.Scrollback) > 0 {
		snap.Scrollback = snap.Scrollback[max(1, len(snap.Scrollback)/2):]
		if !over() {
			return
		}
	}
	for len(snap.RecentAgent) > 0 {
		snap.RecentAgent = snap.RecentAgent[max(1, len(snap.RecentAgent)/2):]
		if !over() {
			return
		}
	}
	for len(snap.GMCPLatest) > 0 {
		largest, size := "", -1
		for k, v := range snap.GMCPLatest {
			if len(v) > size || (len(v) == size && k > largest) {
				largest, size = k, len(v)
			}
		}
		delete(snap.GMCPLatest, largest)
		if !over() {
			return
		}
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
	if _, ok := s.seenBatchSet[batchID]; ok {
		return
	}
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

var knownProfiles = map[string]bool{mudcast.ProfileBasic: true, mudcast.ProfileTerminal: true}

func normalizeMeta(meta mudcast.StreamMeta, now time.Time) mudcast.StreamMeta {
	meta.StreamID = strings.TrimSpace(meta.StreamID)
	if meta.SessionID == "" {
		meta.SessionID = fmt.Sprintf("sess-%d", now.UnixNano())
	}
	// Publication timing uses the hub clock; a producer-supplied (possibly backdated) start is ignored.
	meta.StartedAt = now
	if meta.Term.Cols <= 0 {
		meta.Term.Cols = 80
	}
	if meta.Term.Rows <= 0 {
		meta.Term.Rows = 28
	}
	// Accept only profiles this hub implements instead of echoing producer claims.
	profiles := make([]string, 0, len(meta.Capabilities.Profiles))
	seen := map[string]bool{}
	for _, p := range meta.Capabilities.Profiles {
		if knownProfiles[p] && !seen[p] {
			seen[p] = true
			profiles = append(profiles, p)
		}
	}
	if len(profiles) == 0 {
		profiles = []string{mudcast.ProfileBasic}
	}
	meta.Capabilities.Profiles = profiles
	if privacyRank(meta.Capabilities.PrivacyMode) == 0 {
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

// maskedAgentMeta clones agent metadata, withholding the free-text goal while
// location is masked: a goal can name the hidden room just as a trace can.
func maskedAgentMeta(in *mudcast.AgentMeta, mask string) *mudcast.AgentMeta {
	cp := cloneAgentMeta(in)
	if cp != nil && (mask == mudcast.MaskMap || mask == mudcast.MaskBlackout) {
		cp.Goal = ""
	}
	return cp
}

func cloneCapabilities(in mudcast.Capabilities) mudcast.Capabilities {
	in.Profiles = cloneStrings(in.Profiles)
	return in
}

type metaField struct {
	name, value string
	max         int
}

// validateMetaSizes bounds every producer-supplied metadata string before it is stored, summarised in
// /v1/streams and copied into each late-joiner snapshot. Oversized values are rejected rather than
// truncated: a truncated URL or identity must never be republished as if it were the producer's own.
func validateMetaSizes(meta mudcast.StreamMeta, att *mudcast.SessionAttestation) error {
	fields := []metaField{
		{"meta.slug", meta.Slug, 128},
		{"meta.title", meta.Title, 512},
		{"meta.mud", meta.MUD, 128},
		{"meta.mud_name", meta.MUDName, 256},
		{"meta.play_url", meta.PlayURL, 2048},
		{"meta.broadcaster", meta.Broadcaster, 128},
		{"meta.broadcaster_type", meta.BroadcasterType, 32},
		{"meta.character", meta.Character, 256},
		{"meta.capabilities.privacy_mode", meta.Capabilities.PrivacyMode, 16},
		{"meta.term.source_encoding", meta.Term.SourceEncoding, 32},
	}
	if meta.Agent != nil {
		fields = append(fields,
			metaField{"meta.agent.name", meta.Agent.Name, 256},
			metaField{"meta.agent.model", meta.Agent.Model, 128},
			metaField{"meta.agent.harness", meta.Agent.Harness, 128},
			metaField{"meta.agent.goal", meta.Agent.Goal, 1024},
		)
	}
	if att != nil {
		fields = append(fields,
			metaField{"attestation.domain", att.Domain, 253},
			metaField{"attestation.mud", att.MUD, 128},
			metaField{"attestation.character", att.Character, 256},
			metaField{"attestation.broadcaster_type", att.BroadcasterType, 32},
			metaField{"attestation.kid", att.KeyID, 128},
			metaField{"attestation.sig", att.Signature, 256},
		)
	}
	for _, f := range fields {
		if len(f.value) > f.max {
			return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidHello, f.name, f.max)
		}
	}
	return nil
}

// derivedSessionID gives a sessionless opening batch a stable session identity: an HMAC-SHA256 of the
// canonical request under a per-hub key. Only the identical request (same batch_id, hello and frames)
// derives the same value, so only an identical retry resumes; any other hello still starts a new session.
// Raw payloads are hashed first so the encoding cannot fail, and the key keeps the value opaque.
func (h *Hub) derivedSessionID(req *mudcast.BatchRequest) string {
	type frameIdentity struct {
		Seq  uint64   `json:"seq"`
		DtMS int64    `json:"dt_ms"`
		Code string   `json:"code"`
		Pane string   `json:"pane"`
		Data [32]byte `json:"data"`
	}
	frames := make([]frameIdentity, len(req.Frames))
	for i, f := range req.Frames {
		frames[i] = frameIdentity{Seq: f.Seq, DtMS: f.DtMS, Code: f.Code, Pane: f.Pane, Data: sha256.Sum256(f.Data)}
	}
	body, _ := json.Marshal(struct {
		StreamID  string                `json:"stream_id"`
		BatchID   string                `json:"batch_id"`
		SessionID string                `json:"session_id"`
		Hello     *mudcast.HelloMessage `json:"hello,omitempty"`
		Frames    []frameIdentity       `json:"frames"`
	}{req.StreamID, req.BatchID, req.SessionID, req.Hello, frames})
	mac := hmac.New(sha256.New, h.sessionKey[:])
	mac.Write(body)
	return "sess-" + hex.EncodeToString(mac.Sum(nil)[:16])
}
