// Read event data as JSON. Never interpolate a PR title or body into a shell.
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

export function violations({ title, body, user }) {
  if (user?.type === "Bot" && ["dependabot[bot]", "renovate[bot]"].includes(user.login)) return [];
  const errors = [];
  if (!/^(feat|fix|docs|test|refactor|chore|ci|build|perf|style|revert)(\([\w./-]+\))?!?: \S/.test(title)) {
    errors.push("Use a conventional PR title, for example docs: explain the pairing flow");
  }
  const text = (body ?? "").replace(/<!--[\s\S]*?-->/g, "");
  const choices = [...text.matchAll(/^\s*- \[x\] (Docs updated|No doc impact because):[ \t]*(.*)$/gim)];
  if (choices.length !== 1 || !/[\p{L}\p{N}]/u.test(choices[0][2].replace(/\(files\/pages\)/gi, ""))) {
    errors.push("Check exactly one: - [x] Docs updated: <files> or - [x] No doc impact because: <reason>");
  }
  return errors;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const pr = JSON.parse(readFileSync(process.env.GITHUB_EVENT_PATH, "utf8")).pull_request;
  for (const message of violations(pr)) {
    console.error(message);
    process.exitCode = 1;
  }
}
