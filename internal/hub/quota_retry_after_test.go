package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// quotaClock is frozen: every bucket starts full and never refills, so each
// route's Retry-After is its exact "time to the next token".
var quotaClock = time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)

// rateLimitedReply decodes a 429 body: the SDK error plus retry_after_sec.
type rateLimitedReply struct {
	mudcast.ErrorMessage
	RetryAfterSec int `json:"retry_after_sec"`
}

func serveWithOrigin(h *Hub, method, target, body, addr, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = addr
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	return w
}

// wantRateLimited checks a 429 whose Retry-After header and retry_after_sec
// body field agree, with retryable: true and the given error code.
func wantRateLimited(t *testing.T, w *httptest.ResponseRecorder, code string, wantSecs int) rateLimitedReply {
	t.Helper()
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Retry-After"); got != strconv.Itoa(wantSecs) {
		t.Fatalf("Retry-After = %q, want %d", got, wantSecs)
	}
	var reply rateLimitedReply
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode %s: %v", w.Body, err)
	}
	if reply.RetryAfterSec != wantSecs {
		t.Fatalf("retry_after_sec = %d, want %d (the header): %s", reply.RetryAfterSec, wantSecs, w.Body)
	}
	if reply.Type != "error" || reply.Code != code || !reply.Retryable {
		t.Fatalf("unexpected error envelope: %+v", reply)
	}
	return reply
}

func retryAfterHeader(t *testing.T, w *httptest.ResponseRecorder) int {
	t.Helper()
	secs, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if err != nil || secs < 1 {
		t.Fatalf("Retry-After = %q: %v", w.Header().Get("Retry-After"), err)
	}
	return secs
}

func TestQuotaRetryAfterPerRoute(t *testing.T) {
	h := New(Config{
		Now:       func() time.Time { return quotaClock },
		Directory: gateStore(t),
		WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
			return gateDoc(), nil
		},
	})
	const ip = "192.0.2.1:1000"

	// Device code: burst 10 refilling at 20/min, so the next token is 3 s out.
	for i := range 10 {
		if w := serveWithOrigin(h, "POST", "/v1/device/code", "{}", ip, ""); w.Code != http.StatusOK {
			t.Fatalf("device code %d: %d %s", i, w.Code, w.Body)
		}
	}
	w := serveWithOrigin(h, "POST", "/v1/device/code", "{}", ip, "")
	if reply := wantRateLimited(t, w, "rate_limited", 3); reply.Message != "too many pairing requests" {
		t.Fatalf("message = %q", reply.Message)
	}

	// Lookup has its own bucket: 10 unknown-code lookups (404), then 429.
	for i := range 10 {
		if w := serveWithOrigin(h, "GET", "/v1/device/lookup?code=AAAAAA", "", ip, ""); w.Code != http.StatusNotFound {
			t.Fatalf("lookup %d: %d %s", i, w.Code, w.Body)
		}
	}
	w = serveWithOrigin(h, "GET", "/v1/device/lookup?code=AAAAAA", "", ip, "")
	if reply := wantRateLimited(t, w, "rate_limited", 3); reply.Message != "too many lookup requests" {
		t.Fatalf("message = %q", reply.Message)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}

	// Approve: same-origin only; 10 allowed (400, no broadcaster), then 429.
	const origin = "http://example.com"
	for i := range 10 {
		if w := serveWithOrigin(h, "POST", "/v1/device/approve", "{}", ip, origin); w.Code != http.StatusBadRequest {
			t.Fatalf("approve %d: %d %s", i, w.Code, w.Body)
		}
	}
	w = serveWithOrigin(h, "POST", "/v1/device/approve", "{}", ip, origin)
	if reply := wantRateLimited(t, w, "rate_limited", 3); reply.Message != "too many approval requests" {
		t.Fatalf("message = %q", reply.Message)
	}
	// The origin check still comes first once the bucket is empty.
	if w := serveWithOrigin(h, "POST", "/v1/device/approve", "{}", ip, "https://evil.example"); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin approve while limited: %d %s", w.Code, w.Body)
	}

	// Verify: burst 5 refilling at 10/min, so the next token is 6 s out.
	for i := range 5 {
		if w := serveWithOrigin(h, "POST", "/v1/muds/verify", verifyBody, ip, ""); w.Code != http.StatusOK {
			t.Fatalf("verify %d: %d %s", i, w.Code, w.Body)
		}
	}
	w = serveWithOrigin(h, "POST", "/v1/muds/verify", verifyBody, ip, "")
	if reply := wantRateLimited(t, w, "rate_limited", 6); reply.Message != "too many verification requests" {
		t.Fatalf("message = %q", reply.Message)
	}
}

