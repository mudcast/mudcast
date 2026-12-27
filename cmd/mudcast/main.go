package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
)

const version = "0.4.0-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "proxy":
		return runProxy(args[1:], stdout, stderr)
	case "rehearsal":
		return runRehearsal(args[1:], os.Stdin, stdout, stderr)
	case "keygen":
		return runKeygen(args[1:], stdout, stderr)
	case "version", "-v", "--version":
		_, _ = fmt.Fprintf(stdout, "mudcast %s\n", version)
		return 0
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "mudcast: unknown subcommand %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `mudcast — universal MUDcast CLI broadcaster & local Telnet/TLS proxy

Usage:
  mudcast proxy [flags] <host:port>
  mudcast proxy --rehearsal [--privacy-profile <name>]  (classify stdin lines; sends nothing)
  mudcast rehearsal [--privacy-profile <name>] [line ...]
  mudcast keygen [--kid <id>]
  mudcast version
  mudcast help

Run "mudcast <subcommand> -h" for subcommand flags.
`)
}

func runProxy(args []string, stdout, stderr io.Writer) int {
	// Dry-run mode needs no upstream argument, listener, MUD or hub:
	// `mudcast proxy --rehearsal -privacy-profile groupchat < lines.txt`.
	if rest, rehearsal := extractRehearsalFlag(args); rehearsal {
		return runRehearsal(rest, os.Stdin, stdout, stderr)
	}

	fs := flag.NewFlagSet("proxy", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cfg ProxyConfig
	fs.StringVar(&cfg.ListenAddr, "listen", defaultListenAddr, "local TCP listen address for MUD clients")
	fs.BoolVar(&cfg.TLS, "tls", false, "dial upstream MUD over TLS")
	fs.StringVar(&cfg.HubURL, "hub", defaultHubURL, "MUDcast hub base URL")
	fs.StringVar(&cfg.MUD, "mud", "", "MUD host/identifier (defaults to upstream host)")
	fs.StringVar(&cfg.MUDName, "mud-name", "", "human-readable MUD name")
	fs.StringVar(&cfg.Char, "char", "", "character name")
	fs.StringVar(&cfg.Title, "title", "", "stream title")
	fs.IntVar(&cfg.DelaySec, "delay", defaultDelaySec, "stream publication delay in seconds")
	fs.StringVar(&cfg.Encoding, "encoding", defaultEncoding, "upstream text encoding (latin1, utf-8 or cp1252)")
	fs.BoolVar(&cfg.AllowClips, "allow-clips", false, "let viewers save clips of the published stream")
	fs.BoolVar(&cfg.AllowVOD, "allow-vod", false, "permit VOD retention")
	fs.BoolVar(&cfg.NoGMCP, "no-gmcp", false, "never broadcast GMCP (room, vitals, status)")
	fs.StringVar(&cfg.PrivacyProfile, "privacy-profile", "", "privacy profile: generic (default; auto-selected by -mud slug), groupchat, clan")
	cfg.StatusOut = stderr

	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: mudcast proxy [flags] <host:port>\n\nFlags:\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if fs.NArg() != 1 {
		_, _ = fmt.Fprintln(stderr, "mudcast proxy: expected exactly one <host:port> argument")
		fs.Usage()
		return 2
	}
	cfg.UpstreamAddr = fs.Arg(0)

	p, err := NewProxy(cfg)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mudcast proxy: %v\n", err)
		return 2
	}

	ln, err := net.Listen("tcp", p.cfg.ListenAddr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mudcast proxy: listen %s: %v\n", p.cfg.ListenAddr, err)
		return 1
	}

	_, _ = fmt.Fprintf(stdout, "mudcast proxy listening on %s -> %s (tls=%v hub=%s delay=%ds encoding=%s privacy_profile=%s)\n",
		ln.Addr().String(), p.cfg.UpstreamAddr, p.cfg.TLS, p.cfg.HubURL, p.cfg.DelaySec, p.cfg.Encoding, p.cfg.PrivacyProfile)
	_, _ = fmt.Fprintln(stdout, "Connect your MUD client to the listen address and type ##live to pair and start broadcasting (##help for commands).")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := p.Serve(ctx, ln); err != nil {
		_, _ = fmt.Fprintf(stderr, "mudcast proxy: %v\n", err)
		return 1
	}
	return 0
}
