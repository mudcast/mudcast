package hub

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/mudcast/mudcast/internal/attest"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func makeTestWellKnown(t *testing.T, slug string, minDelay int) (*attest.WellKnownDoc, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	doc := &attest.WellKnownDoc{
		Spec:    attest.WellKnownSpec,
		Name:    "Dark Pawns",
		Slug:    slug,
		PlayURL: "https://darkpawns.org/play",
		Policy: attest.PolicyInfo{
			MinDelaySec:        minDelay,
			AllowClientStreams: true,
		},
		SigningKeys: []attest.SigningKey{
			{
				KeyID: "dp-2026-01",
				Alg:   attest.AlgEd25519,
				Pub:   base64.RawURLEncoding.EncodeToString(pub),
			},
		},
	}
	return doc, priv
}

func signTestAttestation(t *testing.T, priv ed25519.PrivateKey, domain, mud, character string, minDelay int, issuedAt time.Time) *mudcast.SessionAttestation {
	t.Helper()
	att := attest.SessionAttestation{
		MUD:             mud,
		Character:       character,
		BroadcasterType: mudcast.BroadcasterHuman,
		MinDelaySec:     minDelay,
		IssuedAt:        issuedAt,
		KeyID:           "dp-2026-01",
	}
	sig, err := attest.SignAttestation(priv, att)
	if err != nil {
		t.Fatalf("SignAttestation: %v", err)
	}
	return &mudcast.SessionAttestation{
		Domain:          domain,
		MUD:             mud,
		Character:       character,
		BroadcasterType: mudcast.BroadcasterHuman,
		MinDelaySec:     minDelay,
		IssuedAt:        issuedAt,
		KeyID:           "dp-2026-01",
		Signature:       sig,
	}
}

