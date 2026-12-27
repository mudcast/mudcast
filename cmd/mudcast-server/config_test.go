package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectedWebhookURLsAreNotLogged(t *testing.T) {
	const token = "synthetic-token"
	file := filepath.Join(t.TempDir(), "webhooks.json")
	body := `[{"url":"discord.example/api/webhooks/1/synthetic-token"},
		{"url":"https://hooks.example/%zz/synthetic-token"},
		{"url":"ftp://hooks.example/synthetic-token"},
		{"url":" HTTPS://hooks.example/ok "}]`
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUDCAST_DISCORD_WEBHOOK_URL", "//discord.example/api/webhooks/2/synthetic-token")

	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)

	got, err := loadWebhooks(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.HasSuffix(strings.TrimSpace(got[0].URL), "/ok") {
		t.Fatalf("expected only the valid webhook, got %d", len(got))
	}
	if strings.Contains(logs.String(), token) || strings.Count(logs.String(), "value withheld") != 4 {
		t.Fatalf("unexpected log output: %q", logs.String())
	}
}

// The unit passes flags literally, so the canonical env example must not
// offer settings that nothing reads (an operator would believe a delay
// floor was applied). deploy/.env.example was a stale second example
// contradicting the unit; it is gone so there is exactly one to copy.
func TestEnvExamplesOnlyOfferReadSettings(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "..", "deploy", ".env.example")); !os.IsNotExist(err) {
		t.Fatalf("deploy/.env.example should stay deleted (stat err = %v)", err)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "mudcast.env.example"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "MUDCAST_ARGS") {
		t.Error("mudcast.env.example offers MUDCAST_ARGS, which is never read")
	}
}
