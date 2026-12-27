package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// S-15e: ##revoke sends the session token to POST /v1/device/revoke in
// the Authorization header only (never the URL), reports success, and
// clears the stored token so a second ##revoke is a no-op error.
func TestProxyRevokeSendsBearerHeaderOnly(t *testing.T) {
	var gotAuth, gotOrigin, gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotOrigin = r.Header.Get("Origin")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	out := newLineCollector(peer)

	cfg := ProxyConfig{HubURL: srv.URL, Encoding: "utf-8"}
	s := newProxySession(context.Background(), cfg, client, nil)
	s.ctrlMu.Lock()
	s.ingestToken = "mc_ingest_testtoken"
	s.ctrlMu.Unlock()

	s.handleLocalCommand("##revoke")
	got := out.WaitFor(t, "revoked at the hub")
	s.background.Wait()
	if strings.Contains(got, "FAILED") {
		t.Fatalf("revoke reported failure: %s", got)
	}
	if gotAuth != "Bearer mc_ingest_testtoken" {
		t.Fatalf("Authorization = %q, want Bearer header only", gotAuth)
	}
	if gotOrigin != srv.URL {
		t.Fatalf("Origin = %q, want hub origin %q", gotOrigin, srv.URL)
	}
	if gotPath != "/v1/device/revoke" || gotQuery != "" {
		t.Fatalf("request = %s?%s, token must not be in the URL", gotPath, gotQuery)
	}
	s.ctrlMu.Lock()
	token := s.ingestToken
	s.ctrlMu.Unlock()
	if token != "" {
		t.Fatal("ingest token not cleared after successful revoke")
	}

	s.handleLocalCommand("##revoke")
	out.WaitFor(t, "No ingest token to revoke")
}
