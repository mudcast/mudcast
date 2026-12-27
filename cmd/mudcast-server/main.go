package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mudcast/mudcast/internal/auth"
	"github.com/mudcast/mudcast/internal/directory"
	"github.com/mudcast/mudcast/internal/hub"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "HTTP listen address")
	minDelay := flag.Int("min-delay", 0, "Hub minimum enforced delay floor in seconds")
	devAllowVerified := flag.Bool("dev-allow-verified", false, "Allow producers to self-assert capabilities.verified_mud (dev only)")
	requireAuth := flag.Bool("require-auth", false, "Require Bearer token authentication on ingest endpoints")
	publicURL := flag.String("public-url", "", "Public base URL for verification_uri and WatchURL (e.g. https://mudcast.org)")
	webDir := flag.String("web-dir", "web", "Directory served at /")
	packagesDir := flag.String("packages-dir", "packages", "Directory served at /packages/")
	dataDir := flag.String("data-dir", "data", "Directory for persistent directory store and saved clips")
	msspInterval := flag.Duration("mssp-interval", 0, "Interval for background Telnet MSSP crawling (0 disables)")
	webhooksFile := flag.String("webhooks-file", "", "Optional JSON file containing an array of outbound webhook configs")
	maxStreams := flag.Int("max-streams", 12, "Maximum number of resident streams, including retained histories")
	production := flag.Bool("production", false, "Require HTTPS origin, trusted proxy, authenticated pairing and durable session secret")
	trustedProxy := flag.String("trusted-proxy", "", "Single trusted reverse proxy IP supplying client address and HTTPS scheme")
	readOnly := flag.Bool("read-only", false, "Prelaunch hold: close public writes (ingest, clip creation, MUD verification, device pairing) with 503 while reads, health and revocation keep serving")
	clipSaves := flag.Bool("clip-saves", true, "Allow public clip saves (POST /v1/streams/{id}/clips); false refuses new saves with 403 clips_disabled while existing clips and all reads keep serving")
	flag.Parse()
	if *maxStreams < 1 || *minDelay < 0 || *minDelay > 86400 {
		log.Fatal("max-streams must be positive and min-delay between 0 and 86400 seconds")
	}
	edge, err := configureEdge(*production, *trustedProxy, *publicURL, *requireAuth, *devAllowVerified)
	if err != nil {
		log.Fatal(err)
	}

	dirStore, err := directory.OpenFileStore(filepath.Join(*dataDir, "directory.json"))
	if err != nil {
		log.Fatalf("open directory store: %v", err)
	}
	clipsDir := filepath.Join(*dataDir, "clips")
	if err := os.MkdirAll(clipsDir, 0o755); err != nil {
		log.Fatalf("create clips directory: %v", err)
	}

	baseURL := strings.TrimRight(strings.TrimSpace(*publicURL), "/")
	if baseURL == "" {
		baseURL = "http://" + *addr
	}
	authMgr, err := buildAuthManager(baseURL, filepath.Join(*dataDir, "revoked-sessions.json"))
	if err != nil {
		log.Fatalf("configure oauth: %v", err)
	}

	if *production && authMgr == nil {
		log.Fatal("production requires a configured OAuth provider")
	}
	webhooks, err := loadWebhooks(*webhooksFile)
	if err != nil {
		log.Fatalf("load webhooks: %v", err)
	}

	h := hub.New(hub.Config{
		MinDelaySec:      *minDelay,
		MaxStreams:       *maxStreams,
		AllowDevVerified: *devAllowVerified,
		RequireAuth:      *requireAuth,
		PublicBaseURL:    *publicURL,
		WebDir:           *webDir,
		PackagesDir:      *packagesDir,
		Auth:             authMgr,
		Directory:        dirStore,
		ClipsDir:         clipsDir,
		Webhooks:         webhooks,
	})

	counters := &serverCounters{}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *production {
		if err := operatorServer(ctx, *dataDir, h, counters, *readOnly, *clipSaves); err != nil {
			log.Fatal(err)
		}
	}

	// Advance the single publication timeline every 100ms.
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				h.Flush(now)
			}
		}
	}()

	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		h.SweepClips()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.SweepClips()
			}
		}
	}()
	// Periodically crawl Telnet MSSP metadata for listed MUDs.
	if *msspInterval > 0 {
		go runMSSPCrawler(ctx, dirStore, *msspInterval)
	}

	// Handler order (outermost first): edge (health, proxy identity,
	// security headers) → read-only hold (503 on all public writes) →
	// clip-save gate (403 clips_disabled on POST clips only) → logout
	// revocation → hub. The broader hold therefore wins when both switches
	// are set, and the clip gate only ever sees requests the hold let pass.
	srv := newHTTPServer(*addr, edge.wrap(wrapReadOnly(wrapClipSaves(revokeOnLogout(authMgr, h.Handler()), *clipSaves, counters), *readOnly)))

	errCh := make(chan error, 1)
	go func() {
		var providers []string
		if authMgr != nil {
			providers = authMgr.EnabledProviders()
		}
		log.Printf(
			"mudcast-server listening on http://%s (min-delay=%ds require-auth=%v read-only=%v clip-saves=%v oauth=%v webhooks=%d data=%s mssp=%s)",
			*addr, *minDelay, *requireAuth, *readOnly, *clipSaves, providers, len(webhooks), *dataDir, *msspInterval,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			log.Fatalf("server error: %v", err)
		}
	case <-ctx.Done():
		log.Printf("shutting down mudcast-server...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("graceful shutdown error: %v", err)
		}
	}
}

