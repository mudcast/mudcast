// Synthetic loopback server only.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { createServer } from 'node:http';
import { checkDownloads } from './smoke-downloads.mjs';

test('passes a complete tree and fails on missing or altered files', async (t) => {
  const names = ['mudcast-linux-amd64', 'mudcast-client-0.0.0.tgz', 'mudcast-cli-0.0.0.tgz',
    'mudcast.mpackage', 'mudcast.tin', 'LICENSE.txt', 'THIRD-PARTY-LICENSES.txt'];
  const files = Object.fromEntries(names.map((n) => [n, n]));
  files.SHA256SUMS = names.map((n) => `${createHash('sha256').update(n).digest('hex')}  ${n}\n`).join('');
  files[''] = `MUDcast downloads ${names.map((n) => `href="./${n}"`).join(' ')}`;
  const server = createServer((req, res) => {
    const body = files[req.url.replace('/downloads/', '')];
    res.writeHead(body === undefined ? 404 : 200).end(body);
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  t.after(() => server.close());
  const failed = async () =>
    (await checkDownloads(`http://127.0.0.1:${server.address().port}`)).filter(([, ok]) => !ok).map(([n]) => n);

  assert.deepEqual(await failed(), []);
  files['mudcast.tin'] = 'altered';
  delete files['LICENSE.txt'];
  assert.deepEqual(await failed(), ['GET /downloads/mudcast.tin', 'GET /downloads/LICENSE.txt']);
  delete files.SHA256SUMS;
  assert.deepEqual(await failed(), ['GET /downloads/SHA256SUMS']);
});
