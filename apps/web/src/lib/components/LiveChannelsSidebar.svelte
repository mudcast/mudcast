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

<aside class="channels-sidebar" id="live-channels" aria-label="Live Channels" tabindex="-1">
  <div class="sidebar-head">
    <div class="sidebar-title-row">
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" aria-hidden="true" class="sidebar-icon">
        <circle cx="12" cy="12" r="2.2" fill="currentColor" />
        <path d="M8.5 8.5a5 5 0 0 0 0 7m7-7a5 5 0 0 1 0 7M5.5 5.5a9.2 9.2 0 0 0 0 13m13-13a9.2 9.2 0 0 1 0 13" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" />
      </svg>
      <h2 class="sidebar-title">Live Channels</h2>
      <span class="count-badge tabular" aria-label={`${mudStreams.length} channels`}>
        {selectedMudSlug ? `${mudStreams.length}/${streams.length}` : streams.length}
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

  {#if mudStreams.length === 0}
    <div class="empty-state">
      {#if selectedMudSlug}
        <p class="empty-title">{selectedMudSlug} is offline</p>
        <p class="empty-body">No published channels match this MUD. Its badge link will remain on this game when a broadcast starts.</p>
        <button type="button" class="btn btn-sm" onclick={onClearMud}>Show all channels</button>
      {:else if loading && streams.length === 0}
        <p class="empty-title">Checking for live channels…</p>
      {:else if error && streams.length === 0}
        <p class="empty-title">Directory unavailable</p>
        <p class="empty-body">Use Retry above to reconnect. The sample adventure does not need a live channel.</p>
      {:else}
        <p class="empty-title">No live streams right now</p>
        <p class="empty-body">New channels will appear here after their publication delay. The sample adventure is available in the terminal.</p>
      {/if}
    </div>
  {:else if channelItems.length === 0}
    <div class="empty-state">
      <p class="empty-title">No {filter === "ai" ? "AI" : "human"} channels live</p>
      <p class="empty-body">Switch the filter back to All to see active broadcasts.</p>
      <button type="button" class="btn btn-sm" onclick={() => onChangeFilter("all")}>
        Show All ({mudStreams.length})
      </button>
    </div>
  {:else}
    <ul class="channel-list">
      {#each channelItems as { stream, isCurrent, mudLabel, who } (stream.stream_id)}
        <li>
          <button
            type="button"
            class={["channel-card", isCurrent && "is-active"]}
            aria-current={isCurrent ? "true" : undefined}
            onclick={() => onSelectStream(stream.stream_id)}
          >
            <div class="channel-main">
              <div class="channel-top">
                <span class="channel-avatar" aria-hidden="true">{mudInitials(mudLabel)}</span>
                <div class="channel-identity">
                  <div class="channel-name-row">
                    <span class="channel-mud">{mudLabel}</span>
                    <span class="channel-viewers tabular">
                      <span class="live-dot" aria-hidden="true"></span>
                      <span class="sr-only">{stream.viewer_count ?? 0} watching</span>
                      <span aria-hidden="true">{stream.viewer_count ?? 0}</span>
                    </span>
                  </div>
                  <div class="channel-sub">
                    <span class="channel-who">{who}</span>
                    {#if stream.capabilities?.verified_mud}
                      <span class="verified-tag">Verified</span>
                    {/if}
                    {#if stream.broadcaster_type === "ai"}
                      <span class="ai-tag">AI</span>
                    {/if}
                  </div>
                </div>
              </div>
              <p class="channel-title">
                {stream.title || stream.room_name || stream.zone_name || "Live broadcast"}
              </p>
            </div>

            <div class="mini-term" aria-hidden="true">
              <span class="mini-line l1"></span>
              <span class="mini-line l2"></span>
              <span class="mini-line l3"></span>
              <span class="mini-line l4"></span>
            </div>
          </button>
        </li>
      {/each}
    </ul>
  {/if}
</aside>

<style>
  .channels-sidebar {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    padding: 1rem;
    display: flex;
    flex-direction: column;
    gap: 0.9rem;
    box-shadow: var(--shadow-sm);
    align-self: start;
  }

  .sidebar-head {
    display: flex;
    flex-direction: column;
    gap: 0.7rem;
  }

  .sidebar-title-row {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }

  .sidebar-icon {
    color: var(--accent);
    flex-shrink: 0;
  }

  .sidebar-title {
    margin: 0;
    font-size: 1rem;
    font-weight: 700;
    letter-spacing: -0.01em;
    color: var(--ink);
  }

  .count-badge {
    margin-inline-start: auto;
    padding: 0.1rem 0.5rem;
    border-radius: var(--radius-pill);
    border: 1px solid var(--border);
    background: var(--surface-elevated);
    font-size: 0.75rem;
    font-weight: 600;
    color: var(--ink-muted);
  }

  .mud-filter {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    color: var(--ink-muted);
    font-size: 0.78rem;
  }

  .mud-filter span {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .mud-filter button {
    display: inline-flex;
    align-items: center;
    min-block-size: 44px;
    padding: 0.2rem 0.5rem;
    border: none;
    background: transparent;
    color: var(--accent-hover);
    font: inherit;
    font-weight: 650;
    cursor: pointer;
  }

  .filter-bar {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    padding: 3px;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--bg);
  }

  .filter-btn {
    border: none;
    border-radius: calc(var(--radius-sm) - 2px);
    padding: 0.3rem 0.45rem;
    min-block-size: 32px;
    background: transparent;
    color: var(--ink-muted);
    font-family: var(--font-sans);
    font-size: 0.78rem;
    font-weight: 500;
    cursor: pointer;
    transition: background-color 120ms ease, color 120ms ease;
  }

  .filter-btn:hover {
    color: var(--ink);
  }

  .filter-btn[aria-pressed="true"] {
    background: var(--surface-elevated);
    color: var(--ink);
    font-weight: 600;
  }

  :global(html[data-theme="high-contrast"]) .filter-btn[aria-pressed="true"] {
    background: var(--accent);
    color: var(--accent-ink);
  }

  .channel-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
    max-height: 600px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .channel-card {
    width: 100%;
    text-align: left;
    display: grid;
    grid-template-columns: minmax(0, 1fr) 64px;
    gap: 0.65rem;
    align-items: center;
    padding: 0.75rem;
    min-block-size: 84px;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg);
    color: var(--ink);
    cursor: pointer;
    transition: background-color 140ms ease, border-color 140ms ease;
  }

  .channel-card:hover {
    background: var(--surface-elevated);
    border-color: var(--border-strong);
  }

  .channel-card.is-active {
    background: var(--surface-elevated);
    border-color: var(--accent);
    outline: 1px solid var(--accent);
    outline-offset: -2px;
  }

  .channel-main,
  .channel-identity {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .channel-main {
    gap: 0.4rem;
  }

  .channel-top {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    min-width: 0;
  }

  .channel-avatar {
    width: 32px;
    height: 32px;
    border-radius: 50%;
    background: var(--surface);
    border: 1px solid var(--border-strong);
    color: var(--accent-hover);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    font-family: var(--font-mono);
    font-size: 0.72rem;
    font-weight: 700;
    flex-shrink: 0;
  }

  .channel-identity {
    flex: 1 1 auto;
  }

  .channel-name-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.4rem;
  }

  .channel-mud,
  .channel-title {
    min-width: 0;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .channel-mud {
    font-size: 0.88rem;
    font-weight: 600;
    color: var(--ink);
  }

  .channel-viewers {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    font-size: 0.78rem;
    font-weight: 600;
    color: var(--ink-muted);
    flex-shrink: 0;
  }

  .channel-sub {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    min-width: 0;
    font-size: 0.75rem;
    color: var(--ink-muted);
  }

  .channel-who {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .verified-tag {
    color: var(--verified);
    font-weight: 650;
  }

  .ai-tag {
    color: var(--ai);
    font-weight: 650;
  }

  .channel-title {
    margin: 0;
    font-size: 0.8rem;
    color: var(--ink-muted);
  }

  .mini-term {
    width: 64px;
    height: 44px;
    border-radius: 5px;
    background: var(--terminal-bg);
    border: 1px solid var(--border);
    padding: 6px;
    display: flex;
    flex-direction: column;
    justify-content: center;
    gap: 4px;
  }

  .mini-line {
    display: block;
    height: 3px;
    border-radius: 2px;
    background: #64748b;
  }

  .mini-line.l1 {
    width: 65%;
    background: #38bdf8;
  }

  .mini-line.l2 {
    width: 90%;
  }

  .mini-line.l3 {
    width: 75%;
    background: #facc15;
  }

  .mini-line.l4 {
    width: 50%;
    background: #4ade80;
  }

  .empty-state {
    padding: 1.25rem 0.75rem;
    text-align: center;
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    background: var(--bg);
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.55rem;
  }

  .empty-title {
    margin: 0;
    font-size: 0.92rem;
    font-weight: 600;
    color: var(--ink);
    overflow-wrap: anywhere;
  }

  .empty-body {
    margin: 0;
    font-size: 0.82rem;
    color: var(--ink-muted);
    max-width: 32ch;
  }

  @media (pointer: coarse) {
    .filter-btn {
      min-block-size: 44px;
    }
  }

  @media (max-width: 1080px) {
    .channel-list {
      max-height: none;
      overflow: visible;
    }

    .channel-card {
      min-block-size: 76px;
    }
  }

  @media (max-width: 420px) {
    .channels-sidebar {
      padding: 0.8rem;
    }

    .channel-card {
      grid-template-columns: minmax(0, 1fr);
    }

    .mini-term {
      display: none;
    }
  }
</style>
