package attest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestIsPublicAddr(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "169.254.169.254", "100.64.0.1", "0.0.0.0",
		"224.0.0.1", "255.255.255.255", "::1", "::ffff:127.0.0.1", "fe80::1", "fc00::1", "64:ff9b::a00:1", "2002:a00:1::"} {
		if IsPublicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s reported public", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "93.184.216.34", "2606:4700::1111"} {
		if !IsPublicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s reported non-public", s)
		}
	}
}

func TestDefaultFetchRefusesNonPublic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("non-public server was contacted")
	}))
	defer srv.Close()
	if _, err := FetchWellKnownURL(context.Background(), nil, srv.URL); !errors.Is(err, ErrNonPublicAddress) {
		t.Fatalf("err = %v, want ErrNonPublicAddress", err)
	}
}

func TestPolicyDefaultsAndBounds(t *testing.T) {
	body := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	for _, tc := range []struct {
		policy string
		allow  bool
	}{
		{``, true},
		{`,"policy":{"min_delay_sec":90}`, true},
		{`,"policy":{"allow_client_streams":false}`, false},
	} {
		body = `{"spec":"mudcast-wellknown/1","play_url":"javascript:alert(1)"` + tc.policy + `}`
		doc, err := FetchWellKnownURL(context.Background(), srv.Client(), srv.URL)
		if err != nil || doc.Policy.AllowClientStreams != tc.allow || doc.PlayURL != "" {
			t.Fatalf("%q: doc=%+v err=%v", tc.policy, doc, err)
		}
	}
	body = `{"spec":"mudcast-wellknown/1","policy":{"min_delay_sec":99999999999}}`
	if _, err := FetchWellKnownURL(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatal("oversized delay accepted")
	}
}

func TestCanonicalDomain(t *testing.T) {
	if got, err := CanonicalDomain(" Example.ORG.:443 "); err != nil || got != "example.org" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, s := range []string{"", "localhost", "127.0.0.1", "127.1", "0x7f.0x1", "[::1]", "a.org:8443", "a@b.org", "a.org/x"} {
		if _, err := CanonicalDomain(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}
