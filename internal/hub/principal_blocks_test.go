package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/auth"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func localPairingStore(t *testing.T) *PairingStore {
	t.Helper()
	return NewPairingStore(func() time.Time { return time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC) })
}

func mustCreateDevice(t *testing.T, s *PairingStore) mudcast.DeviceCodeResponse {
	t.Helper()
	dc, err := s.Create(mudcast.DeviceCodeRequest{MUD: "test-mud", Character: "Hero"}, "http://hub.example")
	if err != nil {
		t.Fatal(err)
	}
	return dc
}

func TestPrincipalBlockIsolationAndLegacyHandleCompat(t *testing.T) {
	h := New(Config{})
	dcA := mustCreateDevice(t, h.Pairing())
	// Two different provider accounts sharing the exact same public handle.
	if _, err := h.Pairing().ApproveWithPrincipal(dcA.UserCode, "sharedname", "discord:1111", mudcast.VisibilityPublic); err != nil {
		t.Fatal(err)
	}
	resA, status := h.Pairing().Poll(dcA.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("poll A status %d", status)
	}

	dcB := mustCreateDevice(t, h.Pairing())
	if _, err := h.Pairing().ApproveWithPrincipal(dcB.UserCode, "sharedname", "github:2222", mudcast.VisibilityPublic); err != nil {
		t.Fatal(err)
	}
	resB, _ := h.Pairing().Poll(dcB.DeviceCode)

	// Principal block targets only discord:1111, not the shared handle.
	if _, err := h.Block("broadcaster", "principal:discord:1111", "private note", "op"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.Pairing().ValidateToken(resA.AccessToken); ok {
		t.Fatal("principal block did not revoke blocked principal's grant")
	}
	if _, ok := h.Pairing().ValidateToken(resB.AccessToken); !ok {
		t.Fatal("principal block revoked a different provider account sharing the handle")
	}
	// Same principal with a renamed display handle is still blocked at approval.
	dcC := mustCreateDevice(t, h.Pairing())
	if _, err := h.Pairing().ApproveWithPrincipal(dcC.UserCode, "renamed-discord", "discord:1111", mudcast.VisibilityPublic); !errors.Is(err, ErrBlocked) {
		t.Fatalf("renamed principal approval err = %v, want ErrBlocked", err)
	}
	// Other principal with shared handle can still approve.
	dcD := mustCreateDevice(t, h.Pairing())
	if _, err := h.Pairing().ApproveWithPrincipal(dcD.UserCode, "sharedname", "github:2222", mudcast.VisibilityPublic); err != nil {
		t.Fatalf("unrelated principal blocked by collision: %v", err)
	}

	// Legacy handle block remains enforced (never dropped on load/upgrade).
	if _, err := h.Block("broadcaster", "SharedName", "legacy block", "op"); err != nil {
		t.Fatal(err)
	}
	dcE := mustCreateDevice(t, h.Pairing())
	if _, err := h.Pairing().ApproveWithPrincipal(dcE.UserCode, "sharedname", "github:3333", mudcast.VisibilityPublic); !errors.Is(err, ErrBlocked) {
		t.Fatalf("legacy handle block dropped: err = %v", err)
	}
}

func TestPrincipalTokenQuotaAndIngestBlockByPrincipal(t *testing.T) {
	s := localPairingStore(t)
	// Same principal with a changing handle still sums toward one 64-token cap.
	for i := 0; i < maxTokensPerBroadcaster; i++ {
		dc := mustCreateDevice(t, s)
		handle := fmt.Sprintf("handle-%d", i)
		if _, err := s.ApproveWithPrincipal(dc.UserCode, handle, "github:42", mudcast.VisibilityPublic); err != nil {
			t.Fatalf("approve %d: %v", i, err)
		}
	}
	over := mustCreateDevice(t, s)
	if _, err := s.ApproveWithPrincipal(over.UserCode, "fresh-handle-99", "github:42", mudcast.VisibilityPublic); !errors.Is(err, ErrTooManyTokens) {
		t.Fatalf("65th token for same principal err = %v, want ErrTooManyTokens", err)
	}
	// Different principal sharing a handle with holder #0 has its own budget.
	other := mustCreateDevice(t, s)
	if _, err := s.ApproveWithPrincipal(other.UserCode, "handle-0", "discord:42", mudcast.VisibilityPublic); err != nil {
		t.Fatalf("cross-provider quota collision: %v", err)
	}

	// Stream-level principal block refuses ingest even if handle changed.
	h := New(Config{})
	b, err := h.Block("broadcaster", "principal:github:42", "note", "op")
	if err != nil {
		t.Fatal(err)
	}
	if b.Target != "principal:github:42" {
		t.Fatalf("block target = %q", b.Target)
	}
	meta := testMeta("stream-p1", 0, true)
	meta.Broadcaster = "brand-new-login"
	_, err = h.registerProducer(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: meta},
		false, false, 0, mudcast.VisibilityPublic, &producerLease{principal: "github:42"})
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("hello under blocked principal with new handle err = %v, want ErrBlocked", err)
	}
	// Another principal with that same handle is not blocked by the principal block.
	_, err = h.registerProducer(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: meta},
		false, false, 0, mudcast.VisibilityPublic, &producerLease{principal: "discord:42"})
	if err != nil {
		t.Fatalf("unrelated principal blocked at hello: %v", err)
	}
}

