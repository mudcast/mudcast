import { after, describe, it } from "node:test";
import assert from "node:assert/strict";

// Importing the player in Node (no DOM) proves the module is loadable for
// tests/SSR and that its zero-build import of @mudcast/core resolves.
import {
  MUDcastPlayer,
  STYLES,
  TEMPLATE_HTML,
  carrySgr,
  clipHostLabel,
  clipLinkFor,
  clipSavedLabel,
  clipVisibilityRule,
  clipWindowRule,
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
    // A host taking over the clip controls must reach the player (F5).
    assert.deepEqual(MUDcastPlayer.observedAttributes, [
      "stream-id",
      "hub-url",
      "theme",
      "external-clip-controls",
    ]);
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

  it("shows the overlay before withdrawing an open consent, so focus can land on it (F2)", () => {
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype._updateBlackout);
    const shown = src.indexOf("overlay.hidden = !isBlackout");
    const withdrawn = src.indexOf("_cancelClipSave(\"blackout\")");
    assert.ok(shown !== -1 && withdrawn !== -1);
    assert.ok(shown < withdrawn, "overlay visible first; a hidden element cannot take focus");
    // wasBlackout is read before the overlay changes, or every call would look like an entry.
    assert.ok(src.indexOf("wasBlackout = !overlay.hidden") < shown);
  });

  it("speaks a withdrawn clip with the blackout entry, after it, instead of wiping it (F3)", () => {
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype._updateBlackout);
    const cleared = src.lastIndexOf("_clearAssertive()");
    const spoken = src.indexOf("_clipCancelNotice(withdrawn)");
    assert.ok(cleared !== -1 && spoken !== -1);
    assert.ok(cleared < spoken, "the notice is composed after the entry cleared the regions");
    // One safety announcement carries both, blackout first.
    assert.match(src, /withdrawn \? `\$\{blackoutNotice\} \$\{this\._clipCancelNotice\(withdrawn\)\}` : blackoutNotice/);
    // The visible notice does not repeat itself through the reply region on entry.
    assert.match(src, /_setClipFeedback\(this\._clipCancelNotice\(withdrawn\), \{ announce: !entering \}\)/);
    const feedbackSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._setClipFeedback);
    assert.match(feedbackSrc, /announce = true/);
    assert.match(feedbackSrc, /if \(announce\) this\._announceAssertive\(/);
  });
});

