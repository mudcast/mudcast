package mudcast_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// The ingest token is a credential: RevokeDeviceToken must send it only
// in the Authorization header, never in the request URL, and must not
// echo it back in errors.
func TestRevokeDeviceTokenSendsBearerHeaderOnly(t *testing.T) {
	const token = "mc_ingest_secretsecretsecret"
	var (
		method   string
		path     string
		rawQuery string
		auth     string
		origin   string
		calls    atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		method, path, rawQuery = r.Method, r.URL.Path, r.URL.RawQuery
		auth = r.Header.Get("Authorization")
		origin = r.Header.Get("Origin")
		if calls.Load() == 1 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthorized","message":"invalid or expired bearer token"}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := mudcast.RevokeDeviceToken(ctx, srv.Client(), srv.URL, token); err != nil {
		t.Fatalf("RevokeDeviceToken: %v", err)
	}
	if method != http.MethodPost || path != "/v1/device/revoke" {
		t.Fatalf("request = %s %s, want POST /v1/device/revoke", method, path)
	}
	if rawQuery != "" {
		t.Fatalf("token must not travel in the URL query, got %q", rawQuery)
	}
	if auth != "Bearer "+token {
		t.Fatalf("Authorization = %q, want Bearer header", auth)
	}
	if origin != srv.URL {
		t.Fatalf("Origin = %q, want hub origin %q", origin, srv.URL)
	}

	err := mudcast.RevokeDeviceToken(ctx, srv.Client(), srv.URL, token)
	if err == nil {
		t.Fatal("expected error on 401 revoke response")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaked the token: %v", err)
	}
	if err := mudcast.RevokeDeviceToken(ctx, srv.Client(), srv.URL, "  "); err == nil {
		t.Fatal("expected error for empty token")
	}
}
