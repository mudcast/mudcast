package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	"github.com/mudcast/mudcast/internal/hub"
)

func syntheticDoc(domain string) *attest.WellKnownDoc {
	slug := strings.TrimSuffix(domain, ".example")
	return &attest.WellKnownDoc{
		Spec: attest.WellKnownSpec, Name: strings.ToUpper(slug[:1]) + slug[1:], Slug: slug,
		PlayURL: "https://" + domain + "/play",
		Policy:  attest.PolicyInfo{AllowClientStreams: true, MinDelaySec: 45},
	}
}

func publicMUDSlugs(t *testing.T, h *hub.Hub, remoteAddr string) []string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://local/v1/muds", nil)
	req.RemoteAddr = remoteAddr
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /v1/muds: %d %s", w.Code, w.Body)
	}
	var list []directory.MUDRecord
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(list))
	for _, r := range list {
		if r.ReviewedBy != "" {
			t.Errorf("public listing leaked reviewer: %+v", r)
		}
		out = append(out, r.Slug)
	}
	return out
}

// Hide is immediate, reversible, persistent and keeps ownership and policy;
// permanent deletion is a separate explicit socket-only action that removes
// the record and cached verification state, survives rechecks and restarts,
// leaves moderation blocks alone and fails safely with an audit trail.
func TestOperatorHideVersusPermanentDelete(t *testing.T) {
	base := t.TempDir()
	// Keep the store in a nested directory so tests can simulate an I/O
	// failure by replacing the directory with a regular file (works as root).
	storeDir := filepath.Join(base, "store")
	storePath := filepath.Join(storeDir, "directory.json")
	dirStore, err := directory.OpenFileStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(hub.Config{
		Directory: dirStore,
		WellKnownFetcher: func(_ context.Context, domain string) (*attest.WellKnownDoc, error) {
			return syntheticDoc(domain), nil
		},
	})

	var remoteIP atomic.Int32
	verifyDomain := func(domain string) (int, directory.MUDRecord) {
		t.Helper()
		ip := remoteIP.Add(1)
		req := httptest.NewRequest(http.MethodPost, "http://local/v1/muds/verify",
			strings.NewReader(fmt.Sprintf(`{"domain":%q}`, domain)))
		req.RemoteAddr = fmt.Sprintf("192.0.2.%d:1234", ip%250+1)
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, req)
		var rec directory.MUDRecord
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, rec
	}

	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldLog)

	// Operator server with -read-only on: removal controls stay available.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := operatorServer(ctx, base, h, &serverCounters{}, true, false); err != nil {
		if errors.Is(err, syscall.EPERM) {
			t.Skipf("unix socket listen not permitted in this environment: %v", err)
		}
		t.Fatal(err)
	}
	socket := filepath.Join(base, "operator", "control.sock")
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	defer client.CloseIdleConnections()

	call := func(method, path string) (int, http.Header, string) {
		t.Helper()
		req, _ := http.NewRequest(method, "http://local"+path, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q, want no-store", method, path, cc)
		}
		if origin := resp.Header.Get("Access-Control-Allow-Origin"); origin != "" {
			t.Errorf("%s %s set CORS origin %q on operator socket", method, path, origin)
		}
		return resp.StatusCode, resp.Header, string(body)
	}

	for _, domain := range []string{"alpha.example", "beta.example", "gamma.example"} {
		if code, rec := verifyDomain(domain); code != http.StatusOK || rec.Status != directory.StatusPending {
			t.Fatalf("seed verify %s: %d %+v", domain, code, rec)
		}
	}
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if code, _, body := call(http.MethodPost, "/muds/"+slug+"/list?by=zach"); code != http.StatusOK {
			t.Fatalf("list %s: %d %s", slug, code, body)
		}
	}
	if got := strings.Join(publicMUDSlugs(t, h, "192.0.2.100:1"), ","); got != "alpha,beta,gamma" {
		t.Fatalf("listed public order = %q, want alpha,beta,gamma", got)
	}

	// Moderation blocks are independent of directory listing removal.
	if code, _, body := call(http.MethodPut, "/blocks/broadcaster/carol?by=zach&reason=synthetic"); code != http.StatusOK {
		t.Fatalf("create block: %d %s", code, body)
	}

	// --- Prompt hide ---
	if code, _, body := call(http.MethodPost, "/muds/alpha/hide?by=grace"); code != http.StatusOK {
		t.Fatalf("hide alpha: %d %s", code, body)
	}
	if got := strings.Join(publicMUDSlugs(t, h, "192.0.2.101:1"), ","); got != "beta,gamma" {
		t.Fatalf("public directory right after hide = %q, want beta,gamma", got)
	}
	{
		req := httptest.NewRequest(http.MethodGet, "http://local/v1/muds/alpha/badge.svg", nil)
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, req)
		if !strings.Contains(w.Body.String(), `data-mudcast-status="unlisted"`) {
			t.Fatalf("hidden badge is not unlisted:\n%s", w.Body)
		}
		req = httptest.NewRequest(http.MethodGet, "http://local/m/alpha", nil)
		w = httptest.NewRecorder()
		h.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
			t.Fatalf("hidden /m/alpha: %d Location=%q, want 302 /", w.Code, w.Header().Get("Location"))
		}
	}

	// Rechecks and crawls while hidden never republish or loosen policy.
	if code, rec := verifyDomain("alpha.example"); code != http.StatusOK || rec.Status != directory.StatusHidden {
		t.Fatalf("verify while hidden: %d %+v", code, rec)
	}
	if _, _, err := dirStore.UpdateMSSP("alpha", map[string]string{"PLAYERS": "99"}, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("MSSP update on hidden: %v", err)
	}
	if got := strings.Join(publicMUDSlugs(t, h, "192.0.2.102:1"), ","); got != "beta,gamma" {
		t.Fatalf("rechecks while hidden changed public directory: %q", got)
	}
	// Survives a store restart (persisted hidden state and ownership).
	reloaded, err := directory.OpenFileStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok, _ := reloaded.GetMUD("alpha"); !ok || rec.Status != directory.StatusHidden || rec.Domain != "alpha.example" || rec.MinDelaySec != 45 {
		t.Fatalf("hidden record not persisted with policy: %+v ok=%v", rec, ok)
	}
	if err := reloaded.UpsertMUD(directory.MUDRecord{Slug: "other", Domain: "alpha.example", Name: "Other"}); !errors.Is(err, directory.ErrDomainBound) {
		t.Fatalf("hidden domain binding lost: %v", err)
	}

	// --- Deliberate permanent deletion ---
	// Not reachable on the public listener in any spelling.
	for _, target := range []string{"/muds/alpha?confirm=alpha", "/v1/muds/alpha?confirm=alpha"} {
		req := httptest.NewRequest(http.MethodDelete, "http://local"+target, nil)
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("public DELETE %s: %d", target, w.Code)
		}
	}
	// Explicit confirmation required; wrong slug or missing confirm refuses.
	for _, target := range []string{"/muds/alpha", "/muds/alpha?confirm=beta", "/muds/alpha?confirm="} {
		if code, _, _ := call(http.MethodDelete, target); code != http.StatusBadRequest {
			t.Fatalf("DELETE %s without valid confirm = %d, want 400", target, code)
		}
	}
	if _, ok, _ := dirStore.GetMUD("alpha"); !ok {
		t.Fatal("unconfirmed delete removed record")
	}
	if strings.Contains(logs.String(), "deleted mud") {
		t.Fatalf("failed confirmation logged a deletion:\n%s", logs.String())
	}

	// Safe failure: simulate a real flush failure and confirm nothing changes.
	if err := os.Rename(storeDir, filepath.Join(base, "store-aside")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storeDir, []byte("blocking file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, body := call(http.MethodDelete, "/muds/alpha?confirm=ALPHA&by=grace"); code != http.StatusConflict {
		t.Fatalf("delete during I/O failure = %d %s, want 409", code, body)
	}
	if rec, ok, _ := dirStore.GetMUD("alpha"); !ok || rec.Status != directory.StatusHidden {
		t.Fatalf("failed delete lost hidden record: %+v ok=%v", rec, ok)
	}
	if code, _, body := call(http.MethodGet, "/muds?status=hidden"); code != http.StatusOK || !strings.Contains(body, `"alpha"`) {
		t.Fatalf("queue after failed delete lost alpha: %d %s", code, body)
	}
	if !strings.Contains(logs.String(), "operator: failed to delete mud alpha (by grace)") || strings.Contains(logs.String(), "operator: deleted mud alpha") {
		t.Fatalf("failure audit log wrong:\n%s", logs.String())
	}
	// Restore the store directory on disk and retry the exact same delete.
	if err := os.Remove(storeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(base, "store-aside"), storeDir); err != nil {
		t.Fatal(err)
	}

	code, _, body := call(http.MethodDelete, "/muds/alpha?confirm=ALPHA&by=grace")
	if code != http.StatusOK {
		t.Fatalf("confirmed delete = %d %s, want 200", code, body)
	}
	var deleted directory.MUDRecord
	if err := json.Unmarshal([]byte(body), &deleted); err != nil || deleted.Slug != "alpha" || deleted.Domain != "alpha.example" {
		t.Fatalf("deleted record body: %+v err=%v", deleted, err)
	}
	if _, ok, _ := dirStore.GetMUD("alpha"); ok {
		t.Fatal("record still in store after delete")
	}
	if code, _, body := call(http.MethodGet, "/muds"); code != http.StatusOK || strings.Contains(body, `"slug":"alpha"`) {
		t.Fatalf("deleted record still in operator queue: %d %s", code, body)
	}
	// Persisted on disk and absent after a store restart.
	raw, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("alpha.example")) {
		t.Fatalf("deleted record's verification fields still on disk:\n%s", raw)
	}
	reloaded, err = directory.OpenFileStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := reloaded.GetMUD("alpha"); ok {
		t.Fatal("deleted record resurrected from disk")
	}
	// Deleting it again is a 404 and does not write a second success log.
	if code, _, _ := call(http.MethodDelete, "/muds/alpha?confirm=alpha"); code != http.StatusNotFound {
		t.Fatalf("repeat delete = %d, want 404", code)
	}
	if got := strings.Count(logs.String(), "operator: deleted mud alpha (by grace)"); got != 1 {
		t.Fatalf("delete audit log count = %d, want 1:\n%s", got, logs.String())
	}

	// Remaining listings and moderation blocks are untouched; ranking order
	// of the surviving public listings is unchanged.
	if got := strings.Join(publicMUDSlugs(t, h, "192.0.2.103:1"), ","); got != "beta,gamma" {
		t.Fatalf("surviving public directory order = %q, want beta,gamma", got)
	}
	if code, _, body := call(http.MethodGet, "/blocks"); code != http.StatusOK || !strings.Contains(body, `"target":"carol"`) {
		t.Fatalf("moderation block lost after hide/delete: %d %s", code, body)
	}

	// A later recheck of the domain starts cleanly as pending (domain binding
	// was released by deletion, not kept as hidden) and never auto-publishes.
	if code, rec := verifyDomain("alpha.example"); code != http.StatusOK || rec.Status != directory.StatusPending {
		t.Fatalf("recheck after permanent delete = %d %+v, want pending 200", code, rec)
	}
	if got := strings.Join(publicMUDSlugs(t, h, "192.0.2.104:1"), ","); got != "beta,gamma" {
		t.Fatalf("recheck after delete published listing: %q", got)
	}
}
