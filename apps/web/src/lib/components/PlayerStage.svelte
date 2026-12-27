<script lang="ts">
  import type { ClipInfo, MudcastPlayerElement, StreamInfo, ThemeChoice } from "../types";
  import {
    copyText,
    fetchWithTimeout,
    formatTimelineOffset,
    isClipsDisabled,
    isTimeoutError,
    loadPlayerScript,
    playerStacksAtWidth,
    readMcastTimeRange,
    safeHttpUrl,
  } from "../utils";
  import BroadcastMenu from "./BroadcastMenu.svelte";

  interface Props {
    theme: ThemeChoice;
    activeStream: StreamInfo | null;
    activeClip: ClipInfo | null;
    replayActive: boolean;
    replayTitle: string;
    selectedStreamId: string;
    selectedMudSlug: string;
    playerReady: boolean;
    viewActive: boolean;
    directoryLoading: boolean;
    directoryError: string;
    sampleLoading: boolean;
    onPlayerMount: (el: MudcastPlayerElement) => void;
    onPlayerUnmount: (el: MudcastPlayerElement) => void;
    onClipSaved: () => void;
    onReplayLoaded: () => void;
    onAnnounce: (msg: string) => void;
    onLoadSample: () => Promise<void>;
    onRetryDirectory: () => Promise<void>;
    onClearMud: () => void;
  }

  let {
    theme,
    activeStream,
    activeClip,
    replayActive,
    replayTitle,
    selectedStreamId,
    selectedMudSlug,
    playerReady,
    viewActive,
    directoryLoading,
    directoryError,
    sampleLoading,
    onPlayerMount,
    onPlayerUnmount,
    onClipSaved,
    onReplayLoaded,
    onAnnounce,
    onLoadSample,
    onRetryDirectory,
    onClearMud,
  }: Props = $props();

  interface ClipPreview {
    startedAt: Date | null;
    startOffsetMs: number;
    endOffsetMs: number;
  }

  let playerEl = $state<MudcastPlayerElement | null>(null);
  // Mirrors the player's own 780px container query (see utils.ts): when the
  // player column is stacked, the wrapper must give up its fixed height or
  // the HUD below the terminal is clipped (768px viewports, zoom, and the
  // two-column gap above the 1080px layout breakpoint all land here).
  let playerStacked = $state(false);
  let playerLoadAttempt = $state(0);
  let playerLoadError = $state("");
  let reviewOpen = $state(false);
  let previewLoading = $state(false);
  let clipReviewSequence = 0;
  let clipPreview = $state<ClipPreview | null>(null);
  let savingClip = $state(false);
  let reviewController: AbortController | null = null;
  let saveController: AbortController | null = null;
  let clipsDisabledForStreamId = $state("");
  type StreamWithRetention = StreamInfo & { retention?: { allow_clips?: boolean; allow_vod?: boolean } };
  const retentionClips = $derived((activeStream as StreamWithRetention | null)?.retention?.allow_clips);
  const currentStreamId = $derived(activeStream?.stream_id || selectedStreamId);
  const clipsKnownDisabled = $derived(
    retentionClips === false || (currentStreamId !== "" && clipsDisabledForStreamId === currentStreamId)
  );
  let clipFeedback = $state<{ text: string; isError: boolean; shareUrl?: string } | null>(null);

  const playerThemeAttr = $derived(theme);
  const hasPlayerContent = $derived(
    (replayActive || Boolean(selectedStreamId)) && (viewActive || playerReady)
  );
  const playUrl = $derived(activeStream ? safeHttpUrl(activeStream.play_url) : null);
  const canReviewClip = $derived(!replayActive && Boolean(currentStreamId) && !clipsKnownDisabled);
  const downloadUrl = $derived(
    currentStreamId ? `/v1/streams/${encodeURIComponent(currentStreamId)}/clip.mcast` : ""
  );
  const privacyLabel = $derived.by(() => {
    const mode = activeStream?.capabilities?.privacy_mode;
    if (mode === "structural") return "Structural privacy";
    if (mode === "heuristic") return "Heuristic privacy";
    if (mode === "none") return "No privacy filtering";
    return "";
  });

  const stageTitle = $derived.by(() => {
    if (replayActive && activeClip) return activeClip.title || "Saved Clip Replay";
    if (replayActive) return replayTitle || "Local .mcast Replay";
    if (activeStream) {
      return activeStream.title || activeStream.character || activeStream.broadcaster || activeStream.stream_id;
    }
    if (selectedStreamId) return "Live broadcast";
    return "Watch a text adventure unfold";
  });

  const mudName = $derived.by(() => {
    if (replayActive && activeClip) {
      return activeClip.mud_name || activeClip.mud || activeClip.character || "MUDcast Clip";
    }
    if (activeStream) return activeStream.mud_name || activeStream.mud || "Unknown MUD";
    if (selectedStreamId) return "Connecting to stream metadata…";
    return "Selectable ANSI text, live vitals, and open .mcast replays";
  });

  $effect(() => {
    const el = playerEl;
    const attempt = playerLoadAttempt;
    if (!el) return;
    let active = true;
    playerLoadError = "";

    const handleClipSaved = () => onClipSaved();
    const handleMcastLoaded = () => onReplayLoaded();
    el.addEventListener("clip-saved", handleClipSaved);
    el.addEventListener("mcast-loaded", handleMcastLoaded);

    loadPlayerScript()
      .then(() => {
        if (active && playerEl === el) onPlayerMount(el);
      })
      .catch(() => {
        if (active) {
          playerLoadError = "The terminal component could not be loaded. Your selected stream is preserved.";
          onAnnounce("Unable to load the MUDcast player component. Use Retry to try again.");
        }
      });

    return () => {
      active = false;
      el.removeEventListener("clip-saved", handleClipSaved);
      el.removeEventListener("mcast-loaded", handleMcastLoaded);
      onPlayerUnmount(el);
      void attempt;
    };
  });

  $effect(() => {
    const el = playerEl;
    if (!el || typeof ResizeObserver === "undefined") return;
    playerStacked = playerStacksAtWidth(el.clientWidth);
    const observer = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width ?? el.clientWidth;
      playerStacked = playerStacksAtWidth(width);
    });
    observer.observe(el);
    return () => observer.disconnect();
  });

  $effect(() => {
    const streamId = currentStreamId;
    reviewController?.abort();
    reviewController = null;
    saveController?.abort();
    saveController = null;
    savingClip = false;
    reviewOpen = false;
    previewLoading = false;
    clipPreview = null;
    clipFeedback = null;
    void streamId;
  });

  async function reviewClip() {
    if (reviewOpen) {
      clipReviewSequence++;
      reviewOpen = false;
      previewLoading = false;
      return;
    }
    reviewOpen = true;
    clipFeedback = null;
    if (!currentStreamId || previewLoading) return;

    const streamId = currentStreamId;
    const sequence = ++clipReviewSequence;
    const controller = new AbortController();
    reviewController = controller;
    previewLoading = true;
    clipPreview = null;
    try {
      const resp = await fetchWithTimeout(`/v1/streams/${encodeURIComponent(streamId)}/clip.mcast`, {
        cache: "no-store",
        signal: controller.signal,
      });
      if (!resp.ok) {
        const data = await resp.json().catch(() => null);
        if (isClipsDisabled(resp.status, data)) {
          clipsDisabledForStreamId = streamId;
          throw new Error("Clips are disabled by this broadcaster. This stream cannot be saved or downloaded as a clip.");
        }
        throw new Error(data?.message || `Could not read the published clip buffer (HTTP ${resp.status}).`);
      }
      const text = await resp.text();
      if (sequence !== clipReviewSequence || streamId !== currentStreamId) return;
      clipPreview = readMcastTimeRange(text);
    } catch (err) {
      if (sequence !== clipReviewSequence || streamId !== currentStreamId) return;
      clipFeedback = {
        text: isTimeoutError(err)
          ? "Could not prepare the clip preview: request timed out."
          : err instanceof Error
            ? err.message
            : "Could not prepare the clip preview.",
        isError: true,
      };
      onAnnounce(clipFeedback.text);
    } finally {
      if (reviewController === controller) reviewController = null;
      if (sequence === clipReviewSequence) previewLoading = false;
    }
  }

  async function saveClip() {
    if (!currentStreamId || !clipPreview || savingClip) return;
    const saveStreamId = currentStreamId;
    const controller = new AbortController();
    saveController = controller;
    savingClip = true;
    clipFeedback = null;
    try {
      const resp = await fetchWithTimeout(`/v1/streams/${encodeURIComponent(saveStreamId)}/clips`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ title: activeStream?.title || "" }),
        signal: controller.signal,
      });
      const data = await resp.json().catch(() => ({}));
      if (saveStreamId !== currentStreamId) return;
      if (isClipsDisabled(resp.status, data)) {
        clipsDisabledForStreamId = saveStreamId;
        throw new Error("Clips are disabled by this broadcaster. This stream cannot be saved as a clip.");
      }
      if (!resp.ok) throw new Error(data.message || "Could not save clip.");

      const clipUrl = data.clip_id
        ? `${window.location.origin}/clip/${encodeURIComponent(data.clip_id)}`
        : "";
      const copied = clipUrl ? await copyText(clipUrl) : false;
      clipFeedback = {
        text: copied ? "Public clip saved — share link copied." : "Public clip saved.",
        isError: false,
        shareUrl: clipUrl || undefined,
      };
      onAnnounce(clipFeedback.text);
      onClipSaved();
    } catch (err) {
      if (saveStreamId !== currentStreamId) return;
      clipFeedback = {
        text: isTimeoutError(err)
          ? "Network error saving clip: request timed out."
          : err instanceof Error
            ? err.message
            : "Network error saving clip.",
        isError: true,
      };
      onAnnounce(clipFeedback.text);
    } finally {
      if (saveController === controller) saveController = null;
      if (saveStreamId === currentStreamId) savingClip = false;
    }
  }
