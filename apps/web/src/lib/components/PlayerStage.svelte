<script lang="ts">
  import { tick } from "svelte";
  import type { ClipInfo, MudcastPlayerElement, StreamInfo, ThemeChoice } from "../types";
  import {
    clipIsUnlisted,
    clipSavedLabel,
    copyText,
    fetchWithTimeout,
    formatTimelineOffset,
    isClipsDisabled,
    isTimeoutError,
    isUnlistedStream,
    loadPlayerScript,
    playerStacksAtWidth,
    readMcastTimeRange,
    safeHttpUrl,
  } from "../utils";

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
    onOpenLocalReplay: () => void;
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
    onOpenLocalReplay,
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
  // the HUD below the terminal is clipped (768px viewports, zoom).
  let playerStacked = $state(false);
  let playerLoadAttempt = $state(0);
  let playerLoadError = $state("");
  let reviewOpen = $state(false);
  let previewLoading = $state(false);
  let clipReviewSequence = 0;
  let clipPreview = $state<ClipPreview | null>(null);
  // When the hub's clip window was read. It moves forward with the live stream,
  // so what a later save publishes is the window at the moment of saving.
  let clipReadAt = $state<Date | null>(null);
  let savingClip = $state(false);
  let reviewController: AbortController | null = null;
  let saveController: AbortController | null = null;
  let clipsDisabledForStreamId = $state("");
  const retentionClips = $derived(activeStream?.retention?.allow_clips);
  // An unlisted broadcast was reached through its share link and is on no list;
  // the stage says so, and clip copy must not promise it a listing.
  const unlisted = $derived(isUnlistedStream(activeStream));
  const currentStreamId = $derived(activeStream?.stream_id || selectedStreamId);
  const clipsKnownDisabled = $derived(
    retentionClips === false || (currentStreamId !== "" && clipsDisabledForStreamId === currentStreamId)
  );
  let clipFeedback = $state<{ text: string; isError: boolean; shareUrl?: string; unlisted?: boolean } | null>(null);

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
    return "Watch";
  });

  const mudName = $derived.by(() => {
    if (replayActive && activeClip) {
      return activeClip.mud_name || activeClip.mud || activeClip.character || "MUDcast Clip";
    }
    if (activeStream) return activeStream.mud_name || activeStream.mud || "Unknown MUD";
    if (selectedStreamId) return "Connecting to stream metadata…";
    return "";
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
    clipReadAt = null;
    clipFeedback = null;
    void streamId;
  });

  // Focus only: if the clip controls go away while one of them has focus (clips
  // turned off, or the stream changed), keep the viewer on the stage.
  $effect.pre(() => {
    void [canReviewClip, reviewOpen];
    const focused = document.activeElement;
    if (!focused?.closest("#clip-review, .meta-actions")) return;
    void tick().then(() => {
      if (focused.isConnected || document.activeElement !== document.body) return;
      document.getElementById("terminal-stage")?.focus({ preventScroll: true });
    });
  });

  // Retrying removes the message and its button: keep focus on the stage.
  async function retryPlayer() {
    playerLoadAttempt++;
    await tick();
    if (document.activeElement === document.body) document.getElementById("terminal-stage")?.focus({ preventScroll: true });
  }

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
    clipReadAt = null;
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
      clipReadAt = new Date();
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
      if (saveStreamId !== currentStreamId) {
        // The hub answered for a stream the viewer has left meanwhile. A clip
        // it stored keeps that stream's visibility, so the viewer is told and
        // given the link rather than left unaware of it.
        const leftUrl = resp.ok && data.clip_id
          ? `${window.location.origin}/clip/${encodeURIComponent(data.clip_id)}`
          : "";
        clipFeedback = leftUrl
          ? { text: `${clipSavedLabel(data)} before you switched streams.`, isError: false, shareUrl: leftUrl, unlisted: clipIsUnlisted(data) }
          : { text: `Clip not saved: ${data.message || "the hub refused it"}.`, isError: true };
        onAnnounce(clipFeedback.text);
        return;
      }
      if (isClipsDisabled(resp.status, data)) {
        clipsDisabledForStreamId = saveStreamId;
        throw new Error("Clips are disabled by this broadcaster. This stream cannot be saved as a clip.");
      }
      if (!resp.ok) throw new Error(data.message || "Could not save clip.");

      const clipUrl = data.clip_id
        ? `${window.location.origin}/clip/${encodeURIComponent(data.clip_id)}`
        : "";
      const copied = clipUrl ? await copyText(clipUrl) : false;
      // The hub's record says what it actually published: the window at the
      // moment of saving, not necessarily the range reviewed above.
      const saved = clipSavedLabel(data);
      clipFeedback = {
        text: copied ? `${saved} — share link copied.` : `${saved}.`,
        isError: false,
        shareUrl: clipUrl || undefined,
        unlisted: clipIsUnlisted(data),
      };
      onAnnounce(clipFeedback.text);
      onClipSaved();
    } catch (err) {
      if (saveStreamId !== currentStreamId) {
        // Aborted by the switch, or failed after it: the hub may already have
        // stored the clip, and the viewer cannot know from here.
        clipFeedback = {
          text: "Clip save interrupted: you switched streams before the hub answered. Check Recent Clips to see whether it was saved.",
          isError: true,
        };
        onAnnounce(clipFeedback.text);
        return;
      }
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
  class="player-card"
  id="terminal-stage"
  aria-label={hasPlayerContent ? "Terminal stage" : "Start watching MUDcast"}
  tabindex="-1"
>
  {#if hasPlayerContent}
    <h1 class={playerReady && !playerLoadError ? "sr-only" : "stage-title"}>
      {playerReady && !playerLoadError ? "Watch" : stageTitle}
    </h1>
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
          <button type="button" class="btn" onclick={retryPlayer}>Retry player</button>
        </div>
      {/if}
    </div>

    {#if !replayActive}
      <div class="stage-meta">
        <div class="meta-primary">
          <div class="meta-row">
            {#if !playerReady || playerLoadError}<span class="mud-label">{mudName}</span>{/if}

            {#if activeStream?.capabilities?.verified_mud}
              <span class="pill pill-verified">
                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                  <path d="M20 6 9 17l-5-5" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" />
                </svg>
                <span>Verified MUD</span>
              </span>
            {/if}

            {#if privacyLabel}
              <span class="pill">{privacyLabel}</span>
            {/if}

            {#if unlisted}
              <span class="pill pill-unlisted" title="Only people with this link can watch. It is not listed on Watch or the stream list.">Unlisted</span>
            {/if}

            {#if activeStream?.capabilities?.delay_enforced}
              <span class="pill">Hub-enforced delay</span>
            {/if}

            {#if activeStream?.broadcaster_type === "ai"}
              <span class="pill pill-ai">AI Agent</span>
            {/if}

            {#if (!playerReady || playerLoadError) && activeStream && (activeStream.effective_delay_sec ?? 0) > 0}
              <span class="pill tabular">{activeStream.effective_delay_sec}s delay</span>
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
    {/if}

    {#if reviewOpen && canReviewClip}
      <div class="clip-review" id="clip-review">
        <div class="review-heading">
          <h2>Review the published buffer</h2>
          <p>Only output already published to viewers is included; the unpublished delay buffer is never included.</p>
          <p>
            This is the hub's clip window as read just now. Saving publishes the window the hub holds at the moment you save,
            which moves forward with the live stream and may be longer than the range reviewed here: save promptly after reviewing.
          </p>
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
            {#if clipReadAt}
              <div>
                <dt>Read at</dt>
                <dd><time datetime={clipReadAt.toISOString()}>{clipReadAt.toLocaleTimeString()}</time></dd>
              </div>
            {/if}
          </dl>

          <p class="privacy-terms">
            {#if unlisted}
              <strong>Unlisted, like the stream.</strong> Saving creates a share link that anyone with it can view and download; it is not listed in Recent Clips. Viewer-side deletion is not available; contact the hub operator for removal.
            {:else}
              <strong>Public on this hub.</strong> Saving lists the clip in Recent Clips and creates a share link that anyone can view and download. Viewer-side deletion is not available; contact the hub operator for removal.
            {/if}
          </p>

          <div class="review-actions">
            <!-- aria-disabled keeps focus here while saving; saveClip ignores repeat presses. -->
            <button type="button" class="btn btn-primary" aria-disabled={savingClip} onclick={saveClip}>
              {savingClip ? "Saving…" : "Save Clip"}
            </button>
            <a class="btn" href={downloadUrl} download={`${currentStreamId}.mcast`}>
              Download .mcast
            </a>
          </div>
        {/if}
      </div>
    {/if}

    <!-- Outside the review panel: the outcome of a save must stay visible even
         when the stream changed and the panel closed under it. aria-live is off
         because onAnnounce already speaks every outcome once. -->
    {#if clipFeedback}
      <p class={["clip-feedback", clipFeedback.isError && "is-error"]} aria-live="off" role="status">
        {clipFeedback.text}
        {#if clipFeedback.shareUrl}
          <a href={clipFeedback.shareUrl}>{clipFeedback.unlisted ? "Open clip" : "Open public clip"}</a>
        {/if}
      </p>
    {/if}
  {:else}
    <div class="empty-stage">
      <div class="standby-bar">
        <h1 class="sr-only">Watch</h1>
        {#if selectedMudSlug}
          <span>{selectedMudSlug} is offline</span>
        {:else if directoryError}
          <span>Directory unavailable</span>
        {:else if directoryLoading}
          <span>Checking live channels…</span>
        {:else}
          <span>Waiting for a live stream</span>
        {/if}
      </div>

      <div class="standby-terminal">
        {#if selectedMudSlug}
          Waiting for the next broadcast from {selectedMudSlug}.
        {:else if directoryError}
          {directoryError}
        {:else if !directoryLoading}
          <div class="sample-label">Sample replay · Pippin’s midnight errand</div>
          <strong>The Lantern District</strong><br />
          A narrow lane winds between shuttered shops. One window glows gold.<br />
          <span class="exits">[ Exits: east ]</span>
          <p><span class="prompt">&gt;</span> east</p>
          <strong class="bakery">The Night Bakery</strong><br />
          A sleepy baker pulls a tray of loaves from the oven.<br />
          The baker says, 'Three coppers for the last one.'
          <p class="prompt" aria-hidden="true">&gt; ▮</p>
        {/if}
      </div>

      <div class="empty-primary-actions">
        <a class="demo-link" href="/?demo=1"><span aria-hidden="true">▶&nbsp;</span>Watch the demo</a>
        <button type="button" class="text-button" aria-disabled={sampleLoading} onclick={() => void onLoadSample()}>
          {sampleLoading ? "Loading sample…" : "Play sample"}
        </button>
        <button type="button" class="text-button" onclick={onOpenLocalReplay}>Open .mcast</button>
        <a class="pair-link" href="/pair">Pair client</a>
      </div>

      {#if selectedMudSlug}
        <button type="button" class="text-button" onclick={onClearMud}>Show all live channels</button>
      {:else if directoryError}
        <button type="button" class="text-button" onclick={() => void onRetryDirectory()}>Retry live directory</button>
      {/if}
    </div>
  {/if}
</section>

<style>
  .player-card {
    background: var(--bg);
    overflow: hidden;
  }

  .terminal-wrap {
    position: relative;
    background: var(--terminal-bg);
    min-height: 480px;
    /* Fills the first screen, leaving the stream title and actions in view. */
    height: calc(100dvh - var(--header-height) - 5.5rem);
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
     intrinsic height with page-level scrolling, so the character summary,
     transcript, vitals and last AI decision are never a clipped nest. */
  .terminal-wrap.is-stacked,
  .terminal-wrap.is-stacked mudcast-player {
    height: auto;
    min-height: 0;
  }

  /* Exposed grid/flex parts must not force a desktop min-content width on phones. */
  mudcast-player::part(header),
  mudcast-player::part(terminal),
  mudcast-player::part(hud),
  mudcast-player::part(vitals),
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
    background: var(--bg);
    color: var(--ink);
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
    padding-block: 1rem;
    border-top: 1px solid var(--border);
  }

  .meta-primary {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    min-width: 0;
  }

  .stage-title {
    margin: 0;
    font-size: 1.25rem;
    font-weight: 700;
    overflow-wrap: anywhere;
  }

  .meta-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.5rem 0.65rem;
    font-size: 0.95rem;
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
    padding-block: 1.25rem;
    border-top: 1px solid var(--border);
  }

  .review-heading h2 {
    margin: 0;
    font-size: 1.25rem;
  }

  .review-heading p,
  .privacy-terms,
  .review-status {
    margin: 0.25rem 0 0;
    max-width: 72ch;
    color: var(--ink-muted);
    font-size: 0.95rem;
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
    font-size: 0.875rem;
  }

  .clip-range dd {
    margin: 0.15rem 0 0;
    color: var(--ink);
    overflow-wrap: anywhere;
  }

  .privacy-terms {
    margin: 0;
  }

  .privacy-terms strong {
    color: var(--ink);
  }

  .clip-feedback {
    margin: 0;
    /* Sits below the review panel (or where it was), inside the card's padding. */
    padding: 0.25rem 0 1.25rem;
    color: var(--verified);
  }

  .clip-feedback.is-error {
    color: var(--danger);
  }

  /* Not on any list: a dashed outline, read as a state rather than a category. */
  .pill-unlisted {
    border-style: dashed;
    border-color: var(--border-strong);
    color: var(--ink);
    font-weight: 600;
  }

  .clip-feedback a {
    margin-inline-start: 0.35rem;
    color: var(--accent-hover);
  }

  .empty-stage {
    font-family: var(--font-mono);
    display: flex;
    flex-direction: column;
    min-height: min(37rem, 72dvh);
  }

  .standby-bar {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: .4rem 1.25rem;
    padding-block: .9rem;
    border-bottom: 1px solid var(--border);
    font-size: .9rem;
    color: var(--ink-muted);
    overflow-wrap: anywhere;
  }

  .standby-bar h1 {
    margin: 0;
    font: bold 1rem var(--font-mono);
    color: var(--heading);
  }

  .standby-terminal {
    flex: 1;
    background: var(--terminal-bg);
    color: #e2e4dd;
    padding: clamp(.75rem, 1.6vw, 1.25rem);
    font-size: clamp(1rem, 1.35vw, 1.125rem);
    line-height: 1.55;
    overflow-wrap: anywhere;
  }

  .sample-label {
    margin-bottom: 1.25rem;
    font-size: .875rem;
    color: #b7c6d2;
  }

  /* The colors sample.mcast itself sends (bold cyan, yellow, green), in the player's palette. */
  .standby-terminal strong { color: #56b6c2; }
  .standby-terminal .bakery, .prompt { color: #e5c07b; font-weight: 700; }
  .demo-link { color: var(--accent-action); font-weight: 700; }
  .exits { color: #73c991; font-weight: 700; }

  .empty-primary-actions {
    padding-block: .4rem;
    border-block: 1px solid var(--border);
    font-size: .9375rem;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.75rem;
  }

  .demo-link,
  .pair-link {
    display: inline-flex;
    align-items: center;
    min-block-size: 44px;
    text-underline-offset: .2em;
  }

  .pair-link {
    margin-inline-start: auto;
    color: var(--accent);
  }

  .text-button:hover { text-decoration: underline; }

  .text-button {
    min-block-size: 44px;
    padding: 0;
    border: none;
    background: transparent;
    color: var(--accent-hover);
    font: inherit;
    text-underline-offset: 0.2em;
    cursor: pointer;
  }

  /* Fallback for when ResizeObserver is unavailable: the player column is
     <=780px once the viewport is <=820px, which covers 768px tablets and
     high-zoom effective widths. */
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

  @media (max-width: 420px) {
    .empty-primary-actions { font-size: .8125rem; gap: .65rem; }
    .standby-terminal { padding-block: 1rem; }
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
