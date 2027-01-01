/**
 * @mudcast/core — MCSP v0.2 client, terminal sanitizer, ANSI SGR renderer,
 * and .mcast NDJSON replayer. Pure ES Module, zero runtime dependencies.
 */

export const PROTOCOL_VERSION = "mcsp/0.2";
export const DEFAULT_PANE = "main";
export const MAX_LINES = 1000;
export const MAX_AGENT_TRACE = 50;

/**
 * Viewer keepalive interval. The hub (`internal/hub/http.go` handleWatchWS) closes a
 * watch socket that sends nothing for its 60s read timeout, which made live viewers
 * reconnect every minute. Browsers cannot emit WebSocket protocol-level ping frames,
 * so the client sends this JSON text envelope (answered with `{"type":"pong"}`) well
 * inside that window while the socket is open.
 */
export const WATCH_PING_INTERVAL_MS = 20_000;
export const WATCH_PING_PAYLOAD = '{"type":"ping"}';

function normalizePingIntervalMs(value) {
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? n : WATCH_PING_INTERVAL_MS;
}

// Standard and bright ANSI palette using CSS custom properties with crisp fallbacks.
const ANSI_FG = {
  30: "var(--mc-ansi-0, #4b5263)",
  31: "var(--mc-ansi-1, #e06c75)",
  32: "var(--mc-ansi-2, #73c991)",
  33: "var(--mc-ansi-3, #e5c07b)",
  34: "var(--mc-ansi-4, #61afef)",
  35: "var(--mc-ansi-5, #c678dd)",
  36: "var(--mc-ansi-6, #56b6c2)",
  37: "var(--mc-ansi-7, #dcd8cf)",
  90: "var(--mc-ansi-8, #7f848e)",
  91: "var(--mc-ansi-9, #ff7b86)",
  92: "var(--mc-ansi-10, #8ce0a8)",
  93: "var(--mc-ansi-11, #f5d68a)",
  94: "var(--mc-ansi-12, #79c4ff)",
  95: "var(--mc-ansi-13, #df8ef7)",
  96: "var(--mc-ansi-14, #70d6e3)",
  97: "var(--mc-ansi-15, #f8f5ee)",
};

const ANSI_BG = {
  40: "var(--mc-ansi-bg-0, var(--mc-ansi-0, #1a1d24))",
  41: "var(--mc-ansi-bg-1, var(--mc-ansi-1, #8f2d36))",
  42: "var(--mc-ansi-bg-2, var(--mc-ansi-2, #2a6a3f))",
  43: "var(--mc-ansi-bg-3, var(--mc-ansi-3, #7c6021))",
  44: "var(--mc-ansi-bg-4, var(--mc-ansi-4, #26547c))",
  45: "var(--mc-ansi-bg-5, var(--mc-ansi-5, #693678))",
  46: "var(--mc-ansi-bg-6, var(--mc-ansi-6, #21636b))",
  47: "var(--mc-ansi-bg-7, var(--mc-ansi-7, #c8c4bc))",
  100: "var(--mc-ansi-bg-8, var(--mc-ansi-8, #4b5263))",
  101: "var(--mc-ansi-bg-9, var(--mc-ansi-9, #b83b46))",
  102: "var(--mc-ansi-bg-10, var(--mc-ansi-10, #3a8a55))",
  103: "var(--mc-ansi-bg-11, var(--mc-ansi-11, #a8822e))",
  104: "var(--mc-ansi-bg-12, var(--mc-ansi-12, #3774aa))",
  105: "var(--mc-ansi-bg-13, var(--mc-ansi-13, #8f4ba3))",
  106: "var(--mc-ansi-bg-14, var(--mc-ansi-14, #2f8a94))",
  107: "var(--mc-ansi-bg-15, var(--mc-ansi-15, #eae6dc))",
};

const ANSI_256_BASE = [
  "#1e2127", "#e06c75", "#73c991", "#e5c07b", "#61afef", "#c678dd", "#56b6c2", "#dcd8cf",
  "#7f848e", "#ff7b86", "#8ce0a8", "#f5d68a", "#79c4ff", "#df8ef7", "#70d6e3", "#f8f5ee",
];

