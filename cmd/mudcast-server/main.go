package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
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
	msspInterval := flag.Duration("mssp-interval", 15*time.Minute, "Interval for background Telnet MSSP crawling (0 disables)")
	webhooksFile := flag.String("webhooks-file", "", "Optional JSON file containing an array of outbound webhook configs")
	flag.Parse()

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
	authMgr, err := buildAuthManager(baseURL)
	if err != nil {
		log.Fatalf("configure oauth: %v", err)
	}

	webhooks, err := loadWebhooks(*webhooksFile)
	if err != nil {
		log.Fatalf("load webhooks: %v", err)
	}

	h := hub.New(hub.Config{
		MinDelaySec:      *minDelay,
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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

	// Periodically crawl Telnet MSSP metadata for listed MUDs.
	if *msspInterval > 0 {
		go runMSSPCrawler(ctx, dirStore, *msspInterval)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           h.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		var providers []string
		if authMgr != nil {
			providers = authMgr.EnabledProviders()
		}
		log.Printf(
			"mudcast-server listening on http://%s (min-delay=%ds require-auth=%v oauth=%v webhooks=%d data=%s mssp=%s)",
			*addr, *minDelay, *requireAuth, providers, len(webhooks), *dataDir, *msspInterval,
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
	return out, nil
}

func buildAuthManager(baseURL string) (*auth.Manager, error) {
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
	if len(secret) < 16 {
		log.Printf("warning: MUDCAST_SESSION_SECRET not set (or <16 bytes); generating ephemeral random session secret")
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
	}

	return auth.NewManager(auth.Config{
		SessionSecret: secret,
		SecureCookies: strings.HasPrefix(baseURL, "https://"),
		Providers:     providers,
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
		addr := strings.TrimSpace(m.Telnet)
		if addr == "" {
			addr = strings.TrimSpace(m.TelnetTLS)
		}
		if addr == "" {
			continue
		}
		mssp, err := directory.FetchMSSP(ctx, addr)
		if err != nil {
			continue
		}
		cur, ok, err := store.GetMUD(m.Slug)
		if err != nil || !ok {
			cur = m
		}
		now := time.Now().UTC()
		cur.MSSP = mssp
		cur.PlayersOnline = directory.ParseMSSPPlayers(mssp)
		cur.LastCrawled = now
		cur.UpdatedAt = now
		if err := store.UpsertMUD(cur); err != nil {
			log.Printf("mssp crawler: upsert %s: %v", cur.Slug, err)
		}
	}
}
