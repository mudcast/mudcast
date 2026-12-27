// Verify dist/cli: checksums, tarball contents, and an offline global install
// into a throwaway prefix with no Go on PATH. Run after build-cli.mjs:
//   node --test scripts/build-cli-install-check.mjs
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, dirname, join } from 'node:path';
import { after, before, test } from 'node:test';
import { gunzipSync } from 'node:zlib';
import { binaryName, cliVersion, NOTICES, npmCli, npmEnv, out, sha256, TARGETS } from './build-cli-lib.mjs';

const windows = process.platform === 'win32';
const version = cliVersion();
const tarball = join(out, `mudcast-${version}.tgz`);
let scratch;
let env;
let prefix;

function tarEntries(file) {
  const data = gunzipSync(readFileSync(file));
  const entries = new Map();
  const text = (from, length) => data.toString('utf8', from, from + length).replace(/\0[\s\S]*$/, '');
  for (let at = 0; at + 512 <= data.length && data[at] !== 0; ) {
    const size = parseInt(text(at + 124, 12).trim(), 8);
    entries.set(text(at, 100), {
      mode: parseInt(text(at + 100, 8).trim(), 8),
      body: data.subarray(at + 512, at + 512 + size),
    });
    at += 512 + Math.ceil(size / 512) * 512;
  }
  return entries;
}

// Identify a binary's OS and CPU from its header.
function platformOf(bytes) {
  if (bytes.readUInt32BE(0) === 0x7f454c46) {
    return `linux-${{ 62: 'x64', 183: 'arm64' }[bytes.readUInt16LE(18)]}`;
  }
  if (bytes.readUInt32LE(0) === 0xfeedfacf) {
    return `darwin-${{ 0x01000007: 'x64', 0x0100000c: 'arm64' }[bytes.readUInt32LE(4)]}`;
  }
  if (bytes.toString('latin1', 0, 2) === 'MZ') {
    const machine = bytes.readUInt16LE(bytes.readUInt32LE(0x3c) + 4);
    return `win32-${{ 0x8664: 'x64', 0xaa64: 'arm64' }[machine]}`;
  }
  return 'unknown';
}

// The installed command, run the way a user's shell would find it.
function mudcast(args) {
  const options = { env, cwd: scratch, encoding: 'utf8', timeout: 30_000 };
  if (!windows) return spawnSync(join(prefix, 'bin', 'mudcast'), args, options);
  return spawnSync(process.execPath, [installedLauncher(), ...args], options);
}

const installedLauncher = () =>
  join(prefix, ...(windows ? [] : ['lib']), 'node_modules', 'mudcast', 'bin', 'mudcast.mjs');

before(() => {
  assert.ok(existsSync(tarball), `${tarball} missing: run node scripts/build-cli.mjs first`);
  scratch = mkdtempSync(join(tmpdir(), 'mudcast-install-'));
  prefix = join(scratch, 'prefix');
  const home = join(scratch, 'home');
  const tmp = join(scratch, 'tmp');
  const tools = join(scratch, 'tools');
  for (const dir of [prefix, home, tmp, tools]) mkdirSync(dir);

  // PATH holds node only, so nothing else (in particular Go) can be picked up.
  let path = [tools];
  if (windows) {
    path = [dirname(process.execPath), join(process.env.SystemRoot, 'System32')];
  } else {
    symlinkSync(process.execPath, join(tools, 'node'));
  }
  for (const dir of path) {
    assert.ok(!existsSync(join(dir, windows ? 'go.exe' : 'go')), `Go is visible in ${dir}`);
  }

  const base = windows
    ? Object.fromEntries(['SystemRoot', 'ComSpec', 'PATHEXT'].map((key) => [key, process.env[key]]))
    : {};
  env = {
    ...npmEnv(scratch, base),
    PATH: path.join(delimiter),
    HOME: home,
    USERPROFILE: home,
    APPDATA: home,
    LOCALAPPDATA: home,
    TMPDIR: tmp,
    TEMP: tmp,
    TMP: tmp,
    npm_config_prefix: prefix,
  };

  // Install a copy outside the repository so nothing resolves back into it.
  const copy = join(scratch, `mudcast-${version}.tgz`);
  copyFileSync(tarball, copy);
  const install = spawnSync(process.execPath, [npmCli(), 'install', '--global', copy], {
    env,
    cwd: scratch,
    encoding: 'utf8',
    timeout: 120_000,
  });
  assert.equal(install.status, 0, `${install.stdout}${install.stderr}`);
});

