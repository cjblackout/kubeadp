import { describe, it, expect, beforeEach, vi } from 'vitest';
import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { Routes, Route } from 'react-router-dom';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import api from '../../api/client';
import ResourceListPage from '../ResourceListPage';
import { teamsKind } from '../kinds/teams';
const TeamsPage = () => <ResourceListPage spec={teamsKind} />;
import ResourceDetailPage from '../ResourceDetailPage';

function setNs(ns: string) {
  document.cookie = `kubeadp_namespace=${encodeURIComponent(ns)};path=/`;
}

function renderTeamDetail(namespace: string, group: string) {
  return renderWithProviders(
    <Routes>
      <Route path="/teams/:namespace/:name" element={<ResourceDetailPage spec={teamsKind} />} />
    </Routes>,
    { initialEntries: [`/teams/${namespace}/${group}`] }
  );
}

describe('TeamsPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
    setNs('test');
  });

  it('renders page title and description', () => {
    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });
    expect(screen.getByText('Teams')).toBeInTheDocument();
  });

  it('renders a team row per peer group and links to the detail page', async () => {
    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Teams' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Teams' });
    for (const col of ['Name', 'State', 'Members', 'Session Hosts', 'Policy', 'Age']) {
      expect(within(table).getByRole('columnheader', { name: col })).toBeInTheDocument();
    }
    expect(within(table).getByRole('link', { name: 'dev-team' })).toHaveAttribute(
      'href',
      '/teams/test/dev-team'
    );
  });

  it('shows member and orchestrator counts in the team row', async () => {
    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Teams' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Teams' });
    expect(within(table).getAllByText('3').length).toBeGreaterThan(0);
    expect(within(table).getAllByText('1').length).toBeGreaterThan(0);
  });

  it('deletes the selected teams from the Actions dropdown after confirmation', async () => {
    const user = userEvent.setup();
    const remove = vi.spyOn(api, 'deleteTeam').mockResolvedValue(undefined as never);
    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });

    const table = await screen.findByRole('table', { name: 'Teams' });
    await within(table).findAllByRole('row');
    expect(within(table).queryAllByRole('checkbox')).toEqual([]);
    await user.click(screen.getByRole('button', { name: 'Select' }));
    await user.click(within(table).getAllByRole('checkbox', { name: /Select team / })[0]);
    expect(screen.getByText(/team selected/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Actions' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Delete Selected' }));
    expect(remove).not.toHaveBeenCalled();
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }));
    expect(remove).toHaveBeenCalled();
  });

  it('shows the empty state when there are no teams', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/teams', () =>
        HttpResponse.json({ teams: [], total: 0 })
      )
    );

    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });

    await waitFor(() => {
      expect(screen.getByText('No Teams')).toBeInTheDocument();
    });
  });
});

