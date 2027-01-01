import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import AgentForm from '../AgentForm';
import SessionForm from '../SessionForm';
import { ToastProvider } from '../../contexts/ToastContext';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import api, { Agent, AgentSession, AgentSessionRawSpec } from '../../api/client';
import { openAdvanced, openSection } from '../../test/forms';

// One shared mock drives both forms. The AgentForm imports the default `api`
// and the SessionForm imports the named `api`, so both must point at the same
// object. This is the pre-flight render contract: it must pass unchanged after
// the forms move onto the one shared form engine.
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  const mockApi = {
    ...actual.api,
    listProjects: vi.fn().mockResolvedValue({
      projects: [
        { name: 'web-app', namespace: 'default', repos: [] },
        { name: 'web' },
      ],
      total: 2,
    }),
    listTeams: vi.fn().mockResolvedValue({ teams: [{ group: 'default' }], total: 1 }),
    listAgentTemplates: vi.fn().mockResolvedValue({ templates: [], total: 0 }),
    getAgentTemplate: vi.fn().mockResolvedValue(null),
    listStorageClasses: vi.fn().mockResolvedValue({
      items: [{ name: 'standard', provisioner: 'rancher.io/local-path', default: true }],
    }),
    createAgent: vi.fn(),
    patchAgent: vi.fn(),
    listAllAgents: vi.fn().mockResolvedValue({
      agents: [{ name: 'orch-1', namespace: 'default', hosts: ['sessions'], engine: 'claude-code' }],
      total: 1,
    }),
    getAgent: vi.fn().mockResolvedValue({
      name: 'orch-1',
      namespace: 'default',
      hosts: ['sessions'],
      engine: 'claude-code',
      projects: [{ name: 'web-app' }],
    }),
    getAgentWorkerModels: vi.fn().mockResolvedValue([{ id: 'sonnet' }]),
    listAgentSessions: vi.fn().mockResolvedValue({ sessions: [], total: 0 }),
    getAccessRoles: vi.fn().mockResolvedValue({ roles: [], operatorGrantAny: false }),
    createAgentSession: vi.fn(),
    patchAgentSession: vi.fn(),
  };
  return { ...actual, api: mockApi, default: mockApi };
});

const ENGINES = ['opencode', 'claude-code', 'antigravity'] as const;
type Engine = (typeof ENGINES)[number];

function fullAgent(engine: Engine): Agent {
  return {
    name: 'worker-1',
    namespace: 'default',
    hosts: ['jobs', 'sessions'],
    spec: {
      hosts: ['jobs', 'sessions'],
      engine,
      workspaceDir: '/workspace',
      teamRef: { name: 'default' },
      projects: [{ name: 'web' }],
      profile: 'web reviewer',
    } as Agent['spec'],
    credentialsCount: 0,
    pluginsCount: 0,
    createdAt: '2026-12-01T00:00:00Z',
  };
}

const STORED_RAW_SPEC: AgentSessionRawSpec = {
  agentRef: { name: 'orch-1' },
  project: 'web-app',
  model: 'sonnet',
  sandbox: true,
  remoteName: 'remote-a',
  sessionId: 'sess-1',
  grants: { roPaths: ['/ro'], rwPaths: ['/rw'], env: ['FOO=bar'] },
  hindsight: { enabled: true, tag: 'v1', autoRetain: true, turnSync: true },
  readinessPollSecs: 2,
  hangTimeoutSecs: 60,
  killGraceSecs: 5,
  maxCrashes: 3,
  crashWindowSecs: 300,
  failedCooldownSecs: 60,
  suspended: false,
};

const SAMPLE_SESSION: AgentSession = {
  name: 'my-session',
  namespace: 'default',
  agentName: 'orch-1',
  engine: 'claude-code',
  phase: 'Running',
  paused: false,
  controlled: true,
  createdAt: '2026-12-01T00:00:00Z',
  generation: 4,
  rawSpec: STORED_RAW_SPEC,
};

