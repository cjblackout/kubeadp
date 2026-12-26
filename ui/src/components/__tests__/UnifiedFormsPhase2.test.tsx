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
      listStorageClasses: vi.fn().mockResolvedValue({
        items: [{ name: 'standard', provisioner: 'rancher.io/local-path', default: true }],
      }),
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
    expect(screen.getByRole('heading', { name: 'New Template' })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Expand All/i })).toBeTruthy();
    expect((screen.getByLabelText(/^Name( \*)?$/) as HTMLInputElement).disabled).toBe(false);
    unmount();

    renderWithProviders(
      <AgentTemplateForm
        mode="edit"
        initial={{
          name: 'base-worker',
          namespace: 'default',
          hosts: ['jobs'],
          generation: 2,
          spec: {
            hosts: ['jobs'],
            teamRef: { name: 'default' },
            workspaceDir: '/workspace',
            persistence: { workspace: { size: '10Gi' } },
          },
          credentialsCount: 0,
          pluginsCount: 0,
          createdAt: '2026-01-01T00:00:00Z',
          agentCount: 1,
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit base-worker' })).toBeTruthy();
    expect((screen.getByLabelText(/^Name( \*)?$/) as HTMLInputElement).disabled).toBe(true);
    expect(screen.getAllByText('Fixed after creation.')).toHaveLength(2);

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

  it('JobForm: renders its sections', () => {
    renderWithProviders(<JobForm onSuccess={vi.fn()} onCancel={vi.fn()} />);
    expect(screen.getByRole('heading', { name: 'New Job' })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Expand All/i })).toBeTruthy();
  });

  it('JobForm: a job without a project is not sent', () => {
    renderWithProviders(<JobForm onSuccess={vi.fn()} onCancel={vi.fn()} />);
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'Run checks' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    expect(screen.getAllByText('Project is required.').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Model is required.').length).toBeGreaterThan(0);
    expect(api.createJob).not.toHaveBeenCalled();
  });

  it('CronJobForm: create and edit show the same form', () => {
    const { unmount } = renderWithProviders(
      <CronJobForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.getByRole('heading', { name: 'New Cron Job' })).toBeTruthy();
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
    expect(screen.queryByRole('button', { name: 'Set Name' })).toBeNull();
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
            spec: { description: 'Run checks', agentRef: { name: 'worker-1' }, project: 'web-app', model: 'mock/mock-model' },
          },
          spec: {
            schedule: '0 2 * * *',
            concurrencyPolicy: 'Forbid',
            jobTemplate: {
              spec: { description: 'Run checks', agentRef: { name: 'worker-1' }, project: 'web-app', model: 'mock/mock-model' },
            },
          },
          createdAt: '2026-01-01T00:00:00Z',
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit nightly' })).toBeTruthy();

    const descInput = screen.getByLabelText(/^Prompt/);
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
    expect((screen.getByLabelText(/^Name( \*)?$/) as HTMLInputElement).disabled).toBe(true);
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
          valid: true,
          members: [],
          jobs: { running: 0, queued: 0, failed: 0 } as any,
        }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    expect(screen.getByRole('heading', { name: 'Edit platform' })).toBeTruthy();
    expect((screen.getByLabelText(/^Name( \*)?$/) as HTMLInputElement).disabled).toBe(true);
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
