package mudcast

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Default bounds applied when the caller's context has no deadline.
const (
	DefaultHandshakeTimeout = 15 * time.Second
	DefaultWriteTimeout     = 10 * time.Second
	DefaultPanicAckTimeout  = 10 * time.Second
	DefaultHTTPTimeout      = 30 * time.Second
)

// ErrInsecureTransport is returned when credentials would cross the network without TLS.
var ErrInsecureTransport = errors.New("mudcast: refusing to send credentials without TLS to a non-loopback host")

// ErrPanicUnconfirmed means the hub did not confirm a panic purge. Buffered
// content may still publish.
var ErrPanicUnconfirmed = errors.New("mudcast: panic not confirmed by hub; buffered content may still publish")

// requireSecureURL allows https/wss anywhere, and http/ws only to loopback.
func requireSecureURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("mudcast: invalid URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		return nil
	case "http", "ws":
		host := u.Hostname()
		if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return ErrInsecureTransport
}

// noRedirect copies client so credentials are never replayed to a redirect target.
func noRedirect(client *http.Client) *http.Client {
	c := http.Client{}
	if client != nil {
		c = *client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &c
}
