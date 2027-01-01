<script lang="ts">
  import type { MudInfo } from "../types";
  import { fetchWithTimeout, mudInitials, privacyModeLabel, safeHttpUrl } from "../utils";
  import { hubDate, isMudLive, liveMudActivity, reportedPlayers, sortMuds } from "../muds-directory";
  import Button from "./ui/button/Button.svelte";

  interface Props {
    muds: MudInfo[];
    loading: boolean;
    error: string;
    lastUpdated?: Date | null;
    onRefreshMuds: () => Promise<void>;
    onWatchMud: (slug: string) => void;
    onAnnounce: (msg: string) => void;
  }

  let { muds, loading, error, lastUpdated = null, onRefreshMuds, onWatchMud, onAnnounce }: Props = $props();

  // Presentation only. The server must enforce approval independently.
  const showSubmissions = import.meta.env.VITE_HIDE_MUD_SUBMISSIONS !== "1";
  let domainInput = $state("");
  let domainInputEl = $state<HTMLInputElement | null>(null);
  let domainInvalid = $state(false);
  let verifying = $state(false);
  let verifyStatus = $state<{ text: string; isError: boolean } | null>(null);

  let liveActivity = $state(new Map<string, number | null>());
  let liveUnavailable = $state(false);
  const liveSlugs = $derived(new Set(liveActivity.keys()));

  // Re-read the public stream list on mount and after each directory refresh.
  $effect(() => {
    if (loading) return;
    const controller = new AbortController();
    void (async () => {
      try {
        const resp = await fetchWithTimeout("/v1/streams", { cache: "no-store", signal: controller.signal });
        if (!resp.ok) throw new Error("Stream list unavailable.");
        const data = await resp.json();
        if (controller.signal.aborted) return;
        liveActivity = liveMudActivity(Array.isArray(data) ? data : data?.streams);
        liveUnavailable = false;
      } catch {
        if (controller.signal.aborted) return;
        liveActivity = new Map();
        liveUnavailable = true;
      }
    })();
    return () => controller.abort();
  });

  const mudItems = $derived(
    sortMuds(muds, liveActivity).map((mud) => ({
      mud,
      live: isMudLive(mud, liveSlugs),
      lastBroadcast: hubDate(mud.last_broadcast_at),
      needsReview: mud.declaration_needs_review === true,
      players: reportedPlayers(mud),
      playersCrawled: hubDate(mud.last_crawled),
      policyChecked: hubDate(mud.policy_checked_at),
      playHref: safeHttpUrl(mud.play_url),
      badgeSlug: mud.slug || mud.domain || "",
    }))
  );

  async function handleVerify(event: SubmitEvent) {
    event.preventDefault();
    if (verifying) return;
    const domain = domainInput.trim();
    domainInvalid = !domain;
    if (!domain) {
      verifyStatus = {
        text: "Enter a MUD domain (for example, darkpawns.org).",
        isError: true,
      };
      onAnnounce(verifyStatus.text);
      domainInputEl?.focus();
      return;
    }

    verifying = true;
    verifyStatus = { text: "Verifying /.well-known/mudcast.json…", isError: false };
    onAnnounce(verifyStatus.text);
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
        domainInvalid = true;
        onAnnounce(verifyStatus.text);
        return;
      }

      const verifiedName = data.name || data.domain || domain;
      verifyStatus = {
        text: `Domain check passed for ${verifiedName}. New listings need approval before they appear in the directory.`,
        isError: false,
      };
      domainInput = "";
      // Last, so the refreshed count does not replace the answer.
      await onRefreshMuds();
      onAnnounce(verifyStatus.text);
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
      <p class="kicker">Directory</p>
      <h1 id="muds-heading" class="view-title" tabindex="-1">MUDs</h1>
      <p class="view-subtitle">
        Find a world to watch or play.
        {#if lastUpdated}
          <span class="last-updated">Last refreshed <time datetime={lastUpdated.toISOString()}>{lastUpdated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}</time></span>
        {/if}
      </p>
    </div>
    <Button variant="ghost" class="btn" aria-disabled={loading} onclick={onRefreshMuds}>
      {loading ? "Refreshing…" : "Refresh"}
    </Button>
  </div>

  {#if mudItems.length > 0}
    <p class="order-note">
      {#if liveUnavailable}
        Live status is unavailable, so games are listed by name.
      {:else}
        Games with a live stream from a verified domain come first, most recently started first, then games that recently streamed, then by name.
      {/if}
      “Domain verified” is a check of domain control, not a review or a promise that streaming works.
    </p>
  {/if}

  {#if error}
    <div class="request-error" role="alert">
      <span>{error} {muds.length > 0 ? "Showing the last successful directory." : ""}</span>
      <Button variant="ghost" class="btn btn-sm" onclick={onRefreshMuds}>Retry</Button>
    </div>
  {/if}

  {#if mudItems.length === 0}
    <div class="muds-empty">
      <p class="empty-msg">
        {#if loading}
          Loading the MUD directory…
        {:else if !error}
          No MUDs listed yet. {showSubmissions ? "Game admins can submit a domain below." : "Submissions are closed during the private preview."} See the <a href="/docs/community/">community guide</a> for listing and contribution paths.
        {:else}
          The directory could not be loaded. Retry above to check again.
        {/if}
      </p>
    </div>
  {:else}
    <ul class="rows">
      {#each mudItems as { mud, live, lastBroadcast, needsReview, players, playersCrawled, policyChecked, playHref, badgeSlug } (mud.slug || mud.domain || mud.name)}
        <li class="row">
          <span class="row-badge" aria-hidden="true">{mudInitials(mud.name || mud.domain || mud.slug || "MUD")}</span>
          <div class="row-copy">
            <h2 class="row-title">{mud.name || mud.domain || mud.slug || "Unnamed MUD"}</h2>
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
            <div class="row-meta">
              {#if live}
                <span class="pill"><span class="live-dot" aria-hidden="true"></span>Live at last refresh</span>
              {:else if lastBroadcast}
                <span class="pill"
                  >Streamed
                  <time datetime={mud.last_broadcast_at}>
                    {lastBroadcast.toLocaleDateString(undefined, {
                      month: "short",
                      day: "numeric",
                      year: "numeric",
                    })}</time
                  ></span
                >
              {/if}
              {#if needsReview}
                <span class="pill">Declaration checks failing — under review</span>
              {/if}
              {#if mud.verified}
                <span class="pill pill-verified">Domain verified</span>
              {/if}
              {#if players !== null}
                <span class="pill tabular"
                  >{players} online (MSSP{#if playersCrawled}, crawled
                    <time datetime={mud.last_crawled}
                      >{playersCrawled.toLocaleDateString(undefined, {
                        month: "short",
                        day: "numeric",
                        year: "numeric",
                      })}</time
                    >{/if})</span
                >
              {/if}
              {#if typeof mud.min_delay_sec === "number" && mud.min_delay_sec > 0}
                <span class="pill tabular">{mud.min_delay_sec}s min delay</span>
              {/if}
              {#if privacyModeLabel(mud.privacy_mode)}
                <span class="pill">{privacyModeLabel(mud.privacy_mode)}</span>
              {/if}
              {#if mud.delay_enforced === true}
                <span class="pill">Hub-enforced delay</span>
              {/if}
              {#if policyChecked}
                <span class="pill">
                  Policy checked
                  <time datetime={mud.policy_checked_at}>
                    {policyChecked.toLocaleDateString(undefined, {
                      month: "short",
                      day: "numeric",
                      year: "numeric",
                    })}
                  </time>
                </span>
              {/if}
              {#if badgeSlug}
                <img
                  src={`/v1/muds/${encodeURIComponent(badgeSlug)}/badge.svg`}
                  alt={`Live MUDcast status badge for ${mud.name || badgeSlug}`}
                  loading="lazy"
                  height="20"
                />
              {/if}
            </div>
          </div>

          {#if playHref || badgeSlug}
            <div class="row-actions">
              {#if playHref}
                <Button
                  href={playHref}
                  class="btn-sm"
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-label={`Play ${mud.name || mud.domain}`}
                >
                  Play
                </Button>
              {/if}
              {#if badgeSlug}
                <Button
                  variant="ghost"
                  class="btn btn-sm"
                  onclick={() => onWatchMud(badgeSlug)}
                  aria-label={live
                    ? `Watch live streams for ${mud.name || mud.domain || badgeSlug}`
                    : `Check for streams from ${mud.name || mud.domain || badgeSlug}`}
                >
                  {live ? "Watch Live" : "Check streams"}
                </Button>
              {/if}
            </div>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}

  {#if showSubmissions}
  <form class="verify-card" onsubmit={handleVerify} novalidate>
    <h2 class="section-title">Run a MUD?</h2>
    <div>
      <label class="verify-label" for="verify-mud-domain">Submit a MUD domain</label>
      <p class="verify-help" id="verify-mud-help">
        Submit only a game you run or have permission to list. The hub checks <code class="mono">https://&lt;domain&gt;/.well-known/mudcast.json</code>.
      </p>
      <p class="verify-help">
        <strong>New listings are reviewed before publication.</strong> The domain check is the first step. A reviewer still needs to confirm that players can stream your game.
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
        bind:this={domainInputEl}
        oninput={() => (domainInvalid = false)}
        aria-invalid={domainInvalid || undefined}
        aria-describedby={domainInvalid ? "verify-mud-help verify-mud-status" : "verify-mud-help"}
        required
      />
      <Button type="submit" class="btn-sm" aria-disabled={verifying}>
        {verifying ? "Checking…" : "Check and list domain"}
      </Button>
    </div>

    <!-- aria-live is off because onAnnounce already speaks every outcome once. -->
    {#if verifyStatus}
      <p
        id="verify-mud-status"
        class={["verify-status", verifyStatus.isError && "is-error"]}
        role="status"
        aria-live="off"
      >
        {verifyStatus.text}
      </p>
    {/if}
  </form>
  {/if}
</section>

<style>
  .mud-conn {
    font-size: 0.9rem;
  }

  .order-note {
    max-width: 66ch;
    margin: 0 0 1.25rem;
    color: var(--ink-muted);
  }

  .row-meta .pill {
    white-space: normal;
  }

  .row-meta img {
    display: block;
    max-width: 100%;
  }

  .verify-card {
    display: flex;
    flex-direction: column;
    gap: 1rem;
    margin-block-start: 1.5rem;
    padding-block-start: 2.25rem;
    border-block-start: 1px solid var(--border);
  }

  .verify-label {
    font-weight: 600;
  }

  .verify-help {
    max-width: 66ch;
    margin: 0.25rem 0 0;
    color: var(--ink-muted);
    overflow-wrap: anywhere;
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
    min-width: 0;
    min-block-size: 40px;
    padding: 0.45rem 0.75rem;
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-sm);
    background: var(--surface);
    color: var(--ink);
    font-size: 1rem;
  }

  .verify-status {
    margin: 0;
    color: var(--verified);
  }

  .verify-status.is-error {
    color: var(--danger);
  }

  .muds-empty {
    padding-block: 1.35rem;
    border-block-start: 1px solid var(--border);
  }

  .empty-msg {
    max-width: 66ch;
    margin: 0;
    color: var(--ink-muted);
  }

  .empty-msg a {
    color: var(--accent-hover);
  }

  @media (pointer: coarse) {
    .text-input {
      min-block-size: 44px;
    }
  }
</style>
