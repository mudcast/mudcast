package mudcast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// DeviceCodeRequest initiates an RFC 8628 device authorization flow.
type DeviceCodeRequest struct {
	MUD             string `json:"mud,omitempty"`
	MUDName         string `json:"mud_name,omitempty"`
	Character       string `json:"character,omitempty"`
	Title           string `json:"title,omitempty"`
	BroadcasterType string `json:"broadcaster_type,omitempty"`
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
type DeviceTokenResponse struct {
	AccessToken      string `json:"access_token,omitempty"`
	TokenType        string `json:"token_type,omitempty"`
	Broadcaster      string `json:"broadcaster,omitempty"`
	StreamID         string `json:"stream_id,omitempty"`
	ExpiresIn        int    `json:"expires_in,omitempty"`
	Error            string `json:"error,omitempty"`
	ErrorDescription string `json:"error_description,omitempty"`
}

var defaultPairingHTTPClient = &http.Client{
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
	base := strings.TrimRight(strings.TrimSpace(hubBaseURL), "/")
	if base == "" {
		return nil, errors.New("mudcast: hub base URL is required")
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
	base := strings.TrimRight(strings.TrimSpace(hubBaseURL), "/")
	if base == "" {
		return nil, errors.New("mudcast: hub base URL is required")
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
