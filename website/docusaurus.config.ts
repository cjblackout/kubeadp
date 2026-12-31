import {themes as prismThemes} from 'prism-react-renderer';
import type {Config} from '@docusaurus/types';
import type * as Preset from '@docusaurus/preset-classic';

const config: Config = {
  title: 'kubeadp',
  tagline: 'Kubernetes-native Agent Platform for Teams and Enterprise',
  favicon: 'img/logo-s.png',

  future: {
    v4: true,
  },

  url: 'https://cjblackout.github.io',
  baseUrl: '/kubeadp/',

  organizationName: 'cjblackout',
  projectName: 'kubeadp',

  onBrokenLinks: 'throw',
  onBrokenAnchors: 'throw',

  markdown: {
    hooks: {
      onBrokenMarkdownLinks: 'throw',
    },
    mermaid: true,
  },

  themes: ['@docusaurus/theme-mermaid'],

  i18n: {
    defaultLocale: 'en',
    locales: ['en'],
  },

  presets: [
    [
      'classic',
      {
        docs: {
          sidebarPath: './sidebars.ts',
          editUrl:
            'https://github.com/cjblackout/kubeadp/tree/main/website/',
        },
        blog: {
          showReadingTime: true,
          feedOptions: {
            type: ['rss', 'atom'],
            xslt: true,
          },
          editUrl:
            'https://github.com/cjblackout/kubeadp/tree/main/website/',
          onInlineTags: 'warn',
          onInlineAuthors: 'warn',
          onUntruncatedBlogPosts: 'warn',
        },
        theme: {
          customCss: './src/css/custom.css',
        },
      } satisfies Preset.Options,
    ],
  ],

  themeConfig: {
    image: 'img/logo.png',
    colorMode: {
      respectPrefersColorScheme: true,
    },
    navbar: {
      title: 'kubeadp',
      logo: {
        alt: 'kubeadp Logo',
        src: 'img/logo-s.png',
      },
      items: [
        {
          type: 'docSidebar',
          sidebarId: 'docsSidebar',
          position: 'left',
          label: 'Docs',
        },
        {to: '/docs/reference/resources/agent', label: 'Reference', position: 'left'},
        {to: '/docs/recipes/docker-in-docker', label: 'Recipes', position: 'left'},
        {to: '/blog', label: 'Blog', position: 'left'},
        {
          href: 'https://github.com/cjblackout/kubeadp',
          label: 'GitHub',
          position: 'right',
        },
      ],
    },
    footer: {
      style: 'dark',
      links: [
        {
          title: 'Documentation',
          items: [
            {
              label: 'Quick start',
              to: '/docs/quick-start',
            },
            {
              label: 'User guide',
              to: '/docs/user-guide/dashboard',
            },
            {
              label: 'Operator guide',
              to: '/docs/operator-guide/plan',
            },
            {
              label: 'Architecture',
              to: '/docs/concepts/architecture',
            },
            {
              label: 'Reference',
              to: '/docs/reference/resources/agent',
            },
          ],
        },
        {
          title: 'Community',
          items: [
            {
              label: 'GitHub Discussions',
              href: 'https://github.com/cjblackout/kubeadp/discussions',
            },
            {
              label: 'GitHub Issues',
              href: 'https://github.com/cjblackout/kubeadp/issues',
            },
          ],
        },
        {
          title: 'More',
          items: [
            {
              label: 'Blog',
              to: '/blog',
            },
            {
              label: 'GitHub',
              href: 'https://github.com/cjblackout/kubeadp',
            },
          ],
        },
      ],
      copyright: `Copyright © ${new Date().getFullYear()} kubeadp Contributors. MIT License.`,
    },
    prism: {
      theme: prismThemes.github,
      darkTheme: prismThemes.dracula,
      additionalLanguages: ['bash', 'yaml', 'json', 'go', 'docker'],
    },
  } satisfies Preset.ThemeConfig,
};

export default config;
