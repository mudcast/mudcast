#!/usr/bin/env node
// Assembles the static MUDcast release tree:
//
//   dist/web/        Svelte app (apps/web/dist) + pair.html + Astro docs under /docs/
//   dist/packages/   @mudcast/core + @mudcast/player, served separately at /packages/
//   dist/manifest.json  sha256 of every staged file
//
// Zero dependencies (Node >= 20 stdlib only). Fails the build on broken internal docs links.

import {
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { createHash } from 'node:crypto';
import { dirname, join, relative, resolve, sep } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

// Hub-owned path prefixes. Root-relative links to these must NOT be moved under /docs/.
export const HUB_ROUTES = new Set(['v1', 'auth', 'pair', 'clip', 'packages', 'downloads', 'sample.mcast']);
export const DOCS_BASE = '/docs';

/**
 * Rewrites a root-relative URL emitted by docs content so it resolves under DOCS_BASE.
 * Absolute URLs, protocol-relative URLs, fragments-only and hub routes are returned unchanged.
 */
export function rewriteDocsHref(value) {
  if (typeof value !== 'string' || !value.startsWith('/') || value.startsWith('//')) return value;
  const first = value.slice(1).split(/[/?#]/, 1)[0];
  if (value.startsWith("/?") || HUB_ROUTES.has(first)) return value;
  if (first === 'docs') return value;
  return DOCS_BASE + value;
}

/** Rewrites href/src/action attributes in a docs HTML document. */
export function rewriteDocsHtml(html) {
  return html.replace(
    /(\s(?:href|src|action)=)(["'])(\/[^"']*)\2/g,
    (_m, attr, quote, value) => `${attr}${quote}${rewriteDocsHref(value)}${quote}`,
  );
}

/** Rewrites url(/...) references inside docs stylesheets. */
export function rewriteDocsCss(css) {
  return css.replace(/url\((["']?)(\/[^"')]*)\1\)/g, (_m, quote, value) => {
    return `url(${quote}${rewriteDocsHref(value)}${quote})`;
  });
}

function* walk(dir) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) yield* walk(full);
    else if (entry.isFile()) yield full;
  }
}

/** Applies the docs link rewrite to every HTML and CSS file in a staged docs tree. */
export function rewriteDocsTree(docsDir) {
  let changed = 0;
  for (const file of walk(docsDir)) {
    if (!/\.(html|css)$/.test(file)) continue;
    const before = readFileSync(file, 'utf8');
    const after = file.endsWith('.css') ? rewriteDocsCss(before) : rewriteDocsHtml(before);
    if (after !== before) {
      writeFileSync(file, after);
      changed++;
    }
  }
  return changed;
}

/**
 * Returns the list of /docs/... links in staged HTML that do not resolve to a file under webRoot.
 * A link resolves to webRoot + path, path + '/index.html', or path + '.html'.
 */
export function findBrokenDocsLinks(webRoot) {
  const broken = [];
  const docsDir = join(webRoot, 'docs');
  if (!existsSync(docsDir)) return [{ page: '(none)', link: 'missing docs directory' }];
  const attr = /\s(?:href|src)=(["'])([^"']+)\1/g;
  for (const file of walk(docsDir)) {
    if (!file.endsWith('.html')) continue;
    const html = readFileSync(file, 'utf8');
    for (const match of html.matchAll(attr)) {
      const raw = match[2];
      if (!raw.startsWith('/docs/') && raw !== '/docs') continue;
      const url = new URL(raw, 'http://local.invalid');
      const pathname = decodeURIComponent(url.pathname);
      const target = join(webRoot, pathname);
      const candidates = pathname.endsWith('/')
        ? [join(target, 'index.html')]
        : [target, join(target, 'index.html'), `${target}.html`];
      if (!candidates.some((c) => existsSync(c) && statSync(c).isFile())) {
        broken.push({ page: relative(webRoot, file), link: raw });
      }
    }
  }
  return broken;
}

function sha256(file) {
  return createHash('sha256').update(readFileSync(file)).digest('hex');
}

function manifestFor(root, prefix) {
  const out = {};
  for (const file of walk(root)) {
    if (file.endsWith('manifest.json')) continue;
    out[prefix + relative(root, file).split(sep).join('/')] = sha256(file);
  }
  return out;
}

/**
 * Stages dist/web and dist/packages under `dist` (relative to repo root).
 * Throws with a readable message on any missing input or broken link.
 */
export function stage({ repo, dist = 'dist', log = console.log, warn = console.warn }) {
  const out = resolve(repo, dist);
  const webOut = join(out, 'web');
  const pkgOut = join(out, 'packages');

  const webSrc = join(repo, 'apps/web/dist');
  const docsSrcRoot = join(repo, 'apps/docs/dist');
  // Astro with base "/docs/" may emit into dist/docs/ or directly into dist/, depending on version.
  const docsSrc = existsSync(join(docsSrcRoot, 'docs', 'index.html')) ? join(docsSrcRoot, 'docs') : docsSrcRoot;

  if (!existsSync(join(webSrc, 'index.html'))) throw new Error('apps/web/dist/index.html missing: run `make web` first');
  if (!existsSync(join(docsSrc, 'index.html'))) throw new Error('apps/docs/dist/index.html missing: run `make docs` first');
  if (!existsSync(join(repo, 'web/pair.html'))) throw new Error('web/pair.html missing');

  rmSync(webOut, { recursive: true, force: true });
  rmSync(pkgOut, { recursive: true, force: true });
  mkdirSync(out, { recursive: true });

  cpSync(webSrc, webOut, { recursive: true });
  copyFileSync(join(repo, 'web/pair.html'), join(webOut, 'pair.html'));

  cpSync(docsSrc, join(webOut, 'docs'), { recursive: true });
  const rewritten = rewriteDocsTree(join(webOut, 'docs'));
  log(`docs: staged under /docs/ (${rewritten} files had root-relative links rewritten)`);

  if (!existsSync(join(webOut, 'sample.mcast'))) {
    warn('warning: apps/web/public/sample.mcast not present; /sample.mcast will 404 in this build');
  }

  for (const name of ['core', 'player']) {
    cpSync(join(repo, 'packages', name), join(pkgOut, name), {
      recursive: true,
      filter: (src) => !/node_modules|\.test\.mjs$/.test(src),
    });
  }

  const broken = findBrokenDocsLinks(webOut);
  if (broken.length > 0) {
    const detail = broken.map((b) => `  ${b.page}: ${b.link}`).join('\n');
    throw new Error(`broken internal docs links (${broken.length}):\n${detail}`);
  }

  const manifest = { web: manifestFor(webOut, 'web/'), packages: manifestFor(pkgOut, 'packages/') };
  writeFileSync(join(out, 'manifest.json'), JSON.stringify(manifest, null, 2) + '\n');
  log(
    `staged ${Object.keys(manifest.web).length} web files and ${Object.keys(manifest.packages).length} package files into ${dist}/`,
  );
  return manifest;
}

const isMain = process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href;
if (isMain) {
  const args = process.argv.slice(2);
  const idx = args.indexOf('--dist');
  const dist = idx >= 0 ? args[idx + 1] : 'dist';
  const repo = resolve(dirname(fileURLToPath(import.meta.url)), '..');
  try {
    stage({ repo, dist });
  } catch (err) {
    console.error(`stage-site: ${err.message}`);
    process.exit(1);
  }
}
