// Cross-compile the mudcast CLI and pack it into one npm tarball.
//   dist/cli/release/          standalone binaries and license notices
//   dist/cli/mudcast-*.tgz     self-contained npm package
//   dist/cli/SHA256SUMS        checksums of all of these
import { execFileSync } from 'node:child_process';
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  binaryName,
  cliVersion,
  goEnv,
  NOTICES,
  npmCli,
  npmEnv,
  out,
  repo,
  sha256,
  TARGETS,
  thirdPartyNotices,
} from './build-cli-lib.mjs';

if (process.platform === 'win32') {
  throw new Error('package on Linux or macOS: Windows would drop the executable bit from the tarball');
}

const version = cliVersion();
const release = join(out, 'release');
const stage = join(out, 'package');
const source = join(repo, 'packages', 'cli');

rmSync(out, { recursive: true, force: true });
// First, so a missing license stops the build before any artifact exists.
const notices = thirdPartyNotices();
for (const dir of [release, join(stage, 'bin'), join(stage, 'native')]) mkdirSync(dir, { recursive: true });

for (const target of TARGETS) {
  const file = join(release, binaryName(target));
  console.log(`building ${binaryName(target)}`);
  execFileSync(
    'go',
    ['build', '-trimpath', '-buildvcs=false', '-ldflags=-s -w -buildid=', '-o', file, './cmd/mudcast'],
    { cwd: repo, stdio: 'inherit', env: goEnv(target) },
  );
  const staged = join(stage, 'native', binaryName(target));
  copyFileSync(file, staged);
  chmodSync(file, 0o755);
  chmodSync(staged, 0o755);
}

copyFileSync(join(source, 'bin', 'mudcast.mjs'), join(stage, 'bin', 'mudcast.mjs'));
chmodSync(join(stage, 'bin', 'mudcast.mjs'), 0o755);
copyFileSync(join(source, 'README.md'), join(stage, 'README.md'));
// The standalone binaries and the package each travel with both license files.
for (const dir of [release, stage]) {
  copyFileSync(join(repo, 'LICENSE'), join(dir, 'LICENSE'));
  writeFileSync(join(dir, NOTICES), notices);
}
const manifest = JSON.parse(readFileSync(join(source, 'package.json'), 'utf8'));
writeFileSync(join(stage, 'package.json'), `${JSON.stringify({ ...manifest, version }, null, 2)}\n`);

const sums = (entries) => entries.map(([path, name]) => `${sha256(path)}  ${name}\n`).join('');
writeFileSync(
  join(stage, 'SHA256SUMS'),
  sums(TARGETS.map((t) => [join(stage, 'native', binaryName(t)), `native/${binaryName(t)}`])),
);

const scratch = mkdtempSync(join(tmpdir(), 'mudcast-pack-'));
let tarball;
try {
  const report = execFileSync(
    process.execPath,
    [npmCli(), 'pack', '--json', '--ignore-scripts', '--pack-destination', out],
    { cwd: stage, env: npmEnv(scratch), encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] },
  );
  tarball = JSON.parse(report)[0].filename;
} finally {
  rmSync(scratch, { recursive: true, force: true });
}

writeFileSync(
  join(out, 'SHA256SUMS'),
  sums([
    ...TARGETS.map((t) => [join(release, binaryName(t)), `release/${binaryName(t)}`]),
    ...['LICENSE', NOTICES].map((name) => [join(release, name), `release/${name}`]),
    [join(out, tarball), tarball],
  ]),
);
rmSync(stage, { recursive: true, force: true });
console.log(`built dist/cli/${tarball}`);
