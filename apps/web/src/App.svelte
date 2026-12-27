<script lang="ts">
  import { onMount, tick } from "svelte";
  import Header from "./lib/components/Header.svelte";
  import PlayerStage from "./lib/components/PlayerStage.svelte";
  import LiveChannelsSidebar from "./lib/components/LiveChannelsSidebar.svelte";
  import RecentClipsGrid from "./lib/components/RecentClipsGrid.svelte";
  import ClipsView from "./lib/components/ClipsView.svelte";
  import MudsView from "./lib/components/MudsView.svelte";
  import DevKitView from "./lib/components/DevKitView.svelte";
  import { themeStore } from "./lib/theme.svelte";
  import { fetchWithTimeout, isLiveStream, isTimeoutError, streamMatchesMud } from "./lib/utils";
  import type {
    AuthMeResponse,
    ClipInfo,
    MudInfo,
    MudcastPlayerElement,
    NavView,
    StreamFilter,
    StreamInfo,
    ThemeChoice,
  } from "./lib/types";

  const STREAM_POLL_MS = 30_000;

  let activeView = $state<NavView>("live");
  let streamFilter = $state<StreamFilter>("all");
  let streams = $state<StreamInfo[]>([]);
  let clips = $state<ClipInfo[]>([]);
  let muds = $state<MudInfo[]>([]);
  let auth = $state<AuthMeResponse>({
    authenticated: false,
    providers: [],
    dev_fallback: true,
  });

  let selectedStreamId = $state("");
  let selectedClipId = $state("");
  let selectedMudSlug = $state("");
  let replayActive = $state(false);
  let replayTitle = $state("");
  let sampleLoading = $state(false);
  let autoJoinEnabled = $state(false);
  let playerEl = $state<MudcastPlayerElement | null>(null);
  let playerReady = $state(false);
  let pendingStreamId = $state("");
  let pendingReplayText = $state<string | null>(null);
  // Set when history navigation disconnects a player that stays mounted.
  let playerStale = false;

  let streamsLoading = $state(false);
  let streamsError = $state("");
  let streamsLastUpdated = $state<Date | null>(null);
  let clipsLoading = $state(false);
  let clipsError = $state("");
  let clipsLastUpdated = $state<Date | null>(null);
  let mudsLoading = $state(false);
  let mudsError = $state("");
  let mudsLastUpdated = $state<Date | null>(null);
  let streamsInFlight = false;
  let clipsInFlight = false;
  let mudsInFlight = false;
  let clipLoadSequence = 0;
  let sampleLoadSequence = 0;
  let clipLoadController: AbortController | null = null;
  let sampleLoadController: AbortController | null = null;

  let statusMessage = $state("");
  let fileInputEl = $state<HTMLInputElement | null>(null);

  const activeStream = $derived(
    !replayActive && selectedStreamId
      ? streams.find((s) => s.stream_id === selectedStreamId) ?? null
      : null
  );

  const activeClip = $derived(
    replayActive && selectedClipId
      ? clips.find((c) => c.clip_id === selectedClipId) ?? null
      : null
  );

  function announce(msg: string) {
    statusMessage = "";
    setTimeout(() => {
      statusMessage = msg;
    }, 20);
  }

  function handleSelectTheme(next: ThemeChoice) {
    themeStore.set(next);
  }

  function syncUrl(historyMode: "push" | "replace" = "push") {
    const url = new URL(window.location.href);
    if (activeView === "live") {
      url.searchParams.delete("view");
    } else {
      url.searchParams.set("view", activeView);
    }

    if (selectedMudSlug && activeView === "live") {
      url.searchParams.set("mud", selectedMudSlug);
    } else {
      url.searchParams.delete("mud");
    }

    if (replayActive && selectedClipId) {
      url.searchParams.set("clip", selectedClipId);
    } else {
      url.searchParams.delete("clip");
    }

    if (!replayActive && selectedStreamId) {
      url.searchParams.set("stream", selectedStreamId);
    } else {
      url.searchParams.delete("stream");
    }

    if (replayActive && replayTitle === "Sample adventure") {
      url.searchParams.set("sample", "1");
    } else {
      url.searchParams.delete("sample");
    }

    window.history[historyMode === "push" ? "pushState" : "replaceState"]({}, "", url);
  }

  function cancelPendingContentLoads() {
    clipLoadSequence++;
    sampleLoadSequence++;
    clipLoadController?.abort();
    clipLoadController = null;
    sampleLoadController?.abort();
    sampleLoadController = null;
    sampleLoading = false;
  }

  function timeoutMessage(fallback: string, err: unknown): string {
    return isTimeoutError(err) ? "Request timed out. Check your connection and try again." : fallback;
  }

  function handleSelectView(view: NavView) {
    activeView = view;
    if (view === "live") {
      selectedMudSlug = "";
      autoJoinEnabled = true;
      if (replayActive && (!playerReady || playerStale) && selectedClipId) {
        void loadClipById(selectedClipId, { history: false });
      } else if (replayActive && (!playerReady || playerStale) && replayTitle === "Sample adventure") {
        void loadSampleReplay({ history: false });
      } else if (!replayActive && selectedStreamId) {
        if (playerStale || playerEl?.streamId !== selectedStreamId) applyStreamToPlayer(selectedStreamId);
      } else if (!replayActive && streams.length > 0) {
        selectStream(streams[0].stream_id, { history: "none" });
      }
    } else {
      autoJoinEnabled = false;
      cancelPendingContentLoads();
      if (view === "clips") void fetchClips();
      if (view === "muds") void fetchMuds();
    }
    syncUrl();
  }

  function applyStreamToPlayer(streamId: string) {
    if (!streamId) return;
    pendingReplayText = null;
    if (playerEl && typeof playerEl.loadStream === "function") {
      playerEl.loadStream(streamId, window.location.origin);
      playerStale = false;
      pendingStreamId = "";
    } else {
      pendingStreamId = streamId;
    }
  }

  function applyReplayToPlayer(ndjsonText: string) {
    pendingStreamId = "";
    if (playerEl && typeof playerEl.loadReplay === "function") {
      pendingReplayText = null;
      playerEl.loadReplay(ndjsonText);
      playerStale = false;
    } else {
      pendingReplayText = ndjsonText;
    }
  }

  function handlePlayerMount(el: MudcastPlayerElement) {
    playerEl = el;
    playerReady = true;
    if (activeView !== "live") return;
    if (pendingReplayText !== null) {
      try {
        applyReplayToPlayer(pendingReplayText);
      } catch (err) {
        replayActive = false;
        replayTitle = "";
        selectedClipId = "";
        syncUrl("replace");
        announce(`Failed to load replay: ${err instanceof Error ? err.message : "Unknown error"}`);
      }
    } else if (pendingStreamId) {
      applyStreamToPlayer(pendingStreamId);
    } else if (!replayActive && selectedStreamId) {
      applyStreamToPlayer(selectedStreamId);
    }
  }

  function handlePlayerUnmount(el: MudcastPlayerElement) {
    if (playerEl === el) {
      playerEl = null;
      playerReady = false;
    }
  }

  function selectStream(
    streamId: string,
    options: { history?: "push" | "replace" | "none" } = {}
  ) {
    if (!streamId) return;
    cancelPendingContentLoads();
    replayActive = false;
    replayTitle = "";
    selectedStreamId = streamId;
    selectedClipId = "";
    selectedMudSlug = "";
    activeView = "live";
    autoJoinEnabled = false;
    if (options.history !== "none") syncUrl(options.history ?? "push");
    applyStreamToPlayer(streamId);
  }

  function watchMud(slug: string, options: { history?: boolean } = {}) {
    const query = slug.trim();
    if (!query) return;
    cancelPendingContentLoads();
    activeView = "live";
    replayActive = false;
    replayTitle = "";
    selectedClipId = "";
    selectedStreamId = "";
    selectedMudSlug = query;
    autoJoinEnabled = false;
    playerEl?.disconnect?.();

    const match = streams.find((stream) => streamMatchesMud(stream, query));
    if (match) {
      selectedStreamId = match.stream_id;
      applyStreamToPlayer(match.stream_id);
    } else {
      pendingStreamId = "";
    }
    if (options.history !== false) syncUrl();
    announce(match ? `Watching ${match.mud_name || match.mud || query}.` : `${query} is offline.`);
  }

  function clearMudFilter() {
    cancelPendingContentLoads();
    selectedMudSlug = "";
    selectedStreamId = "";
    replayActive = false;
    replayTitle = "";
    autoJoinEnabled = false;
    playerEl?.disconnect?.();
    syncUrl();
  }

  async function loadClipById(clipId: string, options: { history?: boolean } = {}) {
    if (!clipId) return;
    cancelPendingContentLoads();
    const sequence = clipLoadSequence;
    const controller = new AbortController();
    clipLoadController = controller;
    autoJoinEnabled = false;
    try {
      const resp = await fetchWithTimeout(
        `/v1/clips/${encodeURIComponent(clipId)}.mcast`,
        { cache: "no-store", signal: controller.signal }
      );
      if (!resp.ok) throw new Error("Could not load clip. Try another clip or refresh.");
      const text = await resp.text();
      if (sequence !== clipLoadSequence) return;

      // Load first: an invalid file throws before page state claims a replay.
      applyReplayToPlayer(text);
      replayActive = true;
      replayTitle = "";
      selectedStreamId = "";
      selectedMudSlug = "";
      selectedClipId = clipId;
      activeView = "live";
      autoJoinEnabled = false;
      if (options.history !== false) syncUrl();
      announce("Clip loaded in player.");
    } catch (err) {
      if (sequence === clipLoadSequence) {
        announce(
          err instanceof Error && !isTimeoutError(err)
            ? err.message
            : timeoutMessage("Network error loading clip.", err)
        );
      }
    } finally {
      if (clipLoadController === controller) clipLoadController = null;
    }
  }

  async function loadSampleReplay(options: { history?: boolean } = {}) {
    if (sampleLoading) return;
    cancelPendingContentLoads();
    const sequence = sampleLoadSequence;
    const controller = new AbortController();
    sampleLoadController = controller;
    autoJoinEnabled = false;
    sampleLoading = true;
    try {
      const resp = await fetchWithTimeout("/sample.mcast", {
        cache: "no-store",
        signal: controller.signal,
      });
      if (!resp.ok) throw new Error("The sample adventure is unavailable. Try again.");
      const text = await resp.text();
      if (sequence !== sampleLoadSequence) return;
      applyReplayToPlayer(text);
      replayActive = true;
      replayTitle = "Sample adventure";
      selectedStreamId = "";
      selectedClipId = "";
      selectedMudSlug = "";
      activeView = "live";
      autoJoinEnabled = false;
      if (options.history !== false) syncUrl();
      announce("Sample adventure loaded. Use the replay controls to play or reset it.");
    } catch (err) {
      if (sequence === sampleLoadSequence) {
        announce(
          err instanceof Error && !isTimeoutError(err)
            ? err.message
            : timeoutMessage("Could not load the sample adventure.", err)
        );
      }
    } finally {
      if (sampleLoadController === controller) sampleLoadController = null;
      if (sequence === sampleLoadSequence) sampleLoading = false;
    }
  }

  function openLocalReplayPicker() {
    fileInputEl?.click();
  }

  async function handleLocalFileChange(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) return;
    cancelPendingContentLoads();
    const sequence = clipLoadSequence;
    autoJoinEnabled = false;
    try {
      const text = await file.text();
      if (sequence !== clipLoadSequence) return;
      applyReplayToPlayer(text);
      replayActive = true;
      replayTitle = file.name;
      selectedStreamId = "";
      selectedClipId = "";
      selectedMudSlug = "";
      activeView = "live";
      autoJoinEnabled = false;
      syncUrl();
      announce(`Loaded local replay ${file.name}.`);
    } catch (err) {
      if (sequence === clipLoadSequence) {
        const msg = err instanceof Error ? err.message : "Unknown error";
        announce(`Failed to load replay: ${msg}`);
      }
    } finally {
      input.value = "";
    }
  }

  function handleReplayLoaded() {
    replayActive = true;
    selectedStreamId = "";
    selectedMudSlug = "";
    autoJoinEnabled = false;
  }

  async function handleSkipToTerminal(event: MouseEvent) {
    event.preventDefault();
    if (activeView !== "live") handleSelectView("live");
    await tick();
    if (playerEl && typeof playerEl.focusTerminal === "function") {
      playerEl.focusTerminal();
    } else {
      document.getElementById("terminal-stage")?.focus();
    }
  }

  async function handleSkipToChannels(event: MouseEvent) {
    event.preventDefault();
    if (activeView !== "live") handleSelectView("live");
    await tick();
    document.getElementById("live-channels")?.focus();
  }

  async function fetchAuthMe() {
    try {
      const resp = await fetchWithTimeout("/auth/me", { cache: "no-store" });
      if (!resp.ok) {
        auth = { authenticated: false, providers: [], dev_fallback: true };
        return;
      }
      const data = await resp.json();
      auth = {
        authenticated: Boolean(data?.authenticated && data?.user),
        user: data?.user,
        providers: Array.isArray(data?.providers) ? data.providers : [],
        dev_fallback: Boolean(data?.dev_fallback),
      };
    } catch {
      auth = { authenticated: false, providers: [], dev_fallback: true };
    }
  }

  async function handleSignOut() {
    try {
      await fetchWithTimeout("/auth/logout", { method: "POST" });
    } catch {
      // Refresh auth status regardless.
    }
    await fetchAuthMe();
  }

  async function pollStreams() {
    if (streamsInFlight || document.hidden) return;
    streamsInFlight = true;
    streamsLoading = true;
    try {
      const resp = await fetchWithTimeout("/v1/streams", { cache: "no-store" });
      if (!resp.ok) throw new Error(`Directory returned HTTP ${resp.status}.`);
      const data = await resp.json();
      const list: StreamInfo[] = (Array.isArray(data)
        ? data
        : Array.isArray(data?.streams)
          ? data.streams
          : []
      ).filter(isLiveStream);
      streams = list;
      if (streamsError) announce("Live directory reconnected.");
      streamsError = "";
      streamsLastUpdated = new Date();

      if (selectedMudSlug) {
        const selectedStillMatches = list.some(
          (stream) =>
            stream.stream_id === selectedStreamId && streamMatchesMud(stream, selectedMudSlug)
        );
        if (!selectedStillMatches) {
          const match = list.find((stream) => streamMatchesMud(stream, selectedMudSlug));
          if (match) {
            selectedStreamId = match.stream_id;
            replayActive = false;
            applyStreamToPlayer(match.stream_id);
            syncUrl("replace");
          } else if (selectedStreamId) {
            selectedStreamId = "";
            playerEl?.disconnect?.();
            syncUrl("replace");
          }
        }
      } else if (
        activeView === "live" &&
        !replayActive &&
        selectedStreamId &&
        playerEl &&
        !playerEl.streamId
      ) {
        applyStreamToPlayer(selectedStreamId);
      } else if (
        autoJoinEnabled &&
        activeView === "live" &&
        !selectedStreamId &&
        !selectedClipId &&
        list.length > 0
      ) {
        selectStream(list[0].stream_id, { history: "replace" });
      }
    } catch (err) {
      const message = isTimeoutError(err)
        ? "Live directory request timed out."
        : err instanceof Error
          ? err.message
          : "Could not refresh live channels.";
      if (!streamsError) announce(`Live directory disconnected. ${message}`);
      streamsError = message;
    } finally {
      streamsInFlight = false;
      streamsLoading = false;
    }
  }

  async function fetchClips() {
    if (clipsInFlight) return;
    clipsInFlight = true;
    clipsLoading = true;
    try {
      const resp = await fetchWithTimeout("/v1/clips", { cache: "no-store" });
      if (!resp.ok) throw new Error(`Could not refresh clips (HTTP ${resp.status}).`);
      const data = await resp.json();
      clips = Array.isArray(data) ? data : Array.isArray(data?.clips) ? data.clips : [];
      clipsError = "";
      clipsLastUpdated = new Date();
    } catch (err) {
      clipsError = isTimeoutError(err)
        ? "Could not refresh clips: request timed out."
        : err instanceof Error
          ? err.message
          : "Could not refresh clips.";
    } finally {
      clipsInFlight = false;
      clipsLoading = false;
    }
  }

  async function fetchMuds() {
    if (mudsInFlight) return;
    mudsInFlight = true;
    mudsLoading = true;
    try {
      const resp = await fetchWithTimeout("/v1/muds", { cache: "no-store" });
      if (!resp.ok) throw new Error(`Could not refresh MUDs (HTTP ${resp.status}).`);
      const data = await resp.json();
      muds = Array.isArray(data) ? data : Array.isArray(data?.muds) ? data.muds : [];
      mudsError = "";
      mudsLastUpdated = new Date();
    } catch (err) {
      mudsError = isTimeoutError(err)
        ? "Could not refresh MUDs: request timed out."
        : err instanceof Error
          ? err.message
          : "Could not refresh MUDs.";
    } finally {
      mudsInFlight = false;
      mudsLoading = false;
    }
  }

  function applyLocation() {
    const params = new URLSearchParams(window.location.search);
    const paramStream = params.get("stream") || "";
    const paramClip = params.get("clip") || "";
    const paramMud = params.get("mud") || "";
    const paramSample = params.get("sample") === "1";
    const paramView = params.get("view") || "";

    activeView =
      paramView === "clips" || paramView === "muds" || paramView === "devkit"
        ? paramView
        : "live";
    selectedMudSlug = paramMud;
    selectedStreamId = paramStream;
    selectedClipId = paramClip;
    replayActive = Boolean(paramClip || paramSample);
    replayTitle = paramSample ? "Sample adventure" : "";
    autoJoinEnabled =
      activeView === "live" && !paramStream && !paramClip && !paramMud && !paramSample;

    if (activeView === "live") {
      if (paramClip) {
        void loadClipById(paramClip, { history: false });
      } else if (paramSample) {
        void loadSampleReplay({ history: false });
      } else if (paramMud) {
        watchMud(paramMud, { history: false });
      } else if (paramStream) {
        applyStreamToPlayer(paramStream);
      }
    }
  }

  onMount(() => {
    applyLocation();
    void fetchAuthMe();
    void pollStreams();
    void fetchClips();
    if (activeView === "muds") void fetchMuds();

    const handlePopState = () => {
      cancelPendingContentLoads();
      playerEl?.disconnect?.();
      playerStale = playerEl !== null;
      applyLocation();
      if (activeView === "clips") void fetchClips();
      if (activeView === "muds") void fetchMuds();
    };
    const handleVisibilityChange = () => {
      if (!document.hidden) {
        void pollStreams();
        if (activeView === "clips") void fetchClips();
        if (activeView === "muds") void fetchMuds();
      }
    };
    window.addEventListener("popstate", handlePopState);
    document.addEventListener("visibilitychange", handleVisibilityChange);
    const timer = window.setInterval(() => {
      if (!document.hidden) void pollStreams();
    }, STREAM_POLL_MS);

    return () => {
      window.clearInterval(timer);
      window.removeEventListener("popstate", handlePopState);
      document.removeEventListener("visibilitychange", handleVisibilityChange);
      cancelPendingContentLoads();
    };
  });
