<script lang="ts">
  import type { StreamFilter, StreamInfo } from "../types";
  import { mudInitials, streamMatchesMud } from "../utils";

  interface Props {
    streams: StreamInfo[];
    selectedStreamId: string;
    selectedMudSlug: string;
    replayActive: boolean;
    filter: StreamFilter;
    loading: boolean;
    error: string;
    onSelectStream: (streamId: string) => void;
    onChangeFilter: (filter: StreamFilter) => void;
    onClearMud: () => void;
  }

  let {
    streams,
    selectedStreamId,
    selectedMudSlug,
    replayActive,
    filter,
    loading,
    error,
    onSelectStream,
    onChangeFilter,
    onClearMud,
  }: Props = $props();

  const mudStreams = $derived(
    selectedMudSlug ? streams.filter((stream) => streamMatchesMud(stream, selectedMudSlug)) : streams
  );

  const showFilterBar = $derived(
    mudStreams.some((s) => s.broadcaster_type === "ai") &&
      mudStreams.some((s) => s.broadcaster_type !== "ai")
  );

  const channelItems = $derived(
    mudStreams
      .filter((s) => {
        if (!showFilterBar) return true;
        if (filter === "ai") return s.broadcaster_type === "ai";
        if (filter === "human") return s.broadcaster_type !== "ai";
        return true;
      })
      .map((stream) => ({
        stream,
        isCurrent: !replayActive && stream.stream_id === selectedStreamId,
        mudLabel: stream.mud_name || stream.mud || "MUD",
        who: stream.character || stream.broadcaster || stream.stream_id,
      }))
  );

  const filters: { id: StreamFilter; label: string }[] = [
    { id: "all", label: "All" },
    { id: "human", label: "Human" },
    { id: "ai", label: "AI" },
  ];
</script>

