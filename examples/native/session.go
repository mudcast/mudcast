package native

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// This file is the lifecycle half of the reference: metadata, RFC 8628 grant,
// connect, reconnect and attestation. Classification lives in capture.go.

// Metadata describes one player's session. Structural privacy is declared because
// capture.go allowlists classified output. Clips and VOD stay off.
func Metadata(streamID, sessionID, title, character string, delaySec int) mudcast.StreamMeta {
	return mudcast.StreamMeta{
		StreamID: streamID, SessionID: sessionID, Title: title, Character: character,
		MUD: "yourmud.example", Broadcaster: character, BroadcasterType: mudcast.BroadcasterHuman,
		Capabilities: mudcast.Capabilities{PrivacyMode: mudcast.PrivacyStructural, Profiles: []string{mudcast.ProfileBasic}},
		DelaySec:     delaySec,
	}
}

// Pair obtains an ingest grant server-to-hub. show receives only the public user
// code and URL, for delivery to the player; the token never goes over Telnet.
// wait is the poll delay (nil uses a timer).
func Pair(ctx context.Context, client *http.Client, hubURL string, req mudcast.DeviceCodeRequest,
	show func(userCode, verifyURL string), wait func(context.Context, time.Duration) error) (*mudcast.DeviceTokenResponse, error) {
	if wait == nil {
		wait = func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		}
	}
	code, err := mudcast.RequestDeviceCode(ctx, client, hubURL, req)
	if err != nil {
		return nil, err
	}
	show(code.UserCode, code.VerificationURI)
	interval := time.Duration(max(code.Interval, 5)) * time.Second
	ctx, cancel := context.WithTimeout(ctx, time.Duration(max(code.ExpiresIn, 1))*time.Second)
	defer cancel()
	for {
		if err := wait(ctx, interval); err != nil {
			return nil, err
		}
		tok, err := mudcast.PollDeviceToken(ctx, client, hubURL, code.DeviceCode)
		if err != nil {
			return nil, err
		}
		switch tok.Error {
		case "":
			if tok.AccessToken == "" {
				return nil, errors.New("native: empty grant")
			}
			return tok, nil
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		default:
			return nil, fmt.Errorf("native: pairing failed: %s", tok.Error)
		}
	}
}

// Link holds what survives a dropped connection. Use it from one goroutine.
type Link struct {
	IngestURL string
	Token     string // in memory only
	Meta      mudcast.StreamMeta
	// Attest, if set, signs a fresh attestation for every connection.
	Attest   func() (*mudcast.SessionAttestation, error)
	Producer *mudcast.Producer
	lastSeq  uint64
}

// Connect dials, or redials after a disconnect with the same session ID and
// sequence cursor. Output produced while disconnected is dropped, not replayed.
// A panic that returned ErrPanicUnconfirmed must be sent again by the caller.
func (l *Link) Connect(ctx context.Context) error {
	if l.Meta.SessionID == "" {
		return errors.New("native: a stable session ID is required to resume")
	}
	if l.Producer != nil {
		l.lastSeq = max(l.lastSeq, l.Producer.LastSeq())
		// No exit frame on purpose would be ideal; Close sends reason "disconnect".
		_ = l.Producer.Close(ctx, "disconnect")
		l.Producer = nil
	}
	opts := mudcast.DialOptions{BearerToken: l.Token, ResumeFromSeq: l.lastSeq}
	if l.Attest != nil {
		att, err := l.Attest()
		if err != nil {
			return err
		}
		opts.Attestation = att
	}
	p, err := mudcast.DialWSWithOptions(ctx, l.IngestURL, l.Meta, opts)
	if err != nil {
		return err
	}
	l.Producer = p
	return nil
}

// Attestation signs one session claim. To rotate keys, publish the new kid in
// /.well-known/mudcast.json next to the old one, switch signing to it, then
// remove the old entry once no connection still uses it.
func Attestation(key ed25519.PrivateKey, kid, domain, character string, now time.Time) (*mudcast.SessionAttestation, error) {
	att := &mudcast.SessionAttestation{
		Domain: domain, MUD: domain, Character: character,
		BroadcasterType: mudcast.BroadcasterHuman, IssuedAt: now.UTC(), KeyID: kid,
	}
	if err := mudcast.SignAttestation(key, att); err != nil {
		return nil, err
	}
	return att, nil
}