describe('TeamDetailPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders the team header, health and Sessions/Jobs sections', async () => {
    renderTeamDetail('test', 'dev-team');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'dev-team' })).toBeInTheDocument();
    });

    expect(screen.getByText('Healthy')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Agents' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Sessions' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Jobs' })).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Topology' })).not.toBeInTheDocument();
  });

  it('shows sessions and jobs from two agents with Agent links and empty/no-right states', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/teams/:group', () =>
        HttpResponse.json({
          group: 'dev-team',
          namespace: 'test',
          members: [
            {
              name: 'orch-a',
              hosts: ['sessions'],
              ready: true,
              activeJobs: 0,
              sessions: [{ name: 'sess-1', jobs: [{ name: 'job-b', state: 'running' }] }],
            },
            { name: 'worker-b', hosts: ['jobs'], ready: true, activeJobs: 1 },
            { name: 'worker-c', hosts: ['jobs'], ready: true, activeJobs: 0 },
          ],
          jobs: { running: 1, queued: 0 },
          conditions: [],
        }),
      ),
      http.get('/api/v1/namespaces/:namespace/agentsessions', () =>
        HttpResponse.json({
          sessions: [
            {
              name: 'sess-1',
              namespace: 'test',
              agentName: 'orch-a',
              phase: 'Running',
              createdAt: '2026-12-25T10:00:00Z',
            },
            {
              name: 'sess-other-team',
              namespace: 'test',
              agentName: 'other-orch',
              phase: 'Running',
              createdAt: '2026-12-25T11:00:00Z',
            },
          ],
          total: 2,
        }),
      ),
      http.get('/api/v1/namespaces/:namespace/jobs', () =>
        HttpResponse.json({
          jobs: [
            {
              name: 'job-b',
              namespace: 'test',
              phase: 'Running',
              agentRef: { name: 'worker-b' },
              session: { id: 'ses_engine', title: 'Engine conversation' },
              jobId: 'abc12345',
              createdAt: '2026-12-25T10:05:00Z',
            },
            {
              name: 'job-c',
              namespace: 'test',
              phase: 'Completed',
              agentRef: { name: 'worker-c' },
              jobId: 'def67890',
              createdAt: '2026-12-25T11:05:00Z',
            },
            {
              name: 'job-other-team',
              namespace: 'test',
              phase: 'Running',
              agentRef: { name: 'unrelated-worker' },
              createdAt: '2026-12-25T12:00:00Z',
            },
          ],
          total: 3,
        }),
      ),
    );

    renderTeamDetail('test', 'dev-team');

    await waitFor(() => {
      expect(screen.getAllByText('sess-1').length).toBeGreaterThanOrEqual(1);
      expect(screen.getByText('job-b')).toBeInTheDocument();
      expect(screen.getByText('job-c')).toBeInTheDocument();
    });
    expect(screen.queryByText('sess-other-team')).not.toBeInTheDocument();
    expect(screen.queryByText('job-other-team')).not.toBeInTheDocument();

    const jobBLink = screen.getByRole('link', { name: 'job-b' });
    expect(jobBLink).toHaveAttribute('href', '/jobs/test/job-b');
    // The badge names the session that started the job, on the agent that
    // hosts it, and not the conversation of the engine.
    const startedBy = screen
      .getAllByRole('link', { name: /sess-1/ })
      .filter((l) => l.getAttribute('href') === '/agents/test/orch-a?session=sess-1');
    expect(startedBy).toHaveLength(1);
    expect(screen.queryByText('Engine conversation')).not.toBeInTheDocument();
    const workerBLinks = screen.getAllByRole('link', { name: 'worker-b' });
    expect(workerBLinks.some((l) => l.getAttribute('href') === '/agents/test/worker-b')).toBe(true);
  });

  it('hides Sessions and Jobs sections when no team agent hosts them', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/teams/:group', () =>
        HttpResponse.json({
          group: 'empty-team',
          namespace: 'test',
          members: [],
          jobs: { running: 0, queued: 0 },
          conditions: [],
        }),
      ),
    );

    renderTeamDetail('test', 'empty-team');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'empty-team' })).toBeInTheDocument();
    });
    expect(screen.getByRole('heading', { name: 'Agents' })).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Sessions' })).not.toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Jobs' })).not.toBeInTheDocument();
  });

  it('shows an error when the caller lacks permission to list jobs', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/teams/:group', () =>
        HttpResponse.json({
          group: 'dev-team',
          namespace: 'test',
          members: [{ name: 'worker-b', hosts: ['jobs'], ready: true, activeJobs: 0 }],
          jobs: { running: 0, queued: 0 },
          conditions: [],
        }),
      ),
      http.get('/api/v1/namespaces/:namespace/jobs', () =>
        HttpResponse.json({ error: 'Forbidden' }, { status: 403 }),
      ),
    );

    renderTeamDetail('test', 'dev-team');

    await waitFor(() => {
      expect(screen.getByText(/Could not load jobs:/i)).toBeInTheDocument();
    });
  });

  it('shows a not found card when the team does not exist', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/teams/:group', () =>
        HttpResponse.json({ error: 'Team not found' }, { status: 404 })
      )
    );

    renderTeamDetail('test', 'nope');

    await waitFor(() => {
      expect(screen.getByText('Team Not Found')).toBeInTheDocument();
      expect(screen.getByText(/Team "nope" not found in namespace "test"\./)).toBeInTheDocument();
    });
  });

  it('polls the team detail query every 5 seconds', async () => {
    vi.useFakeTimers();
    const getTeam = vi.spyOn(api, 'getTeam').mockResolvedValue({
      item: {
        group: 'dev-team',
        namespace: 'test',
        members: [],
        jobs: { running: 0, queued: 0 },
        conditions: [],
      },
      namespace: 'test',
    } as never);
    try {
      renderTeamDetail('test', 'dev-team');

      await act(async () => {
        await vi.advanceTimersByTimeAsync(0);
      });
      expect(screen.getByRole('heading', { name: 'dev-team' })).toBeInTheDocument();
      const callsBefore = getTeam.mock.calls.length;
      expect(callsBefore).toBeGreaterThanOrEqual(1);

      // Advancing the polling interval should fire a second GET for the team.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5000);
      });
      expect(getTeam.mock.calls.length).toBeGreaterThan(callsBefore);
    } finally {
      vi.useRealTimers();
      vi.restoreAllMocks();
    }
  });
});
