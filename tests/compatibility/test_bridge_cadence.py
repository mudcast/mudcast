#!/usr/bin/env python3
"""Prompt and cadence regression tests for the generic bridge quickstart.

Compiles the Go block in bridge-quickstart.md, unchanged, with the Glassharbor
bridge, the telnet starter and the synthetic loopback hub in a temporary module.
Input is synthetic. Needs a Go toolchain and cached modules (GOPROXY=off).

    python3 -I tests/compatibility/test_bridge_cadence.py

Without `go` on PATH the Go test is skipped; REQUIRE_GO=1 makes that a failure.
"""

import json
import os
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SKILL = ROOT / "skills" / "mudcast-integration"
QUICKSTART = SKILL / "references" / "bridge-quickstart.md"
GLASSHARBOR = SKILL / "assets" / "glassharbor-example"
STARTER = SKILL / "assets" / "telnet-starter"

GO_TEST = r'''package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	mudcast "github.com/mudcast/mudcast/sdk/go"
)

// In the inputs below \xff\xf9 is IAC GA and \xff\xef is IAC EOR.

type session struct {
	t    *testing.T
	ctx  context.Context
	b    *Bridge
	hub  *syntheticHub
	tap  *tap
	base uint64 // last seq before any game output
}

func start(t *testing.T) *session {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	hub := newSyntheticHub()
	t.Cleanup(hub.Close)
	b, err := NewBridge(hub.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b.sleep = func(context.Context, time.Duration) error { return nil }
	opts := DefaultOptions()
	opts.Consented = true
	if err := b.Pair(ctx, opts, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.GoLive(ctx, opts); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Revoke(context.Background()) })
	// Framing/cadence isolation only: this test-local classifier is permissive
	// so GA/EOR prompts, CRLF, split runes and dt_ms can be observed without
	// the synthetic allowlist dropping them (blank lines included). It changes
	// no product filtering: tap.go stays fail closed (nil classifier drops
	// all, allowlist is the only public path) and privacy/fail-closed
	// behaviour is covered by glassharbor tap_test.go. Do not copy this
	// classifier into a bridge.
	framing := func(plain string, prompt bool) OutputClass { return ClassPublicRoom }
	return &session{t: t, ctx: ctx, b: b, hub: hub, tap: newTap(opts.SourceEncoding, framing), base: b.prod.LastSeq()}
}

// feed returns how many frames this one read produced.
func (s *session) feed(chunk string) int {
	s.t.Helper()
	before := s.b.prod.LastSeq()
	if _, err := s.tap.feed(s.ctx, s.b, []byte(chunk)); err != nil {
		s.t.Fatal(err)
	}
	return int(s.b.prod.LastSeq() - before)
}

// idle is the quiet-timer path the quickstart describes.
func (s *session) idle() int {
	s.t.Helper()
	before := s.b.prod.LastSeq()
	if err := s.tap.ingest(s.ctx, s.b, s.tap.dec.FlushPrompt(), true); err != nil {
		s.t.Fatal(err)
	}
	return int(s.b.prod.LastSeq() - before)
}

// frames waits for the hub to receive everything written, then returns it.
func (s *session) frames() (texts []string, dts []int64) {
	s.t.Helper()
	want := s.b.prod.LastSeq()
	deadline := time.Now().Add(3 * time.Second)
	for s.hub.snapshot().lastSeq < want {
		if time.Now().After(deadline) {
			s.t.Fatalf("hub did not receive seq %d", want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, f := range s.hub.snapshot().frames {
		if f.Seq <= s.base || f.Code != mudcast.CodeOutput {
			continue
		}
		var text string
		if err := json.Unmarshal(f.Data, &text); err != nil {
			s.t.Fatal(err)
		}
		texts = append(texts, text)
		dts = append(dts, f.DtMS)
	}
	return texts, dts
}

func TestPromptAndLineFidelity(t *testing.T) {
	type step struct {
		in     string
		idle   bool // run the quiet-timer flush instead of a read
		frames int  // frames that must be written during this step
	}
	cases := []struct {
		name  string
		steps []step
		want  []string
	}{
		{"GA prompt is immediate and separate", []step{
			{in: "HP:100> \xff\xf9", frames: 1},
			{in: "You look around.\r\n", frames: 1},
		}, []string{"HP:100> ", "You look around.\n"}},
		{"EOR prompt is immediate and separate", []step{
			{in: "HP:100> \xff\xef", frames: 1},
			{in: "You look around.\r\n", frames: 1},
		}, []string{"HP:100> ", "You look around.\n"}},
		{"GA split across reads", []step{
			{in: "HP> \xff"},
			{in: "\xf9", frames: 1},
		}, []string{"HP> "}},
		{"EOR split across reads", []step{
			{in: "HP> \xff"},
			{in: "\xef", frames: 1},
		}, []string{"HP> "}},
		{"lines and a prompt in one read", []step{
			{in: "A rat.\r\nA bat.\r\nHP> \xff\xf9", frames: 3},
		}, []string{"A rat.\n", "A bat.\n", "HP> "}},
		{"no empty or repeated frame for extra GA and EOR", []step{
			{in: "Done.\r\n\xff\xf9", frames: 1},
			{in: "HP> \xff\xf9\xff\xef", frames: 1},
			{in: "\xff\xf9"},
			{idle: true},
		}, []string{"Done.\n", "HP> "}},
		{"CRLF split across reads is one break", []step{
			{in: "one\r"},
			{in: "\ntwo\r\n", frames: 2},
		}, []string{"one\n", "two\n"}},
		{"quiet flush between CR and LF is one break", []step{
			{in: "one\r"},
			{idle: true, frames: 1},
			{in: "\n", frames: 1},
		}, []string{"one", "\n"}},
		{"blank lines and spacing survive", []step{
			{in: "  Exits:  north \r\n\r\n\tsouth\n", frames: 3},
		}, []string{"  Exits:  north \n", "\n", "\tsouth\n"}},
		{"bare CR is preserved", []step{
			{in: "10%\r20%\r\n", frames: 1},
		}, []string{"10%\r20%\n"}},
		{"partial line waits for its newline", []step{
			{in: "You swing "},
			{in: "at the "},
			{in: "rat.\r\n", frames: 1},
		}, []string{"You swing at the rat.\n"}},
		{"quiet prompt then continuation adds no newline", []step{
			{in: "Name a colour: "},
			{idle: true, frames: 1},
			{idle: true},
			{in: "blue\r\n", frames: 1},
		}, []string{"Name a colour: ", "blue\n"}},
		{"quiet flush does not break a split rune", []step{
			{in: "caf\xc3"},
			{idle: true, frames: 1},
			{in: "\xa9\r\n", frames: 1},
		}, []string{"caf", "é\n"}},
		{"colour stays open across prompt and next line", []step{
			{in: "\x1b[32mHP> \xff\xf9", frames: 1},
			{in: "green\x1b[0m\r\n", frames: 1},
		}, []string{"\x1b[32mHP> ", "green\x1b[0m\n"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := start(t)
			for i, st := range tc.steps {
				var n int
				if st.idle {
					n = s.idle()
				} else {
					n = s.feed(st.in)
				}
				if n != st.frames {
					t.Fatalf("step %d (%q): wrote %d frames, want %d", i, st.in, n, st.frames)
				}
			}
			if got, _ := s.frames(); !slices.Equal(got, tc.want) {
				t.Fatalf("frames = %q, want %q", got, tc.want)
			}
		})
	}
}

// dt_ms comes from the time of the Emit call, so read pacing must show in it.
// Bounds are loose: a floor for real pauses, a ceiling below one pause for
// frames from the same read.
func TestCadenceFollowsReads(t *testing.T) {
	const pause = 300 * time.Millisecond
	s := start(t)
	s.feed("first\r\n")
	time.Sleep(pause)
	s.feed("HP> \xff\xf9")
	time.Sleep(pause)
	s.feed("second\r\nthird\r\n")
	s.feed("You swing ")
	time.Sleep(pause)
	s.feed("and miss.\r\n")

	texts, dts := s.frames()
	want := []string{"first\n", "HP> ", "second\n", "third\n", "You swing and miss.\n"}
	if !slices.Equal(texts, want) {
		t.Fatalf("frames = %q, want %q", texts, want)
	}
	floor := (pause - 20*time.Millisecond).Milliseconds()
	for _, i := range []int{1, 2, 4} {
		if dts[i] < floor {
			t.Errorf("%q: dt_ms = %d, want at least %d", texts[i], dts[i], floor)
		}
	}
	if dts[3] >= floor {
		t.Errorf("%q came from the same read: dt_ms = %d, want under %d", texts[3], dts[3], floor)
	}
}
'''


