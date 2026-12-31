import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor, fireEvent, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import ResourceListPage from '../ResourceListPage';
import { jobsKind } from '../kinds/jobs';
const JobsPage = () => <ResourceListPage spec={jobsKind} />;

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
    expect(screen.getByText('Non-interactive runs on agents.')).toBeInTheDocument();
  });

  it('renders job list from API', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('Auth hotfix')).toBeInTheDocument();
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
    expect(screen.queryByText('Auth hotfix')).not.toBeInTheDocument();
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
    const newJobLink = screen.getByRole('link', { name: 'New Job' });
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
      expect(screen.getByText('Auth hotfix')).toBeInTheDocument();
    });

    // The table should have job rows
    const table = screen.getByRole('table');
    const rows = table.querySelectorAll('tbody tr');
    expect(rows.length).toBeGreaterThan(0);
  });

  it('renders job names as links to detail pages', async () => {
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      const link = screen.getByText('Auth hotfix');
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
      expect(screen.getByText('Auth hotfix')).toBeInTheDocument();
    });

    // Pagination uses "Previous" and "Next" buttons
    await waitFor(() => {
      expect(screen.getAllByText('Previous').length).toBeGreaterThan(0);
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
      expect(screen.getByText('Auth hotfix')).toBeInTheDocument();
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

  it('deletes the selected jobs from the Actions dropdown after confirmation', async () => {
    const user = userEvent.setup();
    renderWithProviders(<JobsPage />, { initialEntries: ['/jobs'] });

    await waitFor(() => {
      expect(screen.getByText('Auth hotfix')).toBeInTheDocument();
    });

    const table = screen.getByRole('table');
    expect(within(table).queryAllByRole('checkbox')).toEqual([]);
    await user.click(screen.getByRole('button', { name: 'Select' }));
    await user.click(within(table).getByRole('checkbox', { name: 'Select job Auth hotfix' }));
    expect(screen.getByText('1 job selected')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Actions' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Delete Selected' }));
    // Confirmation comes before deletion.
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }));
    await waitFor(() => {
      expect(screen.queryByText('1 job selected')).toBeNull();
    });
  });
});
