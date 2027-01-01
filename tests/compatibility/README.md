# Compatibility test kit

Record what was tested, check that the claim matches the evidence, and keep
private data out of it. Python 3.8+ standard library only. Nothing here connects
outside loopback.

## Quickstart (humans)

Run from the repository root.

```bash
# 1. Self-test the kit, then validate the supplied samples (no binaries needed)
python3 -I tests/compatibility/test_compat.py
python3 -I tests/compatibility/compat.py validate \
  tests/compatibility/samples/synthetic-a.result.json \
  tests/compatibility/samples/synthetic-b.result.json

# 2. Try the greeting checks against two synthetic greeters (Linux, in a git clone
#    with .git present; a plain source archive without .git skips straight to step 1)
mkdir -p .first-check/gocache
GOCACHE="$PWD/.first-check/gocache" GOPROXY=off go build -o .first-check/ \
  ./cmd/mudcast ./cmd/mudcast-server
python3 -I tests/compatibility/compat.py greeting --sample \
  --mudcast .first-check/mudcast --hub-bin .first-check/mudcast-server \
  --out .first-check/out
python3 -I tests/compatibility/compat.py validate .first-check/out/*.result.json
rm -rf .first-check
```

Expected output, trimmed (test time, the harness temp path and timings vary):

```text
Ran 16 tests in 0.035s

OK
OK tests/compatibility/samples/synthetic-a.result.json claim=tested supports=tested identity=unverified privacy=heuristic
OK tests/compatibility/samples/synthetic-b.result.json claim=tested supports=tested identity=unverified privacy=heuristic
31 passed, 0 failed -> .../harness.out
record .first-check/out/synthetic-a.result.json
record .first-check/out/synthetic-b.result.json
OK .first-check/out/synthetic-a.result.json claim=tested supports=tested identity=unverified privacy=heuristic
OK .first-check/out/synthetic-b.result.json claim=tested supports=tested identity=unverified privacy=heuristic
```

[`samples/`](samples/) holds the output of one such run. It is synthetic and
says nothing about any MUD server.

`greeting` records the checkout's git revision in each record, so step 2 needs
a git clone with `.git`. Without `.git` it exits 2 before creating `--out` or
running the harness, printing:

```text
error: greeting record writing needs a git checkout for the repository root (git rev-parse HEAD failed); run test_compat.py and validate instead
```

Step 1 above is the `compat.py` check that works in a plain source copy;
`samples/` holds the output of one earlier `.git` run. Without `.git`, the
`greeting` subcommand refuses to run the harness or write records: it checks
`git --no-optional-locks -C <repo root> rev-parse HEAD` first so `revision.commit`
can never be fabricated. (`scripts/engine-output.py` itself needs no `.git` and
can be run directly with explicit `--mudcast`/`--hub-bin` on loopback, but it
does not write `.result.json` records.)

Step 2 prerequisites and traps:

- Pass `--mudcast` and `--hub-bin` explicitly (as above). When omitted,
  `engine-output.py` defaults them to
  `dist/web/downloads/release/mudcast-linux-x64` and
  `dist/bin/mudcast-server`, which do not exist on a fresh source checkout.
  `compat.py greeting` checks the effective binaries (explicit or default)
  before creating `--out` or running the harness: a missing or
  non-executable binary exits `2` with
  `error: greeting needs an executable mudcast binary at ...` (or
  `mudcast-server`), naming the path and the local `go build` fix — no
  partial records are written. (Running `scripts/engine-output.py` directly
  still fails with `harness_error` `FileNotFoundError` and exit `1`.)
- `--delay` must be `>= 3` (default `5`); `compat.py greeting` rejects lower
  values with exit `2` (`error: --delay must be >= 3 (got 2)`) before
  creating `--out`. Runs take ~20s on loopback.
- `greeting` refuses by default to touch an `--out` that already contains
  `harness-output.json` or any `*.result.json`: it exits `2` before running
  the harness with `error: greeting would overwrite existing file(s) in ...`.
  Use a fresh `--out` directory per run you want to keep, or pass
  `--overwrite` to replace the earlier outputs (mode `"w"`, as before).

## Bridge quickstart regression (needs Go)

```bash
REQUIRE_GO=1 python3 -I tests/compatibility/test_bridge_cadence.py
```

Compiles the Go block in the
[bridge quickstart](../../skills/mudcast-integration/references/bridge-quickstart.md)
as written and feeds it synthetic reads against the loopback synthetic hub. It
checks `GA`/`EOR` prompts, CRLF, line breaks, partial output and `dt_ms`
pacing. It needs cgo (`-race`) and `github.com/coder/websocket` in the module
cache (`GOPROXY=off`). Without `REQUIRE_GO=1`, a missing `go` is reported as a
skip. It does not cover the quiet-period timer itself, which the quickstart
leaves to the bridge author, or what a viewer renders.

## A small first PR (synthetic fixtures only)

1. Run step 1 above from the repository root, plus step 2 only if you are in a
   `.git` checkout with `GOPROXY` module cache available. Do not commit the
   throwaway `.first-check/` folder; [`samples/`](samples/) already shows the
   shape of a finished run.
2. Make one small change: for example, clearer wording in this README, a
   clearer `limitations` note, or a descriptor example for a loopback greeter
   you wrote yourself. Use only the supplied synthetic greeters (`--sample`)
   for this first PR — no external MUD, no account, no live hub.
