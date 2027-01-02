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
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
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

// statusRank orders the review queue: pending submissions first, then what
// is public, then what was removed.
func statusRank(status string) int {
	switch status {
	case directory.StatusPending:
		return 0
	case directory.StatusListed:
		return 1
	default:
		return 2
	}
}

// reviewMUDHandler is the operator's list/hide action. The record is
// returned as stored, reviewer included, so the decision can be checked.
func reviewMUDHandler(h *hub.Hub, action, status string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		rec, err := h.ReviewMUD(r.PathValue("slug"), status, r.URL.Query().Get("by"))
		switch {
		case errors.Is(err, hub.ErrDirectoryUnavailable):
			http.Error(w, "directory store is not configured", http.StatusServiceUnavailable)
			return
		case errors.Is(err, directory.ErrMUDNotFound):
			http.NotFound(w, r)
			return
		case err != nil:
			http.Error(w, "listing not updated", http.StatusConflict)
			return
		}
		log.Printf("operator: %s mud %s (by %s)", action, rec.Slug, rec.ReviewedBy)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rec)
	}
}

// deleteMUDHandler permanently deletes a MUD record and clears the hub's
// cached verification state for its domain. Unlike hide (which is reversible
// review state and keeps ownership and policy), deletion requires an explicit
// ?confirm= matching the record's slug so a mistyped or habitual DELETE cannot
// release a MUD's slug/domain binding and policy by accident.
func deleteMUDHandler(h *hub.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		slug := strings.TrimSpace(r.PathValue("slug"))
		confirm := strings.TrimSpace(r.URL.Query().Get("confirm"))
		if slug == "" || confirm == "" || !strings.EqualFold(confirm, slug) {
			http.Error(w, "permanent deletion requires ?confirm=<slug> matching the slug; use POST /muds/{slug}/hide to hide", http.StatusBadRequest)
			return
		}
		by := hub.SanitizeOperatorText(r.URL.Query().Get("by"), 64)
		if by == "" {
			by = "operator"
		}
		rec, err := h.DeleteMUD(slug)
		switch {
		case errors.Is(err, hub.ErrDirectoryUnavailable):
			http.Error(w, "directory store is not configured", http.StatusServiceUnavailable)
			return
		case errors.Is(err, directory.ErrMUDNotFound):
			http.NotFound(w, r)
			return
		case err != nil:
			log.Printf("operator: failed to delete mud %s (by %s): %v", slug, by, err)
			http.Error(w, "listing not deleted", http.StatusConflict)
			return
		}
		log.Printf("operator: deleted mud %s (by %s)", rec.Slug, by)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rec)
	}
}

// blockHandler is the operator's block action. PUT records (or re-records,
// with a fresh note) the refusal of a stream id or broadcaster handle and the
// hub enforces it at once: what it covers is stopped and its grants revoked,
// pairing and ingest are refused from now on. DELETE lifts it; nothing
// restarts by itself, and the record is kept as a lifted decision for the
// retention period. ?reason= (PUT), ?ttl= (PUT) and ?by= are optional
// operator text; a ttl makes the block expire on its own. The decision is
// returned as stored, reviewer and note included, and logged
// with them: operator-authored text on a private socket, never request data
// from the public listener.
func blockHandler(h *hub.Hub, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		kind, target := r.PathValue("kind"), r.PathValue("target")
		by := hub.SanitizeOperatorText(r.URL.Query().Get("by"), 64)
		var (
			b   hub.Block
			err error
		)
		if action == "blocked" {
			var ttl time.Duration
			if ttl, err = hub.ParseBlockTTL(r.URL.Query().Get("ttl")); err == nil {
				b, err = h.BlockFor(kind, target, r.URL.Query().Get("reason"), by, ttl)
			}
		} else {
			b, err = h.Unblock(kind, target, by)
		}
		failed := "block not recorded"
		if action != "blocked" {
			failed = "block not lifted"
		}
		switch {
		case errors.Is(err, hub.ErrInvalidBlockTarget), errors.Is(err, hub.ErrInvalidBlockTTL):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case errors.Is(err, hub.ErrBlockNotFound):
			http.NotFound(w, r)
			return
		case err != nil:
			http.Error(w, failed, http.StatusConflict)
			return
		}
		if action == "blocked" {
			note, until := "", ""
			if b.Reason != "" {
				note = ": " + b.Reason
			}
			if !b.ExpiresAt.IsZero() {
				until = ", until " + b.ExpiresAt.Format(time.RFC3339)
			}
			log.Printf("operator: blocked %s %s (by %s%s)%s", b.Kind, hub.RedactLogTarget(b.Target), b.By, until, note)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(b)
			return
		}
		if by == "" {
			by = "operator"
		}
		log.Printf("operator: unblocked %s %s (by %s)", b.Kind, hub.RedactLogTarget(b.Target), by)
		w.WriteHeader(http.StatusNoContent)
	}
}

