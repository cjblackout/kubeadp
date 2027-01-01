import { describe, it, expect, vi } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import api from '../../api/client';
import { renderWithProviders } from '../../test/utils';
import ResourceDetailPage from '../ResourceDetailPage';
import { cronjobsKind } from '../kinds/cronjobs';
import { Route, Routes } from 'react-router-dom';
import { mockCronJobs, mockCronJobHistory } from '../../mocks/data';

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

// Mock RawYamlPanel to simplify tests
vi.mock('../../components/RawYamlPanel', () => ({
  default: ({ value }: { value: string }) => <pre data-testid="raw-yaml-panel">{value}</pre>,
}));

function renderCronJobDetailPage(namespace: string, name: string) {
  return renderWithProviders(
    <Routes>
      <Route path="/cronjobs/:namespace/:name" element={<ResourceDetailPage spec={cronjobsKind} />} />
    </Routes>,
    { initialEntries: [`/cronjobs/${namespace}/${name}`] }
  );
}

describe('CronJobDetailPage', () => {
  it('renders cronjob name and status', async () => {
    renderCronJobDetailPage('default', 'daily-vuln-scan');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'daily-vuln-scan' })).toBeInTheDocument();
    });

    expect(screen.getByText('Enabled')).toBeInTheDocument();
  });

  it('renders schedule information', async () => {
    renderCronJobDetailPage('default', 'daily-vuln-scan');

    await waitFor(() => {
      expect(screen.getByText('0 9 * * 1-5')).toBeInTheDocument();
    });
  });

  it('shows not found error for invalid cronjob', async () => {
    renderCronJobDetailPage('default', 'nonexistent-cronjob');

    await waitFor(() => {
      expect(screen.getByText(/not found/i)).toBeInTheDocument();
    });
  });

  it('renders action buttons', async () => {
    renderCronJobDetailPage('default', 'daily-vuln-scan');

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Run Now' })).toBeInTheDocument();
    });

    expect(screen.getByRole('button', { name: 'Suspend' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument();
  });

  it('disables Run Now button when maxRetainedJobs limit is reached', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/cronjobs/:name', () => {
        const cronjob = mockCronJobs.find(c => c.name === 'daily-vuln-scan')!;
        return HttpResponse.json({ ...cronjob, maxRetainedJobs: 1 });
      }),
      http.get('/api/v1/namespaces/:namespace/cronjobs/:name/history', () => {
        return HttpResponse.json({
          jobs: mockCronJobHistory.slice(0, 2),
          total: 2,
          pagination: { limit: 20, offset: 0, totalCount: 2, hasMore: false },
        });
      }),
    );

    renderCronJobDetailPage('default', 'daily-vuln-scan');

    await waitFor(() => {
      const runNowButton = screen.getByRole('button', { name: 'Run Now: the limit of 1 retained jobs is reached' });
      expect(runNowButton).toBeDisabled();
    });
  });

  it('refreshes the history after Run Now', async () => {
    const historySpy = vi.spyOn(api, 'getCronJobHistory');
    vi.spyOn(api, 'triggerCronJob').mockResolvedValue({} as never);
    renderCronJobDetailPage('default', 'daily-vuln-scan');

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Run Now' })).toBeInTheDocument();
    });
    const callsBefore = historySpy.mock.calls.length;
    expect(callsBefore).toBeGreaterThanOrEqual(1);

    await userEvent.click(screen.getByRole('button', { name: 'Run Now' }));

    await waitFor(() => {
      expect(historySpy.mock.calls.length).toBeGreaterThan(callsBefore);
    });
  });
});
