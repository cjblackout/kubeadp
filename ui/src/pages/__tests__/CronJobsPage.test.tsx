import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import api from '../../api/client';
import ResourceListPage from '../ResourceListPage';
import { cronjobsKind } from '../kinds/cronjobs';
const CronJobsPage = () => <ResourceListPage spec={cronjobsKind} />;

describe('CronJobsPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title and description', () => {
    renderWithProviders(<CronJobsPage />, { initialEntries: ['/cronjobs'] });
    expect(screen.getByRole('heading', { name: 'Cron Jobs' })).toBeInTheDocument();
  });

  it('renders cronjob list from API', async () => {
    renderWithProviders(<CronJobsPage />, { initialEntries: ['/cronjobs'] });
    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Cron Jobs' })).toBeInTheDocument();
    });
    // D3: the project from the spec is shown as a link to the project page.
    const projectLinks = screen
      .getAllByText(/web|backend/)
      .map((el) => el.closest('a'))
      .filter(Boolean) as HTMLAnchorElement[];
    expect(projectLinks.some((a) => a.getAttribute('href')?.startsWith('/projects/'))).toBe(true);
  });

  it('toggles suspend for a cron job from the row', async () => {
    const suspend = vi.spyOn(api, 'suspendCronJob').mockResolvedValue(undefined as never);
    renderWithProviders(<CronJobsPage />, { initialEntries: ['/cronjobs'] });
    const suspendBtn = await screen.findByRole('button', { name: 'Suspend daily-vuln-scan' });
    expect(suspendBtn).toBeInTheDocument();
    suspendBtn.click();
    expect(suspend).toHaveBeenCalledWith('default', 'daily-vuln-scan');
    suspend.mockRestore();
  });

  it('shows error state when API fails', async () => {
    server.use(
      http.get('/api/v1/cronjobs', () => {
        return HttpResponse.json({ message: 'Internal error' }, { status: 500 });
      })
    );

    renderWithProviders(<CronJobsPage />, { initialEntries: ['/cronjobs'] });

    await waitFor(() => {
      expect(screen.getByText(/Error loading cron jobs/)).toBeInTheDocument();
    });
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
      expect(screen.getByText('No Cron Jobs Found')).toBeInTheDocument();
    });
  });
});
