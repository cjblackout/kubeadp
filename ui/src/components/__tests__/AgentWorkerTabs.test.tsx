import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../contexts/ToastContext';
import { AgentWorkerTabs } from '../AgentWorkerTabs';
import api, { type Agent } from '../../api/client';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  const mockedApi = {
    ...actual.api,
    getAgentWorkerModels: vi.fn(),
    getAgentWorkerRemoteControlStatus: vi.fn(),
    getAgentWorkerQuota: vi.fn(),
  };
  return {
    ...actual,
    default: mockedApi,
    api: mockedApi,
  };
});

const mockAgent: Agent = {
  name: 'qwen-3-8-27b-nested',
  namespace: 'default',
  engine: 'opencode',
  workspaceDir: '/workspace',
  contextsCount: 0,
  credentialsCount: 0,
  skillsCount: 0,
  pluginsCount: 0,
  serverStatus: { ready: true, suspended: false },
  createdAt: '2026-01-01T00:00:00Z',
};

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>{ui}</ToastProvider>
    </QueryClientProvider>,
  );
}

describe('AgentWorkerTabs', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('shows empty-state message when models list is empty', async () => {
    vi.mocked(api.getAgentWorkerModels).mockResolvedValue([]);
    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="models" />);
    await waitFor(() => {
      expect(screen.getByText('No models configured for this engine')).toBeInTheDocument();
    });
  });

  it('shows "Model list not ready yet" and auto-retries on a 503 from the worker', async () => {
    const err = Object.assign(new Error('opencode model list is not ready yet; retry the call'), { status: 503 });
    vi.mocked(api.getAgentWorkerModels).mockRejectedValue(err);
    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="models" />);
    await waitFor(() => {
      expect(screen.getByText('Model list not ready yet')).toBeInTheDocument();
    });
    await waitFor(() => {
      expect(api.getAgentWorkerModels).toHaveBeenCalledWith('default', 'qwen-3-8-27b-nested');
    });
  });

  it('shows the not-available text when remote-control status returns 501', async () => {
    const err = Object.assign(new Error('remote control is not supported by engine opencode'), { status: 501 });
    vi.mocked(api.getAgentWorkerRemoteControlStatus).mockRejectedValue(err);
    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="maintenance" />);
    await waitFor(() => {
      expect(screen.getByText('Not available for this engine')).toBeInTheDocument();
    });
  });

  it('loads cached quota (fresh=false) on Quota tab open and never requests fresh=true automatically', async () => {
    vi.mocked(api.getAgentWorkerQuota).mockResolvedValue({ buckets: [] } as any);
    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="quota" />);

    await waitFor(() =>
      expect(api.getAgentWorkerQuota).toHaveBeenCalledWith('default', 'qwen-3-8-27b-nested', false),
    );
    expect(api.getAgentWorkerQuota).not.toHaveBeenCalledWith('default', 'qwen-3-8-27b-nested', true);
  });
});
