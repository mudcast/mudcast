package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// The operator's ttl is a Go duration or whole days or weeks, case-
// insensitive; empty and zero mean no expiry; anything else is refused
// before a block is recorded.
func TestParseBlockTTL(t *testing.T) {
	day := 24 * time.Hour
	for _, tc := range []struct {
		in   string
		want time.Duration
	}{
		{"", 0}, {"0", 0}, {" 0D ", 0}, {"0h", 0},
		{"30m", 30 * time.Minute}, {"12h", 12 * time.Hour}, {"90h", 90 * time.Hour}, {"1h30m", 90 * time.Minute},
		{"7d", 7 * day}, {" 7D ", 7 * day}, {"2w", 14 * day}, {"090d", 90 * day}, {"3650d", 3650 * day},
	} {
		if got, err := ParseBlockTTL(tc.in); err != nil || got != tc.want {
			t.Errorf("ParseBlockTTL(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{
		"-1d", "-30m", "1x", "abc", "7dd", "1.5d", "0.5w", "3651d", "522w", "99999999999999999999d",
		"87601h", "d", "1 d", "7 d",
	} {
		if _, err := ParseBlockTTL(in); !errors.Is(err, ErrInvalidBlockTTL) {
			t.Errorf("ParseBlockTTL(%q) err = %v, want ErrInvalidBlockTTL", in, err)
		}
	}
	// A refused ttl records nothing, and so does not enforce anything.
	h := New(Config{})
	if _, err := h.BlockFor("stream", "s1", "", "", time.Second); err != nil {
		t.Fatal(err)
	}
	for _, ttl := range []time.Duration{-time.Second, maxBlockTTL + 1} {
		if _, err := h.BlockFor("stream", "s2", "", "", ttl); !errors.Is(err, ErrInvalidBlockTTL) {
			t.Errorf("BlockFor(ttl=%v) err = %v, want ErrInvalidBlockTTL", ttl, err)
		}
	}
	if _, ok := h.blocks.Blocked("s2", "x"); ok || h.BlockCount() != 1 {
		t.Fatalf("a refused ttl changed the store: count %d", h.BlockCount())
	}
}

// The retention rule on the hub clock: a block in force is never purged; a
// block lifted or expired is kept as a record for exactly 90 days from the
// moment it stopped being in force, is listed with who lifted it and when it
// will go, and is then deleted by the sweep from memory and from the file.
func TestBlockRetentionKeepsActiveAndPurgesClosedRecords(t *testing.T) {
	logs := captureLogs(t)

	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	path := filepath.Join(t.TempDir(), "blocks.json")
	store, err := OpenBlockStore(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(Config{Now: clk.Now, Blocks: store})
	t0 := clk.Now()
	day := 24 * time.Hour

	// Two decisions at t0, one of them time-limited to a week.
	if _, err := h.Block("broadcaster", "alice", "repeat spam", "zach"); err != nil {
		t.Fatal(err)
	}
	week, err := h.BlockFor("stream", "s1", "harassment", "zach", 7*day)
	if err != nil || week.State != BlockActive || !week.ExpiresAt.Equal(t0.Add(7*day)) || week.ExpiresAt.IsZero() {
		t.Fatalf("7-day block = %+v, %v", week, err)
	}
	// A third, blocked and lifted a day later.
	clk.Advance(day)
	t1 := clk.Now()
	if _, err := h.Block("broadcaster", "bob", "spam", "zach"); err != nil {
		t.Fatal(err)
	}
	lifted, err := h.Unblock("broadcaster", "bob", "grace")
	if err != nil {
		t.Fatal(err)
	}
	if lifted.State != BlockLifted || !lifted.LiftedAt.Equal(t1) || lifted.LiftedBy != "grace" || !lifted.PurgeAt.Equal(t1.Add(BlockRetention)) || lifted.By != "zach" || lifted.Reason != "spam" {
		t.Fatalf("lifted record = %+v", lifted)
	}
	if _, ok := h.blocks.Blocked("x", "bob"); ok {
		t.Fatal("bob still blocked after the lift")
	}

	// A week and a day on, s1 expired yesterday. No sweep has run: the
	// refusal already ended at the clock, the block is no longer listed as
	// in force, and the history shows it as the expired record the next
	// sweep will write, next to bob's lift.
	clk.Advance(7 * day)
	if _, ok := h.blocks.Blocked("s1", "nobody"); ok {
		t.Fatal("s1 still refused after its expiry")
	}
	if inForce := h.Blocks(); len(inForce) != 1 || inForce[0].Target != "alice" || inForce[0].State != BlockActive {
		t.Fatalf("blocks in force after s1 expired = %+v", inForce)
	}
	history := h.BlockHistory()
	if len(history) != 2 || history[0].Target != "s1" || history[0].State != BlockExpired || !history[0].LiftedAt.Equal(t0.Add(7*day)) || history[0].LiftedBy != "" || !history[0].PurgeAt.Equal(t0.Add(7*day).Add(BlockRetention)) || history[1].Target != "bob" || history[1].State != BlockLifted {
		t.Fatalf("history before the sweep = %+v", history)
	}
	// The file still says s1 is active until a sweep records the expiry.
	if raw := readFile(t, path); !strings.Contains(raw, `"state": "active"`) || strings.Contains(raw, `"expired"`) {
		t.Fatalf("file before the sweep:\n%s", raw)
	}
	h.SweepBlocks()
	raw := readFile(t, path)
	for _, want := range []string{`"state": "expired"`, `"target": "s1"`, `"target": "bob"`, `"lifted_by": "grace"`} {
		if !strings.Contains(raw, want) {
			t.Errorf("file after the sweep lacks %s:\n%s", want, raw)
		}
	}
	if !strings.Contains(logs.String(), "blocks: expired stream s1 (blocked by zach): harassment; record kept until "+t0.Add(7*day).Add(BlockRetention).Format(time.RFC3339)) {
		t.Errorf("no expiry line logged; logs:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "purged") {
		t.Errorf("something was logged as purged 8 days in:\n%s", logs.String())
	}

	// 90 days after the lift nothing has gone yet; a day later bob's record
	// has, and s1's goes 90 days after it expired.
	clk.Advance(82 * day) // t0 + 90d
	h.SweepBlocks()
	if h.BlockHistoryCount() != 2 || !strings.Contains(readFile(t, path), "bob") {
		t.Fatalf("records = %d at 90 days", h.BlockHistoryCount())
	}
	logs.Reset()
	clk.Advance(day) // t0 + 91d
	h.SweepBlocks()
	if history := h.BlockHistory(); len(history) != 1 || history[0].Target != "s1" {
		t.Fatalf("history 91 days in = %+v", history)
	}
	if raw := readFile(t, path); strings.Contains(raw, "bob") {
		t.Errorf("bob's record still on file:\n%s", raw)
	}
	if out := logs.String(); !strings.Contains(out, "blocks: purged 1 lifted or expired record(s) past "+BlockRetention.String()) || strings.Contains(out, "bob") {
		t.Errorf("purge line = %q; it should count and not name the purged target", out)
	}
	clk.Advance(6 * day) // t0 + 97d
	h.SweepBlocks()
	if h.BlockHistoryCount() != 0 || strings.Contains(readFile(t, path), "s1") {
		t.Fatalf("s1's record = %d at 97 days", h.BlockHistoryCount())
	}

	// The block in force is kept for as long as it is in force.
	clk.Advance(10 * 365 * day)
	h.SweepBlocks()
	if inForce := h.Blocks(); len(inForce) != 1 || inForce[0].Target != "alice" || !inForce[0].At.Equal(t0) {
		t.Fatalf("permanent block after ten years = %+v", inForce)
	}
	dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, "http://local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Pairing().Approve(dc.UserCode, "alice"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("alice's approval err = %v, want ErrBlocked", err)
	}
}

// Expiry is enforced by the clock, not by the sweep: at the moment a
// time-limited block runs out, pairing approval and ingest are allowed
// again with no sweep having run, nothing restarts by itself, and the
// sweep only writes the record down. Re-blocking a target keeps its
// expired record in the history instead of overwriting it.
func TestBlockExpiryEndsEnforcementAtTheClock(t *testing.T) {
	captureLogs(t)
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	t0 := clk.Now()
	for _, kind := range []string{"broadcaster", "stream"} {
		target := map[string]string{"broadcaster": "alice", "stream": "s1"}[kind]
		if _, err := h.BlockFor(kind, target, "", "zach", time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta("s1", 0, true)}); !errors.Is(err, ErrBlocked) {
		t.Fatalf("s1 before expiry err = %v, want ErrBlocked", err)
	}
	dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, "http://local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Pairing().Approve(dc.UserCode, "alice"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("alice before expiry err = %v, want ErrBlocked", err)
	}

	clk.Advance(time.Hour) // the expiry itself
	if _, ok := h.blocks.Blocked("s1", "alice"); ok {
		t.Fatal("still refused at the expiry")
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: testMeta("s1", 0, true)}); err != nil {
		t.Fatalf("register at the expiry: %v", err)
	}
	if _, err := h.RegisterStream(mudcast.HelloMessage{Meta: func() mudcast.StreamMeta {
		m := testMeta("s2", 0, true)
		m.Broadcaster = "Alice"
		return m
	}()}); err != nil {
		t.Fatalf("register for the handle at the expiry: %v", err)
	}
	dc, err = h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, "http://local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Pairing().Approve(dc.UserCode, "alice"); err != nil {
		t.Fatalf("approve at the expiry: %v", err)
	}
	// Nothing restarted: s1's registration above is a fresh one by the test.
	if h.BlockCount() != 0 || h.BlockHistoryCount() != 2 {
		t.Fatalf("in force %d, retained %d; want 0 and 2", h.BlockCount(), h.BlockHistoryCount())
	}

	// Lifting a block that already expired is not a lift: there is none in force.
	if _, err := h.Unblock("stream", "s1", "grace"); !errors.Is(err, ErrBlockNotFound) {
		t.Fatalf("Unblock of an expired block err = %v, want ErrBlockNotFound", err)
	}
	for _, b := range h.BlockHistory() {
		if b.State != BlockExpired || b.LiftedBy != "" || !b.LiftedAt.Equal(t0.Add(time.Hour)) || !b.PurgeAt.Equal(t0.Add(time.Hour+BlockRetention)) {
			t.Fatalf("expired record = %+v", b)
		}
	}

	// Re-block alice before any sweep ran: a new decision in force, the
	// expired one kept in the history until its own purge date.
	again, err := h.Block("broadcaster", "alice", "again", "grace")
	if err != nil || again.State != BlockActive || !again.ExpiresAt.IsZero() || !again.At.Equal(t0.Add(time.Hour)) {
		t.Fatalf("re-block = %+v, %v", again, err)
	}
	if inForce := h.Blocks(); len(inForce) != 1 || inForce[0].Reason != "again" {
		t.Fatalf("in force after re-block = %+v", inForce)
	}
	if history := h.BlockHistory(); len(history) != 2 {
		t.Fatalf("history after re-block = %+v", history)
	}
	// A second lift of the same target is a second record.
	if lifted, err := h.Unblock("broadcaster", "alice", ""); err != nil || lifted.LiftedBy != "operator" || lifted.State != BlockLifted {
		t.Fatalf("second lift = %+v, %v", lifted, err)
	}
	if history := h.BlockHistory(); len(history) != 3 || history[0].LiftedBy != "operator" {
		t.Fatalf("history after the second lift = %+v", history)
	}
}

