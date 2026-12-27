package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestCommunityFixture(t *testing.T) {
	load := func(name string) []byte {
		b, err := os.ReadFile("../../docs/spec/fixtures/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var req mudcast.BatchRequest
	if err := json.Unmarshal(load("batch.json"), &req); err != nil {
		t.Fatal(err)
	}
	c := newFakeClock(time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC))
	h := New(Config{Now: c.Now})
	for i := 0; i < 2; i++ {
		ack, err := h.IngestBatch(req)
		if err != nil || ack.Accepted != 3*(1-i) || ack.EffectiveDelay != 10 {
			t.Fatalf("batch %d: %+v %v", i, ack, err)
		}
	}
	h.Flush(c.Advance(9 * time.Second))
	if len(h.Streams()) != 0 {
		t.Fatal("listing ahead of publication")
	}
	h.Flush(c.Advance(time.Second))
	header, frames, err := h.ExportClip(req.StreamID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := MarshalMcastNDJSON(header, frames)
	if err != nil {
		t.Fatal(err)
	}
	_, rows, _ := bytes.Cut(data, []byte("\n"))
	_, want, _ := bytes.Cut(load("replay.ndjson"), []byte("\n"))
	if !bytes.Equal(rows, want) {
		t.Fatalf("unexpected replay %s", rows)
	}
}
