package main

import (
	"testing"
)

func TestProductionDefaultPortOrigin(t *testing.T) {
	t.Setenv("MUDCAST_SESSION_SECRET", edgeTestSessionSecret)
	t.Setenv("MUDCAST_IDENTITY_SECRET", edgeTestIdentitySecret)
	for origin, host := range map[string]string{
		"https://cast.example:443":  "cast.example",
		"https://cast.example:8443": "cast.example:8443",
		"https://[2001:db8::1]:443": "[2001:db8::1]",
	} {
		e, err := configureEdge(true, "127.0.0.1", origin, true, false, 30)
		if err != nil || e.host != host {
			t.Errorf("%s: host %q, err %v", origin, e.host, err)
		}
	}
}