// Matches OSC, DCS, SOS, PM, APC sequences (7-bit ESC and 8-bit C1 forms).
// eslint-disable-next-line no-control-regex
const DANGEROUS_STRING_SEQ_RE = /(?:\x1b[\]P_X^]|[\x9d\x90\x98\x9e\x9f])[\s\S]*?(?:\x07|\x1b\\|\x9c|$)/g;
// Matches CSI sequences (7-bit ESC[ and 8-bit C1 \x9b). Preserves only valid SGR (ESC[...m).
// eslint-disable-next-line no-control-regex
const CSI_SEQ_RE = /\x1b\[([0-9;:]*m|[0-?]*[ -/]*[@-~])|\x9b[0-?]*[ -/]*[@-~]/g;
// Matches any remaining 2-byte / intermediate ESC sequences and bare ESC.
// eslint-disable-next-line no-control-regex
const OTHER_ESC_RE = /\x1b(?:[ -/]+[@-~]|[@-Z\\-_])?/g;
// Strips C0/C1 control characters except \t (0x09), \n (0x0a), \r (0x0d), and ESC (0x1b).
// eslint-disable-next-line no-control-regex
const CONTROL_CHARS_RE = /[\x00-\x08\x0b\x0c\x0e-\x1a\x1c-\x1f\x7f-\x9f]/g;
// eslint-disable-next-line no-control-regex
const SGR_TOKEN_RE = /\x1b\[([0-9;:]*)m/g;

/**
 * Strips dangerous terminal control sequences (OSC, DCS, APC, PM, SOS,
 * non-SGR CSI, bare ESC, and unsafe C0/C1 controls) while preserving
 * ANSI SGR sequences (\x1b[...m), \n, \r, and \t.
 *
 * @param {string} text
 * @returns {string}
 */
export function sanitizeTerminalText(text) {
  if (text == null) return "";
  // Strip real NUL bytes first so placeholders below can never collide.
  // eslint-disable-next-line no-control-regex
  let s = String(text).replace(/\x00/g, "");

  // 1. Strip OSC / DCS / SOS / PM / APC payloads completely.
  s = s.replace(DANGEROUS_STRING_SEQ_RE, "");

  // 2. Replace CSI sequences: keep valid SGR (\x1b[...m), strip everything else.
  //    Use a private placeholder for kept SGR so step 3 doesn't eat the ESC byte.
  const keptSgr = [];
  s = s.replace(CSI_SEQ_RE, (match, sevenBitBody) => {
    if (sevenBitBody !== undefined && sevenBitBody.endsWith("m")) {
      const idx = keptSgr.length;
      keptSgr.push(match);
      return `\x00SGR${idx}\x00`;
    }
    return "";
  });

  // 3. Strip any remaining ESC sequences or lone ESC.
  s = s.replace(OTHER_ESC_RE, "");

  // 4. Strip disallowed control characters (keeping \t, \n, \r; placeholders use \x00 briefly).
  s = s.replace(CONTROL_CHARS_RE, (ch) => (ch === "\x00" ? "\x00" : ""));

  // 5. Restore preserved SGR sequences.
  if (keptSgr.length > 0) {
    // eslint-disable-next-line no-control-regex
    s = s.replace(/\x00SGR(\d+)\x00/g, (_, idx) => keptSgr[Number(idx)] ?? "");
  }

  return s;
}

/**
 * Sanitizes terminal text and strips all ANSI SGR escape sequences and carriage
 * returns, returning clean plain text suitable for screen-reader speech.
 *
 * @param {string} text
 * @returns {string}
 */
export function stripAnsi(text) {
  return sanitizeTerminalText(text).replace(SGR_TOKEN_RE, "").replace(/\r/g, "");
}

function toFiniteNumber(value) {
  if (value === null || value === undefined || value === "") return NaN;
  const n = Number(value);
  return Number.isFinite(n) ? n : NaN;
}

/**
 * Formats GMCP Char.Vitals into natural spoken prose for screen readers.
 *
 * @param {Record<string, any>|null|undefined} gmcpLatest
 * @returns {string}
 */
export function formatVitalsSpeech(gmcpLatest) {
  const vitals = gmcpLatest && typeof gmcpLatest === "object" ? gmcpLatest["Char.Vitals"] : null;
  if (!vitals || typeof vitals !== "object") {
    return "No vitals available yet.";
  }

  const parts = [];
  const addVital = (label, curRaw, maxRaw) => {
    const cur = toFiniteNumber(curRaw);
    if (!Number.isFinite(cur)) return;
    const max = toFiniteNumber(maxRaw);
    if (Number.isFinite(max) && max > 0) {
      parts.push(`${label} ${cur} of ${max}.`);
    } else {
      parts.push(`${label} ${cur}.`);
    }
  };

  addVital("Hit points", vitals.hp, vitals.maxhp ?? vitals.max_hp);
  addVital("Mana", vitals.mana, vitals.maxmana ?? vitals.max_mana);
  addVital("Move", vitals.mv ?? vitals.move, vitals.maxmv ?? vitals.maxmove ?? vitals.max_mv);

  return parts.length > 0 ? parts.join(" ") : "No vitals available yet.";
}

/**
 * Formats GMCP Room.Info into natural spoken prose while strictly honoring privacy masks.
 *
 * @param {Record<string, any>|null|undefined} gmcpLatest
 * @param {string} [mask]
 * @returns {string}
 */
export function formatRoomSpeech(gmcpLatest, mask = "none") {
  if (mask === "blackout" || mask === "map") {
    return "Location is currently masked.";
  }
  const room = gmcpLatest && typeof gmcpLatest === "object" ? gmcpLatest["Room.Info"] : null;
  if (!room || typeof room !== "object") {
    return "No room information available yet.";
  }

  const name = typeof room.name === "string" && room.name.trim() ? room.name.trim() : "Unknown room";
  const zone = String(room.zone || room.area || "").trim();
  const locationSentence = zone ? `${name}, in ${zone}.` : `${name}.`;

  const rawExits = Array.isArray(room.exits)
    ? room.exits
    : room.exits && typeof room.exits === "object"
      ? Object.keys(room.exits)
      : [];
  const exits = rawExits.map((ex) => String(ex).trim()).filter(Boolean);

  if (exits.length > 0) {
    return `${locationSentence} Exits: ${exits.join(", ")}.`;
  }
  return locationSentence;
}

/**
 * Formats the latest AI agent decision trace entry into spoken prose while honoring map and blackout
 * masking. Under the map mask no trace text is spoken: a choice, candidate, goal or note can name the
 * hidden room even when the room itself was never sent as Room.Info.
 *
 * @param {Array<Record<string, any>>|null|undefined} recentAgent
 * @param {string} [mask]
 * @param {string} [fallbackName]
 * @returns {string}
 */
export function formatAgentSpeech(recentAgent, mask = "none", fallbackName = "Agent") {
  if (mask === "blackout") {
    return "Stream is currently blacked out.";
  }
  if (mask === "map") {
    return "Agent decision trace is masked while location is masked.";
  }
  if (!Array.isArray(recentAgent) || recentAgent.length === 0) {
    return "No AI decision trace available.";
  }

  const latest = recentAgent[recentAgent.length - 1];
  if (!latest || typeof latest !== "object") {
    return "No AI decision trace available.";
  }

  const actor = String(latest.agent || latest.actor || latest.name || fallbackName || "Agent").trim();
  const choice = latest.choice != null ? String(latest.choice).trim() : "";
  const note = latest.note != null ? String(latest.note).trim() : "";
  const goal = latest.goal != null ? String(latest.goal).trim() : "";

  const ensurePeriod = (s) => (/[.!?]$/.test(s) ? s : `${s}.`);
  const parts = [];
  if (choice) {
    parts.push(`${actor} chose ${choice}.`);
  }
  if (note) {
    parts.push(ensurePeriod(note));
  } else if (!choice && goal) {
    parts.push(`${actor} goal: ${ensurePeriod(goal)}`);
  } else if (!choice) {
    parts.push(`${actor} recorded a decision.`);
  }

  return parts.join(" ");
}

// While location is masked (map/blackout) the free-text agent goal in stream
// metadata is withheld for the same reason agent frames are: it can name the
// hidden room. Returns the original object when there is nothing to scrub.
function scrubMaskedMetaGoal(meta, mask) {
  if (mask !== "map" && mask !== "blackout") return meta;
  if (!meta || typeof meta !== "object" || !meta.agent || typeof meta.agent !== "object" || !meta.agent.goal) {
    return meta;
  }
  return { ...meta, agent: { ...meta.agent, goal: "" } };
}

/**
 * Escapes HTML special characters.
 * @param {string} text
 * @returns {string}
 */
export function escapeHtml(text) {
  return String(text)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");
}

function clampByte(n) {
  if (!Number.isFinite(n)) return 0;
  return Math.max(0, Math.min(255, Math.trunc(n)));
}

function xterm256Color(index) {
  const n = Math.trunc(index);
  if (!Number.isFinite(n) || n < 0 || n > 255) return null;
  if (n < 16) return ANSI_256_BASE[n];
  if (n < 232) {
    const i = n - 16;
    const steps = [0, 95, 135, 175, 215, 255];
    const r = steps[Math.floor(i / 36)];
    const g = steps[Math.floor((i % 36) / 6)];
    const b = steps[i % 6];
    return `rgb(${r},${g},${b})`;
  }
  const gray = 8 + (n - 232) * 10;
  return `rgb(${gray},${gray},${gray})`;
}

function emptyStyle() {
  return {
    bold: false,
    dim: false,
    italic: false,
    underline: false,
    fg: null,
    bg: null,
  };
}

function isFixedColor(color) {
  return Boolean(color) && !color.startsWith("var(");
}

function styleToCss(style) {
  const parts = [];
  if (style.bold) parts.push("font-weight:700");
  if (style.dim) parts.push("opacity:0.7");
  if (style.italic) parts.push("font-style:italic");
  if (style.underline) parts.push("text-decoration:underline");
  if (style.fg) parts.push(`color:${style.fg}`);
  if (style.bg) parts.push(`background-color:${style.bg}`);
  // 256-color and truecolor values bypass the themed palette. Repeat them as
  // custom properties so a high-contrast theme can adjust them in CSS.
  if (isFixedColor(style.fg)) parts.push(`--mc-sgr-fg:${style.fg}`);
  if (isFixedColor(style.bg)) parts.push(`--mc-sgr-bg:${style.bg}`);
  return parts.join(";");
}

function applySgrParams(style, rawParams) {
  if (!rawParams) {
    return emptyStyle();
  }
  const tokens = rawParams.split(";").map((part) => part.split(":"));
  const next = { ...style };

  for (let i = 0; i < tokens.length; i++) {
    const seg = tokens[i];
    const code = seg[0] === "" ? 0 : Number(seg[0]);
    if (!Number.isFinite(code)) continue;

    if (code === 0) {
      next.bold = false;
      next.dim = false;
      next.italic = false;
      next.underline = false;
      next.fg = null;
      next.bg = null;
    } else if (code === 1) {
      next.bold = true;
    } else if (code === 2) {
      next.dim = true;
    } else if (code === 3) {
      next.italic = true;
    } else if (code === 4) {
      next.underline = true;
    } else if (code === 22) {
      next.bold = false;
      next.dim = false;
    } else if (code === 23) {
      next.italic = false;
    } else if (code === 24) {
      next.underline = false;
    } else if (code in ANSI_FG) {
      next.fg = ANSI_FG[code];
    } else if (code === 39) {
      next.fg = null;
    } else if (code in ANSI_BG) {
      next.bg = ANSI_BG[code];
    } else if (code === 49) {
      next.bg = null;
    } else if (code === 38 || code === 48) {
      const target = code === 38 ? "fg" : "bg";
      // Colon subparameter form: 38:5:N or 38:2::R:G:B or 38:2:R:G:B
      if (seg.length >= 3 && seg[1] === "5") {
        const c = xterm256Color(Number(seg[2]));
        if (c) next[target] = c;
      } else if (seg.length >= 5 && seg[1] === "2") {
        const offset = seg.length >= 6 ? 3 : 2;
        const r = clampByte(Number(seg[offset]));
        const g = clampByte(Number(seg[offset + 1]));
        const b = clampByte(Number(seg[offset + 2]));
        next[target] = `rgb(${r},${g},${b})`;
      } else if (i + 2 < tokens.length && tokens[i + 1][0] === "5") {
        // Semicolon form: 38;5;N
        const c = xterm256Color(Number(tokens[i + 2][0]));
        if (c) next[target] = c;
        i += 2;
      } else if (i + 4 < tokens.length && tokens[i + 1][0] === "2") {
        // Semicolon form: 38;2;R;G;B
        const r = clampByte(Number(tokens[i + 2][0]));
        const g = clampByte(Number(tokens[i + 3][0]));
        const b = clampByte(Number(tokens[i + 4][0]));
        next[target] = `rgb(${r},${g},${b})`;
        i += 4;
      }
    }
  }

  return next;
}

/**
 * Sanitizes terminal text, HTML-escapes all content first, then converts ANSI
 * SGR sequences (basic profile) into clean <span> markup.
 *
 * @param {string} text
 * @returns {string}
 */
export function ansiToHtml(text) {
  if (text == null) return "";
  // Strip real NUL bytes first so sanitizeTerminalText placeholder can never collide.
  // eslint-disable-next-line no-control-regex
  const preClean = String(text).replace(/\x00/g, "");
  const sanitized = sanitizeTerminalText(preClean).replaceAll("\r\n", "\n").replaceAll("\r", "");
  const escaped = escapeHtml(sanitized);

  let style = emptyStyle();
  let spanOpen = false;
  let out = "";
  let lastIndex = 0;
  SGR_TOKEN_RE.lastIndex = 0;

  let match;
  while ((match = SGR_TOKEN_RE.exec(escaped)) !== null) {
    const chunk = escaped.slice(lastIndex, match.index);
    if (chunk.length > 0) {
      const css = styleToCss(style);
      if (css) {
        if (!spanOpen) {
          out += `<span style="${css}">`;
          spanOpen = true;
        }
        out += chunk;
      } else {
        if (spanOpen) {
          out += "</span>";
          spanOpen = false;
        }
        out += chunk;
      }
    }

    const nextStyle = applySgrParams(style, match[1]);
    const prevCss = styleToCss(style);
    const nextCss = styleToCss(nextStyle);
    if (prevCss !== nextCss && spanOpen) {
      out += "</span>";
      spanOpen = false;
    }
    style = nextStyle;
    lastIndex = SGR_TOKEN_RE.lastIndex;
  }

  const tail = escaped.slice(lastIndex);
  if (tail.length > 0) {
    const css = styleToCss(style);
    if (css) {
      if (!spanOpen) {
        out += `<span style="${css}">`;
        spanOpen = true;
      }
      out += tail;
    } else {
      if (spanOpen) {
        out += "</span>";
        spanOpen = false;
      }
      out += tail;
    }
  }

  if (spanOpen) {
    out += "</span>";
  }

  return out;
}

/**
 * Parses a .mcast NDJSON replay/clip string into { header, frames }.
 * Supports the standard [dt_ms, code, data, pane?] tuple format as well as
 * 5-tuple [seq, dt_ms, code, data, pane?] and Frame objects.
 *
 * @param {string} ndjsonText
 * @returns {{ header: object, frames: Array<{ seq: number, dt_ms: number, code: string, data: any, pane: string }> }}
 */
export function parseMcast(ndjsonText) {
  if (typeof ndjsonText !== "string") {
    throw new Error("parseMcast expects an NDJSON string");
  }
  const rawLines = ndjsonText
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);

  if (rawLines.length === 0) {
    throw new Error("Invalid .mcast file: empty input");
  }

  let header;
  try {
    header = JSON.parse(rawLines[0]);
  } catch (err) {
    throw new Error(`Invalid .mcast header JSON: ${err.message}`);
  }
  if (!header || typeof header !== "object" || Array.isArray(header)) {
    throw new Error("Invalid .mcast header: expected JSON object on line 1");
  }

  const frames = [];
  for (let i = 1; i < rawLines.length; i++) {
    let parsed;
    try {
      parsed = JSON.parse(rawLines[i]);
    } catch (err) {
      throw new Error(`Invalid .mcast frame JSON on line ${i + 1}: ${err.message}`);
    }

    if (Array.isArray(parsed)) {
      if (parsed.length < 3) {
        throw new Error(`Invalid .mcast frame tuple on line ${i + 1}: expected at least 3 elements`);
      }
      // Distinguish [dt_ms, code, data, pane?] vs [seq, dt_ms, code, data, pane?]
      if (typeof parsed[1] === "string") {
        frames.push({
          seq: frames.length + 1,
          dt_ms: Math.max(0, Number(parsed[0]) || 0),
          code: parsed[1],
          data: parsed[2],
          pane: parsed[3] ? String(parsed[3]) : DEFAULT_PANE,
        });
      } else if (typeof parsed[2] === "string") {
        frames.push({
          seq: Number(parsed[0]) || frames.length + 1,
          dt_ms: Math.max(0, Number(parsed[1]) || 0),
          code: parsed[2],
          data: parsed[3],
          pane: parsed[4] ? String(parsed[4]) : DEFAULT_PANE,
        });
      } else {
        throw new Error(`Invalid .mcast frame code on line ${i + 1}`);
      }
    } else if (parsed && typeof parsed === "object" && typeof parsed.code === "string") {
      frames.push({
        seq: Number(parsed.seq) || frames.length + 1,
        dt_ms: Math.max(0, Number(parsed.dt_ms) || 0),
        code: parsed.code,
        data: parsed.data,
        pane: parsed.pane ? String(parsed.pane) : DEFAULT_PANE,
      });
    } else {
      throw new Error(`Invalid .mcast frame format on line ${i + 1}`);
    }
  }

  return { header, frames };
}

/**
 * Parses a URL string and returns a clean HTTP(S) URL, or null if invalid or
 * using a disallowed scheme (rejects javascript:, data:, and protocol-relative //...).
 *
 * @param {string|null|undefined} raw
 * @returns {string|null}
 */
export function safeHttpUrl(raw) {
  if (!raw || typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed || trimmed.startsWith("//")) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === "http:" || parsed.protocol === "https:") {
      return parsed.href;
    }
    return null;
  } catch {
    return null;
  }
}

