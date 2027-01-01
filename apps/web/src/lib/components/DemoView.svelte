<script lang="ts">
  import { onMount } from "svelte";
  import Header from "./Header.svelte";
  import { renderFooter, REPO_URL } from "../../../../shared/chrome.mjs";
  import { playDemo } from "../demo";
  import { themeStore } from "../theme.svelte";
  import { loadPlayerScript, playerStacksAtWidth } from "../utils";
  import type { AuthMeResponse, MudcastPlayerElement, NavView } from "../types";

  // This page replaces the app rather than living inside it, so the directory
  // polling and account check in App.svelte never run here.
  const VISITOR: AuthMeResponse = { authenticated: false, providers: [] };

  let playerEl = $state<MudcastPlayerElement | null>(null);
  let stacked = $state(false);
  let phase = $state<"loading" | "held" | "playing" | "ended" | "failed">("loading");

  const address = `${window.location.host}${location.pathname === "/" ? "/?demo=1" : "/demo"}`;
  const action = $derived(
    { loading: "Loading…", held: "Start demo", playing: "Restart demo", ended: "Replay demo", failed: "Try again" }[phase]
  );

  function play() {
    if (!playerEl) return;
    playDemo(playerEl, { onEnd: () => (phase = "ended") });
    phase = "playing";
  }

  function hold() {
    if (!playerEl) return;
    playDemo(playerEl, { hold: true });
    phase = "held";
  }

  async function load() {
    phase = "loading";
    try {
      await loadPlayerScript();
    } catch {
      phase = "failed";
      return;
    }
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return hold();
    if (!document.hidden) return play();
    // Opened in a background tab: keep the opening until someone is looking.
    hold();
    document.addEventListener("visibilitychange", () => phase === "held" && play(), { once: true });
  }

  function handleAction() {
    if (phase === "loading") return;
    if (phase === "failed") void load();
    else play();
  }

  function openView(view: NavView) {
    window.location.assign(view === "live" ? "/" : `/?view=${view}`);
  }

  function skipToTerminal(event: MouseEvent) {
    event.preventDefault();
    if (phase !== "loading" && phase !== "failed") playerEl?.focusTerminal?.();
    else document.getElementById("terminal-stage")?.focus();
  }

  onMount(() => {
    document.title = "Synthetic demo — MUDcast";
    void load();
    const el = playerEl;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => (stacked = playerStacksAtWidth(el.clientWidth)));
    observer.observe(el);
    return () => observer.disconnect();
  });
</script>

<div class="skip-links">
  <a class="skip-link" href="#terminal-stage" onclick={skipToTerminal}>Skip to terminal</a>
</div>

<div class="demo-shell">
  <Header
    activeView={null}
    theme={themeStore.value}
    auth={VISITOR}
    liveCount={0}
    onSelectView={openView}
    onSelectTheme={(theme) => themeStore.set(theme)}
    onSignOut={async () => {}}
  />

  <main class="demo-main" id="main-content" tabindex="-1">
    <div class="demo-label">
      <h1>Synthetic demo</h1>
      <p class="about">Scripted play. No real player, game or live stream.</p>
      <p class="address">{address} <span aria-hidden="true">·</span> <a href={REPO_URL}>Open source</a></p>
    </div>

    <section id="terminal-stage" aria-label="Terminal stage" tabindex="-1">
      <div class={["terminal-wrap", stacked && "is-stacked"]}>
        <mudcast-player bind:this={playerEl} external-clip-controls theme={themeStore.value}></mudcast-player>
      </div>
    </section>

    <div class="demo-actions">
      <button type="button" class="btn btn-primary" aria-disabled={phase === "loading"} onclick={handleAction}>
        {action}
      </button>
      {#if phase === "failed"}
        <p role="alert">The player could not be loaded.</p>
      {:else if phase === "held"}
        <p>Waiting for you, because your system asks for reduced motion.</p>
      {:else}
        <p>
          Pause, then Catch up to see what you missed. Set Speech to hear it through your screen reader. Keys lists the
          shortcuts.
        </p>
      {/if}
    </div>
  </main>

  <!-- Static, repo-owned markup from apps/shared/chrome.mjs; no user data. -->
  {@html renderFooter()}
</div>

<style>
  .demo-shell {
    min-height: 100dvh;
    display: flex;
    flex-direction: column;
  }

  .demo-main {
    flex: 1 1 auto;
    width: var(--page-width);
    margin-inline: auto;
    padding-block-end: 3rem;
  }

  .demo-label {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.1rem 1.25rem;
    padding-block: 0.7rem;
    border-block-end: 1px solid var(--border);
    font-family: var(--font-mono);
    font-size: 0.9rem;
    color: var(--ink-muted);
  }

  .demo-label h1,
  .demo-label p,
  .demo-actions p {
    margin: 0;
  }

  .demo-label h1 {
    font: 700 1rem var(--font-mono);
    letter-spacing: 0;
    color: var(--accent-action);
  }

  .demo-label .address {
    margin-inline-start: auto;
    font-size: 1rem;
    font-weight: 700;
    color: var(--heading);
    overflow-wrap: anywhere;
  }

  .address a {
    color: var(--accent);
    text-underline-offset: 0.2em;
  }

  .terminal-wrap {
    display: flex;
    flex-direction: column;
    /* Leaves the label above and the actions below on the first screen. */
    height: calc(100dvh - var(--header-height) - 7.5rem);
    min-height: 420px;
    background: var(--terminal-bg);
  }

  mudcast-player {
    flex: 1 1 auto;
    width: 100%;
    height: 100%;
    min-height: 0;
  }

  /* Mirrors the player's own narrow layout, as in PlayerStage.svelte. */
  .terminal-wrap.is-stacked,
  .terminal-wrap.is-stacked mudcast-player {
    height: auto;
    min-height: 0;
  }

  /* The transcript takes whatever the label, HUD and vitals leave of a phone's first screen. */
  .is-stacked mudcast-player::part(terminal) {
    height: clamp(220px, calc(100dvh - 27rem), 38rem);
  }

  .demo-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.6rem 1rem;
    padding-block: 0.7rem;
    border-block-start: 1px solid var(--border);
    font-size: 0.95rem;
    color: var(--ink-muted);
  }

  .demo-actions p {
    flex: 1 1 16rem;
    min-width: 0;
  }

  @media (max-width: 640px) {
    .demo-label .address {
      margin-inline-start: 0;
    }
  }

  @media (pointer: coarse) {
    .address a {
      display: inline-flex;
      align-items: center;
      min-block-size: 44px;
    }
  }

  @media (max-height: 600px) {
    .terminal-wrap:not(.is-stacked) {
      height: clamp(300px, 70dvh, 420px);
      min-height: 300px;
    }
  }
</style>