func TestBlockStorePrincipalVersionsAndAmbiguousRefusal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blocks.json")
	s, err := OpenBlockStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := s.Add(BlockBroadcaster, "LegacyUser", "n", "op", now); err != nil {
		t.Fatal(err)
	}
	if v := readBlockVersion(t, path); v != 2 {
		t.Fatalf("legacy-only write version = %d, want 2", v)
	}
	target, err := PrincipalBlockTarget("github:4242")
	if err != nil || target != "principal:github:4242" {
		t.Fatalf("PrincipalBlockTarget = %q, %v", target, err)
	}
	if _, err := s.Add(BlockBroadcaster, target, "n", "op", now); err != nil {
		t.Fatal(err)
	}
	if v := readBlockVersion(t, path); v != principalBlockStoreVersion {
		t.Fatalf("principal-target write version = %d, want %d", v, principalBlockStoreVersion)
	}
	// Reopen: both principal and legacy handle blocks in force.
	s2, err := OpenBlockStore(path)
	if err != nil {
		t.Fatalf("reopen v3 store: %v", err)
	}
	if _, ok := s2.blockedPrincipal("github:4242"); !ok {
		t.Fatal("principal block missing after reload")
	}
	if _, ok := s2.blockedBroadcaster("legacyuser"); !ok {
		t.Fatal("legacy handle block missing after reload")
	}
	// Lift principal block: retained lifted record still keeps version 3.
	if _, err := s2.Remove(BlockBroadcaster, target, "op"); err != nil {
		t.Fatal(err)
	}
	if v := readBlockVersion(t, path); v != principalBlockStoreVersion {
		t.Fatalf("version after principal lift = %d, want 3 (retained record)", v)
	}

	// Ambiguous / malformed principal targets are refused, never treated as handles.
	badTargets := []string{
		"principal:", "principal:github:", "principal:gitlab:1", "principal:GitHub:1",
		"principal:github:a b", "principal:github:a:b", "principal:github:" + strings.Repeat("a", 129),
	}
	for _, tgt := range badTargets {
		if _, err := ParseBlockTarget(string(BlockBroadcaster), tgt); err == nil {
			t.Fatalf("ParseBlockTarget accepted %q", tgt)
		}
		badFile := filepath.Join(t.TempDir(), "blocks.json")
		content := `{"version":2,"blocks":[{"kind":"broadcaster","target":` + fmt.Sprintf("%q", tgt) + `,"state":"active","at":"2027-01-01T00:00:00Z"}]}`
		if err := os.WriteFile(badFile, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenBlockStore(badFile); err == nil {
			t.Fatalf("OpenBlockStore accepted malformed principal target %q", tgt)
		}
	}
	if _, err := ParseBlockTarget(string(BlockStream), "principal:github:1"); err == nil {
		t.Fatal("stream kind accepted reserved principal: prefix")
	}
	if _, err := PrincipalBlockTarget("not-a-principal"); err == nil {
		t.Fatal("PrincipalBlockTarget accepted invalid principal")
	}
}

