package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// S-15c: the pairing approval page must be able to show what the client
// claims it will publish. The hub echoes the six disclosure fields from
// /v1/device/lookup, normalised: delay clamped, privacy mode restricted
// to the known modes, and verified_mud never self-asserted by a client.
func TestPairingLookupDisclosesNormalisedConsent(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	h := New(Config{RequireAuth: true, Now: clk.Now})
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	codeResp, err := mudcast.RequestDeviceCode(ctx, srv.Client(), srv.URL, mudcast.DeviceCodeRequest{
		MUD:             "darkpawns.org",
		MUDName:         "Dark Pawns",
		Character:       "Pippin",
		Title:           "Bakery run",
		BroadcasterType: mudcast.BroadcasterHuman,
		DelaySec:        45,
		PrivacyMode:     "Heuristic",
		VerifiedMUD:     true, // must never be honoured from a device-code request
		AllowClips:      true,
		AllowVOD:        false,
		GMCP:            true,
	})
	if err != nil {
		t.Fatalf("RequestDeviceCode: %v", err)
	}

	lookupResp, err := srv.Client().Get(srv.URL + "/v1/device/lookup?code=" + codeResp.UserCode)
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	defer lookupResp.Body.Close()
	if lookupResp.StatusCode != http.StatusOK {
		t.Fatalf("lookup status = %d, want 200", lookupResp.StatusCode)
	}
	var m map[string]any
	if err := json.NewDecoder(lookupResp.Body).Decode(&m); err != nil {
		t.Fatalf("decode lookup: %v", err)
	}
	if _, leaked := m["device_code"]; leaked {
		t.Fatalf("lookup leaked device_code: %+v", m)
	}
	if got := m["delay_sec"]; got != float64(45) {
		t.Fatalf("delay_sec = %v, want 45 (%+v)", got, m)
	}
	if got := m["privacy_mode"]; got != "heuristic" {
		t.Fatalf("privacy_mode = %v, want normalised heuristic (%+v)", got, m)
	}
	if got, present := m["verified_mud"]; !present || got != false {
		t.Fatalf("verified_mud = %v (present=%v), want explicit false (%+v)", got, present, m)
	}
	if got, present := m["allow_clips"]; !present || got != true {
		t.Fatalf("allow_clips = %v (present=%v), want true (%+v)", got, present, m)
	}
	if got, present := m["allow_vod"]; !present || got != false {
		t.Fatalf("allow_vod = %v (present=%v), want explicit false (%+v)", got, present, m)
	}
	if got, present := m["gmcp"]; !present || got != true {
		t.Fatalf("gmcp = %v (present=%v), want true (%+v)", got, present, m)
	}
}

func TestPairingStoreNormalisesDisclosureFields(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	store := NewPairingStore(clk.Now)

	cases := []struct {
		name string
		req  mudcast.DeviceCodeRequest
		want DeviceLookupInfo
	}{
		{
			name: "negative delay and unknown privacy mode fail closed",
			req: mudcast.DeviceCodeRequest{
				MUD: "m.example", Character: "c",
				DelaySec: -5, PrivacyMode: "bogus", VerifiedMUD: true,
				AllowClips: true, GMCP: true,
			},
			want: DeviceLookupInfo{DelaySec: ptrInt(0), PrivacyMode: "", VerifiedMUD: false, AllowClips: true, GMCP: true},
		},
		{
			name: "oversized delay clamped, privacy mode trimmed and lowered",
			req: mudcast.DeviceCodeRequest{
				MUD: "m.example", Character: "c",
				DelaySec: 1 << 30, PrivacyMode: "  STRUCTURAL\t", AllowVOD: true,
			},
			want: DeviceLookupInfo{DelaySec: ptrInt(maxPairingDelaySec), PrivacyMode: mudcast.PrivacyStructural, AllowVOD: true},
		},
		{
			name: "legacy request without disclosure fields has nil (not 0) delay",
			req:  mudcast.DeviceCodeRequest{MUD: "m.example", Character: "c"},
			want: DeviceLookupInfo{DelaySec: nil, PrivacyMode: "", VerifiedMUD: false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dc, err := store.Create(tc.req, "http://127.0.0.1:8787")
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			info, err := store.LookupByUserCode(dc.UserCode)
			if err != nil {
				t.Fatalf("LookupByUserCode: %v", err)
			}
			if !sameIntPtr(info.DelaySec, tc.want.DelaySec) || info.PrivacyMode != tc.want.PrivacyMode ||
				info.VerifiedMUD != tc.want.VerifiedMUD || info.AllowClips != tc.want.AllowClips ||
				info.AllowVOD != tc.want.AllowVOD || info.GMCP != tc.want.GMCP {
				t.Fatalf("lookup disclosure = %+v, want %+v", info, tc.want)
			}
			if strings.Contains(dc.UserCode, " ") {
				t.Fatalf("user code %q malformed", dc.UserCode)
			}
		})
	}
}

func ptrInt(v int) *int { return &v }

func sameIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