describe("responsive narrow layout (HUD disclosures)", () => {
  it("switches narrow layouts to intrinsic rows with page-level scrolling", () => {
    assert.match(STYLES, /@container \(max-width: 780px\)/);
    const narrow = STYLES.slice(STYLES.indexOf("@container (max-width: 780px)"));
    assert.match(narrow, /grid-template-rows:\s*auto auto auto auto/);
    assert.match(narrow, /height:\s*auto/);
    // Terminal keeps its own bounded scroll region.
    assert.match(narrow, /height:\s*clamp\(220px, 55dvh, 38rem\)/);
    assert.match(narrow, /overflow-y:\s*visible/);
  });

  it("exposes Location and AI trace as accessible disclosures", () => {
    assert.match(TEMPLATE_HTML, /<summary class="hud-heading">Location/);
    assert.match(TEMPLATE_HTML, /<summary class="hud-heading">AI Decision Trace/);
    assert.equal(count(TEMPLATE_HTML, "<summary class=\"hud-heading\""), 2);
  });

  it("labels character, opponent and vitals, all hidden until real data arrives", () => {
    assert.match(TEMPLATE_HTML, /data-el="character-section" hidden>\s*<h3 class="hud-heading">Character</);
    assert.match(TEMPLATE_HTML, /data-el="combat-section" hidden>\s*<h3 class="hud-heading">Opponent</);
    assert.match(TEMPLATE_HTML, /<section id="mc-vitals"[^>]*aria-label="Vitals" hidden>/);
    assert.match(TEMPLATE_HTML, /aria-controls="mc-hud mc-vitals"/);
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
  it("gates saving behind a consent dialog disclosing where, what, visibility and deletion", () => {
    assert.match(TEMPLATE_HTML, /data-el="clip-dialog" aria-labelledby="mc-clip-title"/);
    assert.match(TEMPLATE_HTML, /data-el="clip-fact-host"/);
    assert.match(TEMPLATE_HTML, /data-el="clip-fact-window"/);
    assert.match(TEMPLATE_HTML, /data-el="clip-fact-range"/);
    // The visibility fact is rendered per consent from the stream's visibility:
    // a public stream's clip is listed (F6); an unlisted stream's clip is not.
    assert.match(TEMPLATE_HTML, /<dt>Visibility<\/dt>\s*<dd data-el="clip-fact-visibility">—<\/dd>/);
    assert.match(clipVisibilityRule("public"), /^Saved clips are public: they are listed on the hub's Clips page, and anyone can watch or download them\.$/);
    assert.match(clipVisibilityRule("unlisted"), /^Unlisted, like the stream: anyone with the clip's link can watch or download it, but it is not listed on the hub's Clips page\. Anyone you share the link with can pass it on\.$/);
    assert.match(clipVisibilityRule(undefined), /^Saved clips are public/, "an older hub that names no visibility is public");
    const factsSrcVisibility = Function.prototype.toString.call(MUDcastPlayer.prototype._renderClipFacts);
    assert.match(factsSrcVisibility, /clipVisibilityRule\(consent\.visibility\)/);
    // The storing hub and the removal terms are rendered per consent, with the hub's host.
    const factsSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._renderClipFacts);
    assert.match(factsSrc, /the hub operator stores the clip and handles removal; contact them to delete it\./);
    assert.doesNotMatch(TEMPLATE_HTML, /anyone with the link can watch them on this hub/);
    // The player's own buffer is labelled as such, no longer as the clip's "Time range".
    assert.match(TEMPLATE_HTML, /<dt>Your player's buffer<\/dt>/);
    assert.doesNotMatch(TEMPLATE_HTML, /<dt>Time range<\/dt>/);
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

  it("computes the disclosed buffer range from the DVR buffer, and states the hub's window rule beside it", () => {
    const src = Function.prototype.toString.call(MUDcastPlayer.prototype._clipRangeLabel);
    assert.match(src, /timeRange/);
    assert.match(src, /formatClipTimeRange/);
    // The window rule comes from the broadcaster's retention choice, which the
    // player reads from the hub's metadata, never from its own buffer.
    const saveSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._saveClip);
    assert.match(saveSrc, /allow_vod/);
    assert.match(saveSrc, /hubHost/);
    assert.match(saveSrc, /_renderClipFacts/);
    const factsSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._renderClipFacts);
    assert.match(factsSrc, /clipWindowRule\(consent\.allowVod\)/);
  });

  it("says what the hub publishes without inventing a length the player cannot know", () => {
    const vod = clipWindowRule(true);
    assert.match(vod, /Everything the hub holds of this broadcast so far/);
    const window = clipWindowRule(false);
    assert.match(window, /hub's own recording/);
    assert.match(window, /hub operator sets how far back it goes/);
    assert.match(window, /about a minute on a default hub/);
    assert.match(window, /already left this player/);
    // Neither rule claims the player's buffer is the clip.
    for (const rule of [vod, window]) assert.doesNotMatch(rule, /buffered live feed|Time range/);
  });

  it("names the hub that stores the clip by host, and degrades safely", () => {
    assert.equal(clipHostLabel("https://hub.example:8443/base"), "hub.example:8443");
    assert.equal(clipHostLabel("https://mudcast.org"), "mudcast.org");
    assert.equal(clipHostLabel(""), "");
    assert.equal(clipHostLabel(null), "");
    assert.equal(clipHostLabel("not a url"), "not a url");
  });

  it("reports the duration the hub says it stored, when it says", () => {
    assert.equal(clipSavedLabel({ record: { duration_ms: 60_000 } }), "Clip saved (1:00 published)");
    assert.equal(clipSavedLabel({ record: { duration_ms: 4_323_000 } }), "Clip saved (1:12:03 published)");
    assert.equal(clipSavedLabel({ record: { duration_ms: 0 } }), "Clip saved");
    assert.equal(clipSavedLabel({}), "Clip saved");
    assert.equal(clipSavedLabel(null), "Clip saved");
    const performSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._performClipSave);
    assert.match(performSrc, /clipSavedLabel\(data\)/);
  });

  it("defines the close helper its own handlers call, so Cancel, Escape and Confirm cannot trap the dialog", () => {
    for (const name of ["_closeClipDialog", "_hideClipDialog", "_cancelClipSave", "_performClipSave"]) {
      assert.equal(typeof MUDcastPlayer.prototype[name], "function", name);
    }
    const cancelSrc = Function.prototype.toString.call(MUDcastPlayer.prototype._closeClipDialog);
    assert.match(cancelSrc, /_clipConsent = null/);
    assert.doesNotMatch(cancelSrc, /fetch\(/);
  });
});

// Drives the real clip-consent methods against a minimal stand-in for the
// element: no DOM, a scripted fetch, and recorded events and feedback.
describe("clip consent is bound to the reviewed stream", () => {
  const HUB = "https://hub.example";
  const OK = { ok: true, status: 201, json: async () => ({ clip_id: "abc123", clip_url: "/clip/abc123" }) };

  function standIn() {
    // Nodes record focus in player.shadowRoot.activeElement, as a shadow root does.
    let player;
    const focusedBy = (node) => {
      node.focus = function ({ preventScroll } = {}) {
        if (!this.disabled && !this.hidden) {
          player.shadowRoot.activeElement = this;
          player.focusCalls.push([this.name, preventScroll]);
        }
      };
      return node;
    };
    const node = (name) =>
      focusedBy({
        name,
        textContent: "",
        hidden: false,
        disabled: false,
        open: false,
        close() {
          this.open = false;
        },
      });
    player = {
      isConnected: true,
      shadowRoot: { activeElement: null },
      focusCalls: [],
      _mask: "none",
      _mode: "live",
      _activeStreamId: "stream-a",
      _activeHubUrl: HUB,
      _meta: { title: "Broadcast A", retention: { allow_clips: true } },
      _liveGeneration: 1,
      _clipConsent: null,
      _clipSave: null,
      _savingClip: false,
      _healthTimer: null,
      _client: null,
      _replayer: null,
      _els: {
        "save-clip-btn": node("save-clip-btn"),
        "clip-dialog": Object.assign(node("clip-dialog"), {
          showModal() {
            this.open = true;
            player.shadowRoot.activeElement = this.inner;
          },
          inner: null,
          contains(x) {
            return x === this.inner;
          },
        }),
        "clip-fact-stream": node("clip-fact-stream"),
        "clip-fact-host": node("clip-fact-host"),
        "clip-fact-window": node("clip-fact-window"),
        "clip-fact-range": node("clip-fact-range"),
        "clip-fact-visibility": node("clip-fact-visibility"),
        "load-file-btn": node("load-file-btn"),
        "keys-btn": node("keys-btn"),
        terminal: node("terminal"),
        blackout: node("blackout"),
        "clip-link": Object.assign(node("clip-link"), {
          removeAttribute() {},
          setAttribute() {},
        }),
        title: Object.assign(node("title"), { textContent: "Broadcast A" }),
      },
      _dvr: { timeRange: () => ({ startMs: 0, endMs: 60_000 }) },
      _external: false,
      events: [],
      feedback: [],
      // The clip-only double has no speech regions to reset on disconnect.
      _clearPolite() {},
      _clearAssertive() {},
      _clearSafety() {},
      hasAttribute(name) {
        return name === "external-clip-controls" && this._external;
      },
      dispatchEvent(e) {
        this.events.push(e);
      },
      _setClipFeedback(message, opts = {}) {
        this.feedback.push({ message, ...opts });
      },
    };
    player._els["clip-dialog"].inner = { name: "clip-cancel", focus() {} };
    for (const name of [
      "_clipBase",
      "_clipFocusAfterClose",
      "_clipAllowed",
      "_clipDialogOpen",
      "_hideClipDialog",
      "_emitClipSaveCancelled",
      "_closeClipDialog",
      "_cancelClipSave",
      "_clipCancelNotice",
      "_clipConsentValid",
      "_updateClipLink",
      "_applyExternalClipControls",
      "_saveClip",
      "_renderClipFacts",
      "_clipRangeLabel",
      "_performClipSave",
      "disconnect",
    ]) {
      player[name] = MUDcastPlayer.prototype[name];
    }
    return player;
  }

  // Scripted hub: every clip POST waits for the test to answer it, and rejects
  // like fetch does when its AbortSignal fires.
  function scriptedHub() {
    const calls = [];
    const previous = globalThis.fetch;
    globalThis.fetch = async (url, init = {}) => {
      calls.push({ url: String(url), init });
      return new Promise((resolve, reject) => {
        init.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
        calls[calls.length - 1].answer = (resp) => resolve(resp);
      });
    };
    return {
      calls,
      posts: () => calls.filter((c) => c.init.method === "POST"),
      restore: () => {
        globalThis.fetch = previous;
      },
    };
  }

  const tick = () => new Promise((r) => setTimeout(r, 0));
  const cancelled = (player) => player.events.filter((e) => e.type === "clip-save-cancelled").map((e) => e.detail);
  const saved = (player) => player.events.filter((e) => e.type === "clip-saved").map((e) => e.detail);

  function openConsent(player) {
    player._saveClip();
    assert.ok(player._clipConsent, "consent captured");
    assert.equal(player._els["clip-dialog"].open, true, "dialog shown");
    return player._clipConsent;
  }

  // What the confirm handler does: consume the consent, then save from it.
  function confirm(player) {
    const consent = player._clipConsent;
    player._clipConsent = null;
    player._hideClipDialog({ resumeFocus: true });
    return player._performClipSave(consent);
  }

  it("captures stream, hub, title and range when the dialog opens", () => {
    const player = standIn();
    const consent = openConsent(player);
    assert.equal(consent.streamId, "stream-a");
    assert.equal(consent.hubUrl, HUB);
    assert.equal(consent.title, "Broadcast A");
    assert.equal(consent.generation, 1);
    assert.equal(player._els["clip-fact-stream"].textContent, "Broadcast A");
    assert.match(player._els["clip-fact-range"].textContent, /1:00/);
    assert.deepEqual(player.events.map((e) => [e.type, e.detail.stream_id]), [["clip-consent-requested", "stream-a"]]);
  });

  it("discloses the storing hub by host and the window rule from the retention metadata (F6)", () => {
    // Recent window (allow_vod unset/false): the hub's rule, not the player's buffer, is "what is published".
    const recent = standIn();
    const consentA = openConsent(recent);
    assert.equal(consentA.hubHost, "hub.example");
    assert.equal(consentA.allowVod, false);
    assert.match(recent._els["clip-fact-host"].textContent, /^hub\.example — /);
    assert.match(recent._els["clip-fact-host"].textContent, /contact them to delete it\./);
    assert.equal(recent._els["clip-fact-window"].textContent, clipWindowRule(false));
    assert.match(recent._els["clip-fact-window"].textContent, /hub operator sets how far back it goes/);
    assert.doesNotMatch(recent._els["clip-fact-window"].textContent, /1:00|buffered live feed/);
    // The player's buffer stays visible as such, beside the rule.
    assert.match(recent._els["clip-fact-range"].textContent, /1:00 of buffered live feed/);

    // Full retention: the whole held broadcast, whatever the player is showing.
    const full = standIn();
    full._meta = { title: "Broadcast A", retention: { allow_clips: true, allow_vod: true } };
    const consentB = openConsent(full);
    assert.equal(consentB.allowVod, true);
    assert.equal(full._els["clip-fact-window"].textContent, clipWindowRule(true));
    assert.match(full._els["clip-fact-window"].textContent, /not only what this player is showing/);

    // A just-joined viewer has no buffer to show; the dialog still states the hub's rule.
    const fresh = standIn();
    fresh._dvr = { timeRange: () => null };
    openConsent(fresh);
    assert.match(fresh._els["clip-fact-range"].textContent, /Only the live edge is available/);
    assert.equal(fresh._els["clip-fact-window"].textContent, clipWindowRule(false));
  });

  it("discloses the clip's visibility from the stream's: listed for a public stream, link-only for an unlisted one", () => {
    // Default and unknown read as public (an older hub names no visibility).
    for (const visibility of [undefined, "public", "bogus"]) {
      const publicPlayer = standIn();
      publicPlayer._visibility = visibility;
      const consent = openConsent(publicPlayer);
      assert.equal(consent.visibility, "public");
      assert.equal(publicPlayer._els["clip-fact-visibility"].textContent, clipVisibilityRule("public"));
      assert.match(publicPlayer._els["clip-fact-visibility"].textContent, /listed on the hub's Clips page/);
    }
    // An unlisted stream's clip is never listed; the public promise is not made.
    const unlisted = standIn();
    unlisted._visibility = "unlisted";
    const consent = openConsent(unlisted);
    assert.equal(consent.visibility, "unlisted");
    assert.equal(unlisted._els["clip-fact-visibility"].textContent, clipVisibilityRule("unlisted"));
    assert.match(unlisted._els["clip-fact-visibility"].textContent, /not listed on the hub's Clips page/);
    assert.doesNotMatch(unlisted._els["clip-fact-visibility"].textContent, /Saved clips are public/);
    // The disclosed visibility is bound to the consent: the host changing the
    // player afterwards cannot alter what was shown.
    unlisted._visibility = "public";
    assert.equal(consent.visibility, "unlisted");
  });

  it("tells the user how much the hub actually published (F6)", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      openConsent(player);
      const pending = confirm(player);
      hub.calls[0].answer({
        ok: true,
        status: 201,
        json: async () => ({ clip_id: "abc123", clip_url: "/clip/abc123", record: { duration_ms: 60_000 } }),
      });
      await pending;
      assert.match(player.feedback.at(-1).message, /^Clip saved \(1:00 published\): $/);
      // Without a usable record, nothing is invented.
      const bare = standIn();
      openConsent(bare);
      const pendingBare = confirm(bare);
      hub.calls[1].answer(OK);
      await pendingBare;
      assert.equal(bare.feedback.at(-1).message, "Clip saved: ");
    } finally {
      hub.restore();
    }
  });

  it("a consent object retained past any withdrawal is spent, even when everything else is unchanged (F4)", async () => {
    const hub = scriptedHub();
    try {
      // The init (reconnect) and blackout paths withdraw through _cancelClipSave with
      // stream, hub, mode and permission all unchanged: the generation is what refuses.
      for (const reason of ["stream-reset", "blackout", "unavailable"]) {
        const player = standIn();
        const stale = openConsent(player);
        assert.ok(player._cancelClipSave(reason), `${reason}: withdrew the consent`);
        // Blackout lifts / metadata is restored before the stale handler fires.
        player._mask = "none";
        assert.equal(player._activeStreamId, stale.streamId);
        assert.equal(player._activeHubUrl, stale.hubUrl);
        await player._performClipSave(stale);
        assert.equal(hub.posts().length, 0, `${reason}: nothing published`);
        assert.deepEqual(saved(player), []);
        // And the user can review again: a fresh consent carries the new generation.
        const fresh = openConsent(player);
        assert.equal(fresh.generation, stale.generation + 1);
      }
      // A user cancel (no withdrawal event) and nothing pending: no generation change.
      const idle = standIn();
      openConsent(idle);
      idle._closeClipDialog();
      assert.equal(idle._liveGeneration, 1);
      assert.equal(idle._cancelClipSave("stream-changed"), null);
      assert.equal(idle._liveGeneration, 1, "nothing was pending, nothing to spend");
    } finally {
      hub.restore();
    }
  });

  it("a status frame that withdraws the clip permission spends the open consent (F4, unavailable path)", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      const stale = openConsent(player);
      // The hub's InitSnapshot/status refresh now says allow_clips: false,
      // and the player relinks its clip controls from that metadata.
      player._meta = { ...player._meta, retention: { allow_clips: false } };
      player._updateClipLink();
      assert.equal(player._els["clip-dialog"].open, false, "dialog withdrawn");
      assert.equal(player._els["save-clip-btn"].hidden, true);
      assert.deepEqual(cancelled(player), [{ stream_id: "stream-a", reason: "unavailable", stage: "consent", outcome: "none" }]);
      assert.match(player.feedback.at(-1).message, /Clip not saved: clips are no longer allowed for this stream/);
      // The permission comes back before the stale confirm fires: still spent.
      player._meta = { ...player._meta, retention: { allow_clips: true } };
      player._updateClipLink();
      assert.equal(player._activeStreamId, stale.streamId);
      assert.equal(player._activeHubUrl, stale.hubUrl);
      await player._performClipSave(stale);
      assert.equal(hub.posts().length, 0, "nothing published from the spent consent");
      const fresh = openConsent(player);
      assert.equal(fresh.generation, stale.generation + 1);
    } finally {
      hub.restore();
    }
  });

  it("a hub answer pointing off the consented hub yields the link on that hub: feedback, clipboard and event", async () => {
    const hub = scriptedHub();
    const copied = [];
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: async (text) => copied.push(text) },
      configurable: true,
    });
    try {
      const player = standIn();
      player._setClipFeedback = MUDcastPlayer.prototype._setClipFeedback;
      player.feedback = [];
      player._els["clip-feedback"] = feedbackNode(player);
      openConsent(player);
      const pending = confirm(player);
      hub.posts()[0].answer({
        ok: true,
        status: 201,
        json: async () => ({ clip_id: "abc123", clip_url: "https://evil.example/clip/abc123", record: { duration_ms: 60_000 } }),
      });
      await pending;
      const onHub = `${HUB}/clip/abc123`;
      assert.equal(saved(player)[0].abs_clip_url, onHub);
      assert.deepEqual(copied, [onHub]);
      const a = player._els["clip-feedback"].querySelector("a");
      assert.equal(a.getAttribute("href"), onHub);
      assert.equal(a.getAttribute("rel"), "noopener noreferrer");
      assert.equal(a.getAttribute("target"), "_blank");
      assert.match(player._els["clip-feedback"].textContent, /^Clip saved \(1:00 published\) — link copied! Open$/);
    } finally {
      hub.restore();
    }
  });

  it("the host taking over the clip controls withdraws an open consent and says why (F5)", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      openConsent(player);
      // <mudcast-player external-clip-controls> set while the dialog is up.
      player._external = true;
      player._applyExternalClipControls();
      assert.equal(player._els["load-file-btn"].hidden, true);
      assert.equal(player._els["clip-dialog"].open, false, "dialog withdrawn");
      assert.equal(player._clipConsent, null);
      assert.equal(player._els["save-clip-btn"].hidden, true);
      assert.deepEqual(cancelled(player), [
        { stream_id: "stream-a", reason: "host-controls", stage: "consent", outcome: "none" },
      ]);
      assert.deepEqual(player.feedback, [{ message: player._clipCancelNotice({ reason: "host-controls", interrupted: false }) }]);
      assert.match(player.feedback[0].message, /Clip not saved: this page took over the clip controls/);
      // Not blamed on the broadcaster.
      assert.doesNotMatch(player.feedback[0].message, /no longer allowed/);
      assert.equal(player._els["save-clip-btn"].title, "Clip controls are provided by this page");
      await player._performClipSave(null);
      assert.equal(hub.posts().length, 0);

      // Taking the attribute off again restores the player's own control (live, permitted).
      player._external = false;
      player._applyExternalClipControls();
      assert.equal(player._els["load-file-btn"].hidden, false);
      assert.equal(player._els["save-clip-btn"].hidden, false);

      // While a save waits on the hub, the takeover also aborts it, outcome unknown.
      const waiting = standIn();
      openConsent(waiting);
      const pending = confirm(waiting);
      waiting._external = true;
      waiting._applyExternalClipControls();
      await pending;
      assert.equal(hub.posts()[0].init.signal.aborted, true);
      assert.deepEqual(cancelled(waiting).map((c) => [c.stage, c.reason, c.outcome]), [["request", "host-controls", "unknown"]]);
      assert.match(waiting.feedback.at(-1).message, /Clip save interrupted: this page took over the clip controls before the hub answered/);
    } finally {
      hub.restore();
    }
  });

  it("refuses to publish once the stream changed, even if the handler still fires", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      const stale = openConsent(player);
      // loadStream("stream-b") disconnects first; that is the context change.
      player.disconnect();
      player._activeStreamId = "stream-b";
      player._meta = { title: "Broadcast B", retention: { allow_clips: true } };
      await player._performClipSave(stale);
      assert.equal(hub.posts().length, 0, "no POST to the new stream");
      // disconnect() already withdrew it and said so; the stale handler adds nothing.
      assert.deepEqual(cancelled(player).map((c) => [c.stream_id, c.reason]), [["stream-a", "stream-changed"]]);
      assert.deepEqual(player.feedback, []);
      assert.deepEqual(saved(player), []);
    } finally {
      hub.restore();
    }
  });

  it("refuses when the player switched away and back to the same stream id", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      const stale = openConsent(player);
      player.disconnect();
      player._activeStreamId = "stream-b";
      player.disconnect();
      player._activeStreamId = "stream-a"; // back on A: a new session, not the reviewed one
      assert.equal(player._activeStreamId, stale.streamId);
      await player._performClipSave(stale);
      assert.equal(hub.posts().length, 0);
    } finally {
      hub.restore();
    }
  });

  it("refuses when the hub or the clip permission changed under the open dialog", async () => {
    const hub = scriptedHub();
    try {
      for (const mutate of [
        (p) => {
          p._activeHubUrl = "https://other.example";
        },
        (p) => {
          p._meta = { ...p._meta, retention: { allow_clips: false } };
        },
        (p) => {
          p._external = true;
        },
        (p) => {
          p._mode = "replay";
        },
      ]) {
        const player = standIn();
        const stale = openConsent(player);
        mutate(player);
        await player._performClipSave(stale);
        assert.equal(hub.posts().length, 0, "nothing published");
        assert.deepEqual(saved(player), []);
      }
    } finally {
      hub.restore();
    }
  });

  it("never opens a dialog without the clip permission", () => {
    for (const mutate of [
      (p) => {
        p._meta = { title: "Broadcast A", retention: { allow_clips: false } };
      },
      (p) => {
        p._external = true;
      },
      (p) => {
        p._activeHubUrl = "javascript:alert(1)";
      },
    ]) {
      const player = standIn();
      mutate(player);
      player._saveClip();
      assert.equal(player._clipConsent, null);
      assert.equal(player._els["clip-dialog"].open, false);
    }
  });

  it("publishes only the reviewed stream and title, then reports it with its stream id", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      openConsent(player);
      const pending = confirm(player);
      assert.equal(player._els["clip-dialog"].open, false, "dialog closed on confirm");
      assert.equal(player._els["save-clip-btn"].textContent, "Saving…");
      const [post] = hub.posts();
      assert.equal(post.url, `${HUB}/v1/streams/stream-a/clips`);
      assert.deepEqual(JSON.parse(post.init.body), { title: "Broadcast A" });
      assert.ok(post.init.signal, "request is abortable");
      post.answer(OK);
      await pending;
      assert.equal(player._savingClip, false);
      assert.equal(player._els["save-clip-btn"].textContent, "Save Clip");
      assert.equal(player._els["save-clip-btn"].disabled, false, "Save usable again");
      assert.equal(player._els["clip-link"].hidden, false, "download link restored");
      assert.equal(saved(player).length, 1);
      assert.equal(saved(player)[0].stream_id, "stream-a");
      assert.equal(saved(player)[0].abs_clip_url, `${HUB}/clip/abc123`);
      assert.match(player.feedback.at(-1).message, /Clip saved/);
      assert.deepEqual(cancelled(player), [], "a confirmed save is not a cancellation");
    } finally {
      hub.restore();
    }
  });

  it("a stream change aborts the waiting save and its late answer lands nowhere", async () => {
    const hub = scriptedHub();
    const copied = [];
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: async (text) => copied.push(text) },
      configurable: true,
    });
    try {
      const player = standIn();
      openConsent(player);
      const pendingA = confirm(player);
      const [post] = hub.posts();
      // loadStream("stream-b"): withdraw, abort, then switch.
      const withdrawn = player._cancelClipSave("stream-changed");
      assert.deepEqual(withdrawn, { reason: "stream-changed", interrupted: true });
      player.disconnect();
      player._activeStreamId = "stream-b";
      assert.equal(post.init.signal.aborted, true, "in-flight save aborted");
      assert.equal(player._savingClip, false, "new stream starts with an idle Save control");
      assert.equal(player._els["save-clip-btn"].textContent, "Save Clip");
      assert.deepEqual(cancelled(player), [
        { stream_id: "stream-a", reason: "stream-changed", stage: "request", outcome: "unknown" },
      ]);

      // The user reviews and saves the new stream while the old answer is still out.
      openConsent(player);
      const pendingB = confirm(player);
      assert.equal(hub.posts()[1].url, `${HUB}/v1/streams/stream-b/clips`);

      // A late answer for the old stream: dropped, whatever it says.
      hub.calls[0].answer(OK);
      await pendingA;
      assert.deepEqual(saved(player), []);
      assert.deepEqual(copied, [], "no stale clipboard write");
      assert.equal(player._savingClip, true, "older request does not reset the newer save");
      assert.equal(player._els["save-clip-btn"].textContent, "Saving…");

      hub.calls[1].answer({ ...OK, json: async () => ({ clip_id: "def456" }) });
      await pendingB;
      assert.deepEqual(saved(player).map((s) => s.stream_id), ["stream-b"]);
      assert.equal(player._savingClip, false);
      assert.equal(player._els["save-clip-btn"].textContent, "Save Clip");
    } finally {
      hub.restore();
      delete navigator.clipboard;
    }
  });

  it("an answer whose body lands after the stream changed reaches nothing: no link, clipboard, event or state", async () => {
    const hub = scriptedHub();
    const copied = [];
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: async (text) => copied.push(text) },
      configurable: true,
    });
    try {
      const player = standIn();
      openConsent(player);
      const pendingA = confirm(player);
      // Headers arrive while stream A is still on screen; the body is still on the wire.
      let deliverBody;
      hub.calls[0].answer({ ok: true, status: 201, json: () => new Promise((r) => (deliverBody = () => r({ clip_id: "abc123" }))) });
      await tick();
      assert.equal(typeof deliverBody, "function", "past the headers");
      // loadStream("stream-b") meanwhile.
      player._cancelClipSave("stream-changed");
      player.disconnect();
      player._activeStreamId = "stream-b";
      player._meta = { title: "Broadcast B", retention: { allow_clips: true } };
      deliverBody();
      await pendingA;
      assert.deepEqual(copied, [], "no stale clipboard write");
      assert.deepEqual(saved(player), []);
      assert.deepEqual(player.feedback, []);
      assert.equal(player._savingClip, false);
      assert.equal(player._els["save-clip-btn"].textContent, "Save Clip");
    } finally {
      hub.restore();
      delete navigator.clipboard;
    }
  });

  it("a stream change during the clipboard write still shows nothing for the old clip", async () => {
    const hub = scriptedHub();
    const copied = [];
    let finishCopy;
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: (text) => new Promise((r) => ((copied.push(text)), (finishCopy = r))) },
      configurable: true,
    });
    try {
      const player = standIn();
      openConsent(player);
      const pendingA = confirm(player);
      hub.calls[0].answer(OK);
      await tick();
      await tick();
      assert.deepEqual(copied, [`${HUB}/clip/abc123`], "copy began while stream A was on screen");
      player._cancelClipSave("stream-changed");
      player.disconnect();
      player._activeStreamId = "stream-b";
      finishCopy();
      await pendingA;
      assert.deepEqual(saved(player), []);
      assert.deepEqual(player.feedback, []);
    } finally {
      hub.restore();
      delete navigator.clipboard;
    }
  });

  it("an aborted save's rejection is silent, and an in-context network error is reported", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      openConsent(player);
      const pendingA = confirm(player);
      player._cancelClipSave("stream-changed"); // aborts; fetch rejects as the browser makes it
      await pendingA;
      assert.deepEqual(player.feedback, [], "nothing shown for a context already left");

      const second = standIn();
      openConsent(second);
      const pendingB = confirm(second);
      hub.calls[1].answer({ ok: false, status: 403, json: async () => ({ message: "clips disabled" }) });
      await pendingB;
      assert.deepEqual(second.feedback, [{ message: "clips disabled", isError: true }]);
    } finally {
      hub.restore();
    }
  });

  it("Cancel and Escape withdraw the consent without publishing", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      openConsent(player);
      player._closeClipDialog();
      assert.equal(player._els["clip-dialog"].open, false);
      assert.equal(player._clipConsent, null);
      assert.deepEqual(cancelled(player), [
        { stream_id: "stream-a", reason: "user", stage: "consent", outcome: "none" },
      ]);
      assert.equal(player._cancelClipSave("user"), null, "nothing left to withdraw");
      await player._performClipSave(null);
      assert.equal(hub.posts().length, 0);
    } finally {
      hub.restore();
    }
  });

  it("an aborted save leaves the Save control usable, with nothing waiting to reset it later", async () => {
    const hub = scriptedHub();
    try {
      const player = standIn();
      openConsent(player);
      const pending = confirm(player);
      assert.equal(player._els["save-clip-btn"].disabled, true);
      player._mask = "blackout";
      player._cancelClipSave("blackout");
      assert.deepEqual(
        [player._els["save-clip-btn"].disabled, player._els["save-clip-btn"].textContent, player._savingClip, player._clipSave],
        [false, "Save Clip", false, null]
      );
      hub.calls[0].answer(OK); // too late for the aborted request to touch anything
      await pending;
      assert.equal(player._els["save-clip-btn"].disabled, false);
      assert.deepEqual(saved(player), []);
    } finally {
      hub.restore();
    }
  });

  it("focus: Save gets it back when it can, a confirmed save parks it on the terminal until done, a deferred pass never relocates it", async () => {
    const hub = scriptedHub();
    try {
      const active = (p) => p.shadowRoot.activeElement?.name ?? null;
      const btn = (p) => p._els["save-clip-btn"];
      const term = (p) => p._els.terminal;

      // Cancel: the invoking control is free, so it is focused at once.
      const cancelled = standIn();
      openConsent(cancelled);
      assert.equal(active(cancelled), "clip-cancel", "focus starts inside the modal");
      cancelled._closeClipDialog();
      assert.equal(active(cancelled), "save-clip-btn");

      // Confirm: Save is busy, so focus parks on the terminal and is handed back when the save ends.
      const confirmed = standIn();
      openConsent(confirmed);
      const pending = confirm(confirmed);
      assert.equal(active(confirmed), "terminal");
      hub.calls[0].answer(OK);
      await pending;
      assert.equal(active(confirmed), "save-clip-btn");

      // The browser's close event arrives a frame later: focus placed legitimately meanwhile stays.
      const moved = standIn();
      openConsent(moved);
      const pendingMoved = confirm(moved);
      moved.shadowRoot.activeElement = moved._els.title; // the user moved on
      moved._clipFocusAfterClose({ deferred: true });
      assert.equal(active(moved), "title");
      hub.calls[1].answer(OK);
      await pendingMoved;
      assert.equal(active(moved), "title", "the finished save does not pull focus back either");

      // ...but focus the browser's own close steps dropped onto the document is rescued.
      const dropped = standIn();
      openConsent(dropped);
      const pendingDropped = confirm(dropped);
      dropped.shadowRoot.activeElement = null;
      dropped._clipFocusAfterClose({ deferred: true });
      assert.equal(active(dropped), "terminal");
      hub.calls[2].answer(OK);
      await pendingDropped;
      assert.equal(active(dropped), "save-clip-btn");

      // Under blackout the rescue goes to the notice and is marked so the lift restores it.
      const dark = standIn();
      openConsent(dark);
      const pendingDark = confirm(dark);
      dark._mask = "blackout";
      dark.shadowRoot.activeElement = null;
      dark._clipFocusAfterClose({ deferred: true });
      assert.deepEqual([active(dark), dark._blackoutFocusStolen], ["blackout", true]);
      hub.calls[3].answer(OK);
      await pendingDark;

      // A deferred pass must not steal focus from the blackout notice for the Save control.
      dark._mask = "none";
      dark.shadowRoot.activeElement = dark._els.blackout;
      dark._clipFocusAfterClose({ deferred: true });
      assert.equal(active(dark), "blackout");

      // After a cancel, focus the browser's close steps drop onto the document is rescued to Save.
      cancelled.shadowRoot.activeElement = null;
      cancelled._clipFocusAfterClose({ deferred: true });
      assert.equal(active(cancelled), "save-clip-btn");
    } finally {
      hub.restore();
    }
  });

  it("withdrawal notices say what happened and never claim a clip exists", () => {
    const player = standIn();
    assert.match(player._clipCancelNotice({ reason: "stream-changed", interrupted: false }), /Clip not saved: the stream changed/);
    assert.match(player._clipCancelNotice({ reason: "stream-reset", interrupted: false }), /reconnected/);
    assert.match(player._clipCancelNotice({ reason: "blackout", interrupted: false }), /blacked out/);
    assert.match(player._clipCancelNotice({ reason: "unavailable", interrupted: false }), /no longer allowed/);
    assert.match(player._clipCancelNotice({ reason: "host-controls", interrupted: false }), /took over the clip controls/);
    const interrupted = player._clipCancelNotice({ reason: "stream-changed", interrupted: true });
    assert.match(interrupted, /interrupted/);
    assert.match(interrupted, /see whether it was saved/);
    assert.doesNotMatch(interrupted, /Clip saved/);
  });
});

