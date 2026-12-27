<script lang="ts">
  import type { StreamFilter, StreamInfo } from "../types";
  import { mudInitials } from "../utils";

  interface Props {
    streams: StreamInfo[];
    selectedStreamId: string;
    replayActive: boolean;
    filter: StreamFilter;
    onSelectStream: (streamId: string) => void;
    onChangeFilter: (filter: StreamFilter) => void;
    onOpenLocalReplay: () => void;
  }

  let {
    streams,
    selectedStreamId,
    replayActive,
    filter,
    onSelectStream,
    onChangeFilter,
    onOpenLocalReplay,
  }: Props = $props();

  const showFilterBar = $derived(
    streams.some((s) => s.broadcaster_type === "ai") &&
      streams.some((s) => s.broadcaster_type !== "ai")
  );

  const channelItems = $derived(
    streams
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

<aside class="channels-sidebar" id="live-channels" aria-label="Live Channels">
  <div class="sidebar-head">
    <div class="sidebar-title-row">
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" aria-hidden="true" class="sidebar-icon">
        <circle cx="12" cy="12" r="2.2" fill="currentColor" />
        <path
          d="M8.5 8.5a5 5 0 0 0 0 7m7-7a5 5 0 0 1 0 7M5.5 5.5a9.2 9.2 0 0 0 0 13m13-13a9.2 9.2 0 0 1 0 13"
          stroke="currentColor"
          stroke-width="1.9"
          stroke-linecap="round"
        />
      </svg>
      <h2 class="sidebar-title">Live Channels</h2>
      <span class="count-badge tabular">{streams.length}</span>
    </div>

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

  {#if streams.length === 0}
    <div class="empty-state">
      <p class="empty-title">No live streams right now</p>
      <p class="empty-body">
        Start a live ANSI stream in minutes using Mudlet, TinTin++, or
        <code class="mono">mudcast proxy</code>, or replay a local
        <code class="mono">.mcast</code> recording.
      </p>
      <div class="empty-actions">
        <a class="btn btn-primary btn-sm" href="/pair">Go Live</a>
        <button type="button" class="btn btn-sm" onclick={onOpenLocalReplay}>
          Load .mcast
        </button>
      </div>
    </div>
  {:else if channelItems.length === 0}
    <div class="empty-state">
      <p class="empty-title">No {filter === "ai" ? "AI" : "human"} channels live</p>
      <p class="empty-body">Switch the filter back to All to see active broadcasts.</p>
      <button type="button" class="btn btn-sm" onclick={() => onChangeFilter("all")}>
        Show All ({streams.length})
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
                <span class="channel-avatar" aria-hidden="true">
                  {mudInitials(mudLabel)}
                </span>
                <div class="channel-identity">
                  <div class="channel-name-row">
                    <span class="channel-mud">{mudLabel}</span>
                    <span class="channel-viewers tabular">
                      <span class="live-dot" aria-hidden="true"></span>
                      {stream.viewer_count ?? 0}
                    </span>
                  </div>
                  <div class="channel-sub">
                    <span>{who}</span>
                    {#if stream.capabilities?.verified_mud}
                      <span class="verified-tag" title="Verified MUD">Verified</span>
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
    min-block-size: 28px;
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
  }

  .channel-card {
    width: 100%;
    text-align: left;
    display: grid;
    grid-template-columns: 1fr 64px;
    gap: 0.65rem;
    align-items: center;
    padding: 0.75rem;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg);
    color: var(--ink);
    cursor: pointer;
    position: relative;
    transition: background-color 140ms ease, border-color 140ms ease;
  }

  .channel-card:hover {
    background: var(--surface-elevated);
    border-color: var(--border-strong);
  }

  .channel-card.is-active {
    background: var(--surface-elevated);
    border-color: var(--accent);
    box-shadow: inset 3px 0 0 var(--accent);
  }

  .channel-main {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
    min-width: 0;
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
    color: var(--accent);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    font-family: var(--font-mono);
    font-size: 0.72rem;
    font-weight: 700;
    flex-shrink: 0;
  }

  .channel-identity {
    display: flex;
    flex-direction: column;
    min-width: 0;
    flex: 1 1 auto;
  }

  .channel-name-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.4rem;
  }

  .channel-mud {
    font-size: 0.88rem;
    font-weight: 600;
    color: var(--ink);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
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
    font-size: 0.75rem;
    color: var(--ink-muted);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .verified-tag {
    color: var(--verified);
    font-weight: 600;
  }

  .ai-tag {
    color: var(--ai);
    font-weight: 600;
  }

  .channel-title {
    margin: 0;
    font-size: 0.8rem;
    color: var(--ink-muted);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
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
    flex-shrink: 0;
  }

  .mini-line {
    display: block;
    height: 3px;
    border-radius: 2px;
    background: rgba(148, 163, 184, 0.38);
  }

  .mini-line.l1 {
    width: 65%;
    background: rgba(56, 189, 248, 0.55);
  }

  .mini-line.l2 {
    width: 90%;
  }

  .mini-line.l3 {
    width: 75%;
    background: rgba(250, 204, 21, 0.45);
  }

  .mini-line.l4 {
    width: 50%;
    background: rgba(74, 222, 128, 0.45);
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
  }

  .empty-body {
    margin: 0;
    font-size: 0.82rem;
    color: var(--ink-muted);
    max-width: 28ch;
  }

  .empty-actions {
    display: flex;
    flex-wrap: wrap;
    justify-content: center;
    gap: 0.5rem;
    margin-top: 0.25rem;
  }
</style>
