const PROVIDER_LABELS: Record<string, string> = {
  google: "Google",
  discord: "Discord",
  github: "GitHub",
};

/**
 * Validates that a URL uses strictly http: or https: (rejecting javascript:, data:, //...).
 */
export function safeHttpUrl(raw?: string | null): string | null {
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

export function formatClipDuration(ms?: number): string {
  const totalSec = Math.max(0, Math.round((Number(ms) || 0) / 1000));
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  return `${mins}:${secs.toString().padStart(2, "0")}`;
}

export function formatShortDate(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

export function providerLabel(provider?: string): string {
  const key = String(provider || "").toLowerCase();
  return PROVIDER_LABELS[key] || (key ? key.charAt(0).toUpperCase() + key.slice(1) : "Account");
}

export function mudInitials(name?: string): string {
  const cleaned = (name || "MC").trim();
  const parts = cleaned.split(/\s+/).filter(Boolean);
  if (parts.length >= 2) {
    return (parts[0][0] + parts[1][0]).toUpperCase();
  }
  return cleaned.slice(0, 2).toUpperCase();
}

export async function copyText(text: string): Promise<boolean> {
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      return false;
    }
  }
  return false;
}

let playerScriptPromise: Promise<void> | null = null;

/**
 * Loads the zero-build <mudcast-player> Web Component from the hub (/packages/player/mudcast-player.js)
 * once at runtime so Vite does not attempt to bundle the external ESM package.
 */
export function loadPlayerScript(): Promise<void> {
  if (typeof window === "undefined") return Promise.resolve();
  if (customElements.get("mudcast-player")) return Promise.resolve();
  if (playerScriptPromise) return playerScriptPromise;

  playerScriptPromise = new Promise((resolve, reject) => {
    const existing = document.querySelector<HTMLScriptElement>('script[data-mudcast-player="true"]');
    if (existing) {
      if (customElements.get("mudcast-player")) {
        resolve();
      } else {
        existing.addEventListener("load", () => resolve(), { once: true });
        existing.addEventListener("error", () => reject(new Error("Failed to load mudcast-player")), {
          once: true,
        });
      }
      return;
    }

    const script = document.createElement("script");
    script.type = "module";
    script.src = "/packages/player/mudcast-player.js";
    script.dataset.mudcastPlayer = "true";
    script.addEventListener("load", () => resolve(), { once: true });
    script.addEventListener("error", () => reject(new Error("Failed to load /packages/player/mudcast-player.js")), {
      once: true,
    });
    document.head.appendChild(script);
  });

  return playerScriptPromise;
}