// The smallest document the feedback renderer needs: a text node, an
// anchor with attributes, and appendChild/querySelector/textContent.
function feedbackNode(player) {
  const node = () => {
    const attrs = new Map();
    const n = {
      childNodes: [],
      hidden: false,
      dataset: {},
      setAttribute(k, v) {
        attrs.set(k, String(v));
      },
      getAttribute(k) {
        // Like a real element, a property assignment (a.href = …) reflects.
        if (attrs.has(k)) return attrs.get(k);
        return typeof n[k] === "string" ? n[k] : null;
      },
      appendChild(c) {
        n.childNodes.push(c);
        return c;
      },
      querySelector(sel) {
        return sel === "a" ? n.childNodes.find((c) => c.tagName === "A") ?? null : null;
      },
    };
    Object.defineProperty(n, "textContent", {
      get() {
        return n.childNodes.map((c) => c.textContent).join("");
      },
      set(v) {
        n.childNodes = v ? [{ tagName: "#text", textContent: String(v) }] : [];
      },
    });
    return n;
  };
  const el = node();
  globalThis.document = {
    createTextNode: (t) => ({ tagName: "#text", textContent: t }),
    createElement: (tag) => Object.assign(node(), { tagName: tag.toUpperCase() }),
  };
  if (player) player._announceAssertive = () => {};
  return el;
}

