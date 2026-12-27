package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProductionEdge(t *testing.T) {
	const proxy = "127.0.0.1"
	const origin = "https://cast.example"
	for _, v := range []string{"", exampleSecret, "short"} {
		t.Setenv("MUDCAST_SESSION_SECRET", v)
		if _, err := configureEdge(true, proxy, origin, true, false); err == nil {
			t.Fatal("unsafe secret accepted")
		}
	}
	t.Setenv("MUDCAST_SESSION_SECRET", strings.Repeat("x", 32))
	for _, args := range []struct {
		ip, url   string
		auth, dev bool
	}{{"", origin, true, false}, {proxy, origin, false, false}, {proxy, origin, true, true}, {proxy, "http://cast.example", true, false}, {proxy, origin + "/abc", true, false}} {
		if _, err := configureEdge(true, args.ip, args.url, args.auth, args.dev); err == nil {
			t.Errorf("accepted %+v", args)
		}
	}
	e, err := configureEdge(true, proxy, origin, true, false)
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
