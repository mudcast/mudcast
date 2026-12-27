<script lang="ts">
  import { copyText } from "../utils";

  interface Props {
    onAnnounce: (msg: string) => void;
  }

  let { onAnnounce }: Props = $props();

  let rawSlug = $state("darkpawns");
  let styleChoice = $state<"flat" | "broadcast">("flat");
  let customLabel = $state("");
  let copiedKind = $state<"markdown" | "html" | "embed" | null>(null);

  const sanitizedSlug = $derived.by(() => {
    const cleaned = rawSlug.trim().replace(/[/\\\s]+/g, "");
    return cleaned || "darkpawns";
  });

  const badgeQuery = $derived.by(() => {
    const params = new URLSearchParams();
    if (styleChoice !== "flat") {
      params.set("style", styleChoice);
    }
    const trimmedLabel = customLabel.trim().slice(0, 24);
    if (trimmedLabel) {
      params.set("label", trimmedLabel);
    }
    const qs = params.toString();
    return qs ? `?${qs}` : "";
  });

  const relativeBadgePath = $derived(
    `/v1/muds/${encodeURIComponent(sanitizedSlug)}/badge.svg${badgeQuery}`
  );

  const origin = $derived(
    typeof window !== "undefined" ? window.location.origin : "https://mudcast.org"
  );

  const absoluteBadgeUrl = $derived(`${origin}${relativeBadgePath}`);
  const watchTargetUrl = $derived(`${origin}/?mud=${encodeURIComponent(sanitizedSlug)}`);

  const markdownSnippet = $derived(
    `[![Live on MUDcast](${absoluteBadgeUrl})](${watchTargetUrl})`
  );

  const htmlSnippet = $derived(
    `<a href="${watchTargetUrl}" target="_blank" rel="noopener noreferrer"><img src="${absoluteBadgeUrl}" alt="Live on MUDcast" /></a>`
  );

  const embedSnippet = $derived(
    `<script type="module" src="${origin}/packages/player/mudcast-player.js"><` +
      `/script>\n<mudcast-player stream-id="YOUR_STREAM_ID" hub-url="${origin}" theme="dark"></mudcast-player>`
  );

  async function copySnippet(kind: "markdown" | "html" | "embed", value: string) {
    const ok = await copyText(value);
    if (ok) {
      copiedKind = kind;
      onAnnounce(`Copied ${kind} snippet to clipboard.`);
      setTimeout(() => {
        if (copiedKind === kind) copiedKind = null;
      }, 2200);
    } else {
      window.prompt(`Copy ${kind} snippet:`, value);
    }
  }
</script>