func TestAttestationWSAndBatchVerificationAndDelayFloor(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))
	doc, priv := makeTestWellKnown(t, "darkpawns", 90)

	var fetchCount atomic.Int32
	h := New(Config{
		MinDelaySec:      0,
		AllowDevVerified: false,
		Now:              clk.Now,
		WellKnownFetcher: func(ctx context.Context, domain string) (*attest.WellKnownDoc, error) {
			fetchCount.Add(1)
			if domain == "darkpawns.org" {
				return doc, nil
			}
			return nil, attest.ErrInvalidDomain
		},
	})

	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Valid WS attestation marks verified_mud=true, enforces policy delay floor 90s, fills play_url.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ingest"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	att := signTestAttestation(t, priv, "darkpawns.org", "darkpawns", "Arcanis", 60, clk.Now())
	hello := mudcast.IngestEnvelope{
		Type: "hello",
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta: mudcast.StreamMeta{
				StreamID:    "dp-arcanis",
				SessionID:   "sess-1",
				Title:       "Dungeon Crawl",
				MUD:         "darkpawns",
				Broadcaster: "zax",
				Character:   "arcanis", // case-insensitive match
				DelaySec:    10,        // lower than policy min_delay_sec=90
			},
			Attestation: att,
		},
	}
	if err := wsjson.Write(ctx, conn, hello); err != nil {
		t.Fatalf("ws write hello: %v", err)
	}
	var welcome mudcast.WelcomeMessage
	if err := wsjson.Read(ctx, conn, &welcome); err != nil {
		t.Fatalf("ws read welcome: %v", err)
	}
	if welcome.Type != "welcome" {
		t.Fatalf("expected welcome, got %+v", welcome)
	}
	if welcome.EffectiveDelay != 90 {
		t.Fatalf("expected enforced policy delay 90, got %d", welcome.EffectiveDelay)
	}

	snap, err := h.Snapshot("dp-arcanis")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !snap.Meta.Capabilities.VerifiedMUD {
		t.Fatalf("expected VerifiedMUD=true after valid attestation")
	}
	if !snap.Meta.Capabilities.DelayEnforced {
		t.Fatalf("expected DelayEnforced=true after policy delay floor")
	}
	if snap.Meta.PlayURL != "" || snap.Meta.Character != "" {
		t.Fatal("unpublished link or character")
	}
	// Attempting to lower delay via CodeStatus frame must be clamped to 90s.
	statusData, _ := json.Marshal(mudcast.StatusPayload{DelaySec: 5})
	if err := wsjson.Write(ctx, conn, mudcast.IngestEnvelope{
		Type: "frame",
		Frame: &mudcast.Frame{
			Seq:  1,
			DtMS: 100,
			Code: mudcast.CodeStatus,
			Data: statusData,
		},
	}); err != nil {
		t.Fatalf("ws write status frame: %v", err)
	}
	// Advance past 90s so the status frame publishes.
	clk.Advance(91 * time.Second)
	h.Flush(clk.Now())
	snap, _ = h.Snapshot("dp-arcanis")
	if snap.Meta.PlayURL != "https://darkpawns.org/play" {
		t.Fatalf("expected PlayURL filled from well-known doc, got %q", snap.Meta.PlayURL)
	}

	if snap.EffectiveDelay != 90 {
		t.Fatalf("expected delay floor 90 to hold against status downgrade, got %d", snap.EffectiveDelay)
	}

	// 2. HTTP batch ingest with valid attestation within 5m cache reuses cached well-known doc.
	att2 := signTestAttestation(t, priv, "darkpawns.org", "darkpawns", "Pippin", 120, clk.Now())
	batchReq := mudcast.BatchRequest{
		BatchID:   "b1",
		StreamID:  "dp-pippin",
		SessionID: "sess-2",
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta: mudcast.StreamMeta{
				StreamID:    "dp-pippin",
				SessionID:   "sess-2",
				Title:       "Bakery Run",
				MUD:         "darkpawns",
				Broadcaster: "pawn",
				Character:   "Pippin",
				DelaySec:    30,
			},
			Attestation: att2,
		},
	}
	body, _ := json.Marshal(batchReq)
	resp, err := srv.Client().Post(srv.URL+"/v1/ingest/batch", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /v1/ingest/batch: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var ack mudcast.BatchAck
	if err := json.NewDecoder(resp.Body).Decode(&ack); err != nil {
		t.Fatalf("decode ack: %v", err)
	}
	if ack.EffectiveDelay != 120 {
		t.Fatalf("expected attestation min_delay_sec=120 to override policy 90, got %d", ack.EffectiveDelay)
	}
	if fetchCount.Load() != 1 {
		t.Fatalf("expected well-known doc to be cached (1 fetch), got %d", fetchCount.Load())
	}

	// 3. Advancing past 5 minutes expires the well-known cache.
	clk.Advance(6 * time.Minute)
	if _, err := h.fetchWellKnown(ctx, "darkpawns.org"); err != nil {
		t.Fatalf("fetchWellKnown after TTL: %v", err)
	}
	if fetchCount.Load() != 2 {
		t.Fatalf("expected 2 fetches after 5m TTL expiry, got %d", fetchCount.Load())
	}
}

