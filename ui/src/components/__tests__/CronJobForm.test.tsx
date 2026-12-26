import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import CronJobForm from '../CronJobForm';
import { ToastProvider } from '../../contexts/ToastContext';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import api, { CronJob } from '../../api/client';
import { openSection, pick } from '../../test/forms';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  // Both the default and the named `api` export must point at the mock object:
  // some components (AccessFormSection) import the named export.
  const mockApi = {
    ...actual.api,
    listReferences: vi.fn().mockResolvedValue({ items: ['run-cm'] }),
    listAllAgents: vi.fn().mockResolvedValue({
      agents: [{ name: 'worker-1', namespace: 'default', hosts: ['jobs'], engine: 'opencode', projects: [{ name: 'web-app' }] }],
      total: 1,
    }),
    listProjects: vi.fn().mockResolvedValue({ projects: [{ name: 'web-app', namespace: 'default', repos: [] }], total: 1 }),
    listProjectRepoBranches: vi.fn().mockResolvedValue({ branches: [], default: '' }),
    getAgentWorkerModels: vi.fn().mockResolvedValue([{ id: 'mock/mock-model' }]),
    getAccessRoles: vi.fn().mockResolvedValue({ roles: [], operatorGrantAny: false }),
    createCronJob: vi.fn(),
    patchCronJob: vi.fn(),
  };
  return { ...actual, api: mockApi, default: mockApi };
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

// A CronJob with every form-visible field set, as the server returns it.
// `spec` is the stored CronJobSpec; `jobTemplate.spec` is the stored JobSpec.
const STORED_JOB_SPEC: Record<string, unknown> = {
  description: 'nightly review',
  agentRef: { name: 'worker-1' },
  contexts: [{ type: 'Text', name: 'note', text: 'hello' }],
  project: 'workspace',
  gitRef: 'develop',
  model: 'claude-3-5-sonnet',
  effort: 'high',
  plan: true,
  sandbox: true,
  addDirs: ['/opt/extra', '/data'],
  printTimeout: '30s',
  proxy: 'http://proxy:3128',
  hindsight: { enabled: true, query: 'recall', turnSync: true },
  fromPatch: { configMapKeyRef: { name: 'patch-cm', key: 'p1', optional: true } },
  fromWorktree: '/wt/feature',
  maxRuntime: '2h',
  stallPolicy: { enabled: true, threshold: '20m', maxRetries: 3, backoff: '1m', backoffMax: '10m' },
  timeout: '30m',
  attach: { jobId: 'job-123' },
};

const STORED_CRONJOB_SPEC: Record<string, unknown> = {
  schedule: '0 9 * * 1-5',
  timeZone: 'UTC',
  concurrencyPolicy: 'Forbid',
  maxRetainedJobs: 10,
  startingDeadlineSeconds: 300,
  suspend: false,
  jobTemplate: { spec: STORED_JOB_SPEC },
};

const SAMPLE_CRONJOB: CronJob = {
  name: 'nightly',
  namespace: 'default',
  schedule: '0 9 * * 1-5',
  timeZone: 'UTC',
  concurrencyPolicy: 'Forbid',
  suspend: false,
  maxRetainedJobs: 10,
  startingDeadlineSeconds: 300,
  active: 0,
  totalExecutions: 0,
  jobTemplate: {
    description: 'nightly review',
    agentRef: { name: 'worker-1' },
    contexts: [{ type: 'Text', name: 'note', text: 'hello' }],
    spec: STORED_JOB_SPEC,
  },
  spec: STORED_CRONJOB_SPEC,
  createdAt: '2026-12-01T00:00:00Z',
  generation: 7,
};

