import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import AgentForm from '../AgentForm';
import { ToastProvider } from '../../contexts/ToastContext';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import api, { Agent } from '../../api/client';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    default: {
      ...actual.default,
      listProjects: vi.fn().mockResolvedValue({ projects: [{ name: 'web' }], total: 1 }),
      listTeams: vi.fn().mockResolvedValue({ teams: [{ group: 'default' }], total: 1 }),
      listAgentTemplates: vi.fn().mockResolvedValue({ templates: [], total: 0 }),
      getAgentTemplate: vi.fn().mockResolvedValue(null),
      listStorageClasses: vi.fn().mockResolvedValue({
        items: [{ name: 'standard', provisioner: 'rancher.io/local-path', default: true }],
      }),
      createAgent: vi.fn(),
      patchAgent: vi.fn(),
    },
  };
});

const SAMPLE_AGENT: Agent = {
  name: 'worker-1',
  namespace: 'default',
  hosts: ['jobs'],
  spec: {
    hosts: ['jobs'],
    engine: 'opencode',
    workspaceDir: '/workspace',
    teamRef: { name: 'default' },
    projects: [{ name: 'web' }],
  },
  contextsCount: 0,
  credentialsCount: 0,
  skillsCount: 0,
  pluginsCount: 0,
  createdAt: '2026-12-01T00:00:00Z',
};

const EXPECTED_SECTIONS = [
  'Identity',
  'Engine and Model',
  'Projects and Team',
  'Storage',
  'Resources and Pod',
  'Network and Ports',
  'Credentials',
  'Contexts, Skills, and Plugins',
  'Quota',
  'Standby and Lifecycle',
  'Advanced',
];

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

