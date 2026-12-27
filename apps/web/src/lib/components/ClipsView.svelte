<script lang="ts">
  import type { ClipInfo } from "../types";
  import RecentClipsGrid from "./RecentClipsGrid.svelte";

  interface Props {
    clips: ClipInfo[];
    selectedClipId: string;
    replayActive: boolean;
    loading: boolean;
    error: string;
    lastUpdated?: Date | null;
    onPlayClip: (clipId: string) => void;
    onRefresh: () => void;
    onOpenLocalReplay: () => void;
    onAnnounce: (msg: string) => void;
  }

  let {
    clips,
    selectedClipId,
    replayActive,
    loading,
    error,
    lastUpdated = null,
    onPlayClip,
    onRefresh,
    onOpenLocalReplay,
    onAnnounce,
  }: Props = $props();
</script>

<section class="view-section" aria-labelledby="clips-heading">
  <div class="view-header">
    <div>
      <h1 id="clips-heading" class="view-title">Clips</h1>
      <p class="view-subtitle">
        {clips.length === 0
          ? "Instant, selectable ANSI highlights saved in the open .mcast format."
          : `${clips.length} saved clip${clips.length === 1 ? "" : "s"} ready to replay or share.`}
        {#if lastUpdated}
          <span class="last-updated">
            Last refreshed
            <time datetime={lastUpdated.toISOString()}>
              {lastUpdated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
            </time>
          </span>
        {/if}
      </p>
    </div>

    <div class="view-actions">
      <button type="button" class="btn" onclick={onOpenLocalReplay}>
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <path
            d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M17 8l-5-5-5 5M12 3v12"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
        <span>Load local .mcast</span>
      </button>
      <button type="button" class="btn" disabled={loading} onclick={onRefresh}>
        {loading ? "Refreshing…" : "Refresh"}
      </button>
    </div>
  </div>

  {#if error}
    <div class="request-error" role="alert">
      <span>{error} {clips.length > 0 ? "Showing the last successful clip listing." : ""}</span>
      <button type="button" class="btn btn-sm" onclick={onRefresh}>Retry</button>
    </div>
  {/if}

  {#if loading && clips.length === 0}
    <p class="loading-state" role="status">Loading saved clips…</p>
  {/if}

  {#if !(loading && clips.length === 0)}
    <RecentClipsGrid
      {clips}
      {selectedClipId}
      {replayActive}
      {onPlayClip}
      {onAnnounce}
    />
  {/if}
</section>

<style>
  .view-section {
    display: flex;
    flex-direction: column;
    gap: 1.25rem;
  }

  .view-header {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    justify-content: space-between;
    gap: 0.75rem 1rem;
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

  .request-error {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    padding: 0.75rem;
    border: 1px solid var(--danger);
    border-radius: var(--radius-sm);
    color: var(--danger);
    font-size: 0.84rem;
  }

  .loading-state {
    margin: 0;
    color: var(--ink-muted);
  }

  .view-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.55rem;
  }
</style>
