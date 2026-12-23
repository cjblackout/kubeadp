import React from 'react';
import { EditorView } from '@codemirror/view';
import { describe, expect, it, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import PodSpecEditor from '../PodSpecEditor';
import AgentForm from '../../AgentForm';
import type { AgentPodSpec } from '../types';
import { ToastProvider } from '../../../contexts/ToastContext';
import { NamespaceProvider } from '../../../contexts/NamespaceContext';
import api, { type Agent } from '../../../api/client';

function buildFullPodSpec(): AgentPodSpec {
  return {
    labels: {
      'network-policy': 'agent-restricted',
      app: 'worker',
    },
    annotations: {
      'checksum/config': 'abc123',
    },
    runtimeClassName: 'gvisor',
    resources: {
      requests: {
        cpu: '500m',
        memory: '512Mi',
        'nvidia.com/gpu': '1',
      },
      limits: {
        cpu: '2',
        memory: '4Gi',
        'nvidia.com/gpu': '1',
      },
    },
    scheduling: {
      nodeSelector: {
        'kubernetes.io/os': 'linux',
      },
      tolerations: [
        {
          key: 'dedicated',
          operator: 'Equal',
          value: 'ai-workload',
          effect: 'NoSchedule',
        },
        {
          key: 'node.kubernetes.io/unschedulable',
          operator: 'Exists',
          effect: 'NoExecute',
          tolerationSeconds: 300,
        },
      ],
      affinity: {
        nodeAffinity: {
          requiredDuringSchedulingIgnoredDuringExecution: {
            nodeSelectorTerms: [
              {
                matchExpressions: [
                  {
                    key: 'topology.kubernetes.io/zone',
                    operator: 'In',
                    values: ['eu-central-1a'],
                  },
                ],
              },
            ],
          },
        },
      },
    },
    podSecurityContext: {
      runAsUser: 1000,
      runAsGroup: 1000,
      fsGroup: 1000,
      fsGroupChangePolicy: 'OnRootMismatch',
      runAsNonRoot: true,
      supplementalGroups: [2000, 3000],
      seccompProfile: {
        type: 'RuntimeDefault',
      },
      sysctls: [{ name: 'net.core.somaxconn', value: '1024' }],
    },
    securityContext: {
      runAsUser: 1000,
      runAsGroup: 1000,
      runAsNonRoot: true,
      allowPrivilegeEscalation: false,
      readOnlyRootFilesystem: true,
      capabilities: {
        drop: ['ALL'],
        add: ['NET_BIND_SERVICE'],
      },
      seccompProfile: {
        type: 'RuntimeDefault',
      },
      procMount: 'Default',
    },
    lifecycle: {
      postStart: {
        exec: {
          command: ['/bin/sh', '-c', 'echo ready'],
        },
      },
      preStop: {
        sleep: {
          seconds: 5,
        },
      },
    },
    extraVolumes: [
      { name: 'vol-secret', secret: { secretName: 'github-token', defaultMode: 420, optional: true } },
      { name: 'vol-cm', configMap: { name: 'agent-config', optional: false } },
      { name: 'vol-empty', emptyDir: { medium: 'Memory', sizeLimit: '1Gi' } },
      { name: 'vol-pvc', persistentVolumeClaim: { claimName: 'shared-skills-pvc', readOnly: true } },
      { name: 'vol-host', hostPath: { path: '/var/run/docker.sock', type: 'Socket' } },
      { name: 'vol-nfs', nfs: { server: 'nfs.example.com', path: '/exports/skills', readOnly: true } },
      {
        name: 'vol-csi',
        csi: {
          driver: 'csi.example.com',
          fsType: 'ext4',
          readOnly: true,
          nodePublishSecretRef: { name: 'csi-secret' },
          volumeAttributes: { pool: 'fast' },
        },
      },
      {
        name: 'vol-projected',
        projected: {
          defaultMode: 420,
          sources: [{ configMap: { name: 'agent-config' } }],
        },
      },
      {
        name: 'vol-downward',
        downwardAPI: {
          items: [{ path: 'labels', fieldRef: { fieldPath: 'metadata.labels' } }],
        },
      },
    ],
    extraVolumeMounts: [
      {
        name: 'vol-nfs',
        mountPath: '/workspace/.opencode/skills',
        readOnly: true,
        subPath: 'common',
        mountPropagation: 'None',
        recursiveReadOnly: 'Disabled',
      },
    ],
    extraEnv: [
      { name: 'PLAIN_VAR', value: 'hello' },
      { name: 'SECRET_VAR', valueFrom: { secretKeyRef: { name: 'github-token', key: 'token', optional: true } } },
      { name: 'CM_VAR', valueFrom: { configMapKeyRef: { name: 'agent-config', key: 'mode' } } },
      { name: 'POD_NAME', valueFrom: { fieldRef: { fieldPath: 'metadata.name' } } },
      {
        name: 'MEM_LIMIT',
        valueFrom: { resourceFieldRef: { resource: 'limits.memory', divisor: '1Mi' } },
      },
    ],
    systemContainers: {
      openCodeInit: { extraEnv: [{ name: 'DEBUG', value: '1' }] },
      contextInit: { extraEnv: [{ name: 'HOME', value: '/tmp' }] },
      gitInit: {
        extraEnv: [{ name: 'HOME', value: '/tmp' }],
        extraVolumeMounts: [{ name: 'vol-cm', mountPath: '/etc/ssl/corp', readOnly: true }],
      },
      repoSync: { extraEnv: [{ name: 'HOME', value: '/tmp' }] },
      pluginInit: { extraEnv: [{ name: 'NPM_CONFIG_CACHE', value: '/tmp/npm' }] },
    },
    futureUnknownPodField: { nested: [1, 2, 3] },
  };
}

function renderWithProviders(ui: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
    },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <NamespaceProvider>
          <ToastProvider>{ui}</ToastProvider>
        </NamespaceProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('PodSpecEditor', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'listReferences').mockResolvedValue({ kind: 'secrets', items: ['github-token'] });
    vi.spyOn(api, 'getSchema').mockResolvedValue({ kind: 'Agent', version: 'v1alpha1' });
  });

  it('starts collapsed and displays one-line summaries when fields are set', () => {
    const spec = buildFullPodSpec();
    renderWithProviders(
      <PodSpecEditor value={spec} onChange={() => {}} namespace="default" schemaKind="Agent" />,
    );

    expect(screen.getByText('Req 500m / 512Mi, Lim 2 / 4Gi, 2 extended')).toBeInTheDocument();
    expect(screen.getByText('5 variables')).toBeInTheDocument();
    expect(screen.getByText('9 volumes, 1 mount')).toBeInTheDocument();
    expect(screen.getByText('gvisor, 1 selector, 2 tolerations, Affinity')).toBeInTheDocument();

    const resourcesButton = screen.getByRole('button', { name: /Resources/i });
    expect(resourcesButton).toHaveAttribute('aria-expanded', 'false');

    const advancedButton = screen.getByRole('button', { name: /Advanced Pod Settings/i });
    expect(advancedButton).toHaveAttribute('aria-expanded', 'false');

    fireEvent.click(advancedButton);
    expect(advancedButton).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Pod and Container context')).toBeInTheDocument();
    expect(screen.getByText('Post Start, Pre Stop')).toBeInTheDocument();
    expect(screen.getByText('2 labels, 1 annotation')).toBeInTheDocument();
    expect(screen.getByText('5 containers overridden')).toBeInTheDocument();
  });

  it('round-trips a full podSpec through AgentForm edit without losing any field', async () => {
    const fullPodSpec = buildFullPodSpec();
    const agent: Agent = {
      name: 'full-agent',
      namespace: 'default',
      role: 'worker',
      teamRef: { name: 'default' },
      projects: [{ name: 'default' }],
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-12-01T00:00:00Z',
      generation: 7,
      spec: {
        role: 'worker',
        teamRef: { name: 'default' },
        workspaceDir: '/workspace',
        profile: 'before',
        podSpec: fullPodSpec,
      },
    };

    const updateSpy = vi.spyOn(api, 'patchAgent').mockResolvedValue(agent);
    vi.spyOn(api, 'listTeams').mockResolvedValue({
      teams: [{ group: 'default', namespace: 'default', memberCount: 1, agents: ['full-agent'] }],
    } as never);
    vi.spyOn(api, 'listProjects').mockResolvedValue({
      projects: [{ name: 'default', namespace: 'default' }],
    } as never);
    vi.spyOn(api, 'listAgentTemplates').mockResolvedValue({ templates: [] } as never);
    vi.spyOn(api, 'getNamespaces').mockResolvedValue({ namespaces: ['default'] } as never);

    renderWithProviders(
      <AgentForm
        mode="edit"
        initial={agent}
        onSuccess={() => {}}
        onCancel={() => {}}
      />,
    );

    fireEvent.change(screen.getByDisplayValue('before'), { target: { value: 'after' } });

    const form = screen.getByRole('button', { name: /Save Changes/i }).closest('form');
    expect(form).not.toBeNull();
    fireEvent.submit(form!);

    await waitFor(() => {
      expect(updateSpy).toHaveBeenCalledTimes(1);
    });

    expect(updateSpy).toHaveBeenCalledWith('default', 'full-agent', {
      generation: 7,
      spec: { profile: 'after' },
    });
  });

  it('refuses to save invalid YAML and keeps it when the section is closed', async () => {
    vi.spyOn(api, 'getSchema').mockResolvedValue({ kind: 'Agent' } as never);
    const patchSpy = vi.spyOn(api, 'patchAgent');
    const agent = {
      name: 'a',
      namespace: 'default',
      spec: { role: 'worker', workspaceDir: '/workspace', podSpec: { lifecycle: { preStop: { sleep: { seconds: 5 } } } } },
    } as unknown as Agent;
    renderWithProviders(
      <AgentForm mode="edit" initial={agent} onSuccess={() => {}} onCancel={() => {}} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));
    fireEvent.click(screen.getByRole('button', { name: /Advanced Pod Settings/i }));
    const lifecycle = screen.getByRole('button', { name: /^Lifecycle/i });
    fireEvent.click(lifecycle);

    const field = screen.getByTestId('structured-field-podSpec-lifecycle-preStop');
    const editor = EditorView.findFromDOM(field.querySelector('.cm-editor') as HTMLElement)!;
    editor.dispatch({ changes: { from: 0, to: editor.state.doc.length, insert: 'sleep: [unterminated' } });
    await waitFor(() => expect(field.querySelector('[role=alert]')).not.toBeNull());
    fireEvent.click(lifecycle);
    fireEvent.submit(screen.getByRole('button', { name: /Save Changes/i }).closest('form')!);

    await waitFor(() =>
      expect(screen.getAllByText('Fix or clear the invalid YAML in: Pre Stop Hook.').length).toBeGreaterThan(0),
    );
    expect(patchSpy).not.toHaveBeenCalled();
    expect(editor.state.doc.toString()).toBe('sleep: [unterminated');
  });
});