def quickstart_tap():
    text = QUICKSTART.read_text(encoding="utf-8")
    blocks = re.findall(r"^```go\n(.*?)^```$", text, re.M | re.S)
    found = [b for b in blocks if "func (t *tap) feed(" in b]
    if len(found) != 1:
        raise AssertionError("want one tap block in %s, got %d" % (QUICKSTART, len(found)))
    return found[0]


def go_mod():
    mod = (GLASSHARBOR / "go.mod").read_text(encoding="utf-8")
    mod, n = re.subn(
        r"(?m)^(replace github\.com/mudcast/mudcast/sdk/go => ).*$",
        lambda m: m.group(1) + json.dumps(str(ROOT / "sdk" / "go")),
        mod,
    )
    if n != 1:
        raise AssertionError("glassharbor go.mod: sdk replace line not found")
    # glassharbor go.mod already carries a telnet-starter replace (relative
    # ../telnet-starter); rewrite it in place rather than appending a second,
    # conflicting replace for the same module.
    mod, n = re.subn(
        r"(?m)^(replace example\.com/mudcast-telnet-starter => ).*$",
        lambda m: m.group(1) + json.dumps(str(STARTER)),
        mod,
    )
    if n == 1:
        return mod
    if n != 0:
        raise AssertionError("glassharbor go.mod: telnet-starter replace lines: %d" % n)
    return mod + (
        "\nrequire example.com/mudcast-telnet-starter v0.0.0\n"
        "\nreplace example.com/mudcast-telnet-starter => %s\n" % json.dumps(str(STARTER))
    )


