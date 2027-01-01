import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// Source-contract tests for MudsView / ClipsView / DevKitView / RecentClipsGrid
// after converting their .btn-styled actions to the shared adapted
// shadcn-svelte Button. Follows the pattern in ../utils.test.mjs: the repo
// has no DOM test renderer installed, so these pin the shipped markup
// contract (handlers, disabled state, hrefs, aria labels, empty states)
// instead of mounting components. Run with:
//   node --test apps/web/src/lib/components/views-button.test.mjs

const read = (rel) => readFileSync(new URL(rel, import.meta.url), "utf8");
const muds = read("MudsView.svelte");
const clips = read("ClipsView.svelte");
const devkit = read("DevKitView.svelte");
const grid = read("RecentClipsGrid.svelte");
const sharedButton = read("ui/button/Button.svelte");
const tokens = read("../../styles/tokens.css");

function sliceBetween(text, startMarker, endMarker) {
  const start = text.indexOf(startMarker);
  assert.notEqual(start, -1, `missing start marker: ${startMarker}`);
  const end = text.indexOf(endMarker, start + startMarker.length);
  assert.notEqual(end, -1, `missing end marker after ${startMarker}: ${endMarker}`);
  return text.slice(start, end);
}

const buttonCount = (source) => (source.match(/<Button\b/g) || []).length;
const communityCount = (source) => (source.match(/href="\/docs\/community\/"/g) || []).length;

describe("shared Button contract the views rely on", () => {
  it("default variant adds the primary classes; ghost adds only the caller's class", () => {
    assert.match(sharedButton, /variant === "default" && "btn btn-primary"/);
    // Native button branch keeps type/disabled so keyboard + form semantics hold.
    assert.match(sharedButton, /\{type\}/);
    assert.match(sharedButton, /\{disabled\}/);
  });

  it("anchor branch removes href and focusability when disabled", () => {
    assert.match(sharedButton, /href=\{disabled \? undefined : href\}/);
    assert.match(sharedButton, /tabindex=\{disabled \? -1 : undefined\}/);
  });

  it("all four views import the shared Button", () => {
    for (const source of [muds, clips, devkit, grid]) {
      assert.ok(source.includes('import Button from "./ui/button/Button.svelte";'));
    }
  });

  it("converts only the .btn-styled actions (counts pin the inventory)", () => {
    assert.equal(buttonCount(muds), 5); // Refresh, Retry, Verify, Play, Watch Live
    assert.equal(buttonCount(clips), 3); // Load local, Refresh, Retry
    assert.equal(buttonCount(devkit), 4); // Docs, Copy Markdown, Copy HTML, Copy Embed
    assert.equal(buttonCount(grid), 2); // Play Clip, Share
  });

  it("leaves no raw native element carrying the shared .btn classes", () => {
    for (const source of [muds, clips, devkit, grid]) {
      assert.doesNotMatch(source, /<(button|a)\b[^>]*class="btn(?:\s|")/);
    }
  });

  it("adds no new animation CSS; global reduced-motion still covers .btn", () => {
    for (const source of [muds, clips, grid]) {
      assert.doesNotMatch(source, /@keyframes|animation:/);
    }
    assert.doesNotMatch(devkit, /@keyframes|animation:/);
    assert.match(tokens, /@media \(prefers-reduced-motion: reduce\)/);
  });
});

