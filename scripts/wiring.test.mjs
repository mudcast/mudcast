// Every test suite and Go module in the tree must be reachable from a gate, so a
// new one cannot sit unrun. Static only: it reads the wiring, it runs nothing.
//   node --test scripts/wiring.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { basename, dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const read = (p) => readFileSync(join(root, p), "utf8");
// Host operations tooling with its own runbooks; not part of the release gates.
const OUTSIDE = ["ops/"];
const IGNORED = new Set(["node_modules", "dist", ".git", ".astro", ".skill-scratch", ".glassharbor-scratch"]);

function walk(dir, out = []) {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (IGNORED.has(e.name)) continue;
    const path = join(dir, e.name);
    if (e.isDirectory()) walk(path, out);
    else out.push(relative(root, path).replaceAll("\\", "/"));
  }
  return out;
}

const files = walk(root).filter((f) => !OUTSIDE.some((d) => f.startsWith(d)));
const makefile = read("Makefile");
// Comments do not run anything.
const commands = [makefile, read(".github/workflows/ci.yml"), read(".github/workflows/cli.yml")]
  .join("\n").split("\n").filter((l) => !/^\s*#/.test(l)).join("\n");

// package.json test scripts name their files relative to the package.
const packageTests = ["apps/web", "packages/client"].flatMap((dir) =>
  JSON.parse(read(`${dir}/package.json`)).scripts.test.split(/\s+/)
    .filter((w) => /\.test\.mjs$/.test(w)).map((w) => join(dir, w).replaceAll("\\", "/")));

// unittest discovers test_*.py in the named suite directory. A sibling
// directory (or a new nested suite) still needs its own registration.
const discovered = new Set([...commands.matchAll(
  /^\t\$\(PYTHON\) -I -B -m unittest discover -s (deploy\/[\w/-]+) -p 'test_\*\.py'$/gm,
)].map((m) => m[1]));

test("every JS and Python test file is run by make or CI", () => {
  const unrun = files.filter((f) => /\.test\.(mjs|sh)$|(^|\/)test_\w+\.py$/.test(f))
    .filter((f) => !(basename(f).startsWith("test_") && f.endsWith(".py") && discovered.has(dirname(f))))
    // release-rehearsal.test.sh is invoked by name from check-scripts.
    .filter((f) => !commands.includes(f) && !commands.includes(`bash ${f}`) && !packageTests.includes(f));
  assert.deepEqual(unrun, []);
});

test("the one install check outside the *.test.mjs pattern stays in cli.yml", () => {
  assert.ok(read(".github/workflows/cli.yml").includes(`node --test scripts/${basename("build-cli-install-check.mjs")}`));
});

test("every Go module is vetted and tested by a make target", () => {
  const modules = files.filter((f) => basename(f) === "go.mod").map((f) => dirname(f));
  for (const dir of modules) {
    // The root module runs in the recipe itself; the others after `cd <dir>`.
    const at = dir === "." ? "\\$\\(GO\\)" : `cd ${dir} && .*\\$\\(GO\\)`;
    for (const verb of ["vet", "test"])
      assert.match(makefile, new RegExp(`^\\t.*${at}.*\\b${verb}\\b.*\\./\\.\\.\\.`, "m"), `${dir}: go ${verb}`);
  }
});

test("every make prerequisite is a real target or file", () => {
  const rules = [...makefile.matchAll(/^([^\s#:=][^:=\n]*):(?!=)[ \t]*([^\n]*?)(?:[ \t]*##.*)?$/gm)];
  const targets = new Set(rules.flatMap((r) => r[1].split(/\s+/)));
  const unknown = rules.flatMap((r) => r[2].split(/\s+/))
    // Skip empty words, variables and target-specific assignments (`release: VAR = 1`).
    .filter((w) => /^[a-z][a-z0-9-]*$/.test(w) && !targets.has(w))
    .filter((w) => !makefile.match(new RegExp(`^\\S+: [A-Z_]+ = .*\\b${w}\\b`, "m")));
  assert.deepEqual(unknown, []);
});

test("release reaches the integration kit and CI runs it", () => {
  assert.match(makefile, /^check: .*\btest-kit\b/m);
  assert.match(makefile, /^release: check\b/m);
  assert.match(read(".github/workflows/ci.yml"), /run: make test-kit$/m);
});

test("contribution checks stay connected to CI and release", () => {
  const ci = read(".github/workflows/ci.yml");
  for (const [parent, target] of [["check", "fmt-check"], ["check", "check-scripts"], ["release", "verify-server"]]) {
    assert.match(makefile, new RegExp("^" + parent + ": .*?\\b" + target + "\\b", "m"));
    assert.match(ci, new RegExp("^ +(?:- )?run: make .*?\\b" + target + "\\b", "m"));
  }
  const policy = read(".github/workflows/pr-policy.yml");
  assert.match(policy, /^ +types: .+\bedited\b/m);
  assert.match(policy, /^ +- run: node scripts\/pr-policy\.mjs$/m);
});
