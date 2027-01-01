// Run with: node --test scripts/stage-downloads.test.mjs  (synthetic files only, offline)
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { DIRECT, NOTICES, stageDownloads, verifyInstall, verifySums } from './stage-downloads.mjs';

function fixture(t, cli = { 'mudcast-linux-amd64': 'bin', 'mudcast-cli-0.0.0.tgz': 'tgz' }) {
  const repo = mkdtempSync(join(tmpdir(), 'mc-dl-'));
  t.after(() => rmSync(repo, { recursive: true, force: true }));
  const put = (p, body) => {
    mkdirSync(dirname(join(repo, p)), { recursive: true });
    writeFileSync(join(repo, p), body);
  };
  put('dist/web/index.html', 'app');
  for (const [name, body] of Object.entries(cli)) put(`dist/cli/${name}`, body);
  for (const source of Object.values(DIRECT)) put(source, source);
  put('packages/client/package.json', JSON.stringify({ name: '@mudcast/client', version: '0.0.0', private: true }));
  return { repo, put, out: join(repo, 'dist/web/downloads') };
}
const run = (repo) => stageDownloads({ repo, log: () => {} });

test('stages native, npm, client SDK, license and integration files with checksums', (t) => {
  const { repo, out } = fixture(t);
  run(repo);
  assert.deepEqual(verifySums(out).sort(), [
    'LICENSE.txt', 'index.html', 'mudcast-cli-0.0.0.tgz', 'mudcast-client-0.0.0.tgz', 'mudcast-linux-amd64',
    'mudcast.mpackage', 'mudcast.tin',
  ]);
  const html = readFileSync(join(out, 'index.html'), 'utf8');
  const names = ['mudcast-linux-amd64', 'mudcast-cli-0.0.0.tgz', 'mudcast-client-0.0.0.tgz', ...Object.keys(DIRECT)];
  for (const name of names) assert.ok(html.includes(`href="./${name}"`), name);
  // Players global-install only the CLI tarball (exact staged name); the SDK
  // tarball installs locally in a development project.
  assert.ok(html.includes('npm install -g --offline ./mudcast-cli-0.0.0.tgz'), 'exact global CLI command');
  assert.ok(html.includes('npm install --offline ./mudcast-client-0.0.0.tgz'), 'exact local SDK command');
  for (const line of html.split('\n')) {
    if (line.includes('npm install -g')) assert.ok(!line.includes('mudcast-client-'), line);
  }
  assert.ok(!html.includes('FILE.tgz') && !html.includes('<cli-tarball>'), 'no placeholder file names');
  assert.ok(!html.includes('naming every file'), 'no install-every-tarball guidance');
  assert.match(html, /Native command line[\s\S]*?no Node\.js/);
  // Accessible document structure: language, head/body, title, zoomable viewport.
  assert.ok(html.includes('<html lang="en">'));
  assert.ok(html.includes('<head>') && html.includes('<body>') && html.includes('<title>MUDcast downloads</title>'));
  assert.ok(!/maximum-scale|user-scalable\s*=\s*no/.test(html));
});

test('offline install verifies standalone CLI-global and SDK-local routes, rejects missing deps', (t) => {
  for (const [dependencies, ok] of [[{}, true], [{ 'mc-synthetic-absent': '1.0.0' }, false]]) {
    const { repo, put, out } = fixture(t, { 'mudcast-linux-amd64': 'bin' });
    put('pkg/package.json', JSON.stringify({ name: 'mc-synthetic', version: '1.0.0', dependencies }));
    const packed = spawnSync(
      'npm',
      ['pack', '--offline', '--cache', join(repo, 'cache'), '--pack-destination', join(repo, 'dist/cli')],
      { cwd: join(repo, 'pkg'), encoding: 'utf8' },
    );
    assert.equal(packed.status, 0, packed.stderr);
    run(repo);
    if (ok) verifyInstall(out);
    else assert.throws(() => verifyInstall(out), /offline npm install failed/);
  }
});

test('verification detects tampered and unlisted files', (t) => {
  const { repo, out } = fixture(t);
  run(repo);
  writeFileSync(join(out, 'extra'), 'x');
  assert.throws(() => verifySums(out), /missing from SHA256SUMS/);
  rmSync(join(out, 'extra'));
  writeFileSync(join(out, 'mudcast.tin'), 'changed');
  assert.throws(() => verifySums(out), /checksum mismatch: mudcast\.tin/);
});

