import { describe, it, expect, vi, beforeEach } from 'vitest';
import { act, screen, waitFor, fireEvent } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import JobsPage from '../JobsPage';

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

describe('JobsPage', () => {
  beforeEach(() => {
    // Clear cookies
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title and description', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    expect(screen.getByText('Jobs')).toBeInTheDocument();
    expect(screen.getByText('Manage and monitor AI agent jobs.')).toBeInTheDocument();
  });

  it('renders job list from API', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText(/fix-auth-bug/)).toBeInTheDocument();
    });

    expect(screen.getByText('add-user-profile')).toBeInTheDocument();
  });

  it('shows loading skeleton while fetching', () => {
    server.use(
      http.get('/api/v1/jobs', async () => {
        await new Promise((r) => setTimeout(r, 100));
        return HttpResponse.json({ jobs: [], total: 0 });
      })
    );

    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });
    expect(screen.queryByText('fix-auth-bug')).not.toBeInTheDocument();
  });

  it('renders an origin chip for started jobs and links to the session', async () => {
    document.cookie = 'kubeadp_namespace=test;path=/';

    server.use(
      http.get('/api/v1/namespaces/:namespace/jobs', () =>
        HttpResponse.json({
          total: 3,
          jobs: [
            {
              name: 'gen-api-docs',
              namespace: 'test',
              phase: 'Running',
              agentRef: { name: 'pod-agent' },
              createdAt: '2026-03-31T08:25:00Z',
              labels: {
                'kubeadp.io/origin': 'session',
                'kubeadp.io/team': 'dev-team',
                'kubeadp.io/origin-session': 's1',
              },
            },
            {
              name: 'run-e2e-sweep',
              namespace: 'test',
              phase: 'Queued',
              agentRef: { name: 'pod-agent' },
              createdAt: '2026-03-31T08:35:00Z',
              labels: {
                'kubeadp.io/origin': 'external',
                'kubeadp.io/origin-session': 's1',
              },
            },
            {
              name: 'implement-caching',
              namespace: 'test',
              phase: 'Running',
              agentRef: { name: 'server-agent' },
              createdAt: '2026-03-31T08:00:00Z',
            },
          ],
        })
      )
    );

    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('gen-api-docs')).toBeInTheDocument();
    });

    // Session-origin job: the chip reads "Started by session s1" and links to the session
    const sessionChip = screen.getByText('Started by session s1');
    expect(sessionChip.closest('a')).toHaveAttribute('href', '/agents/test/pod-agent?session=s1');

    // External-origin job: the chip reads "Started by another job" and links to the session
    const externalChip = screen.getByText('Started by another job');
    expect(externalChip.closest('a')).toHaveAttribute('href', '/agents/test/pod-agent?session=s1');

    // Submitted job (no origin label): plain "Submitted" text, not a link
    const submitted = screen.getByText('Submitted');
    expect(submitted.closest('a')).toBeNull();
  });

  it('shows a tooltip for a submitted job (no origin label)', async () => {
    document.cookie = 'kubeadp_namespace=test;path=/';

    server.use(
      http.get('/api/v1/namespaces/:namespace/jobs', () =>
        HttpResponse.json({
          total: 1,
          jobs: [
            {
              name: 'implement-caching',
              namespace: 'test',
              phase: 'Running',
              agentRef: { name: 'server-agent' },
              createdAt: '2026-03-31T08:00:00Z',
            },
          ],
        })
      )
    );

    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('implement-caching')).toBeInTheDocument();
    });

    const chip = screen.getByText('Submitted');
    // Not a link, but focusable so the tooltip is reachable by keyboard
    expect(chip.closest('a')).toBeNull();
    expect(chip).toHaveAttribute('tabindex', '0');

    // The tooltip is described via aria-describedby and explains the origin in one sentence
    const tooltipId = chip.closest('[aria-describedby]')?.getAttribute('aria-describedby');
    expect(tooltipId).toBeTruthy();
    const tooltip = screen.getByRole('tooltip');
    expect(tooltip).toHaveTextContent('Submitted as a kubeadp Job');
    expect(chip.closest('[aria-describedby]')).toHaveAttribute('aria-describedby', tooltipId);

    // Hidden until hover or focus; keyboard focus makes it visible
    expect(tooltip.className).toContain('opacity-0');
    act(() => (chip as HTMLElement).focus());
    expect(tooltip.className).toContain('opacity-100');
  });

  it('shows a tooltip for a session-origin job and links the session', async () => {
    document.cookie = 'kubeadp_namespace=test;path=/';

    server.use(
      http.get('/api/v1/namespaces/:namespace/jobs', () =>
        HttpResponse.json({
          total: 1,
          jobs: [
            {
              name: 'gen-api-docs',
              namespace: 'test',
              phase: 'Running',
              agentRef: { name: 'pod-agent' },
              createdAt: '2026-03-31T08:25:00Z',
              labels: {
                'kubeadp.io/origin': 'session',
                'kubeadp.io/team': 'dev-team',
                'kubeadp.io/origin-session': 's1',
              },
            },
          ],
        })
      )
    );

    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('gen-api-docs')).toBeInTheDocument();
    });

    const chip = screen.getByText('Started by session s1');
    expect(chip.closest('a')).toHaveAttribute('href', '/agents/test/pod-agent?session=s1');

    const tooltip = screen.getByRole('tooltip');
    expect(tooltip).toHaveTextContent('A session started this job on the agent.');
    expect(chip.closest('[aria-describedby]')).toHaveAttribute('aria-describedby', tooltip.getAttribute('id'));

    // The link is the focusable element; keyboard focus reveals the tooltip
    expect(chip).not.toHaveAttribute('tabindex');
    const link = chip.closest('a') as HTMLAnchorElement;
    act(() => (link as HTMLElement).focus());
    expect(tooltip.className).toContain('opacity-100');
  });

  it('shows a tooltip for an external-origin job', async () => {
    document.cookie = 'kubeadp_namespace=test;path=/';

    server.use(
      http.get('/api/v1/namespaces/:namespace/jobs', () =>
        HttpResponse.json({
          total: 1,
          jobs: [
            {
              name: 'run-e2e-sweep',
              namespace: 'test',
              phase: 'Queued',
              agentRef: { name: 'pod-agent' },
              createdAt: '2026-03-31T08:35:00Z',
              labels: {
                'kubeadp.io/origin': 'external',
                'kubeadp.io/origin-session': 's1',
              },
            },
          ],
        })
      )
    );

    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('run-e2e-sweep')).toBeInTheDocument();
    });

    const chip = screen.getByText('Started by another job');
    expect(chip.closest('a')).toHaveAttribute('href', '/agents/test/pod-agent?session=s1');

    const tooltip = screen.getByRole('tooltip');
    expect(tooltip).toHaveTextContent('Another job started this job on the agent.');
    expect(chip.closest('[aria-describedby]')).toHaveAttribute('aria-describedby', tooltip.getAttribute('id'));

    const link = chip.closest('a') as HTMLAnchorElement;
    act(() => (link as HTMLElement).focus());
    expect(tooltip.className).toContain('opacity-100');
  });

  it('shows error state when API fails', async () => {
    server.use(
      http.get('/api/v1/jobs', () => {
        return HttpResponse.json({ message: 'Server error' }, { status: 500 });
      })
    );

    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText(/Error loading jobs/)).toBeInTheDocument();
    });

    expect(screen.getByText('Retry')).toBeInTheDocument();
  });

  it('shows empty state when no jobs exist', async () => {
    server.use(
      http.get('/api/v1/jobs', () => {
        return HttpResponse.json({
          jobs: [],
          total: 0,
          pagination: { limit: 20, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('No Jobs Found')).toBeInTheDocument();
    });
  });

  it('renders "New Job" link', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });
    const newJobLink = screen.getByText('New Job');
    expect(newJobLink).toBeInTheDocument();
    expect(newJobLink.closest('a')).toHaveAttribute('href', expect.stringContaining('/jobs/create'));
  });

  it('renders page size selector', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByLabelText('Page size')).toBeInTheDocument();
    });
    fireEvent.click(screen.getByLabelText('Page size'));
    const options = screen.getAllByRole('option');
    expect(options.length).toBeGreaterThan(0);
  });

  it('renders status filter', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    // MultiSelect renders "State:" label inside a button
    expect(screen.getByText('State:')).toBeInTheDocument();
  });

  it('renders status badges for jobs in the table', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText(/fix-auth-bug/)).toBeInTheDocument();
    });

    // The table should have job rows
    const table = screen.getByRole('table');
    const rows = table.querySelectorAll('tbody tr');
    expect(rows.length).toBeGreaterThan(0);
  });

  it('renders job names as links to detail pages', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      const link = screen.getByText(/fix-auth-bug/);
      expect(link.closest('a')).toHaveAttribute('href', '/jobs/default/fix-auth-bug');
    });

    // D3: the project from the spec is shown as a link to the project page.
    const projectLinks = screen.getAllByText('web').map((el) => el.closest('a'));
    expect(projectLinks.some((a) => a?.getAttribute('href') === '/projects/default/web')).toBe(
      true,
    );
  });

  it('renders pagination controls when data has pagination', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText(/fix-auth-bug/)).toBeInTheDocument();
    });

    // Pagination uses "Prev" and "Next" buttons
    await waitFor(() => {
      expect(screen.getByText('Prev')).toBeInTheDocument();
    });
  });

  it('filters jobs by namespace when namespace changes', async () => {
    const user = userEvent.setup();
    let lastRequestUrl = '';

    server.use(
      http.get('/api/v1/namespaces/:namespace/jobs', ({ request }) => {
        lastRequestUrl = request.url;
        return HttpResponse.json({
          jobs: [],
          total: 0,
          pagination: { limit: 20, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    // Wait for initial load
    await waitFor(() => {
      expect(screen.getByText(/fix-auth-bug/)).toBeInTheDocument();
    });

    // Find the namespace selector (combobox) if present and change it
    const selects = screen.queryAllByRole('combobox');
    // Find the one that has namespace options
    const namespaceSelect = selects.find((s) => {
      const options = s.querySelectorAll('option');
      return Array.from(options).some((o) => o.textContent === 'All Namespaces');
    });

    if (namespaceSelect) {
      await user.selectOptions(namespaceSelect, 'production');

      await waitFor(() => {
        expect(lastRequestUrl).toContain('/namespaces/production/jobs');
      });
    }
  });
});
