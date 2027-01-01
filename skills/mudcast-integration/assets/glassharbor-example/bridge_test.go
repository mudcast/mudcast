package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func TestRunDemoSynthetic(t *testing.T) {
	var out bytes.Buffer
	if err := runDemo(&out); err != nil {
		t.Fatalf("runDemo: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "PASS: Glassharbor synthetic lifecycle") {
		t.Fatalf("unexpected demo output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "no human is prompted") || !strings.Contains(out.String(), "auto-approves on poll 3") {
		t.Fatalf("demo output did not disclose simulated approval:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Telnet tap: forwarded the public room line") {
		t.Fatalf("demo output did not report the fail-closed tap step:\n%s", out.String())
	}
	for _, secret := range []string{syntheticToken, "synthetic-device-code-never-share-7f2c"} {
		if strings.Contains(out.String(), secret) {
			t.Fatalf("demo printed a secret")
		}
	}
}

func TestPreviewConsentPairingDisclosureAndDelayFloor(t *testing.T) {
	hub := newSyntheticHub()
	defer hub.Close()
	b, err := NewBridge(hub.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var waits []time.Duration
	// Immediate test sleep that never advances real time, but records intervals.
	b.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}

	opts := DefaultOptions()
	opts.DelaySec = 2
	preview, err := b.Preview(opts)
	if err != nil || !strings.Contains(preview, "nothing sent") || !strings.Contains(preview, "verified_mud: false") {
		t.Fatalf("preview=%q err=%v", preview, err)
	}
	if hub.snapshot().codeCalls != 0 {
		t.Fatal("Preview contacted hub")
	}
	if err := b.Pair(context.Background(), opts, nil); err == nil {
		t.Fatal("Pair without consent succeeded")
	}
	if hub.snapshot().codeCalls != 0 {
		t.Fatal("unconsented Pair contacted hub")
	}

	opts.Consented = true
	var prompts []PairPrompt
	if err := b.Pair(context.Background(), opts, func(p PairPrompt) { prompts = append(prompts, p) }); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || prompts[0].UserCode != "GLS-234" || !strings.HasPrefix(prompts[0].VerificationURI, hub.URL()) {
		t.Fatalf("prompts=%+v", prompts)
	}
	wantWaits := []time.Duration{time.Second, time.Second, 6 * time.Second}
	if len(waits) != len(wantWaits) {
		t.Fatalf("poll sleeps = %v, want %v", waits, wantWaits)
	}
	for i := range waits {
		if waits[i] != wantWaits[i] {
			t.Fatalf("poll sleeps = %v, want %v", waits, wantWaits)
		}
	}
	v := hub.snapshot()
	if !v.disclosure.AllowClips && !v.disclosure.AllowVOD && !v.disclosure.GMCP && !v.disclosure.VerifiedMUD &&
		v.disclosure.DelaySec == 2 && v.disclosure.PrivacyMode == mudcast.PrivacyHeuristic {
		// expected disclosure
	} else {
		t.Fatalf("pairing disclosure mismatch: %+v", v.disclosure)
	}
	st := b.Status()
	if st.Pairing || st.Live || !st.TokenHeld {
		t.Fatalf("status after pairing = %+v", st)
	}

	opts.Consented = false
	if err := b.GoLive(context.Background(), opts); err == nil {
		t.Fatal("GoLive without consent succeeded")
	}
	if len(hub.snapshot().hellos) != 0 {
		t.Fatal("unconsented GoLive opened ingest session")
	}
	opts.Consented = true
	if err := b.GoLive(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	defer b.Revoke(context.Background())
	h, ok := func() (mudcast.HelloMessage, bool) {
		hs := hub.snapshot().hellos
		if len(hs) == 0 {
			return mudcast.HelloMessage{}, false
		}
		return hs[0], true
	}()
	if !ok {
		t.Fatal("hello not recorded")
	}
	if h.Meta.Capabilities.VerifiedMUD || h.Meta.Capabilities.PrivacyMode != mudcast.PrivacyHeuristic ||
		h.Meta.Capabilities.DelayEnforced || len(h.Meta.Capabilities.Profiles) != 1 || h.Meta.Capabilities.Profiles[0] != "basic" {
		t.Fatalf("capabilities = %+v", h.Meta.Capabilities)
	}
	if h.Meta.Retention.AllowClips || h.Meta.Retention.AllowVOD || h.Meta.Character != "" {
		t.Fatalf("default sharing opt-ins not off: %+v", h.Meta)
	}
	if b.Status().EffectiveDelaySec != 5 {
		t.Fatalf("effective delay = %d, want hub floor 5", b.Status().EffectiveDelaySec)
	}
}

func TestPrivacyModeStructuralIsRefusedBeforeAnyHubContact(t *testing.T) {
	hub := newSyntheticHub()
	defer hub.Close()
	b, err := NewBridge(hub.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b.sleep = func(context.Context, time.Duration) error { return nil }
	if DefaultOptions().PrivacyMode != mudcast.PrivacyHeuristic {
		t.Fatalf("default privacy_mode = %q, want heuristic", DefaultOptions().PrivacyMode)
	}

	opts := DefaultOptions()
	opts.PrivacyMode = mudcast.PrivacyStructural
	if _, err := b.Preview(opts); err == nil || !strings.Contains(err.Error(), `"structural"`) {
		t.Fatalf("Preview accepted privacy_mode structural: %v", err)
	}
	opts.Consented = true
	if err := b.Pair(context.Background(), opts, nil); err == nil {
		t.Fatal("Pair accepted privacy_mode structural")
	}
	if err := b.GoLive(context.Background(), opts); err == nil {
		t.Fatal("GoLive accepted privacy_mode structural")
	}
	v := hub.snapshot()
	if v.codeCalls != 0 || len(v.hellos) != 0 {
		t.Fatalf("structural option reached hub: code_calls=%d hellos=%d", v.codeCalls, len(v.hellos))
	}
	if st := b.Status(); st.TokenHeld || st.Live || st.PrivacyMode != mudcast.PrivacyHeuristic {
		t.Fatalf("status after refused structural option = %+v", st)
	}

	// Typos and case variants must fail here rather than be normalized to
	// "none" by the hub (privacyRank 0). "" means the heuristic default.
	for _, bad := range []string{"Heuristic", "STRUCTURAL", "struct", "none ", "basic"} {
		opts.PrivacyMode = bad
		if _, err := b.Preview(opts); err == nil {
			t.Errorf("Preview accepted privacy_mode %q", bad)
		}
	}
	for _, okMode := range []string{"", mudcast.PrivacyHeuristic, mudcast.PrivacyNone} {
		opts.PrivacyMode = okMode
		if _, err := b.Preview(opts); err != nil {
			t.Errorf("Preview refused privacy_mode %q: %v", okMode, err)
		}
	}
}

func TestPreviewWarningMatchesPrivacyMode(t *testing.T) {
	hub := newSyntheticHub()
	defer hub.Close()
	b, err := NewBridge(hub.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultOptions()
	heuristic, err := b.Preview(opts)
	if err != nil || !strings.Contains(heuristic, "privacy_mode: heuristic") ||
		!strings.Contains(heuristic, "Heuristic filters can miss unfamiliar private text") ||
		strings.Contains(heuristic, "NO private-line filtering") {
		t.Fatalf("heuristic preview = %q err=%v", heuristic, err)
	}
	opts.PrivacyMode = mudcast.PrivacyNone
	none, err := b.Preview(opts)
	if err != nil || !strings.Contains(none, "privacy_mode: none") ||
		!strings.Contains(none, "NO private-line filtering") || strings.Contains(none, "Heuristic filters can miss") {
		t.Fatalf("none preview = %q err=%v", none, err)
	}
	if hub.snapshot().codeCalls != 0 {
		t.Fatal("Preview contacted hub")
	}
}

func liveBridge(t *testing.T, opts Options) (*Bridge, *syntheticHub) {
	t.Helper()
	hub := newSyntheticHub()
	t.Cleanup(hub.Close)
	b, err := NewBridge(hub.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b.sleep = func(context.Context, time.Duration) error { return nil }
	opts.Consented = true
	if err := b.Pair(context.Background(), opts, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.GoLive(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = b.Revoke(ctx)
	})
	return b, hub
}

func TestFaithfulStyleSequenceAndLocalPrivacyGate(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	chunks := []string{
		"\x1b[31mRed combat\x1b[0m and \x1b[38;5;208m256-amber\x1b[0m\r",
		"\n\x1b[38;2;10;20;30mtruecolor\x1b[0m \x1b[7mreverse\x1b[0m",
		" prompt-without-newline: ",
	}
	want := strings.ReplaceAll(strings.Join(chunks, ""), "\r\n", "\n")
	var nl NewlineStream
	for _, chunk := range chunks {
		part := nl.Feed(chunk)
		if part == "" {
			continue
		}
		if ok, err := b.EmitOutput(ctx, ClassPublicCombat, part); err != nil || !ok {
			t.Fatalf("EmitOutput = %t, %v", ok, err)
		}
	}
	if part := nl.Flush(); part != "" {
		_, _ = b.EmitOutput(ctx, ClassPublicCombat, part)
	}
	for _, class := range []OutputClass{ClassUnknown, ClassPrivate, ClassParty, ClassSecret, OutputClass(99)} {
		if ok, err := b.EmitOutput(ctx, class, "PRIVATE-SENTINEL-e82b-"+string(rune('a'+class))); err != nil || ok {
			t.Fatalf("private class %d passed gate: %t %v", class, ok, err)
		}
	}
	if ok, err := b.EmitVitals(ctx, 9, 10); err != nil || ok {
		t.Fatalf("GMCP should be off by default: %t %v", ok, err)
	}
	if err := b.SetDelay(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(2*time.Second, func() bool {
		st := b.Status()
		return st.LastStatusAckSeq > 0 && st.EffectiveDelaySec == 5 && !st.DelayAckPending
	}); err != nil {
		t.Fatal(err)
	}

	var outputs []string
	var lastSeq uint64
	sawExplicitZero := false
	for _, f := range hub.snapshot().frames {
		if f.Seq <= lastSeq {
			t.Fatalf("non-increasing seq: %d after %d", f.Seq, lastSeq)
		}
		lastSeq = f.Seq
		switch f.Code {
		case mudcast.CodeOutput:
			var s string
			if err := json.Unmarshal(f.Data, &s); err != nil {
				t.Fatal(err)
			}
			outputs = append(outputs, s)
		case mudcast.CodeStatus:
			if strings.Contains(string(f.Data), `"delay_sec":0`) {
				sawExplicitZero = true
			}
		case mudcast.CodeGMCP:
			t.Fatalf("unexpected GMCP frame: %s", f.Data)
		}
	}
	if strings.Join(outputs, "") != want {
		t.Fatalf("wire output changed:\ngot  %q\nwant %q", strings.Join(outputs, ""), want)
	}
	if !sawExplicitZero {
		t.Fatal("status frame omitted explicit delay_sec:0")
	}
	if strings.Contains(hub.joinedFrames(), "PRIVATE-SENTINEL-e82b") {
		t.Fatal("private sentinel reached hub wire")
	}
}

func TestMaskAndOptInVitalsAreFilteredLocally(t *testing.T) {
	opts := DefaultOptions()
	opts.ShareGMCP = true
	b, hub := liveBridge(t, opts)
	ctx := context.Background()
	if ok, err := b.EmitVitals(ctx, 40, 50); err != nil || !ok {
		t.Fatalf("vitals opt-in failed: %t %v", ok, err)
	}
	if err := b.SetMask(ctx, mudcast.MaskMap); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.EmitVitals(ctx, 41, 50); ok {
		t.Fatal("example should gate GMCP locally under map mask")
	}
	// Map mask permits non-room public text; it is not a location privacy shield.
	if ok, _ := b.EmitOutput(ctx, ClassPublicRoom, "A lantern-lit path."); !ok {
		t.Fatal("map mask should allow permitted terminal text locally")
	}
	if err := waitFor(time.Second, func() bool {
		count := 0
		for _, f := range hub.snapshot().frames {
			if f.Code == mudcast.CodeGMCP {
				count++
			}
		}
		return count == 1
	}); err != nil {
		t.Fatalf("expected exactly one GMCP frame: %v", err)
	}
}

func TestPanicUnconfirmedStaysDarkUntilConfirmed(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	hub.setOptions(func(v *hubView) { v.dropPanicAck = true })
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
	defer cancel()
	if err := b.Panic(ctx, "user_panic"); !errors.Is(err, mudcast.ErrPanicUnconfirmed) {
		t.Fatalf("Panic error = %v, want ErrPanicUnconfirmed", err)
	}
	if st := b.Status(); st.PanicState != panicUnconfirmed || st.Mask != mudcast.MaskBlackout {
		t.Fatalf("status after unconfirmed panic = %+v", st)
	}
	if ok, _ := b.EmitOutput(context.Background(), ClassPublicRoom, "must not send"); ok {
		t.Fatal("unconfirmed panic reopened local capture")
	}
	if err := b.Unmask(context.Background()); err == nil {
		t.Fatal("Unmask lifted unconfirmed panic")
	}
	if err := b.SetMask(context.Background(), mudcast.MaskNone); err == nil {
		t.Fatal("SetMask lifted unconfirmed panic")
	}
	if err := b.Stop(context.Background()); err == nil {
		t.Fatal("Stop closed socket while panic unconfirmed")
	}

	hub.setOptions(func(v *hubView) { v.dropPanicAck = false })
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	if err := b.Panic(ctx2, "user_panic"); err != nil {
		t.Fatalf("retry panic: %v", err)
	}
	if st := b.Status(); st.PanicState != panicConfirmed || st.Mask != mudcast.MaskBlackout {
		t.Fatalf("status after confirmed retry = %+v", st)
	}
	if ok, _ := b.EmitOutput(ctx2, ClassPublicRoom, "still held"); ok {
		t.Fatal("confirmed panic did not hold blackout until Unmask")
	}
	if err := b.Stop(ctx2); err != nil {
		t.Fatalf("Stop after confirmed panic: %v", err)
	}
	if !b.Status().TokenHeld {
		t.Fatal("Stop should not revoke token")
	}
}

func TestPairCancellationAndUnsafeVerifyURL(t *testing.T) {
	t.Run("cancel pending pairing", func(t *testing.T) {
		hub := newSyntheticHub()
		defer hub.Close()
		b, err := NewBridge(hub.URL(), nil)
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan struct{})
		b.sleep = func(ctx context.Context, _ time.Duration) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		opts := DefaultOptions()
		opts.Consented = true
		done := make(chan error, 1)
		go func() { done <- b.Pair(context.Background(), opts, nil) }()
		<-started
		if err := b.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil {
			t.Fatal("cancelled Pair returned nil")
		}
		st := b.Status()
		if st.Pairing || st.TokenHeld || st.Live {
			t.Fatalf("status after cancel = %+v", st)
		}
	})

	t.Run("reject unsafe verification URI without fallback", func(t *testing.T) {
		hub := newSyntheticHub()
		defer hub.Close()
		hub.setOptions(func(v *hubView) { v.badVerifyURI = true })
		b, err := NewBridge(hub.URL(), nil)
		if err != nil {
			t.Fatal(err)
		}
		b.sleep = func(context.Context, time.Duration) error { return nil }
		opts := DefaultOptions()
		opts.Consented = true
		if err := b.Pair(context.Background(), opts, nil); err == nil {
			t.Fatal("unsafe verification_uri accepted")
		}
		if hub.snapshot().tokenPolls != 0 || b.Status().TokenHeld {
			t.Fatal("token poll happened despite invalid verification URI")
		}
	})
}

func TestHubURLValidationAndLatin1Normalization(t *testing.T) {
	for _, raw := range []string{
		"", "http://example.invalid:8787", "ftp://127.0.0.1:1", "ws://127.0.0.1:8787",
		"http://user:pw@127.0.0.1:8787", "http://127.0.0.1:8787/?x=1",
		"http://127.0.0.1:8787/#frag", "javascript:alert(1)",
	} {
		if _, err := NewBridge(raw, nil); err == nil {
			t.Errorf("NewBridge accepted %q", raw)
		}
	}
	wsURL, err := ingestWSURL("http://127.0.0.1:8787/hub-prefix/")
	if err != nil || wsURL != "ws://127.0.0.1:8787/hub-prefix/v1/ingest" {
		t.Fatalf("ingestWSURL = %q, %v", wsURL, err)
	}
	for _, bad := range []string{"javascript:alert(1)", "http://nonloopback.example/pair", "https://user:pw@127.0.0.1/pair"} {
		if err := validateVerifyURL(bad); err == nil {
			t.Errorf("validateVerifyURL accepted %q", bad)
		}
	}

	hub := newSyntheticHub()
	defer hub.Close()
	b, err := NewBridge(hub.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b.sleep = func(context.Context, time.Duration) error { return nil }
	opts := DefaultOptions()
	opts.SourceEncoding = "latin1"
	opts.Consented = true
	if err := b.Pair(context.Background(), opts, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.GoLive(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	defer b.Revoke(context.Background())
	if ok, err := b.EmitOutput(context.Background(), ClassPublicRoom, string([]byte{0xe9})); err != nil || !ok {
		t.Fatalf("latin1 emit: %t %v", ok, err)
	}
	if err := waitFor(time.Second, func() bool {
		for _, f := range hub.snapshot().frames {
			if f.Code == mudcast.CodeOutput && string(f.Data) == `"é"` {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatalf("latin1 frame was not normalized to UTF-8")
	}
}

// Compile-time race guard for concurrent OnAck callbacks while status is read.
func TestStatusConcurrentWithAckCallbacks(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	_ = hub
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = b.Status().String()
			}
		}()
	}
	if err := b.SetDelay(context.Background(), 4); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

func TestDelayAckMatchesSeqAndZeroFloorWireShapes(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// With status acks dropped, unrelated or missing s acks must never clear DelayAckPending.
	hub.setOptions(func(v *hubView) { v.dropStatusAck = true })
	if err := b.SetMask(ctx, mudcast.MaskMap); err != nil {
		t.Fatal(err)
	}
	if err := b.SetDelay(ctx, 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if st := b.Status(); !st.DelayAckPending || st.RequestedDelaySec != 0 {
		t.Fatalf("DelayAckPending cleared without matching s ack: %+v", st)
	}
	hub.setOptions(func(v *hubView) { v.dropStatusAck = false })
	if err := b.SetDelay(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(2*time.Second, func() bool {
		st := b.Status()
		return !st.DelayAckPending && st.LastDelayAckSeq > 0 && st.EffectiveDelaySec == 5
	}); err != nil {
		t.Fatal(err)
	}
	ackedSeq := b.Status().LastDelayAckSeq
	found := false
	for _, f := range hub.snapshot().frames {
		if f.Seq == ackedSeq && f.Code == mudcast.CodeStatus {
			found = strings.Contains(string(f.Data), `"delay_sec":3`)
		}
	}
	if !found {
		t.Fatalf("acked seq %d did not correspond to delay_sec:3 status frame", ackedSeq)
	}

	// Exact zero effective delay: prove wire presence differs between welcome and s ack.
	if raw, _ := json.Marshal(mudcast.WelcomeMessage{Type: "welcome", EffectiveDelay: 0}); !strings.Contains(string(raw), `"effective_delay_sec":0`) {
		t.Fatalf("welcome JSON omitted zero effective_delay_sec: %s", raw)
	}
	if raw, _ := json.Marshal(mudcast.AckMessage{Type: "ack", Code: "s", Seq: 9, EffectiveDelaySec: 0}); strings.Contains(string(raw), "effective_delay_sec") {
		t.Fatalf("s ack with EffectiveDelaySec:0 unexpectedly serialized key (omitempty): %s", raw)
	}

	// Non-omitempty HTTP 200 BatchAck also carries effective_delay_sec:0 on wire.
	if raw, _ := json.Marshal(mudcast.BatchAck{BatchID: "b1", EffectiveDelay: 0}); !strings.Contains(string(raw), `"effective_delay_sec":0`) {
		t.Fatalf("BatchAck JSON omitted zero effective_delay_sec: %s", raw)
	}

	hub0 := newSyntheticHub()
	defer hub0.Close()
	hub0.setOptions(func(v *hubView) { v.delayFloor = 0 })
	b0, err := NewBridge(hub0.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b0.sleep = func(context.Context, time.Duration) error { return nil }
	opts0 := DefaultOptions()
	opts0.DelaySec = 0
	opts0.Consented = true
	if err := b0.Pair(ctx, opts0, nil); err != nil {
		t.Fatal(err)
	}
	if err := b0.GoLive(ctx, opts0); err != nil {
		t.Fatal(err)
	}
	defer b0.Revoke(context.Background())
	if got := b0.Status().EffectiveDelaySec; got != 0 {
		t.Fatalf("initial zero-floor welcome effective delay = %d, want 0", got)
	}
	if err := b0.SetDelay(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(2*time.Second, func() bool {
		st := b0.Status()
		return st.LastDelayAckSeq > 0 && !st.DelayAckPending && st.EffectiveDelaySec == 0
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPanicBoundsWaitAndReportsPendingCaptureOff(t *testing.T) {
	b, hub := liveBridge(t, DefaultOptions())
	if err := b.SetPanicAckTimeout(0); err == nil {
		t.Fatal("zero panic timeout accepted")
	}
	if err := b.SetPanicAckTimeout(-time.Second); err == nil {
		t.Fatal("negative panic timeout accepted")
	}
	const ackTimeout = 150 * time.Millisecond
	if err := b.SetPanicAckTimeout(ackTimeout); err != nil {
		t.Fatal(err)
	}
	hub.setOptions(func(v *hubView) { v.dropPanicAck = true })

	// Pass a long-lived parent context (no deadline of its own): without a
	// per-attempt bound, SDK EmitPanic would block for DefaultPanicAckTimeout (10s).
	longSessionCtx, cancelSession := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelSession()
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- b.Panic(longSessionCtx, "user_panic") }()

	if err := waitFor(100*time.Millisecond, func() bool {
		st := b.Status()
		s := st.String()
		return st.PanicState == panicPending && !st.Capturing && st.Mask == mudcast.MaskBlackout &&
			strings.Contains(s, "PENDING / NOT CONFIRMED") && strings.Contains(s, "local capture OFF")
	}); err != nil {
		t.Fatalf("pending status not observable during panic wait: %v", err)
	}
	if ok, _ := b.EmitOutput(context.Background(), ClassPublicRoom, "sent during unconfirmed panic"); ok {
		t.Fatal("output crossed local gate while panic ack still pending")
	}

	err := <-done
	elapsed := time.Since(start)
	if err == nil || !errors.Is(err, mudcast.ErrPanicUnconfirmed) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Panic error = %v, want ErrPanicUnconfirmed wrapping DeadlineExceeded", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Panic wait took %v; per-attempt timeout %v was not applied", elapsed, ackTimeout)
	}
	if st := b.Status(); st.PanicState != panicUnconfirmed || st.Capturing {
		t.Fatalf("status after unconfirmed timeout = %+v", st)
	}

	// Same bound applies when caller passes context.Background() (SDK default would be 10s).
	startBg := time.Now()
	if err := b.Panic(context.Background(), "user_panic"); !errors.Is(err, mudcast.ErrPanicUnconfirmed) {
		t.Fatalf("background ctx Panic error = %v", err)
	}
	if time.Since(startBg) > 2*time.Second {
		t.Fatalf("background ctx Panic ignored per-attempt timeout: %v", time.Since(startBg))
	}
}
