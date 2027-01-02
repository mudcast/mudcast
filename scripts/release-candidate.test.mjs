// Policy tests for .github/workflows/release-candidate.yml and the operator
// docs that describe it. Run with:
//   node --test scripts/release-candidate.test.mjs
// Offline, stdlib only. These tests assert the workflow's safety boundaries
// (manual-only, read-only token, no publish/deploy/secrets, real commands);
// they do not prove a release passes — that is `make release` evidence.
import { spawnSync } from "node:child_process";
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const read = (p) => readFileSync(join(root, p), "utf8");
const wf = read(".github/workflows/release-candidate.yml");
const lines = wf.split("\n");

test("candidate workflow is manual-only and keeps ci/cli boundaries", () => {
  assert.match(wf, /^on:\n {2}workflow_dispatch:/m, "workflow_dispatch trigger");
  for (const trigger of ["push:", "pull_request:", "schedule:", "release:"])
    assert.doesNotMatch(wf, new RegExp(`^ {2}${trigger}`, "m"), `no ${trigger} trigger`);
  assert.doesNotMatch(wf, /\$\{\{\s*github\.event\b/, "no github.event payload in expressions");
  // Existing per-change workflows keep their own triggers; the candidate
  // workflow must not shadow them.
  for (const other of [".github/workflows/ci.yml", ".github/workflows/cli.yml"]) {
    const text = read(other);
    assert.match(text, /pull_request:/, `${other} stays the per-change gate`);
    assert.match(text, /contents: read/, `${other} stays read-only`);
  }
});

test("candidate workflow is unprivileged: read-only token, no secrets, no publish", () => {
  assert.match(wf, /^permissions:\n {2}contents: read$/m, "top-level contents: read");
  assert.doesNotMatch(wf, /contents:\s*write/, "no contents write");
  assert.doesNotMatch(wf, /\bsecrets\./, "no secret references");
  assert.doesNotMatch(wf, /id-token:|packages:\s*write|deploy-pages|environment:/, "no OIDC/packages/deploy grants");
  for (const forbidden of [
    "gh release", "npm publish", "docker push", "action-gh-release",
    "softprops", "scp-action", "ssh-action", "kubectl", "helm ",
  ])
    assert.ok(!wf.includes(forbidden), `no publish/deploy command: ${forbidden}`);
  assert.match(wf, /persist-credentials: false/, "checkout does not persist credentials");
  assert.match(wf, /cancel-in-progress: false/, "candidate runs are not silently cancelled");
  assert.match(wf, /timeout-minutes: \d+/, "bounded job runtime");
});

test("only output is a short-lived internal artifact, gated on success", () => {
  const uploads = lines.filter((l) => l.includes("actions/upload-artifact@"));
  assert.equal(uploads.length, 1, "exactly one artifact upload");
  assert.doesNotMatch(wf, /actions\/download-artifact@/, "single job: no artifact round-trip");
  assert.match(wf, /name: mudcast-release-candidate-\$\{\{ inputs\.version_label \}\}/, "artifact named for the label");
  assert.match(wf, /if-no-files-found: error/, "missing staging output fails the upload");
  assert.match(wf, /retention-days: 30/, "evidence expiry is explicit");
  assert.match(wf, /if: success\(\)/, "no candidate artifact from a failed run");
  for (const path of ["dist/web", "dist/packages", "dist/bin", "dist/cli", "dist/manifest.json", "candidate-evidence"])
    assert.ok(wf.includes(path), `artifact includes ${path}`);
});

test("inputs reach shell only through env, and the label is validated", () => {
  for (const line of lines) {
    if (!line.includes("${{ inputs.")) continue;
    assert.match(line, /name:|if:|VERSION_LABEL:|INCLUDE_CONTAINER:/,
      `input expression only outside run blocks: ${line.trim()}`);
  }
  assert.match(wf, /type: boolean/, "container toggle is a boolean input");
  const guard = lines.find(line => line.includes('if [[ ! "$VERSION_LABEL" =~'));
  assert.ok(guard, "whole-label Bash validation");
  for (const [label, code] of [["v1.0-rc.1", 0], ["", 1], ["../bad", 1], ["ok\nother", 1], ["x".repeat(65), 1]]) {
    const result = spawnSync("bash", ["-c", guard + " exit 1; fi"], {env: {VERSION_LABEL: label}});
    assert.equal(result.status, code, JSON.stringify(label));
  }
});

test("workflow reuses existing real commands and anti-skip settings", () => {
  for (const cmd of [
    "make release 2>&1 | tee candidate-evidence/make-release.log",
    "node scripts/build-cli.mjs",
    "diff candidate-evidence/cli-SHA256SUMS.first dist/cli/SHA256SUMS",
    "make docker",
    "make rehearse 2>&1 | grep -Eo",
  ])
    assert.ok(wf.includes(cmd), cmd);
  assert.doesNotMatch(wf, /KEEP_EVIDENCE=1|cp -r .*candidate-evidence\/container/);
  assert.match(wf, /REQUIRE_INTEGRATED: "1"/, "missing client SDK fails");
  assert.match(wf, /REQUIRE_BROWSER: "1"/, "skipped browser suite fails");
  assert.match(wf, /go-version-file: go\.mod/, "Go version from go.mod, as in ci.yml");
  assert.match(wf, /node-version: 22/, "Node 22, as in ci.yml/cli.yml");
  // The rehearsal image tag must match `make docker` or the step rehearses nothing.
  assert.ok(read("Makefile").includes("docker build -t mudcast/mudcast:local "), "Makefile image tag");
  assert.ok(wf.includes("make docker"), "workflow builds that same tag");
});

test("release and CI run the strict staged-site browser gate", () => {
  const make = read("Makefile");
  assert.match(make, /^release: .*\bsmoke test-staged-site\b/m, "release gates the final staged tree");
  assert.match(make, /^test-staged-site:.*\n\tMUDCAST_DIST="\$\(DIST\)" REQUIRE_BROWSER=1 .*browser-gate\.mjs apps\/web\/tests\/site\.browser\.test\.mjs$/m);
  const ci = read(".github/workflows/ci.yml");
  assert.ok(ci.indexOf("make test-staged-site") > ci.indexOf("make cli downloads"), "CI gates after staging");
  // An unstaged tree must fail the gate, not skip through it.
  const gate = spawnSync(process.execPath, ["scripts/browser-gate.mjs", "apps/web/tests/site.browser.test.mjs"], {
    cwd: root,
    encoding: "utf8",
    timeout: 120000,
    env: { ...process.env, REQUIRE_BROWSER: "1", MUDCAST_DIST: join(root, "no-such-dist") },
  });
  assert.equal(gate.status, 1, gate.stdout);
  assert.match(gate.stderr, /skipped with REQUIRE_BROWSER=1/);
});

test("release and CI run the accessibility suite on the staged build, once", () => {
  const make = read("Makefile");
  // Pinned strict like test-staged-site: a missing browser must fail, not skip.
  assert.match(make, /^test-a11y:.*\n\tREQUIRE_BROWSER=1 .*browser-gate\.mjs tests\/at\/a11y\.browser\.test\.mjs tests\/at\/surfaces\.browser\.test\.mjs tests\/at\/pairing\.browser\.test\.mjs apps\/web\/tests\/demo\.browser\.test\.mjs docs\/guides\.browser\.test\.mjs$/m);
  const release = make.split("\n").find((l) => l.startsWith("release:") && l.includes("test-staged-site"));
  assert.ok(release, "release prerequisite line");
  assert.ok(release.indexOf("test-a11y") > release.indexOf("site"), "a11y runs after the site build it tests");
  assert.ok(release.indexOf("test-a11y") < release.indexOf("smoke"), "a11y runs before smoke and downloads staging");
  const ci = read(".github/workflows/ci.yml");
  // One make invocation builds web once: staged by `site`, then tested by `test-a11y`.
  assert.ok(ci.includes("run: make site test-a11y"), "CI builds once and tests that build");
  assert.doesNotMatch(ci, /run: make test-a11y/, "no second invocation rebuilding web");
  assert.ok(ci.lastIndexOf("playwright@1.49.1 install") < ci.indexOf("make site test-a11y"), "site-job browser installed before the a11y suite needs it");
  assert.ok(ci.indexOf("make test-staged-site") > ci.indexOf("make cli downloads"), "staged-site gate still runs last");
});

test("every action is pinned to a major version, none floating", () => {
  const uses = [...wf.matchAll(/uses:\s*(\S+)/g)].map((m) => m[1]);
  assert.ok(uses.length >= 4, "expected checkout/setup/upload actions");
  for (const u of uses) assert.match(u, /@v\d+$/, `pinned major version: ${u}`);
});

test("evidence assembly names what was not run", () => {
  for (const phrase of [
    "NOT published, tagged, signed, pushed, or deployed",
    "they are not signatures",
    "NOT RUN in this workflow",
    "Search make-release.log for SKIP",
    "not run on their target operating systems",
    "blind-player accessibility sign-off",
    "independent-implementation protocol freeze evidence",
  ])
    assert.ok(wf.includes(phrase), phrase);
});

test("docs describe the candidate workflow without claiming publication", () => {
  const release = read("docs/RELEASE.md");
  const launch = read("docs/LAUNCH.md");
  for (const phrase of ["release-candidate", "workflow_dispatch", "make rehearse", "not a signature"])
    assert.ok(release.toLowerCase().includes(phrase.toLowerCase()), `RELEASE.md: ${phrase}`);
  assert.match(launch, /not launched/, "LAUNCH.md keeps the not-launched state");
  assert.match(launch, /independent implementation/, "v1 freeze gate kept");
  assert.match(launch, /Blind-player sign-off is still pending/, "accessibility gate kept");
  assert.match(launch, /-read-only/, "rollback hold kept");
  assert.doesNotMatch(launch, /MCSP v1(\.0)? (is )?(released|stable|frozen)/i, "no v1 claim");
});

test("RELEASE.md install commands match the real staged versions", () => {
  const release = read("docs/RELEASE.md");
  const cliVersion = read("cmd/mudcast/main.go").match(/^const version = "([^"]+)"$/m)[1];
  const clientVersion = JSON.parse(read("packages/client/package.json")).version;
  assert.ok(release.includes(`npm install -g --offline ./mudcast-${cliVersion}.tgz`), "exact global CLI command");
  assert.ok(release.includes(`npm install --offline ./mudcast-client-${clientVersion}.tgz`), "exact local SDK command");
  assert.ok(release.includes("no Node.js either"), "native route needs no Node");
  for (const line of release.split("\n"))
    if (line.includes("npm install -g"))
      assert.ok(!line.includes(`mudcast-client-${clientVersion}.tgz`), `never a global SDK install: ${line}`);
});
