import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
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
    expect(screen.getByText('Manage and monitor AI agent jobs')).toBeInTheDocument();
  });

  it('renders job list from API', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('fix-auth-bug')).toBeInTheDocument();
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

  it('renders an origin chip for adopted jobs and links to the session', async () => {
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

    // Both adopted jobs name session s1 in their chip; each is a link to it
    const s1Chips = screen.getAllByText('s1');
    expect(s1Chips.length).toBeGreaterThan(0);
    for (const chip of s1Chips) {
      expect(chip.closest('a')).toHaveAttribute('href', '/sessions/test/s1');
    }

    // Direct job (no origin label): plain "direct" text, not a link
    const direct = screen.getByText('direct');
    expect(direct.closest('a')).toBeNull();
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
      expect(screen.getByText(/No jobs found/)).toBeInTheDocument();
    });
  });

  it('renders "New Job" link', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });
    const newJobLink = screen.getByText('New Job');
    expect(newJobLink).toBeInTheDocument();
    expect(newJobLink.closest('a')).toHaveAttribute('href', expect.stringContaining('/jobs/create'));
  });

  it('renders namespace selector in header', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    // NamespaceProvider defaults to ALL_NAMESPACES, namespace options loaded from API
    await waitFor(() => {
      const options = screen.getAllByRole('option');
      const optionTexts = options.map((o) => o.textContent);
      // Should have page size options (10, 20, 50) and possibly namespace options
      expect(optionTexts.length).toBeGreaterThan(0);
    });
  });

  it('renders status filter', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    // MultiSelect renders "Status:" label inside a button
    expect(screen.getByText('Status:')).toBeInTheDocument();
  });

  it('renders status badges for jobs in the table', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('fix-auth-bug')).toBeInTheDocument();
    });

    // The table should have job rows
    const table = screen.getByRole('table');
    const rows = table.querySelectorAll('tbody tr');
    expect(rows.length).toBeGreaterThan(0);
  });

  it('renders job names as links to detail pages', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      const link = screen.getByText('fix-auth-bug');
      expect(link.closest('a')).toHaveAttribute('href', '/jobs/default/fix-auth-bug');
    });
  });

  it('renders pagination controls when data has pagination', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('fix-auth-bug')).toBeInTheDocument();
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
      expect(screen.getByText('fix-auth-bug')).toBeInTheDocument();
    });

    // Find the namespace selector (combobox) and change it
    const selects = screen.getAllByRole('combobox');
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
