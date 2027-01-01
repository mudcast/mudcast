<script lang="ts">
  import type { ClipInfo } from "../types";
  import RecentClipsGrid from "./RecentClipsGrid.svelte";
  import Button from "./ui/button/Button.svelte";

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
      <p class="kicker">Replay library</p>
      <h1 id="clips-heading" class="view-title" tabindex="-1">Clips</h1>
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
      <Button variant="ghost" class="btn" onclick={onOpenLocalReplay}>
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
      </Button>
      <Button variant="ghost" class="btn" aria-disabled={loading} onclick={onRefresh}>
        {loading ? "Refreshing…" : "Refresh"}
      </Button>
    </div>
  </div>

  {#if error}
    <div class="request-error" role="alert">
      <span>{error} {clips.length > 0 ? "Showing the last successful clip listing." : ""}</span>
      <Button variant="ghost" class="btn btn-sm" onclick={onRefresh}>Retry</Button>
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
      headingLevel={2}
      {onPlayClip}
      {onAnnounce}
    />
  {/if}
</section>

<style>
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
