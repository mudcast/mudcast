<script lang="ts">
  import { onMount } from "svelte";
  import Header from "./lib/components/Header.svelte";
  import PlayerStage from "./lib/components/PlayerStage.svelte";
  import LiveChannelsSidebar from "./lib/components/LiveChannelsSidebar.svelte";
  import RecentClipsGrid from "./lib/components/RecentClipsGrid.svelte";
  import ClipsView from "./lib/components/ClipsView.svelte";
  import MudsView from "./lib/components/MudsView.svelte";
  import DevKitView from "./lib/components/DevKitView.svelte";
  import { themeStore } from "./lib/theme.svelte";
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
  let replayActive = $state(false);
  let playerEl = $state<MudcastPlayerElement | null>(null);
  let playerReady = $state(false);
  let pendingStreamId = $state("");
  let pendingReplayText = $state<string | null>(null);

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

  function handleSelectView(view: NavView) {
    activeView = view;
    if (view === "clips") {
      fetchClips();
    } else if (view === "muds") {
      fetchMuds();
    }
  }

  function applyStreamToPlayer(streamId: string) {
    if (!streamId) return;
    if (playerEl && typeof playerEl.loadStream === "function") {
      playerEl.loadStream(streamId, window.location.origin);
      pendingStreamId = "";
    } else {
      pendingStreamId = streamId;
    }
  }

  function applyReplayToPlayer(ndjsonText: string) {
    if (playerEl && typeof playerEl.loadReplay === "function") {
      playerEl.loadReplay(ndjsonText);
      pendingReplayText = null;
    } else {
      pendingReplayText = ndjsonText;
    }
  }

  function handlePlayerMount(el: MudcastPlayerElement) {
    playerEl = el;
    playerReady = true;
    if (pendingReplayText !== null) {
      applyReplayToPlayer(pendingReplayText);
    } else if (pendingStreamId) {
      applyStreamToPlayer(pendingStreamId);
    } else if (!replayActive && selectedStreamId) {
      applyStreamToPlayer(selectedStreamId);
    }
  }

  function selectStream(streamId: string) {
    if (!streamId) return;
    replayActive = false;
    selectedStreamId = streamId;
    selectedClipId = "";
    activeView = "live";

    const url = new URL(window.location.href);
    url.searchParams.set("stream", streamId);
    url.searchParams.delete("clip");
    window.history.replaceState({}, "", url);

    applyStreamToPlayer(streamId);
  }

  async function loadClipById(clipId: string) {
    if (!clipId) return;
    try {
      const resp = await fetch(`/v1/clips/${encodeURIComponent(clipId)}.mcast`, {
        cache: "no-store",
      });
      if (!resp.ok) {
        announce("Could not load clip.");
        return;
      }
      const text = await resp.text();
      replayActive = true;
      selectedStreamId = "";
      selectedClipId = clipId;
      activeView = "live";

      const url = new URL(window.location.href);
      url.searchParams.set("clip", clipId);
      url.searchParams.delete("stream");
      window.history.replaceState({}, "", url);

      applyReplayToPlayer(text);
      announce("Clip loaded in player.");
    } catch {
      announce("Network error loading clip.");
    }
  }

  function openLocalReplayPicker() {
    fileInputEl?.click();
  }

  async function handleLocalFileChange(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) return;
    try {
      const text = await file.text();
      replayActive = true;
      selectedStreamId = "";
      selectedClipId = "";
      activeView = "live";
      applyReplayToPlayer(text);
      announce(`Loaded local replay ${file.name}.`);
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Unknown error";
      announce(`Failed to load replay: ${msg}`);
    } finally {
      input.value = "";
    }
  }

  function handleReplayLoaded() {
    replayActive = true;
    selectedStreamId = "";
  }

  function handleSkipToTerminal(event: MouseEvent) {
    event.preventDefault();
    activeView = "live";
    if (playerEl && typeof playerEl.focusTerminal === "function") {
      playerEl.focusTerminal();
    } else {
      document.getElementById("main-content")?.focus();
    }
  }

  async function fetchAuthMe() {
    try {
      const resp = await fetch("/auth/me", { cache: "no-store" });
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
      await fetch("/auth/logout", { method: "POST" });
    } catch {
      // Refresh auth status regardless.
    }
    await fetchAuthMe();
  }

  async function pollStreams() {
    try {
      const resp = await fetch("/v1/streams", { cache: "no-store" });
      if (!resp.ok) return;
      const data = await resp.json();
      const list: StreamInfo[] = Array.isArray(data)
        ? data
        : Array.isArray(data?.streams)
          ? data.streams
          : [];
      streams = list;

      if (!replayActive) {
        if (selectedStreamId && playerEl && !playerEl.streamId) {
          applyStreamToPlayer(selectedStreamId);
        } else if (!selectedStreamId && !selectedClipId && list.length > 0) {
          selectStream(list[0].stream_id);
        }
      }
    } catch {
      // Keep UI quiet on transient poll failures.
    }
  }

  async function fetchClips() {
    try {
      const resp = await fetch("/v1/clips", { cache: "no-store" });
      if (!resp.ok) return;
      const data = await resp.json();
      clips = Array.isArray(data)
        ? data
        : Array.isArray(data?.clips)
          ? data.clips
          : [];
    } catch {
      // Keep UI quiet on transient failures.
    }
  }

  async function fetchMuds() {
    try {
      const resp = await fetch("/v1/muds", { cache: "no-store" });
      if (!resp.ok) return;
      const data = await resp.json();
      muds = Array.isArray(data)
        ? data
        : Array.isArray(data?.muds)
          ? data.muds
          : [];
    } catch {
      // Keep UI quiet on transient failures.
    }
  }

  onMount(() => {
    const params = new URLSearchParams(window.location.search);
    const paramStream = params.get("stream") || "";
    const paramClip = params.get("clip") || "";
    const paramView = params.get("view") || "";

    if (paramView === "clips" || paramView === "muds" || paramView === "devkit") {
      activeView = paramView;
    }

    if (paramClip) {
      replayActive = true;
      selectedClipId = paramClip;
      loadClipById(paramClip);
    } else if (paramStream) {
      selectedStreamId = paramStream;
      applyStreamToPlayer(paramStream);
    }

    fetchAuthMe();
    pollStreams();
    fetchClips();
    fetchMuds();

    const timer = window.setInterval(pollStreams, 5000);
    return () => window.clearInterval(timer);
  });