</script>

<div class="skip-links">
  <a class="skip-link" href="#terminal-stage" onclick={handleSkipToTerminal}>
    Skip to terminal
  </a>
  <a class="skip-link" href="#live-channels" onclick={handleSkipToChannels}>
    Skip to live channels
  </a>
</div>

<div class="sr-only" aria-live="polite" aria-atomic="true">{statusMessage}</div>

<input
  bind:this={fileInputEl}
  type="file"
  hidden
  accept=".mcast,.ndjson,.json,text/plain"
  onchange={handleLocalFileChange}
  aria-label="Load local .mcast replay file"
/>

<div class="app-shell">
  <Header
    {activeView}
    theme={themeStore.value}
    {auth}
    liveCount={streams.length}
    onSelectView={handleSelectView}
    onSelectTheme={handleSelectTheme}
    onSignOut={handleSignOut}
  />

  <main class="app-main" id="main-content" tabindex="-1">
    <div
      class={["directory-status", streamsError && "is-error"]}
      aria-live="off"
    >
      <span class="status-copy">
        {#if streamsLoading && !streamsLastUpdated}
          Connecting to the live directory…
        {:else if streamsError}
          Live directory disconnected. {streamsError}
          {streamsLastUpdated ? " Showing the last successful listing." : ""}
        {:else if streamsLastUpdated}
          Directory connected · Last refreshed
          <time datetime={streamsLastUpdated.toISOString()}>
            {streamsLastUpdated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
          </time>
        {:else}
          Live directory unavailable.
        {/if}
      </span>
      <button
        type="button"
        class="status-retry"
        disabled={streamsLoading}
        onclick={() => void pollStreams()}
      >
        {streamsLoading ? "Refreshing…" : streamsError ? "Retry" : "Refresh"}
      </button>
    </div>

    <!-- Keep Live mounted so view changes do not discard an active player connection. -->
    <div class="live-layout" hidden={activeView !== "live"}>
      <div class="live-primary">
        <PlayerStage
          theme={themeStore.value}
          {activeStream}
          {activeClip}
          {replayActive}
          {replayTitle}
          {selectedStreamId}
          {selectedMudSlug}
          {playerReady}
          viewActive={activeView === "live"}
          directoryLoading={streamsLoading}
          directoryError={streamsError}
          {sampleLoading}
          onPlayerMount={handlePlayerMount}
          onPlayerUnmount={handlePlayerUnmount}
          onClipSaved={fetchClips}
          onReplayLoaded={handleReplayLoaded}
          onAnnounce={announce}
          onLoadSample={loadSampleReplay}
          onRetryDirectory={pollStreams}
          onClearMud={clearMudFilter}
        />

        {#if clips.length > 0 || selectedStreamId || selectedClipId}
          <section class="recent-clips-section" aria-labelledby="recent-clips-heading">
            <div class="section-head">
              <h2 id="recent-clips-heading" class="section-title">Recent Clips</h2>
              <button
                type="button"
                class="btn btn-sm"
                onclick={() => handleSelectView("clips")}
              >
                All Clips ({clips.length})
              </button>
            </div>

            <RecentClipsGrid
              {clips}
              {selectedClipId}
              {replayActive}
              limit={6}
              onPlayClip={loadClipById}
              onAnnounce={announce}
            />
          </section>
        {/if}
      </div>

      <LiveChannelsSidebar
        {streams}
        {selectedStreamId}
        {selectedMudSlug}
        {replayActive}
        filter={streamFilter}
        loading={streamsLoading}
        error={streamsError}
        onSelectStream={selectStream}
        onChangeFilter={(f) => (streamFilter = f)}
        onClearMud={clearMudFilter}
      />
    </div>

    {#if activeView === "clips"}
      <ClipsView
        {clips}
        {selectedClipId}
        {replayActive}
        loading={clipsLoading}
        error={clipsError}
        lastUpdated={clipsLastUpdated}
        onPlayClip={loadClipById}
        onRefresh={fetchClips}
        onOpenLocalReplay={openLocalReplayPicker}
        onAnnounce={announce}
      />
    {:else if activeView === "muds"}
      <MudsView
        {muds}
        loading={mudsLoading}
        error={mudsError}
        lastUpdated={mudsLastUpdated}
        onRefreshMuds={fetchMuds}
        onWatchMud={watchMud}
        onAnnounce={announce}
      />
    {:else if activeView === "devkit"}
      <DevKitView onAnnounce={announce} />
    {/if}
  </main>
</div>

<style>
  .app-shell {
    min-height: 100dvh;
    display: flex;
    flex-direction: column;
    background: var(--bg);
    color: var(--ink);
  }

  .app-main {
    flex: 1 1 auto;
    width: 100%;
    max-width: 1440px;
    margin: 0 auto;
    padding: 1rem 1.25rem 2.5rem;
  }

  .directory-status {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    margin-block-end: 0.85rem;
    color: var(--ink-muted);
    font-size: 0.78rem;
  }

  .directory-status.is-error {
    color: var(--danger);
  }

  .status-copy {
    min-width: 0;
  }

  .status-retry {
    flex: 0 0 auto;
    min-block-size: 30px;
    padding: 0.2rem 0.55rem;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: transparent;
    color: inherit;
    font: inherit;
    font-weight: 600;
    cursor: pointer;
  }

  .status-retry:hover:not(:disabled) {
    background: var(--surface);
    color: var(--ink);
  }

  .status-retry:disabled {
    cursor: wait;
  }

  .live-layout {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 340px;
    gap: 1.25rem;
    align-items: start;
  }

  .live-layout[hidden] {
    display: none;
  }

  .live-primary {
    display: flex;
    flex-direction: column;
    gap: 1.5rem;
    min-width: 0;
  }

  .recent-clips-section {
    display: flex;
    flex-direction: column;
    gap: 0.9rem;
  }

  .section-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
  }

  .section-title {
    margin: 0;
    font-size: 1.12rem;
    font-weight: 700;
    letter-spacing: -0.01em;
    color: var(--ink);
  }

  @media (max-width: 1080px) {
    .live-layout {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 640px) {
    .app-main {
      padding: 0.75rem 0.85rem 2rem;
    }

    .directory-status {
      align-items: flex-start;
    }

    .status-retry {
      min-block-size: 44px;
    }
  }

  @media (pointer: coarse) {
    .status-retry {
      min-block-size: 44px;
    }
  }
</style>
