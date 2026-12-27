<script lang="ts">
  import type { AuthMeResponse, NavView, ThemeChoice } from "../types";
  import { providerLabel, safeHttpUrl } from "../utils";

  interface Props {
    activeView: NavView;
    theme: ThemeChoice;
    auth: AuthMeResponse;
    liveCount: number;
    onSelectView: (view: NavView) => void;
    onSelectTheme: (theme: ThemeChoice) => void;
    onSignOut: () => Promise<void>;
  }

  let {
    activeView,
    theme,
    auth,
    liveCount,
    onSelectView,
    onSelectTheme,
    onSignOut,
  }: Props = $props();

  let signingOut = $state(false);

  const navItems: { id: NavView; label: string }[] = [
    { id: "live", label: "Live" },
    { id: "clips", label: "Clips" },
    { id: "muds", label: "MUDs" },
    { id: "devkit", label: "Badges & Dev Kit" },
  ];

  const providers = $derived(
    Array.isArray(auth.providers)
      ? auth.providers.filter((p): p is string => typeof p === "string" && p.length > 0)
      : []
  );

  const safeAvatar = $derived(safeHttpUrl(auth.user?.avatar_url));

  function buildReturnTo(): string {
    if (typeof window === "undefined") return "/";
    return `${window.location.pathname}${window.location.search}`;
  }

  async function handleSignOut() {
    signingOut = true;
    try {
      await onSignOut();
    } finally {
      signingOut = false;
    }
  }
</script>