// Retention is a property of the file, not of the process: a restart keeps
// the blocks in force, the lifted and expired records with their purge
// dates, purges what the last run left overdue before the first request,
// and never trusts a purge date written into the file.
func TestBlockRetentionAcrossRestart(t *testing.T) {
	captureLogs(t)
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	path := filepath.Join(t.TempDir(), "blocks.json")
	t0 := clk.Now()
	day := 24 * time.Hour
	open := func() *Hub {
		t.Helper()
		store, err := OpenBlockStore(path)
		if err != nil {
			t.Fatal(err)
		}
		return New(Config{Now: clk.Now, Blocks: store})
	}
	blocked := func(h *Hub, handle string) bool {
		dc, err := h.Pairing().Create(mudcast.DeviceCodeRequest{MUD: "test", Character: "c"}, "http://local")
		if err != nil {
			t.Fatal(err)
		}
		_, err = h.Pairing().Approve(dc.UserCode, handle)
		return errors.Is(err, ErrBlocked)
	}

	h := open()
	for _, b := range []struct {
		kind, target string
		ttl          time.Duration
	}{{"broadcaster", "erin", 0}, {"stream", "dave", 2 * day}, {"broadcaster", "carol", 0}} {
		if _, err := h.BlockFor(b.kind, b.target, "note", "zach", b.ttl); err != nil {
			t.Fatal(err)
		}
	}
	clk.Advance(day) // t0 + 1d: dave's expiry is tomorrow
	if _, err := h.Unblock("broadcaster", "carol", "grace"); err != nil {
		t.Fatal(err)
	}
	// On disk dave is still a block in force, expiring at t0 + 2d.
	if raw := readFile(t, path); !strings.Contains(raw, `"target": "dave"`) || strings.Contains(raw, "expired") || !strings.Contains(raw, `"lifted_by": "grace"`) {
		t.Fatalf("file before the restart:\n%s", raw)
	}

	// Restart a month later.
	clk.Advance(30 * day) // t0 + 31d
	h = open()
	if !blocked(h, "erin") {
		t.Fatal("erin's block did not survive the restart")
	}
	if blocked(h, "carol") || blocked(h, "dave") {
		t.Fatal("a closed record is enforced after a restart")
	}
	history := h.BlockHistory()
	if len(history) != 2 {
		t.Fatalf("history after restart = %+v", history)
	}
	for _, b := range history {
		if b.By != "zach" || b.Reason != "note" {
			t.Fatalf("record after restart = %+v", b)
		}
		switch b.Target {
		case "carol":
			if b.State != BlockLifted || b.LiftedBy != "grace" || !b.LiftedAt.Equal(t0.Add(day)) || !b.PurgeAt.Equal(t0.Add(day+BlockRetention)) {
				t.Fatalf("carol = %+v", b)
			}
		case "dave":
			if b.State != BlockExpired || b.LiftedBy != "" || !b.ExpiresAt.Equal(t0.Add(2*day)) || !b.LiftedAt.Equal(t0.Add(2*day)) || !b.PurgeAt.Equal(t0.Add(2*day+BlockRetention)) {
				t.Fatalf("dave = %+v", b)
			}
		default:
			t.Fatalf("unexpected record %+v", b)
		}
	}
	// The start-up sweep wrote dave's expiry down.
	raw := readFile(t, path)
	var file blockFile
	if err := json.Unmarshal([]byte(raw), &file); err != nil || len(file.Blocks) != 1 || file.Blocks[0].Target != "erin" || len(file.Lifted) != 2 {
		t.Fatalf("file after restart: %v; %s", err, raw)
	}
	for _, b := range file.Lifted {
		if b.PurgeAt.IsZero() {
			t.Fatalf("retained record on disk without a purge date: %+v", b)
		}
	}

	// Restart the day after both purge dates (the lift's at t0 + 91d, the
	// expiry's at t0 + 92d): both records are purged before the first
	// request, and the file no longer has them.
	clk.Advance(61 * day) // t0 + 92d
	h = open()
	if !blocked(h, "erin") || h.BlockHistoryCount() != 0 {
		t.Fatalf("erin in force %v, retained %d at 91 days", blocked(h, "erin"), h.BlockHistoryCount())
	}
	if raw := readFile(t, path); strings.Contains(raw, "carol") || strings.Contains(raw, "dave") || len(h.BlockHistory()) != 0 {
		t.Fatalf("records survived the restart:\n%s", raw)
	}

	// A purge date edited into the file is not trusted: retention is
	// counted from when the record stopped being in force.
	hand := `{"version":1,"blocks":[],"lifted":[{"kind":"broadcaster","target":"mallory","reason":"edited","by":"zach","at":"` + t0.Format(time.RFC3339) + `","state":"lifted","lifted_at":"` + t0.Add(day).Format(time.RFC3339) + `","lifted_by":"grace","purge_at":"` + t0.Add(1000*day).Format(time.RFC3339) + `"}]}`
	if err := os.WriteFile(path, []byte(hand), 0o600); err != nil {
		t.Fatal(err)
	}
	h = open()
	if h.BlockHistoryCount() != 0 {
		t.Fatalf("an edited purge date kept a record for 1000 days: %+v", h.BlockHistory())
	}
	// The same record the day before its purge date is kept, with the date
	// recomputed from the lift.
	clk.Advance(-2 * day) // t0 + 90d
	if err := os.WriteFile(path, []byte(hand), 0o600); err != nil {
		t.Fatal(err)
	}
	h = open()
	if history := h.BlockHistory(); len(history) != 1 || !history[0].PurgeAt.Equal(t0.Add(day+BlockRetention)) {
		t.Fatalf("record the day before its purge = %+v", history)
	}
}

