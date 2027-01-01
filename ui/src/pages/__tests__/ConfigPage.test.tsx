import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import ResourceDetailPage from '../ResourceDetailPage';
import { configKind } from '../kinds/config';

// Mock RawYamlPanel to avoid CodeMirror rendering in jsdom
vi.mock('../../components/RawYamlPanel', () => ({
  default: ({ value }: { value: string }) => <pre data-testid="raw-yaml-panel">{value}</pre>,
}));

describe('ConfigPage', () => {
  beforeEach(() => {
    // Clear cookies
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title', async () => {
    renderWithProviders(<ResourceDetailPage spec={configKind} />, { initialEntries: ['/config'] });

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Cluster Configuration' })).toBeInTheDocument();
    });
  });

  it('lists every setting that has a value, by section', async () => {
    server.use(
      http.get('/api/v1/config', () =>
        HttpResponse.json({
          name: 'cluster',
          createdAt: '2026-12-01T00:00:00Z',
          rawSpec: {
            cleanup: { ttlSecondsAfterFinished: 3600 },
            observability: {
              openTelemetry: { enabled: true, headers: { Authorization: { value: 'secret-token' } } },
            },
            agentDefaults: { compaction: { thresholdTokens: 150000 }, imagePullSecrets: [{ name: 'regcred' }] },
            workerDefaults: { stallPolicy: { maxRetries: 2 }, a2a: { enabled: false } },
          },
        }),
      ),
    );
    renderWithProviders(<ResourceDetailPage spec={configKind} />, { initialEntries: ['/config'] });

    const row = async (label: string) => (await screen.findByText(label)).closest('div')!;
    expect(await row('Finished Job Retention')).toHaveTextContent('1 hour');
    expect(await row('Enabled')).toHaveTextContent('On');
    expect(await row('Headers / Authorization')).toHaveTextContent('Set');
    expect(screen.queryByText('secret-token')).not.toBeInTheDocument();
    expect(await row('Compaction / Threshold Tokens')).toHaveTextContent('150000');
    expect(await row('Image Pull Secrets / 1 / Name')).toHaveTextContent('regcred');
    expect(await row('Stall Policy / Max Retries')).toHaveTextContent('2');
    expect(await row('A2A / Enabled')).toHaveTextContent('Off');
    // Sections without a value say so.
    for (const title of ['Proxy', 'Job Defaults']) {
      const section = screen.getByRole('heading', { name: title }).closest('section')!;
      expect(section).toHaveTextContent('Defaults');
    }
  });

  it('shows not found state when config does not exist', async () => {
    server.use(
      http.get('/api/v1/config', () => {
        return HttpResponse.json({ error: 'not found' }, { status: 404 });
      })
    );

    renderWithProviders(<ResourceDetailPage spec={configKind} />, { initialEntries: ['/config'] });

    await waitFor(() => {
      expect(screen.getByText('No Configuration Found')).toBeInTheDocument();
    });
  });

  it('shows the amber error panel for a non-404 config load failure', async () => {
    server.use(
      http.get('/api/v1/config', () => {
        return HttpResponse.json({ error: 'boom' }, { status: 500 });
      })
    );

    renderWithProviders(<ResourceDetailPage spec={configKind} />, { initialEntries: ['/config'] });

    // A non-404 load failure renders the amber "Error Loading Configuration"
    // panel rather than the generic ErrorState.
    await waitFor(() => {
      expect(screen.getByText('Error Loading Configuration')).toBeInTheDocument();
    });
  });
});