// operatorMux is the whole operator surface: stream stop, clip deletion,
// broadcast blocks, directory review (the only way a listing becomes public
// or is removed from public surfaces) and the private metrics snapshot. It is
// served only on the Unix socket above.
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
	// Review queue: every record with its lifecycle (pending, listed,
	// hidden), pending first. ?status= narrows it to one state. This is the
	// only place pending and hidden listings are served.
	mux.HandleFunc("GET /muds", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		want := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
		if want != "" && want != directory.StatusPending && want != directory.StatusListed && want != directory.StatusHidden {
			http.Error(w, "status must be pending, listed or hidden", http.StatusBadRequest)
			return
		}
		recs, err := h.MUDRecords(true)
		if err != nil {
			http.Error(w, "directory unavailable", http.StatusServiceUnavailable)
			return
		}
		recs = slices.DeleteFunc(recs, func(rec directory.MUDRecord) bool {
			return want != "" && rec.Status != want
		})
		slices.SortFunc(recs, func(a, b directory.MUDRecord) int {
			if ra, rb := statusRank(a.Status), statusRank(b.Status); ra != rb {
				return ra - rb
			}
			// Listings the daily declaration checks flagged for human
			// review (three consecutive failures) lead their status group.
			if a.DeclarationNeedsReview != b.DeclarationNeedsReview {
				if a.DeclarationNeedsReview {
					return -1
				}
				return 1
			}
			if na, nb := strings.ToLower(a.Name), strings.ToLower(b.Name); na != nb {
				return strings.Compare(na, nb)
			}
			return strings.Compare(a.Slug, b.Slug)
		})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(recs)
	})
	mux.HandleFunc("POST /muds/{slug}/list", reviewMUDHandler(h, "listed", directory.StatusListed))
	mux.HandleFunc("POST /muds/{slug}/hide", reviewMUDHandler(h, "hid", directory.StatusHidden))
	mux.HandleFunc("DELETE /muds/{slug}", deleteMUDHandler(h))
	// Blocks in force, newest first; the reason and reviewer are operator
	// notes, served only here. ?state= narrows the answer: lifted and expired
	// are the records no longer in force that are still retained (each with
	// lifted_at, lifted_by and purge_at, when the retention sweep deletes
	// it); all is both.
	mux.HandleFunc("GET /blocks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		state := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("state")))
		var blocks []hub.Block
		switch state {
		case "", "active":
			blocks = h.Blocks()
		case "lifted", "expired":
			blocks = slices.DeleteFunc(h.BlockHistory(), func(b hub.Block) bool { return string(b.State) != state })
		case "all":
			blocks = append(h.Blocks(), h.BlockHistory()...)
		default:
			http.Error(w, "state must be active, lifted, expired or all", http.StatusBadRequest)
			return
		}
		if blocks == nil {
			blocks = []hub.Block{}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(blocks)
	})
	mux.HandleFunc("PUT /blocks/{kind}/{target}", blockHandler(h, "blocked"))
	mux.HandleFunc("DELETE /blocks/{kind}/{target}", blockHandler(h, "unblocked"))
	// Private counters only: this route exists on the operator socket mux
	// and nowhere on the public handler, so no count reaches a public client.
	// Canonical principals of active/paired broadcasters and their principal
	// block targets (principal:<provider>:<subject>). Private operator socket
	// only: provider subjects must never appear on the public mux.
	mux.HandleFunc("GET /principals", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(h.BroadcasterIdentities())
	})
	mux.HandleFunc("GET /debug/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(operatorSnapshot(h, data, counters, readOnly, clipSaves))
	})
	return mux
}