<section class="view-section" aria-labelledby="devkit-heading">
  <div class="view-header">
    <div>
      <h1 id="devkit-heading" class="view-title">Badges &amp; Dev Kit</h1>
      <p class="view-subtitle">
        Drop a live-status SVG badge into your GitHub README or website, or embed the zero-build
        <code class="mono">&lt;mudcast-player&gt;</code> Web Component.
      </p>
    </div>
    <a class="btn" href="/docs/">Read Full Docs</a>
  </div>

  <div class="devkit-grid">
    <section class="panel-card" aria-labelledby="badge-gen-heading">
      <h2 id="badge-gen-heading" class="card-heading">Dynamic Live-Status Badge Generator</h2>
      <p class="card-desc">
        Badges automatically reflect published live streams (strictly at <code class="mono">t_pub</code>) and domain verification status.
      </p>

      <div class="form-grid">
        <div class="field">
          <label class="field-label" for="badge-slug-input">MUD slug or domain</label>
          <input
            id="badge-slug-input"
            type="text"
            class="text-input mono"
            placeholder="darkpawns"
            autocomplete="off"
            spellcheck="false"
            bind:value={rawSlug}
          />
        </div>

        <div class="field">
          <label class="field-label" for="badge-label-input">
            Custom label <span class="opt">(optional, max 24 chars)</span>
          </label>
          <input
            id="badge-label-input"
            type="text"
            maxlength="24"
            class="text-input mono"
            placeholder="MUDcast"
            autocomplete="off"
            bind:value={customLabel}
          />
        </div>
      </div>

      <fieldset class="style-fieldset">
        <legend class="field-label">Badge style</legend>
        <div class="style-options">
          <label class={["radio-card", styleChoice === "flat" && "is-selected"]}>
            <input
              type="radio"
              name="badge-style"
              value="flat"
              bind:group={styleChoice}
            />
            <span class="radio-title">Flat</span>
            <span class="radio-desc">GitHub README shield</span>
          </label>
          <label class={["radio-card", styleChoice === "broadcast" && "is-selected"]}>
            <input
              type="radio"
              name="badge-style"
              value="broadcast"
              bind:group={styleChoice}
            />
            <span class="radio-title">Broadcast</span>
            <span class="radio-desc">Tally-lamp pill</span>
          </label>
        </div>
      </fieldset>

      <div class="preview-block">
        <span class="field-label">Live preview</span>
        <div class="preview-swatches">
          <div class="swatch swatch-dark">
            <span class="swatch-tag">Dark surface</span>
            <img
              src={relativeBadgePath}
              alt={`Live MUDcast badge preview for ${sanitizedSlug}`}
            />
          </div>
          <div class="swatch swatch-light">
            <span class="swatch-tag">Light surface</span>
            <img
              src={relativeBadgePath}
              alt={`Live MUDcast badge preview for ${sanitizedSlug} on light background`}
            />
          </div>
        </div>
      </div>

      <div class="snippet-block">
        <div class="snippet-head">
          <span class="field-label">Markdown (GitHub README)</span>
          <button
            type="button"
            class="btn btn-sm btn-primary"
            onclick={() => copySnippet("markdown", markdownSnippet)}
          >
            {copiedKind === "markdown" ? "Copied!" : "Copy Markdown"}
          </button>
        </div>
        <pre class="code-box mono"><code>{markdownSnippet}</code></pre>
      </div>

      <div class="snippet-block">
        <div class="snippet-head">
          <span class="field-label">HTML</span>
          <button
            type="button"
            class="btn btn-sm"
            onclick={() => copySnippet("html", htmlSnippet)}
          >
            {copiedKind === "html" ? "Copied!" : "Copy HTML"}
          </button>
        </div>
        <pre class="code-box mono"><code>{htmlSnippet}</code></pre>
      </div>
    </section>

    <aside class="panel-card" aria-labelledby="embed-heading">
      <h2 id="embed-heading" class="card-heading">Zero-Build Player Embed</h2>
      <p class="card-desc">
        Embed live ANSI streams or <code class="mono">.mcast</code> replays directly on your MUD's homepage with no bundler required.
      </p>

      <div class="snippet-block">
        <div class="snippet-head">
          <span class="field-label">HTML Snippet</span>
          <button
            type="button"
            class="btn btn-sm"
            onclick={() => copySnippet("embed", embedSnippet)}
          >
            {copiedKind === "embed" ? "Copied!" : "Copy Embed"}
          </button>
        </div>
        <pre class="code-box mono"><code>{embedSnippet}</code></pre>
      </div>

      <div class="checklist">
        <h3 class="sub-heading">Admin Quick Start</h3>
        <ol class="steps-list">
          <li>
            Publish <code class="mono">/.well-known/mudcast.json</code> with your Ed25519 public key and play URL.
          </li>
          <li>
            Verify your domain in the <strong>MUDs</strong> tab to earn the Verified MUD pill.
          </li>
          <li>
            Add your live-status badge to your README, website, or Discord info channel.
          </li>
        </ol>
      </div>
    </aside>
  </div>
</section>