describe('AgentForm', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
  });

  it('renders the same 11 task-grouped sections in create and edit modes', () => {
    const { unmount } = renderWithProviders(
      <AgentForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    for (const title of EXPECTED_SECTIONS) {
      expect(screen.getAllByText(title).length).toBeGreaterThan(0);
    }
    unmount();

    renderWithProviders(
      <AgentForm mode="edit" initial={SAMPLE_AGENT} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    for (const title of EXPECTED_SECTIONS) {
      expect(screen.getAllByText(title).length).toBeGreaterThan(0);
    }
  });

  it('renders immutable name read-only and hosts checkboxes editable on edit', () => {
    renderWithProviders(
      <AgentForm mode="edit" initial={SAMPLE_AGENT} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );

    const nameInput = screen.getByLabelText(/^Name$/i) as HTMLInputElement;
    expect(nameInput).toBeDisabled();
    expect(nameInput.value).toBe('worker-1');

    const jobsBox = screen.getByLabelText('Jobs') as HTMLInputElement;
    const sessionsBox = screen.getByLabelText('Sessions') as HTMLInputElement;
    expect(jobsBox).not.toBeDisabled();
    expect(sessionsBox).not.toBeDisabled();
  });

  it('does not expose unsupported chart-level fields', () => {
    renderWithProviders(
      <AgentForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.queryByText(/kubeadp-devbox/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/kubeadpImage/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/peerGroup/i)).not.toBeInTheDocument();
  });

  it('keeps api mock reference intact', () => {
    expect(api.createAgent).toBeDefined();
  });

  it('blocks submit and shows empty state + Create Team link when namespace has no teams', async () => {
    vi.mocked(api.listTeams).mockResolvedValueOnce({ teams: [], total: 0 });
    renderWithProviders(
      <AgentForm mode="create" initialNamespace="fresh-ns" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(screen.getByTestId('agent-team-empty')).toBeInTheDocument();
    });
    expect(screen.getByTestId('agent-team-empty')).toHaveTextContent('No teams in fresh-ns yet.');
    const createLink = screen.getByRole('link', { name: /Create Team/i });
    expect(createLink).toHaveAttribute('href', '/teams/create?namespace=fresh-ns');

    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), { target: { value: 'my-agent' } });
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));

    await waitFor(() => {
      expect(screen.getByTestId('agent-team-error')).toHaveTextContent('Team is required.');
    });
    expect(api.createAgent).not.toHaveBeenCalled();
  });

  it('preselects the sole team when namespace has exactly one team', async () => {
    vi.mocked(api.listTeams).mockResolvedValueOnce({ teams: [{ group: 'alpha' } as never], total: 1 });
    vi.mocked(api.createAgent).mockResolvedValueOnce(SAMPLE_AGENT);
    renderWithProviders(
      <AgentForm mode="create" initialNamespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Select team/i })).toHaveTextContent('alpha');
    });

    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), { target: { value: 'worker-alpha' } });
    // A create needs at least one project (there is no default project any more).
    fireEvent.click(document.getElementById('agent-projects')!);
    fireEvent.click(screen.getByRole('button', { name: /^web$/i }));
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));

    await waitFor(() => {
      expect(api.createAgent).toHaveBeenCalledWith(
        'default',
        'worker-alpha',
        expect.objectContaining({ teamRef: { name: 'alpha' } }),
      );
    });
  });

  it('preselects default when namespace has multiple teams including default', async () => {
    vi.mocked(api.listTeams).mockResolvedValueOnce({
      teams: [{ group: 'alpha' } as never, { group: 'default' } as never],
      total: 2,
    });
    renderWithProviders(
      <AgentForm mode="create" initialNamespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Select team/i })).toHaveTextContent('default');
    });
  });

  it('leaves picker unselected when multiple teams exist without default and blocks submit', async () => {
    vi.mocked(api.listTeams).mockResolvedValueOnce({
      teams: [{ group: 'alpha' } as never, { group: 'beta' } as never],
      total: 2,
    });
    renderWithProviders(
      <AgentForm mode="create" initialNamespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Select team/i })).toHaveTextContent('Select team...');
    });

    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), { target: { value: 'worker-multi' } });
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));

    await waitFor(() => {
      expect(screen.getByTestId('agent-team-error')).toHaveTextContent('Team is required.');
    });
    expect(api.createAgent).not.toHaveBeenCalled();
  });

  it('blocks submit on create when selected team does not exist in namespace', async () => {
    vi.mocked(api.listTeams).mockResolvedValueOnce({
      teams: [{ group: 'existing' } as never],
      total: 1,
    });
    renderWithProviders(
      <AgentForm
        mode="create"
        initial={{ ...SAMPLE_AGENT, spec: { ...SAMPLE_AGENT.spec, teamRef: { name: 'ghost-team' } } }}
        initialNamespace="default"
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Select team/i })).not.toHaveTextContent('Loading teams...');
    });

    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));

    await waitFor(() => {
      expect(screen.getByTestId('agent-team-error')).toHaveTextContent(
        'Team "ghost-team" does not exist in namespace "default". Create a Team first or pick an existing team.',
      );
    });
    expect(api.createAgent).not.toHaveBeenCalled();
  });

  it('shows warning on edit when current team is missing but does not block saving', async () => {

    vi.mocked(api.listTeams).mockResolvedValueOnce({
      teams: [{ group: 'other-team' } as never],
      total: 1,
    });
    vi.mocked(api.patchAgent).mockResolvedValueOnce(SAMPLE_AGENT);
    renderWithProviders(
      <AgentForm
        mode="edit"
        initial={{ ...SAMPLE_AGENT, spec: { ...SAMPLE_AGENT.spec, teamRef: { name: 'removed-team' } } }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(screen.getByTestId('agent-team-missing-warning')).toHaveTextContent(
        /Team .removed-team. does not exist in namespace .default./,
      );
    });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchAgent).toHaveBeenCalled();
    });
  });

  it('blocks create without a project, offers only namespace projects, and submits the payload', async () => {
    renderWithProviders(
      <AgentForm mode="create" initialNamespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(document.getElementById('agent-projects')!).not.toHaveTextContent('Loading');
    });

    // Submit with no project selected is refused.
    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), {
      target: { value: 'worker-proj' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));
    await waitFor(() => {
      expect(screen.getAllByText('At least one project is required.').length).toBeGreaterThan(0);
    });
    expect(api.createAgent).not.toHaveBeenCalled();

    // The only offered project is the namespace project 'web', never a default.
    fireEvent.click(document.getElementById('agent-projects')!);
    const webBox = screen.getByRole('button', { name: /^web$/i });
    expect(webBox).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^default$/i })).not.toBeInTheDocument();

    // Select it and submit: the payload carries the project.
    fireEvent.click(webBox);
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));
    await waitFor(() => {
      expect(api.createAgent).toHaveBeenCalledWith(
        'default',
        'worker-proj',
        expect.objectContaining({ projects: [{ name: 'web' }] }),
      );
    });
  });

  it('shows an error for invalid plugin options instead of crashing', async () => {
    vi.mocked(api.createAgent).mockResolvedValueOnce(SAMPLE_AGENT);
    renderWithProviders(
      <AgentForm mode="create" initialNamespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(document.getElementById('agent-projects')!).not.toHaveTextContent('Loading');
    });
    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), {
      target: { value: 'worker-plugin' },
    });
    fireEvent.click(document.getElementById('agent-projects')!);
    fireEvent.click(screen.getByRole('button', { name: /^web$/i }));

    fireEvent.click(screen.getByRole('button', { name: /Add Plugin/i }));
    fireEvent.change(screen.getByPlaceholderText('npm package specifier'), {
      target: { value: '@acme/plugin' },
    });
    fireEvent.change(screen.getByPlaceholderText('{"key": "value"}'), {
      target: { value: '{' },
    });

    // The invalid JSON is reported at the field and the draft cannot be confirmed.
    await waitFor(() => {
      expect(screen.getByText('Options must be valid JSON.')).toBeInTheDocument();
    });
    expect(screen.getByRole('button', { name: 'Add plugin' })).toBeDisabled();

    // A non-object JSON value is refused as well.
    fireEvent.change(screen.getByPlaceholderText('{"key": "value"}'), {
      target: { value: '[1, 2]' },
    });
    await waitFor(() => {
      expect(screen.getByText('Options must be a JSON object.')).toBeInTheDocument();
    });

    // Valid options confirm the draft and submit carries the parsed object.
    fireEvent.change(screen.getByPlaceholderText('{"key": "value"}'), {
      target: { value: '{"flag": true}' },
    });
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Add plugin' })).toBeEnabled();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Add plugin' }));
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));

    await waitFor(() => {
      expect(api.createAgent).toHaveBeenCalledWith(
        'default',
        'worker-plugin',
        expect.objectContaining({
          plugins: [{ name: '@acme/plugin', target: 'server', options: { flag: true } }],
        }),
      );
    });
  });

  it('sends MCP servers in the create payload', async () => {
    vi.mocked(api.createAgent).mockResolvedValueOnce(SAMPLE_AGENT);
    renderWithProviders(
      <AgentForm mode="create" initialNamespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(document.getElementById('agent-projects')!).not.toHaveTextContent('Loading');
    });
    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), {
      target: { value: 'worker-mcp' },
    });
    fireEvent.click(document.getElementById('agent-projects')!);
    fireEvent.click(screen.getByRole('button', { name: /^web$/i }));

    fireEvent.click(screen.getByRole('button', { name: /Add MCP Server/i }));
    fireEvent.change(screen.getByPlaceholderText('my-server'), {
      target: { value: 'ctx' },
    });
    fireEvent.change(screen.getByPlaceholderText('npm package specifier'), {
      target: { value: '@acme/ctx' },
    });
    fireEvent.change(screen.getByPlaceholderText('comma-separated, e.g. --port=8080, --verbose'), {
      target: { value: '--port=8080, --verbose' },
    });
    fireEvent.change(screen.getByPlaceholderText('{"KEY": "value"}'), {
      target: { value: '{"MODE": "full"}' },
    });
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Add mcp server' })).toBeEnabled();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Add mcp server' }));
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));

    await waitFor(() => {
      expect(api.createAgent).toHaveBeenCalledWith(
        'default',
        'worker-mcp',
        expect.objectContaining({
          mcpServers: [
            {
              name: 'ctx',
              package: '@acme/ctx',
              args: ['--port=8080', '--verbose'],
              env: { MODE: 'full' },
            },
          ],
        }),
      );
    });
  });

  it('preselects an existing project on edit and saves', async () => {
    vi.mocked(api.patchAgent).mockResolvedValueOnce(SAMPLE_AGENT);
    renderWithProviders(
      <AgentForm mode="edit" initial={SAMPLE_AGENT} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(document.getElementById('agent-projects')!).toHaveTextContent('web');
    });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));
    await waitFor(() => {
      expect(api.patchAgent).toHaveBeenCalled();
    });
  });

  it('inherits Retain from the chosen template on create and does not send Delete', async () => {
    const retainTemplate = {
      name: 'retain-tmpl',
      namespace: 'default',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      agentCount: 0,
      createdAt: '2026-12-01T00:00:00Z',
    };
    vi.mocked(api.listAgentTemplates).mockResolvedValueOnce({ templates: [retainTemplate], total: 1 });
    vi.mocked(api.getAgentTemplate).mockResolvedValue({
      ...retainTemplate,
      spec: {
        persistence: {
          deletionPolicy: 'Retain',
          sessions: { size: '2Gi', storageClassName: 'standard' },
        },
      },
    });
    vi.mocked(api.createAgent).mockResolvedValueOnce(SAMPLE_AGENT);

    renderWithProviders(<AgentForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    fireEvent.change(document.getElementById('agent-name')!, { target: { value: 'inheriting-agent' } });
    fireEvent.change(screen.getByLabelText(/Workspace Directory/i), { target: { value: '/workspace' } });

    await waitFor(() => {
      expect(document.getElementById('agent-template')!).toBeInTheDocument();
    });
    fireEvent.click(document.getElementById('agent-template')!);
    await waitFor(() => {
      expect(screen.getByRole('option', { name: /retain-tmpl/i })).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole('option', { name: /retain-tmpl/i }));

    await waitFor(() => {
      expect(document.getElementById('storage-sessions-deletion-policy')).toHaveTextContent('Retain');
      expect(document.getElementById('storage-workspace-deletion-policy')).toHaveTextContent('Retain');
      expect(document.getElementById('storage-sessions-size')).toHaveValue('2Gi');
      expect(screen.getAllByText('Inherited From Template').length).toBeGreaterThanOrEqual(2);
    });

    fireEvent.click(document.getElementById('agent-projects')!);
    fireEvent.click(screen.getByText('web'));
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));

    await waitFor(() => {
      expect(api.createAgent).toHaveBeenCalled();
    });
    const sentSpec = vi.mocked(api.createAgent).mock.calls[0][2];
    expect(sentSpec.persistence?.sessions?.deletionPolicy).toBeUndefined();
    expect(sentSpec.persistence?.workspace?.deletionPolicy).toBeUndefined();
    expect(sentSpec.persistence?.deletionPolicy).toBeUndefined();
  });

  it('follows another template when the user has not changed deletion policy', async () => {
    const tRetain = {
      name: 'tmpl-retain',
      namespace: 'default',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      agentCount: 0,
      createdAt: '2026-12-01T00:00:00Z',
    };
    const tDelete = { ...tRetain, name: 'tmpl-delete' };
    vi.mocked(api.listAgentTemplates).mockResolvedValueOnce({ templates: [tRetain, tDelete], total: 2 });
    vi.mocked(api.getAgentTemplate).mockImplementation(async (_ns, name) => ({
      ...(name === 'tmpl-retain' ? tRetain : tDelete),
      spec: {
        persistence: {
          sessions: { deletionPolicy: name === 'tmpl-retain' ? 'Retain' : 'Delete' },
          workspace: { deletionPolicy: 'Retain' },
        },
      },
    }));

    renderWithProviders(<AgentForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(document.getElementById('agent-template')!).toBeInTheDocument();
    });
    fireEvent.click(document.getElementById('agent-template')!);
    fireEvent.click(await screen.findByRole('option', { name: /tmpl-retain/i }));
    await waitFor(() => {
      expect(document.getElementById('storage-sessions-deletion-policy')).toHaveTextContent('Retain');
    });

    fireEvent.click(document.getElementById('agent-template')!);
    fireEvent.click(await screen.findByRole('option', { name: /tmpl-delete/i }));
    await waitFor(() => {
      expect(document.getElementById('storage-sessions-deletion-policy')).toHaveTextContent('Delete');
      expect(document.getElementById('storage-workspace-deletion-policy')).toHaveTextContent('Retain');
    });
  });

  it('shows inherited Retain on edit without writing Delete or dirtying changes', async () => {
    const inheritingAgent: Agent = {
      ...SAMPLE_AGENT,
      spec: {
        ...SAMPLE_AGENT.spec,
        templateRef: { name: 'retain-tmpl' },
      },
    };
    vi.mocked(api.getAgentTemplate).mockResolvedValue({
      name: 'retain-tmpl',
      namespace: 'default',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      agentCount: 1,
      createdAt: '2026-12-01T00:00:00Z',
      spec: {
        persistence: {
          workspace: { deletionPolicy: 'Retain', size: '20Gi' },
        },
      },
    });
    vi.mocked(api.patchAgent).mockResolvedValueOnce(inheritingAgent);

    renderWithProviders(
      <AgentForm mode="edit" initial={inheritingAgent} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    await waitFor(() => {
      expect(document.getElementById('storage-workspace-deletion-policy')).toHaveTextContent('Retain');
      expect(document.getElementById('storage-workspace-size')).toHaveValue('20Gi');
      expect(screen.getAllByText('Inherited From Template').length).toBeGreaterThanOrEqual(2);
    });
    expect(screen.queryByRole('button', { name: /Changes \(/ })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));
    await waitFor(() => {
      expect(api.patchAgent).toHaveBeenCalled();
    });
    const sentPatch = vi.mocked(api.patchAgent).mock.calls[0][2] as {
      persistence?: {
        sessions?: { deletionPolicy?: string };
        workspace?: { deletionPolicy?: string };
      };
    };
    expect(sentPatch.persistence?.workspace?.deletionPolicy).toBeUndefined();
    expect(sentPatch.persistence?.sessions?.deletionPolicy).toBeUndefined();
  });

  it('sends explicit Delete when user intentionally overrides a Retain template', async () => {
    const retainTemplate = {
      name: 'retain-tmpl',
      namespace: 'default',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      agentCount: 0,
      createdAt: '2026-12-01T00:00:00Z',
    };
    vi.mocked(api.listAgentTemplates).mockResolvedValueOnce({ templates: [retainTemplate], total: 1 });
    vi.mocked(api.getAgentTemplate).mockResolvedValue({
      ...retainTemplate,
      spec: {
        persistence: {
          deletionPolicy: 'Retain',
        },
      },
    });
    vi.mocked(api.createAgent).mockResolvedValueOnce(SAMPLE_AGENT);

    renderWithProviders(<AgentForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));

    fireEvent.change(document.getElementById('agent-name')!, { target: { value: 'override-delete' } });
    fireEvent.change(screen.getByLabelText(/Workspace Directory/i), { target: { value: '/workspace' } });
    fireEvent.click(document.getElementById('agent-template')!);
    fireEvent.click(await screen.findByRole('option', { name: /retain-tmpl/i }));

    await waitFor(() => {
      expect(document.getElementById('storage-sessions-deletion-policy')).toHaveTextContent('Retain');
    });
    fireEvent.click(document.getElementById('storage-sessions-deletion-policy')!);
    fireEvent.click(await screen.findByRole('option', { name: 'Delete' }));

    fireEvent.click(document.getElementById('agent-projects')!);
    fireEvent.click(screen.getByText('web'));
    fireEvent.click(screen.getByRole('button', { name: /Create Agent/i }));

    await waitFor(() => {
      expect(api.createAgent).toHaveBeenCalled();
    });
    const sentSpec = vi.mocked(api.createAgent).mock.calls[0][2];
    expect(sentSpec.persistence?.sessions?.deletionPolicy).toBe('Delete');
    expect(sentSpec.persistence?.workspace?.deletionPolicy).toBeUndefined();
  });
});