// A hand-edited file (the documented way on a hub without the operator
// socket) is read by state: a record marked lifted where the active blocks
// are is history, an active record in the history is lifted, an unknown
// state fails closed, and a file from before retention existed loads as
// before.
func TestBlockStoreLoadDecidesByState(t *testing.T) {
	captureLogs(t)
	dir := t.TempDir()
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "blocks.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	t0 := clk.Now().Format(time.RFC3339)
	open := func() (*BlockStore, error) {
		s, err := OpenBlockStore(filepath.Join(dir, "blocks.json"))
		if err == nil {
			_ = New(Config{Now: clk.Now, Blocks: s})
		}
		return s, err
	}

	// A file written before retention: every record is a block in force.
	write(`{"version":1,"blocks":[{"kind":"stream","target":"s1","reason":"r","by":"zach","at":"` + t0 + `"},{"kind":"broadcaster","target":"alice","at":"` + t0 + `"}]}`)
	s, err := open()
	if err != nil || s.Count() != 2 || s.HistoryCount() != 0 {
		t.Fatalf("legacy file: %v in force %d history %d", err, s.Count(), s.HistoryCount())
	}
	if b, ok := s.blockedStream("s1"); !ok || b.State != BlockActive {
		t.Fatalf("legacy record = %+v", b)
	}

	// States decide, not the array: lifted in "blocks" is history, active
	// in "lifted" is a lifted record, an expired one stopped at its expiry.
	write(`{"version":1,"blocks":[
		{"kind":"stream","target":"s1","by":"zach","at":"` + t0 + `","state":"lifted","lifted_at":"` + clk.Now().Add(-time.Hour).Format(time.RFC3339) + `","lifted_by":"grace"},
		{"kind":"stream","target":"s2","by":"zach","at":"` + t0 + `","state":"active","expires_at":"` + clk.Now().Add(time.Hour).Format(time.RFC3339) + `"}
	],"lifted":[
		{"kind":"broadcaster","target":"alice","by":"zach","at":"` + t0 + `"},
		{"kind":"broadcaster","target":"bob","by":"zach","at":"` + t0 + `","state":"expired","expires_at":"` + clk.Now().Add(-time.Hour).Format(time.RFC3339) + `"}
	]}`)
	s, err = open()
	if err != nil {
		t.Fatal(err)
	}
	if inForce := s.List(); len(inForce) != 1 || inForce[0].Target != "s2" || !inForce[0].ExpiresAt.Equal(clk.Now().Add(time.Hour)) {
		t.Fatalf("in force = %+v", inForce)
	}
	history := s.History()
	if len(history) != 3 {
		t.Fatalf("history = %+v", history)
	}
	byTarget := map[string]Block{}
	for _, b := range history {
		byTarget[b.Target] = b
	}
	if b := byTarget["s1"]; b.State != BlockLifted || b.LiftedBy != "grace" || !b.PurgeAt.Equal(clk.Now().Add(-time.Hour+BlockRetention)) {
		t.Fatalf("s1 = %+v", b)
	}
	if b := byTarget["alice"]; b.State != BlockLifted || b.LiftedBy != "" || !b.LiftedAt.Equal(b.At) || !b.PurgeAt.Equal(b.At.Add(BlockRetention)) {
		t.Fatalf("alice = %+v", b)
	}
	if b := byTarget["bob"]; b.State != BlockExpired || b.LiftedBy != "" || !b.LiftedAt.Equal(clk.Now().Add(-time.Hour)) || !b.PurgeAt.Equal(clk.Now().Add(-time.Hour+BlockRetention)) {
		t.Fatalf("bob = %+v", b)
	}

	// An unknown state fails closed, in either array.
	for _, body := range []string{
		`{"version":1,"blocks":[{"kind":"stream","target":"s1","at":"` + t0 + `","state":"forgiven"}]}`,
		`{"version":1,"blocks":[],"lifted":[{"kind":"stream","target":"s1","at":"` + t0 + `","state":"pending"}]}`,
	} {
		write(body)
		if _, err := open(); err == nil {
			t.Errorf("opened a file with an unknown state: %s", body)
		}
	}
}