/**
 * Converts an HTTP(S) or WS(S) hub URL into a WebSocket watch URL for the given streamId.
 *
 * @param {string} hubUrl
 * @param {string} streamId
 * @returns {string}
 */
export function buildWatchWsUrl(hubUrl, streamId) {
  const raw = String(hubUrl || "").trim();
  let candidate = raw;
  if (!candidate && typeof window !== "undefined" && window.location) {
    candidate = window.location.origin;
  }
  let parsed;
  try {
    parsed = new URL(candidate);
  } catch (err) {
    throw new Error(`Invalid hub URL "${raw}": ${err.message}`);
  }
  if (parsed.protocol === "https:") {
    parsed.protocol = "wss:";
  } else if (parsed.protocol === "http:") {
    parsed.protocol = "ws:";
  } else if (parsed.protocol !== "ws:" && parsed.protocol !== "wss:") {
    throw new Error(`Unsupported hub URL protocol: ${parsed.protocol}`);
  }
  const wsBase = parsed.href.replace(/\/+$/, "");
  return `${wsBase}/v1/watch/${encodeURIComponent(streamId)}`;
}

/**
 * Builds composable, honest capability pill segments from StreamMeta or StreamSummary.
 *
 * @param {object|null|undefined} meta
 * @param {number|null|undefined} [effectiveDelaySec]
 * @returns {{ verified: boolean, isAI: boolean, privacyMode: string, delaySec: number, parts: string[], label: string }}
 */
