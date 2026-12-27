#!/usr/bin/env python3
"""Run a command under a real pty, capturing output to a log file.

Used by tests/tintin/tintin.e2e.test.mjs because tt++ segfaults on a 0x0 pty
and `script -qec` hangs in some sandboxed environments once the child opens
sockets. Sets a sane window size and terminates on timeout.

Usage: pty_run.py <timeout_seconds> <logfile> <command> [args...]
Exit code: child's exit code, or 124 on timeout.
"""
import fcntl
import os
import pty
import select
import struct
import sys
import termios
import time

timeout = float(sys.argv[1])
logfile = sys.argv[2]
cmd = sys.argv[3:]

pid, fd = pty.fork()
if pid == 0:
    os.environ.setdefault('TERM', 'xterm-256color')
    os.execvp(cmd[0], cmd)

fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack('HHHH', 40, 100, 0, 0))
out = bytearray()
deadline = time.time() + timeout
timed_out = False
while True:
    remaining = deadline - time.time()
    if remaining <= 0:
        timed_out = True
        break
    r, _, _ = select.select([fd], [], [], min(remaining, 0.5))
    if not r:
        done, _ = os.waitpid(pid, os.WNOHANG)
        if done != 0:
            break
        continue
    try:
        data = os.read(fd, 65536)
    except OSError:
        break
    if not data:
        break
    out.extend(data)

os.close(fd)
with open(logfile, 'wb') as f:
    f.write(bytes(out))
if timed_out:
    try:
        os.kill(pid, 9)
    except ProcessLookupError:
        pass
    os.waitpid(pid, 0)
    sys.exit(124)
_, status = os.waitpid(pid, 0)
sys.exit(os.waitstatus_to_exitcode(status))