// newHTTPServer deliberately leaves ReadTimeout unset: it applies to the
// whole request and can't exempt hijacked WebSocket connections. The edge
// wrapper sets the per-request read deadline instead (zero for upgrades).
// ReadHeaderTimeout still bounds slow header dribble before the edge runs.
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
		ReadHeaderTimeout: 10 * time.Second,
	}
}

func loadWebhooks(filePath string) ([]hub.WebhookConfig, error) {
	var out []hub.WebhookConfig
	if p := strings.TrimSpace(filePath); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
	}
	if discordURL := strings.TrimSpace(os.Getenv("MUDCAST_DISCORD_WEBHOOK_URL")); discordURL != "" {
		out = append(out, hub.WebhookConfig{
			URL:             discordURL,
			Format:          "discord",
			LiveURLTemplate: strings.TrimSpace(os.Getenv("MUDCAST_DISCORD_LIVE_URL_TEMPLATE")),
		})
	}
	return usableWebhooks(out), nil
}

// usableWebhooks drops URLs the hub would reject. The hub logs a rejected URL
// verbatim, and webhook URLs carry their credential in the path, so filter them
// here and report only the position. Keep the rules in step with the hub's.
func usableWebhooks(in []hub.WebhookConfig) []hub.WebhookConfig {
	var out []hub.WebhookConfig
	for i, cfg := range in {
		u, err := url.Parse(strings.TrimSpace(cfg.URL))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			log.Printf("webhooks: ignoring entry %d: not an absolute http(s) URL (value withheld)", i+1)
			continue
		}
		out = append(out, cfg)
	}
	return out
}

func buildAuthManager(baseURL, revocationFile string) (*auth.Manager, error) {
	providers := make(map[string]auth.ProviderConfig)
	if id, sec := strings.TrimSpace(os.Getenv("MUDCAST_GOOGLE_CLIENT_ID")), strings.TrimSpace(os.Getenv("MUDCAST_GOOGLE_CLIENT_SECRET")); id != "" && sec != "" {
		providers[auth.ProviderGoogle] = auth.ProviderConfig{
			ClientID:     id,
			ClientSecret: sec,
			RedirectURL:  baseURL + "/auth/google/callback",
		}
	}
	if id, sec := strings.TrimSpace(os.Getenv("MUDCAST_DISCORD_CLIENT_ID")), strings.TrimSpace(os.Getenv("MUDCAST_DISCORD_CLIENT_SECRET")); id != "" && sec != "" {
		providers[auth.ProviderDiscord] = auth.ProviderConfig{
			ClientID:     id,
			ClientSecret: sec,
			RedirectURL:  baseURL + "/auth/discord/callback",
		}
	}
	if id, sec := strings.TrimSpace(os.Getenv("MUDCAST_GITHUB_CLIENT_ID")), strings.TrimSpace(os.Getenv("MUDCAST_GITHUB_CLIENT_SECRET")); id != "" && sec != "" {
		providers[auth.ProviderGitHub] = auth.ProviderConfig{
			ClientID:     id,
			ClientSecret: sec,
			RedirectURL:  baseURL + "/auth/github/callback",
		}
	}
	if len(providers) == 0 {
		return nil, nil
	}

	secret := []byte(os.Getenv("MUDCAST_SESSION_SECRET"))
	if string(secret) == exampleSecret {
		return nil, errors.New("replace the example session secret before enabling OAuth")
	}
	if len(secret) < 16 {
		log.Printf("warning: MUDCAST_SESSION_SECRET not set (or <16 bytes); generating ephemeral random session secret")
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
	}

	return auth.NewManager(auth.Config{
		RevocationFile: revocationFile,
		SessionSecret:  secret,
		SecureCookies:  strings.HasPrefix(baseURL, "https://"),
		Providers:      providers,
	})
}

func runMSSPCrawler(ctx context.Context, store directory.Store, interval time.Duration) {
	crawlMSSPOnce(ctx, store)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			crawlMSSPOnce(ctx, store)
		}
	}
}

func crawlMSSPOnce(ctx context.Context, store directory.Store) {
	muds, err := store.ListMUDs(directory.MUDFilter{})
	if err != nil {
		log.Printf("mssp crawler: list muds: %v", err)
		return
	}
	for _, m := range muds {
		if ctx.Err() != nil {
			return
		}
		addr, crawl := directory.CrawlAddr(m)
		if !crawl {
			continue
		}
		mssp, err := directory.FetchMSSP(ctx, addr)
		if err != nil {
			continue
		}
		if _, _, err := store.UpdateMSSP(m.Slug, mssp, time.Now().UTC()); err != nil {
			log.Printf("mssp crawler: update %s: %v", m.Slug, err)
		}
	}
}