</script>

<section
  class={["player-card", !hasPlayerContent && "is-empty"]}
  id="terminal-stage"
  aria-label={hasPlayerContent ? "Terminal stage" : "Start watching MUDcast"}
  tabindex="-1"
>
  {#if hasPlayerContent}
    <div class={["terminal-wrap", playerStacked && "is-stacked"]} data-ready={playerReady}>
      <mudcast-player
        bind:this={playerEl}
        id="mudcast-stage-player"
        external-clip-controls
        theme={playerThemeAttr}
      ></mudcast-player>
      {#if playerLoadError}
        <div class="player-load-error" role="alert">
          <p>{playerLoadError}</p>
          <button type="button" class="btn" onclick={() => playerLoadAttempt++}>Retry player</button>
        </div>
      {/if}
    </div>

    <div class="stage-meta">
      <div class="meta-primary">
        <h1 class="stage-title">{stageTitle}</h1>
        <div class="meta-row">
          <span class="mud-label">{mudName}</span>

          {#if !replayActive && activeStream?.capabilities?.verified_mud}
            <span class="pill pill-verified">
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                <path d="M20 6 9 17l-5-5" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" />
              </svg>
              <span>Verified MUD</span>
            </span>
          {/if}

          {#if !replayActive && privacyLabel}
            <span class="pill">{privacyLabel}</span>
          {/if}

          {#if !replayActive && activeStream?.capabilities?.delay_enforced}
            <span class="pill">Hub-enforced delay</span>
          {/if}

          {#if !replayActive && activeStream?.broadcaster_type === "ai"}
            <span class="pill pill-ai">AI Agent</span>
          {/if}

          {#if !replayActive && activeStream && (activeStream.effective_delay_sec ?? 0) > 0}
            <span class="pill tabular">{activeStream.effective_delay_sec}s delay</span>
          {/if}

          {#if replayActive}
            <span class="pill">Replay</span>
          {/if}
        </div>
      </div>

      <div class="meta-actions">
        {#if canReviewClip}
          <button
            type="button"
            class="btn"
            aria-expanded={reviewOpen}
            aria-controls="clip-review"
            onclick={reviewClip}
          >
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <rect x="3" y="6" width="18" height="14" rx="2" stroke="currentColor" stroke-width="1.9" />
              <path d="M3 10h18M8 6l2 4m5-4 2 4" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" />
            </svg>
            <span>{reviewOpen ? "Close clip review" : "Review clip"}</span>
          </button>
        {/if}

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
            <span>Play this MUD</span>
          </a>
        {/if}
      </div>
    </div>

    {#if reviewOpen && canReviewClip}
      <div class="clip-review" id="clip-review">
        <div class="review-heading">
          <h2>Review the published buffer</h2>
          <p>Only output already published to viewers is included; the unpublished delay buffer is never included.</p>
        </div>

        {#if previewLoading}
          <p class="review-status" role="status">Reading the exact clip range…</p>
        {:else if clipPreview}
          <dl class="clip-range">
            <div>
              <dt>Broadcast time range</dt>
              <dd class="tabular">
                {formatTimelineOffset(clipPreview.startOffsetMs)}–{formatTimelineOffset(clipPreview.endOffsetMs)}
              </dd>
            </div>
            {#if clipPreview.startedAt}
              <div>
                <dt>Started</dt>
                <dd>
                  <time datetime={new Date(clipPreview.startedAt.getTime() + clipPreview.startOffsetMs).toISOString()}>
                    {new Date(clipPreview.startedAt.getTime() + clipPreview.startOffsetMs).toLocaleString()}
                  </time>
                </dd>
              </div>
              <div>
                <dt>Ends</dt>
                <dd>
                  <time datetime={new Date(clipPreview.startedAt.getTime() + clipPreview.endOffsetMs).toISOString()}>
                    {new Date(clipPreview.startedAt.getTime() + clipPreview.endOffsetMs).toLocaleString()}
                  </time>
                </dd>
              </div>
            {/if}
          </dl>

          <p class="privacy-terms">
            <strong>Public on this hub.</strong> Saving lists the clip in Recent Clips and creates a share link that anyone can view and download. Viewer-side deletion is not available; contact the hub operator for removal.
          </p>

          <div class="review-actions">
            <button type="button" class="btn btn-primary" disabled={savingClip} onclick={saveClip}>
              {savingClip ? "Saving…" : "Save Clip"}
            </button>
            <a class="btn" href={downloadUrl} download={`${currentStreamId}.mcast`}>
              Download .mcast
            </a>
          </div>
        {/if}

        {#if clipFeedback}
          <p class={["clip-feedback", clipFeedback.isError && "is-error"]} role="status">
            {clipFeedback.text}
            {#if clipFeedback.shareUrl}
              <a href={clipFeedback.shareUrl}>Open public clip</a>
            {/if}
          </p>
        {/if}
      </div>
    {/if}
  {:else}
    <div class="empty-stage">
      <svg class="empty-terminal-icon" width="52" height="46" viewBox="0 0 52 46" fill="none" aria-hidden="true">
        <rect x="1.5" y="1.5" width="49" height="43" rx="7.5" stroke="currentColor" stroke-width="2" />
        <path d="M10 13h32M10 20l7 5-7 5M22 30h12" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" />
      </svg>
      <div class="empty-copy">
        {#if selectedMudSlug}
          <h1>{selectedMudSlug} is offline</h1>
          <p>There are no published live channels for this MUD. The page will pick up its next broadcast without switching you to another game.</p>
        {:else if directoryError}
          <h1>Live channels can’t be checked</h1>
          <p>{directoryError} You can retry the directory or watch the bundled sample without connecting to a broadcaster.</p>
        {:else if directoryLoading}
          <h1>Checking live channels…</h1>
          <p>The sample adventure is ready while the directory connects.</p>
        {:else}
          <h1>Watch a text adventure unfold</h1>
          <p>Replay a bundled sample with selectable terminal text, or pair your own MUD client to start broadcasting.</p>
        {/if}
      </div>

      <div class="empty-primary-actions">
        <button type="button" class="btn btn-primary sample-btn" disabled={sampleLoading} onclick={() => void onLoadSample()}>
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <polygon points="7,4 20,12 7,20" fill="currentColor" />
          </svg>
          {sampleLoading ? "Loading sample…" : "Watch a sample adventure"}
        </button>
        <BroadcastMenu label="Start broadcasting" />
      </div>

      <div class="empty-secondary-actions">
        {#if selectedMudSlug}
          <button type="button" class="text-button" onclick={onClearMud}>Show all live channels</button>
        {:else if directoryError}
          <button type="button" class="text-button" onclick={() => void onRetryDirectory()}>Retry live directory</button>
        {/if}
        <a class="docs-link" href="/docs/guides/go-live/">Read the broadcaster setup guide</a>
      </div>
    </div>
  {/if}
</section>

<style>
  .player-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    overflow: hidden;
    box-shadow: var(--shadow-md);
  }

  /* The empty stage hosts the BroadcastMenu popover, which an overflow
     hidden card clips at its bottom edge. */
  .player-card.is-empty {
    overflow: visible;
  }

  .terminal-wrap {
    position: relative;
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

  /* Stacked player (measured <=780px, mirroring its container query):
     intrinsic height with page-level scrolling, so the HUD and the last
     AI decision are reached by scrolling the page, not a clipped nest. */
  .terminal-wrap.is-stacked,
  .terminal-wrap.is-stacked mudcast-player {
    height: auto;
    min-height: 0;
  }

  /* Exposed grid/flex parts must not force a desktop min-content width on phones. */
  mudcast-player::part(header),
  mudcast-player::part(terminal),
  mudcast-player::part(hud),
  mudcast-player::part(controls) {
    min-width: 0;
  }

  .player-load-error {
    position: absolute;
    inset: 1rem;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 0.75rem;
    padding: 1rem;
    background: var(--terminal-bg);
    color: #f8fafc;
    text-align: center;
  }

  .player-load-error p {
    margin: 0;
    max-width: 48ch;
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
    gap: 0.45rem;
    min-width: 0;
  }

  .stage-title {
    margin: 0;
    font-size: 1.15rem;
    font-weight: 700;
    letter-spacing: -0.015em;
    color: var(--ink);
    line-height: 1.25;
    overflow-wrap: anywhere;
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

  .meta-actions,
  .review-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.6rem;
  }

  .clip-review {
    display: flex;
    flex-direction: column;
    gap: 1rem;
    padding: 1rem 1.25rem 1.2rem;
    border-top: 1px solid var(--border);
    background: var(--bg);
  }

  .review-heading h2 {
    margin: 0;
    font-size: 0.98rem;
    color: var(--ink);
  }

  .review-heading p,
  .privacy-terms,
  .review-status {
    margin: 0.25rem 0 0;
    max-width: 72ch;
    color: var(--ink-muted);
    font-size: 0.82rem;
  }

  .clip-range {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr));
    gap: 0.75rem;
    margin: 0;
  }

  .clip-range div {
    min-width: 0;
  }

  .clip-range dt {
    color: var(--ink-muted);
    font-size: 0.74rem;
    font-weight: 600;
  }

  .clip-range dd {
    margin: 0.15rem 0 0;
    color: var(--ink);
    font-size: 0.84rem;
    overflow-wrap: anywhere;
  }

  .privacy-terms {
    margin: 0;
    padding: 0.75rem;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--surface);
  }

  .privacy-terms strong {
    color: var(--ink);
  }

  .clip-feedback {
    margin: 0;
    color: var(--verified);
    font-size: 0.82rem;
    font-weight: 500;
  }

  .clip-feedback.is-error {
    color: var(--danger);
  }

  .clip-feedback a {
    margin-inline-start: 0.35rem;
    color: var(--accent);
  }

  .empty-stage {
    border-radius: var(--radius-lg);
    min-height: clamp(370px, 52dvh, 520px);
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 1.15rem;
    padding: clamp(1.5rem, 5vw, 3.5rem);
    background: var(--terminal-bg);
    color: #f8fafc;
    text-align: center;
  }

  .empty-terminal-icon {
    color: #60a5fa;
  }

  .empty-copy h1 {
    margin: 0;
    max-width: 22ch;
    font-size: clamp(1.5rem, 3.5vw, 2.25rem);
    line-height: 1.12;
    letter-spacing: -0.025em;
    text-wrap: balance;
  }

  .empty-copy p {
    max-width: 58ch;
    margin: 0.65rem auto 0;
    color: #cbd5e1;
    font-size: 0.94rem;
    line-height: 1.6;
    overflow-wrap: anywhere;
  }

  .empty-primary-actions,
  .empty-secondary-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: center;
    gap: 0.65rem;
  }

  .empty-primary-actions :global(.btn) {
    min-block-size: 44px;
  }

  .empty-secondary-actions {
    gap: 0.5rem 1rem;
  }

  .text-button,
  .docs-link {
    padding: 0.25rem;
    border: none;
    background: transparent;
    color: #93c5fd;
    font: inherit;
    font-size: 0.82rem;
    text-decoration: underline;
    text-underline-offset: 0.2em;
    cursor: pointer;
  }

  /* Fallback for when ResizeObserver is unavailable: in the single-column
     layout (<=1080px) the player column is <=780px once the viewport is
     <=820px, which covers 768px tablets and high-zoom effective widths.
     The measured .is-stacked class above covers the remaining
     two-column gap (1081-1185px viewports). */
  @media (max-width: 820px) {
    .terminal-wrap {
      height: auto;
      min-height: 0;
    }

    mudcast-player {
      height: auto;
      min-height: 0;
    }
  }

  @media (max-width: 720px) {
    .stage-meta,
    .clip-review {
      padding: 0.9rem 1rem;
    }

    .empty-stage {
      min-height: 390px;
      padding: 1.5rem 1rem;
    }

    .empty-primary-actions {
      width: 100%;
      flex-direction: column;
    }

    .empty-primary-actions > :global(*) {
      width: 100%;
    }

    .empty-primary-actions :global(.broadcast-summary),
    .sample-btn {
      width: 100%;
    }
  }

  /* Short landscape viewports and high browser zoom (small CSS height):
     shrink the fixed desktop player height instead of forcing a ~480px
     minimum into a ~360px-tall viewport. The measured .is-stacked rules
     above have higher specificity and still win when stacked. */
  @media (max-height: 600px) {
    .terminal-wrap {
      height: clamp(300px, 55dvh, 480px);
      min-height: 300px;
    }

    mudcast-player {
      min-height: 0;
    }

    .empty-stage {
      min-height: 0;
    }
  }
</style>