export function formatCapabilities(meta, effectiveDelaySec) {
  const caps = meta?.capabilities || {};
  const verified = Boolean(caps.verified_mud);
  const isAI = meta?.broadcaster_type === "ai";
  const privacyMode = caps.privacy_mode || "none";
  const rawDelay =
    effectiveDelaySec !== undefined && effectiveDelaySec !== null
      ? effectiveDelaySec
      : (meta?.effective_delay_sec ?? meta?.delay_sec ?? 0);
  const delaySec = Number(rawDelay) || 0;

  const parts = [];
  if (verified) parts.push("✓ Verified MUD");
  if (isAI) parts.push("AI Agent");

  if (privacyMode === "structural") {
    parts.push("Structural filter");
  } else if (privacyMode === "heuristic") {
    parts.push("Heuristic filter");
  } else {
    parts.push(caps.privacy_mode === "none" ? "No privacy filter" : "Privacy unknown");
  }

  if (delaySec > 0) {
    parts.push(`${delaySec}s delay`);
  }

  return {
    verified,
    isAI,
    privacyMode,
    delaySec,
    parts,
    label: parts.join(" · "),
  };
}

function appendOutputLines(target, chunk, maxLines) {
  const text = String(chunk ?? "");
  if (!text) return;
  const segments = text.split(/(?<=\n)/);
  for (const seg of segments) {
    if (!seg) continue;
    if (target.length > 0 && !target[target.length - 1].endsWith("\n")) {
      target[target.length - 1] += seg;
    } else {
      target.push(seg);
    }
  }
  if (target.length > maxLines) {
    target.splice(0, target.length - maxLines);
  }
}

/**
 * Live MCSP v0.2 WebSocket viewer client.
 */
export class MUDcastClient extends EventTarget {
  /**
   * @param {string} streamId
   * @param {string} [hubUrl]
   * @param {{ maxLines?: number, maxAgentTrace?: number, WebSocket?: typeof WebSocket, reconnectBaseMs?: number, reconnectMaxMs?: number, pingIntervalMs?: number }} [options]
   */
  constructor(streamId, hubUrl = typeof window !== "undefined" ? window.location.origin : "", options = {}) {
    super();
    this.streamId = streamId;
    this.hubUrl = hubUrl;
    this.maxLines = options.maxLines ?? MAX_LINES;
    this.maxAgentTrace = options.maxAgentTrace ?? MAX_AGENT_TRACE;
    this._WebSocket = options.WebSocket ?? globalThis.WebSocket;
    this._reconnectBaseMs = options.reconnectBaseMs ?? 500;
    this._reconnectMaxMs = options.reconnectMaxMs ?? 15000;
    // Invalid or missing values fall back to the default; the keepalive cannot be disabled
    // because every hub built from this repo enforces the 60s viewer read timeout.
    this._pingIntervalMs = normalizePingIntervalMs(options.pingIntervalMs ?? WATCH_PING_INTERVAL_MS);

    this.meta = null;
    this.state = "idle";
    this.mask = "none";
    this.viewerCount = 0;
    this.gmcpLatest = {};
    this.recentAgent = [];
    this.lines = [];
    this.lastSeq = 0;
    this.lastSeqByPane = new Map();
    this.effectiveDelaySec = null;
    this.connected = false;

    this._ws = null;
    this._closed = false;
    this._ended = false;
    this._attempt = 0;
    this._reconnectTimer = null;
    this._pingTimer = null;
  }

