<script lang="ts">
  import type { ClipInfo } from "../types";
  import { copyText, formatClipDuration, formatShortDate } from "../utils";

  interface Props {
    clips: ClipInfo[];
    selectedClipId: string;
    replayActive: boolean;
    limit?: number;
    onPlayClip: (clipId: string) => void;
    onAnnounce: (msg: string) => void;
  }

  let {
    clips,
    selectedClipId,
    replayActive,
    limit,
    onPlayClip,
    onAnnounce,
  }: Props = $props();

  let copiedId = $state<string | null>(null);

  const clipItems = $derived(
    (typeof limit === "number" && limit > 0 ? clips.slice(0, limit) : clips).map((clip) => ({
      clip,
      isCurrent: replayActive && clip.clip_id === selectedClipId,
      mudLabel: clip.mud_name || clip.mud || clip.character || clip.broadcaster || "MUDcast",
      dateStr: formatShortDate(clip.created_at),
    }))
  );

  async function shareClip(clip: ClipInfo) {
    const shareUrl = `${window.location.origin}/clip/${encodeURIComponent(clip.clip_id)}`;
    const ok = await copyText(shareUrl);
    if (ok) {
      copiedId = clip.clip_id;
      onAnnounce("Clip link copied to clipboard.");
      setTimeout(() => {
        if (copiedId === clip.clip_id) copiedId = null;
      }, 2200);
    } else {
      window.prompt("Copy clip link:", shareUrl);
    }
  }
</script>

{#if clipItems.length === 0}
  <div class="clips-empty">
    <p class="empty-msg">
      No saved clips yet. Click <strong>Save Clip</strong> while watching a live stream to capture a shareable
      <code class="mono">.mcast</code> highlight.
    </p>
  </div>
{:else}
  <ul class="clips-grid">
    {#each clipItems as { clip, isCurrent, mudLabel, dateStr } (clip.clip_id)}
      <li class={["clip-card", isCurrent && "is-active"]}>
        <button
          type="button"
          class="clip-thumb-btn"
          onclick={() => onPlayClip(clip.clip_id)}
          aria-label={`Play clip ${clip.title || clip.clip_id}`}
        >
          <div class="clip-thumb" aria-hidden="true">
            <div class="thumb-code">
              <span class="t-cyan">{mudLabel}</span>
              <span class="t-muted">&gt; {clip.title || "Saved ANSI highlight"}</span>
              <span class="t-green">HP: 100%  MP: 100%  MV: 100%</span>
            </div>
            <span class="duration-badge tabular">{formatClipDuration(clip.duration_ms)}</span>
          </div>
        </button>

        <div class="clip-body">
          <div class="clip-info">
            <h3 class="clip-title">{clip.title || "Untitled Clip"}</h3>
            <p class="clip-sub">
              <span>{mudLabel}</span>
              {#if clip.character && clip.character !== mudLabel}
                <span>&middot; {clip.character}</span>
              {/if}
              {#if dateStr}
                <span>&middot; {dateStr}</span>
              {/if}
            </p>
          </div>

          <div class="clip-footer">
            <div class="clip-badges">
              {#if clip.broadcaster_type === "ai"}
                <span class="pill pill-ai">AI</span>
              {/if}
              {#if typeof clip.frame_count === "number" && clip.frame_count > 0}
                <span class="pill tabular">{clip.frame_count} frames</span>
              {/if}
            </div>

            <div class="clip-actions">
              <button
                type="button"
                class={isCurrent ? "btn btn-sm btn-primary" : "btn btn-sm"}
                onclick={() => onPlayClip(clip.clip_id)}
              >
                {isCurrent ? "Playing" : "Play Clip"}
              </button>
              <button
                type="button"
                class="btn btn-sm"
                onclick={() => shareClip(clip)}
                aria-label={`Copy share link for ${clip.title || clip.clip_id}`}
              >
                {copiedId === clip.clip_id ? "Copied!" : "Share"}
              </button>
            </div>
          </div>
        </div>
      </li>
    {/each}
  </ul>
{/if}

<style>
  .clips-grid {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(260px, 1fr));
    gap: 1rem;
  }

  .clip-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    overflow: hidden;
    display: flex;
    flex-direction: column;
    box-shadow: var(--shadow-sm);
    transition: border-color 140ms ease, transform 140ms ease;
  }

  .clip-card:hover {
    border-color: var(--border-strong);
  }

  .clip-card.is-active {
    border-color: var(--accent);
  }

  .clip-thumb-btn {
    display: block;
    width: 100%;
    padding: 0.7rem 0.7rem 0;
    border: none;
    background: transparent;
    cursor: pointer;
    text-align: left;
  }

  .clip-thumb {
    position: relative;
    height: 112px;
    border-radius: calc(var(--radius-md) - 3px);
    background: var(--terminal-bg);
    border: 1px solid var(--border);
    padding: 0.7rem 0.8rem;
    overflow: hidden;
    display: flex;
    flex-direction: column;
    justify-content: space-between;
  }

  .thumb-code {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    font-family: var(--font-mono);
    font-size: 0.72rem;
    line-height: 1.35;
    overflow: hidden;
  }

  .thumb-code span {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .t-cyan {
    color: #38bdf8;
    font-weight: 600;
  }

  .t-muted {
    color: #cbd5e1;
  }

  .t-green {
    color: #4ade80;
    opacity: 0.85;
  }

  .duration-badge {
    position: absolute;
    inset-inline-end: 0.5rem;
    inset-block-end: 0.5rem;
    padding: 0.14rem 0.45rem;
    border-radius: 4px;
    background: rgba(15, 23, 42, 0.88);
    border: 1px solid rgba(148, 163, 184, 0.28);
    color: #f8fafc;
    font-family: var(--font-mono);
    font-size: 0.72rem;
    font-weight: 600;
  }

  .clip-body {
    padding: 0.8rem 0.85rem 0.9rem;
    display: flex;
    flex-direction: column;
    gap: 0.7rem;
    flex: 1 1 auto;
    justify-content: space-between;
  }

  .clip-info {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }

  .clip-title {
    margin: 0;
    font-size: 0.94rem;
    font-weight: 600;
    color: var(--ink);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .clip-sub {
    margin: 0;
    font-size: 0.8rem;
    color: var(--ink-muted);
    display: flex;
    flex-wrap: wrap;
    gap: 0.3rem;
  }

  .clip-footer {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }

  .clip-badges,
  .clip-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem;
  }

  .clips-empty {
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
