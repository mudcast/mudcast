package hub

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	userCodeCharset       = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // 32 unambiguous chars
	userCodeLen           = 6
	deviceCodeBytes       = 32
	ingestTokenBytes      = 32
	ingestTokenPrefix     = "mc_ingest_"
	deviceCodeTTL         = 300 * time.Second
	devicePollIntervalSec = 2
	ingestTokenTTL        = 24 * time.Hour
	maxPendingDeviceCodes = 1024
	maxActiveIngestTokens = 4096
	// maxTokensPerBroadcaster stops one account from using up the global cap.
	maxTokensPerBroadcaster = 64
	// maxPairingDelaySec bounds the client-reported delay shown on the
	// pairing page (one day, matching the Mudlet client's own limit).
	maxPairingDelaySec = 86400
)

// Sentinel errors returned by PairingStore operations.
var (
	ErrPairingNotFound    = errors.New("hub: pairing code not found")
	ErrPairingExpired     = errors.New("hub: pairing code expired")
	ErrPairingUsed        = errors.New("hub: pairing code already approved")
	ErrInvalidBroadcaster = errors.New("hub: broadcaster handle is required")
	ErrTooManyPending     = errors.New("hub: too many pending pairing codes")
	ErrTooManyTokens      = errors.New("hub: too many active ingest tokens")
)

