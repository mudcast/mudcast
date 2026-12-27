// Run with: node --test scripts/browser-gate.test.mjs  (synthetic files only, offline)
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { gateFailure, tapCounts } from './browser-gate.mjs';

const gate = resolve(fileURLToPath(new URL('.', import.meta.url)), 'browser-gate.mjs');

test('tapCounts reads the summary lines node --test prints', () => {
  const tap = ['TAP version 13', 'ok 1 - a', '# tests 8', '# suites 2', '# pass 8', '# fail 0', '# skipped 0'].join('\n');
  assert.deepEqual(tapCounts(tap), { tests: 8, pass: 8, fail: 0, skipped: 0, skipMarkers: 0 });
  // A fully skipped suite reports tests 0 / skipped 0; only `# SKIP` shows.
  assert.deepEqual(tapCounts('ok 1 - s # SKIP no browser\n# tests 0\n# skipped 0'), { tests: 0, pass: 0, fail: 0, skipped: 0, skipMarkers: 1 });
  assert.deepEqual(tapCounts('no summary here'), { tests: 0, pass: 0, fail: 0, skipped: 0, skipMarkers: 0 });
});

test('REQUIRE_BROWSER turns a skip into a gate failure, never the reverse', () => {
  const skipped = { tests: 8, pass: 0, fail: 0, skipped: 8, skipMarkers: 0 };
  assert.match(gateFailure(skipped, { requireBrowser: true }), /REQUIRE_BROWSER=1/);
  assert.equal(gateFailure(skipped, { requireBrowser: false }), null);
  assert.equal(gateFailure({ tests: 8, pass: 8, fail: 0, skipped: 0, skipMarkers: 0 }, { requireBrowser: true }), null);
  assert.match(gateFailure({ tests: 0, pass: 0, fail: 0, skipped: 0, skipMarkers: 0 }), /no tests ran/);
  const suiteSkipped = { tests: 0, pass: 0, fail: 0, skipped: 0, skipMarkers: 2 };
  assert.match(gateFailure(suiteSkipped, { requireBrowser: true }), /REQUIRE_BROWSER=1/);
  assert.equal(gateFailure(suiteSkipped, { requireBrowser: false }), null);
});

test('gate exits 0 for a passing synthetic suite and 1 for a skipped one when required', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'mc-gate-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const passing = join(dir, 'passing.test.mjs');
  const skipping = join(dir, 'skipping.test.mjs');
  writeFileSync(passing, "import { test } from 'node:test';\ntest('ok', () => {});\n");
  writeFileSync(skipping, "import { describe, it } from 'node:test';\ndescribe('s', { skip: 'no browser' }, () => it('x', () => {}));\n");
  const run = (file, requireBrowser) =>
    spawnSync(process.execPath, [gate, file], {
      encoding: 'utf8',
      timeout: 120000,
      env: { ...process.env, REQUIRE_BROWSER: requireBrowser ? '1' : '0' },
    });
  assert.equal(run(passing, true).status, 0);
  // Skips are tolerated locally, forbidden when REQUIRE_BROWSER=1.
  assert.equal(run(skipping, false).status, 0);
  const required = run(skipping, true);
  assert.equal(required.status, 1);
  assert.match(required.stderr, /REQUIRE_BROWSER=1/);
  assert.equal(run(join(dir, 'missing.test.mjs'), false).status, 1);
});
