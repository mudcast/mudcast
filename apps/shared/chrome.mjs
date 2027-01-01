// Single source of truth for the MUDcast global navigation and footer.
// Used by the Svelte app, Astro/Starlight docs, web/pair.html (synced by
// scripts/stage-site.mjs) and the generated /downloads/ page. Zero
// dependencies; every string here is trusted, static markup.
// `data-mc-global` marks site-root links so docs staging never moves them
// under /docs/.

export const REPO_URL = 'https://github.com/mudcast/mudcast';
export const CONTRIBUTE_URL = `${REPO_URL}/contribute`;

export const PRIMARY_NAV = /** @type {const} */ ([
  { id: 'live', label: 'Watch', href: '/' },
  { id: 'clips', label: 'Clips', href: '/?view=clips' },
  { id: 'muds', label: 'MUDs', href: '/?view=muds' },
  { id: 'docs', label: 'Docs', href: '/docs/' },
]);

export const CONTRIBUTE_LINK = { id: 'contribute', label: 'Contribute', href: CONTRIBUTE_URL };

export const FOOTER_GROUPS = [
  {
    title: 'Watch and stream',
    links: [
      { label: 'Live streams', href: '/' },
      { label: 'Clips', href: '/?view=clips' },
      { label: 'MUD directory', href: '/?view=muds' },
      { label: 'Pair a client', href: '/pair' },
      { label: 'Downloads', href: '/downloads/' },
    ],
  },
  {
    title: 'Documentation',
    links: [
      { label: 'Dev Kit', href: '/?view=devkit' },
      { label: 'Go live guide', href: '/docs/guides/go-live/' },
      { label: 'Self-hosting', href: '/docs/guides/self-hosting/' },
      { label: 'Protocol', href: '/docs/reference/protocol/' },
      { label: 'Accessibility', href: '/docs/reference/accessibility/' },
    ],
  },
  {
    title: 'Community',
    links: [
      { label: 'Community', href: '/docs/community/' },
      { label: 'Contribute on GitHub', href: CONTRIBUTE_URL },
      { label: 'Source code', href: REPO_URL },
      { label: 'Report an issue', href: `${REPO_URL}/issues` },
      { label: 'Privacy', href: '/docs/privacy/' },
      { label: 'Terms', href: '/docs/terms/' },
    ],
  },
];

// The favicon uses the two prompt characters without the intervening name.
export const PIXEL_MARK = 'M0 0H2V1H3V2H4V3H5V4H4V5H3V6H2V7H0V6H1V5H2V4H3V3H2V2H1V1H0Z';
const cursor = 'M0 0h5v1.5H0Z';
// Jersey 10, The Soft Type Project Authors (SIL OFL 1.1). Outlined at weight 400.
const word = 'M54.4 19.0H51.8V16.4H49.2V32.0H44.0V6.0H49.2V8.6H51.8V11.2H54.4V13.8H57.0V11.2H59.6V8.6H62.2V6.0H67.4V32.0H62.2V16.4H59.6V19.0H57.0V21.6H54.4ZM80.4 24.2H83.0V6.0H88.2V29.4H85.6V32.0H72.6V29.4H70.0V6.0H75.2V24.2H77.8V26.8H80.4ZM90.8 6.0H106.4V8.6H109.0V29.4H106.4V32.0H90.8ZM101.2 24.2H103.8V13.8H101.2V11.2H96.0V26.8H101.2ZM124.6 24.2H129.8V29.4H127.2V32.0H114.2V29.4H111.6V13.8H114.2V11.2H127.2V13.8H129.8V19.0H124.6V16.4H116.8V26.8H124.6ZM135.0 29.4H132.4V21.6H135.0V19.0H145.4V16.4H132.4V13.8H135.0V11.2H148.0V13.8H150.6V32.0H145.4V29.4H142.8V32.0H135.0ZM137.6 26.8H145.4V24.2H137.6ZM155.8 29.4H153.2V26.8H163.6V24.2H155.8V21.6H153.2V13.8H155.8V11.2H166.2V13.8H168.8V16.4H158.4V19.0H166.2V21.6H168.8V29.4H166.2V32.0H155.8ZM171.4 13.8H174.0V8.6H176.6V6.0H179.2V13.8H184.4V19.0H179.2V26.8H184.4V32.0H176.6V29.4H174.0V19.0H171.4Z';
export const BRAND_SVG =
  `<svg class="mc-brand-icon" width="174" height="32" viewBox="0 0 189 35" aria-hidden="true" shape-rendering="crispEdges">` +
  `<path fill="var(--mc-pixel, #509eff)" transform="translate(0 6) scale(3.25)" d="${PIXEL_MARK}"/>` +
  `<path fill="var(--mc-word, #ffc461)" transform="translate(-18 -1.5)" d="${word}"/>` +
  `<path fill="var(--mc-pixel, #509eff)" transform="translate(172 25.625) scale(3.25)" d="${cursor}"/></svg>`;

