#!/usr/bin/env node
// Hosted-privacy gate (offline, stdlib only, no network).
//
// Two halves:
//   source defaults — the Go/config retention + identity values the
//     owner-approved hosted policy commits to (15-min idle IP eviction in
//     both limiter maps, 15-min ended viewerless streams, 5-min pairing,
//     24-h session/ingest, opt-in-only 30-day clips, 90-day ended blocks,
//     minimized OAuth scopes, minimal /auth/me, no Caddy access log, no
//     clip-TTL-disabling env default). The Go hosted-privacy tests remain
//     authoritative for behaviour; this parse is the drift guard that runs
//     everywhere `make check-scripts` runs, including without Go.
//   staged site — every staged file under dist/web (watch, pair, demo
//     shell, docs) and dist/packages: no analytics/advertising tags,
//     third-party trackers or beacons, remote web fonts, remote profile
//     (avatar) loads/reads, or any other external script/style/image load.
//     Anchor navigation (<a href>) is not a load and stays allowed.
//
// Usage:
//   node scripts/hosted-privacy-check.mjs                  source defaults only
//   node scripts/hosted-privacy-check.mjs --staged dist    + staged tree
//   node scripts/hosted-privacy-check.mjs --staged dist --source-only
// Exit: 0 clean, 1 findings (or missing staged tree), 2 usage error.
import { existsSync, readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const readRoot = (p) => readFileSync(join(root, p), "utf8");

// ---------------------------------------------------------------- sources --

export function durationMinutes(src, constName) {
  const m = src.match(new RegExp(`${constName}\\s*=\\s*(\\d+(?:\\s*\\*\\s*\\d+)?)\\s*\\*\\s*(time\\.(?:Second|Minute|Hour))`));
  if (!m) return null;
  const n = m[1].split("*").reduce((a, b) => a * Number(b), 1);
  if (m[2].endsWith("Second")) return n / 60;
  if (m[2].endsWith("Hour")) return n * 60;
  return n;
}

function functionBody(src, signature) {
  const at = src.indexOf(signature);
  if (at < 0) return "";
  const rest = src.slice(at + signature.length);
  const next = rest.indexOf("\nfunc ");
  return next < 0 ? rest : rest.slice(0, next);
}

export function caddyFindings(text, label = "deploy/Caddyfile") {
  const out = [];
  for (const [i, line] of text.split("\n").entries()) {
    const active = line.replace(/#.*$/, "").trim();
    if (!active) continue;
    if (/^log\b/.test(active))
      out.push(`${label}:${i + 1}: active Caddy access-log directive (hosted policy: access logs off)`);
    const hit = DENY_HOSTS.find((h) => active.toLowerCase().includes(h));
    if (hit) out.push(`${label}:${i + 1}: tracker/analytics host in active config: ${hit}`);
  }
  return out;
}

// files: { hubGo, httpGo, pairingGo, oauthGo, authHttpGo, clipOpsGo,
//          blocksGo, clipsHttpGo, caddyfile, envExample } (all strings)
export function goDefaultFindings(files) {
  const out = [];
  const expectMinutes = (src, name, want, what) => {
    const got = durationMinutes(src ?? "", name);
    if (got !== want) out.push(`${what}: ${name} measures ${got === null ? "missing" : `${got} min`}, hosted policy is ${want} min`);
  };
  expectMinutes(files.hubGo, "DefaultEndedStreamTTL", 15, "ended viewerless streams");
  expectMinutes(files.httpGo, "ipRateIdleTTL", 15, "idle IP limiter eviction");
  expectMinutes(files.pairingGo, "deviceCodeTTL", 5, "pairing codes");
  expectMinutes(files.pairingGo, "ingestTokenTTL", 24 * 60, "ingest tokens");
  expectMinutes(files.oauthGo, "DefaultSessionTTL", 24 * 60, "login sessions");
  expectMinutes(files.clipOpsGo, "defaultClipTTL", 30 * 24 * 60, "opt-in clips");
  expectMinutes(files.blocksGo, "BlockRetention", 90 * 24 * 60, "ended moderation records");

  // Both limiter maps must be swept by the idle sweep, not only one.
  const sweep = functionBody(files.httpGo ?? "", "func (h *Hub) SweepIdleRateBuckets");
  if (!sweep) out.push("idle IP sweep: SweepIdleRateBuckets not found");
  else {
    if (!sweep.includes("rateBuckets")) out.push("idle IP sweep: device/pairing map (rateBuckets) not swept");
    if (!sweep.includes("authRateBuckets")) out.push("idle IP sweep: OAuth map (authRateBuckets) not swept");
  }

  // Minimized OAuth defaults: Google `openid` only; no `read:user` scope.
  const oauth = files.oauthGo ?? "";
  if (!/\{\s*"openid"\s*\}/.test(oauth)) out.push('OAuth: Google default scope is not exactly ["openid"]');
  if (oauth.includes('"openid profile"')) out.push("OAuth: Google scope still requests profile data");
  if (oauth.includes('"read:user"')) out.push("OAuth: a default scope still requests read:user");

  // /auth/me serves the public handle only: provider + handle keys, nothing else.
  const authHttp = files.authHttpGo ?? "";
  const pubUser = functionBody(authHttp, "type publicSessionUser struct");
  for (const key of ["provider", "handle"])
    if (!pubUser.includes(`json:"${key}`)) out.push(`/auth/me: publicSessionUser missing json:"${key}"`);
  for (const key of ["subject", "display_name", "avatar_url", "email"])
    if (pubUser.includes(`"${key}`) || pubUser.includes(`json:"${key}`))
      out.push(`/auth/me: publicSessionUser must not expose "${key}"`);

  // Clips stay opt-in: the hub refuses save/export unless AllowClips was set.
  if (!(files.clipsHttpGo ?? "").includes("Retention.AllowClips"))
    out.push("clips: no AllowClips gate found in clip HTTP handlers (opt-in must refuse by default)");

  out.push(...caddyFindings(files.caddyfile ?? ""));

  // The shipped env example must not disable clip ageing (0 = no TTL expiry).
  for (const [i, line] of (files.envExample ?? "").split("\n").entries()) {
    const active = line.trim();
    if (!active || active.startsWith("#")) continue;
    const m = active.match(/^MUDCAST_CLIP_TTL_HOURS=(\d+)\s*$/);
    if (m && Number(m[1]) !== 720)
      out.push(`deploy/mudcast.env.example:${i + 1}: MUDCAST_CLIP_TTL_HOURS=${m[1]} is not 720 (30 days); 0 disables clip expiry`);
  }
  return out;
}

export function sourceFindings() {
  return goDefaultFindings({
    hubGo: readRoot("internal/hub/hub.go"),
    httpGo: readRoot("internal/hub/http.go"),
    pairingGo: readRoot("internal/hub/pairing.go"),
    oauthGo: readRoot("internal/auth/oauth.go"),
    authHttpGo: readRoot("internal/hub/auth_http.go"),
    clipOpsGo: readRoot("internal/hub/clip_ops.go"),
    blocksGo: readRoot("internal/hub/blocks.go"),
    clipsHttpGo: readRoot("internal/hub/clips_http.go"),
    caddyfile: readRoot("deploy/Caddyfile"),
    envExample: readRoot("deploy/mudcast.env.example"),
  });
}

// ----------------------------------------------------------------- staged --

export const DENY_HOSTS = [
  "googletagmanager.com",
  "google-analytics.com",
  "gtag/js",
  "cloudflareinsights.com",
  "fonts.googleapis.com",
  "fonts.gstatic.com",
  "plausible.io/js",
  "connect.facebook.net",
  "fbevents.js",
  "static.hotjar.com",
  "cdn.mixpanel.com",
  "api.mixpanel.com",
  "cdn.segment.com",
  "api.segment.io",
  "cdn.amplitude.com",
];

const EXTERNAL_LOAD = /<(script|link|img|iframe|form|source|video|audio|embed|track)\b[^>]*?\s(?:src|href|action|poster)\s*=\s*["'](?:https?:)?\/\//i;
const SRCSET_EXTERNAL = /\ssrcset\s*=\s*["'][^"']*(?:https?:)?\/\//i;
const CSS_URL_EXTERNAL = /url\(\s*["']?(?:https?:)?\/\//i;
const CSS_IMPORT_EXTERNAL = /@import\s+(?:url\()?["'](?:https?:)?\/\//i;

export function scanStagedText(relPath, text) {
  const out = [];
  const lower = text.toLowerCase();
  for (const host of DENY_HOSTS)
    if (lower.includes(host)) out.push(`${relPath}: tracker/analytics/font host present: ${host}`);
  if (/sendBeacon\s*\(/.test(text)) out.push(`${relPath}: beacon send (sendBeacon) present`);
  if (/\bgtag\s*\(/.test(text)) out.push(`${relPath}: gtag() analytics call present`);

  const isHtml = /\.html?$/i.test(relPath);
  const isCss = /\.css$/i.test(relPath);
  const isJs = /\.m?js$/i.test(relPath);
  const isDocs = relPath.split(sep).join("/").includes("/docs/") || relPath.split(sep).join("/").startsWith("web/docs/");

  if (isHtml) {
    // A canonical link to this site's own host is metadata, not a load;
    // every other external subresource reference still fails below.
    const loadText = text.replace(/<link\b[^>]*>/gi, (tag) =>
      /rel=["']canonical["']/i.test(tag) && /href=["']https?:\/\/(www\.)?mudcast\.org\//i.test(tag) ? "" : tag);
    if (EXTERNAL_LOAD.test(loadText)) out.push(`${relPath}: external subresource load (<script>/<link>/<img>/<iframe>/… src|href|action)`);
    if (SRCSET_EXTERNAL.test(text)) out.push(`${relPath}: external srcset load`);
    // Provider profile fields must never be read by shipped pages. Docs
    // prose may *discuss* them, so docs HTML is exempt from this one rule.
    if (!isDocs && /\bavatar_url\b/.test(text)) out.push(`${relPath}: provider avatar field (avatar_url) referenced`);
  }
  if (isCss) {
    if (CSS_URL_EXTERNAL.test(text)) out.push(`${relPath}: external CSS url() load (remote font/image)`);
    if (CSS_IMPORT_EXTERNAL.test(text)) out.push(`${relPath}: external CSS @import`);
  }
  if (isJs && /\bavatar_url\b/.test(text)) out.push(`${relPath}: provider avatar field (avatar_url) read`);
  return out;
}

const SCAN_EXT = /\.(html?|m?js|css|svg|txt|xml|json)$/i;

export function stagedFindings(distDir) {
  const out = [];
  let files = 0;
  const walk = (dir) => {
    for (const e of readdirSync(dir, { withFileTypes: true })) {
      const p = join(dir, e.name);
      if (e.isDirectory()) walk(p);
      else if (e.isFile() && SCAN_EXT.test(e.name)) {
        files++;
        let text;
        try { text = readFileSync(p, "utf8"); } catch { continue; }
        out.push(...scanStagedText(relative(distDir, p), text));
      }
    }
  };
  walk(distDir);
  return { files, findings: out };
}

// -------------------------------------------------------------------- CLI --

const isMain = process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1];
if (!isMain) {
  // Imported by the fixture tests: library only, no CLI run.
} else {
const args = process.argv.slice(2);
const stagedAt = args.indexOf("--staged");
const stagedDir = stagedAt >= 0 ? args[stagedAt + 1] : null;
if (stagedAt >= 0 && (!stagedDir || stagedDir.startsWith("--"))) {
  console.error("usage: hosted-privacy-check.mjs [--staged <dist-dir>] [--source-only]");
  process.exit(2);
}
for (const a of args)
  if (!a.startsWith("--") && a !== stagedDir) {
    console.error(`usage: unexpected argument ${a}`);
    process.exit(2);
  }

const findings = [...sourceFindings()];
if (!args.includes("--source-only")) {
  if (!stagedDir) {
    console.error("hosted-privacy-check: pass --staged <dist> (or --source-only); refusing to pass without the staged tree");
    process.exit(1);
  }
  const dist = stagedDir && (stagedDir.startsWith("/") ? stagedDir : join(root, stagedDir));
  if (!dist || !existsSync(join(dist, "web")) || !existsSync(join(dist, "web", "pair.html")) || !existsSync(join(dist, "web", "docs"))) {
    console.error(`hosted-privacy-check: staged tree not found at ${stagedDir} (run \`make site\` first)`);
    process.exit(1);
  }
  for (const sub of ["web", "packages"]) {
    const dir = join(dist, sub);
    if (!existsSync(dir)) { findings.push(`${sub}: staged directory missing`); continue; }
    const { files, findings: f } = stagedFindings(dir);
    if (files === 0) findings.push(`${sub}: no scannable staged files found`);
    findings.push(...f.map((x) => `${sub}/${x}`));
  }
}
if (findings.length) {
  for (const f of findings) console.error(`hosted-privacy: FAIL ${f}`);
  console.error(`hosted-privacy: ${findings.length} finding(s)`);
  process.exit(1);
}
console.log("hosted-privacy: OK (source defaults match hosted policy; staged site has no trackers, beacons, remote fonts or remote profile loads)");
}
