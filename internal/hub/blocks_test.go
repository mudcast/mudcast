package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mudcast/mudcast/internal/attest"
	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestParseBlockTarget(t *testing.T) {
	for _, tc := range []struct{ kind, target, wantKind, wantTarget string }{
		{"stream", "s1", "stream", "s1"},
		{"stream", "  pilot-abc_1:x@y  ", "stream", "pilot-abc_1:x@y"},
		{"broadcaster", "Alice", "broadcaster", "alice"},
		{"BROADCASTER", "discord_user.01", "broadcaster", "discord_user.01"},
	} {
		b, err := ParseBlockTarget(tc.kind, tc.target)
		if err != nil || b.Kind != BlockKind(tc.wantKind) || b.Target != tc.wantTarget {
			t.Errorf("ParseBlockTarget(%q, %q) = %+v, %v; want %s %s", tc.kind, tc.target, b, err, tc.wantKind, tc.wantTarget)
		}
	}
	for _, tc := range [][2]string{
		{"", "s1"}, {"mud", "darkpawns"}, {"stream", ""}, {"stream", "a b"}, {"stream", "a/b"}, {"stream", "../x"},
		{"stream", "s\x00"}, {"stream", "s\u202E1"}, {"stream", strings.Repeat("s", 257)}, {"stream", "é"},
		{"broadcaster", ""}, {"broadcaster", strings.Repeat("h", 65)}, {"broadcaster", "al ice"}, {"broadcaster", "alice/x"},
	} {
		if _, err := ParseBlockTarget(tc[0], tc[1]); !errors.Is(err, ErrInvalidBlockTarget) {
			t.Errorf("ParseBlockTarget(%q, %q) err = %v, want ErrInvalidBlockTarget", tc[0], tc[1], err)
		}
	}
}

