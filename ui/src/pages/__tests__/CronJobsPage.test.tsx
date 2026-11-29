import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import CronJobsPage from '../CronJobsPage';

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

describe('CronJobsPage', () => {
  beforeEach(() => {
    // Clear cookies
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title and description', async () => {
    renderWithProviders(<CronJobsPage />, { initialEntries: ['/cronjobs'] });

    expect(screen.getByText('CronJobs')).toBeInTheDocument();
    expect(screen.getByText('Scheduled AI agent jobs running on a cron schedule')).toBeInTheDocument();
  });

  it('renders cronjob list from API', async () => {
    renderWithProviders(<CronJobsPage />, { initialEntries: ['/cronjobs'] });

    await waitFor(() => {
      expect(screen.getByText('daily-vuln-scan')).toBeInTheDocument();
    });

    expect(screen.getByText('weekly-code-review')).toBeInTheDocument();
  });

  it('shows error state when API fails', async () => {
    server.use(
      http.get('/api/v1/cronjobs', () => {
        return HttpResponse.json({ message: 'Server error' }, { status: 500 });
      })
    );

    renderWithProviders(<CronJobsPage />, { initialEntries: ['/cronjobs'] });

    await waitFor(() => {
      expect(screen.getByText(/Error loading CronJobs/)).toBeInTheDocument();
    });

    expect(screen.getByText('Retry')).toBeInTheDocument();
  });

  it('shows empty state when no cronjobs exist', async () => {
    server.use(
      http.get('/api/v1/cronjobs', () => {
        return HttpResponse.json({
          cronJobs: [],
          total: 0,
          pagination: { limit: 20, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<CronJobsPage />, { initialEntries: ['/cronjobs'] });

    await waitFor(() => {
      expect(screen.getByText(/No CronJobs found/)).toBeInTheDocument();
    });
  });
});
