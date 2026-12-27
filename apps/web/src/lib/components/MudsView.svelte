<script lang="ts">
  import type { MudInfo } from "../types";
  import { safeHttpUrl } from "../utils";

  interface Props {
    muds: MudInfo[];
    onRefreshMuds: () => Promise<void>;
    onAnnounce: (msg: string) => void;
  }

  let { muds, onRefreshMuds, onAnnounce }: Props = $props();

  let domainInput = $state("");
  let verifying = $state(false);
  let verifyStatus = $state<{ text: string; isError: boolean } | null>(null);

  const mudItems = $derived(
    muds.map((mud) => ({
      mud,
      playHref: safeHttpUrl(mud.play_url),
      liveHref: safeHttpUrl(mud.live_url),
      badgeSlug: mud.slug || mud.domain || "",
    }))
  );

  async function handleVerify(event: SubmitEvent) {
    event.preventDefault();
    const domain = domainInput.trim();
    if (!domain) {
      verifyStatus = {
        text: "Enter a MUD domain (for example, darkpawns.org).",
        isError: true,
      };
      return;
    }

    verifying = true;
    verifyStatus = { text: "Verifying /.well-known/mudcast.json…", isError: false };
    try {
      const resp = await fetch("/v1/muds/verify", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ domain }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) {
        verifyStatus = {
          text: data.message || "Domain verification failed.",
          isError: true,
        };
        onAnnounce(verifyStatus.text);
        return;
      }

      const verifiedName = data.name || data.domain || domain;
      verifyStatus = {
        text: `Verified ${verifiedName}!`,
        isError: false,
      };
      domainInput = "";
      onAnnounce(`Verified ${verifiedName}.`);
      await onRefreshMuds();
    } catch {
      verifyStatus = {
        text: "Network error while verifying domain.",
        isError: true,
      };
      onAnnounce(verifyStatus.text);
    } finally {
      verifying = false;
    }
  }
</script>