func TestAttestationRejectionsAndNoSelfAssert(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC))
	doc, priv := makeTestWellKnown(t, "darkpawns", 90)

	h := New(Config{
		AllowDevVerified: false,
		Now:              clk.Now,
		WellKnownFetcher: func(ctx context.Context, domain string) (*attest.WellKnownDoc, error) {
			return doc, nil
		},
	})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Bad signature via HTTP batch -> 403 invalid_attestation.
	badAtt := signTestAttestation(t, priv, "darkpawns.org", "darkpawns", "Arcanis", 90, clk.Now())
	badAtt.Signature = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	batchBody, _ := json.Marshal(mudcast.BatchRequest{
		BatchID:   "b-bad",
		StreamID:  "bad-stream",
		SessionID: "s1",
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta: mudcast.StreamMeta{
				StreamID: "bad-stream",
				MUD:      "darkpawns",
			},
			Attestation: badAtt,
		},
	})
	resp, err := srv.Client().Post(srv.URL+"/v1/ingest/batch", "application/json", bytes.NewReader(batchBody))
	if err != nil {
		t.Fatalf("batch bad sig: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid attestation signature, got %d", resp.StatusCode)
	}

	// 2. Mismatched character via WS -> invalid_attestation WS error.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ingest"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	charAtt := signTestAttestation(t, priv, "darkpawns.org", "darkpawns", "Arcanis", 90, clk.Now())
	if err := wsjson.Write(ctx, conn, mudcast.IngestEnvelope{
		Type: "hello",
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta: mudcast.StreamMeta{
				StreamID:  "char-mismatch",
				MUD:       "darkpawns",
				Character: "Imposter",
			},
			Attestation: charAtt,
		},
	}); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	var errEnv mudcast.WatchEnvelope
	if err := wsjson.Read(ctx, conn, &errEnv); err != nil {
		t.Fatalf("ws read error: %v", err)
	}
	if errEnv.Type != "error" || errEnv.Error == nil || errEnv.Error.Code != "invalid_attestation" {
		t.Fatalf("expected invalid_attestation WS error, got %+v", errEnv)
	}

	// 3. Self-asserted VerifiedMUD without attestation stays false when AllowDevVerified=false.
	selfBody, _ := json.Marshal(mudcast.BatchRequest{
		BatchID:   "b-self",
		StreamID:  "unverified-stream",
		SessionID: "s2",
		Hello: &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta: mudcast.StreamMeta{
				StreamID: "unverified-stream",
				MUD:      "darkpawns",
				Capabilities: mudcast.Capabilities{
					VerifiedMUD: true,
				},
			},
		},
	})
	resp2, err := srv.Client().Post(srv.URL+"/v1/ingest/batch", "application/json", bytes.NewReader(selfBody))
	if err != nil {
		t.Fatalf("batch self-assert: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp2.StatusCode)
	}
	snap, err := h.Snapshot("unverified-stream")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Meta.Capabilities.VerifiedMUD {
		t.Fatalf("expected VerifiedMUD=false when unattested and AllowDevVerified=false")
	}
}

func TestSDKSignAttestationCrossVerify(t *testing.T) {
	pubB64, priv, err := mudcast.GenerateSigningKey()
	if err != nil {
		t.Fatalf("mudcast.GenerateSigningKey: %v", err)
	}

	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	doc := &attest.WellKnownDoc{
		Spec:    attest.WellKnownSpec,
		Name:    "Dark Pawns",
		Slug:    "darkpawns",
		PlayURL: "https://darkpawns.org/play",
		Policy: attest.PolicyInfo{
			MinDelaySec:        90,
			AllowClientStreams: true,
		},
		SigningKeys: []attest.SigningKey{
			{
				KeyID: "dp-2026-01",
				Alg:   attest.AlgEd25519,
				Pub:   pubB64,
			},
		},
	}

	sdkAtt := &mudcast.SessionAttestation{
		Domain:          "darkpawns.org",
		MUD:             "darkpawns",
		Character:       "Pippin",
		BroadcasterType: mudcast.BroadcasterAI,
		MinDelaySec:     90,
		IssuedAt:        now,
		KeyID:           "dp-2026-01",
	}
	if err := mudcast.SignAttestation(priv, sdkAtt); err != nil {
		t.Fatalf("mudcast.SignAttestation: %v", err)
	}

	// Verify directly with internal/attest.VerifyAttestation.
	internalAtt := attest.SessionAttestation{
		MUD:             sdkAtt.MUD,
		Character:       sdkAtt.Character,
		BroadcasterType: sdkAtt.BroadcasterType,
		MinDelaySec:     sdkAtt.MinDelaySec,
		IssuedAt:        sdkAtt.IssuedAt,
		KeyID:           sdkAtt.KeyID,
	}
	if err := attest.VerifyAttestation(doc, internalAtt, sdkAtt.Signature, now, attest.DefaultMaxSkew); err != nil {
		t.Fatalf("attest.VerifyAttestation failed on SDK-signed attestation: %v", err)
	}
}