describe("MudsView Button conversion", () => {
  it("keeps Refresh secondary, focusable while loading, and Retry wired to refresh", () => {
    assert.match(muds, /<Button variant="ghost" class="btn" aria-disabled=\{loading\} onclick=\{onRefreshMuds\}>/);
    assert.match(muds, /<Button variant="ghost" class="btn btn-sm" onclick=\{onRefreshMuds}>Retry<\/Button>/);
  });

  it("keeps Verify Domain a native submit that stays focusable but inert while checking", () => {
    const verify = sliceBetween(muds, '<Button type="submit"', "</Button>");
    assert.match(verify, /<Button type="submit" class="btn-sm" aria-disabled=\{verifying\}>/);
    assert.match(muds, /if \(verifying\) return;/);
    assert.doesNotMatch(verify, /variant="ghost"/);
    assert.match(muds, /fetch\("\/v1\/muds\/verify"/);
  });

  it("keeps Play an external anchor and Watch Live labelled, with safe URL + badge paths", () => {
    assert.ok(muds.includes("safeHttpUrl(mud.play_url)"));
    assert.ok(muds.includes('aria-label={`Play ${mud.name || mud.domain}`}'));
    assert.match(muds, /<Button\s+href=\{playHref\}\s+class="btn-sm"\s+target="_blank"\s+rel="noopener noreferrer"/);
    assert.doesNotMatch(sliceBetween(muds, "target=\"_blank\"", "</Button>"), /variant="ghost"/);
    assert.match(muds, /onclick=\{\(\) => onWatchMud\(badgeSlug\)\}/);
    assert.ok(muds.includes("Watch live streams for"));
    assert.ok(muds.includes("/v1/muds/${encodeURIComponent(badgeSlug)}/badge.svg"));
  });

  it("offers the community guide only in the no-MUDs empty branch, not loading/error", () => {
    const emptyBranch = sliceBetween(muds, "{:else if !error}", "{:else}");
    assert.match(emptyBranch, /No MUDs listed yet/);
    assert.match(emptyBranch, /<a href="\/docs\/community\/">community guide<\/a>/);
    assert.equal(communityCount(muds), 1);
    assert.match(muds, /\.empty-msg a \{\s+color: var\(--accent-hover\);/s);
  });
});

describe("ClipsView Button conversion", () => {
  it("keeps Load local .mcast (icon + label) secondary and Refresh focusable while loading", () => {
    const load = sliceBetween(clips, "onOpenLocalReplay", "</Button>");
    assert.match(load, /Load local \.mcast/);
    assert.match(load, /aria-hidden="true"/);
    assert.match(clips, /<Button variant="ghost" class="btn" aria-disabled=\{loading\} onclick=\{onRefresh\}>/);
    assert.match(clips, /<Button variant="ghost" class="btn btn-sm" onclick=\{onRefresh\}>Retry<\/Button>/);
  });

  it("forwards to RecentClipsGrid, with rows one level below the page heading", () => {
    assert.match(
      clips,
      /<RecentClipsGrid\s+\{clips\}\s+\{selectedClipId\}\s+\{replayActive\}\s+headingLevel=\{2\}\s+\{onPlayClip\}\s+\{onAnnounce\}\s+\/>/s,
    );
  });
});

describe("DevKitView Button conversion", () => {
  it("keeps Read Full Docs a secondary anchor to /docs/", () => {
    assert.match(devkit, /<Button variant="ghost" class="btn" href="\/docs\/">Read Full Docs<\/Button>/);
  });

  it("keeps Copy Markdown primary and Copy HTML/Embed secondary, feedback text intact", () => {
    assert.match(devkit, /<Button\s+class="btn-sm"\s+onclick=\{\(\) => copySnippet\("markdown", markdownSnippet\)\}/);
    assert.match(devkit, /<Button\s+variant="ghost"\s+class="btn btn-sm"\s+onclick=\{\(\) => copySnippet\("html", htmlSnippet\)\}/);
    assert.match(devkit, /<Button\s+variant="ghost"\s+class="btn btn-sm"\s+onclick=\{\(\) => copySnippet\("embed", embedSnippet\)\}/);
    assert.match(devkit, /copiedKind === "markdown" \? "Copied!"/);
  });

  it("preserves badge URL building, snippet sources, and the native radio style picker", () => {
    assert.ok(devkit.includes("/v1/muds/${encodeURIComponent(sanitizedSlug)}/badge.svg${badgeQuery}"));
    assert.match(devkit, /params\.set\("style", styleChoice\)/);
    assert.match(devkit, /params\.set\("label", trimmedLabel\)/);
    assert.match(devkit, /type="radio"[^>]*bind:group=\{styleChoice\}/s);
  });

  it("adds one subtle community-guide note in the Admin Quick Start panel", () => {
    const checklist = sliceBetween(devkit, 'class="checklist"', "</aside>");
    assert.match(checklist, /<a href="\/docs\/community\/">community guide<\/a>/);
    assert.equal(communityCount(devkit), 1);
    assert.match(devkit, /\.community-note a \{\s+color: var\(--accent-hover\);/s);
  });
});

describe("RecentClipsGrid Button conversion", () => {
  it("keeps Play Clip primary only while current, with aria-current, same handler", () => {
    assert.match(grid, /variant=\{isCurrent \? "default" : "ghost"\}/);
    assert.match(grid, /class=\{isCurrent \? "btn-sm" : "btn btn-sm"\}/);
    assert.match(grid, /aria-current=\{isCurrent \|\| undefined\}/);
    assert.match(grid, /isCurrent \? "Playing" : "Play Clip"/);
    assert.match(grid, /onclick=\{\(\) => onPlayClip\(clip\.clip_id\)\}/);
  });

  it("keeps Share secondary with its copy-link label and share URL", () => {
    assert.match(grid, /<Button\s+variant="ghost"\s+class="btn btn-sm"\s+onclick=\{\(\) => shareClip\(clip\)\}/);
    assert.ok(grid.includes("aria-label={`Copy share link for ${clip.title || clip.clip_id}`}"));
    assert.ok(grid.includes("window.location.origin}/clip/${encodeURIComponent(clip.clip_id)}"));
    assert.match(grid, /copiedId === clip\.clip_id \? "Copied!"/);
  });

  it("preserves limit slicing and keeps the thumbnail a native (non-.btn) button", () => {
    assert.match(grid, /clips\.slice\(0, limit\)/);
    assert.match(grid, /<button[^>]*class="clip-thumb-btn\b/s);
  });

  it("offers the community guide once in the empty state, keeping the Save Clip guidance", () => {
    const empty = sliceBetween(grid, 'class="clips-empty"', "{:else}");
    assert.match(empty, /<strong>Review clip<\/strong>.*<strong>Save Clip<\/strong>/);
    assert.match(empty, /<a href="\/docs\/community\/">community guide<\/a>/);
    assert.equal(communityCount(grid), 1);
    assert.match(grid, /\.empty-msg a \{\s+color: var\(--accent-hover\);/s);
  });
});