// When the file cannot be written, the sweep's result stands in memory
// (enforcement and listings follow the clock) and the error is reported;
// the file catches up on the next write.
func TestBlockSweepFlushFailureIsReported(t *testing.T) {
	logs := captureLogs(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "blocks.json")
	clk := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	h := New(Config{Now: clk.Now})
	if _, err := h.Block("broadcaster", "alice", "", "zach"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Unblock("broadcaster", "alice", "grace"); err != nil {
		t.Fatal(err)
	}
	// Make the store a file store whose rename target is a directory.
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	h.blocks.mu.Lock()
	h.blocks.path = path
	h.blocks.mu.Unlock()
	clk.Advance(BlockRetention)
	if _, purged, err := h.blocks.Sweep(); err == nil || purged != 1 {
		t.Fatalf("Sweep = purged %d, err %v; want 1 and a write error", purged, err)
	}
	if h.BlockHistoryCount() != 0 {
		t.Fatalf("the record is still listed after the sweep: %+v", h.BlockHistory())
	}
	if _, err := os.ReadDir(path); err != nil {
		t.Fatalf("the directory in the way was touched: %v", err)
	}
	// The next write that succeeds carries the purge.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Block("stream", "s1", "", "zach"); err != nil {
		t.Fatal(err)
	}
	if raw := readFile(t, path); strings.Contains(raw, "alice") || !strings.Contains(raw, "s1") {
		t.Fatalf("file after the next write:\n%s", raw)
	}
	if out := logs.String(); !strings.Contains(out, "purged 1 lifted or expired record(s) in memory but could not write the store") || strings.Contains(out, "alice") {
		t.Errorf("write failure not reported without the target: %q", out)
	}
}

// captureLogs redirects the standard logger for the test and returns its
// buffer, restored when the test ends.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
