import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

// Served by the hub as part of the single static site: https://mudcast.org/docs/
// `base` is fixed here (not on the CLI) so every output URL is /docs/-prefixed.
// Raw root-relative links in markdown are rewritten by scripts/stage-site.mjs.
export default defineConfig({
  site: 'https://mudcast.org',
  base: '/docs/',
  vite: { server: { fs: { allow: ['.', '../shared'] } } },
  integrations: [
    starlight({
      title: 'MUDcast Docs',
      description:
        'Open live-streaming protocol, zero-build player, CLI proxy, and MUD Admin Dev Kit for text-based MUDs.',
      favicon: '/favicon.svg',
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/mudcast/mudcast',
        },
      ],
      customCss: ['../shared/chrome.css', './src/styles/custom.css'],
      // Global MUDcast navigation and footer around Starlight's own chrome.
      components: {
        Header: './src/components/Header.astro',
        ThemeProvider: './src/components/ThemeProvider.astro',
        ThemeSelect: './src/components/ThemeSelect.astro',
        PageFrame: './src/components/PageFrame.astro',
        Search: './src/components/Search.astro',
        SiteTitle: './src/components/SiteTitle.astro',
      },
      head: [
        {
          tag: 'meta',
          attrs: {
            name: 'theme-color',
            content: '#090e13',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'alternate',
            type: 'text/plain',
            href: '/llms.txt',
            title: 'LLM-readable MUDcast documentation summary',
          },
        },
      ],
      sidebar: [
        {
          label: 'Start Here',
          items: [
            { label: 'Overview', slug: 'index' },
            { label: 'Set Up Without Go', slug: 'guides/setup' },
            { label: 'Go Live', slug: 'guides/go-live' },
          ],
        },
        {
          label: 'Developers',
          items: [
            { label: 'Build a Custom Client', slug: 'guides/custom-client' },
            { label: 'Build a Web Bridge', slug: 'guides/web-bridge' },
          ],
        },
        {
          label: 'MUD Admin Dev Kit',
          items: [
            { label: 'Get Listed & Badges', slug: 'guides/mud-admins' },
            { label: 'Dynamic Badges & Embeds', slug: 'dev-kit/badges' },
            { label: 'Advanced: Native Server SDK', slug: 'guides/native-server' },
            { label: 'Self-Hosting Guide', slug: 'guides/self-hosting' },
          ],
        },
        {
          label: 'Community and policies',
          items: [
            { label: 'Get involved', slug: 'community' },
            { label: 'Privacy', slug: 'privacy' },
            { label: 'Terms', slug: 'terms' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { label: 'MCSP v0.2 Protocol & .mcast', slug: 'reference/protocol' },
            { label: 'Accessibility Contract', slug: 'reference/accessibility' },
            { label: 'Engine Compatibility Matrix', slug: 'reference/compatibility' },
          ],
        },
      ],
    }),
  ],
});
