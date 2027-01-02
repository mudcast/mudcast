package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// Pairing delay disclosure is a client-reported request, never the enforced
// delay: explicit 0, omitted delay, and positive requests must stay distinct in
// lookup, and the hub's floor (and effective delay) is only applied at ingest.
func TestPairingDelayLookupAndIngestEnforcement(t *testing.T) {

	lookupRaw := func(t *testing.T, srv *httptest.Server, code string) map[string]any {
		t.Helper()
		resp, err := srv.Client().Get(srv.URL + "/v1/device/lookup?code=" + code)
		if err != nil {
			t.Fatalf("lookup: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("lookup status = %d", resp.StatusCode)
		}
		var m map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
			t.Fatalf("decode lookup: %v", err)
		}
		return m
	}

	postJSON := func(t *testing.T, srv *httptest.Server, path string, body []byte, bearer string, origin bool) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if origin {
			req.Header.Set("Origin", srv.URL)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	newPairedHub := func(t *testing.T, hubMin int) (*Hub, *fakeClock, *httptest.Server) {
		t.Helper()
		clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
		h := New(Config{RequireAuth: true, MinDelaySec: hubMin, Now: clk.Now})
		srv := httptest.NewServer(h.Handler())
		t.Cleanup(srv.Close)
		return h, clk, srv
	}

	runCase := func(t *testing.T, hubMin int, rawReq string, wantLookupHasDelay bool, wantLookupDelay float64, helloDelay int, wantEffective int, wantDelayEnforced bool) {
		t.Helper()
		_, clk, srv := newPairedHub(t, hubMin)

		status, rawDC := postJSON(t, srv, "/v1/device/code", []byte(rawReq), "", false)
		if status != http.StatusOK {
			t.Fatalf("device/code status = %d for %s", status, rawReq)
		}
		var dc mudcast.DeviceCodeResponse
		if err := json.Unmarshal(rawDC, &dc); err != nil {
			t.Fatalf("decode device code: %v", err)
		}

		m := lookupRaw(t, srv, dc.UserCode)
		delayVal, present := m["delay_sec"]
		if !present {
			t.Fatalf("lookup omitted delay_sec key entirely; want explicit null when absent (%+v)", m)
		}
		if wantLookupHasDelay {
			if delayVal != wantLookupDelay {
				t.Fatalf("lookup delay_sec = %v, want %v (%+v)", delayVal, wantLookupDelay, m)
			}
		} else if delayVal != nil {
			t.Fatalf("lookup delay_sec = %v, want null when undisclosed (%+v)", delayVal, m)
		}
		var typed DeviceLookupInfo
		typedRaw, _ := json.Marshal(m)
		if err := json.Unmarshal(typedRaw, &typed); err != nil {
			t.Fatalf("decode DeviceLookupInfo: %v", err)
		}
		if wantLookupHasDelay {
			if typed.DelaySec == nil || *typed.DelaySec != int(wantLookupDelay) {
				t.Fatalf("typed DelaySec = %v, want %v", typed.DelaySec, wantLookupDelay)
			}
		} else if typed.DelaySec != nil {
			t.Fatalf("typed DelaySec = %d, want nil for absent", *typed.DelaySec)
		}
		if got := m["hub_min_delay_sec"]; got != float64(hubMin) {
			t.Fatalf("lookup hub_min_delay_sec = %v, want %d", got, hubMin)
		}

		// Approval and ingest must keep enforcing the real hello delay + floors.
		appBody := fmt.Sprintf(`{"user_code":%q,"broadcaster":%q}`, dc.UserCode, "caster-"+dc.UserCode[:4])
		st, appRaw := postJSON(t, srv, "/v1/device/approve", []byte(appBody), "", true)
		if st != http.StatusOK {
			t.Fatalf("approve status = %d: %s", st, appRaw)
		}
		// Poll with the device_code to retrieve the Bearer token.
		tokBody := fmt.Sprintf(`{"device_code":%q}`, dc.DeviceCode)
		st, tokRaw := postJSON(t, srv, "/v1/device/token", []byte(tokBody), "", false)
		if st != http.StatusOK {
			t.Fatalf("token status = %d: %s", st, tokRaw)
		}
		var tok mudcast.DeviceTokenResponse
		if err := json.Unmarshal(tokRaw, &tok); err != nil || tok.AccessToken == "" {
			t.Fatalf("decode token: %v (%s)", err, tokRaw)
		}

		sessID := "sess-" + dc.DeviceCode[:8]
		batch := mudcast.BatchRequest{
			BatchID:   "batch-" + dc.DeviceCode[:8],
			StreamID:  tok.StreamID,
			SessionID: sessID,
			Hello: &mudcast.HelloMessage{
				Type:     "hello",
				Protocol: mudcast.ProtocolVersion,
				Meta: mudcast.StreamMeta{
					StreamID:  tok.StreamID,
					SessionID: sessID,
					Title:     "Synthetic delay test",
					MUD:       "m.example",
					DelaySec:  helloDelay,
				},
			},
			Frames: []mudcast.Frame{{Seq: 1, Code: mudcast.CodeOutput, Data: json.RawMessage(`"synthetic line\n"`)}},
		}
		batchRaw, _ := json.Marshal(batch)
		st, ackRaw := postJSON(t, srv, "/v1/ingest/batch", batchRaw, tok.AccessToken, false)
		if st != http.StatusOK {
			t.Fatalf("ingest batch status = %d: %s", st, ackRaw)
		}
		var ack mudcast.BatchAck
		if err := json.Unmarshal(ackRaw, &ack); err != nil {
			t.Fatalf("decode ack: %v", err)
		}
		if ack.EffectiveDelay != wantEffective {
			t.Fatalf("ingest ack effective_delay_sec = %d, want %d (requested lookup %v, hello %d, hub min %d)",
				ack.EffectiveDelay, wantEffective, delayVal, helloDelay, hubMin)
		}

		// A stream is only visible to consumers at or after t_pub (invariant 2).
		clk.Advance(time.Duration(wantEffective) * time.Second)
		sumResp, err := srv.Client().Get(srv.URL + "/v1/streams/" + tok.StreamID)
		if err != nil || sumResp.StatusCode != http.StatusOK {
			rawSum, _ := io.ReadAll(sumResp.Body)
			if sumResp.Body != nil {
				sumResp.Body.Close()
			}
			t.Fatalf("GET stream summary failed: %v (stream %s, status %d, body %s)", err, tok.StreamID, sumResp.StatusCode, rawSum)
		}
		var sum mudcast.StreamSummary
		if err := json.NewDecoder(sumResp.Body).Decode(&sum); err != nil {
			t.Fatalf("decode summary: %v", err)
		}
		sumResp.Body.Close()
		if sum.EffectiveDelay != wantEffective {
			t.Fatalf("summary effective_delay_sec = %d, want %d", sum.EffectiveDelay, wantEffective)
		}
		if sum.Capabilities.DelayEnforced != wantDelayEnforced {
			t.Fatalf("summary capabilities.delay_enforced = %v, want %v", sum.Capabilities.DelayEnforced, wantDelayEnforced)
		}
	}

	cases := []struct {
		name                      string
		hubMin                    int
		rawReq                    string
		wantLookupHasDelay        bool
		wantLookupDelay           float64
		helloDelay, wantEffective int
		wantDelayEnforced         bool
	}{
		{"explicit zero with higher hub floor", 30, `{"mud":"m.example","delay_sec":0}`, true, 0, 0, 30, true},
		{"absent delay with higher hub floor", 30, `{"mud":"m.example"}`, false, 0, 12, 30, true},
		{"positive 5 with higher hub floor 30", 30, `{"mud":"m.example","delay_sec":5}`, true, 5, 5, 30, true},
		{"positive 45 above hub floor 30", 30, `{"mud":"m.example","delay_sec":45}`, true, 45, 45, 45, true},
		{"legacy Go struct 5 marshals positive", 30, `{"mud":"m.example","delay_sec":5,"broadcaster_type":"human"}`, true, 5, 5, 30, true},
		{"explicit zero on zero-floor hub is truly zero", 0, `{"mud":"m.example","delay_sec":0}`, true, 0, 0, 0, false},
		{"positive 5 on zero-floor hub stays 5", 0, `{"mud":"m.example","delay_sec":5}`, true, 5, 5, 5, false},
		{"negative delay clamps to disclosed 0", 30, `{"mud":"m.example","delay_sec":-5}`, true, 0, 0, 30, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runCase(t, tc.hubMin, tc.rawReq, tc.wantLookupHasDelay, tc.wantLookupDelay, tc.helloDelay, tc.wantEffective, tc.wantDelayEnforced)
		})
	}
}
