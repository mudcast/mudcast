package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readDeployFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The hub edge already sets X-Content-Type-Options and Referrer-Policy;
// Caddy must not duplicate them (its values would mask the hub's).
func TestCaddyfileDoesNotDuplicateHubSecurityHeaders(t *testing.T) {
	content := readDeployFile(t, "Caddyfile")
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		for _, header := range []string{"X-Content-Type-Options", "Referrer-Policy"} {
			if strings.HasPrefix(trimmed, header+" ") || trimmed == header {
				t.Errorf("Caddyfile duplicates hub header %q: %q", header, line)
			}
		}
	}
	// HSTS is not set by the hub, so it stays.
	if !strings.Contains(content, `Strict-Transport-Security "max-age=31536000; includeSubDomains"`) {
		t.Error("Caddyfile lost its Strict-Transport-Security header")
	}
	// The trusted-proxy contract the hub enforces in production.
	for _, want := range []string{
		"reverse_proxy 127.0.0.1:8787",
		"header_up X-Forwarded-For {remote_host}",
		"header_up X-Forwarded-Proto {scheme}",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("Caddyfile missing %q", want)
		}
	}
}

// The systemd unit's literal ExecStart flag set is the deployed contract:
// production flags present, dev verification absent, no dead env indirection,
// and the README's flag list must match it.
func TestDeployServiceFlags(t *testing.T) {
	unit := readDeployFile(t, "mudcast-server.service")
	for _, want := range []string{
		"-addr 127.0.0.1:8787",
		"-data-dir /var/lib/mudcast",
		"-web-dir /opt/mudcast/web",
		"-packages-dir /opt/mudcast/packages",
		"-production",
		"-require-auth",
		"-min-delay 30",
		"-mssp-interval 0",
		"-max-streams 12",
		"-public-url https://mudcast.org",
		"-trusted-proxy 127.0.0.1",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("mudcast-server.service missing flag %q", want)
		}
	}
	if strings.Contains(unit, "-dev-allow-verified") {
		t.Error("production unit must not pass -dev-allow-verified")
	}
	if strings.Contains(unit, "MUDCAST_ARGS") {
		t.Error("unit references MUDCAST_ARGS, which nothing expands")
	}
	readme := readDeployFile(t, "README.md")
	wantList := "-production -require-auth -min-delay 30 -mssp-interval 0 -max-streams 12 -public-url https://mudcast.org -trusted-proxy 127.0.0.1"
	if !strings.Contains(readme, wantList) {
		t.Errorf("deploy/README.md flag list does not match the unit:\nwant substring %q", wantList)
	}
}
