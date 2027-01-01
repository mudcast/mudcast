// Drift guards for the shared header/footer. Run: node --test scripts/stage-chrome.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { FOOTER_GROUPS, PRIMARY_NAV, renderFooter, renderHeader, renderNavStrip } from '../apps/shared/chrome.mjs';
import { rewriteDocsHtml, syncPairChrome } from './stage-site.mjs';

const read = (p) => readFileSync(new URL(`../${p}`, import.meta.url), 'utf8');

test('web/pair.html matches the shared chrome (fix: node scripts/stage-site.mjs --sync-pair)', () => {
  const pair = read('web/pair.html');
  assert.equal(pair, syncPairChrome(pair, read('apps/shared/chrome.css')));
  assert.equal(pair.match(/data-theme-choice="/g).length, 3, 'theme buttons kept, once each');
  assert.equal(pair.match(/<header[ >]/g).length, 1);
});

test('docs staging leaves global site links alone and still rewrites docs links', () => {
  const chrome = renderHeader() + renderNavStrip() + renderFooter();
  assert.equal(rewriteDocsHtml(chrome), chrome);
  assert.equal(rewriteDocsHtml('<a href="/guides/x/">x</a>'), '<a href="/docs/guides/x/">x</a>');
});

test('every consumer uses the shared module rather than its own link list', () => {
  for (const file of [
    'apps/web/src/App.svelte',
    'apps/web/src/lib/components/Header.svelte',
    'apps/docs/src/components/Header.astro',
    'apps/docs/src/components/Footer.astro',
    'scripts/stage-downloads.mjs',
    'scripts/stage-site.mjs',
  ]) {
    assert.match(read(file), /shared\/chrome\.mjs/, file);
  }
});

test('community, legal and contribute links are present with plain anchors', () => {
  const footer = renderFooter();
  for (const href of [
    '/docs/community/',
    '/docs/privacy/',
    '/docs/terms/',
    'https://github.com/mudcast/mudcast/contribute',
  ]) {
    assert.ok(footer.includes(`href="${href}"`), href);
  }
  assert.ok(!/<script|\son\w+=/.test(footer + renderHeader() + renderNavStrip()));
  const strip = renderNavStrip({ current: 'docs' });
  assert.ok(renderHeader({ current: 'docs' }).includes(strip), 'static pages reuse the docs navigation');
  const groups = strip.match(/<nav\b.*?<\/nav>/g);
  assert.equal(groups.length, 2, 'wide and compact layouts');
  for (const group of groups) assert.equal(group.match(/aria-current="page"/g).length, 1);
});

test('pair body uses hub themes and system sans, with privacy login copy', () => {
  const pair = read('web/pair.html');
  const body = pair.split('<!-- mc-style:start -->')[0];
  assert.ok(!/Georgia|DM Serif|Source Serif|Iowan|Charter|--font-display|--font-body/.test(body) && !/,\s*serif[;}]/.test(body), 'no legacy serif fonts in page body');
  assert.ok(!body.includes('#c43b33'), 'no legacy red accent in page body');
  assert.ok(body.includes('--accent-action: #ffc461'), 'hub action amber');
  assert.ok(body.includes('html[data-theme="light"]'), 'first-class light body theme');
  assert.ok(body.includes('--link: #65afff'), 'dark link token');
  assert.ok(body.includes('rel="icon"'), 'inline favicon');
  assert.ok(pair.includes('theme === "light"'), 'JS accepts the hub light choice');
  assert.ok(pair.includes('24-hour session cookie'), 'login copy names the cookie');
  assert.ok(pair.includes('broadcaster handle is public'), 'login copy names the public handle');
  assert.ok(pair.includes('href="/docs/privacy/"'), 'static login copy links the privacy notice');
  assert.ok(pair.includes('privacyLink.href = "/docs/privacy/"'), 'JS login copy links the privacy notice');
});

test('in-app view links use views the app actually routes', () => {
  const app = read('apps/web/src/App.svelte');
  for (const { href } of [...PRIMARY_NAV, ...FOOTER_GROUPS.flatMap((g) => g.links)]) {
    const view = href.match(/^\/\?view=(\w+)$/)?.[1];
    if (view) assert.ok(app.includes(`paramView === "${view}"`), view);
  }
});

test('pixel identity follows the shared artwork across static and app entry points', async () => {
  const { BRAND_SVG, FAVICON, FAVICON_URL, PIXEL_MARK } = await import('../apps/shared/chrome.mjs');
  assert.ok(BRAND_SVG.includes(PIXEL_MARK));
  assert.equal(read('apps/docs/public/favicon.svg').trim(), FAVICON);
  for (const entry of ['web/pair.html', 'apps/web/index.html']) {
    assert.ok(read(entry).includes(FAVICON_URL), entry);
  }
  assert.ok(renderHeader().includes(BRAND_SVG));
  assert.match(renderHeader(), /href="\/pair"/);
  assert.doesNotMatch(renderHeader({current: 'pair'}), /href="\/pair"/);
});