  get wsUrl() {
    return buildWatchWsUrl(this.hubUrl, this.streamId);
  }

  connect() {
    if (this._ws) {
      this._teardownSocket();
    }
    this._stopPing();
    this._closed = false;
    this._ended = false;
    this._clearReconnectTimer();
    this._openSocket();
    return this;
  }

  disconnect() {
    this._closed = true;
    this._clearReconnectTimer();
    this._teardownSocket();
    this.connected = false;
    if (this.state !== "ended") {
      this.state = "idle";
      this._emit("status", { state: this.state, mask: this.mask });
    }
  }

  close() {
    this.disconnect();
  }

  _openSocket() {
    if (this._closed || this._ended) return;
    if (typeof this._WebSocket !== "function") {
      this.state = "error";
      this._emit("error", { code: "no_websocket", message: "WebSocket API unavailable", retryable: false });
      return;
    }

    this.state = this._attempt > 0 ? "reconnecting" : "connecting";
    this._emit("status", { state: this.state, mask: this.mask });

    const ws = new this._WebSocket(this.wsUrl);
    this._ws = ws;

    ws.addEventListener("open", () => {
      if (this._ws !== ws) return;
      this.connected = true;
      this._attempt = 0;
      this._startPing(ws);
    });

    ws.addEventListener("message", (event) => {
      if (this._ws !== ws) return;
      this._handleMessage(event.data);
    });

    ws.addEventListener("error", () => {
      if (this._ws !== ws) return;
      this._emit("error", { code: "ws_error", message: "WebSocket connection error", retryable: true });
    });

    ws.addEventListener("close", () => {
      if (this._ws !== ws) return;
      this._stopPing();
      this._ws = null;
      this.connected = false;
      if (!this._closed && !this._ended) {
        this._scheduleReconnect();
      }
    });
  }

  /**
   * Starts the JSON keepalive for `ws`. Scoped to that socket: it only runs while `ws`
   * is the current, open socket and is cleared on close, teardown, and disconnect.
   */
  _startPing(ws) {
    this._stopPing();
    this._pingTimer = setInterval(() => {
      if (this._ws !== ws || this._closed) {
        this._stopPing();
        return;
      }
      try {
        ws.send(WATCH_PING_PAYLOAD);
      } catch {
        // Socket is no longer usable; its pending "close" event drives reconnect.
        this._stopPing();
      }
    }, this._pingIntervalMs);
  }

  _stopPing() {
    if (this._pingTimer !== null) {
      clearInterval(this._pingTimer);
      this._pingTimer = null;
    }
  }

  _teardownSocket() {
    const ws = this._ws;
    this._stopPing();
    this._ws = null;
    if (ws) {
      try {
        ws.close();
      } catch {
        // Ignore close errors on torn-down sockets.
      }
    }
  }

  _clearReconnectTimer() {
    if (this._reconnectTimer !== null) {
      clearTimeout(this._reconnectTimer);
      this._reconnectTimer = null;
    }
  }

  _scheduleReconnect() {
    this._clearReconnectTimer();
    const exp = Math.min(this._reconnectMaxMs, this._reconnectBaseMs * 2 ** this._attempt);
    this._attempt += 1;
    this.state = "reconnecting";
    this._emit("status", { state: this.state, mask: this.mask, retryInMs: exp });
    this._reconnectTimer = setTimeout(() => {
      this._reconnectTimer = null;
      this._openSocket();
    }, exp);
  }

  _handleMessage(raw) {
    let env;
    try {
      env = typeof raw === "string" ? JSON.parse(raw) : JSON.parse(String(raw));
    } catch (err) {
      this._emit("error", { code: "invalid_json", message: err.message, retryable: false });
      return;
    }
    if (!env || typeof env !== "object") return;

    switch (env.type) {
      case "init":
        if (env.init) this._applyInit(env.init);
        break;
      case "frame":
        if (env.frame) this._applyFrame(env.frame);
        break;
      case "viewers":
        if (typeof env.viewer_count === "number") {
          this.viewerCount = env.viewer_count;
          this._emit("viewers", { viewerCount: this.viewerCount });
        }
        break;
      case "error":
        this._emit("error", env.error || { code: "unknown", message: "Stream error", retryable: false });
        break;
      case "pong":
        break;
      default:
        break;
    }
  }

  _applyInit(rawInit) {
    // Scrub masked content before it is stored or re-emitted to consumers.
    let init = rawInit;
    if (rawInit.mask === "blackout") {
      init = { ...rawInit, scrollback: [], gmcp_latest: {}, recent_agent: [], meta: scrubMaskedMetaGoal(rawInit.meta, "blackout") };
    } else if (rawInit.mask === "map") {
      // Stricter map rule: agent traces are withheld entirely, not only Room.Info.
      const gmcp = { ...(rawInit.gmcp_latest || {}) };
      delete gmcp["Room.Info"];
      init = { ...rawInit, gmcp_latest: gmcp, recent_agent: [], meta: scrubMaskedMetaGoal(rawInit.meta, "map") };
    }
    this.meta = init.meta || null;
    this.state = init.state || "live";
    this.mask = init.mask || "none";
    this.effectiveDelaySec = typeof init.effective_delay_sec === "number" ? init.effective_delay_sec : null;
    this.viewerCount = typeof init.viewer_count === "number" ? init.viewer_count : 0;
    this.lastSeq = typeof init.last_seq === "number" ? init.last_seq : 0;
    this.lastSeqByPane = new Map();
    if (this.lastSeq > 0) {
      this.lastSeqByPane.set(DEFAULT_PANE, this.lastSeq);
    }
    this.gmcpLatest = init.gmcp_latest && typeof init.gmcp_latest === "object" ? { ...init.gmcp_latest } : {};
    if (this.mask === "map" || this.mask === "blackout") {
      delete this.gmcpLatest["Room.Info"];
    }
    this.recentAgent =
      this.mask === "map" || this.mask === "blackout"
        ? []
        : Array.isArray(init.recent_agent)
          ? init.recent_agent.slice(-this.maxAgentTrace)
          : [];
    this.lines = Array.isArray(init.scrollback) ? init.scrollback.slice(-this.maxLines) : [];
    if (this.state === "ended" || this.state === "stopped") {
      this.state = "ended";
      this._ended = true;
    }
    this._emit("init", init);
  }

