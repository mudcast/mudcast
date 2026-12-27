package hub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func revokeRequest(t *testing.T, srv *httptest.Server, method, target, origin, bearer string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func issueToken(t *testing.T, h *Hub, srv *httptest.Server, broadcaster string) (string, string) {
	t.Helper()
	dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "darkpawns.org", Character: "Pippin"}, srv.URL)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	streamID, err := h.Pairing().Approve(dc.UserCode, broadcaster)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	tok, status := h.Pairing().Poll(dc.DeviceCode)
	if status != http.StatusOK || tok.AccessToken == "" {
		t.Fatalf("Poll status=%d resp=%+v", status, tok)
	}
	return tok.AccessToken, streamID
}

// S-15e: a broadcaster can revoke their own ingest token over an
// authenticated, same-origin POST. The token travels only in the
// Authorization header — never in the URL — and revoking stops the
// live stream and disconnects the producer.
func TestDeviceRevokeEndpointStopsLiveProducer(t *testing.T) {
	h, _, srv := ingestTestHub(t)
	ctx := context.Background()
	token, streamID := issueToken(t, h, srv, "alice")
	url := srv.URL + "/v1/device/revoke"

	p, err := mudcast.DialWSWithToken(ctx, ingestURL(srv), token, testMeta("spoofed", 0, true))
	if err != nil {
		t.Fatalf("DialWSWithToken: %v", err)
	}
	defer p.Close(ctx, "")

	cases := []struct {
		name   string
		method string
		target string
		origin string
		bearer string
		want   int
	}{
		{name: "missing origin", method: http.MethodPost, target: url, bearer: token, want: http.StatusForbidden},
		{name: "cross origin", method: http.MethodPost, target: url, origin: "https://evil.example", bearer: token, want: http.StatusForbidden},
		{name: "no bearer token", method: http.MethodPost, target: url, origin: srv.URL, want: http.StatusUnauthorized},
		{name: "token in query is not accepted", method: http.MethodPost, target: url + "?token=" + token, origin: srv.URL, want: http.StatusUnauthorized},
		{name: "unknown bearer token", method: http.MethodPost, target: url, origin: srv.URL, bearer: "mc_ingest_" + strings.Repeat("0", 64), want: http.StatusUnauthorized},
		{name: "GET is not revoke", method: http.MethodGet, target: url, origin: srv.URL, bearer: token, want: http.StatusMethodNotAllowed},
	}
	for _, tc := range cases {
		resp := revokeRequest(t, srv, tc.method, tc.target, tc.origin, tc.bearer)
		if resp.StatusCode != tc.want {
			t.Fatalf("%s: status = %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
		if _, ok := h.Pairing().ValidateToken(token); !ok {
			t.Fatalf("%s: token was revoked by a rejected request", tc.name)
		}
	}

	resp := revokeRequest(t, srv, http.MethodPost, url, srv.URL, token)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("same-origin revoke: status = %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("revoke must not grant CORS, got Access-Control-Allow-Origin: %q", got)
	}
	if _, ok := h.Pairing().ValidateToken(token); ok {
		t.Fatal("token still valid after revoke")
	}

	// The live producer is disconnected and the stream is gone.
	_ = p.EmitOutput(ctx, []byte("after revoke\n"), "")
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("producer not disconnected after revoke")
	}
	if p.Err() == nil || !strings.Contains(p.Err().Error(), "unauthorized") {
		t.Fatalf("producer error = %v, want unauthorized", p.Err())
	}
	if _, err := h.Snapshot(streamID); !errors.Is(err, ErrStreamNotFound) {
		t.Fatalf("Snapshot after revoke: err = %v, want ErrStreamNotFound", err)
	}
	if _, err := mudcast.DialWSWithToken(ctx, ingestURL(srv), token, testMeta("again", 0, true)); err == nil {
		t.Fatal("revoked token accepted for a new ingest connection")
	}

	// Revoking twice is an authentication failure, not a second success.
	resp = revokeRequest(t, srv, http.MethodPost, url, srv.URL, token)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("second revoke: status = %d, want 401", resp.StatusCode)
	}
}

func TestDeviceRevokeWithoutLiveStream(t *testing.T) {
	h, _, srv := ingestTestHub(t)
	token, _ := issueToken(t, h, srv, "bob")

	resp := revokeRequest(t, srv, http.MethodPost, srv.URL+"/v1/device/revoke", srv.URL, token)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke unpublished token: status = %d, want 204", resp.StatusCode)
	}
	if _, ok := h.Pairing().ValidateToken(token); ok {
		t.Fatal("token still valid after revoke")
	}
}
