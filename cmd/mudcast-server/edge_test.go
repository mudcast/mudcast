package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	edgeTestSessionSecret  = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	edgeTestIdentitySecret = "afe51e4c3867d6509a722fde62d251b6a31b4aaa8082cd9bc3d178da97fbda89"
)

func TestProductionEdge(t *testing.T) {
	const proxy = "127.0.0.1"
	const origin = "https://cast.example"
	for _, v := range []string{"", exampleSecret, "short", strings.Repeat("x", 32), strings.Repeat("ab", 16), "password-password-password-password-"} {
		t.Setenv("MUDCAST_SESSION_SECRET", v)
		t.Setenv("MUDCAST_IDENTITY_SECRET", edgeTestIdentitySecret)
		if _, err := configureEdge(true, proxy, origin, true, false, 30); err == nil {
			t.Fatal("unsafe secret accepted")
		}
	}
	t.Setenv("MUDCAST_SESSION_SECRET", edgeTestSessionSecret)
	t.Setenv("MUDCAST_IDENTITY_SECRET", edgeTestIdentitySecret)
	for _, args := range []struct {
		ip, url   string
		auth, dev bool
	}{{"", origin, true, false}, {proxy, origin, false, false}, {proxy, origin, true, true}, {proxy, "http://cast.example", true, false}, {proxy, origin + "/abc", true, false}} {
		if _, err := configureEdge(true, args.ip, args.url, args.auth, args.dev, 30); err == nil {
			t.Errorf("accepted %+v", args)
		}
	}
	e, err := configureEdge(true, proxy, origin, true, false, 30)
	if err != nil {
		t.Fatal(err)
	}
	handler := e.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RemoteAddr != "192.0.2.4:0" || r.Header.Get("X-Forwarded-For") != "" {
			t.Errorf("unexpected forwarded address %s", r.RemoteAddr)
		}
		w.WriteHeader(200)
	}))
	for _, test := range []struct {
		peer, ip string
		status   int
	}{{"127.0.0.1:123", "192.0.2.4", 200}, {"192.0.2.3:123", "192.0.2.4", 403}, {"127.0.0.1:123", "192.0.2.3, 192.0.2.4", 400}} {
		r := httptest.NewRequest("GET", origin+"/pair", nil)
		r.RemoteAddr = test.peer
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", test.ip)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != test.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("got %d for %+v", w.Code, test)
		}
	}
}

// The privacy notice promises a delay floor of at least 30 seconds. The
// unit file and image pass it; -production must also refuse to start
// without it, so the promise does not depend on the deployment artifact.
func TestProductionEnforcesMinDelayFloor(t *testing.T) {
	t.Setenv("MUDCAST_SESSION_SECRET", edgeTestSessionSecret)
	t.Setenv("MUDCAST_IDENTITY_SECRET", edgeTestIdentitySecret)
	const origin = "https://cast.example"
	for _, delay := range []int{0, 1, 29} {
		_, err := configureEdge(true, "127.0.0.1", origin, true, false, delay)
		if err == nil || !strings.Contains(err.Error(), "at least 30 seconds") || !strings.Contains(err.Error(), "min-delay") {
			t.Errorf("-min-delay %d in production: err = %v, want the floor refusal", delay, err)
		}
	}
	for _, delay := range []int{30, 60, 86400} {
		if _, err := configureEdge(true, "127.0.0.1", origin, true, false, delay); err != nil {
			t.Errorf("-min-delay %d in production: %v", delay, err)
		}
	}
	// Outside production the floor stays a plain flag with its documented
	// default of 0 (the loopback demo and tests rely on it).
	if _, err := configureEdge(false, "", "http://127.0.0.1:8787", false, true, 0); err != nil {
		t.Fatalf("non-production -min-delay 0: %v", err)
	}
	// Proxy validation still runs first, so a misconfigured proxy is reported
	// as such even when the delay is also below the floor.
	if _, err := configureEdge(true, "0.0.0.0", origin, true, false, 0); err == nil || !strings.Contains(err.Error(), "trusted-proxy") {
		t.Errorf("invalid proxy with low delay: err = %v", err)
	}
}
