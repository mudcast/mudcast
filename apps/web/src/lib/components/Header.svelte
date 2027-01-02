<script lang="ts">
  import { tick } from "svelte";
  import type { AuthMeResponse, NavView, ThemeChoice } from "../types";
  import { mudInitials, providerLabel } from "../utils";
  import BroadcastMenu from "./BroadcastMenu.svelte";
  import { BRAND_SVG, PRIMARY_NAV } from "../../../../shared/chrome.mjs";

  interface Props {
    /** null on a page that is none of the app's views, such as /demo. */
    activeView: NavView | null;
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
  let navOpen = $state(false);
  let menuToggleEl = $state<HTMLButtonElement | null>(null);
  let headerEl = $state<HTMLElement | null>(null);

  // Labels and order come from the shared site navigation. In-app views stay
  // buttons (no reload, the player stays connected); the rest are links.
  const appViews: readonly string[] = ["live", "clips", "muds", "devkit"];
  const isView = (id: string): id is NavView => appViews.includes(id);

  const providers = $derived(
    Array.isArray(auth.providers)
      ? auth.providers.filter((p): p is string => typeof p === "string" && p.length > 0)
      : []
  );

  // Public handle only: no provider profile image is ever loaded, and the
  // provider display name is never shown in place of the handle. The local
  // initials avatar is decorative (aria-hidden); the handle text beside it
  // carries the accessible name.
  const displayHandle = $derived(auth.user?.handle?.trim() || "Signed in");
  const avatarInitials = $derived(mudInitials(displayHandle));

  function buildReturnTo(): string {
    if (typeof window === "undefined") return "/";
    return `${window.location.pathname}${window.location.search}`;
  }

  // Small-screen disclosure: navigation and account stay in the DOM,
  // collapsed behind a toggle that owns aria-expanded. Escape closes and
  // returns focus to the toggle; picking a view closes too so focus never
  // lands in a hidden panel.
  function isSmallNavViewport(): boolean {
    return typeof window !== "undefined" && window.matchMedia("(max-width: 1180px)").matches;
  }

  function closeMobileNav(returnFocus: boolean) {
    navOpen = false;
    if (returnFocus && isSmallNavViewport()) menuToggleEl?.focus({ preventScroll: true });
  }

  function selectNavView(view: NavView) {
    onSelectView(view);
    if (navOpen) closeMobileNav(true);
  }

  function handleNavKeydown(event: KeyboardEvent) {
    if (event.key === "Escape" && navOpen) closeMobileNav(true);
  }

  async function handleSignOut() {
    if (signingOut) return;
    const trigger = document.activeElement;
    signingOut = true;
    try {
      await onSignOut();
    } finally {
      signingOut = false;
    }
    // Signing out removes this button: stay in the header.
    await tick();
    if (trigger?.isConnected || document.activeElement !== document.body) return;
    (headerEl?.querySelector<HTMLElement>(".account button") ?? headerEl?.querySelector<HTMLElement>(".brand-btn"))?.focus();
  }
</script>

<svelte:window onkeydown={handleNavKeydown} />

<header class="site-header" bind:this={headerEl}>
  <div class="header-inner">
    <button
      type="button"
      class="brand-btn"
      onclick={() => selectNavView("live")}
      aria-label="MUDcast home"
    >
      <!-- Static, repo-owned markup from apps/shared/chrome.mjs; no user data. -->
      {@html BRAND_SVG}
    </button>

    <button
      type="button"
      class="nav-menu-toggle"
      bind:this={menuToggleEl}
      aria-expanded={navOpen}
      aria-controls="primary-nav-panel"
      onclick={() => (navOpen = !navOpen)}
    >
      <span>Menu</span>
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <path d="M4 7h16M4 12h16M4 17h16" stroke="currentColor" stroke-width="2" />
      </svg>
    </button>

    <div class={["header-panel", navOpen && "is-open"]} id="primary-nav-panel">
      <nav class="primary-nav" aria-label="Primary">
        <ul class="nav-list">
          {#each PRIMARY_NAV as { id: view, label, href } (view)}
            <li>
              {#if isView(view)}
                <button
                  type="button"
                  class={["nav-tab", activeView === view && "is-active"]}
                  data-view={view}
                  aria-current={activeView === view ? "page" : undefined}
                  onclick={() => selectNavView(view)}
                >
                  <span>{label}</span>
                  {#if view === "live" && liveCount > 0}
                    <span class="live-dot" aria-hidden="true"></span>
                  {/if}
                </button>
              {:else}
                <a class="nav-tab nav-link" {href}>
                  <span>{label}</span>
                </a>
              {/if}
            </li>
          {/each}
        </ul>
      </nav>

      {#if auth.authenticated && auth.user}
        <div class="account">
          <span class="user-pill">
            <span class="user-avatar" aria-hidden="true">{avatarInitials}</span>
            <span class="user-handle">
              {displayHandle}
            </span>
          </span>
          <button type="button" class="btn btn-sm" aria-disabled={signingOut} onclick={handleSignOut}>
            {signingOut ? "Signing out…" : "Sign out"}
          </button>
        </div>
      {:else if providers.length > 0}
        <div class="account">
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
        </div>
      {/if}
    </div>

    <!-- A single native select keeps platform keyboard and touch behavior,
         including on phones where the navigation panel is collapsed. -->
    <label class="theme-picker" title="Color theme">
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
        {#if theme === "dark"}
          <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" stroke-linejoin="round" />
        {:else if theme === "light"}
          <circle cx="12" cy="12" r="4" />
          <path d="M12 2v2m0 16v2M4.93 4.93l1.41 1.41m11.32 11.32 1.41 1.41M2 12h2m16 0h2M4.93 19.07l1.41-1.41m11.32-11.32 1.41-1.41" stroke-linecap="round" />
        {:else}
          <circle cx="12" cy="12" r="9" />
          <path d="M12 3a9 9 0 0 1 0 18V3z" fill="currentColor" />
        {/if}
      </svg>
      <svg width="10" height="10" viewBox="0 0 10 10" fill="none" aria-hidden="true">
        <path d="m1 3 4 4 4-4" stroke="currentColor" stroke-width="1.5" />
      </svg>
      <select
        aria-label="Color theme"
        value={theme}
        onfocus={() => closeMobileNav(false)}
        onchange={(event) => onSelectTheme(event.currentTarget.value as ThemeChoice)}
      >
        <option value="dark">Dark</option>
        <option value="light">Light</option>
        <option value="high-contrast">High contrast</option>
      </select>
    </label>

    <BroadcastMenu />
  </div>
</header>

<style>
  .site-header {
    position: sticky;
    top: 0;
    z-index: 50;
    background: var(--header-bg);
    border-bottom: 1px solid var(--border);
  }

  .header-inner {
    position: relative;
    z-index: 50;
    display: flex;
    align-items: center;
    gap: 1.25rem;
    width: var(--page-width);
    min-block-size: calc(var(--header-height) - 1px);
    margin-inline: auto;
  }

  .brand-btn {
    display: inline-flex;
    flex: 0 0 auto;
    align-items: center;
    min-block-size: 44px;
    margin-inline-end: 0.9rem;
    padding: 0;
    border: none;
    background: transparent;
    color: var(--accent);
    cursor: pointer;
  }

  .brand-btn :global(svg) {
    display: block;
    width: auto;
    height: 32px;
  }

  /* display:none also removes the toggle from the tab order at wider widths. */
  .nav-menu-toggle {
    display: none;
    align-items: center;
    gap: 0.45rem;
    min-block-size: 44px;
    margin-inline-start: auto;
    padding: 0 0.35rem;
    border: none;
    background: transparent;
    color: var(--ink);
    font: inherit;
    cursor: pointer;
  }

  .header-panel {
    display: flex;
    flex: 1 1 auto;
    align-items: center;
    gap: 1rem;
    min-width: 0;
  }

  .primary-nav {
    flex: 1 1 auto;
    min-width: 0;
  }

  /* The list wraps under text zoom, so every item stays reachable. */
  .nav-list {
    display: flex;
    flex-wrap: wrap;
    gap: 0 1.75rem;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .nav-tab {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    min-block-size: 44px;
    padding: 3px 0 0;
    border: none;
    border-block-end: 3px solid transparent;
    background: transparent;
    color: var(--ink-muted);
    font: inherit;
    text-decoration: none;
    white-space: nowrap;
    cursor: pointer;
  }

  .nav-tab:hover,
  .nav-tab.is-active {
    border-color: var(--accent-action);
    color: var(--heading);
  }

  /* Forced colors paint transparent borders, which would underline every tab. */
  @media (forced-colors: active) {
    .nav-tab:not(.is-active) {
      border-color: Canvas;
    }

    .nav-tab.is-active {
      border-color: Highlight;
    }
  }

  .theme-picker {
    position: relative;
    display: inline-flex;
    flex: 0 0 auto;
    align-items: center;
    justify-content: center;
    gap: 3px;
    min-inline-size: 44px;
    min-block-size: 44px;
    color: var(--ink-muted);
  }

  .theme-picker select {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    font-size: 1rem;
    opacity: 0;
    cursor: pointer;
  }

  .theme-picker:hover,
  .theme-picker:focus-within {
    color: var(--heading);
  }

  .theme-picker:has(select:focus-visible) {
    outline: 3px solid var(--accent);
    outline-offset: 2px;
  }

  .account {
    display: inline-flex;
    flex: 0 0 auto;
    align-items: center;
    gap: 0.6rem;
  }

  .user-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    min-width: 0;
    max-width: 150px;
    font-size: 0.9rem;
  }

  .user-handle {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .user-avatar {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex: 0 0 auto;
    width: 20px;
    height: 20px;
    border-radius: 50%;
    border: 1px solid var(--border-strong);
    background: var(--surface-elevated);
    color: var(--ink);
    font-size: 0.6rem;
    font-weight: 700;
    line-height: 1;
  }

  @media (forced-colors: active) {
    .user-avatar {
      border-color: CanvasText;
      background: Canvas;
      color: CanvasText;
    }
  }

  .signin-popover {
    min-width: 240px;
    margin: 0;
    padding: 1rem;
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
    background: var(--surface);
    color: var(--ink);
    box-shadow: var(--shadow-md);
  }

  .signin-popover:popover-open {
    position: fixed;
    inset-block: var(--header-height) auto;
    inset-inline: auto max(4vw, calc((100vw - 1220px) / 2));
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }

  .popover-title {
    margin: 0 0 0.25rem;
    font-weight: 600;
  }

  .popover-link {
    width: 100%;
    justify-content: flex-start;
  }

  /* Matches isSmallNavViewport() above. */
  @media (max-width: 1180px) {
    .header-inner {
      gap: 0.75rem;
    }

    .brand-btn {
      margin-inline-end: 0;
    }

    .brand-btn :global(svg) {
      height: 26px;
    }

    .nav-menu-toggle {
      display: inline-flex;
    }

    .header-panel {
      display: none;
    }

    .header-panel.is-open {
      position: absolute;
      inset-block-start: 100%;
      inset-inline: 0;
      display: flex;
      flex-direction: column;
      align-items: stretch;
      gap: 0.75rem;
      max-height: calc(100dvh - var(--header-height));
      padding: 0.75rem 1rem 1rem;
      overflow-y: auto;
      border: 1px solid var(--border);
      border-block-start: none;
      background: var(--surface);
      box-shadow: var(--shadow-md);
    }

    .primary-nav {
      flex: 0 0 auto;
    }

    .user-pill {
      max-width: 60%;
    }
  }

  /* Short landscape viewports and high zoom: give the height back to playback. */
  @media (max-height: 600px) {
    .site-header {
      position: static;
    }
  }

  @media (max-width: 435px) {
    .header-inner {
      gap: 0.25rem;
    }

    .brand-btn :global(svg) {
      height: clamp(17px, 5.5vw, 23px);
    }

    .nav-menu-toggle {
      min-inline-size: 44px;
      justify-content: center;
      padding-inline: 0;
    }

    .nav-menu-toggle svg {
      display: none;
    }
  }
</style>