<section class="view-section" aria-labelledby="muds-heading">
  <div class="view-header">
    <div>
      <h1 id="muds-heading" class="view-title">MUD Directory</h1>
      <p class="view-subtitle">
        MUDs supporting MUDcast with cryptographic <code class="mono">/.well-known/mudcast.json</code> verification and live MSSP player counts.
      </p>
    </div>
  </div>

  <form class="verify-card" onsubmit={handleVerify} novalidate>
    <div class="verify-copy">
      <label class="verify-label" for="verify-mud-domain">Verify a MUD domain</label>
      <p class="verify-help">
        Publishes your MUD in the directory after verifying <code class="mono">https://&lt;domain&gt;/.well-known/mudcast.json</code>.
      </p>
    </div>

    <div class="verify-controls">
      <input
        id="verify-mud-domain"
        name="domain"
        type="text"
        class="text-input mono"
        placeholder="darkpawns.org"
        autocomplete="off"
        spellcheck="false"
        bind:value={domainInput}
        required
      />
      <button type="submit" class="btn btn-primary" disabled={verifying}>
        {verifying ? "Verifying…" : "Verify Domain"}
      </button>
    </div>

    {#if verifyStatus}
      <p
        class={["verify-status", verifyStatus.isError && "is-error"]}
        role="status"
        aria-live="polite"
      >
        {verifyStatus.text}
      </p>
    {/if}
  </form>

  {#if mudItems.length === 0}
    <div class="muds-empty">
      <p class="empty-msg">
        No MUDs registered yet. Verify a domain with <code class="mono">/.well-known/mudcast.json</code> above to list your game.
      </p>
    </div>
  {:else}
    <ul class="muds-grid">
      {#each mudItems as { mud, playHref, liveHref, badgeSlug } (mud.slug || mud.domain || mud.name)}
        <li class="mud-card">
          <div class="mud-head">
            <div class="mud-title-col">
              <h2 class="mud-name">{mud.name || mud.domain || mud.slug || "Unnamed MUD"}</h2>
              <p class="mud-conn mono">
                {#if mud.domain}
                  <span>{mud.domain}</span>
                {/if}
                {#if mud.telnet_tls}
                  <span>&middot; TLS {mud.telnet_tls}</span>
                {:else if mud.telnet}
                  <span>&middot; Telnet {mud.telnet}</span>
                {/if}
              </p>
            </div>

            {#if mud.verified}
              <span class="pill pill-verified">
                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                  <path
                    d="M20 6 9 17l-5-5"
                    stroke="currentColor"
                    stroke-width="2.5"
                    stroke-linecap="round"
                    stroke-linejoin="round"
                  />
                </svg>
                <span>Verified</span>
              </span>
            {/if}
          </div>

          <div class="mud-meta">
            {#if typeof mud.players_online === "number"}
              <span class="pill tabular">{mud.players_online} online (MSSP)</span>
            {/if}
            {#if typeof mud.min_delay_sec === "number" && mud.min_delay_sec > 0}
              <span class="pill tabular">{mud.min_delay_sec}s min delay</span>
            {/if}
          </div>

          {#if badgeSlug}
            <div class="mud-badge-preview">
              <img
                src={`/v1/muds/${encodeURIComponent(badgeSlug)}/badge.svg`}
                alt={`Live MUDcast status badge for ${mud.name || badgeSlug}`}
                loading="lazy"
                height="20"
              />
            </div>
          {/if}

          {#if playHref || liveHref}
            <div class="mud-actions">
              {#if playHref}
                <a
                  class="btn btn-sm btn-primary"
                  href={playHref}
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-label={`Play ${mud.name || mud.domain}`}
                >
                  Play
                </a>
              {/if}
              {#if liveHref}
                <a
                  class="btn btn-sm"
                  href={liveHref}
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-label={`Watch live streams for ${mud.name || mud.domain}`}
                >
                  Watch Live
                </a>
              {/if}
            </div>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</section>

<style>
  .view-section {
    display: flex;
    flex-direction: column;
    gap: 1.25rem;
  }

  .view-header {
    padding-bottom: 1rem;
    border-bottom: 1px solid var(--border);
  }

  .view-title {
    margin: 0;
    font-size: 1.45rem;
    font-weight: 700;
    letter-spacing: -0.02em;
    color: var(--ink);
  }

  .view-subtitle {
    margin: 0.3rem 0 0;
    font-size: 0.9rem;
    color: var(--ink-muted);
  }

  .verify-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: 1rem 1.2rem;
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }

  .verify-label {
    display: block;
    font-size: 0.92rem;
    font-weight: 600;
    color: var(--ink);
  }

  .verify-help {
    margin: 0.2rem 0 0;
    font-size: 0.82rem;
    color: var(--ink-muted);
  }

  .verify-controls {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.6rem;
  }

  .text-input {
    flex: 1 1 240px;
    max-width: 360px;
    min-block-size: 36px;
    padding: 0.45rem 0.75rem;
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-sm);
    background: var(--bg);
    color: var(--ink);
    font-size: 0.86rem;
  }

  .verify-status {
    margin: 0;
    font-size: 0.84rem;
    font-weight: 500;
    color: var(--verified);
  }

  .verify-status.is-error {
    color: var(--live);
  }

  .muds-grid {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(310px, 1fr));
    gap: 1rem;
  }

  .mud-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: 1rem 1.1rem;
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    box-shadow: var(--shadow-sm);
  }

  .mud-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.6rem;
  }

  .mud-title-col {
    min-width: 0;
  }

  .mud-name {
    margin: 0;
    font-size: 1rem;
    font-weight: 700;
    color: var(--ink);
  }

  .mud-conn {
    margin: 0.2rem 0 0;
    font-size: 0.76rem;
    color: var(--ink-muted);
    word-break: break-word;
  }

  .mud-meta {
    display: flex;
    flex-wrap: wrap;
    gap: 0.45rem;
  }

  .mud-badge-preview {
    display: flex;
    align-items: center;
    padding: 0.45rem 0.65rem;
    border-radius: var(--radius-sm);
    background: var(--bg);
    border: 1px solid var(--border);
  }

  .mud-badge-preview img {
    display: block;
    max-width: 100%;
    height: auto;
  }

  .mud-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
    margin-top: auto;
  }

  .muds-empty {
    padding: 1.5rem;
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    background: var(--surface);
    text-align: center;
  }

  .empty-msg {
    margin: 0;
    font-size: 0.88rem;
    color: var(--ink-muted);
  }
</style>
