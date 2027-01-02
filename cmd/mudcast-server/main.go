package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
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
	minDelay := flag.Int("min-delay", 0, "Hub minimum enforced delay floor in seconds (-production requires at least 30)")
	devAllowVerified := flag.Bool("dev-allow-verified", false, "Allow producers to self-assert capabilities.verified_mud (dev only)")
	requireAuth := flag.Bool("require-auth", false, "Require Bearer token authentication on ingest endpoints")
	publicURL := flag.String("public-url", "", "Public base URL for verification_uri and WatchURL (e.g. https://mudcast.org)")
	webDir := flag.String("web-dir", "web", "Directory served at /")
	packagesDir := flag.String("packages-dir", "packages", "Directory served at /packages/")
	dataDir := flag.String("data-dir", "data", "Directory for persistent directory store and saved clips")
	msspInterval := flag.Duration("mssp-interval", 0, "Interval for background Telnet MSSP crawling (0 disables)")
	declarationInterval := flag.Duration("declaration-interval", 24*time.Hour, "Interval between daily /.well-known declaration rechecks of listed MUDs (0 disables); three consecutive failures flag a listing for human review")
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
	edge, err := configureEdge(*production, *trustedProxy, *publicURL, *requireAuth, *devAllowVerified, *minDelay)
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
	// Operator blocks are read once, here, so they are in force from the
	// first request. A file that cannot be decoded stops the server rather
	// than starting with its blocks dropped. The operator socket (production
	// only) is the way to change them at runtime; lifted or expired records
	// are purged 90 days after they stopped being in force, by the hub at
	// start and by the retention sweep below.
	blocks, err := hub.OpenBlockStore(filepath.Join(*dataDir, "blocks.json"))
	if err != nil {
		log.Fatalf("open block store: %v", err)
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
		Blocks:           blocks,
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

	// Apply clip and block retention at start and then hourly, so expired
	// clips and lifted or expired block records go without anyone touching
	// them. (The hub also swept the block store when it was built, above.)
	go runRetentionSweeps(ctx, h, time.Hour)
	// Periodically crawl Telnet MSSP metadata for listed MUDs.
	if *msspInterval > 0 {
		go runMSSPCrawler(ctx, dirStore, *msspInterval)
	}
	// Daily declaration rechecks for listed MUDs. Due-ness is per record
	// (24h since the last attempt), so the startup sweep after a restart
	// only touches listings that are actually due.
	if *declarationInterval > 0 {
		go runDeclarationChecks(ctx, h, *declarationInterval)
	}

	// Handler order (outermost first): edge (health, proxy identity,
	// security headers) → read-only hold (503 on all public writes) →
	// clip-save gate (403 clips_disabled on POST clips only) → logout
	// revocation → hub. The broader hold therefore wins when both switches
	// are set, and the clip gate only ever sees requests the hold let pass.
	srv := newHTTPServer(*addr, edge.wrap(wrapReadOnly(wrapClipSaves(revokeOnLogoutWithCounters(authMgr, counters, h.Handler()), *clipSaves, counters), *readOnly)))

	errCh := make(chan error, 1)
	go func() {
		var providers []string
		if authMgr != nil {
			providers = authMgr.EnabledProviders()
		}
		log.Printf(
			"mudcast-server listening on http://%s (min-delay=%ds require-auth=%v read-only=%v clip-saves=%v oauth=%v webhooks=%d data=%s mssp=%s declaration=%s)",
			*addr, *minDelay, *requireAuth, *readOnly, *clipSaves, providers, len(webhooks), *dataDir, *msspInterval, *declarationInterval,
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
	pairs := []struct {
		provider string
		envName  string
	}{{"google", "GOOGLE"}, {"discord", "DISCORD"}, {"github", "GITHUB"}}
	for _, p := range pairs {
		id := strings.TrimSpace(os.Getenv("MUDCAST_" + p.envName + "_CLIENT_ID"))
		sec := strings.TrimSpace(os.Getenv("MUDCAST_" + p.envName + "_CLIENT_SECRET"))
		if (id == "") != (sec == "") {
			return nil, fmt.Errorf("incomplete OAuth credentials for %s: set both MUDCAST_%s_CLIENT_ID and MUDCAST_%s_CLIENT_SECRET or neither", p.provider, p.envName, p.envName)
		}
		if id != "" && sec != "" {
			providers[p.provider] = auth.ProviderConfig{
				ClientID:     id,
				ClientSecret: sec,
				RedirectURL:  baseURL + "/auth/" + p.provider + "/callback",
			}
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

	identitySecret := []byte(strings.TrimSpace(os.Getenv("MUDCAST_IDENTITY_SECRET")))
	return auth.NewManager(auth.Config{
		RevocationFile: revocationFile,
		SessionSecret:  secret,
		IdentitySecret: identitySecret,
		SecureCookies:  strings.HasPrefix(baseURL, "https://"),
		Providers:      providers,
	})
}

// runDeclarationChecks sweeps due declaration rechecks on startup and then
// on every interval. A sweep only ever updates freshness facts, refreshes
// policy from a successful fetch, or flags a listing for human review — it
// can never hide or remove one.
func runDeclarationChecks(ctx context.Context, h *hub.Hub, interval time.Duration) {
	runDeclarationChecksOnce(ctx, h)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runDeclarationChecksOnce(ctx, h)
		}
	}
}

func runDeclarationChecksOnce(ctx context.Context, h *hub.Hub) {
	checked, flagged, err := h.RunDeclarationChecks(ctx)
	if err != nil {
		log.Printf("declaration checks: %v", err)
		return
	}
	if checked > 0 {
		log.Printf("declaration checks: checked=%d flagged=%d", checked, flagged)
	}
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
	// Listed records only: the zero-value filter excludes pending and hidden
	// listings, so an unreviewed or withdrawn MUD is never crawled.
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

// runRetentionSweeps runs the clip and block retention sweeps once and
// then every interval until ctx ends. Both only touch the hub's own files
// under -data-dir, so they keep running under -read-only, which closes
// public writes only.
func runRetentionSweeps(ctx context.Context, h *hub.Hub, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	sweep := func() {
		h.SweepClips()
		h.SweepBlocks()
	}
	sweep()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep()
		}
	}
}
