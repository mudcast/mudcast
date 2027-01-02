package mudcast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// DeviceCodeRequest initiates an RFC 8628 device authorization flow.
//
// The disclosure fields after BroadcasterType report, client-side, what
// approval will publish (delay, privacy filtering, clips/VOD/GMCP
// consent) so the hub's pairing page can show them before consent. They
// are hints for that page only: the hub normalises them, never treats
// VerifiedMUD as evidence of origin, and enforces its own delay policy
// at ingest regardless of the claimed DelaySec.
//
// Visibility is likewise a hint: "unlisted" asks the pairing page to
// pre-select the unlisted choice, anything else pre-selects public. The
// broadcaster decides in the browser at approval; the approved value is
// returned in DeviceTokenResponse.Visibility and the hub binds it to the
// ingest grant, never to the producer's hello.
type DeviceCodeRequest struct {
	MUD             string `json:"mud,omitempty"`
	MUDName         string `json:"mud_name,omitempty"`
	Character       string `json:"character,omitempty"`
	Title           string `json:"title,omitempty"`
	BroadcasterType string `json:"broadcaster_type,omitempty"`
	// DelaySec is the requested publication delay in seconds, not the
	// enforced delay (the hub applies hub and MUD minimums and reports
	// effective_delay_sec at ingest). DelaySec presence matters on the
	// pairing page: omitted means undisclosed, explicit 0 requests zero
	// streamer delay. Set DelaySecSet (or leave DelaySec nonzero) to emit
	// delay_sec; a plain DelaySec: 0 without DelaySecSet is still omitted
	// to preserve the pre-existing struct marshalling shape.
	DelaySec    int    `json:"delay_sec,omitempty"`
	DelaySecSet bool   `json:"-"` // emit delay_sec even when DelaySec is 0
	PrivacyMode string `json:"privacy_mode,omitempty"`
	VerifiedMUD bool   `json:"verified_mud,omitempty"`
	AllowClips  bool   `json:"allow_clips,omitempty"`
	AllowVOD    bool   `json:"allow_vod,omitempty"`
	GMCP        bool   `json:"gmcp,omitempty"`
	Visibility  string `json:"visibility,omitempty"`
}

type deviceCodeRequestJSON struct {
	MUD             string `json:"mud,omitempty"`
	MUDName         string `json:"mud_name,omitempty"`
	Character       string `json:"character,omitempty"`
	Title           string `json:"title,omitempty"`
	BroadcasterType string `json:"broadcaster_type,omitempty"`
	DelaySec        *int   `json:"delay_sec,omitempty"`
	PrivacyMode     string `json:"privacy_mode,omitempty"`
	VerifiedMUD     bool   `json:"verified_mud,omitempty"`
	AllowClips      bool   `json:"allow_clips,omitempty"`
	AllowVOD        bool   `json:"allow_vod,omitempty"`
	GMCP            bool   `json:"gmcp,omitempty"`
	Visibility      string `json:"visibility,omitempty"`
}

// MarshalJSON emits delay_sec only when explicitly set or nonzero.
func (r DeviceCodeRequest) MarshalJSON() ([]byte, error) {
	w := deviceCodeRequestJSON{
		MUD:             r.MUD,
		MUDName:         r.MUDName,
		Character:       r.Character,
		Title:           r.Title,
		BroadcasterType: r.BroadcasterType,
		PrivacyMode:     r.PrivacyMode,
		VerifiedMUD:     r.VerifiedMUD,
		AllowClips:      r.AllowClips,
		AllowVOD:        r.AllowVOD,
		GMCP:            r.GMCP,
		Visibility:      r.Visibility,
	}
	if r.DelaySecSet || r.DelaySec != 0 {
		v := r.DelaySec
		w.DelaySec = &v
	}
	return json.Marshal(w)
}

// UnmarshalJSON records whether delay_sec was present, including explicit 0.
func (r *DeviceCodeRequest) UnmarshalJSON(data []byte) error {
	var w deviceCodeRequestJSON
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*r = DeviceCodeRequest{
		MUD:             w.MUD,
		MUDName:         w.MUDName,
		Character:       w.Character,
		Title:           w.Title,
		BroadcasterType: w.BroadcasterType,
		PrivacyMode:     w.PrivacyMode,
		VerifiedMUD:     w.VerifiedMUD,
		AllowClips:      w.AllowClips,
		AllowVOD:        w.AllowVOD,
		GMCP:            w.GMCP,
		Visibility:      w.Visibility,
	}
	if w.DelaySec != nil {
		r.DelaySec = *w.DelaySec
		r.DelaySecSet = true
	}
	return nil
}

// DeviceCodeResponse is returned by POST /v1/device/code.
type DeviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// DeviceTokenRequest is sent to POST /v1/device/token when polling for approval.
type DeviceTokenRequest struct {
	DeviceCode string `json:"device_code"`
}

