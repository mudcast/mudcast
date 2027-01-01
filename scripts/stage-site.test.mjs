// Regression tests for scripts/stage-site.mjs. Run with: node --test scripts/stage-site.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, writeFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  rewriteDocsCss,
  rewriteDocsHref,
  rewriteDocsHtml,
  findBrokenDocsLinks,
} from './stage-site.mjs';

test('rewriteDocsHref moves docs-relative root paths under /docs', () => {
  assert.equal(rewriteDocsHref('/guides/go-live/'), '/docs/guides/go-live/');
  assert.equal(rewriteDocsHref('/llms.txt'), '/docs/llms.txt');
  assert.equal(rewriteDocsHref('/favicon.svg'), '/docs/favicon.svg');
  assert.equal(rewriteDocsHref('/'), '/docs/');
  assert.equal(rewriteDocsHref('/_astro/app.css'), '/docs/_astro/app.css');
});

test('rewriteDocsHref leaves already-prefixed, external, and hub URLs alone', () => {
  assert.equal(rewriteDocsHref('/docs/reference/protocol/'), '/docs/reference/protocol/');
  assert.equal(rewriteDocsHref('https://mudcast.org/'), 'https://mudcast.org/');
  assert.equal(rewriteDocsHref('//evil.example/x'), '//evil.example/x');
  assert.equal(rewriteDocsHref('#section'), '#section');
  assert.equal(rewriteDocsHref('/v1/streams'), '/v1/streams');
  assert.equal(rewriteDocsHref('/packages/player/mudcast-player.js'), '/packages/player/mudcast-player.js');
  assert.equal(rewriteDocsHref('/pair'), '/pair');
  assert.equal(rewriteDocsHref('/demo'), '/demo');
  assert.equal(rewriteDocsHref('/demo/'), '/demo/');
  assert.equal(rewriteDocsHref('/demo?x=1'), '/demo?x=1');
  assert.equal(rewriteDocsHref('/sample.mcast'), '/sample.mcast');
  assert.equal(rewriteDocsHref('/downloads/'), '/downloads/');
});

test('rewriteDocsHtml rewrites href/src attributes and keeps other content', () => {
  const html =
    '<a href="/dev-kit/badges/">b</a><link href=\'/favicon.svg\'><script src="/_astro/x.js"></script>' +
    '<a href="https://github.com/mudcast/mudcast">g</a><a href="/v1/streams">s</a><p>/guides/not-a-link</p>';
  const out = rewriteDocsHtml(html);
  assert.match(out, /href="\/docs\/dev-kit\/badges\/"/);
  assert.match(out, /href='\/docs\/favicon.svg'/);
  assert.match(out, /src="\/docs\/_astro\/x.js"/);
  assert.match(out, /href="https:\/\/github.com\/mudcast\/mudcast"/);
  assert.match(out, /href="\/v1\/streams"/);
  assert.match(out, /<p>\/guides\/not-a-link<\/p>/);
});

test('rewriteDocsCss rewrites url() references only', () => {
  assert.equal(rewriteDocsCss('a{background:url(/logo.svg)}'), 'a{background:url(/docs/logo.svg)}');
  assert.equal(rewriteDocsCss('a{background:url("/x.png")}'), 'a{background:url("/docs/x.png")}');
});

test('findBrokenDocsLinks passes when every /docs link resolves and reports missing targets', () => {
  const root = mkdtempSync(join(tmpdir(), 'stage-site-'));
  try {
    const docs = join(root, 'docs');
    mkdirSync(join(docs, 'guides', 'go-live'), { recursive: true });
    writeFileSync(join(docs, 'index.html'), '<a href="/docs/guides/go-live/">ok</a><a href="/docs/guides/missing/">bad</a>');
    writeFileSync(join(docs, 'guides', 'go-live', 'index.html'), '<a href="/docs/">home</a><a href="/pair">hub</a>');

    const broken = findBrokenDocsLinks(root);
    assert.deepEqual(broken, [{ page: 'docs/index.html', link: '/docs/guides/missing/' }]);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('findBrokenDocsLinks resolves links without trailing slashes via .html and index.html', () => {
  const root = mkdtempSync(join(tmpdir(), 'stage-site-'));
  try {
    const docs = join(root, 'docs');
    mkdirSync(join(docs, 'reference'), { recursive: true });
    writeFileSync(join(docs, 'reference', 'accessibility.html'), '');
    writeFileSync(join(docs, 'index.html'), '<a href="/docs/reference/accessibility">a</a><a href="/docs/reference">b</a>');
    writeFileSync(join(docs, 'reference', 'index.html'), '');
    assert.deepEqual(findBrokenDocsLinks(root), []);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