// The saved-clip link is the one place a hub response becomes something the
// viewer clicks, copies and hands to the host page. It is bound to the hub
// the consent disclosed: the dialog said "Stored on <host>", so the link may
// not lead anywhere else, whatever the hub answers.
describe("saved-clip link stays on the consented hub (safeLink)", () => {
  const HUB = "https://hub.example";
  // The real _setClipFeedback needs a document; the stand-in players above
  // replace it. Restored when this suite ends so nothing else sees the stub.
  const realDocument = globalThis.document;
  after(() => {
    if (realDocument === undefined) delete globalThis.document;
    else globalThis.document = realDocument;
  });

  it("clipLinkFor: honours clip_url only on the consented origin, else builds the link from clip_id there", () => {
    // Same hub: relative, absolute and with the default port spelled out.
    assert.equal(clipLinkFor({ clip_id: "a", clip_url: "/clip/a" }, HUB), `${HUB}/clip/a`);
    assert.equal(clipLinkFor({ clip_id: "a", clip_url: "https://hub.example/clip/a?x=1" }, HUB), "https://hub.example/clip/a?x=1");
    assert.equal(clipLinkFor({ clip_url: "https://hub.example:443/clip/a" }, HUB), `${HUB}/clip/a`);
    // The reference hub's answer shape.
    assert.equal(clipLinkFor({ clip_id: "abc123", clip_url: "/clip/abc123" }, `${HUB}/`), `${HUB}/clip/abc123`);
    // Elsewhere, scheme-relative, another scheme or a downgrade: the clip_id on the hub wins.
    for (const clip_url of [
      "https://evil.example/clip/a",
      "//evil.example/clip/a",
      "http://hub.example/clip/a",
      "javascript:alert(1)",
      "data:text/html,x",
      "https://hub.example.evil.example/clip/a",
      "https://hub.example@evil.example/clip/a",
      { toString: () => "https://evil.example/" },
      123,
      null,
    ]) {
      assert.equal(clipLinkFor({ clip_id: "a", clip_url }, HUB), `${HUB}/clip/a`, `clip_url ${JSON.stringify(clip_url)}`);
    }
    // clip_id alone; encoded; trimmed.
    assert.equal(clipLinkFor({ clip_id: "a b/../c" }, HUB), `${HUB}/clip/${encodeURIComponent("a b/../c")}`);
    assert.equal(clipLinkFor({ clip_id: " a " }, HUB), `${HUB}/clip/a`);
    // Nothing usable: nothing invented, and never a link off the hub.
    assert.equal(clipLinkFor({ clip_url: "https://evil.example/clip/a" }, HUB), "");
    assert.equal(clipLinkFor({}, HUB), "");
    assert.equal(clipLinkFor(null, HUB), "");
    assert.equal(clipLinkFor({ clip_id: "a" }, "javascript:alert(1)"), "");
    assert.equal(clipLinkFor({ clip_id: "a", clip_url: "/clip/a" }, "//evil.example"), "");
  });

  it("_setClipFeedback itself renders no link for anything but an http(s) URL", () => {
    const player = { _clipFeedbackTimer: null, _els: {} };
    player._els["clip-feedback"] = feedbackNode(player);
    const shown = (opts) => {
      MUDcastPlayer.prototype._setClipFeedback.call(player, "Saved: ", opts);
      const el = player._els["clip-feedback"];
      const a = el.querySelector("a");
      return { text: el.textContent, href: a?.getAttribute("href") ?? null, rel: a?.getAttribute("rel") ?? null, hidden: el.hidden };
    };
    assert.deepEqual(shown({ linkHref: "https://hub.example/clip/a", linkLabel: "Open" }), {
      text: "Saved: Open",
      href: "https://hub.example/clip/a",
      rel: "noopener noreferrer",
      hidden: false,
    });
    for (const linkHref of ["javascript:alert(1)", "data:text/html,x", "//evil.example/x", "vbscript:x", "/relative", "", null, undefined]) {
      const out = shown({ linkHref, linkLabel: "Open" });
      assert.equal(out.href, null, `no anchor for ${JSON.stringify(linkHref)}`);
      assert.equal(out.text, "Saved: ", `no label without a link for ${JSON.stringify(linkHref)}`);
    }
    // Hidden and cleared with no message and no link.
    MUDcastPlayer.prototype._setClipFeedback.call(player, "");
    assert.equal(player._els["clip-feedback"].hidden, true);
  });

});

