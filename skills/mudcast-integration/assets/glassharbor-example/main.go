package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

func main() {
	if err := runDemo(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "synthetic demo failed:", err)
		os.Exit(1)
	}
}

func runDemo(out io.Writer) error {
	hub := newSyntheticHub()
	defer hub.Close()

	b, err := NewBridge(hub.URL(), nil)
	if err != nil {
		return err
	}
	// SIMULATED APPROVAL: nothing prompts a human and no browser is opened.
	// The fake loopback hub auto-approves on token poll 3 (after pending and
	// slow_down), and b.sleep is replaced with a no-op so no real seconds pass.
	// Never simulate or bypass browser approval against a real hub or user.
	b.sleep = func(context.Context, time.Duration) error { return nil }

	opts := DefaultOptions()
	opts.DelaySec = 2 // below the synthetic hub floor of 5s
	preview, err := b.Preview(opts)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, preview)
	if hub.snapshot().codeCalls != 0 {
		return fmt.Errorf("preview made a network request")
	}

	// In a real TUI this assignment follows an explicit human confirmation.
	opts.Consented = true
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	fmt.Fprintln(out, "Simulated pairing: no human is prompted and no browser opens; fake hub auto-approves on poll 3 after pending + slow_down (instant simulated sleeps). Never automate real browser approval.")
	err = b.Pair(ctx, opts, func(p PairPrompt) {
		fmt.Fprintf(out, "Pair in browser (public info only; approval simulated here): %s (public code %s, expires %ds)\n", p.VerificationURI, p.UserCode, p.ExpiresIn)
	})
	if err != nil {
		return err
	}
	if err := b.GoLive(ctx, opts); err != nil {
		return err
	}
	fmt.Fprintf(out, "GoLive accepted: effective delay %ds (requested %ds)\n", b.Status().EffectiveDelaySec, b.Status().RequestedDelaySec)

	// Preserve ANSI and text exactly while normalizing split CRLF to one LF.
	// No newline or reset is added at a frame boundary.
	nl := &NewlineStream{}
	pieces := []string{
		"\x1b[1;33mGlassharbor\x1b[0m — café lanterns.\r",
		"\n\x1b[38;5;81mA lanternfish",
		" flickers.\x1b[0m\r\n\x1b[38;2;90;200;160mPrompt:\x1b[0m ",
	}
	var sent strings.Builder
	for _, piece := range pieces {
		part := nl.Feed(piece)
		if part == "" {
			continue
		}
		ok, err := b.EmitOutput(ctx, ClassPublicRoom, part)
		if err != nil || !ok {
			return fmt.Errorf("public styled output failed: sent=%t err=%v", ok, err)
		}
		sent.WriteString(part)
	}
	sent.WriteString(nl.Flush())
	want := strings.ReplaceAll(strings.Join(pieces, ""), "\r\n", "\n")
	if sent.String() != want {
		return fmt.Errorf("styled output changed across frames: got %q want %q", sent.String(), want)
	}
	if ok, err := b.EmitOutput(ctx, ClassPrivate, "SYNTHETIC-PRIVATE-SENTINEL-4d91"); err != nil || ok {
		return fmt.Errorf("private class crossed local gate: sent=%t err=%v", ok, err)
	}

	// Telnet tap pipeline (assets/telnet-starter + the allowlist classifier in
	// tap.go): one raw chunk carries a public room line, a private tell with SGR
	// inside the keyword, and a styled password prompt on a server that never
	// toggles ECHO. Only the allowlisted public line is forwarded; emitted bytes
	// keep their SGR exactly.
	tp := newTap("utf-8", newHeuristicClassifier())
	tapChunk := "\x1b[1mYou are in\x1b[0m a lantern-lit alley.\r\nBob \x1b[1mte\x1b[0mlls you: SYNTHETIC-PRIVATE-SENTINEL-tap\n\x1b[7mPass\x1b[0mword: "
	// Drain the earlier direct emits first so only tap frames are inspected.
	if err := waitFor(time.Second, func() bool {
		n := 0
		for _, f := range hub.snapshot().frames {
			if f.Code == mudcast.CodeOutput {
				n++
			}
		}
		return n == 3
	}); err != nil {
		return fmt.Errorf("styled demo lines did not reach hub: %w", err)
	}
	before := len(hub.snapshot().frames)
	if _, err := tp.feed(ctx, b, []byte(tapChunk)); err != nil {
		return fmt.Errorf("tap feed: %w", err)
	}
	if err := tp.flushPrompt(ctx, b); err != nil {
		return fmt.Errorf("tap prompt flush: %w", err)
	}
	if err := waitFor(time.Second, func() bool {
		for _, f := range hub.snapshot().frames {
			if f.Code == mudcast.CodeOutput && strings.Contains(string(f.Data), "lantern-lit alley") {
				return true
			}
		}
		return false
	}); err != nil {
		return fmt.Errorf("tap public line did not reach hub: %w", err)
	}
	time.Sleep(50 * time.Millisecond)
	tapOutputs := 0
	for _, f := range hub.snapshot().frames[before:] {
		if f.Code != mudcast.CodeOutput {
			continue
		}
		tapOutputs++
		var s string
		if json.Unmarshal(f.Data, &s) != nil {
			return errors.New("output frame was not a JSON string")
		}
		if s != "\x1b[1mYou are in\x1b[0m a lantern-lit alley.\n" {
			return fmt.Errorf("tap forwarded a non-allowlisted or altered unit: %q", s)
		}
	}
	if tapOutputs != 1 {
		return fmt.Errorf("tap forwarded %d output frames, want exactly 1", tapOutputs)
	}
	fmt.Fprintln(out, "Telnet tap: forwarded the public room line; dropped a styled private tell and a styled password prompt (fail closed; nil classifier drops everything).")

	if err := b.SetDelay(ctx, 0); err != nil { // explicit zero on wire; hub floor still 5s
		return err
	}
	if err := waitFor(2*time.Second, func() bool {
		st := b.Status()
		return st.EffectiveDelaySec == 5 && st.LastStatusAckSeq > 0
	}); err != nil {
		return fmt.Errorf("delay status ack not observed: %w", err)
	}

	if ok, err := b.EmitVitals(ctx, 31, 40); err != nil || ok {
		return fmt.Errorf("GMCP should be off by default: sent=%t err=%v", ok, err)
	}
	if err := b.SetMask(ctx, mudcast.MaskMap); err != nil {
		return err
	}
	if err := b.SetMask(ctx, mudcast.MaskBlackout); err != nil {
		return err
	}
	if ok, _ := b.EmitOutput(ctx, ClassPublicRoom, "during blackout"); ok {
		return fmt.Errorf("blackout allowed local output")
	}
	if err := b.Unmask(ctx); err != nil {
		return err
	}

	const unpublished = "SYNTHETIC-UNPUBLISHED-DELAY-RING-MARKER\n"
	if ok, err := b.EmitOutput(ctx, ClassPublicRoom, unpublished); err != nil || !ok {
		return fmt.Errorf("pre-panic public line failed: sent=%t err=%v", ok, err)
	}
	if len(hub.snapshot().pendingOutput) == 0 {
		return fmt.Errorf("synthetic hub did not hold pre-panic line in unpublished ring")
	}
	if err := b.Panic(ctx, "user_panic"); err != nil {
		return fmt.Errorf("panic was not confirmed: %w", err)
	}
	if len(hub.snapshot().pendingOutput) != 0 {
		return fmt.Errorf("hub unpublished ring was not purged")
	}
	if ok, _ := b.EmitOutput(ctx, ClassPublicRoom, "after panic before unmask"); ok {
		return fmt.Errorf("panic blackout hold did not stay locked locally")
	}
	if err := b.Unmask(ctx); err != nil {
		return err
	}
	const fresh = "Fresh post-unmask lantern report from Glassharbor.\n"
	if ok, err := b.EmitOutput(ctx, ClassPublicRoom, fresh); err != nil || !ok {
		return fmt.Errorf("post-unmask line failed: sent=%t err=%v", ok, err)
	}
	if err := waitFor(time.Second, func() bool {
		p := hub.snapshot().pendingOutput
		return len(p) == 1 && p[0] == fresh
	}); err != nil {
		return fmt.Errorf("fresh line did not reach hub after unmask: %w", err)
	}

	if err := b.Stop(ctx); err != nil {
		return err
	}
	if err := waitFor(time.Second, func() bool {
		for _, f := range hub.snapshot().frames {
			if f.Code == mudcast.CodeExit && strings.Contains(string(f.Data), `"stopped"`) {
				return true
			}
		}
		return false
	}); err != nil {
		return fmt.Errorf("exit frame not observed: %w", err)
	}
	if !b.Status().TokenHeld {
		return fmt.Errorf("Stop unexpectedly revoked the token")
	}
	if err := b.Revoke(ctx); err != nil {
		return err
	}
	if b.Status().TokenHeld || !hub.snapshot().revoked {
		return fmt.Errorf("Revoke did not clear local token and revoke hub grant")
	}

	v := hub.snapshot()
	if strings.Contains(hub.joinedFrames(), "SYNTHETIC-PRIVATE-SENTINEL") ||
		strings.Contains(hub.joinedFrames(), syntheticToken) {
		return fmt.Errorf("private sentinel or token appeared in recorded frames")
	}
	fmt.Fprintf(out, "PASS: Glassharbor synthetic lifecycle (frames=%d, panics=%d, token_revoked=true)\n", len(v.frames), v.panics)
	return nil
}

func waitFor(timeout time.Duration, cond func() bool) error {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return nil
		}
		if time.Now().After(deadline) {
			return errFrameNotSeen
		}
		time.Sleep(5 * time.Millisecond)
	}
}
