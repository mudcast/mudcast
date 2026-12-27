// Command sdk-consumer is a minimal standalone program that uses only the
// public sdk/go module (its own go.mod, outside the root module) against
// any MCSP v0.2 hub. Authentication transports: none, a Bearer token from
// the environment, or an Ed25519 session attestation (see consumer_test.go
// for the attestation form against a fake hub).
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func main() {
	ingestURL := flag.String("ingest", "ws://127.0.0.1:8787/v1/ingest", "hub WebSocket ingest URL")
	flag.Parse()

	meta := mudcast.StreamMeta{
		StreamID:        "sdk-consumer-demo",
		Title:           "Standalone SDK consumer",
		MUD:             "example.invalid",
		Broadcaster:     "sdk-consumer",
		BroadcasterType: mudcast.BroadcasterHuman,
		Capabilities: mudcast.Capabilities{
			PrivacyMode: mudcast.PrivacyNone,
			Profiles:    []string{mudcast.ProfileBasic},
		},
		Retention: mudcast.RetentionPolicy{AllowClips: false, AllowVOD: false},
		Term:      mudcast.TermConfig{Cols: 80, Rows: 24, SourceEncoding: "utf-8"},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	prod, err := mudcast.DialWSWithOptions(ctx, *ingestURL, meta, mudcast.DialOptions{
		BearerToken: os.Getenv("MUDCAST_TOKEN"), // empty = anonymous ingest
	})
	if err != nil {
		log.Fatalf("dial: %v", err)
	}
	defer prod.Close(ctx, "stopped")

	// Minimal agent trace: step + choice only (candidates/goal/note are
	// opt-in and must never carry private reasoning or map knowledge).
	if err := prod.EmitAgentTrace(ctx, mudcast.AgentTracePayload{Step: 1, Choice: "look"}, ""); err != nil {
		log.Fatalf("agent trace: %v", err)
	}
	if err := prod.EmitOutput(ctx, []byte("Standalone SDK consumer says hello.\n"), ""); err != nil {
		log.Fatalf("output: %v", err)
	}
	// Explicit zero delay is representable for struct users too:
	// _ = mudcast.DelayPayload(0)
	log.Printf("sent frames; seq=%d effective_delay=%ds", prod.LastSeq(), prod.Welcome().EffectiveDelay)
}
