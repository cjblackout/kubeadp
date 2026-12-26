import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import SessionForm from '../SessionForm';
import { ToastProvider } from '../../contexts/ToastContext';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import api, { AgentSession, AgentSessionRawSpec } from '../../api/client';
import { openAdvanced } from '../../test/forms';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  // Both the default and the named `api` export must point at the mock object:
  // some components (AccessFormSection) import the named export.
  const mockApi = {
    ...actual.api,
    listAgents: vi.fn().mockResolvedValue({
      agents: [
        { name: 'orch-1', namespace: 'default', hosts: ['sessions'], engine: 'claude-code' },
        { name: 'worker-1', namespace: 'default', hosts: ['jobs'], engine: 'opencode' },
      ],
      total: 2,
    }),
    getAgent: vi.fn().mockResolvedValue({
      name: 'orch-1',
      namespace: 'default',
      hosts: ['sessions'],
      engine: 'claude-code',
      projects: [{ name: 'web-app' }],
    }),
    listProjects: vi.fn().mockResolvedValue({ projects: [{ name: 'web-app', namespace: 'default', repos: [] }] }),
    getAgentWorkerModels: vi.fn().mockResolvedValue([{ id: 'sonnet' }]),
    listAgentSessions: vi.fn().mockResolvedValue({ sessions: [], total: 0 }),
    getAccessRoles: vi.fn().mockResolvedValue({ roles: [], operatorGrantAny: false }),
    createAgentSession: vi.fn(),
    patchAgentSession: vi.fn(),
  };
  return { ...actual, api: mockApi, default: mockApi };
});

