#!/usr/bin/env node
// Launcher for the native mudcast CLI bundled in this package.
// The binary is spawned directly (no shell) so arguments arrive unmodified.
import { spawn } from 'node:child_process';
import { accessSync, chmodSync, constants as fsConstants, existsSync } from 'node:fs';
import { constants as osConstants } from 'node:os';
import { fileURLToPath } from 'node:url';

const TARGETS = ['linux-x64', 'linux-arm64', 'darwin-x64', 'darwin-arm64', 'win32-x64', 'win32-arm64'];
const windows = process.platform === 'win32';
const target = `${process.platform}-${process.arch}`;

function fail(message, code = 1) {
  process.stderr.write(`mudcast: ${message}\n`);
  process.exit(code);
}

if (!TARGETS.includes(target)) {
  fail(`unsupported platform ${target} (supported: ${TARGETS.join(', ')})`);
}

const binary = fileURLToPath(new URL(`../native/mudcast-${target}${windows ? '.exe' : ''}`, import.meta.url));
if (!existsSync(binary)) {
  fail(`native binary missing for ${target}; reinstall the package`, 127);
}
if (!windows) {
  try {
    accessSync(binary, fsConstants.X_OK);
  } catch {
    // The executable bit can be lost if the tarball was repacked. Best effort:
    // if chmod is not permitted, spawn reports EACCES below.
    try {
      chmodSync(binary, 0o755);
    } catch {}
  }
}

let child;
// On Windows, console events reach the child directly and kill() would
// terminate it forcibly, so the launcher only stays alive until it exits.
// On Unix, forward so that signalling the launcher's PID alone still works.
const signals = windows ? ['SIGINT', 'SIGBREAK', 'SIGHUP'] : ['SIGINT', 'SIGTERM', 'SIGHUP', 'SIGQUIT'];
const forward = (signal) => {
  if (!windows) child?.kill(signal);
};
for (const signal of signals) process.on(signal, forward);

function spawnFailed(error) {
  fail(`cannot run ${binary}: ${error.message}`, error.code === 'ENOENT' ? 127 : 126);
}

try {
  child = spawn(binary, process.argv.slice(2), { stdio: 'inherit' });
} catch (error) {
  spawnFailed(error);
}

child.on('error', (error) => {
  // With a PID the process did start; 'exit' will report its outcome.
  if (child.pid === undefined) spawnFailed(error);
});

child.on('exit', (code, signal) => {
  for (const name of signals) process.removeListener(name, forward);
  if (!signal) {
    process.exitCode = code ?? 1;
    return;
  }
  // Die by the same signal so the parent sees the true termination status.
  // The timer covers signals Node ignores (for example SIGPIPE).
  setTimeout(() => process.exit(128 + (osConstants.signals[signal] ?? 0)), 200);
  try {
    process.kill(process.pid, signal);
  } catch {}
});
