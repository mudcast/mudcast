package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

const verifyBody = `{"domain":"market.example"}`

func gateStore(t *testing.T) directory.Store {
	t.Helper()
	store, err := directory.OpenFileStore(t.TempDir() + "/d.json")
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func gateDoc(stop ...string) *attest.WellKnownDoc {
	return &attest.WellKnownDoc{
		Spec: attest.WellKnownSpec, Slug: "market",
		Policy: attest.PolicyInfo{AllowClientStreams: true, StopStreams: stop},
	}
}

// hookStore runs after once a directory listing has been read.
type hookStore struct {
	directory.Store
	after func()
}

func (s *hookStore) ListMUDs(f directory.MUDFilter) ([]directory.MUDRecord, error) {
	list, err := s.Store.ListMUDs(f)
	if after := s.after; after != nil {
		s.after = nil
		after()
	}
	return list, err
}

// A stop published between a hello's policy read and its registration must win.
func TestAdmissionPolicyChangeDuringHello(t *testing.T) {
	store := &hookStore{Store: gateStore(t)}
	h := New(Config{Directory: store, WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
		return gateDoc("s1"), nil
	}})
	store.after = func() {
		if w := serveAdmission(h, "POST", "/v1/muds/verify", verifyBody, "192.0.2.2:1"); w.Code != http.StatusOK {
			t.Errorf("verify: %d %s", w.Code, w.Body)
		}
	}
	meta := testMeta("s1", 0, true)
	meta.MUD = "market"
	body, err := json.Marshal(mudcast.BatchRequest{StreamID: "s1", Hello: &mudcast.HelloMessage{Meta: meta}})
	if err != nil {
		t.Fatal(err)
	}
	w := serveAdmission(h, "POST", "/v1/ingest/batch", string(body), "192.0.2.1:1")
	if w.Code != http.StatusServiceUnavailable || len(h.Streams()) != 0 {
		t.Fatalf("stale admission: %d %s", w.Code, w.Body)
	}
	// The retry sees the stop.
	if w := serveAdmission(h, "POST", "/v1/ingest/batch", string(body), "192.0.2.1:1"); w.Code == http.StatusOK || len(h.Streams()) != 0 {
		t.Fatalf("retry: %d %s", w.Code, w.Body)
	}
	gen := h.pairing.policy.gen
	serveAdmission(h, "POST", "/v1/muds/verify", verifyBody, "192.0.2.2:1")
	if h.pairing.policy.gen != gen {
		t.Fatal("unchanged policy advanced the generation")
	}
}

func TestAdmissionStaleVerifyCannotLiftStop(t *testing.T) {
	store := gateStore(t)
	h := New(Config{Directory: store})
	calls := 0
	h.wellKnownFetcher = func(context.Context, string) (*attest.WellKnownDoc, error) {
		calls++
		if calls > 1 {
			return gateDoc("s1"), nil
		}
		// A newer verification completes while this older fetch is in flight.
		if w := serveAdmission(h, "POST", "/v1/muds/verify", verifyBody, "192.0.2.2:1"); w.Code != http.StatusOK {
			t.Errorf("newer verify: %d %s", w.Code, w.Body)
		}
		return gateDoc(), nil
	}
	if w := serveAdmission(h, "POST", "/v1/muds/verify", verifyBody, "192.0.2.1:1"); w.Code != http.StatusConflict {
		t.Fatalf("stale verify: %d %s", w.Code, w.Body)
	}
	rec, _, err := store.GetMUD("market")
	if err != nil || len(rec.StopStreams) != 1 {
		t.Fatalf("stop lifted: %+v %v", rec, err)
	}
	doc, err := h.fetchWellKnown(context.Background(), "market.example")
	if err != nil || len(doc.Policy.StopStreams) != 1 {
		t.Fatalf("stale document cached: %+v %v", doc, err)
	}
}

func TestAdmissionAttestationFetchQuota(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	fetches := 0
	h := New(Config{Now: func() time.Time { return now }, WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
		fetches++
		return nil, errors.New("unreachable")
	}})
	last := 0
	for i := 0; i < 11; i++ {
		body, err := json.Marshal(mudcast.BatchRequest{StreamID: "s1", Hello: &mudcast.HelloMessage{
			Meta:        testMeta("s1", 0, true),
			Attestation: &mudcast.SessionAttestation{Domain: fmt.Sprintf("m%d.example", i), MUD: "market"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		last = serveAdmission(h, "POST", "/v1/ingest/batch", string(body), "192.0.2.1:1").Code
	}
	if last != http.StatusTooManyRequests || fetches != 10 {
		t.Fatalf("code %d, fetches %d", last, fetches)
	}
}

func TestAdmissionTokenCapAndDroppedStats(t *testing.T) {
	h := New(Config{})
	approve := func(who string) (mudcast.DeviceCodeResponse, error) {
		code, err := h.pairing.Create(mudcast.DeviceCodeRequest{}, "http://x")
		if err != nil {
			t.Fatal(err)
		}
		_, err = h.pairing.Approve(code.UserCode, who)
		return code, err
	}
	code, err := approve("pippin")
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := h.pairing.Poll(code.DeviceCode)

	stats := func(token string) (int, string) {
		r := httptest.NewRequest("GET", "/v1/ingest/stats?stream_id=other", nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if c, _ := stats(""); c != http.StatusUnauthorized {
		t.Fatalf("anonymous stats: %d", c)
	}
	if c, _ := stats(tok.AccessToken); c != http.StatusNotFound {
		t.Fatalf("no stream yet: %d", c)
	}
	if _, err := h.RegisterStreamAuth(mudcast.HelloMessage{Meta: testMeta(tok.StreamID, 0, true)}, true); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.streams[tok.StreamID].droppedFrames = 3
	h.mu.Unlock()
	if c, body := stats(tok.AccessToken); c != http.StatusOK || !strings.Contains(body, `"dropped_frames":3`) {
		t.Fatalf("stats: %d %s", c, body)
	}

	for i := 1; i < maxTokensPerBroadcaster; i++ {
		if _, err := approve("pippin"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := approve("PIPPIN"); !errors.Is(err, ErrTooManyTokens) {
		t.Fatalf("per-broadcaster cap: %v", err)
	}
	if _, err := approve("merry"); err != nil {
		t.Fatal(err)
	}
}
