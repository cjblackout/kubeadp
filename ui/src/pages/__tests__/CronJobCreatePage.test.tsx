import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import ResourceFormPage from '../ResourceFormPage';
import { cronjobsKind } from '../kinds/cronjobs';
const CronJobCreatePage = () => <ResourceFormPage spec={cronjobsKind} mode="create" />;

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

    expect(screen.getByRole('heading', { name: 'New Cron Job' })).toBeInTheDocument();
    const breadcrumb = screen.getByLabelText('Breadcrumb');
    expect(breadcrumb.textContent).toContain('Cron Jobs');

    for (const id of ['section-task', 'section-schedule', 'section-agent', 'section-runs']) {
      expect(document.getElementById(id)).toBeInTheDocument();
    }
  });

  it('shows inline validation when submitting with missing required fields', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    const submitButton = screen.getByRole('button', { name: 'Create' });
    fireEvent.click(submitButton);

    expect(screen.getByText('Agent is required.')).toBeInTheDocument();
    expect(screen.getByText('Prompt is required.')).toBeInTheDocument();
    expect(screen.getByTestId('form-open-fields')).toHaveTextContent('Prompt');
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<CronJobCreatePage />, { initialEntries: ['/cronjobs/create'] });

    const cancelButton = screen.getByRole('button', { name: 'Cancel' });
    expect(cancelButton).toBeInTheDocument();

    const submitButton = screen.getByRole('button', { name: 'Create' });
    expect(submitButton).toBeInTheDocument();
  });
});