// DeviceTokenResponse is returned by POST /v1/device/token on HTTP 200 or RFC 8628 HTTP 400 error responses.
// On success, Visibility is the visibility the broadcaster approved (public |
// unlisted); absent on an older hub means public.
type DeviceTokenResponse struct {
	AccessToken      string `json:"access_token,omitempty"`
	TokenType        string `json:"token_type,omitempty"`
	Broadcaster      string `json:"broadcaster,omitempty"`
	StreamID         string `json:"stream_id,omitempty"`
	ExpiresIn        int    `json:"expires_in,omitempty"`
	Visibility       string `json:"visibility,omitempty"`
	Error            string `json:"error,omitempty"`
	ErrorDescription string `json:"error_description,omitempty"`
}

var defaultPairingHTTPClient = &http.Client{
	Timeout: DefaultHTTPTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func truncateErrSnippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 160 {
		return s[:160] + "..."
	}
	return s
}

// RequestDeviceCode starts an RFC 8628 device pairing flow against hubBaseURL.
func RequestDeviceCode(ctx context.Context, client *http.Client, hubBaseURL string, req DeviceCodeRequest) (*DeviceCodeResponse, error) {
	if client == nil {
		client = defaultPairingHTTPClient
	}
	client = noRedirect(client)
	ctx, cancel := withDefaultTimeout(ctx, DefaultHTTPTimeout)
	defer cancel()
	base := strings.TrimRight(strings.TrimSpace(hubBaseURL), "/")
	if base == "" {
		return nil, errors.New("mudcast: hub base URL is required")
	}
	if err := requireSecureURL(base); err != nil {
		return nil, err
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("mudcast: marshal device code request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/device/code", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("mudcast: device code status %d: %s", resp.StatusCode, truncateErrSnippet(msg))
	}

	var out DeviceCodeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return nil, fmt.Errorf("mudcast: decode device code response: %w", err)
	}
	return &out, nil
}

// PollDeviceToken polls POST /v1/device/token for an RFC 8628 device authorization grant.
// On HTTP 400 RFC 8628 error responses (such as "authorization_pending", "expired_token",
// or "invalid_grant"), it returns the decoded DeviceTokenResponse with a nil error so callers
// can inspect resp.Error and poll cleanly.
func PollDeviceToken(ctx context.Context, client *http.Client, hubBaseURL, deviceCode string) (*DeviceTokenResponse, error) {
	if client == nil {
		client = defaultPairingHTTPClient
	}
	// device_code is a secret: a 307/308 must not replay it elsewhere.
	client = noRedirect(client)
	ctx, cancel := withDefaultTimeout(ctx, DefaultHTTPTimeout)
	defer cancel()
	base := strings.TrimRight(strings.TrimSpace(hubBaseURL), "/")
	if base == "" {
		return nil, errors.New("mudcast: hub base URL is required")
	}
	if err := requireSecureURL(base); err != nil {
		return nil, err
	}
	if strings.TrimSpace(deviceCode) == "" {
		return nil, errors.New("mudcast: device_code is required")
	}

	body, err := json.Marshal(DeviceTokenRequest{DeviceCode: deviceCode})
	if err != nil {
		return nil, fmt.Errorf("mudcast: marshal device token request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/device/token", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, fmt.Errorf("mudcast: read device token response: %w", err)
	}

	switch resp.StatusCode {
	case http.StatusOK:
		var out DeviceTokenResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("mudcast: decode device token response: %w", err)
		}
		return &out, nil

	case http.StatusBadRequest:
		var out DeviceTokenResponse
		if err := json.Unmarshal(raw, &out); err == nil && out.Error != "" {
			return &out, nil
		}
		return nil, fmt.Errorf("mudcast: device token status 400: %s", truncateErrSnippet(raw))

	default:
		return nil, fmt.Errorf("mudcast: device token status %d: %s", resp.StatusCode, truncateErrSnippet(raw))
	}
}

// RevokeDeviceToken revokes an issued Bearer ingest token at the hub
// (POST /v1/device/revoke). The token is sent only in the Authorization
// header — never in the URL — and the hub stops the bound stream and
// disconnects any live producer using it. The Origin header carries the
// hub's own origin so the hub's strict same-origin check passes for
// non-browser clients. A revoked token cannot be reused; pair again
// (RFC 8628) to broadcast afterwards.
func RevokeDeviceToken(ctx context.Context, client *http.Client, hubBaseURL, accessToken string) error {
	if client == nil {
		client = defaultPairingHTTPClient
	}
	// The Bearer token is a secret: a 307/308 must not replay it elsewhere.
	client = noRedirect(client)
	ctx, cancel := withDefaultTimeout(ctx, DefaultHTTPTimeout)
	defer cancel()
	base := strings.TrimRight(strings.TrimSpace(hubBaseURL), "/")
	if base == "" {
		return errors.New("mudcast: hub base URL is required")
	}
	if err := requireSecureURL(base); err != nil {
		return err
	}
	tok := strings.TrimSpace(accessToken)
	if tok == "" {
		return errors.New("mudcast: access token is required")
	}
	origin := ""
	if u, err := url.Parse(base); err == nil && u.Scheme != "" && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/device/revoke", nil)
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+tok)
	if origin != "" {
		httpReq.Header.Set("Origin", origin)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("mudcast: device revoke status %d: %s", resp.StatusCode, truncateErrSnippet(msg))
}
