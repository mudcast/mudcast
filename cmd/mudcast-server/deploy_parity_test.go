package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseFlagTokens(tokens []string) map[string]string {
	m := make(map[string]string)
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if !strings.HasPrefix(tok, "-") {
			continue
		}
		if strings.Contains(tok, "=") {
			k, v, _ := strings.Cut(tok, "=")
			m[k] = v
			continue
		}
		if i+1 < len(tokens) && !strings.HasPrefix(tokens[i+1], "-") {
			m[tok] = tokens[i+1]
			i++
		} else {
			m[tok] = "true"
		}
	}
	return m
}

func systemdExecFlags(t *testing.T, unit string) map[string]string {
	t.Helper()
	lines := strings.Split(unit, "\n")
	joined := ""
	capturing := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "ExecStart=") {
			capturing = true
			joined += strings.TrimPrefix(trimmed, "ExecStart=") + " "
			if strings.HasSuffix(trimmed, "\\") {
				joined = strings.TrimSuffix(joined, "\\ ")
				joined += " "
				continue
			}
			break
		}
		if capturing {
			joined += trimmed + " "
			if !strings.HasSuffix(trimmed, "\\") {
				break
			}
			joined = strings.TrimRight(joined, "\\ ")
			joined += " "
		}
	}
	return parseFlagTokens(strings.Fields(joined))
}

func dockerCmdFlags(t *testing.T, dockerfile string) map[string]string {
	t.Helper()
	idx := strings.Index(dockerfile, "\nCMD ")
	if idx < 0 {
		t.Fatal("Dockerfile has no CMD")
	}
	block := dockerfile[idx+len("\nCMD "):]
	// Join backslash line continuations into valid JSON.
	var cleanLines []string
	for _, line := range strings.Split(block, "\n") {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimSuffix(trimmed, "\\")
		cleanLines = append(cleanLines, trimmed)
		if strings.HasPrefix(trimmed, "]") {
			break
		}
	}
	var args []string
	if err := json.Unmarshal([]byte(strings.Join(cleanLines, " ")), &args); err != nil {
		t.Fatalf("parse Dockerfile CMD JSON: %v", err)
	}
	return parseFlagTokens(args)
}

func TestDeployArtifactFlagParity(t *testing.T) {
	unitFlags := systemdExecFlags(t, readDeployFile(t, "mudcast-server.service"))
	dockerFlags := dockerCmdFlags(t, readRepoFile(t, "Dockerfile"))

	// Path roots intentionally differ between host systemd and container image.
	pathKeys := map[string]bool{"-data-dir": true, "-web-dir": true, "-packages-dir": true}
	allowedPathVals := map[string][2]string{
		"-data-dir":     {"/var/lib/mudcast", "/data"},
		"-web-dir":      {"/opt/mudcast/web", "/app/web"},
		"-packages-dir": {"/opt/mudcast/packages", "/app/packages"},
	}
	for k, want := range allowedPathVals {
		if unitFlags[k] != want[0] || dockerFlags[k] != want[1] {
			t.Errorf("%s mismatch: unit %q docker %q, want %v", k, unitFlags[k], dockerFlags[k], want)
		}
	}
	for k, v := range unitFlags {
		if pathKeys[k] {
			continue
		}
		if dv, ok := dockerFlags[k]; !ok || dv != v {
			t.Errorf("flag %s: unit %q, docker %q (missing=%v)", k, v, dv, !ok)
		}
	}
	for k := range dockerFlags {
		if _, ok := unitFlags[k]; !ok {
			t.Errorf("docker-only flag %s not in unit", k)
		}
	}
	if unitFlags["-max-streams"] != "12" || dockerFlags["-max-streams"] != "12" {
		t.Errorf("explicit -max-streams 12 missing: unit=%q docker=%q", unitFlags["-max-streams"], dockerFlags["-max-streams"])
	}

	// README's canonical shared flag string matches both.
	readme := readDeployFile(t, "README.md")
	sharedFlags := []string{"-production", "-require-auth", "-min-delay 30", "-mssp-interval 0", "-max-streams 12"}
	wantList := strings.Join(sharedFlags, " ") + " -public-url https://mudcast.org -trusted-proxy 127.0.0.1"
	if !strings.Contains(readme, wantList) {
		t.Errorf("README canonical flag string missing or drifted: want %q", wantList)
	}

	// Caddyfile proxy contract and no URL/query access logging directive.
	caddy := readDeployFile(t, "Caddyfile")
	for _, want := range []string{
		"header_up Host {host}",
		"header_up X-Forwarded-For {remote_host}",
		"header_up X-Forwarded-Proto {scheme}",
		`Strict-Transport-Security "max-age=31536000; includeSubDomains"`,
	} {
		if !strings.Contains(caddy, want) {
			t.Errorf("Caddyfile missing %q", want)
		}
	}
	for _, line := range strings.Split(caddy, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == "log" || strings.HasPrefix(trimmed, "log ") || strings.HasPrefix(trimmed, "log{") {
			t.Errorf("Caddyfile enables access logging (could record callback code/state in query): %q", line)
		}
	}
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
