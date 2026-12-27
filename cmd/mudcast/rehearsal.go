package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"strings"
)

// rehearsalWarnLine is the blanket warning kept on every rehearsal surface:
// a PUBLIC verdict means the heuristic did not recognize the line, not that
// the line is safe to publish.
const rehearsalWarnLine = "Privacy filtering is heuristic: unrecognized private chat CAN be broadcast. Published output cannot be recalled."

const maxRehearsalLineBytes = 4 * 1024 * 1024

// extractRehearsalFlag removes the first --rehearsal/-rehearsal flag from
// proxy args so `mudcast proxy --rehearsal` can delegate to runRehearsal,
// whose stdin-driven classification needs no upstream or hub.
func extractRehearsalFlag(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	found := false
	for _, a := range args {
		if !found && (a == "--rehearsal" || a == "-rehearsal") {
			found = true
			continue
		}
		out = append(out, a)
	}
	return out, found
}

// runRehearsal classifies lines from stdin (or from positional arguments,
// one line each) and prints PUBLIC/PRIVATE verdicts. It contacts no MUD and
// no hub and sends nothing anywhere.
func runRehearsal(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rehearsal", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var mud, profile string
	fs.StringVar(&mud, "mud", "", "MUD host/identifier used to auto-select a privacy profile")
	fs.StringVar(&profile, "privacy-profile", "", "privacy profile: generic (default), groupchat, clan")
	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: mudcast rehearsal [--mud <host>] [--privacy-profile <name>] [line ...]\n")
		_, _ = fmt.Fprintf(stderr, "       mudcast proxy --rehearsal [--mud <host>] [--privacy-profile <name>] < lines.txt\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	prof, err := resolvePrivacyProfile(mud, profile)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mudcast rehearsal: %v\n", err)
		return 2
	}
	pattern := prof.compile()

	_, _ = fmt.Fprintf(stdout, "Rehearsal only: nothing is sent and no MUD or hub is contacted (privacy profile %q).\n", prof.Name)
	_, _ = fmt.Fprintln(stdout, rehearsalWarnLine)

	writeVerdict := func(line string) {
		verdict, reason := classifyLine(line, pattern)
		if verdict == VerdictPrivate {
			_, _ = fmt.Fprintf(stdout, "PRIVATE: %s (%s)\n", line, reason)
		} else {
			_, _ = fmt.Fprintf(stdout, "PUBLIC: %s (unclassified)\n", line)
		}
	}

	if fs.NArg() > 0 {
		for _, line := range fs.Args() {
			writeVerdict(line)
		}
		return 0
	}

	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), maxRehearsalLineBytes)
	for scanner.Scan() {
		writeVerdict(strings.TrimRight(scanner.Text(), "\r"))
	}
	if err := scanner.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "mudcast rehearsal: reading lines: %v\n", err)
		return 2
	}
	return 0
}
