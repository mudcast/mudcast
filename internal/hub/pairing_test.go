package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestDevicePairingFullFlowAndAuthEnforcement(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC))
	webDir := filepath.Join("..", "..", "web")
	h := New(Config{
		RequireAuth: true,
		WebDir:      webDir,
		Now:         clk.Now,
	})

	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ingest"
	client := srv.Client()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Start RFC 8628 device code flow via SDK.
	codeResp, err := mudcast.RequestDeviceCode(ctx, client, srv.URL, mudcast.DeviceCodeRequest{
		MUD:             "darkpawns.org",
		MUDName:         "Dark Pawns",
		Character:       "Pippin",
		Title:           "Late-night Bakery Run",
		BroadcasterType: mudcast.BroadcasterAI,
	})
	if err != nil {
		t.Fatalf("RequestDeviceCode: %v", err)
	}
	if len(codeResp.DeviceCode) != 64 {
		t.Fatalf("expected 64-char hex device_code, got %d chars", len(codeResp.DeviceCode))
	}
	if len(codeResp.UserCode) != 7 || codeResp.UserCode[3] != '-' {
		t.Fatalf("expected XXX-XXX user_code, got %q", codeResp.UserCode)
	}
	if codeResp.ExpiresIn != 300 || codeResp.Interval != 2 {
		t.Fatalf("unexpected TTL/interval: expires_in=%d interval=%d", codeResp.ExpiresIn, codeResp.Interval)
	}
	if !strings.HasPrefix(codeResp.VerificationURI, srv.URL+"/pair") {
		t.Fatalf("unexpected verification_uri: %q", codeResp.VerificationURI)
	}

	// 2. Poll before approval -> HTTP 400 authorization_pending returned cleanly by SDK.
	pendingResp, err := mudcast.PollDeviceToken(ctx, client, srv.URL, codeResp.DeviceCode)
	if err != nil {
		t.Fatalf("PollDeviceToken pending returned error: %v", err)
	}
	if pendingResp.Error != "authorization_pending" {
		t.Fatalf("expected authorization_pending, got %+v", pendingResp)
	}

	// 3. GET /v1/device/lookup with normalized lowercase + spaces never leaks device_code.
	weirdCode := strings.ToLower(strings.ReplaceAll(codeResp.UserCode, "-", " "))
	lookupResp, err := client.Get(srv.URL + "/v1/device/lookup?code=" + strings.ReplaceAll(weirdCode, " ", "%20"))
	if err != nil {
		t.Fatalf("GET /v1/device/lookup: %v", err)
	}
	defer lookupResp.Body.Close()
	if lookupResp.StatusCode != http.StatusOK {
		t.Fatalf("expected lookup 200, got %d", lookupResp.StatusCode)
	}
	var lookupMap map[string]any
	if err := json.NewDecoder(lookupResp.Body).Decode(&lookupMap); err != nil {
		t.Fatalf("decode lookup: %v", err)
	}
	if _, leaked := lookupMap["device_code"]; leaked {
		t.Fatalf("lookup response leaked device_code: %+v", lookupMap)
	}
	if lookupMap["character"] != "Pippin" || lookupMap["mud_name"] != "Dark Pawns" {
		t.Fatalf("unexpected lookup metadata: %+v", lookupMap)
	}

	// 4. GET /pair serves pair.html.
	pairResp, err := client.Get(srv.URL + "/pair")
	if err != nil {
		t.Fatalf("GET /pair: %v", err)
	}
	pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusOK {
		t.Fatalf("expected GET /pair 200, got %d", pairResp.StatusCode)
	}

	// 5. Cross-origin or missing-Origin approve must be rejected with 403.
	approveBody, _ := json.Marshal(map[string]string{
		"user_code":   codeResp.UserCode,
		"broadcaster": "zax",
	})
	noOriginReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/device/approve", bytes.NewReader(approveBody))
	noOriginReq.Header.Set("Content-Type", "application/json")
	noOriginResp, err := client.Do(noOriginReq)
	if err != nil {
		t.Fatalf("approve without origin: %v", err)
	}
	noOriginResp.Body.Close()
	if noOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for approve without Origin, got %d", noOriginResp.StatusCode)
	}

	crossOriginReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/device/approve", bytes.NewReader(approveBody))
	crossOriginReq.Header.Set("Content-Type", "application/json")
	crossOriginReq.Header.Set("Origin", "https://evil.example")
	crossOriginResp, err := client.Do(crossOriginReq)
	if err != nil {
		t.Fatalf("cross-origin approve: %v", err)
	}
	crossOriginResp.Body.Close()
	if crossOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin approve, got %d", crossOriginResp.StatusCode)
	}

	// 6. Same-origin approve succeeds once.
	approveReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/device/approve", bytes.NewReader(approveBody))
	approveReq.Header.Set("Content-Type", "application/json")
	approveReq.Header.Set("Origin", srv.URL)
	approveResp, err := client.Do(approveReq)
	if err != nil {
		t.Fatalf("same-origin approve: %v", err)
	}
	defer approveResp.Body.Close()
	if approveResp.StatusCode != http.StatusOK {
		t.Fatalf("expected approve 200, got %d", approveResp.StatusCode)
	}
	var approveOut struct {
		OK       bool   `json:"ok"`
		StreamID string `json:"stream_id"`
		WatchURL string `json:"watch_url"`
	}
	if err := json.NewDecoder(approveResp.Body).Decode(&approveOut); err != nil {
		t.Fatalf("decode approve: %v", err)
	}
	if !approveOut.OK || approveOut.StreamID == "" || !strings.Contains(approveOut.WatchURL, approveOut.StreamID) {
		t.Fatalf("unexpected approve output: %+v", approveOut)
	}

	// 7. Double approve is rejected (409 Conflict).
	dupReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/device/approve", bytes.NewReader(approveBody))
	dupReq.Header.Set("Content-Type", "application/json")
	dupReq.Header.Set("Origin", srv.URL)
	dupResp, err := client.Do(dupReq)
	if err != nil {
		t.Fatalf("double approve: %v", err)
	}
	dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on double approve, got %d", dupResp.StatusCode)
	}

	// 8. First poll after approve returns HTTP 200 + mc_ingest_ token.
	tokResp, err := mudcast.PollDeviceToken(ctx, client, srv.URL, codeResp.DeviceCode)
	if err != nil {
		t.Fatalf("PollDeviceToken approved: %v", err)
	}
	if !strings.HasPrefix(tokResp.AccessToken, "mc_ingest_") {
		t.Fatalf("expected mc_ingest_ token prefix, got %q", tokResp.AccessToken)
	}
	if tokResp.TokenType != "Bearer" || tokResp.Broadcaster != "zax" || tokResp.StreamID != approveOut.StreamID {
		t.Fatalf("unexpected token response: %+v", tokResp)
	}

	// 9. Second poll is rejected (invalid_grant).
	secondResp, err := mudcast.PollDeviceToken(ctx, client, srv.URL, codeResp.DeviceCode)
	if err != nil {
		t.Fatalf("second PollDeviceToken returned error: %v", err)
	}
	if secondResp.Error != "invalid_grant" {
		t.Fatalf("expected invalid_grant on second poll, got %+v", secondResp)
	}

	// 10. DialWS without token or with wrong token rejected when RequireAuth=true.
	if _, err := mudcast.DialWS(ctx, wsURL, testMeta("attempted-hijack", 0, false)); err == nil {
		t.Fatalf("expected DialWS without token to fail when RequireAuth=true")
	}
	if _, err := mudcast.DialWSWithToken(ctx, wsURL, "mc_ingest_badtoken", testMeta("attempted-hijack", 0, false)); err == nil {
		t.Fatalf("expected DialWSWithToken with invalid token to fail")
	}

	// 11. Batch ingest without token rejected with 401.
	batchBody, _ := json.Marshal(mudcast.BatchRequest{StreamID: tokResp.StreamID, SessionID: "s1"})
	unauthBatchResp, err := client.Post(srv.URL+"/v1/ingest/batch", "application/json", bytes.NewReader(batchBody))
	if err != nil {
		t.Fatalf("unauth batch post: %v", err)
	}
	unauthBatchResp.Body.Close()
	if unauthBatchResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauth batch ingest, got %d", unauthBatchResp.StatusCode)
	}

	// 12. DialWSWithToken with valid token succeeds and enforces bound broadcaster + stream_id.
	spoofMeta := testMeta("someone-elses-stream", 0, true)
	spoofMeta.Broadcaster = "mallory"
	prod, err := mudcast.DialWSWithToken(ctx, wsURL, tokResp.AccessToken, spoofMeta)
	if err != nil {
		t.Fatalf("DialWSWithToken valid: %v", err)
	}
	welcome := prod.Welcome()
	if welcome.StreamID != tokResp.StreamID {
		t.Fatalf("expected hub to enforce stream_id %q, got %q", tokResp.StreamID, welcome.StreamID)
	}
	snap, err := h.Snapshot(tokResp.StreamID)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Meta.Broadcaster != "zax" {
		t.Fatalf("expected hub to enforce broadcaster 'zax', got %q", snap.Meta.Broadcaster)
	}
	if err := prod.Close(ctx, "stopped"); err != nil {
		t.Fatalf("prod.Close: %v", err)
	}

	// 13. RevokeToken invalidates future connections.
	h.Pairing().RevokeToken(tokResp.AccessToken)
	if _, err := mudcast.DialWSWithToken(ctx, wsURL, tokResp.AccessToken, spoofMeta); err == nil {
		t.Fatalf("expected revoked token to be rejected")
	}
}

