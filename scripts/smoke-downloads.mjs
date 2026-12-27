// Probes a hub's /downloads/: index, checksums, and every listed file byte for byte.
import { createHash } from 'node:crypto';

export const REQUIRED = [
  ['native binary', /^(?!.*\.tgz$).*mudcast.*(linux|darwin|macos|windows)/i],
  ['client SDK tarball', /(^|\/)mudcast-client-[^/]+\.tgz$/],
  ['CLI npm tarball', /^(?!.*mudcast-client-).+\.tgz$/],
  ['Mudlet package', /^mudcast\.mpackage$/],
  ['TinTin++ script', /^mudcast\.tin$/],
  ['license', /^LICENSE\.txt$/],
  ['third-party licenses', /^THIRD-PARTY-LICENSES\.txt$/],
];

/** Returns [name, ok, detail] rows. */
export async function checkDownloads(base, headers = {}) {
  const get = async (path) => {
    const r = await fetch(`${base}/downloads/${path}`, { redirect: 'manual', headers });
    return { status: r.status, body: Buffer.from(await r.arrayBuffer()) };
  };
  const index = await get('');
  const sums = await get('SHA256SUMS');
  const rows = [
    ['GET /downloads/ serves the index', index.status === 200 && index.body.includes('MUDcast downloads'), `status ${index.status}`],
    ['GET /downloads/SHA256SUMS', sums.status === 200, `status ${sums.status}`],
  ];
  if (sums.status !== 200) return rows;
  const entries = sums.body.toString().split('\n').filter(Boolean).map((l) => l.split('  '));
  for (const [label, pattern] of REQUIRED) {
    rows.push([`downloads include ${label}`, entries.some(([, f]) => pattern.test(f))]);
  }
  for (const [hash, file] of entries) {
    // The file server redirects .../index.html to the directory URL, checked above.
    if (file === 'index.html') continue;
    const r = await get(file);
    const ok = r.status === 200 && createHash('sha256').update(r.body).digest('hex') === hash;
    rows.push([`GET /downloads/${file}`, ok, `status ${r.status}`]);
    rows.push([`index links ${file}`, index.body.includes(`href="./${file}"`)]);
  }
  return rows;
}