<aside id="live-channels" aria-label="Live channels" tabindex="-1">
  <div class="sidebar-head">
    <div class="sidebar-title-row">
      <h2 class="section-title">Live channels</h2>
      <span class="count-badge tabular">
        <span aria-hidden="true">{selectedMudSlug ? `${mudStreams.length}/${streams.length}` : streams.length}</span>
        <span class="sr-only">{mudStreams.length} channel{mudStreams.length === 1 ? "" : "s"}</span>
      </span>
    </div>

    {#if selectedMudSlug}
      <div class="mud-filter">
        <span>Only {selectedMudSlug}</span>
        <button type="button" onclick={onClearMud} aria-label={`Clear ${selectedMudSlug} channel filter`}>Clear</button>
      </div>
    {/if}

    {#if showFilterBar}
      <div class="filter-bar" role="group" aria-label="Filter live channels by broadcaster type">
        {#each filters as f (f.id)}
          <button
            type="button"
            class="filter-btn"
            aria-pressed={filter === f.id}
            onclick={() => onChangeFilter(f.id)}
          >
            {f.label}
          </button>
        {/each}
      </div>
    {/if}
  </div>

  {#if mudStreams.length === 0 && replayActive}
    <p class="empty-state">
      {#if selectedMudSlug}
        No published channels match {selectedMudSlug}.
      {:else if loading && streams.length === 0}
        Checking for live channels…
      {:else if error && streams.length === 0}
        Channels will be listed when the directory reconnects.
      {:else}
        No live streams right now. New channels appear here after their publication delay.
      {/if}
    </p>
  {:else if mudStreams.length > 0 && channelItems.length === 0}
    <div class="empty-state">
      <p>No {filter === "ai" ? "AI" : "human"} channels live.</p>
      <button type="button" class="btn btn-sm" onclick={() => onChangeFilter("all")}>
        Show all ({mudStreams.length})
      </button>
    </div>
  {:else if channelItems.length > 0}
    <ul class="rows">
      {#each channelItems as { stream, isCurrent, mudLabel, who } (stream.stream_id)}
        <li>
          <button
            type="button"
            class={["channel-row", isCurrent && "is-active"]}
            aria-current={isCurrent ? "true" : undefined}
            onclick={() => onSelectStream(stream.stream_id)}
          >
            <span class="row-badge" aria-hidden="true">{mudInitials(mudLabel)}</span>
            <span class="channel-identity">
              <span class="channel-mud">{mudLabel}</span>
              {#if !isCurrent}<span class="channel-title">{stream.title || "Live broadcast"}</span>{/if}
              <span class="channel-sub">
                <span class="channel-who">{who}</span>
                {#if stream.capabilities?.verified_mud}
                  <span class="verified-tag">Verified</span>
                {/if}
                {#if stream.broadcaster_type === "ai"}
                  <span class="ai-tag">AI</span>
                {/if}
              </span>
            </span>
            <span class="channel-viewers tabular">
              <span class="live-dot" aria-hidden="true"></span>
              {#if isCurrent}Now playing{:else}{stream.viewer_count ?? 0} watching{/if}
            </span>
          </button>
        </li>
      {/each}
    </ul>
  {/if}
</aside>

<style>
  .sidebar-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem 1.5rem;
    margin-block-end: 1rem;
  }

  .sidebar-title-row {
    display: flex;
    align-items: baseline;
    gap: 0.6rem;
  }

  .count-badge {
    color: var(--ink-muted);
    font-family: var(--font-mono);
  }

  .mud-filter {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    color: var(--ink-muted);
  }

  .mud-filter span {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .mud-filter button {
    min-block-size: 44px;
    padding: 0;
    border: none;
    background: transparent;
    color: var(--accent-hover);
    font: inherit;
    text-decoration: underline;
    text-underline-offset: 0.2em;
    cursor: pointer;
  }

  .filter-bar {
    display: flex;
    gap: 1.25rem;
  }

  .filter-btn {
    min-block-size: 36px;
    padding: 0;
    border: none;
    border-block-end: 2px solid transparent;
    background: transparent;
    color: var(--ink-muted);
    font: inherit;
    cursor: pointer;
  }

  .filter-btn:hover {
    color: var(--ink);
  }

  .filter-btn[aria-pressed="true"] {
    border-color: var(--accent-action);
    color: var(--heading);
  }

  /* Forced colors paint transparent borders, which would underline every filter. */
  @media (forced-colors: active) {
    .filter-btn[aria-pressed="false"] {
      border-color: Canvas;
    }

    .filter-btn[aria-pressed="true"] {
      border-color: Highlight;
    }
  }

  .channel-row {
    display: flex;
    align-items: center;
    gap: 1.25rem;
    width: 100%;
    padding: 1rem 0;
    border: none;
    border-block-start: 1px solid var(--border);
    background: transparent;
    color: var(--ink-muted);
    font: inherit;
    text-align: start;
    cursor: pointer;
  }

  .channel-row:hover,
  .channel-row.is-active {
    background: var(--surface);
  }

  .channel-row.is-active .channel-mud {
    color: var(--accent-action);
  }

  .channel-identity {
    display: flex;
    flex: 1 1 auto;
    flex-direction: column;
    min-width: 0;
  }

  .channel-mud,
  .channel-title {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .channel-mud {
    color: var(--heading);
    font-size: 1.15rem;
    font-weight: 700;
  }

  .channel-sub {
    display: flex;
    gap: 0.6rem;
    min-width: 0;
    font-size: 0.9rem;
  }

  .channel-who {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .verified-tag {
    color: var(--verified);
  }

  .ai-tag {
    color: var(--ai);
  }

  .channel-viewers {
    display: inline-flex;
    flex: 0 0 auto;
    align-items: center;
    gap: 0.45rem;
    padding-inline-end: 0.75rem;
    font-size: 0.9rem;
  }

  .empty-state {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.75rem;
    margin: 0 0 1rem;
    color: var(--ink-muted);
    overflow-wrap: anywhere;
  }

  .empty-state p {
    margin: 0;
  }

  @media (pointer: coarse) {
    .filter-btn {
      min-inline-size: 44px;
      min-block-size: 44px;
    }
  }

  @media (max-width: 480px) {
    .channel-row {
      flex-wrap: wrap;
      gap: 0.5rem 0.9rem;
    }

    .channel-identity {
      flex-basis: 60%;
    }
  }
</style>