after(() => {
  if (scratch) rmSync(scratch, { recursive: true, force: true });
});

test('SHA256SUMS matches every release artifact', () => {
  const lines = readFileSync(join(out, 'SHA256SUMS'), 'utf8').trim().split('\n');
  assert.deepEqual(
    lines.map((line) => line.split('  ')[1]),
    [
      ...TARGETS.map((t) => `release/${binaryName(t)}`),
      'release/LICENSE',
      `release/${NOTICES}`,
      `mudcast-${version}.tgz`,
    ],
  );
  for (const line of lines) {
    const [sum, name] = line.split('  ');
    assert.equal(sha256(join(out, name)), sum, name);
  }
});

test('tarball is self-contained, script-free and has every native target', () => {
  const entries = tarEntries(tarball);
  const manifest = JSON.parse(entries.get('package/package.json').body.toString('utf8'));
  assert.equal(manifest.version, version);
  for (const key of ['scripts', 'dependencies', 'optionalDependencies', 'peerDependencies']) {
    assert.equal(manifest[key], undefined, key);
  }
  assert.ok(!entries.has('package/binding.gyp'));
  const embedded = entries.get('package/SHA256SUMS').body.toString('utf8');
  for (const target of TARGETS) {
    const name = `native/${binaryName(target)}`;
    const entry = entries.get(`package/${name}`);
    assert.ok(entry, `missing ${name}`);
    assert.equal(platformOf(entry.body), target.node, name);
    if (target.goos !== 'windows') assert.equal(entry.mode & 0o111, 0o111, `${name} not executable`);
    const release = join(out, 'release', binaryName(target));
    assert.ok(entry.body.equals(readFileSync(release)), `${name} differs from release binary`);
    assert.ok(embedded.includes(`${sha256(release)}  ${name}\n`), `embedded checksum for ${name}`);
  }
});

test('tarball and standalone binaries carry the license notices', () => {
  const entries = tarEntries(tarball);
  for (const name of ['LICENSE', NOTICES]) {
    const packed = entries.get(`package/${name}`);
    assert.ok(packed, `tarball is missing ${name}`);
    assert.ok(packed.body.equals(readFileSync(join(out, 'release', name))), `${name} differs from release copy`);
  }
  const notices = entries.get(`package/${NOTICES}`).body.toString('utf8');
  assert.match(notices, /^Go standard library and runtime \(go[^)]+\)$/m);
  assert.match(notices, /^github\.com\/coder\/websocket v\S+$/m);
});

test('installed command runs and preserves arguments and exit codes', () => {
  if (windows) assert.ok(existsSync(join(prefix, 'mudcast.cmd')), 'command shim missing');
  const reported = mudcast(['version']);
  assert.equal(reported.status, 0, reported.stderr);
  assert.equal(reported.stdout, `mudcast ${version}\n`);

  const unknown = mudcast(['a b "c" $HOME;*']);
  assert.equal(unknown.status, 2);
  assert.ok(unknown.stderr.includes('unknown subcommand "a b \\"c\\" $HOME;*"'), unknown.stderr);
});

test('SIGINT and SIGTERM sent to the launcher shut the proxy down cleanly', { skip: windows }, async () => {
  for (const signal of ['SIGINT', 'SIGTERM']) {
    // Loopback only: nothing connects, so neither address is ever dialled.
    const args = ['proxy', '--listen', '127.0.0.1:0', '--hub', 'http://127.0.0.1:9', '127.0.0.1:9'];
    const child = spawn(join(prefix, 'bin', 'mudcast'), args, { env, cwd: scratch, timeout: 30_000 });
    let output = '';
    let sent = false;
    child.stderr.on('data', (chunk) => (output += chunk));
    child.stdout.on('data', (chunk) => {
      output += chunk;
      // The second line is printed immediately before signal handling starts.
      if (!sent && output.includes('##help')) {
        sent = true;
        setTimeout(() => child.kill(signal), 250);
      }
    });
    const outcome = await new Promise((resolve) => child.on('close', (code, sig) => resolve([code, sig])));
    // Without this, the spawn timeout's own SIGTERM would also end cleanly and pass.
    assert.ok(sent, `${signal}: proxy never became ready: ${output}`);
    assert.deepEqual(outcome, [0, null], `${signal}: ${output}`);
  }
});
