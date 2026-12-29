import { describe, it, expect, vi } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import DashboardPage from '../DashboardPage';

vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

describe('DashboardPage', () => {
  it('renders the dashboard heading and the Create menu', () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });
    expect(screen.getByText('Dashboard')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Create' })).toBeInTheDocument();
  });

  it('renders stat cards with data from API', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    await waitFor(() => {
      expect(screen.getByText('Total')).toBeInTheDocument();
    });

    expect(screen.getByText('Running')).toBeInTheDocument();
    expect(screen.getByText('Queued')).toBeInTheDocument();
    expect(screen.getByText('Completed')).toBeInTheDocument();
    expect(screen.getByText('Failed')).toBeInTheDocument();
  });

  it('reports a failed request instead of an empty cluster', async () => {
    const failed = () => HttpResponse.json({ error: 'internal error' }, { status: 500 });
    server.use(http.get('/api/v1/jobs', failed), http.get('/api/v1/agents', failed));
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    expect(await screen.findByText('Error Loading Jobs')).toBeInTheDocument();
    expect(await screen.findByText('Error Loading Agents')).toBeInTheDocument();
    expect(screen.queryByText('No Jobs')).not.toBeInTheDocument();
    expect(screen.queryByText('No Agents')).not.toBeInTheDocument();
    for (const label of ['Total', 'Running', 'Failed']) {
      expect(screen.getByText(label).closest('div')!).toHaveTextContent('—');
    }
  });

  it('shows a teams summary when teams exist', async () => {
    // All-namespaces mode: teams are computed per namespace; the mock data has
    // a "dev-team" in the "test" namespace.
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    await waitFor(() => {
      expect(screen.getByText('Teams')).toBeInTheDocument();
    });

    // The summary links to the Teams page and reports running jobs
    expect(screen.getByText('running jobs')).toBeInTheDocument();
    const viewAll = screen.getAllByText('View All');
    expect(viewAll.length).toBeGreaterThan(0);
  });

  it('hides the teams summary when no teams exist', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/teams', () =>
        HttpResponse.json({ teams: [], total: 0 })
      )
    );

    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    // Wait for the per-namespace teams queries to settle (the summary is hidden
    // both while loading and when empty, so confirm the loading phase has ended).
    await new Promise((r) => setTimeout(r, 300));

    expect(screen.queryByText('running jobs')).not.toBeInTheDocument();
  });

  it('shows stat values once loaded', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    // Total jobs count from mock data (limited to 10 by API call)
    await waitFor(() => {
      const totalCard = screen.getByText('Total').closest('div')!;
      const value = totalCard.querySelector('p:last-child');
      expect(value).not.toBeNull();
      expect(value!.textContent).not.toBe('—');
    });
  });

  it('counts job states from the server totals, not the newest 100', async () => {
    // The server reports 250 jobs, but the dashboard only receives the 100
    // newest. Those 100 hold 10 Running / 90 Completed; the per-state totals
    // for the whole cluster are 30 / 5 / 150 / 20 and must win in the cards.
    const stateTotals: Record<string, number> = { Running: 30, Queued: 5, Completed: 150, Failed: 20 };
    server.use(
      http.get('/api/v1/jobs', ({ request }) => {
        const url = new URL(request.url);
        const state = url.searchParams.get('state');
        const limit = parseInt(url.searchParams.get('limit') || '20', 10);
        if (state) {
          const total = stateTotals[state] ?? 0;
          const items =
            total > 0
              ? [{ name: `sample-${state}`, namespace: 'default', phase: state, createdAt: '2026-12-23T00:00:00Z' }]
              : [];
          return HttpResponse.json({
            jobs: items.slice(0, limit),
            total,
            pagination: { limit, offset: 0, hasMore: false },
          });
        }
        const jobs = Array.from({ length: 100 }, (_, i) => ({
          name: `job-${i}`,
          namespace: 'default',
          phase: i < 10 ? 'Running' : 'Completed',
          createdAt: '2026-12-23T00:00:00Z',
        }));
        return HttpResponse.json({
          jobs,
          total: 250,
          pagination: { limit: 100, offset: 0, hasMore: true },
        });
      }),
    );

    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    const statsGrid = screen.getByText('Total').closest<HTMLElement>('div.grid')!;
    const cardValue = (label: string) =>
      within(statsGrid).getByText(label).closest('div')!.querySelector('p:last-child')!.textContent;

    await waitFor(() => expect(cardValue('Total')).toBe('250'));
    expect(cardValue('Running')).toBe('30');
    expect(cardValue('Queued')).toBe('5');
    expect(cardValue('Completed')).toBe('150');
    expect(cardValue('Failed')).toBe('20');

    // Success rate is completed / (completed + failed) over the whole cluster.
    const successCard = screen.getByText('Success Rate').closest<HTMLElement>('div.bg-white')!;
    expect(within(successCard).getByText('88%')).toBeInTheDocument();
    expect(within(successCard).getByText('170 finished')).toBeInTheDocument();
    expect(within(successCard).getByText('150 completed')).toBeInTheDocument();
    expect(within(successCard).getByText('30 running')).toBeInTheDocument();
    expect(within(successCard).getByText('20 failed')).toBeInTheDocument();
  });

  it('renders recent jobs section with job names', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    expect(screen.getByText('Recent Jobs')).toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByText('Auth hotfix')).toBeInTheDocument();
    });
  });

  it('renders job names as links to detail pages', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    await waitFor(() => {
      const link = screen.getByText('Auth hotfix').closest('a');
      expect(link).toHaveAttribute('href', '/jobs/default/fix-auth-bug');
    });
  });

  it('renders agents sidebar', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    expect(screen.getByText('Agents')).toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByText('opencode-agent')).toBeInTheDocument();
    });
  });

  it('renders agent names as links to detail pages', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    await waitFor(() => {
      const link = screen.getByText('opencode-agent').closest('a');
      expect(link).toHaveAttribute('href', '/agents/default/opencode-agent');
    });
  });

  it('shows agent status badges', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    await waitFor(() => {
      // All agents should have status badges (Live, Starting, or Suspended)
      const liveBadges = screen.getAllByText('Live');
      expect(liveBadges.length).toBeGreaterThan(0);
    });
  });

  it('shows "View All" links', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    const viewAllLinks = screen.getAllByText('View All');
    expect(viewAllLinks.length).toBe(2); // jobs + agents
  });

  it('shows empty state when no jobs exist', async () => {
    server.use(
      http.get('/api/v1/jobs', () => {
        return HttpResponse.json({
          jobs: [],
          total: 0,
          pagination: { limit: 10, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    await waitFor(() => {
      expect(screen.getByText(/No Jobs/)).toBeInTheDocument();
    });

    expect(screen.getAllByRole('link', { name: 'New Job' })[0]).toBeInTheDocument();
  });

  it('shows empty state when no agents exist', async () => {
    server.use(
      http.get('/api/v1/agents', () => {
        return HttpResponse.json({
          agents: [],
          total: 0,
          pagination: { limit: 100, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    await waitFor(() => {
      expect(screen.getByText('No Agents')).toBeInTheDocument();
    });
  });

  it('shows a three-segment success rate bar with legend counts', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    // Mock data (all namespaces): 5 completed, 5 running, 3 failed → 8 finished.
    const card = await screen.findByText('Success Rate');
    const successCard = card.closest<HTMLElement>('div.bg-white')!;

    // Headline is completed / (completed + failed).
    expect(within(successCard).getByText('63%')).toBeInTheDocument();
    expect(within(successCard).getByText('8 finished')).toBeInTheDocument();

    // Bar segments are proportional to completed + running + failed (13 total).
    const segments = Array.from(successCard.querySelectorAll<HTMLElement>('.overflow-hidden > div'));
    expect(segments).toHaveLength(3);
    expect(segments[0].className).toContain('bg-emerald-400');
    expect(segments[0].style.width).toBe(`${(5 / 13) * 100}%`);
    expect(segments[1].className).toContain('bg-blue-400');
    expect(segments[1].style.width).toBe(`${(5 / 13) * 100}%`);
    expect(segments[2].className).toContain('bg-red-400');
    expect(segments[2].style.width).toBe(`${(3 / 13) * 100}%`);

    // Legend shows each count.
    expect(within(successCard).getByText('5 completed')).toBeInTheDocument();
    expect(within(successCard).getByText('5 running')).toBeInTheDocument();
    expect(within(successCard).getByText('3 failed')).toBeInTheDocument();
  });

  it('shows total tokens as a stacked bar with Input, Cached, and Output legend entries', async () => {
    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    // Mock data (all namespaces): 4 jobs report token usage:
    // input 45200+128500+32100+89400 = 295200 (57%),
    // cache 12800+45600+28700 = 87100 (17%),
    // output 18300+67200+12400+41200 = 139100 (27%),
    // total = 521400 (521.4k).
    const card = await screen.findByText('Total Tokens');
    const tokensCard = card.closest<HTMLElement>('div.bg-white')!;

    expect(within(tokensCard).getByText('521.4k')).toBeInTheDocument();
    expect(within(tokensCard).getByRole('img', { name: /Total tokens: 521\.4k/i })).toBeInTheDocument();

    const segments = Array.from(tokensCard.querySelectorAll<HTMLElement>('[role="img"] > div'));
    expect(segments).toHaveLength(3);

    expect(within(tokensCard).getByText('Input')).toBeInTheDocument();
    expect(within(tokensCard).getByText('295.2k')).toBeInTheDocument();
    expect(within(tokensCard).getByText('(57%)')).toBeInTheDocument();

    expect(within(tokensCard).getByText('Cached')).toBeInTheDocument();
    expect(within(tokensCard).getByText('87.1k')).toBeInTheDocument();
    expect(within(tokensCard).getByText('(17%)')).toBeInTheDocument();

    expect(within(tokensCard).getByText('Output')).toBeInTheDocument();
    expect(within(tokensCard).getByText('139.1k')).toBeInTheDocument();
    expect(within(tokensCard).getByText('(27%)')).toBeInTheDocument();
  });

  it('shows the total tokens card with zeros when no jobs or agents exist', async () => {
    server.use(
      http.get('/api/v1/jobs', () => {
        return HttpResponse.json({
          jobs: [],
          total: 0,
          pagination: { limit: 100, offset: 0, totalCount: 0, hasMore: false },
        });
      }),
      http.get('/api/v1/agents', () => {
        return HttpResponse.json({
          agents: [],
          total: 0,
          pagination: { limit: 100, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    const card = await screen.findByText('Total Tokens');
    const tokensCard = card.closest<HTMLElement>('div.bg-white')!;

    expect(within(tokensCard).getByRole('img', { name: /Total tokens: 0/i })).toBeInTheDocument();
    expect(within(tokensCard).getByText('Input')).toBeInTheDocument();
    expect(within(tokensCard).getByText('Cached')).toBeInTheDocument();
    expect(within(tokensCard).getByText('Output')).toBeInTheDocument();
    expect(within(tokensCard).getAllByText('0').length).toBeGreaterThanOrEqual(4);
    expect(within(tokensCard).getAllByText('(0%)')).toHaveLength(3);
  });

  it('shows a dash and empty bar in the success rate card when no jobs exist', async () => {
    server.use(
      http.get('/api/v1/jobs', () => {
        return HttpResponse.json({
          jobs: [],
          total: 0,
          pagination: { limit: 100, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    const card = await screen.findByText('Success Rate');
    const successCard = card.closest<HTMLElement>('div.bg-white')!;

    // No finished jobs → dash headline, no "N finished" subtext.
    expect(within(successCard).getByText('—')).toBeInTheDocument();
    expect(within(successCard).queryByText(/finished/)).not.toBeInTheDocument();

    // Bar renders with zero-width segments and a zero legend.
    const segments = Array.from(successCard.querySelectorAll<HTMLElement>('.overflow-hidden > div'));
    expect(segments).toHaveLength(3);
    segments.forEach((seg) => expect(seg.style.width).toBe('0%'));
    expect(within(successCard).getByText('0 completed')).toBeInTheDocument();
    expect(within(successCard).getByText('0 running')).toBeInTheDocument();
    expect(within(successCard).getByText('0 failed')).toBeInTheDocument();
  });

  it('shows loading dashes while data is fetching', () => {
    server.use(
      http.get('/api/v1/jobs', async () => {
        await new Promise((r) => setTimeout(r, 200));
        return HttpResponse.json({ jobs: [], total: 0 });
      }),
      http.get('/api/v1/agents', async () => {
        await new Promise((r) => setTimeout(r, 200));
        return HttpResponse.json({ agents: [], total: 0 });
      })
    );

    renderWithProviders(<DashboardPage />, { initialEntries: ['/'] });

    // Stat cards show a dash when loading
    const dashes = screen.getAllByText('—');
    expect(dashes.length).toBe(5); // 5 stat cards
  });
});
