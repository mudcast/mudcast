// Launcher behaviour against a synthetic "native binary" (a Node script).
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, describe, test } from 'node:test';
import { fileURLToPath } from 'node:url';

const source = join(dirname(fileURLToPath(import.meta.url)), '..', 'bin', 'mudcast.mjs');
const roots = [];
after(() => roots.forEach((root) => rmSync(root, { recursive: true, force: true })));

function fixture(body, mode = 0o755) {
  const root = mkdtempSync(join(tmpdir(), 'mudcast-launcher-'));
  roots.push(root);
  mkdirSync(join(root, 'bin'));
  mkdirSync(join(root, 'native'));
  const launcher = join(root, 'bin', 'mudcast.mjs');
  copyFileSync(source, launcher);
  if (body !== null) {
    const binary = join(root, 'native', `mudcast-${process.platform}-${process.arch}`);
    writeFileSync(binary, `#!${process.execPath}\n${body}\n`);
    chmodSync(binary, mode);
  }
  return launcher;
}

const run = (launcher, args = [], options = {}) =>
  spawnSync(process.execPath, [launcher, ...args], { encoding: 'utf8', timeout: 10_000, ...options });

describe('launcher', { skip: process.platform === 'win32' && 'needs shebang fixtures' }, () => {
  test('preserves arguments, stdin and exit code', () => {
    const launcher = fixture(`
      const input = require('fs').readFileSync(0, 'utf8');
      process.stdout.write(JSON.stringify({ args: process.argv.slice(2), input }));
      process.exitCode = 7;`);
    const args = ['a b', '', '"q"', "'s'", '$HOME', '*', '; echo no', '--', '-h', 'ünï'];
    const result = run(launcher, args, { input: 'typed' });
    assert.equal(result.status, 7, result.stderr);
    assert.deepEqual(JSON.parse(result.stdout), { args, input: 'typed' });
  });

  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP', 'SIGKILL']) {
    test(`child killed by ${signal} kills the launcher the same way`, () => {
      const result = run(fixture(`process.kill(process.pid, '${signal}'); setTimeout(() => {}, 5000);`));
      assert.equal(result.signal, signal, result.stderr);
    });
  }

  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP', 'SIGQUIT']) {
    test(`forwards ${signal} to the child and keeps its exit code`, async () => {
      const launcher = fixture(`
        process.on('${signal}', () => process.exit(42));
        setInterval(() => {}, 1000);
        process.stdout.write('ready\\n');`);
      const child = spawn(process.execPath, [launcher], { stdio: ['ignore', 'pipe', 'inherit'], timeout: 10_000 });
      child.stdout.once('data', () => child.kill(signal));
      const outcome = await new Promise((resolve) => child.on('exit', (code, sig) => resolve([code, sig])));
      assert.deepEqual(outcome, [42, null]);
    });
  }

  test('restores a lost executable bit', () => {
    const result = run(fixture('process.exitCode = 3;', 0o644));
    assert.equal(result.status, 3, result.stderr);
  });

  test('reports a missing binary', () => {
    const result = run(fixture(null));
    assert.equal(result.status, 127);
    assert.match(result.stderr, /native binary missing/);
  });
});
