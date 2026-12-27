package hub

import (
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/directory"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestOperatorAndDomainStop(t *testing.T) {
	h := New(Config{})
	hello := mudcast.HelloMessage{Meta: testMeta("audit", 0, true)}
	hello.Meta.MUD = "market"
	w, err := h.RegisterStream(hello)
	if err != nil {
		t.Fatal(err)
	}
	viewer, _, err := h.Subscribe(w.StreamID)
	if err != nil {
		t.Fatal(err)
	}
	h.pairing.tokens["grant"] = IngestGrant{StreamID: w.StreamID, ExpiresAt: time.Now().Add(time.Hour)}
	rec := directory.MUDRecord{Slug: "other", Domain: "other.example", Verified: true, Name: "market", StopStreams: []string{w.StreamID}}
	h.enforceUpdatedPolicy(rec)
	if _, err := h.Snapshot(w.StreamID); err != nil {
		t.Fatal("unrelated domain took down stream")
	}
	rec.Slug = "market"
	h.enforceUpdatedPolicy(rec)
	if _, err := h.Snapshot(w.StreamID); err == nil {
		t.Fatal("snapshot still available")
	}
	if _, ok := h.pairing.ValidateToken("grant"); ok {
		t.Fatal("grant still valid")
	}
	if _, ok := <-viewer.C(); ok {
		t.Fatal("viewer not disconnected")
	}
	if _, _, err := h.IngestFrame(w.StreamID, w.SessionID, mudcast.Frame{Code: "o", Seq: 1}); err == nil {
		t.Fatal("accepted after removal")
	}
	h.Unsubscribe(viewer)
}