  _applyFrame(frame) {
    const pane = frame.pane ? String(frame.pane) : DEFAULT_PANE;
    if (typeof frame.seq === "number" && frame.seq > 0) {
      const prevPaneSeq = this.lastSeqByPane.get(pane) ?? 0;
      if (frame.seq <= prevPaneSeq) {
        return;
      }
      this.lastSeqByPane.set(pane, frame.seq);
      if (frame.seq > this.lastSeq) {
        this.lastSeq = frame.seq;
      }
    }

    // Enforce privacy at the consumer boundary, not only in the bundled player.
    // Keep sequence bookkeeping above so suppressed frames are not replayed after reconnect.
    if (
      this.mask === "blackout" &&
      (frame.code === "o" || frame.code === "g" || frame.code === "a" || frame.code === "m")
    ) {
      return;
    }
    if (this.mask === "map" && frame.code === "a") {
      return;
    }
    if (
      this.mask === "map" &&
      frame.code === "g" &&
      frame.data &&
      typeof frame.data === "object" &&
      frame.data.pkg === "Room.Info"
    ) {
      return;
    }

    switch (frame.code) {
      case "o": {
        const text = typeof frame.data === "string" ? frame.data : String(frame.data ?? "");
        appendOutputLines(this.lines, text, this.maxLines);
        this._emit("output", { text, frame });
        break;
      }
      case "g": {
        const payload = frame.data;
        if (payload && typeof payload === "object" && typeof payload.pkg === "string") {
          this.gmcpLatest[payload.pkg] = payload.data;
          this._emit("gmcp", { pkg: payload.pkg, data: payload.data, frame });
        }
        break;
      }
      case "a": {
        if (this.mask === "map") break;
        const trace = frame.data;
        if (trace && typeof trace === "object") {
          this.recentAgent.push(trace);
          if (this.recentAgent.length > this.maxAgentTrace) {
            this.recentAgent.splice(0, this.recentAgent.length - this.maxAgentTrace);
          }
          this._emit("agent", { trace, frame });
        }
        break;
      }
      case "s": {
        const status = frame.data && typeof frame.data === "object" ? frame.data : {};
        if (typeof status.mask === "string" && status.mask) {
          this.mask = status.mask;
          if (this.mask === "map" || this.mask === "blackout") {
            delete this.gmcpLatest["Room.Info"];
            this.recentAgent = [];
          }
        }
        if (typeof status.delay_sec === "number") {
          this.effectiveDelaySec = status.delay_sec;
          if (this.meta) {
            this.meta = { ...this.meta, delay_sec: status.delay_sec, effective_delay_sec: status.delay_sec };
          }
        }
        if (typeof status.state === "string" && status.state) {
          if (status.state === "stopped" || status.state === "ended") {
            this.state = "ended";
            this._ended = true;
            this._clearReconnectTimer();
          } else {
            this.state = status.state;
          }
        }
        this._emit("status", { ...status, mask: this.mask, state: this.state, frame });
        break;
      }
      case "m": {
        const marker = frame.data && typeof frame.data === "object" ? frame.data : { label: String(frame.data ?? "") };
        this._emit("marker", { ...marker, frame });
        break;
      }
      case "p": {
        this.mask = "blackout";
        this.lines = [];
        this.gmcpLatest = {};
        this.recentAgent = [];
        this._emit("panic", { mask: this.mask, frame });
        this._emit("status", { mask: this.mask, state: this.state, panic: true, frame });
        break;
      }
      case "x": {
        const exit = frame.data && typeof frame.data === "object" ? frame.data : {};
        this.state = "ended";
        this._ended = true;
        this._clearReconnectTimer();
        this._emit("ended", { reason: exit.reason || "stopped", frame });
        this._teardownSocket();
        this.connected = false;
        break;
      }
      default:
        // Unknown optional frame codes are ignored cleanly per MCSP v0.2.
        break;
    }
  }

  _emit(name, detail) {
    this.dispatchEvent(new CustomEvent(name, { detail }));
  }
}

/**
 * Deterministic .mcast NDJSON replayer matching MUDcastClient's event surface.
 */
export class McastReplayer extends EventTarget {
  /**
   * @param {{ header: object, frames: Array<object> } | string} parsed
   * @param {{ maxLines?: number, maxAgentTrace?: number }} [options]
   */
  constructor(parsed, options = {}) {
    super();
    const data = typeof parsed === "string" ? parseMcast(parsed) : parsed;
    this.header = data?.header || {};
    this.frames = Array.isArray(data?.frames) ? data.frames : [];
    this.maxLines = options.maxLines ?? MAX_LINES;
    this.maxAgentTrace = options.maxAgentTrace ?? MAX_AGENT_TRACE;

    this.meta = {
      title: this.header.title || "Untitled Replay",
      mud: this.header.mud || "",
      mud_name: this.header.mud_name || this.header.mud || "",
      broadcaster: this.header.broadcaster || "",
      broadcaster_type: this.header.broadcaster_type || "human",
      character: this.header.character || "",
      play_url: this.header.play_url || "",
      agent: this.header.agent || null,
      capabilities: this.header.capabilities || { verified_mud: false, privacy_mode: "none", delay_enforced: false, profiles: ["basic"] },
      retention: { allow_clips: false, allow_vod: false },
      term: this.header.term || { cols: 80, rows: 28 },
      started_at: this.header.started_at || null,
      delay_sec: 0,
    };

    this.speed = 1;
    this.playing = false;
    this.currentIndex = 0;
    this.elapsedMs = 0;
    this.durationMs = this.frames.reduce((sum, f) => sum + (Number(f.dt_ms) || 0), 0);

    this.mask = "none";
    this.state = "paused";
    this.gmcpLatest = {};
    this.recentAgent = [];
    this.lines = [];
    this._timer = null;
  }

  _resetState() {
    this.mask = "none";
    this.gmcpLatest = {};
    this.recentAgent = [];
    this.lines = [];
    this.elapsedMs = 0;
  }

  _makeInitSnapshot() {
    const masked = this.mask === "map" || this.mask === "blackout";
    const gmcpLatest = { ...this.gmcpLatest };
    if (masked) {
      delete gmcpLatest["Room.Info"];
    }
    return {
      meta: scrubMaskedMetaGoal(this.meta, this.mask),
      published_at: this.header.started_at || new Date().toISOString(),
      last_seq: this.currentIndex,
      mask: this.mask,
      state: this.state,
      scrollback: [...this.lines],
      gmcp_latest: gmcpLatest,
      recent_agent: masked ? [] : [...this.recentAgent],
      viewer_count: 0,
    };
  }

