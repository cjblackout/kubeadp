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

    expect(screen.getByRole('heading', { name: 'New CronJob' })).toBeInTheDocument();
    const breadcrumb = screen.getByLabelText('Breadcrumb');
    expect(breadcrumb.textContent).toContain('CronJobs');

    expect(screen.getAllByText('Schedule').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Job Template').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Advanced Settings').length).toBeGreaterThan(0);
  });

  it('shows inline validation when submitting with missing required fields', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    const submitButton = screen.getByRole('button', { name: 'Create CronJob' });
    fireEvent.click(submitButton);

    expect(screen.getAllByText(/Select an Agent/i).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/Job description is required/i).length).toBeGreaterThan(0);
    expect(screen.getByText(/Please fix the following before submitting/i)).toBeInTheDocument();
  });

  it('toggles Advanced Settings section', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    expect(screen.queryByLabelText(/Starting Deadline/)).not.toBeInTheDocument();
    const advButtons = screen.getAllByRole('button', { name: /Advanced Settings/i });
    fireEvent.click(advButtons[advButtons.length - 1]);
    expect(screen.getByLabelText(/Starting Deadline/)).toBeInTheDocument();
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    const cancelButton = screen.getByRole('button', { name: 'Cancel' });
    expect(cancelButton).toBeInTheDocument();

    const submitButton = screen.getByRole('button', { name: 'Create CronJob' });
    expect(submitButton).toBeInTheDocument();
  });
});
