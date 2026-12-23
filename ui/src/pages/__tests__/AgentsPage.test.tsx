import { describe, it, expect, beforeEach } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import AgentsPage from '../AgentsPage';

describe('AgentsPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title and description', () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });
    expect(screen.getByRole('heading', { name: 'Agents' })).toBeInTheDocument();
    expect(screen.getByText('Browse available AI agents for job execution.')).toBeInTheDocument();
  });

  it('renders agent rows in table from API', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Agents' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Agents' });
    expect(within(table).getByText('opencode-agent')).toBeInTheDocument();
    expect(within(table).getByRole('link', { name: 'opencode-agent' })).toHaveAttribute(
      'href',
      '/agents/default/opencode-agent'
    );
  });

  it('shows required table columns', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Agents' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Agents' });
    for (const col of ['Name', 'State', 'Engine', 'Role', 'Team', 'Projects', 'Sessions / Jobs', 'Age']) {
      expect(within(table).getByRole('columnheader', { name: col })).toBeInTheDocument();
    }
  });

  it('shows running / max jobs and team link', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Agents' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Agents' });
    expect(within(table).getByText('2 / 5 Jobs')).toBeInTheDocument();
    expect(within(table).getByRole('link', { name: 'platform' })).toHaveAttribute(
      'href',
      '/teams/default/platform'
    );
  });

  it('opens ConfirmDialog when delete row action is clicked', async () => {
    const user = userEvent.setup();
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Agents' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Agents' });
    await user.click(within(table).getByRole('button', { name: 'Delete opencode-agent' }));
    expect(screen.getByText('Delete Agent')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByText('Delete Agent')).not.toBeInTheDocument();
  });

  it('renders template filter and search input', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });
    expect(screen.getByPlaceholderText('Filter agents by name...')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByText('Template:')).toBeInTheDocument();
    });
  });

  it('shows error state when API fails', async () => {
    server.use(
      http.get('/api/v1/agents', () => {
        return HttpResponse.json({ message: 'Internal error' }, { status: 500 });
      })
    );

    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByText(/Error loading agents/)).toBeInTheDocument();
    });
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
  });

  it('shows empty state when no agents found', async () => {
    server.use(
      http.get('/api/v1/agents', () => {
        return HttpResponse.json({
          agents: [],
          total: 0,
          pagination: { limit: 20, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByText('No Agents Found')).toBeInTheDocument();
    });
  });
});
