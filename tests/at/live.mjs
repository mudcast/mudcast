/** Page script: records text written to any live region, wherever it is, as `heard`. */
export const LIVE = String.raw`
window.heard = [];
(() => {
  const isLive = (n) => {
    for (let e = n.nodeType === 1 ? n : n.parentElement; e; e = e.parentElement) {
      const live = e.getAttribute("aria-live") ?? { status: "polite", alert: "assertive" }[e.getAttribute("role")];
      if (live) return live !== "off";
    }
    return false;
  };
  new MutationObserver((changes) => {
    for (const c of changes) for (const n of c.type === "characterData" ? [c.target] : c.addedNodes) {
      if (n.textContent.trim() && isLive(n)) heard.push(n.textContent.replace(/\s+/g, " ").trim());
    }
  }).observe(document.body, { childList: true, characterData: true, subtree: true });
})();`;