/** @param {{ id?: string, label: string, href: string }} item @param {string} [current] */
function anchor(item, current) {
  const local = item.href.startsWith('/') ? ' data-mc-global' : '';
  const here = item.id && item.id === current ? ' aria-current="page"' : '';
  return `<a href="${item.href}"${local}${here}>${item.label}</a>`;
}

/** @param {string} [current] */
function navList(current) {
  const items = PRIMARY_NAV;
  return `<ul>${items.map((i) => `<li>${anchor(i, current)}</li>`).join('')}</ul>`;
}

/**
 * Navigation strip for pages that already own a brand row (Starlight). Narrow
 * screens get a native disclosure so the fixed docs header stays short.
 * @param {{ current?: string }} [options]
 */
export function renderNavStrip({ current } = {}) {
  return (
    `<div class="mc-chrome mc-strip"><nav class="mc-nav mc-nav-wide" aria-label="MUDcast site">${navList(current)}</nav>` +
    `<details class="mc-nav-menu"><summary>Menu</summary>` +
    `<nav class="mc-nav" aria-label="MUDcast site">${navList(current)}</nav></details></div>`
  );
}

/**
 * Full header for static pages. `tools` is trusted page-specific markup.
 * @param {{ current?: string, tools?: string }} [options]
 */
export function renderHeader({ current, tools = '' } = {}) {
  return (
    `<header class="mc-chrome mc-header"><div class="mc-header-inner">` +
    `<a class="mc-brand" href="/" data-mc-global aria-label="MUDcast home">${BRAND_SVG}</a>` +
    renderNavStrip({ current }) +
    (tools ? `<div class="mc-tools">${tools}</div>` : '') +
    (current === 'pair' ? '' : '<a class="mc-go" href="/pair" data-mc-global>Go live</a>') +
    `</div></header>`
  );
}

export function renderFooter() {
  const groups = FOOTER_GROUPS.map(
    (g) =>
      `<nav aria-label="${g.title}"><h2>${g.title}</h2><ul>${g.links.map((l) => `<li>${anchor(l)}</li>`).join('')}</ul></nav>`,
  ).join('');
  return (
    `<footer class="mc-chrome mc-footer"><div class="mc-footer-inner">` +
    `<div class="mc-invite"><p class="mc-invite-title">Help build MUDcast</p>` +
    `<p>MUDcast is open source and you can host it yourself. Code, docs, bug reports and accessibility testing are all welcome.</p>` +
    `<p>${anchor({ label: 'Contribute on GitHub', href: CONTRIBUTE_URL })} ${anchor({ label: 'Join the community', href: '/docs/community/' })}</p></div>` +
    `<div class="mc-footer-groups">${groups}</div></div></footer>`
  );
}

// Self-contained for file-based previews and hubs with no static asset server.
export const FAVICON = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" shape-rendering="crispEdges"><rect width="16" height="16" rx="2" fill="#090e13"/><path fill="#509eff" transform="translate(2 4)" d="${PIXEL_MARK}"/><path fill="#ffc461" transform="translate(8 9.5)" d="${cursor}"/></svg>`;
export const FAVICON_URL = 'data:image/svg+xml,' + encodeURIComponent(FAVICON);
