package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/attest"
	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// A verification that lands while an MSSP crawl is in flight must win over
// the crawl's full-record write-back, and its policy stamp must be served
// with the listing. This is the hub-level view of the store guarantees in
// internal/directory (stale-crawl merge, UpdateMSSP).
func TestVerifyPolicySurvivesStaleCrawlWriteBack(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	store := gateStore(t)
	calls := 0
	h := New(Config{
		Now:       clk.Now,
		Directory: store,
		WellKnownFetcher: func(context.Context, string) (*attest.WellKnownDoc, error) {
			calls++
			if calls > 1 {
				return gateDoc("s1"), nil // the MUD has since stopped stream s1
			}
			return gateDoc(), nil
		},
	})
	const operator = "192.0.2.2:1"

	// Listed and verified. The crawler snapshots the record, then fetches.
	// (Verification alone files it as pending; the operator lists it.)
	if w := serveAdmission(h, "POST", "/v1/muds/verify", verifyBody, operator); w.Code != http.StatusOK {
		t.Fatalf("first verify: %d %s", w.Code, w.Body)
	}
	listMUD(t, store, "market")
	first, ok, err := store.GetMUD("market")
	if err != nil || !ok {
		t.Fatalf("listing after verify: ok=%v err=%v", ok, err)
	}
	if !first.Verified || !first.PolicyCheckedAt.Equal(clk.Now()) {
		t.Fatalf("verify did not stamp the listing: %+v", first)
	}
	snap, _, err := store.GetMUD("market")
	if err != nil {
		t.Fatal(err)
	}

	// The emergency stop is verified while the crawl is still running.
	clk.Advance(time.Second)
	if w := serveAdmission(h, "POST", "/v1/muds/verify", verifyBody, operator); w.Code != http.StatusOK {
		t.Fatalf("second verify: %d %s", w.Code, w.Body)
	}
	second, _, _ := store.GetMUD("market")
	if len(second.StopStreams) != 1 || second.StopStreams[0] != "s1" || !second.PolicyCheckedAt.After(first.PolicyCheckedAt) {
		t.Fatalf("stop not applied: %+v", second)
	}

	// The pre-fix crawler path: the stale snapshot written back as a whole record.
	clk.Advance(time.Second)
	stale := snap
	stale.MSSP, stale.PlayersOnline = map[string]string{"PLAYERS": "42"}, 42
	stale.LastCrawled, stale.UpdatedAt = clk.Now(), clk.Now()
	if err := store.UpsertMUD(stale); err != nil {
		t.Fatalf("stale write-back: %v", err)
	}

	// GET /v1/muds serves the new policy, its stamp and the fresh crawl together.
	w := serveAdmission(h, "GET", "/v1/muds", "", operator)
	if w.Code != http.StatusOK {
		t.Fatalf("list muds: %d %s", w.Code, w.Body)
	}
	var list []directory.MUDRecord
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("decode /v1/muds: %v %s", err, w.Body)
	}
	if got := list[0]; !got.PolicyCheckedAt.Equal(second.PolicyCheckedAt) || len(got.StopStreams) != 1 ||
		got.StopStreams[0] != "s1" || got.PlayersOnline != 42 {
		t.Fatalf("listing after stale write-back: %+v", got)
	}
	if want := `"policy_checked_at":"` + second.PolicyCheckedAt.UTC().Format(time.RFC3339) + `"`; !strings.Contains(w.Body.String(), want) {
		t.Fatalf("policy_checked_at not served as %s: %s", want, w.Body)
	}

	// Admission still sees the stop, and the badge reports the stamp.
	body, err := json.Marshal(mudcast.BatchRequest{StreamID: "s1", Hello: &mudcast.HelloMessage{
		Meta: func() mudcast.StreamMeta { m := testMeta("s1", 0, true); m.MUD = "market"; return m }(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if w := serveAdmission(h, "POST", "/v1/ingest/batch", string(body), "192.0.2.1:1"); w.Code == http.StatusOK || len(h.Streams()) != 0 {
		t.Fatalf("stopped stream admitted after stale write-back: %d %s", w.Code, w.Body)
	}
	if svg := badgeSVG(t, h, "market"); !strings.Contains(svg, "policy_checked_at: "+second.PolicyCheckedAt.UTC().Format(time.RFC3339)) {
		t.Fatalf("badge lacks policy_checked_at:\n%s", svg)
	}

	// UpdateMSSP, the crawler's path now, is clean as well.
	clk.Advance(time.Second)
	rec, ok, err := store.UpdateMSSP("market", map[string]string{"PLAYERS": "43"}, clk.Now())
	if err != nil || !ok || rec.PlayersOnline != 43 || len(rec.StopStreams) != 1 || !rec.PolicyCheckedAt.Equal(second.PolicyCheckedAt) {
		t.Fatalf("UpdateMSSP: ok=%v err=%v rec=%+v", ok, err, rec)
	}
}
