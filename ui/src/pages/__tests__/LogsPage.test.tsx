import { describe, it, expect } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import LogsPage from '../LogsPage';

describe('LogsPage', () => {
  it('renders the heading, the controls and the streamed log lines', async () => {
    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Logs' })).toBeInTheDocument();
    });
    expect(screen.getByLabelText('Source')).toBeInTheDocument();
    expect(screen.getByLabelText('Level')).toBeInTheDocument();
    expect(screen.getByLabelText('Search log lines')).toBeInTheDocument();
    expect(screen.getByLabelText('Follow')).toBeInTheDocument();
    expect(screen.getByLabelText('Previous Container')).toBeInTheDocument();

    // The first source is followed by default; wait for a streamed line.
    await waitFor(() => {
      expect(screen.getByText('Reconciling agent')).toBeInTheDocument();
    }, { timeout: 3000 });
  });

  it('shows a not-permitted state when the caller cannot read the logs', async () => {
    server.use(
      http.get('/api/v1/system/logs', () =>
        HttpResponse.json({ error: 'forbidden' }, { status: 403 }),
      ),
    );

    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });

    await waitFor(() => {
      expect(screen.getByText('Not Permitted')).toBeInTheDocument();
    });
  });
});
