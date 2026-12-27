package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const (
	webhookQueueCap = 64
	webhookTimeout  = 5 * time.Second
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
}

type webhookDispatcher struct {
	targets []validatedWebhook
	client  *http.Client
	queue   chan webhookJob
}

func newWebhookDispatcher(configs []WebhookConfig, client *http.Client) *webhookDispatcher {
	if len(configs) == 0 {
		return nil
	}
	targets := make([]validatedWebhook, 0, len(configs))
	for _, cfg := range configs {
		u, err := validateWebhookURL(cfg.URL)
		if err != nil {
			log.Printf("webhooks: ignoring invalid webhook URL %q: %v", cfg.URL, err)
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
	ctx, cancel := context.WithTimeout(context.Background(), webhookTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, job.url, bytes.NewReader(job.body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "MUDcast-Webhook/0.2")
	if job.signature != "" {
		req.Header.Set("X-MUDcast-Signature", job.signature)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

func (d *webhookDispatcher) enqueue(job webhookJob) {
	select {
	case d.queue <- job:
	default:
		// Drop gracefully when bounded queue is full; never block hub flush or HTTP handlers.
	}
}

func (d *webhookDispatcher) EmitStreamLive(summary mudcast.StreamSummary, publicBaseURL string, ts time.Time) {
	if d == nil {
		return
	}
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
			payload = map[string]any{
				"content": fmt.Sprintf("%s is live on %s: %s", broadcaster, mudLabel, watchURL),
				"embeds": []map[string]any{
					{
						"title": title,
						"url":   watchURL,
						"color": 0x3b82f6,
						"fields": []map[string]any{
							{"name": "MUD", "value": mudLabel, "inline": true},
							{"name": "Delay", "value": fmt.Sprintf("%ds", summary.EffectiveDelay), "inline": true},
							{"name": "Verified", "value": verifiedStr, "inline": true},
						},
					},
				},
			}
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
		d.enqueue(webhookJob{url: t.URL, body: body, signature: sig})
	}
}

func (d *webhookDispatcher) EmitClipCreated(rec directory.ClipRecord, mudName, clipURL, cardPNGURL string, ts time.Time) {
	if d == nil {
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
		if !webhookMatchesMUD(t.MUD, rec.MUD, "") {
			continue
		}
		var payload any
		if t.resolvedFormat == "discord" {
			embed := map[string]any{
				"title": title,
				"url":   clipURL,
				"color": 0xef4444,
				"fields": []map[string]any{
					{"name": "MUD", "value": mudLabel, "inline": true},
					{"name": "Broadcaster", "value": broadcaster, "inline": true},
				},
			}
			if cardPNGURL != "" {
				embed["image"] = map[string]string{"url": cardPNGURL}
			}
			payload = map[string]any{
				"content": fmt.Sprintf("New clip on %s: %s", mudLabel, clipURL),
				"embeds":  []map[string]any{embed},
			}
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
		d.enqueue(webhookJob{url: t.URL, body: body, signature: sig})
	}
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
