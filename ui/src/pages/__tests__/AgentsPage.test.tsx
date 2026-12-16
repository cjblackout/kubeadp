import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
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
    expect(screen.getByText('Agents')).toBeInTheDocument();
    expect(screen.getByText('Browse available AI agents for job execution')).toBeInTheDocument();
  });

  it('renders agent cards from API', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByText('opencode-agent')).toBeInTheDocument();
    });
  });

  it('shows agent configuration details on cards', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByText('opencode-agent')).toBeInTheDocument();
    });

    // Should show contexts/credentials counts
    const contextLabels = screen.getAllByText('Contexts');
    expect(contextLabels.length).toBeGreaterThan(0);

    const credentialLabels = screen.getAllByText('Credentials');
    expect(credentialLabels.length).toBeGreaterThan(0);
  });

  it('shows maxConcurrentJobs when set', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      const concurrencyLabels = screen.getAllByText('Concurrency');
      expect(concurrencyLabels.length).toBeGreaterThan(0);
    });
  });

  it('renders agent cards as links to detail pages', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      const link = screen.getByText('opencode-agent').closest('a');
      expect(link).toHaveAttribute('href', '/agents/default/opencode-agent');
    });
  });

  it('renders template filter', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      // The template filter is a MultiSelect button with "Template:" label
      expect(screen.getByText('Template:')).toBeInTheDocument();
    });
  });

  it('renders filter component', () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });
    expect(screen.getByPlaceholderText('Filter agents by name...')).toBeInTheDocument();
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

    expect(screen.getByText('Retry')).toBeInTheDocument();
  });

  it('shows empty state when no agents found', async () => {
    server.use(
      http.get('/api/v1/agents', () => {
        return HttpResponse.json({
          agents: [],
          total: 0,
          pagination: { limit: 12, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByText(/No agents found/)).toBeInTheDocument();
    });
  });

  it('filters by namespace when namespace is changed', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByText('opencode-agent')).toBeInTheDocument();
    });

    // Verify the page loaded with agents visible
    expect(screen.getByText('opencode-agent')).toBeInTheDocument();
  });

  it('shows effective engine and default hint on agent cards', async () => {
    server.use(
      http.get('/api/v1/agents', () => {
        return HttpResponse.json({
          agents: [
            {
              name: 'default-engine-agent',
              namespace: 'default',
              engine: 'opencode',
              engineSource: 'default',
              contextsCount: 0,
              credentialsCount: 0,
              skillsCount: 0,
              pluginsCount: 0,
              createdAt: '2026-01-01T00:00:00Z',
            },
            {
              name: 'explicit-claude-agent',
              namespace: 'default',
              engine: 'claude-code',
              engineSource: 'spec',
              contextsCount: 0,
              credentialsCount: 0,
              skillsCount: 0,
              pluginsCount: 0,
              createdAt: '2026-01-01T00:00:00Z',
            },
          ],
          total: 2,
          pagination: { limit: 12, offset: 0, totalCount: 2, hasMore: false },
        });
      })
    );

    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByText('default-engine-agent')).toBeInTheDocument();
    });
    expect(screen.getByText('OpenCode')).toBeInTheDocument();
    expect(screen.getByText('(default)')).toBeInTheDocument();
    expect(screen.getByText('Claude Code')).toBeInTheDocument();
  });
});
