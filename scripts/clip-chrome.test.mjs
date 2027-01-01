import assert from 'node:assert/strict';
import { test } from 'node:test';
import { drifted, generate } from './sync-clip-chrome.mjs';

test('committed clip page chrome matches the shared sources', () => {
  assert.deepEqual(drifted(), [], 'run: node scripts/sync-clip-chrome.mjs --write');
});

test('drift check reports a stale or missing file', () => {
  const [path, content] = Object.entries(generate())[0];
  assert.deepEqual(drifted({ [path]: `${content} ` }), [path]);
  assert.deepEqual(drifted({ 'internal/hub/clip_chrome_missing': '' }), ['internal/hub/clip_chrome_missing']);
});

test('generated assets are safe to inline and carry all themes', () => {
  const files = generate();
  const css = files['internal/hub/clip_chrome.css'];
  assert.doesNotMatch(css, /<\/style/i);
  for (const theme of ['light', 'high-contrast']) assert.ok(css.includes(`:root[data-theme="${theme}"] {\n`));
  assert.doesNotMatch(files['internal/hub/clip_chrome_header.html'], /<script/i);
  assert.doesNotMatch(files['internal/hub/clip_chrome_footer.html'], /<script/i);
});
