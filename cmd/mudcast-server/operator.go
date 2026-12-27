package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mudcast/mudcast/internal/hub"
)

// Keep operator actions off the public mux, including on loopback TCP.
// Access to the socket's private parent directory is the authorization boundary.
func operatorServer(ctx context.Context, data string, h *hub.Hub, counters *serverCounters, readOnly, clipSaves bool) error {
	dir := filepath.Join(data, "operator")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("operator directory must be private (0700)")
	}
	path := filepath.Join(dir, "control.sock")
	if s, err := os.Lstat(path); err == nil {
		if s.Mode()&os.ModeSocket == 0 {
			return errors.New("operator socket path occupied")
		}
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			conn.Close()
			return errors.New("operator socket already active")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: operatorMux(data, h, counters, readOnly, clipSaves), ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	go func() {
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("operator service stopped: %v", err)
		}
	}()
	return nil
}

// operatorMux is the whole operator surface: stream stop, clip deletion and
// the private metrics snapshot. It is served only on the Unix socket above.
func operatorMux(data string, h *hub.Hub, counters *serverCounters, readOnly, clipSaves bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /streams/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !h.StopStream(id) {
			http.NotFound(w, r)
			return
		}
		log.Printf("operator: stopped stream %s", id)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /clips/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		err := h.DeleteSavedClip(id)
		if errors.Is(err, hub.ErrClipNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "clip not removed", http.StatusConflict)
			return
		}
		log.Printf("operator: deleted clip %s", id)
		w.WriteHeader(http.StatusNoContent)
	})
	// Private counters only: this route exists on the operator socket mux
	// and nowhere on the public handler, so no count reaches a public client.
	mux.HandleFunc("GET /debug/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(operatorSnapshot(h, data, counters, readOnly, clipSaves))
	})
	return mux
}