// Blocks are decisions the hub must not lose: they are written atomically,
// private to the operator, reloaded at open, and a file that cannot be read
// as a block store is an error rather than an empty list.
func TestBlockStorePersistsAndReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "blocks.json")
	s, err := OpenBlockStore(path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	older, err := s.Add(BlockBroadcaster, "Alice", "spam in title\u001b[31m", "  zach\n", at)
	if err != nil {
		t.Fatal(err)
	}
	if older.Target != "alice" || older.By != "zach" || older.Reason != "spam in title [31m" || !older.At.Equal(at) {
		t.Fatalf("block as stored = %+v", older)
	}
	// Control characters in a note become spaces and bidi overrides never survive.
	if strings.ContainsRune(older.Reason, '\x1b') {
		t.Fatalf("reason keeps a control character: %q", older.Reason)
	}
	if _, err := s.Add(BlockStream, "s1", "", "", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Re-recording a target replaces it, with a fresh note and time, and no duplicate.
	again, err := s.Add(BlockBroadcaster, "ALICE", "re-reviewed", "grace", at.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if again.Reason != "re-reviewed" || again.By != "grace" || s.Count() != 2 {
		t.Fatalf("re-block = %+v, count %d", again, s.Count())
	}
	if list := s.List(); len(list) != 2 || list[0].Target != "alice" || list[1].Target != "s1" {
		t.Fatalf("list not newest first: %+v", list)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("block store mode = %o, want 0600", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	var file blockFile
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != blockStoreVersion || len(file.Blocks) != 2 {
		t.Fatalf("on disk: %v %+v", err, file)
	}
	if strings.Contains(string(raw), "zach") {
		t.Errorf("the first reviewer's name should be gone once re-recorded:\n%s", raw)
	}

	// Reload: both blocks are in force; the default reviewer is "operator".
	reloaded, err := OpenBlockStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.blockedBroadcaster("alice"); !ok {
		t.Fatal("alice not blocked after reload")
	}
	if _, ok := reloaded.blockedStream("s1"); !ok {
		t.Fatal("s1 not blocked after reload")
	}
	if b, ok := reloaded.blockedBroadcaster("ALICE"); !ok || b.By != "grace" || !b.At.Equal(at.Add(2*time.Minute)) {
		t.Fatalf("handle match is case-insensitive and keeps the decision: %+v %v", b, ok)
	}
	if _, err := reloaded.Add(BlockStream, "default-by", "", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := reloaded.blockedStream("default-by"); b.By != "operator" || b.At.IsZero() {
		t.Fatalf("default reviewer/time: %+v", b)
	}
	if _, err := reloaded.Remove(BlockBroadcaster, "alice", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := reloaded.Remove(BlockBroadcaster, "alice", ""); !errors.Is(err, ErrBlockNotFound) {
		t.Fatalf("second removal err = %v, want ErrBlockNotFound", err)
	}
	if _, err := reloaded.Remove("mud", "x", ""); !errors.Is(err, ErrInvalidBlockTarget) {
		t.Fatalf("invalid kind removal err = %v, want ErrInvalidBlockTarget", err)
	}
	third, err := OpenBlockStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if third.Count() != 2 {
		t.Fatalf("after reload count = %d, want 2 (s1, default-by)", third.Count())
	}
	if _, ok := third.blockedBroadcaster("alice"); ok {
		t.Fatal("alice still blocked after the removal was flushed")
	}

	// Fail closed: a corrupt, unsupported or invalid file is an error, not an empty store.
	// Version 2 is the legacy-target format, 3 the principal-target format and
	// 1 the pre-retention release's; a release without principal blocks refuses
	// 3 rather than misreading principal targets as handles (rollback gate).
	for name, content := range map[string]string{
		"corrupt":   "{not json",
		"version":   `{"version":4,"blocks":[]}`,
		"bad entry": `{"version":1,"blocks":[{"kind":"stream","target":"a/b"}]}`,
	} {
		if _, err := OpenBlockStore(filepath.Join(t.TempDir(), "blocks.json")); err != nil {
			t.Fatal(err)
		}
		bad := filepath.Join(t.TempDir(), "blocks.json")
		if err := os.WriteFile(bad, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenBlockStore(bad); err == nil {
			t.Errorf("%s: opened a block store that should fail closed", name)
		}
	}
}

// A stream block is the operator's stop that stays: the live stream is
// stopped exactly as StopStream does, the ID cannot be re-registered by any
// path, other streams are untouched, and lifting the block allows a restart.
func TestBlockStreamStopsAndRefusesRegistration(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	for _, id := range []string{"s1", "s2"} {
		if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta(id, 0, true)}); err != nil {
			t.Fatal(err)
		}
	}
	// Invalid targets are refused before anything changes.
	if _, err := h.Block("stream", "s1/x", "", ""); !errors.Is(err, ErrInvalidBlockTarget) {
		t.Fatalf("block with a path err = %v, want ErrInvalidBlockTarget", err)
	}
	if _, err := h.Block("viewer", "1.2.3.4", "", ""); !errors.Is(err, ErrInvalidBlockTarget) {
		t.Fatalf("block of an unknown kind err = %v, want ErrInvalidBlockTarget", err)
	}
	if h.BlockCount() != 0 {
		t.Fatal("a refused block was recorded")
	}

	b, err := h.Block("stream", "s1", "harassment", "zach")
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != BlockStream || b.Target != "s1" || b.Reason != "harassment" || b.By != "zach" || !b.At.Equal(clk.Now()) {
		t.Fatalf("block = %+v", b)
	}
	if _, err := h.Snapshot("s1"); !errors.Is(err, ErrStreamNotFound) {
		t.Fatalf("s1 still resident after the block: %v", err)
	}
	if _, err := h.Snapshot("s2"); err != nil {
		t.Fatalf("s2 touched by a block on s1: %v", err)
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta("s1", 0, true)}); !errors.Is(err, ErrBlocked) {
		t.Fatalf("RegisterStream(s1) err = %v, want ErrBlocked", err)
	}
	if _, err := h.RegisterStreamAuth(mudcast.HelloMessage{Meta: testMeta("s1", 0, true)}, true); !errors.Is(err, ErrBlocked) {
		t.Fatalf("RegisterStreamAuth(s1) err = %v, want ErrBlocked", err)
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta("s1", 0, true), ResumeFromSeq: 3}); !errors.Is(err, ErrBlocked) {
		t.Fatalf("resume of a blocked stream err = %v, want ErrBlocked", err)
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta("s3", 0, true)}); err != nil {
		t.Fatalf("unrelated registration refused: %v", err)
	}
	if got := h.Blocks(); len(got) != 1 || got[0].Target != "s1" {
		t.Fatalf("Blocks() = %+v", got)
	}

	// Stream IDs are exact keys: a different case is another stream, not this block.
	if _, err := h.Unblock("stream", "S1", ""); !errors.Is(err, ErrBlockNotFound) {
		t.Fatalf("Unblock(S1) err = %v, want ErrBlockNotFound (stream ids are case-sensitive)", err)
	}
	removed, err := h.Unblock("stream", "s1", "")
	if err != nil || removed.Target != "s1" {
		t.Fatalf("Unblock = %+v, %v", removed, err)
	}
	if _, err := h.Unblock("stream", "s1", ""); !errors.Is(err, ErrBlockNotFound) {
		t.Fatalf("second Unblock err = %v, want ErrBlockNotFound", err)
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta("s1", 0, true)}); err != nil {
		t.Fatalf("register after unblock: %v", err)
	}
}

// A broadcaster block is the one a repeat broadcaster actually feels: it is
// matched case-insensitively, it revokes every grant the handle holds and
// stops every stream of theirs, it refuses new pairing approvals with a 403
// that does not carry the operator's note, and ingest naming the handle is
// refused at hello on both transports — before any attestation fetch.
func TestBlockBroadcasterRefusesPairingAndIngest(t *testing.T) {
	h, _, srv := ingestTestHub(t)
	ctx := context.Background()

	// Two pairings for alice: two grants under two hub-made stream IDs.
	var tokens []string
	var streamIDs []string
	for i := 0; i < 2; i++ {
		dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		id, err := h.Pairing().Approve(dc.UserCode, "alice")
		if err != nil {
			t.Fatal(err)
		}
		tok, status := h.Pairing().Poll(dc.DeviceCode)
		if status != http.StatusOK {
			t.Fatalf("poll status %d", status)
		}
		tokens = append(tokens, tok.AccessToken)
		streamIDs = append(streamIDs, id)
	}
	if streamIDs[0] == streamIDs[1] {
		t.Fatal("expected one stream id per pairing")
	}
	p, err := mudcast.DialWSWithToken(ctx, ingestURL(srv), tokens[0], testMeta("ignored", 0, true))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx, "")
	// A second broadcaster who must stay untouched.
	dcBob, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "bob"}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Pairing().Approve(dcBob.UserCode, "bob"); err != nil {
		t.Fatal(err)
	}
	tokBob, status := h.Pairing().Poll(dcBob.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("bob poll status %d", status)
	}

	b, err := h.Block("broadcaster", "Alice", "repeated spam\u202E", "zach")
	if err != nil {
		t.Fatal(err)
	}
	if b.Target != "alice" || b.Reason != "repeated spam" {
		t.Fatalf("block = %+v (reason should lose the bidi override and its space)", b)
	}
	// Every grant of alice's is gone; bob's is not.
	for i, tok := range tokens {
		if _, ok := h.Pairing().ValidateToken(tok); ok {
			t.Errorf("alice's token %d still valid after the block", i)
		}
	}
	if _, ok := h.Pairing().ValidateToken(tokBob.AccessToken); !ok {
		t.Error("bob's token revoked by a block on alice")
	}
	for _, id := range streamIDs {
		if _, err := h.Snapshot(id); !errors.Is(err, ErrStreamNotFound) {
			t.Errorf("stream %s of a blocked broadcaster still resident: %v", id, err)
		}
	}
	// The live producer is told on its next frame, with no reason attached.
	_ = p.EmitOutput(ctx, []byte("after block\n"), "")
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("blocked producer not disconnected")
	}
	if p.Err() == nil || !strings.Contains(p.Err().Error(), "unauthorized") {
		t.Fatalf("producer Err = %v", p.Err())
	}

	// New pairing for alice: refused over HTTP with 403 blocked, and the
	// response never carries the operator's note.
	dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"user_code": dc.UserCode, "broadcaster": "alice"})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/device/approve", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", srv.URL)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(out.String(), `"blocked"`) {
		t.Fatalf("approve for a blocked handle: %d %s", resp.StatusCode, out.String())
	}
	if strings.Contains(out.String(), "spam") {
		t.Errorf("approve response leaked the operator's note: %s", out.String())
	}
	// The code was not consumed: bob can still be approved with his own.
	if _, err := h.Pairing().Approve(dc.UserCode, "bob"); err != nil {
		t.Fatalf("approve bob after alice's refusal: %v", err)
	}
	// Lifting the block restores pairing for alice.
	if _, err := h.Unblock("broadcaster", "alice", ""); err != nil {
		t.Fatal(err)
	}
	dc2, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Pairing().Approve(dc2.UserCode, "alice"); err != nil {
		t.Fatalf("approve alice after unblock: %v", err)
	}
}

