import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import { ToastProvider } from '../../contexts/ToastContext';
import api from '../../api/client';
import AgentTemplateForm from '../AgentTemplateForm';
import JobForm from '../JobForm';
import CronJobForm from '../CronJobForm';
import ProjectForm from '../ProjectForm';
import TeamForm from '../TeamForm';
import RegistryForm from '../RegistryForm';
import ConfigForm from '../ConfigForm';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    default: {
      ...actual.default,
      getNamespaces: vi.fn().mockResolvedValue({ namespaces: ['default', 'dev'] }),
      listAllAgents: vi.fn().mockResolvedValue({ agents: [] }),
      listAllAgentTemplates: vi.fn().mockResolvedValue({ templates: [] }),
      listAgentTemplates: vi.fn().mockResolvedValue({ templates: [] }),
      listTeams: vi.fn().mockResolvedValue({ teams: [] }),
      listProjects: vi.fn().mockResolvedValue({ projects: [] }),
      getAgentWorkerJobs: vi.fn().mockResolvedValue([]),
      createAgentTemplate: vi.fn(),
      patchAgentTemplate: vi.fn(),
      createJob: vi.fn(),
      createCronJob: vi.fn(),
      updateCronJob: vi.fn(),
      patchCronJob: vi.fn(),
      createProject: vi.fn(),
      updateProject: vi.fn(),
      createTeam: vi.fn(),
      updateTeam: vi.fn(),
      createRegistry: vi.fn(),
      updateRegistry: vi.fn(),
      updateConfig: vi.fn(),
    },
  };
});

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

