import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  PLAYER_STACKED_MAX_WIDTH_PX,
  fetchWithTimeout,
  isClipsDisabled,
  isLiveStream,
  playerStacksAtWidth,
  privacyModeLabel,
  readMcastTimeRange,
} from "./utils.ts";

describe("live discovery", () => {
  it("excludes retained ended and stopped streams without hiding active or legacy entries", () => {
    assert.equal(isLiveStream({ stream_id: "live", state: "live" }), true);
    assert.equal(isLiveStream({ stream_id: "legacy" }), true);
    assert.equal(isLiveStream({ stream_id: "ended", state: "ended" }), false);
    assert.equal(isLiveStream({ stream_id: "stopped", state: "stopped" }), false);
  });
});

describe("readMcastTimeRange", () => {
  it("uses dt_ms rather than sequence numbers in 5-tuple clips", () => {
    const text = [
      JSON.stringify({ started_at: "2026-01-01T00:00:00Z" }),
      JSON.stringify([40, 125, "o", "first\\n"]),
      JSON.stringify([41, 875, "o", "second\\n"]),
    ].join("\n");
    const range = readMcastTimeRange(text);
    assert.equal(range.startOffsetMs, 0);
    assert.equal(range.endOffsetMs, 1000);
    assert.equal(range.startedAt?.toISOString(), "2026-01-01T00:00:00.000Z");
  });

  it("continues to read 4-tuple clips", () => {
    const range = readMcastTimeRange('{}\n[250,"o","hello\\n"]\n[250,"o","world\\n"]');
    assert.equal(range.endOffsetMs, 500);
  });
});

describe("fetchWithTimeout", () => {
  const hanging = (_url, init) => new Promise((_, reject) => {
    init.signal.addEventListener("abort", () => { const e = new Error("aborted"); e.name = "AbortError"; reject(e); });
  });
  it("resolves when the synthetic fetch succeeds", async () => {
    const resp = await fetchWithTimeout("/ok", {}, 1000, async () => ({ ok: true }));
    assert.equal(resp.ok, true);
  });
  it("rejects with TimeoutError when the synthetic fetch hangs", async () => {
    await assert.rejects(fetchWithTimeout("/hang", {}, 20, hanging), (e) => e.name === "TimeoutError");
  });
  it("propagates an external abort instead of masking it as a timeout", async () => {
    const controller = new AbortController();
    const pending = fetchWithTimeout("/hang", { signal: controller.signal }, 5000, hanging);
    controller.abort();
    await assert.rejects(pending, (e) => e.name === "AbortError");
  });
});

describe("isClipsDisabled", () => {
  it("matches only hub 403 clips_disabled bodies", () => {
    assert.equal(isClipsDisabled(403, { code: "clips_disabled" }), true);
    assert.equal(isClipsDisabled(403, { code: "origin_forbidden" }), false);
    assert.equal(isClipsDisabled(200, { code: "clips_disabled" }), false);
    assert.equal(isClipsDisabled(403, null), false);
  });
});

describe("pair.html pairing error helpers (extracted shipped code)", () => {
  const html = readFileSync(new URL("../../../../web/pair.html", import.meta.url), "utf8");
  const block = html.split("/* pairing-error-kind:start */")[1].split("/* pairing-error-kind:end */")[0];
  const { pairingErrorKind, retryAfterSeconds } = new Function(`${block}; return { pairingErrorKind, retryAfterSeconds };`)();
  it("classifies denied, expired, rate-limited, and used codes", () => {
    assert.equal(pairingErrorKind(403, { code: "access_denied" }), "denied");
    assert.equal(pairingErrorKind(403, { message: "token revoked" }), "denied");
    assert.equal(pairingErrorKind(410, { code: "expired_token" }), "expired");
    assert.equal(pairingErrorKind(429, { code: "rate_limited" }), "rate_limited");
    assert.equal(pairingErrorKind(409, { code: "already_approved" }), "already_approved");
    assert.equal(pairingErrorKind(403, { code: "origin_forbidden", message: "same-origin approval required" }), "other");
  });
  it("reads Retry-After header, then body seconds, then defaults to 30", () => {
    const withHeader = { headers: { get: (n) => (n === "Retry-After" ? "45" : null) } };
    const noHeader = { headers: { get: () => null } };
    assert.equal(retryAfterSeconds(withHeader, {}), 45);
    assert.equal(retryAfterSeconds(noHeader, { retry_after_sec: 12 }), 12);
    assert.equal(retryAfterSeconds(noHeader, {}), 30);
  });
  it("wires denied focus/restart and the 429 countdown", () => {
    assert.match(html, /access_denied/);
    assert.match(html, /denied-restart-btn/);
    assert.match(html, /Start a new pairing flow/);
    assert.match(html, /statusError\.focus\(\)/);
    assert.match(html, /startRateLimitCountdown/);
    assert.match(html, /Too many pairing attempts\. Try again in/);
  });
});

