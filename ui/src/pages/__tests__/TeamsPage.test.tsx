import { describe, it, expect, beforeEach } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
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

  it('renders a team row per peer group and links to the detail page', async () => {
    renderWithProviders(<TeamsPage />, { initialEntries: ['/teams'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Teams' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Teams' });
    for (const col of ['Name', 'State', 'Members', 'Orchestrators', 'Policy', 'Age']) {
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

  it('renders the team header, health and secret name', async () => {
    renderTeamDetail('test', 'dev-team');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'dev-team' })).toBeInTheDocument();
    });

    expect(screen.getByText('Unavailable')).toBeInTheDocument();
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

    // Session node links to the owning agent's page with the session expanded
    const s1 = await screen.findByText('s1');
    expect(s1.closest('a')).toHaveAttribute('href', '/agents/test/server-agent?session=s1');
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
      expect(screen.getByText('Team Not Found')).toBeInTheDocument();
      expect(screen.getByText(/Team "nope" not found in namespace "test"\./)).toBeInTheDocument();
    });
  });
});
