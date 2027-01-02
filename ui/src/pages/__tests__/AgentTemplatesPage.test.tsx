import { describe, it, expect, beforeEach } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import ResourceListPage from '../ResourceListPage';
import { templatesKind } from '../kinds/templates';
const AgentTemplatesPage = () => <ResourceListPage spec={templatesKind} />;

describe('AgentTemplatesPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title matching sidebar', () => {
    renderWithProviders(<AgentTemplatesPage />, { initialEntries: ['/templates'] });
    expect(screen.getByRole('heading', { name: 'Templates' })).toBeInTheDocument();
  });

  it('renders template rows in table from API', async () => {
    renderWithProviders(<AgentTemplatesPage />, { initialEntries: ['/templates'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Templates' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Templates' });
    for (const col of ['Name', 'Engine', 'Agents', 'Age']) {
      expect(within(table).getByRole('columnheader', { name: col })).toBeInTheDocument();
    }
    expect(within(table).getByRole('link', { name: 'standard-base' })).toHaveAttribute(
      'href',
      '/templates/default/standard-base'
    );
  });

  it('shows error state when API fails', async () => {
    server.use(
      http.get('/api/v1/agenttemplates', () => {
        return HttpResponse.json({ message: 'Internal error' }, { status: 500 });
      })
    );

    renderWithProviders(<AgentTemplatesPage />, { initialEntries: ['/templates'] });

    await waitFor(() => {
      expect(screen.getByText(/Error loading templates/)).toBeInTheDocument();
    });
  });

  it('shows empty state', async () => {
    server.use(
      http.get('/api/v1/agenttemplates', () => {
        return HttpResponse.json({
          templates: [],
          total: 0,
          pagination: { limit: 20, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<AgentTemplatesPage />, { initialEntries: ['/templates'] });

    await waitFor(() => {
      expect(screen.getByText('No Templates Found')).toBeInTheDocument();
    });
  });
});