describe("App and PlayerStage timeout wiring (source)", () => {
  const app = readFileSync(new URL("../App.svelte", import.meta.url), "utf8");
  const stage = readFileSync(new URL("components/PlayerStage.svelte", import.meta.url), "utf8");
  it("uses fetchWithTimeout for directory, clips, and MUDs and tracks refresh times", () => {
    assert.match(app, /fetchWithTimeout\("\/v1\/streams"/);
    assert.match(app, /fetchWithTimeout\("\/v1\/clips"/);
    assert.match(app, /fetchWithTimeout\("\/v1\/muds"/);
    assert.match(app, /clipsLastUpdated/);
    assert.match(app, /mudsLastUpdated/);
  });
  it("aborts clip review/save on stream change and maps clips_disabled", () => {
    assert.match(stage, /reviewController\?\.abort\(\)/);
    assert.match(stage, /saveController\?\.abort\(\)/);
    assert.match(stage, /isClipsDisabled/);
    assert.match(stage, /Clips are disabled by this broadcaster/);
  });
});

describe("playerStacksAtWidth (mirrors the player container query)", () => {
  it("stacks at and below 780px of player width, including 320/768-class columns", () => {
    assert.equal(PLAYER_STACKED_MAX_WIDTH_PX, 780);
    assert.equal(playerStacksAtWidth(320), true);
    assert.equal(playerStacksAtWidth(728), true); // 768px viewport minus app padding
    assert.equal(playerStacksAtWidth(780), true);
    assert.equal(playerStacksAtWidth(781), false);
    assert.equal(playerStacksAtWidth(1280), false);
  });

  it("does not stack on unknown widths", () => {
    assert.equal(playerStacksAtWidth(Number.NaN), false);
    assert.equal(playerStacksAtWidth(Number.POSITIVE_INFINITY), false);
  });
});

describe("privacyModeLabel", () => {
  it("labels hub modes and rejects unset/unknown values", () => {
    assert.equal(privacyModeLabel("structural"), "Structural privacy");
    assert.equal(privacyModeLabel("heuristic"), "Heuristic privacy");
    assert.equal(privacyModeLabel("none"), "No privacy filtering");
    assert.equal(privacyModeLabel(""), "");
    assert.equal(privacyModeLabel(undefined), "");
    assert.equal(privacyModeLabel("bogus"), "");
  });
});

describe("mobile nav, zoom, and touch reach (source contract)", () => {
  const read = (rel) => readFileSync(new URL(rel, import.meta.url), "utf8");
  const header = read("components/Header.svelte");
  const stage = read("components/PlayerStage.svelte");
  const app = read("../App.svelte");
  const tokens = read("../styles/tokens.css");
  const sidebar = read("components/LiveChannelsSidebar.svelte");
  const broadcast = read("components/BroadcastMenu.svelte");
  const devkit = read("components/DevKitView.svelte");
  const clipsGrid = read("components/RecentClipsGrid.svelte");
  const mudsView = read("components/MudsView.svelte");
  const types = read("types.ts");

  it("exposes every nav item by name: the list wraps instead of scrolling off-canvas", () => {
    const navListBlock = header.split(".nav-list {")[1].split("}")[0];
    assert.match(navListBlock, /flex-wrap:\s*wrap/);
    assert.doesNotMatch(navListBlock, /overflow-x:\s*auto/);
    assert.doesNotMatch(header, /navListEl|list\.scrollTo\(/);
    for (const label of ["Live", "Clips", "MUDs", "Dev Kit", "Docs"]) {
      assert.match(header, new RegExp(label));
    }
  });

  it("keeps nav and theme targets at 44px on coarse pointers and narrow widths", () => {
    assert.match(header, /\.nav-tab \{[^}]*min-block-size:\s*44px/s);
    assert.doesNotMatch(header, /min-block-size:\s*(38|40|42)px/);
    assert.match(header, /@media \(pointer: coarse\) \{[^@]*\.theme-btn \{[^}]*min-block-size:\s*44px/s);
    assert.match(header, /@media \(max-width: 700px\)[\s\S]*\.theme-btn \{[^}]*white-space:\s*normal/s);
  });

  it("unsticks the sticky header in short landscape / high-zoom heights", () => {
    assert.match(header, /@media \(max-height: 600px\) \{\s*\.site-header \{\s*position:\s*static/s);
  });

  it("stacks the player wrapper by measured width so the HUD is never clipped", () => {
    assert.match(stage, /ResizeObserver/);
    assert.match(stage, /playerStacksAtWidth\(/);
    assert.match(stage, /\.terminal-wrap\.is-stacked[\s\S]*?\{[^}]*height:\s*auto/s);
    // CSS fallback when ResizeObserver is unavailable (covers 768px).
    assert.match(stage, /@media \(max-width: 820px\) \{[\s\S]*?\.terminal-wrap \{[^}]*height:\s*auto/s);
    // Short-height landscape/zoom shrinks the fixed desktop height.
    assert.match(stage, /@media \(max-height: 600px\) \{[\s\S]*?\.terminal-wrap \{[^}]*height:\s*clamp\(300px, 55dvh, 480px\)/s);
  });

  it("does not clip the empty-state BroadcastMenu popover inside the card", () => {
    assert.match(stage, /\.player-card\.is-empty \{\s*overflow:\s*visible/s);
  });

  it("gives shared buttons and inputs 44px targets on coarse pointers", () => {
    assert.match(tokens, /@media \(pointer: coarse\), \(max-width: 640px\) \{[\s\S]*?\.btn-sm \{[^}]*min-block-size:\s*44px/s);
    assert.doesNotMatch(tokens, /min-block-size:\s*42px/);
    assert.doesNotMatch(stage, /min-block-size:\s*42px/);
    assert.doesNotMatch(broadcast, /min-block-size:\s*42px/);
    assert.match(sidebar, /@media \(pointer: coarse\) \{[^@]*\.filter-btn \{[^}]*min-block-size:\s*44px/s);
    assert.match(sidebar, /\.mud-filter button \{[^}]*min-block-size:\s*44px/s);
    assert.match(broadcast, /\.is-compact \.broadcast-summary \{[^}]*min-block-size:\s*44px/s);
    assert.match(app, /@media \(pointer: coarse\) \{[^@]*\.status-retry \{[^}]*min-block-size:\s*44px/s);
    assert.match(devkit, /@media \(pointer: coarse\) \{[^@]*\.text-input \{[^}]*min-block-size:\s*44px/s);
    assert.match(mudsView, /@media \(pointer: coarse\) \{[^@]*\.text-input \{[^}]*min-block-size:\s*44px/s);
  });

  it("prevents grid min-content from overflowing narrow/zoomed viewports", () => {
    assert.match(clipsGrid, /minmax\(min\(100%, 260px\), 1fr\)/);
    assert.equal(devkit.match(/minmax\(min\(100%, 210px\), 1fr\)/g)?.length, 2);
    assert.match(devkit, /\.snippet-head \{[^}]*flex-wrap:\s*wrap/s);
    assert.match(sidebar, /\.channel-mud,\s*\.channel-title \{[^}]*min-width:\s*0/s);
    assert.match(header, /\.user-handle \{[^}]*min-width:\s*0/s);
  });

  it("empty stage offers the sample CTA and no clip-download controls (V5-b)", () => {
    const start = stage.indexOf('<div class="empty-stage">');
    assert.notEqual(start, -1);
    const emptyMarkup = stage.slice(start, stage.indexOf("</section>", start));
    assert.match(emptyMarkup, /Watch a sample adventure/);
    assert.match(emptyMarkup, /<BroadcastMenu/);
    assert.doesNotMatch(emptyMarkup, /Save Clip|Download \.mcast|Play this MUD/);
    assert.match(emptyMarkup, /disabled=\{sampleLoading\}/);
    assert.match(emptyMarkup, /is offline/);
  });

  it("keeps App view/location invariants the behaviour tests would pin (V1-b, synthetic)", () => {
    // Non-live views never auto-join a watch socket.
    assert.match(app, /autoJoinEnabled = false;\s*\n\s*cancelPendingContentLoads\(\);\s*\n\s*if \(view === "clips"\)/);
    // Deep links only load content on the live view.
    assert.match(app, /if \(activeView === "live"\) \{\s*if \(paramClip\)/);
    assert.match(app, /addEventListener\("popstate", handlePopState\)/);
    assert.match(app, /removeEventListener\("popstate", handlePopState\)/);
  });

  it("renders hub policy fields only when supplied (A1 types gap)", () => {
    assert.match(types, /policy_checked_at\?: string/);
    assert.match(types, /privacy_mode\?: string/);
    assert.match(types, /delay_enforced\?: boolean/);
    assert.match(mudsView, /mud\.policy_checked_at/);
    assert.match(mudsView, /<time datetime=\{mud\.policy_checked_at\}>/);
    assert.match(mudsView, /privacyModeLabel\(mud\.privacy_mode\)/);
  });
});

describe("shell token contrast (computed from tokens.css)", () => {
  const css = readFileSync(new URL("../styles/tokens.css", import.meta.url), "utf8");
  const segment = (from, to) => css.slice(css.indexOf(from), to ? css.indexOf(to, css.indexOf(from)) : undefined);
  const varsIn = (text) =>
    Object.fromEntries([...text.matchAll(/(--[\w-]+):\s*(#[0-9a-fA-F]{6})/g)].map((m) => [m[1], m[2]]));
  const themes = {
    dark: varsIn(segment(":root {", 'html[data-theme="light"]')),
    light: varsIn(segment('html[data-theme="light"]', 'html[data-theme="high-contrast"]')),
    "high-contrast": varsIn(segment('html[data-theme="high-contrast"]', "/* Sync <mudcast-player>")),
  };
  const luminance = (hex) => {
    const channels = [1, 3, 5].map((i) => {
      const c = parseInt(hex.slice(i, i + 2), 16) / 255;
      return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * channels[0] + 0.7152 * channels[1] + 0.0722 * channels[2];
  };
  const ratio = (a, b) => {
    const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
    return (hi + 0.05) / (lo + 0.05);
  };
  const textPairs = [
    ["--ink", "--bg"],
    ["--ink", "--surface"],
    ["--ink-muted", "--surface-elevated"],
    ["--accent-ink", "--accent-action"],
    ["--accent-hover", "--surface"],
    ["--verified", "--surface"],
    ["--ai", "--surface"],
    ["--danger", "--surface"],
  ];

  it("meets WCAG AA (4.5:1) for shell text pairs in dark and light themes", () => {
    for (const theme of ["dark", "light"]) {
      for (const [fg, bg] of textPairs) {
        const value = ratio(themes[theme][fg], themes[theme][bg]);
        assert.ok(value >= 4.5, `${theme} ${fg} on ${bg} = ${value.toFixed(2)}:1`);
      }
    }
  });

  it("meets WCAG AAA (7:1) for shell text pairs in high-contrast theme", () => {
    const pairs = [...textPairs, ["--live", "--surface"], ["--ink-muted", "--surface"]];
    for (const [fg, bg] of pairs) {
      const value = ratio(themes["high-contrast"][fg], themes["high-contrast"][bg]);
      assert.ok(value >= 7, `high-contrast ${fg} on ${bg} = ${value.toFixed(2)}:1`);
    }
  });

  it("uses AA-passing action colours for selection and skip links", () => {
    assert.match(css, /::selection \{\s*background:\s*var\(--accent-action\)/s);
    assert.match(css, /\.skip-link \{[^}]*background:\s*var\(--accent-action\)/s);
  });
});
