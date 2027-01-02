import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { violations } from "./pr-policy.mjs";

test("PR title and documentation declaration accept either explained choice", () => {
  const title = "fix(hub): preserve delay";
  const body = "- [x] Docs updated: docs/RELEASE.md";
  assert.deepEqual(violations({ title, body }), []);
  const reason = "- [X] No doc impact because: test only";
  assert.deepEqual(violations({ title, body: reason }), []);
  assert.equal(violations({ title: "misc", body }).length, 1);
  for (const invalid of [null, "- [x] Docs updated: ____ (files/pages)", "- [x] No doc impact because: ____",
    "<!-- " + body + " -->", body + "\n" + reason, "- [ ] Docs updated: README.md"]) {
    assert.equal(violations({ title, body: invalid }).length, 1);
  }
});

const read = path => readFileSync(path, "utf8");
function checkPackage(name, pkg, coreVersion) {
  assert.equal(pkg.type, "module", name);
  const allowed = name === "player" ? { "@mudcast/core": coreVersion } : {};
  assert.deepEqual(pkg.dependencies ?? {}, allowed, name + ": unexpected runtime dependency or core version");
  for (const key of ["optionalDependencies", "peerDependencies", "bundleDependencies", "bundledDependencies"]) {
    assert.equal(Object.keys(pkg[key] ?? {}).length, 0, name + ": unexpected " + key);
  }
}

test("portable web packages keep their runtime dependency budget", () => {
  const version = JSON.parse(read("packages/core/package.json")).version;
  for (const name of ["core", "player", "client"]) {
    checkPackage(name, JSON.parse(read("packages/" + name + "/package.json")), version);
  }
  assert.throws(() => checkPackage("core", { type: "module", dependencies: { tracker: "1" } }));
});

// Check literal URLs in runtime sources. Fixture and guide URLs are allowed.
const hosted = /\/\/(?:[a-z0-9-]+\.)*mudcast\.org(?=[:/?#\s"'\x60]|$)/i;
test("portable SDKs and player do not hardcode hosted endpoints", () => {
  assert.match("wss://watch.mudcast.org/v1", hosted);
  assert.doesNotMatch("https://mudcast.org.example/", hosted);
  for (const dir of ["sdk/go", "packages/core", "packages/player", "packages/client"]) {
    for (const file of readdirSync(dir, {recursive: true})) {
      if (/(^|[\\/])(node_modules|dist|testdata|examples?)([\\/]|\.)|_test\.go$|\.test\.m?js$/.test(file)) continue;
      if (!/\.(go|m?js)$/.test(file)) continue;
      const path = dir + "/" + file;
      assert.ok(!hosted.test(read(path)), path + ": take the hub URL from the caller");
    }
  }
});