3. Re-run step 1, and step 2 if you changed anything the greeting run touches.
4. In the PR description, paste the commands you ran and their last lines
   (the `OK ... claim=tested ...` lines above), and list what you did not test.
5. Keep the claim honest: `claim=tested`, `synthetic=true`, identity
   `unverified`, and `privacy.redaction_reviewed` left `false`. A greeting
   run cannot support `compatible` or `native` (see *What a claim means*
   below).

For your own **already-running** loopback servers (the harness checks that
`127.0.0.1:<port>` accepts connections; it does not start game servers), write at
least two descriptors (the harness requires two), one per file, such as
`{"name": "mymud", "port": 4000, "banner": "Welcome to MyMUD", "encoding": "utf8"}`,
and use `--engines "path/*.json"` in place of `--sample`.

- Descriptor rules: `name` has non-`[A-Za-z0-9_-]` runs replaced with `-` and
must match `[A-Za-z0-9_-]{1,32}` and be unique case-insensitively (avoid names
that sanitize to the same `name`); `port` is an integer in `1..65535`;
`encoding` is `utf8` or `latin1`; `banner` must appear verbatim in the server's greeting, and its
ANSI/control-stripped form trimmed of outer whitespace must be at least 8
characters (avoid leading/trailing spaces: matching uses `norm(banner)`
unstripped).
- The harness hardcodes `127.0.0.1` for every connection — a `host` key in a
descriptor is ignored and cannot make it dial off-loopback. Keep automated
checks on synthetic loopback servers anyway.
- `--engines` loads **every** `.json` file matching the glob and aborts with
`invalid engine descriptor` on any non-descriptor JSON. Keep descriptors in
their own directory and never write harness output or records inside it.
- `--engines` sets `subject.synthetic` to `false` and `subject.version` to
  `"unspecified"` in generated records. If your custom descriptors point to
  synthetic servers (not a real game engine), edit `subject.synthetic` to `true`
  and set an honest `subject.version` in each record.

`greeting` wraps [`scripts/engine-output.py`](../../scripts/engine-output.py):
it sends nothing to the server and does not log in.

## Gameplay and native checks (manual)

Building a custom Telnet bridge? See the
[generic bridge quickstart](../../skills/mudcast-integration/references/bridge-quickstart.md)
for the Telnet-to-SDK pipeline and honest bridge capability labels first.

```bash
mkdir mymud
python3 -I tests/compatibility/compat.py new mymud/mymud.result.json
python3 -I tests/compatibility/compat.py redact /tmp/raw.log mymud/session.txt
python3 -I tests/compatibility/compat.py hash mymud/session.txt
python3 -I tests/compatibility/compat.py validate mymud/mymud.result.json
```

`new` and `redact` never overwrite existing files: an existing output path
exits `2` with `File exists`. `revision.commit` must be a real git commit hash
(`[0-9a-f]{7,40}`) whenever any check has run, so do not fabricate one in a plain
source copy.

Use a test account on your own local or self-hosted server and hub. Fill in the
date (UTC), subject, git commit, `dirty`, delay, then each check you actually
ran. `pass` and `fail` need evidence:

```json
{"id": "session", "kind": "log-excerpt", "path": "session.txt",
 "sha256": "<from hash>", "description": "look, say, then ##panic"}
```

Cite it as `"evidence": ["session"]`. Kinds: `harness-output`, `log-excerpt`,
`screenshot`, `attestation`, `note`. Paths stay inside the record's directory.
[`template.json`](template.json) is the blank record; check definitions are in
`CHECKS` in [`compat.py`](compat.py).

## What a claim means

| `claim` | Requires |
| --- | --- |
| `untested` | Nothing ran. |
| `tested` | At least one check ran. It may have failed. Says nothing about support. |
| `compatible` | Every `gameplay` check passed, no check anywhere failed, a real (not synthetic) subject, redaction reviewed. |
| `native` | `compatible`, plus `integration: "native"` and every `native` check passed. |

A greeting run can only reach `tested`. A claim covers only the version,
revision, date and integration in its record.

These are separate from the claim and from each other:

- **Identity:** `unverified` or `hub-verified` (needs `attestation` evidence).
- **Privacy filter:** `none`, `heuristic` or `structural`. `structural` needs
  evidence and is rejected for `proxy` and `client-package`.
- **Delay:** the seconds used in this run.

`native` does not imply verified identity or structural privacy.

## Privacy

Never record real player data. `redact` removes common patterns (secrets,
tokens, cookies, `connect name password` lines, device codes, emails, home
paths, non-loopback IPv4). It will not catch character names, chat, hostnames,
IPv6 or anything inside screenshots. Read every evidence file yourself before
setting `privacy.redaction_reviewed` or sharing it. Keep raw logs out of the
record directory.

## For agents

1. Run only against servers the task names, on loopback. No public MUDs or streams.
2. Mark a check `pass` only if you observed it in this run; otherwise `not_run`.
   `not_applicable` needs a `note`, and on a gameplay check it still blocks `compatible`.
3. Never set `redaction_reviewed` for a person; leave it `false` and report that.
4. Finish with `validate` and quote its output. Exit codes: 0 ok, 1 invalid
   record or failed check, 2 usage or setup error.
5. List what you did not test in `limitations`.

The validator checks consistency, common leak patterns and file hashes, not
whether evidence is true. It does not replace review of the evidence.
