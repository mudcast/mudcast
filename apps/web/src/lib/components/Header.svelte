<script lang="ts">
  import type { AuthMeResponse, NavView, ThemeChoice } from "../types";
  import { providerLabel, safeHttpUrl } from "../utils";
  import BroadcastMenu from "./BroadcastMenu.svelte";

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
    { id: "devkit", label: "Dev Kit" },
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
          <rect x="2" y="10" width="17" height="14" rx="3.2" stroke="currentColor" stroke-width="2.2" />
          <path d="M6.5 14.5l3.5 2.75-3.5 2.75" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" />
          <path d="M11.5 20h4" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" />
          <path d="M16 6.5A6.5 6.5 0 0 1 22.5 13" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" />
          <path d="M16 2.5A10.5 10.5 0 0 1 26.5 13" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" />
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
                data-view={item.id}
                aria-current={activeView === item.id ? "page" : undefined}
                onclick={() => onSelectView(item.id)}
              >
                {#if item.id === "live"}
                  <span class={["nav-dot", liveCount > 0 && "is-on-air"]} aria-hidden="true"></span>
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
          aria-label="Dark theme"
          aria-pressed={theme === "dark"}
          onclick={() => onSelectTheme("dark")}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" />
          </svg>
          <span>Dark</span>
        </button>
        <button
          type="button"
          class="theme-btn"
          aria-label="Light theme"
          aria-pressed={theme === "light"}
          onclick={() => onSelectTheme("light")}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <circle cx="12" cy="12" r="4" stroke="currentColor" stroke-width="2" />
            <path d="M12 2v2m0 16v2M4.93 4.93l1.41 1.41m11.32 11.32 1.41 1.41M2 12h2m16 0h2M4.93 19.07l1.41-1.41m11.32-11.32 1.41-1.41" stroke="currentColor" stroke-width="2" stroke-linecap="round" />
          </svg>
          <span>Light</span>
        </button>
        <button
          type="button"
          class="theme-btn"
          aria-label="High contrast theme"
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
          <button type="button" class="btn btn-sm" disabled={signingOut} onclick={handleSignOut}>
            {signingOut ? "Signing out…" : "Sign out"}
          </button>
        {:else if providers.length > 0}
          <button type="button" class="btn btn-sm" popovertarget="signin-popover" popovertargetaction="toggle">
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

        <BroadcastMenu />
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
    padding: 0.45rem 1.25rem;
    min-block-size: 62px;
    display: grid;
    grid-template-columns: auto minmax(0, 1fr) auto;
    align-items: center;
    gap: 0.65rem 1.25rem;
  }

  .header-left {
    display: contents;
  }

  .brand-btn {
    grid-column: 1;
    display: inline-flex;
    align-items: center;
    gap: 0.55rem;
    padding: 0.25rem 0.15rem;
    min-block-size: 44px;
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
    grid-column: 2;
    min-width: 0;
    display: flex;
    align-items: stretch;
  }

  /* All destinations stay visible by name: the list wraps instead of
     scrolling off-canvas, so every item is reachable by touch and by
     keyboard at narrow widths and under browser/text zoom. */
  .nav-list {
    display: flex;
    flex-wrap: wrap;
    align-items: stretch;
    gap: 0.2rem;
    width: 100%;
    margin: 0;
    padding: 0;
    list-style: none;
    overflow: visible;
  }

  .nav-tab {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 0.45rem;
    padding: 0.5rem 0.7rem;
    min-block-size: 44px;
    border: none;
    background: transparent;
    color: var(--ink-muted);
    font-family: var(--font-sans);
    font-size: 0.9rem;
    font-weight: 500;
    text-decoration: none;
    cursor: pointer;
    white-space: nowrap;
  }

  .nav-tab:hover {
    color: var(--ink);
  }

  .nav-tab.is-active {
    color: var(--accent);
    font-weight: 650;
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
    background: var(--border-strong);
    flex-shrink: 0;
  }

  .nav-dot.is-on-air {
    background: var(--live);
  }

  .header-right {
    grid-column: 3;
    display: flex;
    align-items: center;
    gap: 0.65rem;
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
    justify-content: center;
    gap: 0.35rem;
    min-width: 0;
    padding: 0.32rem 0.58rem;
    min-block-size: 34px;
    border: none;
    border-radius: calc(var(--radius-md) - 3px);
    background: transparent;
    color: var(--ink-muted);
    font-family: var(--font-sans);
    font-size: 0.78rem;
    font-weight: 500;
    cursor: pointer;
    white-space: nowrap;
  }

  .theme-btn:hover {
    color: var(--ink);
  }

  .theme-btn[aria-pressed="true"] {
    background: var(--surface-elevated);
    color: var(--ink);
    font-weight: 650;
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
    min-width: 0;
    max-width: 160px;
    padding: 0.2rem 0.6rem;
    min-block-size: 30px;
    border: 1px solid var(--border);
    border-radius: var(--radius-pill);
    background: var(--surface);
    font-size: 0.8rem;
    font-weight: 500;
    color: var(--ink);
  }

  .user-handle {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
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

  @media (max-width: 1180px) {
    .header-inner {
      grid-template-columns: 1fr auto;
      padding-block: 0.45rem;
    }

    .brand-btn {
      grid-column: 1;
      grid-row: 1;
    }

    .header-right {
      grid-column: 2;
      grid-row: 1;
    }

    .primary-nav {
      grid-column: 1 / -1;
      grid-row: 2;
    }
  }

  @media (max-width: 700px) {
    .header-inner {
      padding-inline: 0.85rem;
      gap: 0.35rem 0.65rem;
    }

    .header-right {
      display: contents;
    }

    .auth-actions {
      grid-column: 2;
      grid-row: 1;
      justify-self: end;
    }

    .theme-switcher {
      grid-column: 1 / -1;
      grid-row: 3;
      display: grid;
      grid-template-columns: repeat(3, minmax(0, 1fr));
      margin-block-start: 0.15rem;
    }

    .theme-btn {
      /* Label may wrap inside its equal grid column at 320px / high zoom
         instead of overflowing the column edge-on. */
      min-block-size: 44px;
      white-space: normal;
      text-align: center;
    }

    .primary-nav {
      grid-row: 2;
    }

    .nav-list {
      padding-block-end: 0.2rem;
    }

    .nav-tab {
      padding-inline: 0.75rem;
    }
  }

  @media (pointer: coarse) {
    .theme-btn {
      min-block-size: 44px;
    }
  }

  /* Short landscape viewports (and high browser zoom, which also shrinks
     CSS height): unstuck the header so playback controls are not crowded
     out by a multi-row sticky header. */
  @media (max-height: 600px) {
    .site-header {
      position: static;
    }
  }

  @media (max-width: 380px) {
    .wordmark {
      font-size: 1.08rem;
    }

    .brand-icon {
      width: 26px;
    }

    .brand-btn {
      gap: 0.35rem;
    }

    .theme-btn {
      font-size: 0.72rem;
      padding-inline: 0.3rem;
    }

    .nav-list {
      gap: 0;
    }

    .nav-tab {
      padding-inline: 0.55rem;
      font-size: 0.82rem;
    }
  }
</style>