describe("carrySgr (color that spans lines)", () => {
  it("keeps codes until a reset, including resets that lead a longer code", () => {
    assert.deepEqual(carrySgr([], "\x1b[1m\x1b[36mMarket"), ["\x1b[1m", "\x1b[36m"]);
    assert.deepEqual(carrySgr(["\x1b[36m"], "plain"), ["\x1b[36m"]);
    for (const reset of ["\x1b[m", "\x1b[0m", "\x1b[00m"]) assert.deepEqual(carrySgr(["\x1b[36m"], reset), []);
    assert.deepEqual(carrySgr(["\x1b[1m"], "\x1b[0;31mhit"), ["\x1b[0;31m"]);
  });

  it("stays bounded without resets and ignores SGR inside stripped sequences", () => {
    assert.deepEqual(carrySgr([], "\x1b[31ma\x1b[32mb\x1b[31mc"), ["\x1b[32m", "\x1b[31m"]);
    const gradient = Array.from({ length: 500 }, (_, i) => `\x1b[38;2;${i % 256};${i >> 8};0mx`).join("");
    assert.equal(carrySgr([], gradient).length, 64);
    assert.deepEqual(carrySgr([], `\x1b[${"1;".repeat(200)}1m`), []);
    assert.deepEqual(carrySgr([], "\x1b]0;\x1b[31m\x07text"), []);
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