describe('Phase 2 Unified Forms', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('AgentTemplateForm: create/edit parity and immutable name on edit', async () => {
    const { unmount } = renderWithProviders(
      <AgentTemplateForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.getByRole('heading', { name: 'New Agent Template' })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Expand All/i })).toBeTruthy();
    expect((screen.getByPlaceholderText('my-template') as HTMLInputElement).disabled).toBe(false);
    unmount();

    renderWithProviders(
      <AgentTemplateForm
        mode="edit"
        initial={{
          name: 'base-worker',
          namespace: 'default',
          role: 'worker',
          generation: 2,
          spec: {
            role: 'worker',
            teamRef: { name: 'default' },
            workspaceDir: '/workspace',
            persistence: { workspace: { size: '10Gi' } },
          },
          contextsCount: 0,
          credentialsCount: 0,
          skillsCount: 0,
          pluginsCount: 0,
          createdAt: '2026-01-01T00:00:00Z',
          agentCount: 1,
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit base-worker' })).toBeTruthy();
    expect((screen.getByLabelText(/^Name/i) as HTMLInputElement).disabled).toBe(true);
    expect(screen.getByText(/Immutable after creation/i)).toBeTruthy();

    vi.mocked(api.patchAgentTemplate).mockResolvedValueOnce({} as never);
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));
    fireEvent.change(screen.getByDisplayValue('/workspace'), { target: { value: '/src' } });
    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));
    await waitFor(() =>
      expect(api.patchAgentTemplate).toHaveBeenCalledWith('default', 'base-worker', {
        generation: 2,
        spec: { workspaceDir: '/src' },
      }),
    );
  });

  it('JobForm: renders collapsible sections and immutability note', () => {
    renderWithProviders(<JobForm onSuccess={vi.fn()} onCancel={vi.fn()} />);
    expect(screen.getByRole('heading', { name: 'New Job' })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Expand All/i })).toBeTruthy();
    expect(screen.getAllByText(/immutable after creation/i).length).toBeGreaterThan(0);
  });

  it('CronJobForm: create/edit parity and immutable name on edit', () => {
    const { unmount } = renderWithProviders(
      <CronJobForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.getByRole('heading', { name: 'New CronJob' })).toBeTruthy();
    expect((screen.getByPlaceholderText('nightly-review') as HTMLInputElement).disabled).toBe(false);
    unmount();

    renderWithProviders(
      <CronJobForm
        mode="edit"
        initial={{
          name: 'nightly',
          namespace: 'default',
          schedule: '0 2 * * *',
          concurrencyPolicy: 'Forbid',
          suspend: false,
          active: 0,
          totalExecutions: 3,
          jobTemplate: { description: 'Run checks', agentRef: { name: 'worker-1' } },
          createdAt: '2026-01-01T00:00:00Z',
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit nightly' })).toBeTruthy();
    expect((screen.getByLabelText(/^Name/i) as HTMLInputElement).disabled).toBe(true);
  });

  it('CronJobForm: edit sends only the changed fields', async () => {
    renderWithProviders(
      <CronJobForm
        mode="edit"
        initial={{
          name: 'nightly',
          namespace: 'default',
          schedule: '0 2 * * *',
          concurrencyPolicy: 'Forbid',
          suspend: false,
          active: 0,
          totalExecutions: 3,
          generation: 4,
          jobTemplate: {
            description: 'Run checks',
            agentRef: { name: 'worker-1' },
            spec: { description: 'Run checks', agentRef: { name: 'worker-1' }, project: 'web-app' },
          },
          spec: {
            schedule: '0 2 * * *',
            concurrencyPolicy: 'Forbid',
            jobTemplate: {
              spec: { description: 'Run checks', agentRef: { name: 'worker-1' }, project: 'web-app' },
            },
          },
          createdAt: '2026-01-01T00:00:00Z',
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit nightly' })).toBeTruthy();

    fireEvent.click(screen.getAllByRole('button', { name: /Job Template/i }).pop() as HTMLElement);
    const descInput = screen.getByPlaceholderText('Describe what each scheduled job should do...');
    fireEvent.change(descInput, { target: { value: 'Run nightly checks' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }));

    await waitFor(() => {
      expect(api.patchCronJob).toHaveBeenCalledWith('default', 'nightly', {
        generation: 4,
        spec: { jobTemplate: { spec: { description: 'Run nightly checks' } } },
      });
    });
  });

  it('ProjectForm: create/edit parity and immutable name on edit', () => {
    const { unmount } = renderWithProviders(
      <ProjectForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.getByRole('heading', { name: 'New Project' })).toBeTruthy();
    unmount();

    renderWithProviders(
      <ProjectForm
        mode="edit"
        initial={{
          name: 'alpha',
          namespace: 'default',
          repos: [],
          agents: [],
          valid: true,
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit alpha' })).toBeTruthy();
    expect((screen.getByLabelText(/^Name/i) as HTMLInputElement).disabled).toBe(true);
  });

  it('TeamForm: create/edit parity and immutable name on edit', () => {
    const { unmount } = renderWithProviders(
      <TeamForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.getByRole('heading', { name: 'New Team' })).toBeTruthy();
    unmount();

    renderWithProviders(
      <TeamForm
        mode="edit"
        namespace="default"
        initial={{
          group: 'platform',
          secretName: 'kubeadp-group-platform',
          valid: true,
          members: [],
          jobs: { running: 0, queued: 0, failed: 0 } as any,
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit platform' })).toBeTruthy();
    expect((screen.getByLabelText(/^Name/i) as HTMLInputElement).disabled).toBe(true);
  });

  it('RegistryForm: create/edit parity and collapsible sections', () => {
    const { unmount } = renderWithProviders(
      <RegistryForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.getByRole('heading', { name: 'New Registry' })).toBeTruthy();
    const expandBtn = screen.getByRole('button', { name: /Expand All/i });
    fireEvent.click(expandBtn);
    expect(screen.getByRole('button', { name: /Collapse All/i })).toBeTruthy();
    unmount();

    renderWithProviders(
      <RegistryForm
        mode="edit"
        initial={{
          name: 'catalog',
          namespace: 'default',
          summary: { images: 0, skills: 0, plugins: 0, readyCount: 0, totalCount: 0 },
          createdAt: '2026-01-01T00:00:00Z',
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit catalog' })).toBeTruthy();
    expect((screen.getByLabelText(/^Name/i) as HTMLInputElement).disabled).toBe(true);
  });

  it('ConfigForm: renders edit form with collapsible sections', () => {
    renderWithProviders(
      <ConfigForm
        initial={{
          name: 'cluster',
          cleanup: { ttlSecondsAfterFinished: 3600, maxRetainedJobs: 100 },
        } as any}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit Cluster Configuration' })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Save Changes/i })).toBeTruthy();
  });
});