<style>
  .view-section {
    display: flex;
    flex-direction: column;
    gap: 1.25rem;
  }

  .view-header {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    justify-content: space-between;
    gap: 0.75rem 1rem;
    padding-bottom: 1rem;
    border-bottom: 1px solid var(--border);
  }

  .view-title {
    margin: 0;
    font-size: 1.45rem;
    font-weight: 700;
    letter-spacing: -0.02em;
    color: var(--ink);
  }

  .view-subtitle {
    margin: 0.3rem 0 0;
    font-size: 0.9rem;
    color: var(--ink-muted);
  }

  .devkit-grid {
    display: grid;
    grid-template-columns: minmax(0, 1.45fr) minmax(0, 1fr);
    gap: 1.25rem;
    align-items: start;
  }

  .panel-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    padding: 1.25rem;
    display: flex;
    flex-direction: column;
    gap: 1.1rem;
    box-shadow: var(--shadow-sm);
  }

  .card-heading {
    margin: 0;
    font-size: 1.08rem;
    font-weight: 700;
    color: var(--ink);
  }

  .card-desc {
    margin: -0.6rem 0 0;
    font-size: 0.86rem;
    color: var(--ink-muted);
  }

  .form-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 210px), 1fr));
    gap: 0.85rem;
  }

  .field {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }

  .field-label {
    font-size: 0.82rem;
    font-weight: 600;
    color: var(--ink);
  }

  .opt {
    font-weight: 400;
    color: var(--ink-muted);
  }

  .text-input {
    width: 100%;
    min-block-size: 38px;
    padding: 0.45rem 0.75rem;
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-sm);
    background: var(--bg);
    color: var(--ink);
    font-size: 0.86rem;
  }

  .style-fieldset {
    border: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }

  .style-options {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.75rem;
  }

  .radio-card {
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
    min-block-size: 44px;
    justify-content: center;
    padding: 0.7rem 0.85rem;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--bg);
    cursor: pointer;
    position: relative;
  }

  .radio-card input {
    position: absolute;
    opacity: 0;
    pointer-events: none;
  }

  .radio-card.is-selected {
    border-color: var(--accent);
    background: var(--surface-elevated);
  }

  .radio-card:has(input:focus-visible) {
    outline: 3px solid var(--accent);
    outline-offset: 2px;
  }

  .radio-title {
    font-size: 0.88rem;
    font-weight: 600;
    color: var(--ink);
  }

  .radio-desc {
    font-size: 0.78rem;
    color: var(--ink-muted);
  }

  .preview-block {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }

  .preview-swatches {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 210px), 1fr));
    gap: 0.75rem;
  }

  .swatch {
    padding: 0.9rem;
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 0.5rem;
  }

  .swatch-dark {
    background: #0f172a;
    color: #94a3b8;
  }

  .swatch-light {
    background: #ffffff;
    color: #475569;
  }

  .swatch-tag {
    font-size: 0.72rem;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.05em;
  }

  .swatch img {
    display: block;
    max-width: 100%;
    height: auto;
  }

  .snippet-block {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }

  .snippet-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }

  .code-box {
    margin: 0;
    padding: 0.75rem 0.85rem;
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
    background: var(--terminal-bg);
    color: #e2e8f0;
    font-size: 0.78rem;
    line-height: 1.45;
    overflow-x: auto;
    white-space: pre-wrap;
    word-break: break-all;
  }

  .checklist {
    padding-top: 0.5rem;
    border-top: 1px solid var(--border);
  }

  .sub-heading {
    margin: 0 0 0.5rem;
    font-size: 0.92rem;
    font-weight: 700;
    color: var(--ink);
  }

  .steps-list {
    margin: 0;
    padding-inline-start: 1.25rem;
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    font-size: 0.85rem;
    color: var(--ink-muted);
  }

  @media (max-width: 960px) {
    .devkit-grid {
      grid-template-columns: 1fr;
    }
  }

  @media (pointer: coarse) {
    .text-input {
      min-block-size: 44px;
    }
  }
</style>
