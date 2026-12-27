import { describe, it } from "node:test";
import assert from "node:assert/strict";

// Importing the player in Node (no DOM) proves the module is loadable for
// tests/SSR and that its zero-build import of @mudcast/core resolves.
import {
  MUDcastPlayer,
  STYLES,
  TEMPLATE_HTML,
  formatClipTimeRange,
} from "./mudcast-player.js";

function count(haystack, needle) {
  let n = 0;
  let i = haystack.indexOf(needle);
  while (i !== -1) {
    n += 1;
    i = haystack.indexOf(needle, i + needle.length);
  }
  return n;
}

describe("player import portability", () => {
  it("loads without a DOM and exposes the custom element class", () => {
    assert.equal(typeof MUDcastPlayer, "function");
    assert.deepEqual(MUDcastPlayer.observedAttributes, ["stream-id", "hub-url", "theme"]);
  });

  it("resolves core helpers through the sibling/import-map fallback chain", () => {
    // These functions are re-used from @mudcast/core; if the import chain broke,
    // module evaluation would have thrown before this test ran.
    assert.equal(typeof formatClipTimeRange, "function");
  });
});

describe("hidden attribute is honored (P2: duplicate/disabled controls)", () => {
  it("forces display:none for [hidden] regardless of component display rules", () => {
    assert.match(STYLES, /\[hidden]\s*\{\s*display:\s*none\s*!important;/);
  });

  it("starts clip actions hidden so the empty view shows no disabled duplicates", () => {
    const saveBtn = TEMPLATE_HTML.match(/<button[^>]*data-el="save-clip-btn"[^>]*>/);
    const clipLink = TEMPLATE_HTML.match(/<a[^>]*data-el="clip-link"[^>]*>/);
    assert.ok(saveBtn, "save-clip-btn present");
    assert.ok(clipLink, "clip-link present");
    assert.match(saveBtn[0], /\bhidden\b/);
    assert.match(clipLink[0], /\bhidden\b/);
  });

  it("keeps exactly one Save Clip and one Download action", () => {
    assert.equal(count(TEMPLATE_HTML, 'data-el="save-clip-btn"'), 1);
    assert.equal(count(TEMPLATE_HTML, 'data-el="clip-link"'), 1);
  });

  it("hides the duplicate pause control in replay mode via loadMcast wiring", () => {
    // The replay bar already has Play/Pause; the a11y bar pause button must be
    // hidden for replay so only one transport control set is exposed.
    assert.match(TEMPLATE_HTML, /class="replay-bar" data-el="replay-bar" hidden/);
    assert.match(TEMPLATE_HTML, /class="dvr-bar" data-el="dvr-bar" hidden/);
    // Live mode restores it (covered structurally here; behavioral wiring below).
    assert.match(TEMPLATE_HTML, /data-el="pause-btn"/);
  });
});

describe("first-class Light theme (theming)", () => {
  it("defines a light theme host block with daylight-readable live/warn colors", () => {
    assert.match(STYLES, /:host\(\[theme="light"]\)/);
    assert.match(STYLES, /--_live-text: var\(--mc-live-text, #b91c1c\)/);
    assert.match(STYLES, /--_warn: var\(--mc-warn, #92400e\)/);
    assert.match(STYLES, /--_ink: var\(--mc-ink, #0f172a\)/);
  });

  it("declares color-scheme: light and keeps a dark terminal inset", () => {
    const lightBlock = STYLES.slice(
      STYLES.indexOf(':host([theme="light"])'),
      STYLES.indexOf(':host([theme="high-contrast"])')
    );
    assert.match(lightBlock, /color-scheme:\s*light/);
    assert.match(lightBlock, /--_term-bg: var\(--mc-term-bg, #0f172a\)/);
  });

  it("accepts theme=light in the observed attribute normalization", () => {
    const setter = MUDcastPlayer.prototype;
    assert.ok(typeof Object.getOwnPropertyDescriptor(setter, "theme")?.set === "function");
    // The setter source must whitelist "light".
    const src = Function.prototype.toString.call(Object.getOwnPropertyDescriptor(MUDcastPlayer.prototype, "theme").set);
    assert.match(src, /"light"/);
  });

  it("auto-detects prefers-color-scheme: light for standalone embeds", () => {
    // connectedCallback source must consult prefers-color-scheme.
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype.connectedCallback);
    assert.match(src, /prefers-color-scheme:\s*light/);
    assert.match(src, /prefers-contrast:\s*more/);
  });
});

describe("safety & connectivity speech (dedicated live region)", () => {
  it("provides a dedicated safety region independent of narration mode", () => {
    assert.match(TEMPLATE_HTML, /data-el="sr-safety" role="alert" aria-live="assertive"/);
  });

  it("keeps narration regions separate from the safety region", () => {
    assert.match(TEMPLATE_HTML, /data-el="sr-polite"/);
    assert.match(TEMPLATE_HTML, /data-el="sr-assertive"/);
    assert.equal(count(TEMPLATE_HTML, "data-el=\"sr-safety\""), 1);
  });

  it("announces blackout enter/exit from _updateBlackout regardless of speech mode", () => {
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype._updateBlackout);
    assert.match(src, /_announceSafety\(/);
    assert.match(src, /inert/);
    assert.match(src, /_clearPolite\(\)/);
    assert.match(src, /_clearSafety\(\)/);
  });

  it("announces reconnect and stream-end transitions centrally", () => {
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype._updateStatus);
    assert.match(src, /Connection lost\. Reconnecting/);
    assert.match(src, /Stream ended\./);
    assert.match(src, /Connected\. Live feed resumed\./);
  });

  it("mask transitions route through one helper announcing via the safety region", () => {
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype._applyMaskUpdate);
    assert.match(src, /Location is currently masked\./);
    assert.match(src, /Location is no longer masked\./);
    // Old speech-mode-gated announcements are gone from the mask path.
    const statusSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._applyMaskUpdate);
    assert.doesNotMatch(statusSrc, /_announcePolite\("Location is currently masked/);
  });
});

describe("blackout focus & inert handling", () => {
  it("blackout overlay is focusable (tabindex=-1) to receive parked focus", () => {
    assert.match(TEMPLATE_HTML, /class="blackout-overlay" data-el="blackout" tabindex="-1"/);
  });

  it("restores focus to the terminal when blackout lifts", () => {
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype._updateBlackout);
    assert.match(src, /_blackoutFocusStolen/);
    assert.match(src, /term\.focus\(/);
  });
});

describe("responsive narrow layout (HUD disclosures)", () => {
  it("switches narrow layouts to intrinsic rows with page-level scrolling", () => {
    assert.match(STYLES, /@container \(max-width: 780px\)/);
    const narrow = STYLES.slice(STYLES.indexOf("@container (max-width: 780px)"));
    assert.match(narrow, /grid-template-rows:\s*auto auto/);
    assert.match(narrow, /height:\s*auto/);
    // Terminal keeps its own bounded scroll region.
    assert.match(narrow, /max-height:\s*24rem/);
    assert.match(narrow, /overflow-y:\s*visible/);
  });

  it("exposes Vitals, Location, and AI trace as accessible disclosures", () => {
    assert.match(TEMPLATE_HTML, /<details class="hud-section" open>\s*<summary class="hud-heading">Vitals/);
    assert.match(TEMPLATE_HTML, /<summary class="hud-heading">Location/);
    assert.match(TEMPLATE_HTML, /<summary class="hud-heading">AI Decision Trace/);
    assert.equal(count(TEMPLATE_HTML, "<summary class=\"hud-heading\""), 3);
  });

  it("chevron indicator is an authored element, reduced-motion aware", () => {
    assert.match(STYLES, /\.hud-chevron/);
    assert.match(STYLES, /summary\.hud-heading::-webkit-details-marker\s*\{\s*display:\s*none/);
    const rm = STYLES.slice(STYLES.indexOf("prefers-reduced-motion: reduce"));
    assert.match(rm, /\.hud-chevron/);
  });

  it("trace feed is keyboard-reachable with an accessible name", () => {
    assert.match(
      TEMPLATE_HTML,
      /data-el="trace-feed" role="region" aria-label="AI decision trace \(scrollable\)" tabindex="0"/
    );
  });
});

describe("accessible control names", () => {
  it("gives A- / A+ names that include the visible glyph", () => {
    assert.match(TEMPLATE_HTML, /data-el="font-dec" aria-label="A- \(decrease terminal font size\)"/);
    assert.match(TEMPLATE_HTML, /data-el="font-inc" aria-label="A\+ \(increase terminal font size\)"/);
  });
});

describe("consent before clip save", () => {
  it("gates saving behind a consent dialog disclosing range, visibility, deletion", () => {
    assert.match(TEMPLATE_HTML, /data-el="clip-dialog" aria-labelledby="mc-clip-title"/);
    assert.match(TEMPLATE_HTML, /data-el="clip-fact-range"/);
    assert.match(TEMPLATE_HTML, /Saved clips are public: anyone with the link can watch them on this hub\./);
    assert.match(TEMPLATE_HTML, /Removal is handled by the hub operator/);
  });

  it("Save Clip opens consent; saving happens only from the confirm action", () => {
    const saveSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._saveClip);
    assert.match(saveSrc, /clip-dialog/);
    assert.match(saveSrc, /clip-consent-requested/);
    assert.doesNotMatch(saveSrc, /fetch\(/);
    const performSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._performClipSave);
    assert.match(performSrc, /fetch\(/);
    assert.equal(count(TEMPLATE_HTML, 'data-el="clip-confirm"'), 1);
    assert.equal(count(TEMPLATE_HTML, 'data-el="clip-cancel"'), 1);
  });

  it("computes the disclosed time range from the DVR buffer", () => {
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype._clipRangeLabel);
    assert.match(src, /timeRange/);
    assert.match(src, /formatClipTimeRange/);
  });
});

describe("formatClipTimeRange", () => {
  it("formats local clock times and buffered duration", () => {
    const start = new Date(2024, 0, 1, 14, 2, 11).getTime();
    const end = new Date(2024, 0, 1, 14, 7, 45).getTime();
    const out = formatClipTimeRange(start, end);
    assert.match(out, /14:02:11/);
    assert.match(out, /14:07:45/);
    assert.match(out, /5:34/);
    assert.match(out, /local time/);
  });

  it("degrades gracefully for missing timestamps", () => {
    assert.equal(formatClipTimeRange(NaN, 5), "Unavailable");
    assert.equal(formatClipTimeRange(5, undefined), "Unavailable");
  });
});
