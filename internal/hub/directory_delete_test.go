package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
)

// A permanent deletion removes the persisted record and its cached
// verification document, refuses an in-flight verification that started
// before the deletion, and lets a genuinely newer recheck file only a
// pending record. Moderation blocks are untouched.
func TestHubDeleteMUDClearsVerificationAndSupersedesInflightVerify(t *testing.T) {
	store := gateStore(t)
	var fetches atomic.Int32
	h := New(Config{Directory: store, WellKnownFetcher: func(_ context.Context, domain string) (*attest.WellKnownDoc, error) {
		fetches.Add(1)
		return &attest.WellKnownDoc{
			Spec: attest.WellKnownSpec, Name: "Market", Slug: "market",
			Policy: attest.PolicyInfo{AllowClientStreams: true, MinDelaySec: 90},
		}, nil
	}})

	// Seed and list a verified record, then warm the hub's verification cache.
	if w := serveAdmission(h, http.MethodPost, "/v1/muds/verify", verifyBody, "192.0.2.40:1"); w.Code != http.StatusOK {
		t.Fatalf("seed verify: %d %s", w.Code, w.Body)
	}
	if _, err := h.ReviewMUD("market", directory.StatusListed, "zach"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.fetchWellKnown(context.Background(), "market.example"); err != nil {
		t.Fatal(err)
	}
	if !h.wellKnownCached("market.example") {
		t.Fatal("expected warm well-known cache before delete")
	}
	if _, err := h.Block("broadcaster", "alice", "synthetic moderation block", "zach"); err != nil {
		t.Fatal(err)
	}

	// An explicit verification that starts before the delete and is still
	// fetching when the delete lands must be superseded by the delete barrier.
	started := make(chan struct{})
	release := make(chan struct{})
	h.wellKnownFetcher = func(_ context.Context, _ string) (*attest.WellKnownDoc, error) {
		close(started)
		<-release
		return &attest.WellKnownDoc{
			Spec: attest.WellKnownSpec, Name: "Market Stale", Slug: "market",
			Policy: attest.PolicyInfo{AllowClientStreams: true},
		}, nil
	}
	type result struct {
		code int
		body string
	}
	verifyCh := make(chan result, 1)
	go func() {
		w := serveAdmission(h, http.MethodPost, "/v1/muds/verify", verifyBody, "192.0.2.41:1")
		verifyCh <- result{code: w.Code, body: w.Body.String()}
	}()
	<-started

	deleted, err := h.DeleteMUD("market")
	if err != nil || deleted.Slug != "market" || deleted.Domain != "market.example" {
		t.Fatalf("DeleteMUD: %+v %v", deleted, err)
	}
	close(release)
	if got := <-verifyCh; got.code != http.StatusConflict {
		t.Fatalf("in-flight verify after delete: %d %s, want 409", got.code, got.body)
	}
	if _, found, err := store.GetMUD("market"); err != nil || found {
		t.Fatalf("record present after delete and superseded verify: found=%v err=%v", found, err)
	}
	if h.wellKnownCached("market.example") {
		t.Fatal("deleted domain still cached")
	}
	if blocks := h.Blocks(); len(blocks) != 1 || blocks[0].Target != "alice" {
		t.Fatalf("moderation block lost during directory delete: %+v", blocks)
	}
	if pub := listedMUDs(t, h); len(pub) != 0 {
		t.Fatalf("public directory after delete: %+v", pub)
	}

	// A fresh recheck started after the deletion fetches again (no stale cache)
	// and files only a pending submission — never a listed record.
	h.wellKnownFetcher = func(_ context.Context, _ string) (*attest.WellKnownDoc, error) {
		fetches.Add(1)
		return &attest.WellKnownDoc{
			Spec: attest.WellKnownSpec, Name: "Market Fresh", Slug: "market",
			Policy: attest.PolicyInfo{AllowClientStreams: true},
		}, nil
	}
	before := fetches.Load()
	w := serveAdmission(h, http.MethodPost, "/v1/muds/verify", verifyBody, "192.0.2.42:1")
	if w.Code != http.StatusOK {
		t.Fatalf("fresh verify after delete: %d %s", w.Code, w.Body)
	}
	var rec directory.MUDRecord
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Status != directory.StatusPending || rec.Name != "Market Fresh" || fetches.Load() != before+1 {
		t.Fatalf("fresh verify not fetched fresh / not pending: %+v fetches=%d->%d", rec, before, fetches.Load())
	}
	if pub := listedMUDs(t, h); len(pub) != 0 {
		t.Fatalf("re-verified deleted MUD appeared publicly: %+v", pub)
	}
	if blocks := h.Blocks(); len(blocks) != 1 || blocks[0].Target != "alice" {
		t.Fatalf("moderation block lost after re-verify: %+v", blocks)
	}
}

// A well-known fetch already in flight when the record is permanently
// deleted must not repopulate the verification cache after the delete.
func TestHubDeleteMUDBlocksInflightWellKnownCacheRepopulate(t *testing.T) {
	store := gateStore(t)
	if err := store.UpsertMUD(directory.MUDRecord{Slug: "market", Domain: "market.example", Name: "Market", Verified: true}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	h := New(Config{Directory: store, WellKnownFetcher: func(_ context.Context, _ string) (*attest.WellKnownDoc, error) {
		close(started)
		<-release
		return &attest.WellKnownDoc{Spec: attest.WellKnownSpec, Name: "Market", Slug: "market"}, nil
	}})
	done := make(chan error, 1)
	go func() {
		_, err := h.fetchWellKnown(context.Background(), "market.example")
		done <- err
	}()
	<-started
	if _, err := h.DeleteMUD("market"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if h.wellKnownCached("market.example") {
		t.Fatal("in-flight fetch repopulated deleted domain cache")
	}
}

type failingDeleteStore struct {
	directory.Store
	err error
}

func (s *failingDeleteStore) DeleteMUD(string) (directory.MUDRecord, error) {
	return directory.MUDRecord{}, s.err
}

// A failed durable delete leaves the listing, cache and policy generation
// untouched; deleting a missing slug or using a storeless hub errors cleanly.
func TestHubDeleteMUDBoundaryAndSafeFailure(t *testing.T) {
	storeless := New(Config{})
	if _, err := storeless.DeleteMUD("market"); !errors.Is(err, ErrDirectoryUnavailable) {
		t.Fatalf("storeless DeleteMUD err = %v, want ErrDirectoryUnavailable", err)
	}

	store := gateStore(t)
	boom := errors.New("synthetic disk failure")
	h := New(Config{Directory: &failingDeleteStore{Store: store, err: boom}})
	if err := store.UpsertMUD(directory.MUDRecord{
		Slug: "market", Domain: "market.example", Name: "Market", Verified: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReviewMUD("market", directory.StatusListed, "zach"); err != nil {
		t.Fatal(err)
	}
	h.wkCache["market.example"] = cachedWellKnown{fetchedAt: h.nowFn().UTC()}
	g := &h.pairing.policy
	g.mu.RLock()
	genBefore := g.gen
	g.mu.RUnlock()

	_, err := h.DeleteMUD("market")
	if !errors.Is(err, boom) {
		t.Fatalf("DeleteMUD err = %v, want %v", err, boom)
	}
	g.mu.RLock()
	genAfter := g.gen
	g.mu.RUnlock()
	if genAfter != genBefore {
		t.Fatalf("policy generation bumped on failed delete: %d -> %d", genBefore, genAfter)
	}
	if !h.wellKnownCached("market.example") {
		t.Fatal("cache invalidated on failed delete")
	}
	if pub := listedMUDs(t, h); len(pub) != 1 || pub[0].Slug != "market" {
		t.Fatalf("public listing changed on failed delete: %+v", pub)
	}

	realHub := New(Config{Directory: store})
	if _, err := realHub.DeleteMUD("ghost"); !errors.Is(err, directory.ErrMUDNotFound) {
		t.Fatalf("missing slug err = %v, want ErrMUDNotFound", err)
	}
}