class BridgeCadence(unittest.TestCase):
    def test_quickstart_has_one_tap_block(self):
        self.assertIn("package main", quickstart_tap())

    def test_quickstart_prompt_and_cadence(self):
        go = shutil.which("go")
        if go is None:
            if os.environ.get("REQUIRE_GO") == "1":
                self.fail("REQUIRE_GO=1 but go is not on PATH")
            self.skipTest("go is not on PATH")
        with tempfile.TemporaryDirectory(prefix="mc-bridge-cadence-") as scratch:
            module = Path(scratch) / "module"
            tmp = Path(scratch) / "tmp"  # TMPDIR must not hold the go.mod
            module.mkdir()
            tmp.mkdir()
            for name in ("bridge.go", "synthetic_hub.go", "go.sum"):
                shutil.copy(GLASSHARBOR / name, module / name)
            (module / "go.mod").write_text(go_mod(), encoding="utf-8")
            (module / "pipeline.go").write_text(quickstart_tap(), encoding="utf-8")
            (module / "cadence_test.go").write_text(GO_TEST, encoding="utf-8")
            env = dict(os.environ, GOPROXY="off", GOWORK="off", GOFLAGS="",
                       GOTOOLCHAIN="local", TMPDIR=str(tmp))
            run = subprocess.run(
                [go, "test", "-race", "-count=1", "./..."], cwd=module, env=env,
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                universal_newlines=True, timeout=600,
            )
            self.assertEqual(run.returncode, 0, "\n" + run.stdout)


if __name__ == "__main__":
    unittest.main()
