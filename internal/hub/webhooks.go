package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	webhookQueueCap = 64
	webhookTimeout  = 5 * time.Second
	// webhookLiveMaxAge bounds how long a "stream.live" announcement may wait
	// behind a slow destination; the stream state it describes goes stale.
	webhookLiveMaxAge = 30 * time.Second
	// webhookLogInterval rate-limits failure log lines to one per class per interval.
	webhookLogInterval = time.Minute
)

// WebhookConfig configures an outbound HTTP webhook destination.
type WebhookConfig struct {
	URL             string `json:"url"`
	Format          string `json:"format,omitempty"`            // "discord" | "json" (default "json"; auto "discord" if URL host contains discord.com/discordapp.com)
	MUD             string `json:"mud,omitempty"`               // optional slug/host filter
	LiveURLTemplate string `json:"live_url_template,omitempty"` // e.g. "https://darkpawns.org/live/{broadcaster}"
	Secret          string `json:"secret,omitempty"`            // optional HMAC-SHA256 X-MUDcast-Signature for generic JSON webhooks
}

type validatedWebhook struct {
	WebhookConfig
	resolvedFormat string
}

type webhookJob struct {
	url       string
	body      []byte
	signature string
	// expires drops a job that waited too long (zero: no limit).
	expires time.Time
	// allow is re-evaluated just before sending, so content withdrawn while the
	// job was queued is not announced (nil: no check).
	allow func() bool
}

type webhookDispatcher struct {
	targets []validatedWebhook
	client  *http.Client
	queue   chan webhookJob

	// Delivery accounting (see WebhookStats). Failures never log the webhook URL:
	// only its host is reported, rate-limited to one line per class per interval.
	delivered        atomic.Uint64
	failedTransport  atomic.Uint64
	failedStatus     atomic.Uint64
	droppedQueueFull atomic.Uint64
	expired          atomic.Uint64
	skipped          atomic.Uint64
	logMu            sync.Mutex
	lastLog          map[string]time.Time
}

// WebhookStats is a snapshot of outbound webhook delivery accounting.
type WebhookStats struct {
	Delivered        uint64 // accepted with HTTP < 300
	FailedTransport  uint64 // request construction or transport/timeout errors
	FailedStatus     uint64 // HTTP >= 300 (including redirects, which are not followed)
	DroppedQueueFull uint64 // dropped because the bounded delivery queue was full
	Expired          uint64 // dropped because the job waited past its expiry
	Skipped          uint64 // dropped because delivery-time permission recheck failed
}

// WebhookStats returns delivery accounting for the hub's webhook dispatcher
// (zero when no webhooks are configured). It exposes counts only, never URLs.
func (h *Hub) WebhookStats() WebhookStats {
	if h == nil || h.webhooks == nil {
		return WebhookStats{}
	}
	return h.webhooks.stats()
}

func (d *webhookDispatcher) stats() WebhookStats {
	return WebhookStats{
		Delivered:        d.delivered.Load(),
		FailedTransport:  d.failedTransport.Load(),
		FailedStatus:     d.failedStatus.Load(),
		DroppedQueueFull: d.droppedQueueFull.Load(),
		Expired:          d.expired.Load(),
		Skipped:          d.skipped.Load(),
	}
}

// webhookHost extracts only the host (with port) from a webhook URL for logging.
// Path, query, fragment and userinfo — which carry webhook tokens — are never reported.
func webhookHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return ""
	}
	return u.Host
}

// logRateLimited emits at most one log line per failure class per webhookLogInterval.
func (d *webhookDispatcher) logRateLimited(class, format string, args ...any) {
	d.logMu.Lock()
	if d.lastLog == nil {
		d.lastLog = make(map[string]time.Time)
	}
	now := time.Now()
	if last, ok := d.lastLog[class]; ok && now.Sub(last) < webhookLogInterval {
		d.logMu.Unlock()
		return
	}
	d.lastLog[class] = now
	d.logMu.Unlock()
	log.Printf(format, args...)
}

func newWebhookDispatcher(configs []WebhookConfig, client *http.Client) *webhookDispatcher {
	if len(configs) == 0 {
		return nil
	}
	targets := make([]validatedWebhook, 0, len(configs))
	for i, cfg := range configs {
		u, err := validateWebhookURL(cfg.URL)
		if err != nil {
			// Never log the URL or parse error: webhook URLs embed tokens.
			log.Printf("webhooks: ignoring invalid webhook URL (entry %d): must be an absolute http(s) URL", i+1)
			continue
		}
		format := strings.ToLower(strings.TrimSpace(cfg.Format))
		if format == "" {
			if isDiscordHost(u.Hostname()) {
				format = "discord"
			} else {
				format = "json"
			}
		}
		if format != "discord" && format != "json" {
			format = "json"
		}
		cfg.URL = u.String()
		targets = append(targets, validatedWebhook{
			WebhookConfig:  cfg,
			resolvedFormat: format,
		})
	}
	if len(targets) == 0 {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: webhookTimeout}
	}
	// A redirect would forward the signed body to a host the operator never named.
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &noRedirect
	d := &webhookDispatcher{
		targets: targets,
		client:  client,
		queue:   make(chan webhookJob, webhookQueueCap),
	}
	go d.run()
	return d
}

func validateWebhookURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty url")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("missing host")
	}
	return u, nil
}

func isDiscordHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "discord.com" || strings.HasSuffix(h, ".discord.com") ||
		h == "discordapp.com" || strings.HasSuffix(h, ".discordapp.com")
}

func (d *webhookDispatcher) run() {
	for job := range d.queue {
		d.deliver(job)
	}
}

func (d *webhookDispatcher) deliver(job webhookJob) {
	if !job.expires.IsZero() && time.Now().After(job.expires) {
		d.expired.Add(1)
		d.logRateLimited("expired", "webhooks: dropped expired delivery to %s", webhookHost(job.url))
		return
	}
	if job.allow != nil && !job.allow() {
		d.skipped.Add(1)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), webhookTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, job.url, bytes.NewReader(job.body))
	if err != nil {
		d.failedTransport.Add(1)
		d.logRateLimited("transport", "webhooks: delivery to %s failed: %v", webhookHost(job.url), err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "MUDcast-Webhook/0.2")
	if job.signature != "" {
		req.Header.Set("X-MUDcast-Signature", job.signature)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err // drop the token-bearing URL
		}
		d.failedTransport.Add(1)
		d.logRateLimited("transport", "webhooks: delivery to %s failed: %v", req.URL.Host, err)
		return
	}
	if resp.StatusCode >= 300 {
		d.failedStatus.Add(1)
		d.logRateLimited("status", "webhooks: delivery to %s returned HTTP %d", req.URL.Host, resp.StatusCode)
	} else {
		d.delivered.Add(1)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

func (d *webhookDispatcher) enqueue(job webhookJob) {
	select {
	case d.queue <- job:
	default:
		// Drop gracefully when bounded queue is full; never block hub flush or HTTP handlers.
		// Accounted (and rate-limited-logged) instead of silently dropped.
		d.droppedQueueFull.Add(1)
		d.logRateLimited("queue_full", "webhooks: delivery queue full, dropped delivery to %s", webhookHost(job.url))
	}
}

func (d *webhookDispatcher) EmitStreamLive(summary mudcast.StreamSummary, publicBaseURL string, ts time.Time) {
	if d == nil {
		return
	}
	// stream.live announces a broadcast to third parties. An unlisted stream is
	// never announced: the hub's flush already holds it back, and this guard
	// keeps any other caller from doing so by mistake.
	if summary.Visibility == mudcast.VisibilityUnlisted {
		return
	}
	// Location is left out: a map mask applied while the job is queued could not
	// recall it. summary is a copy, so the caller's value is unchanged.
	summary.RoomName, summary.ZoneName = "", ""
	mudLabel := summary.MUDName
	if mudLabel == "" {
		mudLabel = summary.MUD
	}
	if mudLabel == "" {
		mudLabel = "MUDcast"
	}
	broadcaster := summary.Broadcaster
	if broadcaster == "" {
		broadcaster = "Someone"
	}
	title := summary.Title
	if title == "" {
		title = fmt.Sprintf("%s live on %s", broadcaster, mudLabel)
	}

	for _, t := range d.targets {
		if !webhookMatchesMUD(t.MUD, summary.MUD, summary.Slug) {
			continue
		}
		watchURL := resolveLiveWatchURL(t.LiveURLTemplate, publicBaseURL, summary)

		var payload any
		if t.resolvedFormat == "discord" {
			verifiedStr := "No"
			if summary.Capabilities.VerifiedMUD {
				verifiedStr = "Yes"
			}
			embed := map[string]any{
				"title": title,
				"color": 0x3b82f6,
				"fields": []map[string]any{
					{"name": "MUD", "value": mudLabel, "inline": true},
					{"name": "Delay", "value": fmt.Sprintf("%ds", summary.EffectiveDelay), "inline": true},
					{"name": "Verified", "value": verifiedStr, "inline": true},
				},
			}
			if isAbsoluteHTTPURL(watchURL) {
				embed["url"] = watchURL
			}
			payload = discordPayload(fmt.Sprintf("%s is live on %s: %s", broadcaster, mudLabel, watchURL), embed)
		} else {
			payload = map[string]any{
				"event":     "stream.live",
				"timestamp": ts.UTC().Format(time.RFC3339),
				"watch_url": watchURL,
				"stream":    summary,
			}
		}

		body, err := json.Marshal(payload)
		if err != nil {
			continue
		}
		var sig string
		if t.resolvedFormat == "json" && t.Secret != "" {
			sig = signWebhookBody(body, t.Secret)
		}
		d.enqueue(webhookJob{url: t.URL, body: body, signature: sig, expires: time.Now().Add(webhookLiveMaxAge)})
	}
}

func (d *webhookDispatcher) EmitClipCreated(rec directory.ClipRecord, mudName, clipURL, cardPNGURL string, ts time.Time, slug ...string) {
	d.emitClipCreated(nil, rec, mudName, clipURL, cardPNGURL, ts, strings.Join(slug, ""))
}

// emitClipCreated is EmitClipCreated with a delivery-time permission check.
func (d *webhookDispatcher) emitClipCreated(allow func() bool, rec directory.ClipRecord, mudName, clipURL, cardPNGURL string, ts time.Time, slug string) {
	if d == nil {
		return
	}
	// An unlisted clip inherits its stream's visibility and is never announced.
	if rec.Unlisted {
		return
	}
	mudLabel := mudName
	if mudLabel == "" {
		mudLabel = rec.MUD
	}
	if mudLabel == "" {
		mudLabel = "MUDcast"
	}
	title := rec.Title
	if title == "" {
		title = "Clip from " + mudLabel
	}
	broadcaster := rec.Broadcaster
	if broadcaster == "" {
		broadcaster = "anonymous"
	}

	for _, t := range d.targets {
		if !webhookMatchesMUD(t.MUD, rec.MUD, slug) {
			continue
		}
		var payload any
		if t.resolvedFormat == "discord" {
			embed := map[string]any{
				"title": title,
				"color": 0xef4444,
				"fields": []map[string]any{
					{"name": "MUD", "value": mudLabel, "inline": true},
					{"name": "Broadcaster", "value": broadcaster, "inline": true},
				},
			}
			if isAbsoluteHTTPURL(clipURL) {
				embed["url"] = clipURL
			}
			if isAbsoluteHTTPURL(cardPNGURL) {
				embed["image"] = map[string]string{"url": cardPNGURL}
			}
			payload = discordPayload(fmt.Sprintf("New clip on %s: %s", mudLabel, clipURL), embed)
		} else {
			payload = map[string]any{
				"event":     "clip.created",
				"timestamp": ts.UTC().Format(time.RFC3339),
				"clip": map[string]any{
					"clip_id":      rec.ClipID,
					"stream_id":    rec.StreamID,
					"mud":          rec.MUD,
					"mud_name":     mudLabel,
					"broadcaster":  rec.Broadcaster,
					"character":    rec.Character,
					"title":        title,
					"clip_url":     clipURL,
					"card_png_url": cardPNGURL,
					"duration_ms":  rec.DurationMS,
					"frame_count":  rec.FrameCount,
				},
			}
		}

		body, err := json.Marshal(payload)
		if err != nil {
			continue
		}
		var sig string
		if t.resolvedFormat == "json" && t.Secret != "" {
			sig = signWebhookBody(body, t.Secret)
		}
		d.enqueue(webhookJob{url: t.URL, body: body, signature: sig, allow: allow})
	}
}

// Discord rejects a whole message when any part exceeds its length limits.
const (
	discordContentRunes = 1900
	discordTitleRunes   = 250
	discordFieldRunes   = 1000
)

// discordPayload truncates producer-controlled text and disables mention
// parsing, so a title or name such as "@everyone" cannot ping a channel.
func discordPayload(content string, embed map[string]any) map[string]any {
	if title, ok := embed["title"].(string); ok {
		embed["title"] = truncateRunes(title, discordTitleRunes)
	}
	if fields, ok := embed["fields"].([]map[string]any); ok {
		for _, f := range fields {
			if v, ok := f["value"].(string); ok {
				f["value"] = truncateRunes(v, discordFieldRunes)
			}
		}
	}
	return map[string]any{
		"content":          truncateRunes(content, discordContentRunes),
		"embeds":           []map[string]any{embed},
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
}

func isAbsoluteHTTPURL(raw string) bool {
	_, err := validateWebhookURL(raw)
	return err == nil
}

func webhookMatchesMUD(filter, mud, slug string) bool {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return true
	}
	if mud != "" && strings.EqualFold(filter, mud) {
		return true
	}
	if slug != "" && strings.EqualFold(filter, slug) {
		return true
	}
	return false
}

func resolveLiveWatchURL(tmpl, publicBaseURL string, summary mudcast.StreamSummary) string {
	tmpl = strings.TrimSpace(tmpl)
	if tmpl != "" {
		r := strings.NewReplacer(
			"{broadcaster}", url.PathEscape(summary.Broadcaster),
			"{character}", url.PathEscape(summary.Character),
			"{stream_id}", url.PathEscape(summary.StreamID),
			"{mud}", url.PathEscape(summary.MUD),
			"{slug}", url.PathEscape(summary.Slug),
		)
		return r.Replace(tmpl)
	}
	watchPath := "/?stream=" + url.QueryEscape(summary.StreamID)
	if publicBaseURL != "" {
		return strings.TrimRight(publicBaseURL, "/") + watchPath
	}
	return watchPath
}

func signWebhookBody(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}
