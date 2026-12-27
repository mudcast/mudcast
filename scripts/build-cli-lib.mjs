// Shared by build-cli.mjs and build-cli-install-check.mjs.
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, readdirSync, readFileSync, realpathSync } from 'node:fs';
import { delimiter, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

export const repo = resolve(dirname(fileURLToPath(import.meta.url)), '..');
export const out = join(repo, 'dist', 'cli');

// node: process.platform-process.arch; go*: cross-compile settings.
export const TARGETS = [
  { node: 'linux-x64', goos: 'linux', goarch: 'amd64' },
  { node: 'linux-arm64', goos: 'linux', goarch: 'arm64' },
  { node: 'darwin-x64', goos: 'darwin', goarch: 'amd64' },
  { node: 'darwin-arm64', goos: 'darwin', goarch: 'arm64' },
  { node: 'win32-x64', goos: 'windows', goarch: 'amd64' },
  { node: 'win32-arm64', goos: 'windows', goarch: 'arm64' },
];

export const binaryName = (target) => `mudcast-${target.node}${target.goos === 'windows' ? '.exe' : ''}`;

export const sha256 = (file) => createHash('sha256').update(readFileSync(file)).digest('hex');

// Everything that changes `go build` output is pinned, so rebuilds are byte-identical.
export const goEnv = (target) => ({
  ...process.env,
  CGO_ENABLED: '0',
  GOOS: target.goos,
  GOARCH: target.goarch,
  GOAMD64: 'v1',
  GOARM64: 'v8.0',
  GOFLAGS: '-mod=readonly',
  GOEXPERIMENT: '',
  GOWORK: 'off',
});

export const NOTICES = 'THIRD_PARTY_LICENSES.txt';

function licenseTexts(dir, label) {
  const names = readdirSync(dir)
    .filter((name) => /^(licen[cs]e|copying|notice|patents)([._-]|$)/i.test(name))
    .sort();
  if (!names.some((name) => /^(licen[cs]e|copying)/i.test(name))) {
    throw new Error(`no license file for ${label} in ${dir}`);
  }
  return names.map((name) => `--- ${name} ---\n\n${readFileSync(join(dir, name), 'utf8').trimEnd()}\n`);
}

// License notices for what is linked into the binaries: the Go standard library
// and every outside module any target imports, read from the toolchain and
// module sources used for the build. Throws rather than omit one.
export function thirdPartyNotices() {
  const go = (args, target) =>
    execFileSync('go', args, { cwd: repo, env: goEnv(target), encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] });
  const format = '{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}';
  const modules = new Map();
  for (const target of TARGETS) {
    for (const line of go(['list', '-deps', '-f', format, './cmd/mudcast'], target).split('\n')) {
      const [path, version, dir] = line.split('\t');
      // Modules of this repository are covered by the project LICENSE.
      if (!path || path.startsWith('github.com/mudcast/mudcast/')) continue;
      if (!dir) throw new Error(`no source directory for module ${path}`);
      modules.set(path, { version, dir });
    }
  }
  const [goroot, goversion] = go(['env', 'GOROOT', 'GOVERSION'], TARGETS[0]).trim().split('\n');
  const section = (title, dir) => [`${'='.repeat(72)}\n${title}\n${'='.repeat(72)}\n`, ...licenseTexts(dir, title)];
  return [
    'Third-party software included in the mudcast binaries.\n',
    ...section(`Go standard library and runtime (${goversion})`, goroot),
    ...[...modules.keys()]
      .sort()
      .flatMap((path) => section(`${path} ${modules.get(path).version}`, modules.get(path).dir)),
  ].join('\n');
}

export function cliVersion() {
  const source = readFileSync(join(repo, 'cmd', 'mudcast', 'main.go'), 'utf8');
  const match = source.match(/^const version = "([^"]+)"$/m);
  if (!match) throw new Error('cannot read `const version` from cmd/mudcast/main.go');
  return match[1];
}

// Run npm as `node npm-cli.js`: no shell, and it works with a minimal PATH.
export function npmCli() {
  const node = dirname(process.execPath);
  const candidates = [
    process.env.npm_execpath,
    join(node, '..', 'lib', 'node_modules', 'npm', 'bin', 'npm-cli.js'),
    join(node, 'node_modules', 'npm', 'bin', 'npm-cli.js'),
  ];
  for (const dir of (process.env.PATH ?? '').split(delimiter)) {
    const npm = join(dir, 'npm');
    if (dir && existsSync(npm)) candidates.push(realpathSync(npm));
  }
  const found = candidates.find((path) => path && /npm-cli\.js$/.test(path) && existsSync(path));
  if (!found) throw new Error('cannot locate npm-cli.js');
  return found;
}

// Environment for npm that reads no user or global configuration.
export function npmEnv(scratch, base = process.env) {
  const env = Object.fromEntries(Object.entries(base).filter(([key]) => !/^npm_/i.test(key)));
  return {
    ...env,
    npm_config_userconfig: join(scratch, 'user-npmrc'),
    npm_config_globalconfig: join(scratch, 'global-npmrc'),
    npm_config_cache: join(scratch, 'cache'),
    npm_config_offline: 'true',
    npm_config_audit: 'false',
    npm_config_fund: 'false',
    npm_config_update_notifier: 'false',
  };
}