func sanitizePairingText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	b.Grow(len(s))
	n := 0
	for _, r := range s {
		// Controls and bidi overrides can disguise identity on the approval page.
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		if n >= maxLen {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// IngestGrant represents the authenticated identity bound to a minted Bearer ingest token.
type IngestGrant struct {
	Broadcaster string
	StreamID    string
	MUD         string
	Character   string
	ExpiresAt   time.Time
}

// DeviceLookupInfo holds safe display metadata returned to the /pair confirmation UI.
// It intentionally never includes device_code.
//
// The disclosure fields are the client's normalised claims about what
// approval will publish, and are always present (no omitempty) so an
// explicit off/0 is visible as such. VerifiedMUD is always false
// here: a device-code request is unattested, and origin verification
// happens separately (attestation at ingest), never by client
// self-assertion.
type DeviceLookupInfo struct {
	MUD       string `json:"mud,omitempty"`
	MUDName   string `json:"mud_name,omitempty"`
	Character string `json:"character,omitempty"`
	Title     string `json:"title,omitempty"`
	DelaySec  int    `json:"delay_sec"`
	// PrivacyMode is one of structural | heuristic | none, or "" when
	// the client disclosed nothing recognisable.
	PrivacyMode string `json:"privacy_mode"`
	VerifiedMUD bool   `json:"verified_mud"`
	AllowClips  bool   `json:"allow_clips"`
	AllowVOD    bool   `json:"allow_vod"`
	GMCP        bool   `json:"gmcp"`
	ExpiresIn   int    `json:"expires_in"`
}

// normalizePairingDisclosure sanitises the client-reported consent
// fields so the pairing page never renders raw client claims: the
// delay is clamped to [0, maxPairingDelaySec], the privacy mode is
// restricted to the known modes (anything else is dropped, not
// echoed), and VerifiedMUD is forced false because a device-code
// request carries no origin attestation.
func normalizePairingDisclosure(req mudcast.DeviceCodeRequest) mudcast.DeviceCodeRequest {
	if req.DelaySec < 0 {
		req.DelaySec = 0
	}
	if req.DelaySec > maxPairingDelaySec {
		req.DelaySec = maxPairingDelaySec
	}
	mode := strings.ToLower(sanitizePairingText(req.PrivacyMode, 16))
	switch mode {
	case mudcast.PrivacyStructural, mudcast.PrivacyHeuristic, mudcast.PrivacyNone:
		req.PrivacyMode = mode
	default:
		req.PrivacyMode = ""
	}
	req.VerifiedMUD = false
	return req
}

type deviceEntry struct {
	deviceCode  string
	userCode    string // normalized uppercase without hyphen
	req         mudcast.DeviceCodeRequest
	createdAt   time.Time
	expiresAt   time.Time
	approved    bool
	broadcaster string
	streamID    string
	token       string
	tokenExp    time.Time
}

// PairingStore manages in-memory RFC 8628 device authorization codes and Bearer ingest tokens.
type PairingStore struct {
	mu       sync.Mutex
	Now      func() time.Time
	byDevice map[string]*deviceEntry
	byUser   map[string]*deviceEntry
	tokens   map[string]IngestGrant
	policy   policyGate // kept here so it is per-Hub
}

// NewPairingStore creates a new PairingStore using nowFn (or time.Now when nil).
func NewPairingStore(nowFn func() time.Time) *PairingStore {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &PairingStore{
		Now:      nowFn,
		byDevice: make(map[string]*deviceEntry),
		byUser:   make(map[string]*deviceEntry),
		tokens:   make(map[string]IngestGrant),
	}
}

func (s *PairingStore) now() time.Time {
	if s.Now == nil {
		return time.Now().UTC()
	}
	return s.Now().UTC()
}

// Create generates a new RFC 8628 device authorization entry, evicting expired codes and
// refusing new codes with ErrTooManyPending if the pending cap is reached.
func (s *PairingStore) Create(req mudcast.DeviceCodeRequest, baseURL string) (mudcast.DeviceCodeResponse, error) {
	req.MUD = sanitizePairingText(req.MUD, 128)
	req.MUDName = sanitizePairingText(req.MUDName, 128)
	req.Character = sanitizePairingText(req.Character, 64)
	req.Title = sanitizePairingText(req.Title, 200)
	req.BroadcasterType = sanitizePairingText(req.BroadcasterType, 16)
	req = normalizePairingDisclosure(req)

	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.evictExpiredDevicesLocked(now)
	if len(s.byDevice) >= maxPendingDeviceCodes {
		return mudcast.DeviceCodeResponse{}, ErrTooManyPending
	}

	deviceCode := randomHex(deviceCodeBytes)
	for _, exists := s.byDevice[deviceCode]; exists; _, exists = s.byDevice[deviceCode] {
		deviceCode = randomHex(deviceCodeBytes)
	}

	normUser := randomUserCode()
	for _, exists := s.byUser[normUser]; exists; _, exists = s.byUser[normUser] {
		normUser = randomUserCode()
	}
	formattedUser := formatUserCode(normUser)

	entry := &deviceEntry{
		deviceCode: deviceCode,
		userCode:   normUser,
		req:        req,
		createdAt:  now,
		expiresAt:  now.Add(deviceCodeTTL),
	}
	s.byDevice[deviceCode] = entry
	s.byUser[normUser] = entry

	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	verificationURI := base + "/pair"
	verificationURIComplete := verificationURI + "?code=" + url.QueryEscape(formattedUser)

	return mudcast.DeviceCodeResponse{
		DeviceCode:              deviceCode,
		UserCode:                formattedUser,
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURIComplete,
		ExpiresIn:               int(deviceCodeTTL / time.Second),
		Interval:                devicePollIntervalSec,
	}, nil
}

// LookupByUserCode returns safe display details for a pending user code.
// It normalizes case, hyphens, and whitespace, and never returns device_code.
func (s *PairingStore) LookupByUserCode(userCode string) (DeviceLookupInfo, error) {
	norm := normalizeUserCode(userCode)
	if norm == "" {
		return DeviceLookupInfo{}, ErrPairingNotFound
	}

	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.byUser[norm]
	if !ok {
		return DeviceLookupInfo{}, ErrPairingNotFound
	}
	if !now.Before(entry.expiresAt) {
		s.deleteDeviceLocked(entry)
		return DeviceLookupInfo{}, ErrPairingExpired
	}
	if entry.approved {
		return DeviceLookupInfo{}, ErrPairingUsed
	}

	rem := int(entry.expiresAt.Sub(now).Seconds())
	if rem < 1 {
		rem = 1
	}

	return DeviceLookupInfo{
		MUD:         entry.req.MUD,
		MUDName:     entry.req.MUDName,
		Character:   entry.req.Character,
		Title:       entry.req.Title,
		DelaySec:    entry.req.DelaySec,
		PrivacyMode: entry.req.PrivacyMode,
		VerifiedMUD: entry.req.VerifiedMUD,
		AllowClips:  entry.req.AllowClips,
		AllowVOD:    entry.req.AllowVOD,
		GMCP:        entry.req.GMCP,
		ExpiresIn:   rem,
	}, nil
}

// Approve approves a pending user code exactly once and mints a Bearer ingest token bound
// to (broadcaster, streamID, mud, character) with a 24-hour TTL.
func (s *PairingStore) Approve(userCode, broadcaster string) (string, error) {
	handle := sanitizePairingText(broadcaster, 64)
	if handle == "" {
		return "", ErrInvalidBroadcaster
	}
	norm := normalizeUserCode(userCode)
	if norm == "" {
		return "", ErrPairingNotFound
	}

	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.byUser[norm]
	if !ok {
		return "", ErrPairingNotFound
	}
	if !now.Before(entry.expiresAt) {
		s.deleteDeviceLocked(entry)
		return "", ErrPairingExpired
	}
	if entry.approved {
		return "", ErrPairingUsed
	}

	s.evictExpiredTokensLocked(now)
	if len(s.tokens) >= maxActiveIngestTokens {
		return "", ErrTooManyTokens
	}
	held := 0
	for _, g := range s.tokens {
		if strings.EqualFold(g.Broadcaster, handle) {
			held++
		}
	}
	if held >= maxTokensPerBroadcaster {
		return "", ErrTooManyTokens
	}

	token := ingestTokenPrefix + randomHex(ingestTokenBytes)
	for _, exists := s.tokens[token]; exists; _, exists = s.tokens[token] {
		token = ingestTokenPrefix + randomHex(ingestTokenBytes)
	}

	streamID := makePairedStreamID(handle, entry.req.Character)
	tokenExp := now.Add(ingestTokenTTL)

	entry.approved = true
	entry.broadcaster = handle
	entry.streamID = streamID
	entry.token = token
	entry.tokenExp = tokenExp

	s.tokens[token] = IngestGrant{
		Broadcaster: handle,
		StreamID:    streamID,
		MUD:         entry.req.MUD,
		Character:   entry.req.Character,
		ExpiresAt:   tokenExp,
	}

	return streamID, nil
}

// Poll checks the state of a device_code per RFC 8628.
// Pending or expired entries return HTTP 400 with structured error codes.
// Approved entries are consumed on the first successful poll and return HTTP 200 with the Bearer token.
func (s *PairingStore) Poll(deviceCode string) (mudcast.DeviceTokenResponse, int) {
	code := strings.TrimSpace(deviceCode)
	if code == "" {
		return mudcast.DeviceTokenResponse{
			Error:            "invalid_grant",
			ErrorDescription: "device code is invalid or already used",
		}, http.StatusBadRequest
	}

	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.byDevice[code]
	if !ok {
		return mudcast.DeviceTokenResponse{
			Error:            "invalid_grant",
			ErrorDescription: "device code is invalid or already used",
		}, http.StatusBadRequest
	}
	if !now.Before(entry.expiresAt) {
		if entry.approved && entry.token != "" {
			delete(s.tokens, entry.token)
		}
		s.deleteDeviceLocked(entry)
		return mudcast.DeviceTokenResponse{
			Error:            "expired_token",
			ErrorDescription: "device code has expired",
		}, http.StatusBadRequest
	}
	if !entry.approved {
		return mudcast.DeviceTokenResponse{
			Error:            "authorization_pending",
			ErrorDescription: "authorization pending",
		}, http.StatusBadRequest
	}

	resp := mudcast.DeviceTokenResponse{
		AccessToken: entry.token,
		TokenType:   "Bearer",
		Broadcaster: entry.broadcaster,
		StreamID:    entry.streamID,
		ExpiresIn:   int(ingestTokenTTL / time.Second),
	}
	s.deleteDeviceLocked(entry)
	return resp, http.StatusOK
}

// ValidateToken validates an active, non-expired Bearer ingest token and returns its bound grant.
func (s *PairingStore) ValidateToken(token string) (*IngestGrant, bool) {
	tok := strings.TrimSpace(token)
	if !strings.HasPrefix(tok, ingestTokenPrefix) || len(tok) != len(ingestTokenPrefix)+ingestTokenBytes*2 {
		return nil, false
	}

	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()

	grant, ok := s.tokens[tok]
	if !ok {
		return nil, false
	}
	if !now.Before(grant.ExpiresAt) {
		delete(s.tokens, tok)
		return nil, false
	}

	cp := grant
	return &cp, true
}

// RevokeToken revokes an issued Bearer ingest token immediately.
func (s *PairingStore) RevokeToken(token string) {
	tok := strings.TrimSpace(token)
	if tok == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tokens, tok)
}

func (s *PairingStore) deleteDeviceLocked(entry *deviceEntry) {
	delete(s.byDevice, entry.deviceCode)
	if cur, ok := s.byUser[entry.userCode]; ok && cur == entry {
		delete(s.byUser, entry.userCode)
	}
}

func (s *PairingStore) evictExpiredDevicesLocked(now time.Time) {
	for _, entry := range s.byDevice {
		if !now.Before(entry.expiresAt) {
			if entry.approved && entry.token != "" {
				delete(s.tokens, entry.token)
			}
			s.deleteDeviceLocked(entry)
		}
	}
}

func (s *PairingStore) evictOldestDeviceLocked() {
	var oldest *deviceEntry
	for _, entry := range s.byDevice {
		if oldest == nil || entry.expiresAt.Before(oldest.expiresAt) ||
			(entry.expiresAt.Equal(oldest.expiresAt) && entry.createdAt.Before(oldest.createdAt)) {
			oldest = entry
		}
	}
	if oldest != nil {
		s.deleteDeviceLocked(oldest)
	}
}

func (s *PairingStore) evictExpiredTokensLocked(now time.Time) {
	for tok, grant := range s.tokens {
		if !now.Before(grant.ExpiresAt) {
			delete(s.tokens, tok)
		}
	}
}

func (s *PairingStore) evictOldestTokenLocked() {
	var oldestTok string
	var oldestExp time.Time
	first := true
	for tok, grant := range s.tokens {
		if first || grant.ExpiresAt.Before(oldestExp) {
			oldestTok = tok
			oldestExp = grant.ExpiresAt
			first = false
		}
	}
	if !first {
		delete(s.tokens, oldestTok)
	}
}

func normalizeUserCode(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.ToUpper(raw) {
		if r == '-' || r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func formatUserCode(norm string) string {
	if len(norm) == userCodeLen {
		return norm[:3] + "-" + norm[3:]
	}
	return norm
}

func randomHex(numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		panic("hub: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(buf)
}

func randomUserCode() string {
	buf := make([]byte, userCodeLen)
	if _, err := rand.Read(buf); err != nil {
		panic("hub: crypto/rand failed: " + err.Error())
	}
	out := make([]byte, userCodeLen)
	// len(userCodeCharset) == 32 evenly divides 256, so modulo is unbiased.
	for i, b := range buf {
		out[i] = userCodeCharset[int(b)%len(userCodeCharset)]
	}
	return string(out)
}

func makePairedStreamID(broadcaster, character string) string {
	base := slugify(broadcaster)
	if base == "" {
		base = "broadcaster"
	}
	char := slugify(character)
	suffix := randomHex(3)
	if char != "" {
		return base + "-" + char + "-" + suffix
	}
	return base + "-" + suffix
}

func slugify(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 32 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}
