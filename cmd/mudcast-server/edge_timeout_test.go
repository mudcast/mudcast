package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// startLoopbackServer serves handler with the production server timeout
// configuration (newHTTPServer) on a loopback httptest listener.
func startLoopbackServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := newHTTPServer("127.0.0.1:0", handler)
	ts := httptest.NewUnstartedServer(handler)
	ts.Config = srv
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

func shortenHTTPReadTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := httpReadTimeout
	httpReadTimeout = d
	t.Cleanup(func() { httpReadTimeout = old })
}

func TestIsWebSocketUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name       string
		connection string
		upgrade    string
		want       bool
	}{
		{"both tokens", "keep-alive, Upgrade", "websocket", true},
		{"case-insensitive", "UPGRADE", "WebSocket", true},
		{"no connection header", "", "websocket", false},
		{"no upgrade header", "upgrade", "", false},
		{"other upgrade protocol", "upgrade", "h2c", false},
		{"plain request", "keep-alive", "", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/v1/watch/x", nil)
		if tc.connection != "" {
			r.Header.Set("Connection", tc.connection)
		}
		if tc.upgrade != "" {
			r.Header.Set("Upgrade", tc.upgrade)
		}
		if got := isWebSocketUpgrade(r); got != tc.want {
			t.Errorf("%s: isWebSocketUpgrade = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The server must not carry a whole-request ReadTimeout (it cannot exempt
// hijacked WebSocket connections); the edge wrapper owns that deadline.
func TestHTTPServerTimeoutConfig(t *testing.T) {
	srv := newHTTPServer("127.0.0.1:8787", http.NotFoundHandler())
	if srv.ReadTimeout != 0 {
		t.Fatalf("ReadTimeout = %v, want 0 (edge deadlines replace it)", srv.ReadTimeout)
	}
	if srv.ReadHeaderTimeout != 10*time.Second {
		t.Fatalf("ReadHeaderTimeout = %v, want 10s", srv.ReadHeaderTimeout)
	}
	if srv.IdleTimeout != 60*time.Second {
		t.Fatalf("IdleTimeout = %v, want 60s", srv.IdleTimeout)
	}
}

// A WebSocket held open well past the (shortened) plain-request read
// deadline must keep exchanging messages. Regression test for the
// mc-ops timeout item: upgrades are exempt from the edge read deadline.
func TestWebSocketSurvivesPastEdgeReadTimeout(t *testing.T) {
	shortenHTTPReadTimeout(t, 300*time.Millisecond)
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			_, data, err := c.Read(ctx)
			cancel()
			if err != nil {
				return
			}
			if err := c.Write(r.Context(), websocket.MessageText, data); err != nil {
				return
			}
		}
	})
	ts := startLoopbackServer(t, edgeConfig{}.wrap(echo))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()

	deadline := time.Now().Add(1500 * time.Millisecond) // 5x the 300ms plain-request deadline
	exchanges := 0
	for time.Now().Before(deadline) {
		wctx, wcancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.Write(wctx, websocket.MessageText, []byte("ping"))
		wcancel()
		if err != nil {
			t.Fatalf("exchange %d: write failed, socket died early: %v", exchanges, err)
		}
		rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
		_, data, err := c.Read(rctx)
		rcancel()
		if err != nil {
			t.Fatalf("exchange %d: read failed, socket died early: %v", exchanges, err)
		}
		if string(data) != "ping" {
			t.Fatalf("exchange %d: echo = %q, want ping", exchanges, data)
		}
		exchanges++
		time.Sleep(100 * time.Millisecond)
	}
	if exchanges < 5 {
		t.Fatalf("only %d exchanges before deadline, want >= 5", exchanges)
	}
}

// Dropping http.Server.ReadTimeout must not leave plain requests unbounded:
// a body dribbled past the edge deadline fails to read.
func TestNonUpgradeSlowBodyHitsEdgeDeadline(t *testing.T) {
	shortenHTTPReadTimeout(t, 300*time.Millisecond)
	readErr := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 2)
		if _, err := io.ReadFull(r.Body, buf); err != nil {
			readErr <- err
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		time.Sleep(700 * time.Millisecond) // past the 300ms edge deadline
		_, err := io.ReadFull(r.Body, buf)
		readErr <- err
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	ts := startLoopbackServer(t, edgeConfig{}.wrap(handler))

	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("ab"))
		time.Sleep(600 * time.Millisecond)
		_, _ = pw.Write([]byte("cd"))
		_ = pw.Close()
	}()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/ingest/batch", pr)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request error (server cut the connection instead of answering): %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (slow body should be cut at the edge deadline)", resp.StatusCode)
	}
	if err := <-readErr; err == nil {
		t.Fatal("second body read succeeded past the edge deadline")
	}
}
