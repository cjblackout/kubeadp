import { describe, it, expect, beforeEach } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import RegistriesPage from '../RegistriesPage';

describe('RegistriesPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title and description', () => {
    renderWithProviders(<RegistriesPage />, { initialEntries: ['/registries'] });
    expect(screen.getByRole('heading', { name: 'Registries' })).toBeInTheDocument();
  });

  it('renders registry rows in table from API', async () => {
    renderWithProviders(<RegistriesPage />, { initialEntries: ['/registries'] });

    await waitFor(() => {
      expect(screen.getByRole('table', { name: 'Registries' })).toBeInTheDocument();
    });

    const table = screen.getByRole('table', { name: 'Registries' });
    for (const col of ['Name', 'State', 'Images', 'Skills', 'Plugins', 'Age']) {
      expect(within(table).getByRole('columnheader', { name: col })).toBeInTheDocument();
    }
    expect(within(table).getByRole('link', { name: 'official-catalog' })).toHaveAttribute(
      'href',
      '/registries/default/official-catalog'
    );
  });

  it('shows error state when API fails', async () => {
    server.use(
      http.get('/api/v1/registries', () => {
        return HttpResponse.json({ message: 'Internal error' }, { status: 500 });
      })
    );

    renderWithProviders(<RegistriesPage />, { initialEntries: ['/registries'] });

    await waitFor(() => {
      expect(screen.getByText(/Error loading registries/)).toBeInTheDocument();
    });
  });

  it('shows empty state', async () => {
    server.use(
      http.get('/api/v1/registries', () => {
        return HttpResponse.json({
          registries: [],
          total: 0,
          pagination: { limit: 20, offset: 0, totalCount: 0, hasMore: false },
        });
      })
    );

    renderWithProviders(<RegistriesPage />, { initialEntries: ['/registries'] });

    await waitFor(() => {
      expect(screen.getByText('No Registries Found')).toBeInTheDocument();
    });
  });
});
