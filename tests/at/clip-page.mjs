// The shared clip page (/clip/{id}), filled from the hub's Go template without a hub.
import { readFile } from "node:fs/promises";

const hub = (f) => readFile(new URL(`../../internal/hub/${f}`, import.meta.url), "utf8");

/** Values go in the order clips_http.go passes them; all are synthetic. */
export async function clipPage() {
  const src = await hub("clips_http.go");
  const start = src.indexOf("`<!doctype html>") + 1;
  // The visibility note (empty for a public clip) follows the broadcaster line.
  const vals = ["t", "t", "d", "u", "c", "t", "d", "c", await hub("clip_chrome.css"), await hub("clip_chrome_header.html"),
    "Synthetic clip", "Synth MUD", "tester", "", "/v1/clips/clip1.mcast", "clip1", await hub("clip_chrome_footer.html")];
  return src.slice(start, src.indexOf("`", start))
    .replace(/%s/g, () => vals.shift() ?? "").replace("%q", '"/v1/clips/clip1.mcast"').replace(/%%/g, "%");
}