  _applyFrame(frame, emitEvents) {
    this.elapsedMs += Number(frame.dt_ms) || 0;
    if (
      this.mask === "blackout" &&
      (frame.code === "o" || frame.code === "g" || frame.code === "a" || frame.code === "m")
    ) {
      return;
    }
    switch (frame.code) {
      case "o": {
        const text = typeof frame.data === "string" ? frame.data : String(frame.data ?? "");
        appendOutputLines(this.lines, text, this.maxLines);
        if (emitEvents) this._emit("output", { text, frame });
        break;
      }
      case "g": {
        const payload = frame.data;
        if (payload && typeof payload === "object" && typeof payload.pkg === "string") {
          if (this.mask === "map" && payload.pkg === "Room.Info") {
            break;
          }
          this.gmcpLatest[payload.pkg] = payload.data;
          if (emitEvents) this._emit("gmcp", { pkg: payload.pkg, data: payload.data, frame });
        }
        break;
      }
      case "a": {
        if (this.mask === "map") break;
        const trace = frame.data;
        if (trace && typeof trace === "object") {
          this.recentAgent.push(trace);
          if (this.recentAgent.length > this.maxAgentTrace) {
            this.recentAgent.splice(0, this.recentAgent.length - this.maxAgentTrace);
          }
          if (emitEvents) this._emit("agent", { trace, frame });
        }
        break;
      }
      case "s": {
        const status = frame.data && typeof frame.data === "object" ? frame.data : {};
        if (typeof status.mask === "string" && status.mask) {
          this.mask = status.mask;
          if (this.mask === "map" || this.mask === "blackout") {
            delete this.gmcpLatest["Room.Info"];
            this.recentAgent = [];
          }
        }
        if (emitEvents) this._emit("status", { ...status, mask: this.mask, state: this.state, frame });
        break;
      }
      case "m": {
        if (emitEvents) {
          const marker = frame.data && typeof frame.data === "object" ? frame.data : { label: String(frame.data ?? "") };
          this._emit("marker", { ...marker, frame });
        }
        break;
      }
      case "p": {
        this.mask = "blackout";
        this.lines = [];
        this.gmcpLatest = {};
        this.recentAgent = [];
        if (emitEvents) {
          this._emit("panic", { mask: this.mask, frame });
          this._emit("status", { mask: this.mask, state: this.state, panic: true, frame });
        }
        break;
      }
      case "x": {
        if (emitEvents) {
          const exit = frame.data && typeof frame.data === "object" ? frame.data : {};
          this._emit("ended", { reason: exit.reason || "eof", frame });
        }
        break;
      }
      default:
        break;
    }
  }

  _clearTimer() {
    if (this._timer !== null) {
      clearTimeout(this._timer);
      this._timer = null;
    }
  }

  _scheduleNext() {
    this._clearTimer();
    if (!this.playing) return;
    if (this.currentIndex >= this.frames.length) {
      this.playing = false;
      this.state = "ended";
      this._emit("status", { state: this.state, mask: this.mask });
      this._emit("ended", { reason: "eof" });
      return;
    }
    const frame = this.frames[this.currentIndex];
    const delay = Math.max(0, Math.round((Number(frame.dt_ms) || 0) / this.speed));
    this._timer = setTimeout(() => {
      this._timer = null;
      if (!this.playing) return;
      const current = this.frames[this.currentIndex];
      this.currentIndex += 1;
      this._applyFrame(current, true);
      this._emit("progress", {
        index: this.currentIndex,
        total: this.frames.length,
        elapsedMs: this.elapsedMs,
        durationMs: this.durationMs,
      });
      this._scheduleNext();
    }, delay);
  }

  play() {
    if (this.playing) return this;
    if (this.currentIndex >= this.frames.length) {
      this.seek(0);
    }
    this.playing = true;
    this.state = "replay";
    this._emit("status", { state: this.state, mask: this.mask });
    this._scheduleNext();
    return this;
  }

  pause() {
    this._clearTimer();
    if (!this.playing && this.state === "paused") return this;
    this.playing = false;
    this.state = "paused";
    this._emit("status", { state: this.state, mask: this.mask });
    return this;
  }

  setSpeed(mult) {
    const val = Number(mult);
    if (!Number.isFinite(val) || val <= 0) {
      throw new Error("Replay speed must be a positive number");
    }
    this.speed = val;
    if (this.playing) {
      this._scheduleNext();
    }
    return this;
  }

  seek(index) {
    const target = Math.max(0, Math.min(this.frames.length, Math.trunc(Number(index) || 0)));
    this._clearTimer();
    this._resetState();
    for (let i = 0; i < target; i++) {
      this._applyFrame(this.frames[i], false);
    }
    this.currentIndex = target;
    this._emit("init", this._makeInitSnapshot());
    this._emit("progress", {
      index: this.currentIndex,
      total: this.frames.length,
      elapsedMs: this.elapsedMs,
      durationMs: this.durationMs,
    });
    if (this.playing) {
      this._scheduleNext();
    }
    return this;
  }

  stop() {
    this._clearTimer();
    this.playing = false;
    this.state = "stopped";
    this._resetState();
    this.currentIndex = 0;
    this._emit("init", this._makeInitSnapshot());
    this._emit("status", { state: this.state, mask: this.mask });
    this._emit("progress", {
      index: 0,
      total: this.frames.length,
      elapsedMs: 0,
      durationMs: this.durationMs,
    });
    return this;
  }

  _emit(name, detail) {
    this.dispatchEvent(new CustomEvent(name, { detail }));
  }
}

/**
 * Formats a DVR offset behind live (in milliseconds) into a compact label.
 * Returns "LIVE" when offset is < 1000 ms.
 *
 * @param {number} ms
 * @returns {string}
 */
export function formatRelativeOffset(ms) {
  const totalSec = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  if (totalSec === 0) return "LIVE";
  if (totalSec < 60) return `-${totalSec}s`;
  const min = Math.floor(totalSec / 60);
  const sec = totalSec % 60;
  return sec === 0 ? `-${min}m` : `-${min}m ${sec}s`;
}

/**
 * Formats a clip or replay duration (in milliseconds) as M:SS or H:MM:SS.
 *
 * @param {number} ms
 * @returns {string}
 */
export function formatClipDuration(ms) {
  const totalSec = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  const hrs = Math.floor(totalSec / 3600);
  const min = Math.floor((totalSec % 3600) / 60);
  const sec = totalSec % 60;
  if (hrs > 0) {
    return `${hrs}:${String(min).padStart(2, "0")}:${String(sec).padStart(2, "0")}`;
  }
  return `${min}:${String(sec).padStart(2, "0")}`;
}

function appendTerminalItems(items, text, maxLines) {
  const s = String(text ?? "");
  if (!s) return;
  const segments = s.split(/(?<=\n)/);
  for (const seg of segments) {
    if (!seg) continue;
    const last = items.length > 0 ? items[items.length - 1] : null;
    if (last && last.kind === "output" && !last.text.endsWith("\n")) {
      last.text += seg;
    } else {
      items.push({ kind: "output", text: seg });
    }
  }
  if (items.length > maxLines) {
    items.splice(0, items.length - maxLines);
  }
}

function cloneDvrState(state) {
  return {
    mask: state.mask,
    items: state.items.map((item) => ({ ...item })),
    gmcpLatest: { ...state.gmcpLatest },
    recentAgent: [...state.recentAgent],
  };
}

