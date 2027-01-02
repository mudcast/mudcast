# VPS transfer monitoring

The optional Linux monitor runs independently of the hub as an unprivileged user.
It measures all traffic on eth0, including SSH, Caddy, game traffic and downloads.
No packet contents or client addresses are recorded.

## Install

From the repository root, send the two files to the designated SSH host and
install under that account. The host needs Python 3, cron, and a writable home.
This example uses the operator's existing SSH alias.

```sh
tar -C deploy/bandwidth -cf - install bandwidth.py | ssh darkpawns 'set -eu; umask 077; d=$(mktemp -d); trap "rm -rf -- $d" EXIT; cd "$d"; tar xf -; ./install'
ssh darkpawns '~/.local/bin/mc-traffic status'
ssh -t darkpawns '~/.local/bin/mc-traffic setup'
```

Setup option 1 takes a private Discord webhook URL twice with echo disabled.
The URL is saved in a mode 0600 file and a single test message is sent.
The original URL must be kept private. Replace it at Discord if leaked.
Option 0 removes the local webhook configuration. Verify that the test arrives.
No secrets belong in command arguments or Git.

## Accounting assumptions

The configured allowance is 4096 decimal GB. The estimate counts both received
and transmitted bytes. The initial seed includes all bytes since the interface
started. It may overstate usage until the first reset. The assumed billing month
starts on the 9th at 00:00 UTC. Confirm timezone, direction and usage with the
hosting panel, which is authoritative. The five-minute interval crossing the
boundary is charged to the new cycle. Samples missed during a reboot or
counter reset can cause an undercount.

Thresholds are 50, 75, 90 and 95 percent. A jump of at least 10 GB between
samples triggers a separate warning, limited to once per hour. Warnings are
advisory. The monitor does not stop traffic or change services. No alert can
be sent while the machine is offline. Failed remote deliveries retry with
backoff. Check the last sample, pending count, and the private alerts.log and
errors.log under ~/.local/state/mudcast-bandwidth. Logs are local and do not
automatically rotate. To remove the schedule use crontab -e and delete only
the mc-traffic line. Keep the state directory if reinstalling mid-cycle.

Run tests offline with `cd deploy/bandwidth && python3 -B -m unittest`.