func TestDevicePairingExpirationAndCap(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 19, 0, 0, 0, time.UTC))
	store := NewPairingStore(clk.Now)

	// Expiration test.
	dc, err := store.Create(mudcast.DeviceCodeRequest{MUD: "darkpawns.org", Character: "Frodo"}, "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	clk.Advance(301 * time.Second)

	if _, err := store.LookupByUserCode(dc.UserCode); !errors.Is(err, ErrPairingExpired) {
		t.Fatalf("expected ErrPairingExpired on lookup, got %v", err)
	}

	// Recreate and verify Poll returns expired_token.
	dc2, err := store.Create(mudcast.DeviceCodeRequest{MUD: "darkpawns.org", Character: "Sam"}, "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Create dc2: %v", err)
	}
	clk.Advance(301 * time.Second)
	pollResp, status := store.Poll(dc2.DeviceCode)
	if status != http.StatusBadRequest || pollResp.Error != "expired_token" {
		t.Fatalf("expected 400 expired_token, got status=%d resp=%+v", status, pollResp)
	}

	// Approve on expired code returns ErrPairingExpired.
	dc3, err := store.Create(mudcast.DeviceCodeRequest{MUD: "darkpawns.org", Character: "Merry"}, "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Create dc3: %v", err)
	}
	clk.Advance(301 * time.Second)
	if _, err := store.Approve(dc3.UserCode, "zax"); !errors.Is(err, ErrPairingExpired) {
		t.Fatalf("expected ErrPairingExpired on approve, got %v", err)
	}

	// Pending-code cap test (max 1024 returns ErrTooManyPending instead of evicting live codes).
	for i := 0; i < maxPendingDeviceCodes; i++ {
		if _, err := store.Create(mudcast.DeviceCodeRequest{MUD: "darkpawns.org"}, "http://127.0.0.1:8787"); err != nil {
			t.Fatalf("Create #%d unexpected error: %v", i, err)
		}
	}
	if _, err := store.Create(mudcast.DeviceCodeRequest{MUD: "darkpawns.org"}, "http://127.0.0.1:8787"); !errors.Is(err, ErrTooManyPending) {
		t.Fatalf("expected ErrTooManyPending at cap, got %v", err)
	}

	// Advance clock past TTL so expired codes are purged, then verify unambiguous charset.
	clk.Advance(301 * time.Second)
	for i := 0; i < 100; i++ {
		c, err := store.Create(mudcast.DeviceCodeRequest{}, "http://127.0.0.1:8787")
		if err != nil {
			t.Fatalf("Create charset #%d: %v", i, err)
		}
		if strings.ContainsAny(c.UserCode, "01IO") {
			t.Fatalf("user code %q contains ambiguous character", c.UserCode)
		}
	}
}