<header class="site-header">
  <div class="header-inner">
    <div class="header-left">
      <button
        type="button"
        class="brand-btn"
        onclick={() => onSelectView("live")}
        aria-label="MUDcast home"
      >
        <svg
          class="brand-icon"
          width="30"
          height="28"
          viewBox="0 0 28 26"
          fill="none"
          aria-hidden="true"
        >
          <rect
            x="2"
            y="10"
            width="17"
            height="14"
            rx="3.2"
            stroke="var(--accent)"
            stroke-width="2.2"
          />
          <path
            d="M6.5 14.5l3.5 2.75-3.5 2.75"
            stroke="var(--accent)"
            stroke-width="2.1"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
          <path
            d="M11.5 20h4"
            stroke="var(--accent)"
            stroke-width="2.1"
            stroke-linecap="round"
          />
          <path
            d="M16 6.5A6.5 6.5 0 0 1 22.5 13"
            stroke="var(--accent)"
            stroke-width="2.1"
            stroke-linecap="round"
          />
          <path
            d="M16 2.5A10.5 10.5 0 0 1 26.5 13"
            stroke="var(--accent)"
            stroke-width="2.1"
            stroke-linecap="round"
          />
        </svg>
        <span class="wordmark">MUDcast</span>
      </button>

      <nav class="primary-nav" aria-label="Primary">
        <ul class="nav-list">
          {#each navItems as item (item.id)}
            <li>
              <button
                type="button"
                class={["nav-tab", activeView === item.id && "is-active"]}
                aria-current={activeView === item.id ? "page" : undefined}
                onclick={() => onSelectView(item.id)}
              >
                {#if item.id === "live"}
                  <span
                    class={["nav-dot", liveCount > 0 && "is-on-air"]}
                    aria-hidden="true"
                  ></span>
                {/if}
                <span>{item.label}</span>
              </button>
            </li>
          {/each}
          <li>
            <a class="nav-tab nav-link" href="/docs/">
              <span>Docs</span>
            </a>
          </li>
        </ul>
      </nav>
    </div>

    <div class="header-right">
      <div class="theme-switcher" role="group" aria-label="Color theme">
        <button
          type="button"
          class="theme-btn"
          aria-pressed={theme === "dark"}
          onclick={() => onSelectTheme("dark")}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
              d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
          <span>Dark</span>
        </button>
        <button
          type="button"
          class="theme-btn"
          aria-pressed={theme === "light"}
          onclick={() => onSelectTheme("light")}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <circle cx="12" cy="12" r="4" stroke="currentColor" stroke-width="2" />
            <path
              d="M12 2v2m0 16v2M4.93 4.93l1.41 1.41m11.32 11.32 1.41 1.41M2 12h2m16 0h2M4.93 19.07l1.41-1.41m11.32-11.32 1.41-1.41"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
            />
          </svg>
          <span>Light</span>
        </button>
        <button
          type="button"
          class="theme-btn"
          aria-pressed={theme === "high-contrast"}
          onclick={() => onSelectTheme("high-contrast")}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <circle cx="12" cy="12" r="9" stroke="currentColor" stroke-width="2" />
            <path d="M12 3a9 9 0 0 1 0 18V3z" fill="currentColor" />
          </svg>
          <span>High Contrast</span>
        </button>
      </div>

      <div class="auth-actions">
        {#if auth.authenticated && auth.user}
          <span class="user-pill">
            {#if safeAvatar}
              <img class="user-avatar" src={safeAvatar} alt="" width="20" height="20" />
            {/if}
            <span class="user-handle">
              {auth.user.handle || auth.user.display_name || "Signed in"}
            </span>
          </span>
          <button
            type="button"
            class="btn btn-sm"
            disabled={signingOut}
            onclick={handleSignOut}
          >
            {signingOut ? "Signing out…" : "Sign out"}
          </button>
        {:else if providers.length > 0}
          <button
            type="button"
            class="btn btn-sm"
            popovertarget="signin-popover"
            popovertargetaction="toggle"
          >
            Sign in
          </button>
          <div id="signin-popover" class="signin-popover" popover="auto">
            <p class="popover-title">Sign in to MUDcast</p>
            {#each providers as provider (provider)}
              <a
                class="btn btn-sm popover-link"
                href={`/auth/${encodeURIComponent(provider)}/login?return_to=${encodeURIComponent(buildReturnTo())}`}
              >
                Continue with {providerLabel(provider)}
              </a>
            {/each}
          </div>
        {/if}

        <a class="btn btn-primary go-live-btn" href="/pair">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <circle cx="12" cy="12" r="2.2" fill="currentColor" />
            <path
              d="M8.5 8.5a5 5 0 0 0 0 7m7-7a5 5 0 0 1 0 7M5.5 5.5a9.2 9.2 0 0 0 0 13m13-13a9.2 9.2 0 0 1 0 13"
              stroke="currentColor"
              stroke-width="1.9"
              stroke-linecap="round"
            />
          </svg>
          <span>Go Live</span>
        </a>
      </div>
    </div>
  </div>
</header>

<style>
  .site-header {
    position: sticky;
    top: 0;
    z-index: 50;
    background: var(--bg);
    border-bottom: 1px solid var(--border);
  }

  .header-inner {
    max-width: 1440px;
    margin: 0 auto;
    padding: 0 1.25rem;
    min-block-size: 62px;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem 1.25rem;
  }

  .header-left {
    display: flex;
    align-items: center;
    gap: 1.5rem;
    min-width: 0;
  }

  .brand-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.55rem;
    padding: 0.25rem 0.15rem;
    border: none;
    background: transparent;
    color: var(--ink);
    cursor: pointer;
    flex-shrink: 0;
  }

  .brand-icon {
    color: var(--accent);
    flex-shrink: 0;
  }

  .wordmark {
    font-size: 1.22rem;
    font-weight: 700;
    letter-spacing: -0.02em;
    line-height: 1;
  }

  .primary-nav {
    display: flex;
    align-items: stretch;
    min-width: 0;
  }

  .nav-list {
    display: flex;
    align-items: stretch;
    gap: 0.25rem;
    margin: 0;
    padding: 0;
    list-style: none;
    overflow-x: auto;
    scrollbar-width: none;
  }

  .nav-list::-webkit-scrollbar {
    display: none;
  }

  .nav-tab {
    position: relative;
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    padding: 0.5rem 0.75rem;
    min-block-size: 60px;
    border: none;
    background: transparent;
    color: var(--ink-muted);
    font-family: var(--font-sans);
    font-size: 0.9rem;
    font-weight: 500;
    text-decoration: none;
    cursor: pointer;
    white-space: nowrap;
    transition: color 140ms ease;
  }

  .nav-tab:hover {
    color: var(--ink);
  }

  .nav-tab.is-active {
    color: var(--accent);
    font-weight: 600;
  }

  .nav-tab.is-active::after {
    content: "";
    position: absolute;
    inset-inline: 0.35rem;
    inset-block-end: 0;
    block-size: 3px;
    border-radius: 3px 3px 0 0;
    background: var(--accent);
  }

  .nav-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--accent);
    flex-shrink: 0;
  }

  .nav-dot.is-on-air {
    background: var(--live);
  }

  .header-right {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.75rem;
  }

  .theme-switcher {
    display: inline-flex;
    align-items: center;
    padding: 3px;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface);
  }

  .theme-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.32rem 0.62rem;
    min-block-size: 30px;
    border: none;
    border-radius: calc(var(--radius-md) - 3px);
    background: transparent;
    color: var(--ink-muted);
    font-family: var(--font-sans);
    font-size: 0.78rem;
    font-weight: 500;
    cursor: pointer;
    white-space: nowrap;
    transition: background-color 140ms ease, color 140ms ease;
  }

  .theme-btn:hover {
    color: var(--ink);
  }

  .theme-btn[aria-pressed="true"] {
    background: var(--surface-elevated);
    color: var(--ink);
    font-weight: 600;
    box-shadow: var(--shadow-sm);
  }

  :global(html[data-theme="high-contrast"]) .theme-btn[aria-pressed="true"] {
    background: var(--accent);
    color: var(--accent-ink);
  }

  .auth-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
  }

  .user-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.2rem 0.6rem;
    min-block-size: 30px;
    border: 1px solid var(--border);
    border-radius: var(--radius-pill);
    background: var(--surface);
    font-size: 0.8rem;
    font-weight: 500;
    color: var(--ink);
  }

  .user-avatar {
    width: 18px;
    height: 18px;
    border-radius: 50%;
    object-fit: cover;
  }

  .signin-popover {
    margin: 0;
    padding: 0.75rem;
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
    background: var(--surface);
    color: var(--ink);
    box-shadow: var(--shadow-md);
    min-width: 220px;
  }

  .signin-popover:popover-open {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    position: fixed;
    inset-block-start: 4.25rem;
    inset-inline-end: 1.25rem;
    inset-inline-start: auto;
    inset-block-end: auto;
  }

  .popover-title {
    margin: 0 0 0.2rem;
    font-size: 0.74rem;
    font-weight: 600;
    letter-spacing: 0.05em;
    text-transform: uppercase;
    color: var(--ink-muted);
  }

  .popover-link {
    width: 100%;
    justify-content: flex-start;
  }

  .go-live-btn {
    border-radius: var(--radius-md);
    padding-inline: 0.95rem;
  }

  @media (max-width: 960px) {
    .header-inner {
      padding-block: 0.5rem;
    }

    .nav-tab {
      min-block-size: 40px;
      padding: 0.4rem 0.6rem;
    }
  }
</style>
