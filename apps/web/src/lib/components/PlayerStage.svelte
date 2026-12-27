<script lang="ts">
  import { onMount } from "svelte";
  import type { ClipInfo, MudcastPlayerElement, StreamInfo, ThemeChoice } from "../types";
  import { copyText, loadPlayerScript, safeHttpUrl } from "../utils";

  interface Props {
    theme: ThemeChoice;
    activeStream: StreamInfo | null;
    activeClip: ClipInfo | null;
    replayActive: boolean;
    playerReady: boolean;
    onPlayerMount: (el: MudcastPlayerElement) => void;
    onClipSaved: () => void;
    onReplayLoaded: () => void;
    onAnnounce: (msg: string) => void;
  }

  let {
    theme,
    activeStream,
    activeClip,
    replayActive,
    playerReady,
    onPlayerMount,
    onClipSaved,
    onReplayLoaded,
    onAnnounce,
  }: Props = $props();

  let playerEl = $state<MudcastPlayerElement | null>(null);
  let savingClip = $state(false);
  let clipFeedback = $state<{ text: string; isError: boolean } | null>(null);

  const playerThemeAttr = $derived(theme === "high-contrast" ? "high-contrast" : "dark");

  const stageTitle = $derived.by(() => {
    if (replayActive && activeClip) {
      return activeClip.title || "Saved Clip Replay";
    }
    if (replayActive) {
      return "Local .mcast Replay";
    }
    if (activeStream) {
      if (activeStream.title) return activeStream.title;
      return activeStream.character || activeStream.broadcaster || activeStream.stream_id;
    }
    return "Waiting for live broadcasts";
  });

  const mudName = $derived.by(() => {
    if (replayActive && activeClip) {
      return activeClip.mud_name || activeClip.mud || activeClip.character || "MUDcast Clip";
    }
    if (activeStream) {
      return activeStream.mud_name || activeStream.mud || "Unknown MUD";
    }
    return "Select a live channel or load a .mcast replay";
  });

  const playUrl = $derived(activeStream ? safeHttpUrl(activeStream.play_url) : null);
  const canSaveClip = $derived(!replayActive && Boolean(activeStream?.stream_id));

  onMount(() => {
    let mounted = true;
    loadPlayerScript()
      .then(() => {
        if (mounted && playerEl) {
          onPlayerMount(playerEl);
        }
      })
      .catch(() => {
        if (mounted) {
          onAnnounce("Unable to load the MUDcast player component.");
        }
      });

    const el = playerEl;
    if (!el) return;

    const handleClipSaved = () => onClipSaved();
    const handleMcastLoaded = () => onReplayLoaded();

    el.addEventListener("clip-saved", handleClipSaved);
    el.addEventListener("mcast-loaded", handleMcastLoaded);

    return () => {
      mounted = false;
      el.removeEventListener("clip-saved", handleClipSaved);
      el.removeEventListener("mcast-loaded", handleMcastLoaded);
    };
  });

  async function saveClip() {
    if (!activeStream?.stream_id || savingClip) return;
    savingClip = true;
    clipFeedback = null;
    try {
      const resp = await fetch(
        `/v1/streams/${encodeURIComponent(activeStream.stream_id)}/clips`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ title: activeStream.title || "" }),
        }
      );
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) {
        clipFeedback = {
          text: data.message || "Could not save clip.",
          isError: true,
        };
        onAnnounce(clipFeedback.text);
        return;
      }

      const clipUrl = data.clip_id
        ? `${window.location.origin}/clip/${encodeURIComponent(data.clip_id)}`
        : "";
      const copied = clipUrl ? await copyText(clipUrl) : false;
      clipFeedback = {
        text: copied ? "Clip saved — share link copied!" : "Clip saved!",
        isError: false,
      };
      onAnnounce(clipFeedback.text);
      onClipSaved();
      setTimeout(() => {
        clipFeedback = null;
      }, 4000);
    } catch {
      clipFeedback = { text: "Network error saving clip.", isError: true };
      onAnnounce(clipFeedback.text);
    } finally {
      savingClip = false;
    }
  }
</script>

