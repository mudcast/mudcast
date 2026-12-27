<script lang="ts">
  interface Props {
    label?: string;
    compact?: boolean;
  }

  let { label = "Go Live", compact = false }: Props = $props();
</script>

<details class={["broadcast-menu", compact && "is-compact"]}>
  <summary class="btn btn-primary broadcast-summary">
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <circle cx="12" cy="12" r="2.2" fill="currentColor" />
      <path
        d="M8.5 8.5a5 5 0 0 0 0 7m7-7a5 5 0 0 1 0 7M5.5 5.5a9.2 9.2 0 0 0 0 13m13-13a9.2 9.2 0 0 1 0 13"
        stroke="currentColor"
        stroke-width="1.9"
        stroke-linecap="round"
      />
    </svg>
    <span>{label}</span>
    <svg class="chevron" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="m4 6 4 4 4-4" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" />
    </svg>
  </summary>

  <div class="broadcast-popover">
    <p class="menu-intro">Pair a client that already has a code, or start with the setup guide.</p>
    <a class="menu-choice" href="/pair">
      <span class="choice-title">I have a code</span>
      <span class="choice-desc">Approve your client’s short pairing code.</span>
    </a>
    <a class="menu-choice" href="/docs/guides/go-live/">
      <span class="choice-title">Set up my client</span>
      <span class="choice-desc">Get a code with Mudlet, TinTin++, or mudcast proxy.</span>
    </a>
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
    font-size: 0.8rem;
    line-height: 1.45;
  }

  .menu-choice {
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

  .menu-choice:hover,
  .menu-choice:focus-visible {
    background: var(--surface-elevated);
  }

  .choice-title {
    font-size: 0.88rem;
    font-weight: 650;
  }

  .choice-desc {
    color: var(--ink-muted);
    font-size: 0.78rem;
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
