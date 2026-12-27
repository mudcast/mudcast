import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

// Served by the hub as part of the single static site: https://mudcast.org/docs/
// `base` is fixed here (not on the CLI) so every output URL is /docs/-prefixed.
// Raw root-relative links in markdown are rewritten by scripts/stage-site.mjs.
export default defineConfig({
  site: 'https://mudcast.org',
  base: '/docs/',
  integrations: [
    starlight({
      title: 'MUDcast Docs',
      description:
        'Open live-streaming protocol, zero-build player, CLI proxy, and MUD Admin Dev Kit for text-based MUDs.',
      logo: {
        dark: './src/assets/logo-dark.svg',
        light: './src/assets/logo-light.svg',
        alt: 'MUDcast terminal prompt logo',
      },
      favicon: '/favicon.svg',
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/mudcast/mudcast',
        },
      ],
      customCss: ['./src/styles/custom.css'],
      head: [
        {
          tag: 'meta',
          attrs: {
            name: 'theme-color',
            content: '#0f172a',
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
            { label: 'Go Live in Under 10 Minutes', slug: 'guides/go-live' },
          ],
        },
        {
          label: 'MUD Admin Dev Kit',
          items: [
            { label: 'Get Listed & Badges (60s)', slug: 'guides/mud-admins' },
            { label: 'Dynamic Badges & Embeds', slug: 'dev-kit/badges' },
            { label: 'Advanced: Native Server SDK', slug: 'guides/native-server' },
            { label: 'Self-Hosting Guide', slug: 'guides/self-hosting' },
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
