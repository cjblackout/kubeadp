// Copyright Contributors to the kubeadp project

import type {SidebarsConfig} from '@docusaurus/plugin-content-docs';

const sidebars: SidebarsConfig = {
  docsSidebar: [
    {
      type: 'category',
      label: 'Start',
      collapsed: false,
      items: ['overview', 'concepts/index', 'quick-start'],
    },
    {
      type: 'category',
      label: 'User Guide',
      collapsed: false,
      items: [
        'user-guide/dashboard',
        {
          type: 'category',
          label: 'Jobs',
          items: [
            'user-guide/jobs',
            'user-guide/follow-a-job',
            'user-guide/job-actions',
            'user-guide/results',
            'user-guide/cron-jobs',
          ],
        },
        {
          type: 'category',
          label: 'Sessions',
          items: ['user-guide/sessions', 'user-guide/share-links', 'user-guide/messaging'],
        },
        {
          type: 'category',
          label: 'Input for Runs',
          items: ['user-guide/contexts-and-instructions', 'user-guide/skills-mcp-credentials'],
        },
        'user-guide/command-line',
        'user-guide/problems',
      ],
    },
    {
      type: 'category',
      label: 'Operator Guide',
      collapsed: false,
      items: [
        {
          type: 'category',
          label: 'Install and Secure',
          items: [
            'operator-guide/plan',
            'operator-guide/install',
            'operator-guide/sign-in',
            'operator-guide/permissions',
            'operator-guide/network',
          ],
        },
        {
          type: 'category',
          label: 'Set Up Agents',
          items: [
            'operator-guide/projects-and-teams',
            'operator-guide/private-repositories',
            'operator-guide/agents',
            'operator-guide/engines-and-models',
            'operator-guide/templates-and-defaults',
            'operator-guide/storage-and-cleanup',
            'operator-guide/capacity-and-quota',
            'operator-guide/compaction',
            'operator-guide/memory',
          ],
        },
        {
          type: 'category',
          label: 'Control Access',
          items: [
            'operator-guide/sandbox-and-pod-security',
            'operator-guide/run-access',
            'operator-guide/messaging-policies',
          ],
        },
        {
          type: 'category',
          label: 'Operate',
          items: [
            'operator-guide/day-two-checklist',
            'operator-guide/monitoring',
            'operator-guide/troubleshooting',
            'operator-guide/backup-and-restore',
          ],
        },
        {
          type: 'category',
          label: 'Upgrade',
          items: [
            'operator-guide/upgrade',
            'operator-guide/upgrade-2026.12.2',
            'operator-guide/upgrade-2026.12.2-changes',
            'operator-guide/upgrade-2026.12.1',
          ],
        },
      ],
    },
    {
      type: 'category',
      label: 'Recipes',
      items: [
        'recipes/own-model-server',
        'recipes/gitops-argo-cd',
        'recipes/docker-in-docker',
        'recipes/editor-in-browser',
        'recipes/plugins',
      ],
    },
    {
      type: 'category',
      label: 'How It Works',
      items: [
        'concepts/architecture',
        'concepts/job-lifecycle',
        'concepts/workspace-layout',
        'concepts/security-model',
      ],
    },
    {
      type: 'category',
      label: 'Reference',
      items: [
        {
          type: 'category',
          label: 'Resources',
          items: [
            'reference/resources/job',
            'reference/resources/cronjob',
            'reference/resources/agentsession',
            'reference/resources/agent',
            'reference/resources/agenttemplate',
            'reference/resources/project',
            'reference/resources/team',
            'reference/resources/a2apolicy',
            'reference/resources/kubeadpconfig',
          ],
        },
        'reference/conditions-and-reasons',
        'reference/labels-and-annotations',
        'reference/command-line',
        'reference/helm-values',
        'reference/rest-api',
        'reference/metrics',
      ],
    },
    {
      type: 'category',
      label: 'Releases',
      items: ['roadmap', 'releases/releasing'],
    },
  ],
};

export default sidebars;