func readBlockVersion(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f blockFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f.Version
}

func TestHTTPApprovePrincipalBindingAndNoPublicLeak(t *testing.T) {
	clk := newFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	mgr, err := auth.NewManager(auth.Config{
		SessionSecret:  []byte("9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"),
		IdentitySecret: []byte("afe51e4c3867d6509a722fde62d251b6a31b4aaa8082cd9bc3d178da97fbda89"),
		Now:            clk.Now,
		Providers: map[string]auth.ProviderConfig{
			auth.ProviderGitHub: {ClientID: "id", ClientSecret: "sec"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionCookie, err := mgr.IssueSessionCookie(auth.UserIdentity{
		Provider: auth.ProviderGitHub, Subject: "777777", Handle: "display-login",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Auth: mgr, RequireAuth: true, Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	approve := func(code, bodyHandle string) (*http.Response, map[string]any) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"user_code": code, "broadcaster": bodyHandle, "principal": "discord:forged", "provider_subject": "999"})
		r, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/device/approve", bytes.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", srv.URL)
		r.AddCookie(sessionCookie)
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp, body
	}

	dc, err := mudcast.RequestDeviceCode(context.Background(), srv.Client(), srv.URL, mudcast.DeviceCodeRequest{MUD: "test", Character: "Pip"})
	if err != nil {
		t.Fatal(err)
	}
	resp, body := approve(dc.UserCode, "forged-body-handle")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve status = %d, body = %v", resp.StatusCode, body)
	}
	// Poll via HTTP token endpoint so no extra grant is minted.
	pollBody, _ := json.Marshal(map[string]string{"device_code": dc.DeviceCode})
	pollReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/device/token", bytes.NewReader(pollBody))
	pollReq.Header.Set("Content-Type", "application/json")
	pollResp, err := srv.Client().Do(pollReq)
	if err != nil {
		t.Fatal(err)
	}
	var tokResp mudcast.DeviceTokenResponse
	_ = json.NewDecoder(pollResp.Body).Decode(&tokResp)
	pollResp.Body.Close()
	if pollResp.StatusCode != http.StatusOK {
		t.Fatalf("poll status %d: %+v", pollResp.StatusCode, tokResp)
	}
	if tokResp.Broadcaster != "display-login" {
		t.Fatalf("broadcaster = %q, want session handle display-login", tokResp.Broadcaster)
	}
	grantInfo, ok := h.Pairing().ValidateToken(tokResp.AccessToken)
	if !ok || grantInfo.Principal != "github:777777" || grantInfo.Broadcaster != "display-login" {
		t.Fatalf("stored grant = %+v, ok=%v", grantInfo, ok)
	}

	// Register producer and advance past publication horizon; public JSON must not carry subject/principal.
	meta := testMeta(grantInfo.StreamID, 0, true)
	if _, err := h.registerProducer(mudcast.HelloMessage{Type: "hello", Protocol: mudcast.ProtocolVersion, Meta: meta},
		true, false, 0, mudcast.VisibilityPublic, &producerLease{token: tokResp.AccessToken, principal: "github:777777"}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(2 * time.Second)
	for _, path := range []string{"/v1/streams", "/v1/streams/" + grantInfo.StreamID} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		text := w.Body.String()
		if strings.Contains(text, "777777") || strings.Contains(text, "github:") || strings.Contains(text, "principal") {
			t.Fatalf("public response %s leaked principal/subject: %s", path, text)
		}
		if !strings.Contains(text, "display-login") {
			t.Fatalf("public response missing handle: %s", text)
		}
	}

	// Operator lookup finds canonical block target privately.
	ids := h.BroadcasterIdentities()
	found := false
	for _, id := range ids {
		if id.StreamID == grantInfo.StreamID && id.Principal == "github:777777" && id.BlockTarget == "principal:github:777777" {
			found = true
		}
	}
	if !found {
		t.Fatalf("BroadcasterIdentities missing principal entry: %+v", ids)
	}

	// Block principal: future approval fails with generic 403 body containing neither subject nor operator note.
	if _, err := h.Block("broadcaster", "principal:github:777777", "operator-only-secret-reason", "op"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.Pairing().ValidateToken(tokResp.AccessToken); ok {
		t.Fatal("principal block left active grant valid")
	}
	dc2, err := mudcast.RequestDeviceCode(context.Background(), srv.Client(), srv.URL, mudcast.DeviceCodeRequest{MUD: "test"})
	if err != nil {
		t.Fatal(err)
	}
	resp2, body2 := approve(dc2.UserCode, "anything")
	if resp2.StatusCode != http.StatusForbidden || body2["code"] != "blocked" {
		t.Fatalf("blocked approval = %d %v", resp2.StatusCode, body2)
	}
	rawErr, _ := json.Marshal(body2)
	if strings.Contains(string(rawErr), "777777") || strings.Contains(string(rawErr), "principal") || strings.Contains(string(rawErr), "operator-only-secret-reason") {
		t.Fatalf("public block error leaked private details: %s", rawErr)
	}
}

func TestDelayedPollExpiresInAndRevokeHeaders(t *testing.T) {
	clk := newFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	s := NewPairingStore(clk.Now)
	dc := mustCreateDevice(t, s)
	if _, err := s.Approve(dc.UserCode, "alice"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(90 * time.Second)
	res, status := s.Poll(dc.DeviceCode)
	if status != http.StatusOK || res.ExpiresIn != int(ingestTokenTTL/time.Second)-90 {
		t.Fatalf("delayed poll ExpiresIn = %d (status %d), want %d", res.ExpiresIn, status, int(ingestTokenTTL/time.Second)-90)
	}

	h := New(Config{})
	for _, tc := range []struct {
		bearer string
		want   string
	}{
		{"", `Bearer realm="mudcast"`},
		{"Bearer " + ingestTokenPrefix + strings.Repeat("0", 64), `Bearer realm="mudcast", error="invalid_token"`},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://hub.example/v1/device/revoke", nil)
		r.Header.Set("Origin", "http://hub.example")
		if tc.bearer != "" {
			r.Header.Set("Authorization", tc.bearer)
		}
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != tc.want {
			t.Errorf("revoke status=%d WWW-Authenticate=%q, want 401 %q", w.Code, w.Header().Get("WWW-Authenticate"), tc.want)
		}
		if w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("revoke CORS/cache headers wrong: %v", w.Header())
		}
	}
}

func TestWSExpiresAfterTokenTTLWithFakeClock(t *testing.T) {
	clk := newFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	h := New(Config{RequireAuth: true, Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	dc := mustCreateDevice(t, h.Pairing())
	if _, err := h.Pairing().Approve(dc.UserCode, "alice"); err != nil {
		t.Fatal(err)
	}
	tok, status := h.Pairing().Poll(dc.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("poll %d", status)
	}
	ctx := context.Background()
	p, err := mudcast.DialWSWithToken(ctx, ingestURL(srv), tok.AccessToken, testMeta("ignored", 0, true))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx, "")
	clk.Advance(ingestTokenTTL + time.Second)
	_ = p.EmitOutput(ctx, []byte("after token ttl\n"), "")
	select {
	case <-p.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("producer not disconnected after token TTL elapsed")
	}
	if p.Err() == nil || !strings.Contains(p.Err().Error(), "unauthorized") {
		t.Fatalf("producer error = %v, want unauthorized", p.Err())
	}
}