// Unauthenticated ingest (RequireAuth=false: loopback demos, the public
// RegisterStream API) is refused at hello for a blocked stream ID and for a
// blocked broadcaster name, on both transports, with the code "blocked" — and
// a refused broadcast with an attestation triggers no well-known fetch.
func TestBlockedIngestRefusedAtHelloWithoutFetch(t *testing.T) {
	fetches := 0
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now, WellKnownFetcher: func(ctx context.Context, domain string) (*attest.WellKnownDoc, error) {
		fetches++
		return nil, errors.New("unreachable in this test")
	}})
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)
	for _, target := range []struct{ kind, value string }{{"stream", "s1"}, {"broadcaster", "alice"}} {
		if _, err := h.Block(target.kind, target.value, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	attested := func(meta mudcast.StreamMeta) *mudcast.HelloMessage {
		return &mudcast.HelloMessage{
			Type:     "hello",
			Protocol: mudcast.ProtocolVersion,
			Meta:     meta,
			// A cache miss on this domain would reach the fetcher.
			Attestation: &mudcast.SessionAttestation{Domain: "darkpawns.org", MUD: "darkpawns"},
		}
	}
	blocked := []mudcast.StreamMeta{
		testMeta("s1", 0, true), // blocked stream ID
		func() mudcast.StreamMeta { // blocked broadcaster name under another ID
			m := testMeta("s2", 0, true)
			m.Broadcaster = "Alice"
			return m
		}(),
	}

	// WebSocket: the first reply is a non-retryable "blocked" error.
	for _, meta := range blocked {
		c := dialRawWS(t, srv)
		reply := rawHello(t, c, *attested(meta))
		if code, retryable := wsErrorCode(reply); reply["type"] != "error" || code != "blocked" || retryable {
			t.Errorf("ws hello %s: reply = %v", meta.StreamID, reply)
		}
		_ = c.Close(websocket.StatusNormalClosure, "")
	}
	// Batch: 403 with the structured code.
	for _, meta := range blocked {
		body, _ := json.Marshal(mudcast.BatchRequest{
			BatchID: "b-" + meta.StreamID, StreamID: meta.StreamID, SessionID: "sess", Hello: attested(meta),
			Frames: []mudcast.Frame{{Seq: 1, DtMS: 0, Code: mudcast.CodeOutput, Data: mustJSON(t, "x\r\n")}},
		})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/ingest/batch", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		out.ReadFrom(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(out.String(), `"code":"blocked"`) {
			t.Errorf("batch hello %s: %d %s", meta.StreamID, resp.StatusCode, out.String())
		}
	}
	if fetches != 0 {
		t.Fatalf("a blocked broadcast caused %d well-known fetch(es)", fetches)
	}
	for _, id := range []string{"s1", "s2"} {
		if _, err := h.Snapshot(id); !errors.Is(err, ErrStreamNotFound) {
			t.Errorf("blocked broadcast %s became a stream: %v", id, err)
		}
	}

	// Lifting the stream block lets s1 through to the attestation step (which
	// now does fetch, and fails on this hub): the refusal above was the block.
	if _, err := h.Unblock("stream", "s1", ""); err != nil {
		t.Fatal(err)
	}
	c := dialRawWS(t, srv)
	reply := rawHello(t, c, *attested(testMeta("s1", 0, true)))
	if code, _ := wsErrorCode(reply); code == "blocked" {
		t.Fatalf("s1 still blocked after Unblock: %v", reply)
	}
	if fetches != 1 {
		t.Fatalf("fetches after unblock = %d, want 1", fetches)
	}
}

// wsErrorCode reads the error envelope the hub sends a producer: {type:
// "error", error: {code, message, retryable}}.
func wsErrorCode(reply map[string]any) (code string, retryable bool) {
	err, _ := reply["error"].(map[string]any)
	code, _ = err["code"].(string)
	retryable, _ = err["retryable"].(bool)
	return code, retryable
}

// Every public listing of streams is served no-store, so no cache keeps a
// stopped or blocked stream's title, broadcaster or viewer count alive.
func TestStreamsListingIsNoStore(t *testing.T) {
	h := New(Config{})
	rec := httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://local/v1/streams", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/streams: %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	if body := rec.Body.String(); !strings.HasPrefix(body, "[") {
		t.Fatalf("body = %s", body)
	}
}
