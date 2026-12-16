import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen } from '@testing-library/react';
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
      listProjects: vi.fn().mockResolvedValue({ projects: [{ name: 'default' }], total: 1 }),
      listTeams: vi.fn().mockResolvedValue({ teams: [{ group: 'default' }], total: 1 }),
      listAgentTemplates: vi.fn().mockResolvedValue({ templates: [], total: 0 }),
      listServiceAccounts: vi.fn().mockResolvedValue({ serviceAccounts: [], total: 0 }),
      createAgent: vi.fn(),
      updateAgent: vi.fn(),
    },
  };
});

const SAMPLE_AGENT: Agent = {
  name: 'worker-1',
  namespace: 'default',
  role: 'worker',
  engine: 'opencode',
  workspaceDir: '/workspace',
  teamRef: { name: 'default' },
  projects: [{ name: 'default' }],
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

  it('renders immutable fields (name and role) read-only with explanation on edit', () => {
    renderWithProviders(
      <AgentForm mode="edit" initial={SAMPLE_AGENT} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );

    const nameInput = screen.getByLabelText(/^Name$/i) as HTMLInputElement;
    expect(nameInput).toBeDisabled();
    expect(nameInput.value).toBe('worker-1');

    const roleInput = screen.getByLabelText(/Role/i) as HTMLInputElement;
    expect(roleInput).toBeDisabled();
    expect(screen.getByText(/Role is immutable after creation/i)).toBeInTheDocument();
  });

  it('does not expose unsupported chart-level fields', () => {
    renderWithProviders(
      <AgentForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.queryByText(/executorImage/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/kubeadpImage/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/peerGroup/i)).not.toBeInTheDocument();
  });

  it('keeps api mock reference intact', () => {
    expect(api.createAgent).toBeDefined();
  });
});
