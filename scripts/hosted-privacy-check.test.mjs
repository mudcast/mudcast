// Negative-fixture tests for scripts/hosted-privacy-check.mjs: every
// prohibited pattern planted in a synthetic staged tree must be detected,
// and a clean tree (same-host loads, anchor links, prose about tracking)
// must pass. Offline, temp dirs only. Run: node --test scripts/hosted-privacy-check.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  caddyFindings,
  goDefaultFindings,
  scanStagedText,
  sourceFindings,
  stagedFindings,
} from "./hosted-privacy-check.mjs";

const cleanIndex = `<!doctype html><html><head>
<link rel="stylesheet" href="/assets/app.css">
<script type="module" src="/assets/app.js"></script></head>
<body><a href="https://github.com/mudcast/mudcast">source (anchor, not a load)</a>
<p>This service uses no Google Analytics.</p></body></html>`;

test("clean staged text passes (same-host loads + anchors + prose)", () => {
  assert.deepEqual(scanStagedText("web/index.html", cleanIndex), []);
});

for (const [name, html] of [
  ["GA tag manager script", `<script src="https://www.googletagmanager.com/gtag/js?id=G-XXXX"></script>`],
  ["inline gtag", `<script>window.dataLayer=[];gtag('js',new Date());</script>`],
  ["Cloudflare Web Analytics beacon", `<script defer src="https://static.cloudflareinsights.com/beacon.min.js"></script>`],
  ["remote font stylesheet", `<link rel="stylesheet" href="https://fonts.googleapis.com/css2?family=X">`],
  ["remote avatar image", `<img src="https://cdn.discordapp.com/avatars/1/2.png" alt="">`],
  ["protocol-relative script", `<script src="//evil.example/x.js"></script>`],
  ["external iframe", `<iframe src="https://ads.example/banner"></iframe>`],
  ["sendBeacon call", `<script>navigator.sendBeacon("/collect", "x")</script>`],
  ["avatar_url read in page", `<script>const u=await me(); el.src=u.avatar_url</script>`],
]) {
  test(`detects: ${name}`, () => {
    const findings = scanStagedText("web/index.html", html);
    assert.ok(findings.length >= 1, `expected a finding for ${name}`);
  });
}

test("detects remote font in CSS and avatar_url in JS bundles", () => {
  assert.ok(scanStagedText("web/assets/app.css", `@font-face{src:url(https://fonts.gstatic.com/x.woff2)}`).length >= 1);
  assert.ok(scanStagedText("web/assets/app.css", `@import "https://fonts.googleapis.com/css2?family=X";`).length >= 1);
  assert.ok(scanStagedText("packages/player/index.js", `fetch(u.avatar_url)`).length >= 1);
});

test("same-host canonical link is metadata, not a load", () => {
  assert.deepEqual(scanStagedText("web/docs/index.html", `<link rel="canonical" href="https://mudcast.org/docs/">`), []);
  assert.ok(scanStagedText("web/docs/index.html", `<link rel="canonical" href="https://evil.example/docs/">`).length >= 1);
});

test("docs prose mentioning avatar_url does not false-positive", () => {
  assert.deepEqual(scanStagedText("web/docs/privacy/index.html", `<p>We never read avatar_url.</p>`), []);
});

test("staged tree walk covers pair, docs and packages; planted tracker fails", () => {
  const dist = mkdtempSync(join(tmpdir(), "hosted-privacy-"));
  try {
    mkdirSync(join(dist, "web/docs"), { recursive: true });
    mkdirSync(join(dist, "packages/player"), { recursive: true });
    writeFileSync(join(dist, "web/index.html"), cleanIndex);
    writeFileSync(join(dist, "web/pair.html"), cleanIndex);
    writeFileSync(join(dist, "web/docs/index.html"), cleanIndex);
    writeFileSync(join(dist, "packages/player/index.js"), `export const x = 1;\n`);
    assert.deepEqual(stagedFindings(dist).findings, []);
    writeFileSync(join(dist, "web/pair.html"), `<script src="https://www.google-analytics.com/analytics.js"></script>`);
    const after = stagedFindings(dist).findings;
    assert.ok(after.length >= 1, JSON.stringify(after));
    assert.match(after[0], /pair\.html/);
  } finally {
    rmSync(dist, { recursive: true, force: true });
  }
});

test("Caddy fixture: active log directive fails, commented one passes", () => {
  assert.equal(caddyFindings("example.org {\n\t# log (intentionally off)\n}\n").length, 0);
  const bad = caddyFindings("example.org {\n\tlog {\n\t\toutput file /var/log/access.log\n\t}\n}");
  assert.equal(bad.length, 1);
  assert.match(bad[0], /access-log/);
});

const goodGo = {
  hubGo: "const DefaultEndedStreamTTL = 15 * time.Minute",
  httpGo: [
    "const ipRateIdleTTL = 15 * time.Minute",
    "func (h *Hub) SweepIdleRateBuckets(now time.Time) int {",
    "\tfor k, b := range h.rateBuckets { _ = k; _ = b }",
    "\tfor k, b := range h.authRateBuckets { _ = k; _ = b }",
    "}",
  ].join("\n"),
  pairingGo: "const deviceCodeTTL = 300 * time.Second\nconst ingestTokenTTL = 24 * time.Hour",
  oauthGo: 'const DefaultSessionTTL = 24 * time.Hour\ncfg.Scopes = []string{"openid"}',
  authHttpGo: 'type publicSessionUser struct {\n Provider string `json:"provider"`\n Handle string `json:"handle"`\n}',
  clipOpsGo: "const defaultClipTTL = 30 * 24 * time.Hour",
  blocksGo: "const BlockRetention = 90 * 24 * time.Hour",
  clipsHttpGo: "if !origin.meta.Retention.AllowClips {",
  caddyfile: "mudcast.org {\n\treverse_proxy 127.0.0.1:8787\n}",
  envExample: "MUDCAST_SESSION_SECRET=\n",
};

test("Go-defaults fixture: clean set passes; each drift is detected", () => {
  assert.deepEqual(goDefaultFindings(goodGo), []);
  const drift = (patch, re) => {
    const findings = goDefaultFindings({ ...goodGo, ...patch });
    assert.ok(findings.some((f) => re.test(f)), `${re} in ${JSON.stringify(findings)}`);
  };
  drift({ hubGo: "const DefaultEndedStreamTTL = time.Hour" }, /ended viewerless/);
  drift({ httpGo: goodGo.httpGo.replace("15 * time.Minute", "5 * time.Minute") }, /idle IP/);
  drift({ httpGo: goodGo.httpGo.replace("authRateBuckets", "otherMap").replaceAll("authRateBuckets", "otherMap") }, /OAuth map/);
  drift({ pairingGo: goodGo.pairingGo.replace("300 * time.Second", "10 * time.Minute") }, /pairing/);
  drift({ oauthGo: 'cfg.Scopes = []string{"openid profile"}' }, /Google/);
  drift({ authHttpGo: goodGo.authHttpGo.replace('json:"handle"', 'json:"avatar_url"') }, /avatar_url/);
  drift({ clipOpsGo: "const defaultClipTTL = 72 * time.Hour" }, /clips/);
  drift({ blocksGo: "const BlockRetention = 30 * 24 * time.Hour" }, /moderation/);
  drift({ envExample: "MUDCAST_CLIP_TTL_HOURS=0\n" }, /CLIP_TTL/);
});

test("real repository source defaults match the hosted policy", () => {
  assert.deepEqual(sourceFindings(), []);
});