test('incomplete or unsafe input fails and leaves nothing staged', (t) => {
  assert.throws(() => run(fixture(t, { 'mudcast-linux-amd64': 'bin' }).repo), /no npm tarballs/);
  assert.throws(() => run(fixture(t, { 'a.tgz': 'x' }).repo), /no native artifacts/);
  assert.throws(() => run(fixture(t, { 'mudcast.tin': 'x', 'a.tgz': 'x' }).repo), /reserved names/);

  const linked = fixture(t);
  symlinkSync(join(linked.repo, 'dist/web/index.html'), join(linked.repo, 'dist/cli/link'));
  assert.throws(() => run(linked.repo), /not a regular file/);

  const stale = fixture(t);
  run(stale.repo);
  stale.put('dist/cli/SHA256SUMS', `${'0'.repeat(64)}  mudcast-linux-amd64\n`);
  assert.throws(() => run(stale.repo), /checksum mismatch/);
  assert.ok(!existsSync(stale.out));
});

test('third-party notices are staged; license files are not offered as binaries', (t) => {
  const { repo, put, out } = fixture(t, { 'mudcast-linux-amd64': 'bin', 'a.tgz': 'x', LICENSE: 'l' });
  put('go.mod', 'module synthetic\n');
  const { native } = stageDownloads({ repo, log: () => {}, notices: () => 'synthetic notice' });
  assert.deepEqual(native, ['mudcast-linux-amd64']);
  assert.ok(verifySums(out).includes(NOTICES));
  assert.ok(readFileSync(join(out, 'index.html'), 'utf8').includes(`href="./${NOTICES}"`));
});

test('missing client SDK fails; a client tarball from dist/cli is not repacked', (t) => {
  const missing = fixture(t);
  rmSync(join(missing.repo, 'packages'), { recursive: true });
  assert.throws(() => run(missing.repo), /client SDK missing/);
  missing.put('dist/cli/mudcast-client-9.9.9.tgz', 'x');
  assert.deepEqual(run(missing.repo).npm, ['mudcast-cli-0.0.0.tgz', 'mudcast-client-9.9.9.tgz']);
});

test('a client SDK tarball alone is not staged as the player CLI download', (t) => {
  const { repo, out } = fixture(t, { 'mudcast-linux-amd64': 'bin', 'mudcast-client-0.2.0.tgz': 'x' });
  assert.throws(() => run(repo), /no CLI npm tarball/);
  assert.ok(!existsSync(out));
});

test('verifyInstall refuses a downloads dir missing either tarball kind', (t) => {
  const sumsFor = (dir, name) => {
    writeFileSync(join(dir, name), 'x');
    const hash = createHash('sha256').update('x').digest('hex');
    writeFileSync(join(dir, 'SHA256SUMS'), `${hash}  ${name}\n`);
  };
  const sdkOnly = mkdtempSync(join(tmpdir(), 'mc-dl-sdk-'));
  t.after(() => rmSync(sdkOnly, { recursive: true, force: true }));
  sumsFor(sdkOnly, 'mudcast-client-0.0.0.tgz');
  assert.throws(() => verifyInstall(sdkOnly), /no CLI npm tarball/);
  const cliOnly = mkdtempSync(join(tmpdir(), 'mc-dl-cli-'));
  t.after(() => rmSync(cliOnly, { recursive: true, force: true }));
  sumsFor(cliOnly, 'mudcast-cli-0.0.0.tgz');
  assert.throws(() => verifyInstall(cliOnly), /no client SDK tarball/);
});

test('setup guides name the files that are really staged', () => {
  const read = (p) => readFileSync(new URL(`../${p}`, import.meta.url), 'utf8');
  const guide = read('apps/docs/src/content/docs/guides/setup.md');
  const { version } = JSON.parse(read('packages/client/package.json'));
  for (const name of [...Object.keys(DIRECT), NOTICES, 'SHA256SUMS', `mudcast-client-${version}.tgz`]) {
    assert.ok(guide.includes(name), name);
  }
  assert.ok(guide.includes('](/downloads/)'));
  assert.ok(read('apps/docs/src/content/docs/guides/custom-client.md').includes('](/downloads/)'));
});

