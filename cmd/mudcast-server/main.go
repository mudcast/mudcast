package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	flag.Parse()

	h := hub.New(hub.Config{
		MinDelaySec:      *minDelay,
		AllowDevVerified: *devAllowVerified,
		RequireAuth:      *requireAuth,
		PublicBaseURL:    *publicURL,
		WebDir:           *webDir,
		PackagesDir:      *packagesDir,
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

	srv := &http.Server{
		Addr:              *addr,
		Handler:           h.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("mudcast-server listening on http://%s (min-delay=%ds require-auth=%v web=%s packages=%s)", *addr, *minDelay, *requireAuth, *webDir, *packagesDir)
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