// RFC 8628 section 3.5: token polling that is too fast answers slow_down with
// HTTP 400, and the wait travels in both the header and the OAuth-style body.
func TestQuotaTokenPollSlowDownCarriesRetryAfter(t *testing.T) {
	h := New(Config{Now: func() time.Time { return quotaClock }})
	const ip = "192.0.2.3:1000"
	poll := func() *httptest.ResponseRecorder {
		return serveWithOrigin(h, "POST", "/v1/device/token", `{"device_code":"x"}`, ip, "")
	}
	for i := range 60 {
		w := poll()
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"invalid_grant"`) {
			t.Fatalf("poll %d: %d %s", i, w.Code, w.Body)
		}
	}
	w := poll()
	if w.Code != http.StatusBadRequest {
		t.Fatalf("slow_down status = %d, want 400: %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q, want 1 (60 burst refilling at 5/s)", got)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	var reply struct {
		mudcast.DeviceTokenResponse
		RetryAfterSec int `json:"retry_after_sec"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode %s: %v", w.Body, err)
	}
	if reply.Error != "slow_down" || reply.ErrorDescription != "polling too frequently" || reply.RetryAfterSec != 1 {
		t.Fatalf("slow_down body: %+v", reply)
	}
	if reply.AccessToken != "" || reply.ExpiresIn != 0 {
		t.Fatalf("slow_down minted a token: %+v", reply)
	}
}

// The attest-fetch quota in batch ingest refuses before any fetch and gets
// its wait from a non-consuming peek, so the window is not extended by the
// refusal itself.
func TestQuotaRetryAfterAttestFetchBatchPeek(t *testing.T) {
	now := quotaClock
	fetches := 0
	h := New(Config{
		Now: func() time.Time { return now },
		WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
			fetches++
			return nil, errors.New("unreachable")
		},
	})
	const ip = "192.0.2.9:1000"
	batch := func(domain string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(mudcast.BatchRequest{StreamID: "s1", Hello: &mudcast.HelloMessage{
			Meta:        testMeta("s1", 0, true),
			Attestation: &mudcast.SessionAttestation{Domain: domain, MUD: "market"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return serveWithOrigin(h, "POST", "/v1/ingest/batch", string(body), ip, "")
	}
	for i := range 10 {
		if w := batch(fmt.Sprintf("m%d.example", i)); w.Code != http.StatusForbidden {
			t.Fatalf("batch %d: %d %s", i, w.Code, w.Body)
		}
	}
	wantRateLimited(t, batch("m10.example"), "rate_limited", 6)
	if fetches != 10 {
		t.Fatalf("fetches = %d, want 10 (refused before fetching)", fetches)
	}
	// The peek consumed nothing: after the window the request reaches the fetcher.
	now = now.Add(6 * time.Second)
	if w := batch("m10.example"); w.Code != http.StatusForbidden {
		t.Fatalf("after window: %d %s", w.Code, w.Body)
	}
	if fetches != 11 {
		t.Fatalf("fetches = %d, want 11", fetches)
	}
}

// A client that keeps polling while refused is not starved: refusals still
// accrue tokens, and admission happens within the advertised window.
func TestQuotaRetryAfterWindowElapses(t *testing.T) {
	now := quotaClock
	h := New(Config{Now: func() time.Time { return now }})
	const ip = "192.0.2.4:1000"
	lookup := func() *httptest.ResponseRecorder {
		return serveWithOrigin(h, "GET", "/v1/device/lookup?code=AAAAAA", "", ip, "")
	}
	for i := range 10 {
		if w := lookup(); w.Code != http.StatusNotFound {
			t.Fatalf("lookup %d: %d %s", i, w.Code, w.Body)
		}
	}
	first := retryAfterHeader(t, lookup())
	if first != 3 {
		t.Fatalf("initial Retry-After = %d, want 3", first)
	}
	for elapsed := 1; elapsed < first; elapsed++ {
		now = now.Add(time.Second)
		w := lookup()
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("admitted after %ds, before the advertised %ds: %d", elapsed, first, w.Code)
		}
		if got := retryAfterHeader(t, w); got > first {
			t.Fatalf("Retry-After grew from %d to %d", first, got)
		}
	}
	now = now.Add(time.Second)
	if w := lookup(); w.Code != http.StatusNotFound {
		t.Fatalf("still limited %ds after a Retry-After of %d: %d %s", first, first, w.Code, w.Body)
	}

	// Verify refills at 10/min. Accrued fractions may land a hair under one
	// token, so a once-a-second poller is admitted within a second of the
	// advertised window and every retry value stays inside it.
	vh := New(Config{
		Now:       func() time.Time { return now },
		Directory: gateStore(t),
		WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
			return gateDoc(), nil
		},
	})
	const vip = "192.0.2.5:1000"
	verify := func() *httptest.ResponseRecorder {
		return serveWithOrigin(vh, "POST", "/v1/muds/verify", verifyBody, vip, "")
	}
	for i := range 5 {
		if w := verify(); w.Code != http.StatusOK {
			t.Fatalf("verify %d: %d %s", i, w.Code, w.Body)
		}
	}
	window := retryAfterHeader(t, verify())
	if window != 6 {
		t.Fatalf("verify Retry-After = %d, want 6", window)
	}
	admitted := 0
	for elapsed := 1; elapsed <= window+1; elapsed++ {
		now = now.Add(time.Second)
		w := verify()
		if w.Code == http.StatusOK {
			admitted = elapsed
			break
		}
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("verify after %ds: %d %s", elapsed, w.Code, w.Body)
		}
		if got := retryAfterHeader(t, w); got > window {
			t.Fatalf("Retry-After grew from %d to %d", window, got)
		}
	}
	if admitted == 0 {
		t.Fatalf("verify still limited %ds after a Retry-After of %d", window+1, window)
	}
}
