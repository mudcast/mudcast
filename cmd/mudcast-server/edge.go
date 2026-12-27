package main

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

const exampleSecret = "replace-with-openssl-rand-hex-32"

// httpReadTimeout bounds a whole non-upgrade request read, as the server's
// ReadTimeout used to. It is a variable so tests can shorten it. WebSocket
// upgrades get no deadline here (see wrap).
var httpReadTimeout = 30 * time.Second

func headerHasToken(values []string, token string) bool {
	for _, v := range values {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// isWebSocketUpgrade mirrors the handshake check the WebSocket library makes:
// both headers must carry their token, so a stray Upgrade header on a plain
// POST cannot exempt its body from the read deadline.
func isWebSocketUpgrade(r *http.Request) bool {
	return headerHasToken(r.Header.Values("Connection"), "upgrade") &&
		headerHasToken(r.Header.Values("Upgrade"), "websocket")
}

type edgeConfig struct {
	proxy netip.Addr
	host  string
}

func configureEdge(prod bool, proxy, origin string, requireAuth, dev bool) (edgeConfig, error) {
	var e edgeConfig
	if proxy != "" {
		ip, err := netip.ParseAddr(proxy)
		if err != nil || ip.IsUnspecified() || ip.Zone() != "" {
			return e, errors.New("trusted-proxy must be one specific IP address")
		}
		e.proxy = ip.Unmap()
	}
	if !prod {
		return e, nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return e, errors.New("production requires an HTTPS public-url origin")
	}
	if !requireAuth || dev || !e.proxy.IsValid() {
		return e, errors.New("production requires -require-auth and -trusted-proxy, and forbids dev verification")
	}
	secret := strings.TrimSpace(os.Getenv("MUDCAST_SESSION_SECRET"))
	if len(secret) < 32 || secret == exampleSecret {
		return e, errors.New("production requires a unique random MUDCAST_SESSION_SECRET of at least 32 bytes")
	}
	// Browsers and proxies omit the default port from Host.
	e.host = strings.TrimSuffix(u.Host, ":443")
	return e, nil
}

// Only the configured last hop may supply client identity. The proxy must
// overwrite X-Forwarded-For, never append untrusted chains.
func (e edgeConfig) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Bound reads here instead of http.Server.ReadTimeout: a hijacked
		// WebSocket must not inherit a whole-request deadline, while plain
		// requests (e.g. batch ingest bodies) still get one. Best effort:
		// writers without a real connection (test recorders) reject this.
		rc := http.NewResponseController(w)
		if isWebSocketUpgrade(r) {
			_ = rc.SetReadDeadline(time.Time{})
		} else {
			_ = rc.SetReadDeadline(time.Now().Add(httpReadTimeout))
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
		if strings.HasPrefix(r.URL.Path, "/auth/") || strings.HasPrefix(r.URL.Path, "/v1/device/") || strings.HasPrefix(r.URL.Path, "/pair") {
			w.Header().Set("Cache-Control", "no-store")
		}
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		trusted := err == nil && e.proxy.IsValid() && peer.Addr().Unmap() == e.proxy
		if !trusted {
			r.Header.Del("X-Forwarded-Proto")
		}
		if e.host != "" && (!trusted || !strings.EqualFold(r.Host, e.host) || r.Header.Get("X-Forwarded-Proto") != "https") {
			http.Error(w, "HTTPS proxy required", http.StatusForbidden)
			return
		}
		if trusted {
			client, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Forwarded-For")))
			if err == nil && client.Zone() == "" && len(r.Header.Values("X-Forwarded-For")) == 1 {
				r.RemoteAddr = net.JoinHostPort(client.Unmap().String(), "0")
			} else if e.host != "" {
				http.Error(w, "missing client address", http.StatusBadRequest)
				return
			}
		}
		r.Header.Del("X-Forwarded-For")
		if r.URL.Path == "/readyz" && r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