function applyDvrFrameToState(state, frame, maxLines, maxAgentTrace) {
  if (!frame || typeof frame !== "object") return;
  if (frame.code === "p") {
    state.mask = "blackout";
    state.items = [];
    delete state.gmcpLatest["Room.Info"];
    state.recentAgent = [];
    return;
  }
  if (
    state.mask === "blackout" &&
    (frame.code === "o" || frame.code === "g" || frame.code === "a" || frame.code === "m")
  ) {
    return;
  }
  switch (frame.code) {
    case "o": {
      const text = typeof frame.data === "string" ? frame.data : String(frame.data ?? "");
      appendTerminalItems(state.items, text, maxLines);
      break;
    }
    case "g": {
      const payload = frame.data;
      if (payload && typeof payload === "object" && typeof payload.pkg === "string") {
        if (state.mask === "map" && payload.pkg === "Room.Info") {
          break;
        }
        state.gmcpLatest[payload.pkg] = payload.data;
      }
      break;
    }
    case "a": {
      if (state.mask === "map") break;
      const trace = frame.data;
      if (trace && typeof trace === "object") {
        state.recentAgent.push(trace);
        if (state.recentAgent.length > maxAgentTrace) {
          state.recentAgent.splice(0, state.recentAgent.length - maxAgentTrace);
        }
      }
      break;
    }
    case "m": {
      const label =
        frame.data && typeof frame.data === "object"
          ? String(frame.data.label || "Marker")
          : String(frame.data ?? "Marker");
      state.items.push({ kind: "marker", label });
      if (state.items.length > maxLines) {
        state.items.splice(0, state.items.length - maxLines);
      }
      break;
    }
    case "s": {
      const status = frame.data && typeof frame.data === "object" ? frame.data : {};
      if (typeof status.mask === "string" && status.mask) {
        state.mask = status.mask;
        if (state.mask === "map" || state.mask === "blackout") {
          delete state.gmcpLatest["Room.Info"];
          state.recentAgent = [];
        }
      }
      break;
    }
    default:
      break;
  }
}

/**
 * Bounded Live DVR frame buffer for in-progress streams.
 * Starts from an InitSnapshot base state, buffers up to maxFrames published frames,
 * folds evicted frames into the base state, and enforces panic purge & blackout masking.
 */
export class LiveDvrBuffer {
  /**
   * @param {{ maxFrames?: number, maxLines?: number, maxAgentTrace?: number }} [options]
   */
  constructor(options = {}) {
    this.maxFrames = Math.max(1, Number(options.maxFrames) || 5000);
    this.maxLines = Math.max(1, Number(options.maxLines) || MAX_LINES);
    this.maxAgentTrace = Math.max(1, Number(options.maxAgentTrace) || MAX_AGENT_TRACE);
    this.reset(null);
  }

  get length() {
    return this._entries.length;
  }

  /**
   * Wall-clock time range covered by buffered frames, or null when empty.
   * Used to disclose the actual time range before saving a clip.
   *
   * @returns {{ startMs: number, endMs: number } | null}
   */
  timeRange() {
    if (this._entries.length === 0) return null;
    return {
      startMs: this._entries[0].ts,
      endMs: this._entries[this._entries.length - 1].ts,
    };
  }

  /**
   * Resets the buffer to an optional InitSnapshot base state.
   *
   * @param {object|null|undefined} initSnapshot
   * @param {number} [timestampMs]
   */
  reset(initSnapshot = null, timestampMs = Date.now()) {
    const mask = initSnapshot?.mask || "none";
    const isBlackout = mask === "blackout";
    const gmcpLatest =
      !isBlackout && initSnapshot?.gmcp_latest && typeof initSnapshot.gmcp_latest === "object"
        ? { ...initSnapshot.gmcp_latest }
        : {};
    if (mask === "map" || isBlackout) {
      delete gmcpLatest["Room.Info"];
    }
    const items = [];
    if (!isBlackout && Array.isArray(initSnapshot?.scrollback)) {
      for (const line of initSnapshot.scrollback.slice(-this.maxLines)) {
        items.push({ kind: "output", text: String(line ?? "") });
      }
    }
    const recentAgent =
      !isBlackout && mask !== "map" && Array.isArray(initSnapshot?.recent_agent)
        ? initSnapshot.recent_agent.slice(-this.maxAgentTrace)
        : [];

    this._base = {
      mask,
      items,
      gmcpLatest,
      recentAgent,
    };
    this._baseTs = Number.isFinite(timestampMs) ? timestampMs : Date.now();
    this._entries = [];
  }

  /**
   * Appends a published frame to the DVR buffer.
   * On CodePanic ("p"), wipes the entire buffered timeline and enters blackout.
   *
   * @param {object} frame
   * @param {number} [timestampMs]
   * @returns {{ wiped: boolean, length: number }}
   */
  push(frame, timestampMs = Date.now()) {
    const ts = Number.isFinite(timestampMs) ? timestampMs : Date.now();
    if (!frame || typeof frame !== "object") {
      return { wiped: false, length: this._entries.length };
    }
    if (frame.code === "p") {
      this._base = {
        mask: "blackout",
        items: [],
        gmcpLatest: {},
        recentAgent: [],
      };
      this._baseTs = ts;
      this._entries = [];
      return { wiped: true, length: 0 };
    }

    this._entries.push({ frame, ts });
    if (this._entries.length > this.maxFrames) {
      const evicted = this._entries.shift();
      applyDvrFrameToState(this._base, evicted.frame, this.maxLines, this.maxAgentTrace);
      this._baseTs = evicted.ts;
    }
    return { wiped: false, length: this._entries.length };
  }

  /**
   * Returns how many milliseconds behind the latest frame the given index is.
   *
   * @param {number} index
   * @returns {number}
   */
  offsetMsAt(index) {
    const total = this._entries.length;
    if (total === 0) return 0;
    const clamped = Math.max(0, Math.min(total, Math.trunc(Number(index) || 0)));
    if (clamped >= total) return 0;
    const latestTs = this._entries[total - 1].ts;
    const targetTs = clamped === 0 ? this._baseTs : this._entries[clamped - 1].ts;
    return Math.max(0, latestTs - targetTs);
  }

  /**
   * Reconstructs terminal, GMCP, agent, and mask state at the given frame index.
   *
   * @param {number} index
   * @returns {{ index: number, total: number, items: Array<{kind: string, text?: string, label?: string}>, gmcpLatest: Record<string, any>, recentAgent: Array<any>, mask: string, offsetMs: number }}
   */
  snapshotAt(index) {
    const total = this._entries.length;
    const clamped = Math.max(0, Math.min(total, Math.trunc(Number(index) || 0)));
    const state = cloneDvrState(this._base);
    for (let i = 0; i < clamped; i++) {
      applyDvrFrameToState(state, this._entries[i].frame, this.maxLines, this.maxAgentTrace);
    }
    return {
      index: clamped,
      total,
      items: state.items,
      gmcpLatest: state.gmcpLatest,
      recentAgent: state.recentAgent,
      mask: state.mask,
      offsetMs: this.offsetMsAt(clamped),
    };
  }
}