// A stored session spec with every form-visible field set (nested shape).
const STORED_RAW_SPEC: AgentSessionRawSpec = {
  agentRef: { name: 'orch-1' },
  project: 'web-app',
  model: 'sonnet',
  sandbox: true,
  remoteName: 'remote-a',
  sessionId: 'sess-1',
  claudeArgs: ['--flag'],
  repo: { url: 'https://git.example.com/repo.git', ref: 'main', secretRef: { name: 'git-cred' } },
  instructions: { name: 'instructions-cm', key: 'prompt', optional: true },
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

function renderWithProviders(ui: React.ReactElement) {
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

describe('SessionForm', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
  });

  it('shows Host Agent dropdown when agent prop is omitted (Sessions page)', async () => {
    renderWithProviders(
      <SessionForm mode="create" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );

    expect(screen.getByLabelText(/Host Agent/i)).toBeInTheDocument();
    await waitFor(() => {
      expect(api.listAgents).toHaveBeenCalledWith('default', { limit: 100, offset: 0 });
    });
  });

  it('hides Host Agent dropdown when agent prop is provided (Agent detail page)', async () => {
    renderWithProviders(
      <SessionForm
        mode="create"
        agent="orch-1"
        namespace="default"
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    expect(screen.queryByLabelText(/Host Agent/i)).not.toBeInTheDocument();
    openAdvanced();
    await waitFor(() => {
      const engineInput = screen.getByLabelText(/Engine/i) as HTMLInputElement;
      expect(engineInput).toBeDisabled();
      expect(engineInput.value).toBe('Claude Code');
    });
  });

  it('round-trips an unchanged session to an empty spec patch', async () => {
    vi.mocked(api.patchAgentSession).mockResolvedValue(SAMPLE_SESSION);
    renderWithProviders(
      <SessionForm
        mode="edit"
        agent="orch-1"
        namespace="default"
        initial={SAMPLE_SESSION}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgentSession).toHaveBeenCalledWith(
        'default',
        'my-session',
        expect.objectContaining({ generation: 4, spec: {} }),
      );
    });
    expect(api.createAgentSession).not.toHaveBeenCalled();
  });

  it('does not write turnSync when a session leaves it unset', async () => {
    // A stored session that never set turnSync (Inherited) must stay unset:
    // opening and saving without a change must not emit turnSync:true and must
    // not add a hindsight block.
    const storedInherited: AgentSessionRawSpec = {
      ...STORED_RAW_SPEC,
      hindsight: { enabled: true, tag: 'v1', autoRetain: true },
    };
    const sessionInherited: AgentSession = { ...SAMPLE_SESSION, rawSpec: storedInherited };
    vi.mocked(api.patchAgentSession).mockResolvedValue(sessionInherited);
    renderWithProviders(
      <SessionForm
        mode="edit"
        agent="orch-1"
        namespace="default"
        initial={sessionInherited}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgentSession).toHaveBeenCalledWith(
        'default',
        'my-session',
        expect.objectContaining({ generation: 4, spec: {} }),
      );
    });
    const patch = vi.mocked(api.patchAgentSession).mock.calls[0][2] as {
      spec: Record<string, unknown>;
    };
    expect(patch.spec).not.toHaveProperty('hindsight');
  });

  it('hides the Remote Control control when the agent engine is OpenCode', async () => {
    vi.mocked(api.getAgent).mockResolvedValueOnce({
      name: 'orch-oc',
      namespace: 'default',
      hosts: ['sessions'],
      engine: 'opencode',
      projects: [{ name: 'web-app' }],
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    renderWithProviders(
      <SessionForm
        mode="create"
        agent="orch-oc"
        namespace="default"
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    openAdvanced();
    // The control disappears once the agent's engine has been loaded.
    await waitFor(() => {
      expect(screen.queryByLabelText('Remote Control')).not.toBeInTheDocument();
    });
  });

  it('writes remoteControl false when Remote Control is switched off on create', async () => {
    vi.mocked(api.createAgentSession).mockResolvedValue({ ...SAMPLE_SESSION, name: 'new-sess' });
    renderWithProviders(
      <SessionForm mode="create" agent="orch-1" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });
    openAdvanced();

    fireEvent.change(screen.getByLabelText(/Display Name/), { target: { value: 'New session' } });
    fireEvent.change(screen.getByLabelText(/^Name/), { target: { value: 'new-sess' } });
    fireEvent.click(screen.getByLabelText('Remote Control'));
    fireEvent.click(screen.getByRole('option', { name: 'Off' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Project' })).toHaveTextContent('web-app'));
    await waitFor(() => expect(document.getElementById('session-model')).toBeEnabled());
    fireEvent.click(document.getElementById('session-model')!);
    fireEvent.click(await screen.findByRole('option', { name: 'sonnet' }));
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(api.createAgentSession).toHaveBeenCalledWith(
        'default',
        expect.objectContaining({
          agentName: 'orch-1',
          spec: expect.objectContaining({ remoteControl: false }),
        }),
      );
    });
  });

  it('accepts the terms by default and does not create a session without them', async () => {
    vi.mocked(api.createAgentSession).mockClear();
    vi.mocked(api.createAgentSession).mockResolvedValue({ ...SAMPLE_SESSION, name: 'new-sess' });
    renderWithProviders(
      <SessionForm mode="create" agent="orch-1" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    const accept = await screen.findByRole('checkbox', { name: /Accept Terms of Service/ });
    expect(accept).toBeChecked();
    fireEvent.change(screen.getByLabelText(/Display Name/), { target: { value: 'New session' } });
    await waitFor(() => expect(screen.getByRole('button', { name: 'Project' })).toHaveTextContent('web-app'));
    await waitFor(() => expect(document.getElementById('session-model')).toBeEnabled());
    fireEvent.click(document.getElementById('session-model')!);
    fireEvent.click(await screen.findByRole('option', { name: 'sonnet' }));

    fireEvent.click(accept);
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    expect(await screen.findAllByText('A session starts only with accepted terms.')).not.toHaveLength(0);
    expect(api.createAgentSession).not.toHaveBeenCalled();

    fireEvent.click(accept);
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    await waitFor(() => {
      expect(api.createAgentSession).toHaveBeenCalledWith(
        'default',
        expect.objectContaining({ spec: expect.objectContaining({ acceptTerms: true }) }),
      );
    });
  });

  it('patches remoteControl false when Remote Control is switched off in edit mode', async () => {
    vi.mocked(api.patchAgentSession).mockResolvedValue(SAMPLE_SESSION);
    renderWithProviders(
      <SessionForm
        mode="edit"
        agent="orch-1"
        namespace="default"
        initial={SAMPLE_SESSION}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });
    openAdvanced();

    fireEvent.click(screen.getByLabelText('Remote Control'));
    fireEvent.click(screen.getByRole('option', { name: 'Off' }));
    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgentSession).toHaveBeenCalledWith(
        'default',
        'my-session',
        expect.objectContaining({
          generation: 4,
          spec: expect.objectContaining({ remoteControl: false }),
        }),
      );
    });
  });

  it('does not write remoteControl when a session leaves it unset', async () => {
    vi.mocked(api.patchAgentSession).mockResolvedValue(SAMPLE_SESSION);
    renderWithProviders(
      <SessionForm
        mode="edit"
        agent="orch-1"
        namespace="default"
        initial={SAMPLE_SESSION}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgentSession).toHaveBeenCalledWith(
        'default',
        'my-session',
        expect.objectContaining({ generation: 4, spec: {} }),
      );
    });
    const patch = vi.mocked(api.patchAgentSession).mock.calls[0][2] as {
      spec: Record<string, unknown>;
    };
    expect(patch.spec).not.toHaveProperty('remoteControl');
  });

  it('patches only the changed field when the remote name changes', async () => {
    vi.mocked(api.patchAgentSession).mockResolvedValue(SAMPLE_SESSION);
    renderWithProviders(
      <SessionForm
        mode="edit"
        agent="orch-1"
        namespace="default"
        initial={SAMPLE_SESSION}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });
    openAdvanced();

    fireEvent.change(screen.getByLabelText('Remote Name'), { target: { value: 'remote-b' } });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgentSession).toHaveBeenCalledWith(
        'default',
        'my-session',
        expect.objectContaining({ generation: 4, spec: { remoteName: 'remote-b' } }),
      );
    });
  });

  it('sends the complete spec in the create payload', async () => {
    vi.mocked(api.createAgentSession).mockResolvedValue({ ...SAMPLE_SESSION, name: 'new-sess' });
    renderWithProviders(
      <SessionForm mode="create" agent="orch-1" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });
    openAdvanced();

    fireEvent.change(screen.getByLabelText(/Display Name/), { target: { value: 'New session' } });
    fireEvent.change(screen.getByLabelText(/^Name/), { target: { value: 'new-sess' } });
    fireEvent.change(screen.getByLabelText('Remote Name'), { target: { value: 'remote-new' } });
    fireEvent.change(screen.getByLabelText('Session ID'), {
      target: { value: '11111111-2222-3333-4444-555555555555' },
    });
    fireEvent.click(within(document.getElementById('section-grants')!).getByRole('button', { name: /Sandbox Grants/ }));
    fireEvent.click(within(document.getElementById('section-hindsight')!).getByRole('button', { name: /Hindsight Memory/ }));
    fireEvent.click(screen.getByLabelText('Memory'));
    fireEvent.click(screen.getByRole('option', { name: 'Off' }));

    await waitFor(() => expect(screen.getByRole('button', { name: 'Project' })).toHaveTextContent('web-app'));
    await waitFor(() => expect(document.getElementById('session-model')).toBeEnabled());
    fireEvent.click(document.getElementById('session-model')!);
    fireEvent.click(await screen.findByRole('option', { name: 'sonnet' }));

    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(api.createAgentSession).toHaveBeenCalledWith(
        'default',
        expect.objectContaining({
          name: 'new-sess',
          agentName: 'orch-1',
          spec: expect.objectContaining({
            project: 'web-app',
            remoteName: 'remote-new',
            sessionId: '11111111-2222-3333-4444-555555555555',
            hindsight: expect.objectContaining({ enabled: false }),
          }),
        }),
      );
    });
  });

  it('sends access: null when all stored access roles are removed', async () => {
    const withAccess: AgentSession = {
      ...SAMPLE_SESSION,
      access: { roles: [{ kind: 'Role', name: 'viewer', namespace: 'default' }] },
    };
    vi.mocked(api.patchAgentSession).mockResolvedValue(withAccess);
    renderWithProviders(
      <SessionForm
        mode="edit"
        agent="orch-1"
        namespace="default"
        initial={withAccess}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    fireEvent.click(within(document.getElementById('section-access')!).getByRole('button', { name: /^Access/ }));
    // The role row renders in both the desktop table and the mobile list.
    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Remove' }).length).toBeGreaterThan(0);
    });
    fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[0]);

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgentSession).toHaveBeenCalledWith(
        'default',
        'my-session',
        expect.objectContaining({ generation: 4, spec: { access: null } }),
      );
    });
  });

  it('keeps explicitly-off hindsight fields off when other fields change', async () => {
    const storedOff: AgentSessionRawSpec = {
      ...STORED_RAW_SPEC,
      hindsight: {
        enabled: false,
        bank: 'team-a',
        tag: 'v1',
        autoRetain: false,
        turnSync: false,
      },
    };
    const sessionOff: AgentSession = { ...SAMPLE_SESSION, rawSpec: storedOff };
    vi.mocked(api.patchAgentSession).mockResolvedValue(sessionOff);
    renderWithProviders(
      <SessionForm
        mode="edit"
        agent="orch-1"
        namespace="default"
        initial={sessionOff}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });
    openAdvanced();

    fireEvent.change(screen.getByLabelText('Remote Name'), { target: { value: 'remote-b' } });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgentSession).toHaveBeenCalledWith(
        'default',
        'my-session',
        expect.objectContaining({
          generation: 4,
          spec: expect.objectContaining({ remoteName: 'remote-b' }),
        }),
      );
    });
    const patch = vi.mocked(api.patchAgentSession).mock.calls[0][2] as {
      spec: Record<string, unknown>;
    };
    expect(patch.spec).not.toHaveProperty('hindsight');
  });

  it('sends an explicit false when an on hindsight setting is switched off', async () => {
    vi.mocked(api.patchAgentSession).mockResolvedValue(SAMPLE_SESSION);
    renderWithProviders(
      <SessionForm
        mode="edit"
        agent="orch-1"
        namespace="default"
        initial={SAMPLE_SESSION}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(api.getAgent).toHaveBeenCalled();
    });

    fireEvent.click(within(document.getElementById('section-hindsight')!).getByRole('button', { name: /Hindsight Memory/ }));
    fireEvent.click(screen.getByLabelText('Memory'));
    fireEvent.click(await screen.findByRole('option', { name: 'Off' }));

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgentSession).toHaveBeenCalledWith(
        'default',
        'my-session',
        expect.objectContaining({
          generation: 4,
          spec: expect.objectContaining({
            hindsight: expect.objectContaining({ enabled: false }),
          }),
        }),
      );
    });
  });
});
