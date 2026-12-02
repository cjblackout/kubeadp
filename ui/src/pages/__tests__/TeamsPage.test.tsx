import { describe, it, expect, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { Routes, Route } from 'react-router-dom';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import TeamsPage from '../TeamsPage';
import TeamDetailPage from '../TeamDetailPage';

function setNs(ns: string) {
  document.cookie = `kubeadp_namespace=${encodeURIComponent(ns)};path=/`;
}

function renderTeamDetail(namespace: string, group: string) {
  return renderWithProviders(
    <Routes>
      <Route path="/teams/:namespace/:group" element={<TeamDetailPage />} />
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

  it('renders a team card per peer group and links to the detail page', async () => {
    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'dev-team' })).toBeInTheDocument();
    });

    const link = screen.getByText('dev-team').closest('a');
    expect(link).toHaveAttribute('href', '/teams/test/dev-team');
  });

  it('shows member and job counts on the team card', async () => {
    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'dev-team' })).toBeInTheDocument();
    });

    // dev-team has 3 members and 1 orchestrator
    expect(screen.getAllByText('3').length).toBeGreaterThan(0);
    expect(screen.getAllByText('1').length).toBeGreaterThan(0);
  });

  it('shows the empty state with a docs link when there are no teams', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/teams', () =>
        HttpResponse.json({ teams: [], total: 0 })
      )
    );

    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });

    await waitFor(() => {
      expect(screen.getByText('No teams yet')).toBeInTheDocument();
    });

    expect(
      screen.getByText('Read about agent roles and teams').closest('a')
    ).toHaveAttribute('href', '/docs/features/agent-roles');
  });
});

describe('TeamDetailPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders the team header, health and secret name', async () => {
    renderTeamDetail('test', 'dev-team');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'dev-team' })).toBeInTheDocument();
    });

    // Not all members are ready (suspended-agent is not ready)
    expect(screen.getByText('Not ready')).toBeInTheDocument();
    expect(screen.getByText('Topology')).toBeInTheDocument();
  });

  it('renders the orchestrator -> session -> job -> worker topology with links', async () => {
    renderTeamDetail('test', 'dev-team');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'dev-team' })).toBeInTheDocument();
    });

    // Orchestrator member links to its agent page
    const orch = await screen.findByText('server-agent');
    expect(orch.closest('a')).toHaveAttribute('href', '/agents/test/server-agent');

    // Session node links to the session page and shows restarts
    const s1 = await screen.findByText('s1');
    expect(s1.closest('a')).toHaveAttribute('href', '/sessions/test/s1');
    expect(screen.getByText('1 restarts')).toBeInTheDocument();

    // Adopted jobs of the session link to their job pages
    const job = await screen.findByText('gen-api-docs');
    expect(job.closest('a')).toHaveAttribute('href', '/jobs/test/gen-api-docs');

    // Worker member links to its agent page
    const worker = await screen.findByText('pod-agent');
    expect(worker.closest('a')).toHaveAttribute('href', '/agents/test/pod-agent');
  });

  it('shows a not found card when the team does not exist', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/teams/:group', () =>
        HttpResponse.json({ error: 'Team not found' }, { status: 404 })
      )
    );

    renderTeamDetail('test', 'nope');

    await waitFor(() => {
      expect(screen.getByText(/not found/i)).toBeInTheDocument();
    });
  });
});
