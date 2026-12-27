// Packaging pipeline regression test with a synthetic `go`, so it needs no
// toolchain. It runs in a temporary copy and never touches the real dist/.
// It does not prove that the CLI compiles: build-cli.mjs with real Go does.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { chmodSync, cpSync, existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, join } from 'node:path';
import { after, before, test } from 'node:test';
import { cliVersion, repo } from './build-cli-lib.mjs';

const skip = process.platform === 'win32' && 'packaging is Unix only';
let root;
let env;

// Writes a minimal executable header for the requested target. Unless
// FAKE_HEADERS_ONLY is set, the host target is a runnable stand-in instead.
const fakeGo = `#!${process.execPath}
const { writeFileSync } = require('fs');
const { join } = require('path');
const { GOOS, GOARCH, CGO_ENABLED, FAKE_HEADERS_ONLY } = process.env;
if (CGO_ENABLED !== '0') process.exit(1);
// The fake toolchain and its one outside module live next to this script.
if (process.argv[2] === 'env') {
  process.stdout.write(join(__dirname, 'goroot') + '\\ngo0.0-fake\\n');
  process.exit(0);
}
if (process.argv[2] === 'list') {
  process.stdout.write('\\ngithub.com/coder/websocket\\tv0.0.0-fake\\t' + join(__dirname, 'websocket') + '\\n');
  process.stdout.write('github.com/mudcast/mudcast/sdk/go\\tv0.0.0\\t/nonexistent\\n');
  process.exit(0);
}
const out = process.argv[process.argv.indexOf('-o') + 1];
const os = GOOS === 'windows' ? 'win32' : GOOS;
const arch = GOARCH === 'amd64' ? 'x64' : GOARCH;
const b = Buffer.alloc(128);
if (!FAKE_HEADERS_ONLY && os === process.platform && arch === process.arch) {
  writeFileSync(out, ${JSON.stringify(`#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] === 'version') process.stdout.write('mudcast VERSION\\n');
else if (args[0] === 'proxy') {
  for (const s of ['SIGINT', 'SIGTERM']) process.on(s, () => process.exit(0));
  setInterval(() => {}, 1000);
  process.stdout.write('##help\\n');
} else {
  process.stderr.write('unknown subcommand ' + JSON.stringify(args[0]) + '\\n');
  process.exitCode = 2;
}
`)}.replace('VERSION', ${JSON.stringify(cliVersion())}));
} else {
  if (os === 'linux') {
    b.writeUInt32BE(0x7f454c46, 0);
    b.writeUInt16LE(arch === 'x64' ? 62 : 183, 18);
  } else if (os === 'darwin') {
    b.writeUInt32LE(0xfeedfacf, 0);
    b.writeUInt32LE(arch === 'x64' ? 0x01000007 : 0x0100000c, 4);
  } else {
    b.write('MZ');
    b.writeUInt32LE(64, 0x3c);
    b.writeUInt16LE(arch === 'x64' ? 0x8664 : 0xaa64, 68);
  }
  writeFileSync(out, b);
}
`;

before(() => {
  if (skip) return;
  root = mkdtempSync(join(tmpdir(), 'mudcast-build-test-'));
  for (const path of [
    'LICENSE',
    'cmd/mudcast/main.go',
    'packages/cli',
    'scripts/build-cli.mjs',
    'scripts/build-cli-lib.mjs',
    'scripts/build-cli-install-check.mjs',
  ]) {
    cpSync(join(repo, path), join(root, path), { recursive: true });
  }
  for (const dir of ['goroot', 'websocket']) {
    mkdirSync(join(root, 'fake', dir), { recursive: true });
    writeFileSync(join(root, 'fake', dir, 'LICENSE.txt'), `synthetic ${dir} license\n`);
  }
  writeFileSync(join(root, 'fake', 'go'), fakeGo);
  chmodSync(join(root, 'fake', 'go'), 0o755);
  env = { ...process.env, PATH: `${join(root, 'fake')}${delimiter}${process.env.PATH}` };
  delete env.NODE_TEST_CONTEXT;
});

after(() => {
  if (root) rmSync(root, { recursive: true, force: true });
});

const spawnNode = (args, extra = {}) =>
  spawnSync(process.execPath, args, {
    cwd: root,
    env: { ...env, ...extra },
    encoding: 'utf8',
    timeout: 180_000,
  });

function node(args, extra = {}) {
  const result = spawnNode(args, extra);
  // A timeout or signal leaves status null, so report those too.
  const why = `status ${result.status}, signal ${result.signal}, ${result.error?.message ?? 'no spawn error'}`;
  assert.equal(result.status, 0, `${args.join(' ')} (${why})\n${result.stdout}${result.stderr}`);
  return result.stdout;
}

const check = (pattern, expected) => {
  const output = node([
    '--test',
    '--test-reporter=tap',
    `--test-name-pattern=${pattern}`,
    'scripts/build-cli-install-check.mjs',
  ]);
  // Guard against a pattern that silently matches nothing.
  assert.match(output, new RegExp(`^# pass ${expected}$`, 'm'), output);
};

test('packs six targets with checksums and executable modes', { skip }, () => {
  node(['scripts/build-cli.mjs'], { FAKE_HEADERS_ONLY: '1' });
  check('SHA256SUMS|tarball', 3);
});

test('offline global install runs the host binary without Go', { skip }, () => {
  node(['scripts/build-cli.mjs']);
  check('SHA256SUMS|installed command|launcher shut', 3);
});

test('a dependency without a license fails the build and leaves no package', { skip }, () => {
  rmSync(join(root, 'fake', 'websocket', 'LICENSE.txt'));
  const result = spawnNode(['scripts/build-cli.mjs'], { FAKE_HEADERS_ONLY: '1' });
  assert.equal(result.status, 1, `${result.stdout}${result.stderr}`);
  assert.match(result.stderr, /no license file for github\.com\/coder\/websocket/);
  assert.ok(!existsSync(join(root, 'dist', 'cli')));
});