describe('CronJob round-trip (stored spec -> form -> patch)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
  });

  it('round-trips an unchanged CronJob to an empty spec patch', async () => {
    vi.mocked(api.patchCronJob).mockResolvedValue(SAMPLE_CRONJOB);
    const onSuccess = vi.fn();
    renderWithProviders(
      <CronJobForm mode="edit" initial={SAMPLE_CRONJOB} onSuccess={onSuccess} onCancel={vi.fn()} />,
    );

    // Wait for the agent list to load so the form is fully rendered.
    await waitFor(() => {
      expect(api.listAllAgents).toHaveBeenCalled();
    });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchCronJob).toHaveBeenCalledWith(
        'default',
        'nightly',
        expect.objectContaining({ generation: 7, spec: {} }),
      );
    });
    expect(api.createCronJob).not.toHaveBeenCalled();
  });

  it('patches only the changed field when the schedule changes', async () => {
    vi.mocked(api.patchCronJob).mockResolvedValue(SAMPLE_CRONJOB);
    renderWithProviders(
      <CronJobForm mode="edit" initial={SAMPLE_CRONJOB} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    await waitFor(() => {
      expect(api.listAllAgents).toHaveBeenCalled();
    });

    const scheduleInput = screen.getByPlaceholderText('0 9 * * 1-5');
    fireEvent.change(scheduleInput, { target: { value: '0 9 * * 1' } });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchCronJob).toHaveBeenCalledWith(
        'default',
        'nightly',
        expect.objectContaining({ generation: 7, spec: { schedule: '0 9 * * 1' } }),
      );
    });
  });

  it('has no attach control and never sends attach on create', async () => {
    vi.mocked(api.createCronJob).mockResolvedValue(SAMPLE_CRONJOB);
    renderWithProviders(
      <CronJobForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    await waitFor(() => {
      expect(api.listAllAgents).toHaveBeenCalled();
    });

    expect(screen.queryByLabelText(/Attach Job/i)).not.toBeInTheDocument();

    expect(screen.queryByLabelText(/Attach Job/i)).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'nightly' } });
    await pick('agent', 'worker-1');
    await waitFor(() => expect(document.getElementById('project')).toHaveTextContent('web-app'));
    await pick('job-model', 'mock/mock-model');

    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(api.createCronJob).toHaveBeenCalledWith(
        'default',
        expect.objectContaining({ schedule: '0 9 * * 1-5', agentRef: { name: 'worker-1' }, project: 'web-app', model: 'mock/mock-model' }),
      );
    });
    const payload = vi.mocked(api.createCronJob).mock.calls[0][1] as unknown as Record<string, unknown>;
    expect(payload).not.toHaveProperty('attach');
  });

  it('sends skills, MCP servers, and instructions in the job template', async () => {
    vi.mocked(api.createCronJob).mockResolvedValue(SAMPLE_CRONJOB);
    renderWithProviders(<CronJobForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    await waitFor(() => {
      expect(api.listAllAgents).toHaveBeenCalled();
    });

    await pick('agent', 'worker-1');
    openSection('section-skills');
    fireEvent.click(screen.getByRole('button', { name: /\+ Add Skill/i }));
    fireEvent.change(screen.getByPlaceholderText('team-skills'), { target: { value: 'design' } });
    fireEvent.change(screen.getByPlaceholderText('https://example.org/org/skills.git'), {
      target: { value: 'https://example.org/skills.git' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Add Skill' }));

    openSection('section-mcp-servers');
    fireEvent.click(screen.getByRole('button', { name: /\+ Add MCP Server/i }));
    fireEvent.change(document.getElementById('mcp-name')!, { target: { value: 'fs' } });
    fireEvent.change(document.getElementById('mcp-package')!, {
      target: { value: 'pkg-fs' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Add MCP Server' }));

    openSection('section-instructions');
    await pick('job-instructions-name', 'run-cm');
    fireEvent.change(screen.getByPlaceholderText('instructions.md'), {
      target: { value: 'instructions.md' },
    });

    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'nightly' } });
    await waitFor(() => expect(document.getElementById('project')).toHaveTextContent('web-app'));
    await pick('job-model', 'mock/mock-model');

    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(api.createCronJob).toHaveBeenCalledWith(
        'default',
        expect.objectContaining({
          schedule: '0 9 * * 1-5',
          agentRef: { name: 'worker-1' },
          skills: [{ name: 'design', git: { repository: 'https://example.org/skills.git' } }],
          mcpServers: [{ name: 'fs', package: 'pkg-fs' }],
          instructions: { name: 'run-cm', key: 'instructions.md' },
        }),
      );
    });
  });

  it('sends sandbox grant changes in the job template patch', async () => {
    vi.mocked(api.patchCronJob).mockResolvedValue(SAMPLE_CRONJOB);
    renderWithProviders(
      <CronJobForm mode="edit" initial={SAMPLE_CRONJOB} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    await waitFor(() => {
      expect(api.listAllAgents).toHaveBeenCalled();
    });

    openSection('section-grants');
    const roInput = within(document.getElementById('section-grants')!).getByPlaceholderText('/opt/tools');
    fireEvent.change(roInput, { target: { value: '/opt/bin' } });
    fireEvent.keyDown(roInput, { key: 'Enter' });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchCronJob).toHaveBeenCalledWith(
        'default',
        'nightly',
        expect.objectContaining({
          generation: 7,
          spec: { jobTemplate: { spec: { grants: { roPaths: ['/opt/bin'] } } } },
        }),
      );
    });
  });

  it('previews the next executions in the form time zone', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-24T00:00:00Z'));
    try {
      const tokyo: CronJob = {
        ...SAMPLE_CRONJOB,
        schedule: '0 17 * * *',
        timeZone: 'Asia/Tokyo',
        spec: { ...STORED_CRONJOB_SPEC, schedule: '0 17 * * *', timeZone: 'Asia/Tokyo' },
      };
      vi.mocked(api.patchCronJob).mockResolvedValue(tokyo);
      renderWithProviders(
        <CronJobForm mode="edit" initial={tokyo} onSuccess={vi.fn()} onCancel={vi.fn()} />,
      );
      expect(screen.getByText('Next 5 Runs (Asia/Tokyo)')).toBeTruthy();
      // 17:00 JST is 08:00 UTC, so the first run stays on 24 Dec in the zone.
      expect(screen.getAllByText('17:00')).toHaveLength(5);
      expect(screen.getAllByText(/Thu 24 Dec/)[0]).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it('shows a live cron error in the editor and previews a named weekday', async () => {
    renderWithProviders(<CronJobForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    await waitFor(() => expect(api.listAllAgents).toHaveBeenCalled());
    const schedule = screen.getByPlaceholderText('0 9 * * 1-5');
    fireEvent.change(schedule, { target: { value: '61 * * * *' } });
    expect(screen.getByText('Invalid cron expression.')).toBeTruthy();
    expect(screen.queryByText(/Next \d+ Runs/)).toBeNull();
    fireEvent.change(schedule, { target: { value: '0 9 * * MON' } });
    expect(screen.queryByText('Invalid cron expression.')).toBeNull();
    await screen.findByText(/Next 5 Runs/);
  });

  it('sends the display name of the jobs and leaves the server defaults unset', async () => {
    vi.mocked(api.createCronJob).mockResolvedValue(SAMPLE_CRONJOB);
    renderWithProviders(<CronJobForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'nightly' } });
    fireEvent.change(document.getElementById('displayName')!, { target: { value: 'Nightly review' } });
    await pick('agent', 'worker-1');
    await waitFor(() => expect(document.getElementById('project')).toHaveTextContent('web-app'));
    await pick('job-model', 'mock/mock-model');
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    await waitFor(() => expect(api.createCronJob).toHaveBeenCalled());
    const [namespace, payload] = vi.mocked(api.createCronJob).mock.calls[0];
    expect(namespace).toBe('default');
    expect(payload.displayName).toBe('Nightly review');
    expect(payload.maxRetainedJobs).toBeUndefined();
  });

  it('names the changes in words', async () => {
    renderWithProviders(
      <CronJobForm mode="edit" initial={SAMPLE_CRONJOB} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.change(document.getElementById('description')!, { target: { value: 'weekly review' } });
    fireEvent.click(screen.getByRole('button', { name: 'Changes (1)' }));
    expect(screen.getByText(/Description: nightly review → weekly review/)).toBeInTheDocument();
  });

  it('rejects the @daily descriptor the server does not accept', async () => {
    vi.mocked(api.createCronJob).mockResolvedValue(SAMPLE_CRONJOB);
    renderWithProviders(<CronJobForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    await waitFor(() => expect(api.listAllAgents).toHaveBeenCalled());
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'nightly' } });
    await pick('agent', 'worker-1');
    await waitFor(() => expect(document.getElementById('project')).toHaveTextContent('web-app'));
    fireEvent.change(screen.getByPlaceholderText('0 9 * * 1-5'), { target: { value: '@daily' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    // The message renders both in the editor and in the validation summary.
    expect(screen.getAllByText('Expected exactly 5 fields: minute, hour, day, month, weekday.').length).toBeGreaterThan(0);
    expect(api.createCronJob).not.toHaveBeenCalled();
  });

  it('rejects a fractional Max Retained Jobs instead of truncating it', async () => {
    vi.mocked(api.createCronJob).mockResolvedValue(SAMPLE_CRONJOB);
    renderWithProviders(<CronJobForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    await waitFor(() => expect(api.listAllAgents).toHaveBeenCalled());
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'nightly' } });
    await pick('agent', 'worker-1');
    await waitFor(() => expect(document.getElementById('project')).toHaveTextContent('web-app'));
    // The input is type="number": a browser will not accept "1x", but it does
    // accept a fraction like "1.5", which parseInt used to silently truncate to 1.
    openSection('section-runs');
    fireEvent.change(document.getElementById('maxRetainedJobs')!, { target: { value: '1.5' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    // The message renders both under the field and in the validation summary.
    expect(screen.getAllByText('Must be a whole number of at least 1.').length).toBeGreaterThan(0);
    expect(api.createCronJob).not.toHaveBeenCalled();
  });

  it('sends access: null in the job spec when all stored access roles are removed', async () => {
    const role = { kind: 'Role', name: 'viewer', namespace: 'default' };
    const withAccess: CronJob = {
      ...SAMPLE_CRONJOB,
      jobTemplate: {
        ...SAMPLE_CRONJOB.jobTemplate,
        spec: { ...STORED_JOB_SPEC, access: { roles: [role] } },
      },
      spec: {
        ...STORED_CRONJOB_SPEC,
        jobTemplate: { spec: { ...STORED_JOB_SPEC, access: { roles: [role] } } },
      },
    };
    vi.mocked(api.patchCronJob).mockResolvedValue(withAccess);
    renderWithProviders(
      <CronJobForm mode="edit" initial={withAccess} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    await waitFor(() => {
      expect(api.listAllAgents).toHaveBeenCalled();
    });

    openSection('section-access');
    // The role row renders in both the desktop table and the mobile list.
    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Remove' }).length).toBeGreaterThan(0);
    });
    fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[0]);

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchCronJob).toHaveBeenCalledWith(
        'default',
        'nightly',
        expect.objectContaining({
          generation: 7,
          spec: expect.objectContaining({
            jobTemplate: { spec: expect.objectContaining({ access: null }) },
          }),
        }),
      );
    });
  });
});