function renderProviders(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <NamespaceProvider>
          <ToastProvider>{ui}</ToastProvider>
        </NamespaceProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function controlKind(id: string): string {
  const el = document.getElementById(id);
  if (!el) return 'missing';
  const tag = el.tagName.toLowerCase();
  if (tag === 'textarea') return 'textarea';
  if (tag === 'input') {
    const t = (el.getAttribute('type') || 'text').toLowerCase();
    if (t === 'checkbox') return 'checkbox';
    if (t === 'number') return 'number';
    return 'text';
  }
  if (el.getAttribute('aria-haspopup') === 'listbox') return 'select';
  return tag;
}

/**
 * Asserts that each pinned [id, label, kind] is present with that label and
 * control kind, and that the labels keep their relative DOM order.
 */
function assertPinned(pins: Array<[string, string, string]>) {
  const all = Array.from(document.querySelectorAll('label[for]')).map((l) =>
    l.textContent!.trim().replace(/\s\*$/, ''),
  );
  let prev = -1;
  for (const [id, label, kind] of pins) {
    const lab = document.querySelector(`label[for="${id}"]`);
    expect(lab, `label[for=${id}]`).toBeTruthy();
    expect(lab!.textContent!.trim().replace(/\s\*$/, '')).toBe(label);
    expect(controlKind(id), `kind of ${id}`).toBe(kind);
    const pos = all.indexOf(label);
    expect(pos).toBeGreaterThan(prev);
    prev = pos;
  }
}

// Identity + engine fields of the Agent form, in DOM label order.
const AGENT_PINS: Array<[string, string, string]> = [
  ['agent-name', 'Name', 'text'],
  ['agent-namespace', 'Namespace', 'select'],
  ['agent-projects', 'Projects', 'select'],
  ['agent-team', 'Team', 'select'],
  ['agent-profile', 'Purpose', 'text'],
  ['agent-template', 'Template', 'select'],
  ['agent-engine', 'Engine', 'select'],
];

// Session section fields of the Session form, in DOM label order (edit mode).
const SESSION_PINS: Array<[string, string, string]> = [
  ['session-display-name', 'Display Name', 'text'],
  ['session-agent', 'Agent', 'text'],
  ['project', 'Project', 'text'],
  ['session-model', 'Model', 'select'],
  ['session-sandbox', 'Run in Sandbox', 'checkbox'],
];

describe('Form render contract (pre-flight)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
  });

  describe('AgentForm', () => {
    it('keeps identity + engine label order and control kinds for every engine (edit, full)', async () => {
      for (const engine of ENGINES) {
        const { unmount } = renderProviders(
          <AgentForm mode="edit" initial={fullAgent(engine)} onSuccess={vi.fn()} onCancel={vi.fn()} />,
        );
        await waitFor(() => assertPinned(AGENT_PINS));
        unmount();
      }
    });

    it('keeps the identity fields on an empty create and submits the full spec', async () => {
      vi.mocked(api.createAgent).mockResolvedValue(fullAgent('opencode'));
      renderProviders(<AgentForm mode="create" initialNamespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />);
      await waitFor(() => expect(api.listTeams).toHaveBeenCalled());

      assertPinned(AGENT_PINS.slice(0, 5));

      fireEvent.change(screen.getByLabelText(/^Name( \*)?$/), { target: { value: 'worker-c' } });
      fireEvent.click(document.getElementById('agent-projects')!);
      fireEvent.click(screen.getByRole('button', { name: /^web$/i }));
      fireEvent.click(screen.getByRole('button', { name: 'Create' }));

      await waitFor(() => {
        expect(api.createAgent).toHaveBeenCalled();
      });
      const sent = vi.mocked(api.createAgent).mock.calls[0][2] as Record<string, unknown>;
      expect(sent.projects).toEqual([{ name: 'web' }]);
      expect((sent as { teamRef?: { name?: string } }).teamRef?.name).toBe('default');
      expect(sent).not.toHaveProperty('name');
    });

    it('patches only the changed field on an edited agent', async () => {
      vi.mocked(api.patchAgent).mockResolvedValue(fullAgent('opencode'));
      renderProviders(<AgentForm mode="edit" initial={fullAgent('opencode')} onSuccess={vi.fn()} onCancel={vi.fn()} />);
      await waitFor(() => expect(api.listTeams).toHaveBeenCalled());

      fireEvent.change(screen.getByLabelText('Purpose'), { target: { value: 'changed purpose' } });
      fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

      await waitFor(() => {
        expect(api.patchAgent).toHaveBeenCalled();
      });
      const patch = vi.mocked(api.patchAgent).mock.calls[0][2] as { spec: Record<string, unknown> };
      expect(patch.spec).toEqual({ profile: 'changed purpose' });
    });
  });

  describe('SessionForm', () => {
    it('keeps session section label order and control kinds for every engine (edit, full)', async () => {
      for (const engine of ENGINES) {
        vi.mocked(api.getAgent).mockResolvedValue({
          name: 'orch-1',
          namespace: 'default',
          hosts: ['sessions'],
          engine,
          projects: [{ name: 'web-app' }],
        } as unknown as Agent);
        const { unmount } = renderProviders(
          <SessionForm mode="edit" agent="orch-1" namespace="default" initial={SAMPLE_SESSION} onSuccess={vi.fn()} onCancel={vi.fn()} />,
        );
        await waitFor(() => expect(api.getAgent).toHaveBeenCalled());
        openSection('section-grants');
        openAdvanced();
        await waitFor(() => assertPinned(SESSION_PINS));
        unmount();
      }
    });

    it('keeps the session fields on an empty create and submits the full spec', async () => {
      vi.mocked(api.createAgentSession).mockResolvedValue({ ...SAMPLE_SESSION, name: 'new-sess' });
      renderProviders(<SessionForm mode="create" agent="orch-1" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />);
      await waitFor(() => expect(api.getAgent).toHaveBeenCalled());

      fireEvent.change(screen.getByLabelText(/Display Name/), { target: { value: 'New session' } });
      fireEvent.click(screen.getByRole('button', { name: 'Set Name' }));
      fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'new-sess' } });
      await waitFor(() => expect(document.getElementById('project')).toHaveTextContent('web-app'));
      await waitFor(() => expect(document.getElementById('session-model')).toBeEnabled());
      fireEvent.click(document.getElementById('session-model')!);
      fireEvent.click(await screen.findByRole('option', { name: 'sonnet' }));
      fireEvent.click(screen.getByRole('button', { name: 'Create' }));

      await waitFor(() => {
        expect(api.createAgentSession).toHaveBeenCalled();
      });
      const call = vi.mocked(api.createAgentSession).mock.calls[0][1] as {
        name: string;
        agentName: string;
        spec: Record<string, unknown>;
      };
      expect(call.name).toBe('new-sess');
      expect(call.agentName).toBe('orch-1');
      expect(call.spec.project).toBe('web-app');
    });

    it('patches only the changed field on an edited session', async () => {
      vi.mocked(api.patchAgentSession).mockResolvedValue(SAMPLE_SESSION);
      renderProviders(<SessionForm mode="edit" agent="orch-1" namespace="default" initial={SAMPLE_SESSION} onSuccess={vi.fn()} onCancel={vi.fn()} />);
      await waitFor(() => expect(api.getAgent).toHaveBeenCalled());

      fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));
      openAdvanced();
      fireEvent.change(screen.getByLabelText('Remote Control Name'), { target: { value: 'remote-b' } });
      fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

      await waitFor(() => {
        expect(api.patchAgentSession).toHaveBeenCalled();
      });
      const patch = vi.mocked(api.patchAgentSession).mock.calls[0][2] as { generation: number; spec: Record<string, unknown> };
      expect(patch.generation).toBe(4);
      expect(patch.spec).toEqual({ remoteName: 'remote-b' });
    });
  });

  it('keeps the api mock reference intact', () => {
    expect(api.createAgent).toBeDefined();
    expect(api.createAgentSession).toBeDefined();
  });
});
