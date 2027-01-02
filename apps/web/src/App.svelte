<script lang="ts">
  import { onMount, tick } from "svelte";
  import Header from "./lib/components/Header.svelte";
  import { renderFooter } from "../../shared/chrome.mjs";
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
  // A stream reached by link before its publication start is in neither the
  // public list nor the by-id summary yet, so the 30s directory poll would
  // leave the channel count and title stale for up to 30s after it first
  // publishes. Recheck sooner for that selection only, backing off to a 5s
  // cadence and stopping once the public list (or, for an unlisted stream,
  // its by-id summary) carries it; the ordinary 30s poll still applies after.
  const PREPUBLICATION_RETRY_BASE_MS = 1_000;
  const PREPUBLICATION_RETRY_MAX_MS = 5_000;
  const PREPUBLICATION_MAX_RETRIES = 18;

  let activeView = $state<NavView>("live");
  let streamFilter = $state<StreamFilter>("all");
  let streams = $state<StreamInfo[]>([]);
  // The selected stream's own summary when the live list does not carry it: an
  // unlisted broadcast is reached through its share link and never listed, so
  // its title, retention and visibility come from a by-id lookup instead.
  let directStream = $state<StreamInfo | null>(null);
  let directLookupSequence = 0;
  let prepublicationTimer: ReturnType<typeof setTimeout> | undefined;
  let prepublicationKey = "";
  let prepublicationAttempts = 0;
  let prepublicationSequence = 0;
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
      ? streams.find((s) => s.stream_id === selectedStreamId) ??
        (directStream?.stream_id === selectedStreamId ? directStream : null)
      : null
  );

  const activeClip = $derived(
    replayActive && selectedClipId
      ? clips.find((c) => c.clip_id === selectedClipId) ?? null
      : null
  );

  const SITE_TITLE = "MUDcast — Live ANSI Streaming for MUDs";
  const pageTitle = $derived.by(() => {
    if (activeView === "clips") return "Clips";
    if (activeView === "muds") return "MUDs";
    if (activeView === "devkit") return "Dev Kit";
    // A local file name stays out of the title, and so out of browser history.
    if (replayActive) return activeClip?.title ? `Replay: ${activeClip.title}` : "Replay";
    if (activeStream) return `Watch: ${activeStream.title || activeStream.mud_name || "Live broadcast"}`;
    return "";
  });
  $effect(() => {
    document.title = pageTitle ? `${pageTitle} — MUDcast` : SITE_TITLE;
  });

  // The latest message wins: two in a row would otherwise cut each other off.
  let announceTimer: ReturnType<typeof setTimeout> | undefined;
  function announce(msg: string) {
    statusMessage = "";
    clearTimeout(announceTimer);
    announceTimer = setTimeout(() => {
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

  // Starting playback can remove or hide the control that started it. Move
  // focus to the player stage, unless the person has since moved elsewhere.
  async function focusStage(trigger: Element | null, stillCurrent: () => boolean) {
    await tick();
    if (!stillCurrent()) return;
    if (document.activeElement === trigger || document.activeElement === document.body) {
      document.getElementById("terminal-stage")?.focus();
    }
  }

  // In-page view buttons (such as "All clips") disappear with their view; the
  // header nav stays on screen and keeps focus.
  async function focusViewHeading(trigger: Element | null) {
    await tick();
    const active = document.activeElement;
    const lost = active === document.body || (active === trigger && !trigger?.checkVisibility());
    if (lost) document.querySelector<HTMLElement>("#main-content h1.view-title")?.focus();
  }

  // Retry, Clear and "Show all" disappear with the state they change. Move
  // focus beside them, unless the person has since moved elsewhere.
  async function keepFocus(trigger: Element | null, fallback: string) {
    await tick();
    if (!trigger || trigger.isConnected || document.activeElement !== document.body) return;
    document.querySelector<HTMLElement>(fallback)?.focus({ preventScroll: true });
  }

  function handleChangeFilter(next: StreamFilter) {
    const trigger = document.activeElement;
    streamFilter = next;
    void keepFocus(trigger, "#live-channels");
  }

  function handleSelectView(view: NavView) {
    const trigger = document.activeElement;
    if (view !== "live") void focusViewHeading(trigger);
    activeView = view;
    if (view === "live") {
      selectedMudSlug = "";
      autoJoinEnabled = !replayActive && !selectedStreamId && !selectedClipId;
      if (replayActive && (!playerReady || playerStale) && selectedClipId) {
        void loadClipById(selectedClipId, { history: false });
      } else if (replayActive && (!playerReady || playerStale) && replayTitle === "Sample adventure") {
        void loadSampleReplay({ history: false });
      } else if (!replayActive && selectedStreamId) {
        if (playerStale || playerEl?.streamId !== selectedStreamId) applyStreamToPlayer(selectedStreamId);
      } else if (!replayActive && streams.length > 0) {
        joinRandomChannel(streams, "none");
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
    void lookupDirectStream(streamId);
    schedulePrepublicationRecheck();
    if (playerEl && typeof playerEl.loadStream === "function") {
      playerEl.loadStream(streamId, window.location.origin);
      playerStale = false;
      pendingStreamId = "";
    } else {
      pendingStreamId = streamId;
    }
  }

  // What a link-selected stream still waits on, as a key for its recheck
  // budget: nothing once the public list carries it, or (unlisted) its
  // by-id summary does; a MUD selection waits for a listed match. A bare
  // Watch visit with no selection never rechecks faster than the 30s poll.
  function prepublicationSelectionKey(): string {
    if (replayActive) return "";
    if (selectedStreamId) {
      const carried =
        streams.some((s) => s.stream_id === selectedStreamId) ||
        directStream?.stream_id === selectedStreamId;
      return carried ? "" : selectedStreamId;
    }
    if (selectedMudSlug && !streams.some((s) => streamMatchesMud(s, selectedMudSlug))) {
      return `mud:${selectedMudSlug}`;
    }
    return "";
  }

  function cancelPrepublicationRecheck() {
    if (prepublicationTimer !== undefined) {
      clearTimeout(prepublicationTimer);
      prepublicationTimer = undefined;
    }
    prepublicationSequence++;
  }

  function schedulePrepublicationRecheck() {
    const key = prepublicationSelectionKey();
    if (!key) {
      prepublicationKey = "";
      prepublicationAttempts = 0;
      cancelPrepublicationRecheck();
      return;
    }
    if (key !== prepublicationKey) {
      prepublicationKey = key;
      prepublicationAttempts = 0;
    }
    if (prepublicationTimer !== undefined || prepublicationAttempts >= PREPUBLICATION_MAX_RETRIES) return;
    const sequence = prepublicationSequence;
    const delay = Math.min(
      PREPUBLICATION_RETRY_BASE_MS * 2 ** prepublicationAttempts,
      PREPUBLICATION_RETRY_MAX_MS
    );
    prepublicationTimer = setTimeout(() => {
      prepublicationTimer = undefined;
      if (sequence !== prepublicationSequence) return;
      if (prepublicationSelectionKey() !== key) return;
      // A poll already in flight reschedules from its own completion, and a
      // hidden tab polls (and reschedules) when it becomes visible again;
      // neither consumes a recheck attempt.
      if (document.hidden || streamsInFlight) return;
      prepublicationAttempts++;
      void pollStreams();
    }, delay);
  }

  // Refreshes the selected stream's own summary when the live list does not
  // carry it (an unlisted broadcast followed through its share link). The
  // by-id read answers for unlisted streams with visibility saying so; before
  // the publication start, or once the stream is gone, it is a 404 and
  // nothing is shown. A late answer for a stream the viewer left is dropped.
  async function lookupDirectStream(streamId: string) {
    if (!streamId || streams.some((s) => s.stream_id === streamId)) return;
    const sequence = ++directLookupSequence;
    const stale = () => sequence !== directLookupSequence || selectedStreamId !== streamId || replayActive;
    try {
      const resp = await fetchWithTimeout(`/v1/streams/${encodeURIComponent(streamId)}`, { cache: "no-store" });
      if (stale()) return;
      if (!resp.ok) {
        // Gone (ended and evicted, or not yet published): show nothing stale.
        if (directStream?.stream_id === streamId) directStream = null;
        return;
      }
      const data = await resp.json();
      if (stale()) return;
      if (data && typeof data === "object" && data.stream_id === streamId) {
        directStream = data as StreamInfo;
        // Now carried by its by-id summary: any pending recheck is done.
        schedulePrepublicationRecheck();
      }
    } catch {
      // The player's own connection reports connectivity; metadata can retry.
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

  // Only choose on an unbound Watch visit. Polls never reshuffle a selection.
  function joinRandomChannel(channels: StreamInfo[], history: "none" | "replace") {
    if (!autoJoinEnabled || replayActive || selectedMudSlug || !channels.length) return;
    const pick = channels[Math.floor(Math.random() * channels.length)];
    selectStream(pick.stream_id, { history });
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
    const trigger = document.activeElement;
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
    if (options.history !== false) {
      syncUrl();
      void focusStage(trigger, () => selectedMudSlug === query && activeView === "live");
    }
    announce(match? `Watching ${match.mud_name || match.mud || query}.` : `${query} is offline.`);
    schedulePrepublicationRecheck();
  }

  function clearMudFilter() {
    const trigger = document.activeElement;
    void keepFocus(trigger, trigger?.closest("#live-channels") ? "#live-channels" : "#terminal-stage");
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
    const trigger = document.activeElement;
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
      if (options.history !== false) {
        syncUrl();
        await focusStage(trigger, () => sequence === clipLoadSequence);
        if (sequence !== clipLoadSequence) return;
      }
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
    const trigger = document.activeElement;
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
      if (options.history !== false) {
        syncUrl();
        await focusStage(trigger, () => sequence === sampleLoadSequence);
        if (sequence !== sampleLoadSequence) return;
      }
      announce("Sample replay started. Use the playback controls to pause or restart.");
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
    const trigger = document.activeElement;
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
      await focusStage(trigger, () => sequence === clipLoadSequence);
      if (sequence !== clipLoadSequence) return;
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
      // Keep only the public handle from the identity: provider profile
      // fields (display name, avatar URL, subject, email) are dropped here
      // so they are never retained or rendered by the UI.
      const rawHandle = data?.user?.handle;
      const handle = typeof rawHandle === "string" && rawHandle.trim() ? rawHandle.trim() : undefined;
      auth = {
        authenticated: Boolean(data?.authenticated && data?.user),
        user: data?.authenticated && data?.user ? { handle } : undefined,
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
    let pollSucceeded = false;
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
      pollSucceeded = true;
      const carried = list.some((s) => s.stream_id === selectedStreamId);
      if (!replayActive && selectedStreamId && !carried) {
        void lookupDirectStream(selectedStreamId);
      } else if (directStream && (carried || directStream.stream_id !== selectedStreamId)) {
        directStream = null; // listed now, or left behind by a selection change
      }

      if (activeView === "live" && selectedMudSlug) {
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
        joinRandomChannel(list, "replace");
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
      // Only an answered directory can carry the selected stream sooner;
      // a failed poll leaves the ordinary 30s cadence to recover.
      if (pollSucceeded) schedulePrepublicationRecheck();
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

  // Pressing Refresh or Retry gets an answer; background refreshes stay silent.
  // A new failure is already announced where it is shown, but the same failure
  // again changes nothing there, so it is announced here.
  async function refreshStreams() {
    if (streamsInFlight) return;
    const trigger = document.activeElement;
    const before = streamsError;
    await pollStreams();
    if (!streamsError) announce(`Live channels refreshed. ${streams.length} live.`);
    else if (before) announce(`Live directory disconnected. ${streamsError}`);
    await keepFocus(trigger, "#terminal-stage");
  }

  async function refreshClips() {
    if (clipsInFlight) return;
    const trigger = document.activeElement;
    const before = clipsError;
    await fetchClips();
    if (!clipsError) announce(`Clips refreshed. ${clips.length} listed.`);
    else if (clipsError === before) announce(clipsError);
    await keepFocus(trigger, "#clips-heading");
  }

  async function refreshMuds() {
    if (mudsInFlight) return;
    const trigger = document.activeElement;
    const before = mudsError;
    await fetchMuds();
    if (!mudsError) announce(`MUDs refreshed. ${muds.length} listed.`);
    else if (mudsError === before) announce(mudsError);
    await keepFocus(trigger, "#muds-heading");
  }

  function applyLocation() {
    cancelPrepublicationRecheck();
    prepublicationKey = "";
    prepublicationAttempts = 0;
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
    directStream = null;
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
      cancelPrepublicationRecheck();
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
    <!-- Keep Live mounted so view changes do not discard an active player connection. -->
    <div class="live-layout" hidden={activeView !== "live"}>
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
        directoryLoading={streamsLoading && !streamsLastUpdated}
        directoryError={streamsError}
        {sampleLoading}
        onPlayerMount={handlePlayerMount}
        onPlayerUnmount={handlePlayerUnmount}
        onClipSaved={fetchClips}
        onReplayLoaded={handleReplayLoaded}
        onAnnounce={announce}
        onLoadSample={loadSampleReplay}
        onOpenLocalReplay={openLocalReplayPicker}
        onRetryDirectory={refreshStreams}
        onClearMud={clearMudFilter}
      />

      <div class="channels-section">
        <LiveChannelsSidebar
          {streams}
          {selectedStreamId}
          {selectedMudSlug}
          {replayActive}
          filter={streamFilter}
          loading={streamsLoading}
          error={streamsError}
          onSelectStream={selectStream}
          onChangeFilter={handleChangeFilter}
          onClearMud={clearMudFilter}
        />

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
              Last refreshed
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
            aria-disabled={streamsLoading}
            onclick={() => void refreshStreams()}
          >
            {streamsLoading ? "Refreshing…" : streamsError ? "Retry" : "Refresh"}
          </button>
        </div>
      </div>

      {#if clips.length > 0}
        <section aria-labelledby="recent-clips-heading">
          <div class="section-head">
            <h2 id="recent-clips-heading" class="section-title">Recent clips</h2>
            <button
              type="button"
              class="btn btn-sm"
              onclick={() => handleSelectView("clips")}
            >
              All clips ({clips.length})
            </button>
          </div>

          <RecentClipsGrid
            {clips}
            {selectedClipId}
            {replayActive}
            limit={3}
            onPlayClip={loadClipById}
            onAnnounce={announce}
          />
        </section>
      {/if}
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
        onRefresh={refreshClips}
        onOpenLocalReplay={openLocalReplayPicker}
        onAnnounce={announce}
      />
    {:else if activeView === "muds"}
      <MudsView
        {muds}
        loading={mudsLoading}
        error={mudsError}
        lastUpdated={mudsLastUpdated}
        onRefreshMuds={refreshMuds}
        onWatchMud={watchMud}
        onAnnounce={announce}
      />
    {:else if activeView === "devkit"}
      <DevKitView onAnnounce={announce} />
    {/if}
  </main>

  <!-- Static, repo-owned markup from apps/shared/chrome.mjs; no user data. -->
  {@html renderFooter()}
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
    width: var(--page-width);
    margin-inline: auto;
  }

  .directory-status {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.25rem 0.9rem;
    padding-block-start: 0.6rem;
    border-block-start: 1px solid var(--border);
    color: var(--ink-muted);
    font-size: 0.875rem;
  }

  .directory-status.is-error {
    color: var(--danger);
  }

  .status-copy {
    min-width: 0;
  }

  .status-retry {
    min-block-size: 36px;
    padding: 0;
    border: none;
    background: transparent;
    color: var(--accent-hover);
    font: inherit;
    text-decoration: underline;
    text-underline-offset: 0.2em;
    cursor: pointer;
  }

  .status-retry[aria-disabled="true"] {
    cursor: wait;
  }

  .live-layout {
    display: flex;
    flex-direction: column;
    gap: 2.75rem;
    padding-block-end: 4rem;
  }

  .live-layout[hidden] {
    display: none;
  }

  .section-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
    margin-block-end: 1rem;
  }

  @media (max-width: 640px) {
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
