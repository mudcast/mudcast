package mudcast

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDeviceCodeRequestDelayPresenceJSON(t *testing.T) {
	cases := []struct {
		name     string
		req      DeviceCodeRequest
		wantWire string // exact delay_sec fragment, or "" when omitted
		wantSet  bool
		wantVal  int
	}{
		{
			name:    "explicit zero via flag",
			req:     DeviceCodeRequest{MUD: "m", DelaySec: 0, DelaySecSet: true, Visibility: "unlisted", PrivacyMode: PrivacyHeuristic},
			wantSet: true, wantVal: 0,
		},
		{
			name:    "nonzero without flag stays backwards compatible",
			req:     DeviceCodeRequest{MUD: "m", DelaySec: 5},
			wantSet: true, wantVal: 5,
		},
		{
			name:    "absent zero without flag is omitted",
			req:     DeviceCodeRequest{MUD: "m", DelaySec: 0},
			wantSet: false, wantVal: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.req)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatalf("Unmarshal map: %v", err)
			}
			_, hasDelay := m["delay_sec"]
			if hasDelay != tc.wantSet {
				t.Fatalf("wire delay_sec presence = %v, want %v (%s)", hasDelay, tc.wantSet, raw)
			}
			if tc.req.DelaySec != 0 && m["delay_sec"] != float64(tc.req.DelaySec) {
				t.Fatalf("wire delay_sec = %v, want %d", m["delay_sec"], tc.req.DelaySec)
			}
			if tc.req.DelaySecSet && m["delay_sec"] != float64(0) {
				t.Fatalf("explicit delay_sec = %v, want 0", m["delay_sec"])
			}

			var back DeviceCodeRequest
			if err := json.Unmarshal(raw, &back); err != nil {
				t.Fatalf("Unmarshal round-trip: %v", err)
			}
			if back.DelaySecSet != tc.wantSet || back.DelaySec != tc.wantVal {
				t.Fatalf("round-trip delay = (%d, set=%v), want (%d, set=%v)", back.DelaySec, back.DelaySecSet, tc.wantVal, tc.wantSet)
			}
			if back.MUD != tc.req.MUD || back.PrivacyMode != tc.req.PrivacyMode || back.Visibility != tc.req.Visibility {
				t.Fatalf("other fields lost in round-trip: %+v vs %+v", back, tc.req)
			}
		})
	}

	for _, raw := range []string{`{"delay_sec":0}`, `{"delay_sec":-3}`, `{"delay_sec":null}`, `{}`} {
		var r DeviceCodeRequest
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatalf("Unmarshal %s: %v", raw, err)
		}
		switch raw {
		case `{"delay_sec":0}`:
			if !r.DelaySecSet || r.DelaySec != 0 {
				t.Fatalf("%s -> set=%v val=%d, want explicit 0", raw, r.DelaySecSet, r.DelaySec)
			}
		case `{"delay_sec":-3}`:
			if !r.DelaySecSet || r.DelaySec != -3 {
				t.Fatalf("%s -> set=%v val=%d, want -3 present", raw, r.DelaySecSet, r.DelaySec)
			}
		default:
			if r.DelaySecSet || r.DelaySec != 0 {
				t.Fatalf("%s -> set=%v val=%d, want absent", raw, r.DelaySecSet, r.DelaySec)
			}
		}
		if strings.Contains(string(mustDeviceJSON(t, r)), `"delay_sec":null`) {
			t.Fatalf("nil pointer never emitted as null for non-pointer field: %s", raw)
		}
	}
}

func mustDeviceJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
