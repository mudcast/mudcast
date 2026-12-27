package native

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mudcast/mudcast/internal/hub"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestPairWaitsThroughPending(t *testing.T) {
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/device/code" {
			w.Write([]byte(`{"device_code":"d","user_code":"ABC","verification_uri":"https://hub.example/pair","expires_in":60,"interval":5}`))
			return
		}
		if polls++; polls < 3 {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(map[int]string{1: `{"error":"authorization_pending"}`, 2: `{"error":"slow_down"}`}[polls]))
			return
		}
		w.Write([]byte(`{"access_token":"t","stream_id":"s"}`))
	}))
	defer srv.Close()
	var shown string
	var waits []time.Duration
	tok, err := Pair(context.Background(), nil, srv.URL, mudcast.DeviceCodeRequest{},
		func(code, _ string) { shown = code },
		func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil })
	if err != nil || tok.StreamID != "s" || shown != "ABC" || len(waits) != 3 || waits[2] != 10*time.Second {
		t.Fatalf("%+v %v %q %v", tok, err, shown, waits)
	}
}

func TestLinkReconnectContinuesSequence(t *testing.T) {
	srv := httptest.NewServer(hub.New(hub.Config{}).Handler())
	defer srv.Close()
	ctx := context.Background()
	l := &Link{IngestURL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ingest", Meta: Metadata("s", "one", "t", "c", 30)}
	for _, text := range []string{"a", "b"} {
		if err := l.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		if err := l.Producer.EmitOutput(ctx, []byte(text), ""); err != nil {
			t.Fatal(err)
		}
	}
	defer l.Producer.Close(ctx, "")
	// a=1, disconnect exit=2, b=3.
	if got := l.Producer.LastSeq(); got != 3 {
		t.Fatalf("last seq = %d", got)
	}
	if err := l.Producer.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestAttestationCarriesKeyID(t *testing.T) {
	_, key, err := mudcast.GenerateSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	a, err := Attestation(key, "k2", "yourmud.example", "c", time.Unix(0, 0))
	if err != nil || a.KeyID != "k2" || a.Signature == "" {
		t.Fatal(a, err)
	}
}
