// Page-side accessibility measurements for surfaces.browser.test.mjs. They look
// through open shadow roots and report only what is on screen. Each returns a
// list of readable problems, empty when there are none.
export const AUDIT = String.raw`
window.audit = (() => {
  const all = (root = document) => [...root.querySelectorAll("*")].flatMap((n) => (n.shadowRoot ? [n, ...all(n.shadowRoot)] : [n]));
  const up = (n) => n.assignedSlot ?? n.parentElement ?? n.getRootNode().host ?? null;
  const name = (n) => (n.localName + (n.id ? "#" + n.id : "") + (n.dataset?.el ? "[" + n.dataset.el + "]" : "")
    + (typeof n.className === "string" && n.className ? "." + n.className.trim().split(/\s+/)[0] : "") + " '" + n.textContent.trim().replace(/\s+/g, " ").slice(0, 28) + "'");
  const shown = (n) => n.checkVisibility({ opacityProperty: true, visibilityProperty: true });
  // Clipped to nothing: text for screen readers, or a skip link waiting above the page.
  const offscreen = (n) => { for (let e = n; e; e = up(e)) { const s = getComputedStyle(e); const r = e.getBoundingClientRect();
    if (s.clipPath === "inset(50%)" || (r.width <= 1 && r.height <= 1 && s.overflow === "hidden") || (s.position === "absolute" && r.bottom < -500)) return true; } return false; };

  const canvas = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  const rgba = (color) => { canvas.clearRect(0, 0, 1, 1); canvas.fillStyle = color; canvas.fillRect(0, 0, 1, 1);
    const [r, g, b, a] = canvas.getImageData(0, 0, 1, 1).data; return [r, g, b, a / 255]; };
  const over = ([r, g, b, a], under) => [r, g, b].map((v, i) => v * a + under[i] * (1 - a));
  const lum = (c) => { const [r, g, b] = c.map((v) => (v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
  const ratio = (a, b) => { const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x); return (hi + 0.05) / (lo + 0.05); };
  const ground = (n) => { const layers = []; for (let e = n; e; e = up(e)) { const c = rgba(getComputedStyle(e).backgroundColor); if (c[3] > 0) layers.push(c); if (c[3] === 1) break; }
    return layers.reverse().reduce((under, c) => over(c, under), [255, 255, 255]); };

  return {
    contrast(min) {
      const bad = new Set(); let checked = 0;
      for (const n of all()) {
        if (![...n.childNodes].some((c) => c.nodeType === 3 && c.textContent.trim()) || !shown(n) || offscreen(n)) continue;
        // Not covered: disabled controls (exempt), and SVG text, which is painted with fill over shapes.
        if (n.closest("script, style, option, title, svg, :disabled, [aria-disabled='true']")) continue;
        const s = getComputedStyle(n); const size = parseFloat(s.fontSize);
        const large = size >= 24 || (size >= 18.66 && Number(s.fontWeight) >= 700);
        const bg = ground(n); const r = ratio(over(rgba(s.color), bg), bg); checked++;
        const need = min >= 7 ? (large ? 4.5 : 7) : large ? 3 : 4.5;
        if (r < need - 0.005) bad.add(name(n) + " " + r.toFixed(2) + " needs " + need);
      }
      return checked ? [...bad] : ["nothing was checked"];
    },
    /** Text fields whose edge is under 3:1 against the page around them. */
    fields() {
      const bad = [];
      for (const n of all().filter((e) => e.matches("input:not([type=radio], [type=checkbox], [type=range], [type=hidden]), textarea") && shown(e))) {
        const bg = ground(up(n)); const r = Math.max(ratio(over(rgba(getComputedStyle(n).borderBottomColor), bg), bg), ratio(ground(n), bg));
        if (r < 3) bad.push(name(n) + " " + r.toFixed(2));
      }
      return bad;
    },
    controls() {
      return all().filter((n) => n.matches("a[href], button, summary, select, textarea, input:not([type=hidden])") && shown(n) || n.matches(".theme-picker select"));
    },
    /** Controls with no name, duplicate ids, and references to ids that do not exist. */
    names() {
      const bad = [];
      for (const n of this.controls()) {
        const label = n.getAttribute("aria-label") || n.labels?.length && [...n.labels].map((l) => l.textContent).join("").trim()
          || n.getAttribute("aria-labelledby") || (!n.matches("input, select, textarea") && n.textContent.trim()) || n.querySelector("img[alt]:not([alt=''])")?.alt;
        if (!label) bad.push("no name: " + name(n));
      }
      for (const n of all()) {
        if (n.localName === "img" && !n.hasAttribute("alt")) bad.push("no alt: " + name(n));
        const root = n.getRootNode();
        if (n.id && root.querySelectorAll("#" + CSS.escape(n.id)).length > 1) bad.push("duplicate id: " + n.id);
        for (const attr of ["aria-labelledby", "aria-describedby", "for"]) for (const id of (n.getAttribute(attr) ?? "").split(/\s+/).filter(Boolean))
          if (!root.getElementById(id)) bad.push(attr + " to missing #" + id + ": " + name(n));
        if (n.hasAttribute("aria-label") && ["span", "div", "p"].includes(n.localName) && !n.hasAttribute("role")) bad.push("aria-label on a plain " + name(n));
      }
      return [...new Set(bad)];
    },
    targets(min) {
      const bad = [];
      for (const n of this.controls()) {
        if (offscreen(n)) continue;
        // A link inside a sentence is exempt from a minimum size.
        if (n.localName === "a" && getComputedStyle(n).display === "inline") continue;
        const box = (n.matches("input[type=radio], input[type=checkbox]") && n.labels?.[0]) || n; const a = n.getBoundingClientRect(), b = box.getBoundingClientRect();
        const w = Math.max(a.width, b.width), h = Math.max(a.height, b.height);
        if (h < min - 0.5 || w < Math.min(min, 24) - 0.5) bad.push(name(n) + " " + Math.round(w) + "x" + Math.round(h));
      }
      return bad;
    },
    /** What has focus now: a visible ring, and not covered by something else. */
    focus() {
      let n = document.activeElement; while (n?.shadowRoot?.activeElement) n = n.shadowRoot.activeElement;
      if (!n || n === document.body) return null;
      const r = n.getClientRects()[0] ?? n.getBoundingClientRect(); const bad = []; // the first line of a wrapped link
      let ring = false;
      for (let e = n, i = 0; e && i < 3; e = up(e), i++) { const s = getComputedStyle(e); if (s.outlineStyle !== "none" && parseFloat(s.outlineWidth) >= 2 && rgba(s.outlineColor)[3] > 0) { ring = true; break; } }
      if (!ring) bad.push("no focus ring");
      const points = [[0.5, 0.5], [0.1, 0.2], [0.9, 0.2], [0.1, 0.8], [0.9, 0.8]].map(([x, y]) => [r.left + r.width * x, r.top + r.height * y]);
      const inside = (hit) => { for (let e = hit; e; e = up(e)) if (e === n || e.contains(n) && e.localName === "label") return true; return false; };
      const top = (x, y) => { let h = document.elementFromPoint(x, y); while (h?.shadowRoot) { const d = h.shadowRoot.elementFromPoint(x, y); if (!d || d === h) break; h = d; } return h; };
      if (!points.some(([x, y]) => inside(top(x, y)))) bad.push("covered or off screen at " + Math.round(r.top) + " by " + (top(...points[0]) ? name(top(...points[0])) : "nothing"));
      return { at: name(n), bad };
    },
  };
})();`;
