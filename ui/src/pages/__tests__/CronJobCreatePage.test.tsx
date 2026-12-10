import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import CronJobCreatePage from '../CronJobCreatePage';

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

describe('CronJobCreatePage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title, breadcrumbs, and collapsible sections', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    expect(screen.getByRole('heading', { name: 'Create CronJob' })).toBeInTheDocument();
    const breadcrumb = screen.getByLabelText('Breadcrumb');
    expect(breadcrumb.textContent).toContain('CronJobs');

    expect(screen.getByText('Schedule')).toBeInTheDocument();
    expect(screen.getByText('Job Template')).toBeInTheDocument();
    expect(screen.getByText('Advanced Settings')).toBeInTheDocument();
  });

  it('shows inline validation when submitting with missing required fields', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    const submitButton = screen.getByRole('button', { name: 'Create CronJob' });
    fireEvent.click(submitButton);

    expect(screen.getByText('Schedule is required.')).toBeInTheDocument();
    expect(screen.getByText('Agent is required.')).toBeInTheDocument();
    expect(screen.getByText(/Missing:/)).toBeInTheDocument();
  });

  it('toggles Advanced Settings section', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    expect(screen.queryByLabelText(/Starting Deadline/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByText('Advanced Settings'));
    expect(screen.getByLabelText(/Starting Deadline/)).toBeInTheDocument();
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    const cancelLink = screen.getByText('Cancel');
    expect(cancelLink.closest('a')).toHaveAttribute('href', '/cronjobs');

    const submitButton = screen.getByRole('button', { name: 'Create CronJob' });
    expect(submitButton).toBeInTheDocument();
  });
});