func TestBatchAuthEnforcementAndBinding(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))
	h := New(Config{RequireAuth: false, Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	// Create and approve a device code so we have a valid Bearer token.
	dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{
		MUD:       "darkpawns.org",
		Character: "Pippin",
		Title:     "Batch test",
	}, srv.URL)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	streamID, err := h.Pairing().Approve(dc.UserCode, "zax")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	tokResp, status := h.Pairing().Poll(dc.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("Poll status %d: %+v", status, tokResp)
	}

	// Even when RequireAuth=false, an invalid Bearer token is rejected with 401.
	body, _ := json.Marshal(mudcast.BatchRequest{
		BatchID:   "b-1",
		StreamID:  "spoof-stream",
		SessionID: "sess-1",
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta:     testMeta("spoof-stream", 0, false),
		},
		Frames: []mudcast.Frame{
			{Seq: 1, DtMS: 0, Code: mudcast.CodeOutput, Data: mustJSON(t, "hello\r\n")},
		},
	})
	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/ingest/batch", bytes.NewReader(body))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("Authorization", "Bearer mc_ingest_wrong")
	badResp, err := srv.Client().Do(badReq)
	if err != nil {
		t.Fatalf("bad batch req: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid Bearer token even when RequireAuth=false, got %d", badResp.StatusCode)
	}

	// Valid Bearer token overrides spoofed stream_id and broadcaster on batch ingest.
	goodReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/ingest/batch", bytes.NewReader(body))
	goodReq.Header.Set("Content-Type", "application/json")
	goodReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	goodResp, err := srv.Client().Do(goodReq)
	if err != nil {
		t.Fatalf("good batch req: %v", err)
	}
	defer goodResp.Body.Close()
	if goodResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid Bearer batch ingest, got %d", goodResp.StatusCode)
	}

	if _, err := h.Snapshot("spoof-stream"); !errors.Is(err, ErrStreamNotFound) {
		t.Fatalf("expected spoof-stream NOT to be created, got err=%v", err)
	}
	snap, err := h.Snapshot(streamID)
	if err != nil {
		t.Fatalf("expected bound stream %q to exist: %v", streamID, err)
	}
	if snap.Meta.Broadcaster != "zax" {
		t.Fatalf("expected broadcaster 'zax', got %q", snap.Meta.Broadcaster)
	}

	// Token expiry invalidates ValidateToken.
	clk.Advance(ingestTokenTTL + time.Second)
	if _, ok := h.Pairing().ValidateToken(tokResp.AccessToken); ok {
		t.Fatalf("expected expired token to fail ValidateToken")
	}
}