test('guides show exact global-CLI and local-SDK installs, never a global SDK', () => {
  const read = (p) => readFileSync(new URL(`../${p}`, import.meta.url), 'utf8');
  const { version: clientVersion } = JSON.parse(read('packages/client/package.json'));
  const cliVersion = read('cmd/mudcast/main.go').match(/^const version = "([^"]+)"$/m)[1];
  const cliTgz = `mudcast-${cliVersion}.tgz`;
  const clientTgz = `mudcast-client-${clientVersion}.tgz`;
  const noGlobalSdk = (label, text) => {
    for (const line of text.split('\n')) {
      if (line.includes('npm install -g')) assert.ok(!line.includes(clientTgz), `${label}: ${line}`);
    }
    assert.ok(!text.includes('Download every `.tgz`'), label);
    assert.ok(!text.includes('<cli-tarball>') && !text.includes('FILE.tgz'), `${label}: placeholder`);
  };

  const setup = read('apps/docs/src/content/docs/guides/setup.md');
  assert.ok(setup.includes(`npm install -g --offline ./${cliTgz}`), 'setup exact global CLI command');
  assert.ok(setup.includes(`npm install --offline ./${clientTgz}`), 'setup exact local SDK command');
  assert.ok(setup.includes('Needs no Go and no Node.js'), 'setup native route needs neither');
  assert.ok(setup.includes(cliTgz), 'setup names the CLI tarball');
  noGlobalSdk('setup.md', setup);

  const custom = read('apps/docs/src/content/docs/guides/custom-client.md');
  assert.ok(custom.includes(`npm install --offline ./${clientTgz}`), 'custom-client exact local SDK command');
  assert.ok(custom.includes('<head>') && custom.includes('<body>'), 'custom viewer snippet has head/body');
  noGlobalSdk('custom-client.md', custom);

  const release = read('docs/RELEASE.md');
  assert.ok(release.includes(`npm install -g --offline ./${cliTgz}`), 'RELEASE exact global CLI command');
  assert.ok(release.includes(`npm install --offline ./${clientTgz}`), 'RELEASE exact local SDK command');
  assert.ok(release.includes('no Node.js either'), 'RELEASE native route needs no Node');
  noGlobalSdk('RELEASE.md', release);
});

test('native downloads prioritize common systems with platform labels, keeping raw filenames', (t) => {
  const { repo, out } = fixture(t, {
    'mudcast-linux-x64': 'b', 'mudcast-darwin-x64': 'b', 'mudcast-win32-x64.exe': 'b',
    'mudcast-darwin-arm64': 'b', 'mudcast-linux-arm64': 'b', 'mudcast-win32-arm64.exe': 'b',
    'mudcast-cli-0.0.0.tgz': 't',
  });
  run(repo);
  const html = readFileSync(join(out, 'index.html'), 'utf8');
  const order = ['mudcast-darwin-arm64', 'mudcast-win32-x64.exe', 'mudcast-linux-x64',
    'mudcast-darwin-x64', 'mudcast-linux-arm64', 'mudcast-win32-arm64.exe'];
  const at = order.map((n) => html.indexOf(`href="./${n}"`));
  for (const [i, n] of order.entries()) {
    assert.ok(at[i] >= 0, n);
    assert.ok(html.includes(`>${n}<`), `raw filename as link text: ${n}`);
    if (i) assert.ok(at[i] > at[i - 1], `priority order: ${order[i - 1]} before ${n}`);
  }
  for (const label of ['macOS (Apple silicon, ARM64)', 'Windows (64-bit Intel/AMD)', 'Linux (64-bit Intel/AMD)', 'Linux (ARM64)']) {
    assert.ok(html.includes(label), label);
  }
});

test('downloads page carries hub theme tokens, favicon, and checksum link', (t) => {
  const { repo, out } = fixture(t);
  run(repo);
  const html = readFileSync(join(out, 'index.html'), 'utf8');
  assert.ok(html.includes('--link:#65afff'), 'dark link color token');
  assert.ok(html.includes('--link:#1d4ed8'), 'light link color token');
  assert.ok(html.includes('@media (prefers-color-scheme:light)'), 'light scheme support');
  assert.ok(html.includes('@media (prefers-contrast:more)'), 'high-contrast support');
  assert.ok(html.includes('rel="icon"'), 'inline favicon, no /favicon.ico request');
  assert.ok(html.includes('href="./SHA256SUMS"'), 'checksum link kept');
  assert.ok(!html.includes('border-inline-start'), 'no one-sided accent bar');
});
