import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import CronJobCreatePage from '../CronJobCreatePage';

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

describe('CronJobCreatePage', () => {
  beforeEach(() => {
    // Clear cookies
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title and breadcrumbs', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    expect(screen.getByRole('heading', { name: 'Create CronJob' })).toBeInTheDocument();
    const breadcrumb = screen.getByLabelText('Breadcrumb');
    expect(breadcrumb.textContent).toContain('CronJobs');
  });

  it('renders form fields', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    expect(screen.getByText('Schedule')).toBeInTheDocument();
    expect(screen.getByText('Description')).toBeInTheDocument();
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    const cancelLink = screen.getByText('Cancel');
    expect(cancelLink.closest('a')).toHaveAttribute('href', '/cronjobs');

    const submitButton = screen.getByRole('button', { name: 'Create CronJob' });
    expect(submitButton).toBeInTheDocument();
  });
});
