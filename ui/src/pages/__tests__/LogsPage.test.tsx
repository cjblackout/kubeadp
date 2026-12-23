import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import api, { type Agent, type AgentSession, type Job, type LogEntry } from '../../api/client';
import LogsPage from '../LogsPage';

const { navigateMock } = vi.hoisted(() => ({ navigateMock: vi.fn() }));

vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  return { ...actual, useNavigate: () => navigateMock };
});

const workerEntries: LogEntry[] = [
  { ts: '2026-12-20T09:00:01Z', plane: 'control', kind: 'status', level: 'info', text: 'Job submitted to worker', job_id: 'j-42' },
  { ts: '2026-12-20T09:00:02Z', plane: 'control', kind: 'provider_error', level: 'error', text: 'Model provider failed', job_id: 'j-42' },
  { ts: '2026-12-20T09:00:03Z', plane: 'control', kind: 'status', level: 'info', text: 'Session thread for sess-1 started', job_id: 'sess-1' },
];

function spyAgentFixtures() {
  vi.spyOn(api, 'listAgents').mockResolvedValue({
    agents: [
      { name: 'worker-agent', namespace: 'default' } as unknown as Agent,
      { name: 'dead-agent', namespace: 'default' } as unknown as Agent,
    ],
    total: 2,
  });
  vi.spyOn(api, 'listJobs').mockResolvedValue({
    jobs: [
      { name: 'job-1', namespace: 'default', phase: 'Running', jobId: 'j-42', createdAt: '2026-12-20T08:00:00Z' } as Job,
    ],
    total: 1,
  });
  vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
    sessions: [
      { name: 'sess-1', namespace: 'default', agentName: 'worker-agent', phase: 'Running' } as unknown as AgentSession,
    ],
    total: 1,
  });
  vi.spyOn(api, 'getAgentWorkerLogs').mockImplementation((_ns: string, name: string) =>
    name === 'dead-agent'
      ? Promise.reject(new Error('agent offline'))
      : Promise.resolve({ entries: workerEntries, unknown_lines: 0 }),
  );
}

async function selectSourceOption(user: ReturnType<typeof userEvent.setup>, label: string) {
  await user.click(screen.getByRole('button', { name: 'Source' }));
  await user.click(await screen.findByRole('option', { name: label }));
}

describe('LogsPage', () => {
  beforeEach(() => {
    navigateMock.mockClear();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    // Drop the namespace cookie set by the agent-mode tests.
    document.cookie.split(';').forEach((c) => {
      document.cookie = `${c.trim().split('=')[0]}=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/`;
    });
  });

  it('renders the heading, the controls and the streamed log lines', async () => {
    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Logs' })).toBeInTheDocument();
    });
    expect(screen.getByLabelText('Source')).toBeInTheDocument();
    expect(screen.getByLabelText('Level')).toBeInTheDocument();
    expect(screen.getByLabelText('Search log lines')).toBeInTheDocument();
    expect(screen.getByLabelText('Follow')).toBeInTheDocument();
    expect(screen.getByLabelText('Previous Container')).toBeInTheDocument();

    // The first source is followed by default; wait for a streamed line.
    await waitFor(() => {
      expect(screen.getByText('Reconciling agent')).toBeInTheDocument();
    }, { timeout: 3000 });
  });

  it('shows a not-permitted state when the caller cannot read the logs', async () => {
    server.use(
      http.get('/api/v1/system/logs', () =>
        HttpResponse.json({ error: 'forbidden' }, { status: 403 }),
      ),
    );

    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });

    await waitFor(() => {
      expect(screen.getByText('Not Permitted')).toBeInTheDocument();
    });
  });
});

describe('LogsPage agent sources', () => {
  it('shows all agents together with the Agent column, job and session links and a warn line for an unreachable agent', async () => {
    document.cookie = 'kubeadp_namespace=default;path=/';
    spyAgentFixtures();
    const user = userEvent.setup();

    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });
    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Logs' })).toBeInTheDocument();
    });

    await user.click(screen.getByLabelText('Follow'));
    await selectSourceOption(user, 'All Agents');

    expect(screen.getByRole('columnheader', { name: 'Agent' })).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByText('Job submitted to worker')).toBeInTheDocument();
    });
    expect(screen.getByText('Agent dead-agent is not reachable.')).toBeInTheDocument();

    // The Object cell links the entry to its job by worker job id.
    const [jobLink] = await screen.findAllByRole('button', { name: 'job-1' });
    await user.click(jobLink);
    expect(navigateMock).toHaveBeenCalledWith('/jobs/default/job-1');

    // The entry whose worker id matches a session links to the session.
    expect(screen.getByRole('button', { name: 'sess-1' })).toBeInTheDocument();

    // The job filter keeps only entries of the filtered job.
    await user.type(screen.getByLabelText('Filter by job'), 'job-1');
    await waitFor(() => {
      expect(screen.queryByText('Session thread for sess-1 started')).not.toBeInTheDocument();
    });
    expect(screen.getByText('Job submitted to worker')).toBeInTheDocument();
  });

  it('shows a single agent and filters its entries by level', async () => {
    document.cookie = 'kubeadp_namespace=default;path=/';
    spyAgentFixtures();
    const user = userEvent.setup();

    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });
    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Logs' })).toBeInTheDocument();
    });

    await user.click(screen.getByLabelText('Follow'));
    await selectSourceOption(user, 'worker-agent');
    await waitFor(() => {
      expect(screen.getByText('Job submitted to worker')).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Level' }));
    await user.click(await screen.findByRole('option', { name: 'Error' }));

    await waitFor(() => {
      expect(screen.queryByText('Job submitted to worker')).not.toBeInTheDocument();
    });
    expect(screen.getByText('Model provider failed')).toBeInTheDocument();
  });

  it('reads each agent once when jobs and sessions may not be listed', async () => {
    document.cookie = 'kubeadp_namespace=default;path=/';
    spyAgentFixtures();
    vi.mocked(api.getAgentWorkerLogs).mockClear();
    vi.spyOn(api, 'listJobs').mockRejectedValue(new Error('forbidden'));
    vi.spyOn(api, 'listAgentSessions').mockRejectedValue(new Error('forbidden'));
    const user = userEvent.setup();

    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });
    await user.click(await screen.findByLabelText('Follow'));
    await selectSourceOption(user, 'All Agents');
    expect(await screen.findByText('Job submitted to worker')).toBeInTheDocument();
    await new Promise((r) => setTimeout(r, 300));

    expect(api.getAgentWorkerLogs).toHaveBeenCalledTimes(2);
    expect(screen.getByText('Job submitted to worker')).toBeInTheDocument();
  });
});