<section class="player-card" aria-label="Live terminal stage">
  <div class="terminal-wrap" data-ready={playerReady}>
    <mudcast-player
      bind:this={playerEl}
      id="mudcast-stage-player"
      theme={playerThemeAttr}
    ></mudcast-player>
  </div>

  <div class="stage-meta">
    <div class="meta-primary">
      <h1 class="stage-title">{stageTitle}</h1>
      <div class="meta-row">
        <span class="mud-label">{mudName}</span>

        {#if !replayActive && activeStream?.capabilities?.verified_mud}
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
            <span>Verified MUD</span>
          </span>
        {/if}

        {#if !replayActive && activeStream?.broadcaster_type === "ai"}
          <span class="pill pill-ai">AI Agent</span>
        {/if}

        {#if !replayActive && activeStream && (activeStream.effective_delay_sec ?? 0) > 0}
          <span class="pill tabular">{activeStream.effective_delay_sec}s delay</span>
        {/if}

        {#if !replayActive && activeStream}
          <span class="viewers-inline tabular">
            <span class="live-dot" aria-hidden="true"></span>
            <span>{activeStream.viewer_count ?? 0} watching</span>
          </span>
        {/if}

        {#if replayActive}
          <span class="pill">Replay</span>
        {/if}
      </div>
    </div>

    <div class="meta-actions">
      {#if clipFeedback}
        <span
          class={["clip-feedback", clipFeedback.isError && "is-error"]}
          role="status"
          aria-live="polite"
        >
          {clipFeedback.text}
        </span>
      {/if}

      <button
        type="button"
        class="btn"
        disabled={!canSaveClip || savingClip}
        onclick={saveClip}
        title={canSaveClip ? "Save a shareable .mcast clip of the recent buffer" : "Select a live stream to save a clip"}
      >
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <rect x="3" y="6" width="18" height="14" rx="2" stroke="currentColor" stroke-width="1.9" />
          <path d="M3 10h18M8 6l2 4m5-4 2 4" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" />
        </svg>
        <span>{savingClip ? "Saving…" : "Save Clip"}</span>
      </button>

      {#if playUrl}
        <a
          class="btn btn-primary"
          href={playUrl}
          target="_blank"
          rel="noopener noreferrer"
          aria-label={`Play ${mudName}`}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <polygon points="6,4 20,12 6,20" fill="currentColor" />
          </svg>
          <span>Watch &rarr; Play</span>
        </a>
      {/if}
    </div>
  </div>
</section>

<style>
  .player-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    overflow: hidden;
    box-shadow: var(--shadow-md);
  }

  .terminal-wrap {
    background: var(--terminal-bg);
    min-height: 500px;
    height: clamp(480px, 60dvh, 660px);
    display: flex;
    flex-direction: column;
  }

  mudcast-player {
    flex: 1 1 auto;
    min-height: 0;
    width: 100%;
    height: 100%;
  }

  .stage-meta {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.85rem 1rem;
    padding: 1rem 1.25rem;
    border-top: 1px solid var(--border);
    background: var(--surface);
  }

  .meta-primary {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
    min-width: 0;
  }

  .stage-title {
    margin: 0;
    font-size: 1.15rem;
    font-weight: 700;
    letter-spacing: -0.015em;
    color: var(--ink);
    line-height: 1.25;
  }

  .meta-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.5rem 0.65rem;
    font-size: 0.85rem;
    color: var(--ink-muted);
  }

  .mud-label {
    font-weight: 500;
    color: var(--ink-muted);
  }

  .viewers-inline {
    display: inline-flex;
    align-items: center;
    gap: 0.38rem;
    font-size: 0.84rem;
    color: var(--ink-muted);
  }

  .meta-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.6rem;
  }

  .clip-feedback {
    font-size: 0.8rem;
    font-weight: 500;
    color: var(--verified);
  }

  .clip-feedback.is-error {
    color: var(--live);
  }

  @media (max-width: 720px) {
    .terminal-wrap {
      min-height: 420px;
      height: 56dvh;
    }

    .stage-meta {
      padding: 0.85rem 1rem;
    }
  }
</style>
