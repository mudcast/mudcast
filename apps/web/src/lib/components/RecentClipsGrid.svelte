<script lang="ts">
  import type { ClipInfo } from "../types";
  import { copyText, formatClipDuration, formatShortDate } from "../utils";
  import Button from "./ui/button/Button.svelte";

  interface Props {
    clips: ClipInfo[];
    selectedClipId: string;
    replayActive: boolean;
    limit?: number;
    /* One below the heading that introduces the list. */
    headingLevel?: 2 | 3;
    onPlayClip: (clipId: string) => void;
    onAnnounce: (msg: string) => void;
  }

  let {
    clips,
    selectedClipId,
    replayActive,
    limit,
    headingLevel = 3,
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
      No saved clips yet. On streams that allow clips, choose <strong>Review clip</strong>, then <strong>Save Clip</strong> to publish a shareable
      <code class="mono">.mcast</code> highlight. Want to record or help test one? The
      <a href="/docs/community/">community guide</a> lists player, tester, and developer paths.
    </p>
  </div>
{:else}
  <ul class="rows">
    {#each clipItems as { clip, isCurrent, mudLabel, dateStr } (clip.clip_id)}
      <li class="row">
        <button
          type="button"
          class="clip-thumb-btn row-badge tabular"
          onclick={() => onPlayClip(clip.clip_id)}
        >
          <span class="sr-only">Play {clip.title || "untitled clip"},</span>
          <span aria-hidden="true">▶</span>
          <span class="clip-duration">{formatClipDuration(clip.duration_ms)}</span>
        </button>

        <div class="row-copy">
          <svelte:element this={`h${headingLevel}`} class={["row-title", isCurrent && "is-current"]}>{clip.title || "Untitled clip"}</svelte:element>
          <p>
            {mudLabel}
            {#if clip.character && clip.character !== mudLabel}
              &middot; {clip.character}
            {/if}
            {#if clip.broadcaster_type === "ai"}
              &middot; <span class="ai-tag">AI</span>
            {/if}
            {#if dateStr}
              &middot; {dateStr}
            {/if}
            {#if typeof clip.frame_count === "number" && clip.frame_count > 0}
              &middot; {clip.frame_count} frames
            {/if}
          </p>
        </div>

        <div class="row-actions">
          <Button
            variant={isCurrent ? "default" : "ghost"}
            class={isCurrent ? "btn-sm" : "btn btn-sm"}
            onclick={() => onPlayClip(clip.clip_id)}
            aria-current={isCurrent || undefined}
          >
            {isCurrent ? "Playing" : "Play Clip"}
          </Button>
          <Button
            variant="ghost"
            class="btn btn-sm"
            onclick={() => shareClip(clip)}
            aria-label={`Copy share link for ${clip.title || clip.clip_id}`}
          >
            {copiedId === clip.clip_id ? "Copied!" : "Share"}
          </Button>
        </div>
      </li>
    {/each}
  </ul>
{/if}

<style>
  .clip-thumb-btn {
    cursor: pointer;
  }

  .clip-thumb-btn:hover {
    color: var(--accent-action);
  }

  .clip-duration {
    font-size: 0.8rem;
    font-weight: 400;
  }

  .row-title.is-current {
    color: var(--accent-action);
  }

  .ai-tag {
    color: var(--ai);
  }

  .clips-empty {
    padding-block-start: 1.35rem;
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
</style>
