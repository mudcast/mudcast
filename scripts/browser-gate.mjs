#!/usr/bin/env node
// Runs node --test over the given files (default: the player browser suite)
// and, when REQUIRE_BROWSER=1, fails if any test was skipped. Browser tests
// self-skip when no Chrome/Chromium is found, which is fine on a developer
// machine but must not pass silently in CI (see docs/RELEASE.md: "check the
// skip count before calling a release tested").
//
//   node scripts/browser-gate.mjs [test-file ...]
//   REQUIRE_BROWSER=1 node scripts/browser-gate.mjs [test-file ...]

import { spawnSync } from 'node:child_process';
import { resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

export const DEFAULT_FILES = ['packages/player/browser.test.mjs'];

/**
 * Counts from node --test TAP output, e.g. `# pass 8`. Missing lines are 0.
 * `skipMarkers` counts `# SKIP` lines: a fully skipped suite (as in
 * browser.test.mjs when no Chrome exists) reports `# tests 0` and
 * `# skipped 0`, with the skip visible only in those markers.
 */
export function tapCounts(text) {
  const counts = { tests: 0, pass: 0, fail: 0, skipped: 0, skipMarkers: 0 };
  for (const key of ['tests', 'pass', 'fail', 'skipped']) {
    const m = String(text).match(new RegExp(`^# ${key} (\\d+)$`, 'm'));
    if (m) counts[key] = Number(m[1]);
  }
  counts.skipMarkers = (String(text).match(/# SKIP\b/g) ?? []).length;
  return counts;
}

/** Failure reason for a finished run, or null when the run may pass. */
export function gateFailure(counts, { requireBrowser = false } = {}) {
  const skipped = counts.skipped + (counts.skipMarkers ?? 0);
  if (counts.tests === 0 && skipped === 0) return 'no tests ran (wrong file path?)';
  if (requireBrowser && skipped > 0) {
    return `${skipped} test/suite(s) skipped with REQUIRE_BROWSER=1: install a browser (CI installs headless Chromium) or unset REQUIRE_BROWSER`;
  }
  return null;
}

export function main(argv = process.argv.slice(2), env = process.env) {
  const files = argv.length ? argv : DEFAULT_FILES;
  const repo = resolve(fileURLToPath(new URL('..', import.meta.url)));
  // A gate launched from inside another node --test run inherits
  // NODE_TEST_CONTEXT, which makes the inner runner refuse to run ("called
  // recursively within a test file"). Strip it so nesting works.
  const childEnv = { ...env };
  delete childEnv.NODE_TEST_CONTEXT;
  const r = spawnSync(process.execPath, ['--test', '--test-reporter=tap', ...files], {
    cwd: repo,
    encoding: 'utf8',
    timeout: 600000,
    env: childEnv,
  });
  if (r.stdout) process.stdout.write(r.stdout);
  if (r.stderr) process.stderr.write(r.stderr);
  if (r.error) {
    console.error(`browser-gate: could not run tests: ${r.error.message}`);
    return 1;
  }
  const requireBrowser = env.REQUIRE_BROWSER === '1';
  const counts = tapCounts(r.stdout ?? '');
  const failure = gateFailure(counts, { requireBrowser });
  if (failure) console.error(`browser-gate: ${failure}`);
  else if (!requireBrowser && counts.skipped + counts.skipMarkers > 0) {
    console.error(`browser-gate: warning: ${counts.skipped + counts.skipMarkers} test/suite(s) skipped (no browser found); set REQUIRE_BROWSER=1 to forbid this`);
  }
  return r.status === 0 && !failure ? 0 : 1;
}

const isMain = process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href;
if (isMain) process.exit(main());
