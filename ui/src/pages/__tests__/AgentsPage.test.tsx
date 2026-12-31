import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import api from '../../api/client';
import ResourceListPage from '../ResourceListPage';
import { agentsKind } from '../kinds/agents';
const AgentsPage = () => <ResourceListPage spec={agentsKind} />;

describe('AgentsPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title and description', () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });
    expect(screen.getByRole('heading', { name: 'Agents' })).toBeInTheDocument();
    expect(screen.getByText('Agents with their jobs and sessions.')).toBeInTheDocument();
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

  it('shows the table columns in order', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Agents' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Agents' });
    // The all-namespaces view adds a Namespace column after Name.
    const headers = Array.from(within(table).queryAllByRole('columnheader')).map((h) => h.textContent?.trim());
    expect(headers).toEqual(['Name', 'Namespace', 'Engine', 'Hosts', 'Jobs', 'Sessions', 'State', 'Team', 'Projects', 'Age', 'Actions']);
  });

  it('shows running / max jobs and team link', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Agents' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Agents' });
    expect(within(table).getByText('2 / 5')).toBeInTheDocument();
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

  it('toggles suspend for an agent from the row', async () => {
    const user = userEvent.setup();
    const suspend = vi.spyOn(api, 'suspendAgent').mockResolvedValue(undefined as never);
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Agents' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Agents' });
    // The suspend action sits directly left of delete.
    const suspendBtn = within(table).getByRole('button', { name: 'Suspend opencode-agent' });
    await user.click(suspendBtn);
    expect(suspend).toHaveBeenCalledWith('default', 'opencode-agent');
    suspend.mockRestore();
  });

  it('renders template filter and search input', async () => {
    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });
    expect(screen.getByPlaceholderText('Filter agents by name')).toBeInTheDocument();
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

  it('shows agents beyond the first 100 that the server caps per request', async () => {
    const user = userEvent.setup();
    const all = Array.from({ length: 101 }, (_, i) => ({
      name: `agent-${String(i + 1).padStart(3, '0')}`,
      namespace: 'default',
      hosts: ['jobs'],
      engine: 'opencode',
      createdAt: '2026-01-01T00:00:00Z',
      serverStatus: { ready: true, suspended: false },
    }));
    server.use(
      http.get('/api/v1/agents', ({ request }) => {
        const url = new URL(request.url);
        const limit = Math.min(parseInt(url.searchParams.get('limit') || '20', 10), 100);
        const offset = parseInt(url.searchParams.get('offset') || '0', 10);
        return HttpResponse.json({
          agents: all.slice(offset, offset + limit),
          total: all.length,
          pagination: { limit, offset, totalCount: all.length, hasMore: offset + limit < all.length },
        });
      }),
    );

    renderWithProviders(<AgentsPage />, { initialEntries: ['/agents'] });

    const table = await screen.findByRole('table', { name: 'Agents' });
    // The footer counts all 101 agents, not just the first page of 100.
    expect(screen.getByText('101')).toBeInTheDocument();
    expect(within(table).queryByText('agent-101')).not.toBeInTheDocument();

    // 101 rows at 20 per page span six pages; the last one holds agent-101.
    for (let page = 1; page < 6; page += 1) {
      // Both the desktop and the mobile pagination footer render "Next".
      await user.click(screen.getAllByRole('button', { name: 'Next' })[0]);
      await waitFor(() => {
        expect(screen.getByText(`${page + 1}/6`)).toBeInTheDocument();
      });
    }
    expect(within(table).getByText('agent-101')).toBeInTheDocument();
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