</script>

<div class="skip-links">
  <a class="skip-link" href="#main-content" onclick={handleSkipToTerminal}>
    Skip to terminal
  </a>
  <a class="skip-link" href="#live-channels" onclick={() => (activeView = "live")}>
    Skip to live channels
  </a>
</div>

<div class="sr-only" aria-live="polite" aria-atomic="true">{statusMessage}</div>

<input
  bind:this={fileInputEl}
  type="file"
  class="sr-only"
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
    <!-- Keep Live view mounted so switching tabs preserves the active player connection -->
    <div class="live-layout" hidden={activeView !== "live"}>
      <div class="live-primary">
        <PlayerStage
          theme={themeStore.value}
          {activeStream}
          {activeClip}
          {replayActive}
          {playerReady}
          onPlayerMount={handlePlayerMount}
          onClipSaved={fetchClips}
          onReplayLoaded={handleReplayLoaded}
          onAnnounce={announce}
        />

        <section class="recent-clips-section" aria-labelledby="recent-clips-heading">
          <div class="section-head">
            <h2 id="recent-clips-heading" class="section-title">Recent Clips</h2>
            <div class="section-actions">
              <button type="button" class="btn btn-sm" onclick={openLocalReplayPicker}>
                Load .mcast
              </button>
              {#if clips.length > 0}
                <button
                  type="button"
                  class="btn btn-sm"
                  onclick={() => handleSelectView("clips")}
                >
                  All Clips ({clips.length})
                </button>
              {/if}
            </div>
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
      </div>

      <LiveChannelsSidebar
        {streams}
        {selectedStreamId}
        {replayActive}
        filter={streamFilter}
        onSelectStream={selectStream}
        onChangeFilter={(f) => (streamFilter = f)}
        onOpenLocalReplay={openLocalReplayPicker}
      />
    </div>

    {#if activeView === "clips"}
      <ClipsView
        {clips}
        {selectedClipId}
        {replayActive}
        onPlayClip={loadClipById}
        onRefresh={fetchClips}
        onOpenLocalReplay={openLocalReplayPicker}
        onAnnounce={announce}
      />
    {:else if activeView === "muds"}
      <MudsView
        {muds}
        onRefreshMuds={fetchMuds}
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
    padding: 1.25rem 1.25rem 2.5rem;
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

  .section-actions {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }

  @media (max-width: 1080px) {
    .live-layout {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 640px) {
    .app-main {
      padding: 0.85rem 0.85rem 2rem;
    }
  }
</style>
