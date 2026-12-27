import type { ThemeChoice } from "./types";

const STORAGE_THEME_KEY = "mudcast-theme";

function isThemeChoice(value: unknown): value is ThemeChoice {
  return value === "dark" || value === "light" || value === "high-contrast";
}

function detectInitialTheme(): ThemeChoice {
  if (typeof window === "undefined") return "dark";
  try {
    const saved = localStorage.getItem(STORAGE_THEME_KEY);
    if (isThemeChoice(saved)) return saved;
  } catch {
    // Ignore storage access errors in private contexts.
  }
  if (window.matchMedia?.("(prefers-contrast: more)").matches) {
    return "high-contrast";
  }
  if (window.matchMedia?.("(prefers-color-scheme: light)").matches) {
    return "light";
  }
  return "dark";
}

function syncDocumentTheme(theme: ThemeChoice): void {
  if (typeof document === "undefined") return;
  document.documentElement.dataset.theme = theme;
  const meta = document.querySelector<HTMLMetaElement>('meta[name="color-scheme"]');
  if (meta) {
    meta.content = theme === "light" ? "light" : "dark";
  }
}

function createThemeStore() {
  const initial = detectInitialTheme();
  let current = $state<ThemeChoice>(initial);

  syncDocumentTheme(initial);

  if (typeof window !== "undefined") {
    window.addEventListener("storage", (event) => {
      if (event.key === STORAGE_THEME_KEY && isThemeChoice(event.newValue)) {
        current = event.newValue;
        syncDocumentTheme(current);
      }
    });
  }

  return {
    get value(): ThemeChoice {
      return current;
    },
    set(next: ThemeChoice) {
      current = next;
      syncDocumentTheme(next);
      try {
        localStorage.setItem(STORAGE_THEME_KEY, next);
      } catch {
        // Ignore storage errors; theme is still applied to DOM.
      }
    },
  };
}

export const themeStore = createThemeStore();
