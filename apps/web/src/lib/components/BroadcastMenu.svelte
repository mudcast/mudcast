<script lang="ts">
  import Button from "./ui/button/Button.svelte";

  interface Props {
    label?: string;
    compact?: boolean;
    /* "primary" (default) is the header Go Live CTA. "secondary" keeps
       the same menu where another action already carries the stage. */
    variant?: "primary" | "secondary";
  }

  let { label = "Go live", compact = false, variant = "primary" }: Props = $props();

  let menuEl = $state<HTMLDetailsElement | null>(null);
  let summaryEl = $state<HTMLElement | null>(null);

  /* Window listener (not on <details>): closes only when focus is
     inside this menu, and returns focus to its summary. */
  function handleMenuKeydown(event: KeyboardEvent) {
    if (event.key !== "Escape" || !menuEl?.open) return;
    if (document.activeElement && menuEl.contains(document.activeElement)) {
      menuEl.open = false;
      summaryEl?.focus({ preventScroll: true });
    }
  }

  /* Tabbing past the last choice closes the menu, so it cannot cover what
     has focus next. A null target is a click or a window switch. */
  function handleFocusOut(event: FocusEvent) {
    const next = event.relatedTarget;
    if (menuEl?.open && next instanceof Node && !menuEl.contains(next)) menuEl.open = false;
  }
</script>

<svelte:window onkeydown={handleMenuKeydown} />

<details
  bind:this={menuEl}
  onfocusout={handleFocusOut}
  class={["broadcast-menu", compact && "is-compact", variant === "secondary" && "is-secondary"]}
>
  <summary
    bind:this={summaryEl}
    class={["btn", "broadcast-summary", variant === "primary" && "btn-primary"]}
  >
    <span>{label}</span>
    <svg class="chevron" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="m4 6 4 4 4-4" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" />
    </svg>
  </summary>

  <div class="broadcast-popover">
    <p class="menu-intro">Pair a client that already has a code, or start with the setup guide.</p>
    <Button variant="ghost" class="menu-choice" href="/pair">
      <span class="choice-title">I have a code</span>
      <span class="choice-desc">Approve your client’s short pairing code.</span>
    </Button>
    <Button variant="ghost" class="menu-choice" href="/docs/guides/go-live/">
      <span class="choice-title">Set up my client</span>
      <span class="choice-desc">Get a code with Mudlet, TinTin++, or mudcast proxy.</span>
    </Button>
  </div>
</details>

<style>
  .broadcast-menu {
    position: relative;
    flex: 0 0 auto;
  }

  .broadcast-summary {
    list-style: none;
    user-select: none;
  }

  /* <summary> is not matched by the global button focus rule in
     tokens.css, so give the disclosure the same visible ring. */
  .broadcast-summary:focus-visible {
    outline: 3px solid var(--accent);
    outline-offset: 2px;
  }

  .is-secondary .broadcast-summary {
    border-color: var(--border-strong);
  }

  .broadcast-summary::-webkit-details-marker {
    display: none;
  }

  .broadcast-summary::marker {
    content: "";
  }

  .chevron {
    transition: transform 140ms ease;
  }

  .broadcast-menu[open] .chevron {
    transform: rotate(180deg);
  }

  .broadcast-popover {
    position: absolute;
    z-index: 90;
    inset-block-start: calc(100% + 0.5rem);
    inset-inline-end: 0;
    width: min(320px, calc(100vw - 2rem));
    padding: 0.65rem;
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
    background: var(--surface);
    box-shadow: var(--shadow-md);
  }

  .menu-intro {
    margin: 0.15rem 0.25rem 0.6rem;
    color: var(--ink-muted);
    font-size: 0.95rem;
    line-height: 1.45;
  }

  .broadcast-popover :global(.menu-choice) {
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
    min-block-size: 44px;
    justify-content: center;
    padding: 0.65rem;
    border-radius: var(--radius-sm);
    color: var(--ink);
    text-decoration: none;
  }

  .broadcast-popover :global(.menu-choice):hover,
  .broadcast-popover :global(.menu-choice):focus-visible {
    background: var(--surface-elevated);
  }

  .choice-title {
    font-size: 1rem;
    font-weight: 600;
  }

  .choice-desc {
    color: var(--ink-muted);
    font-size: 0.9rem;
    line-height: 1.4;
  }

  .is-compact .broadcast-summary {
    padding: 0.35rem 0.7rem;
    min-block-size: 30px;
    font-size: 0.8rem;
  }

  @media (max-width: 640px) {
    .broadcast-summary {
      min-block-size: 44px;
      padding-inline: 0.7rem;
    }

    .is-compact .broadcast-summary {
      min-block-size: 44px;
    }
  }

  @media (pointer: coarse) {
    .is-compact .broadcast-summary {
      min-block-size: 44px;
    }
  }
</style>
