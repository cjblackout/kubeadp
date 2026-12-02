import { describe, it, expect, vi } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../contexts/ToastContext';
import { AgentWorkerTabs } from '../AgentWorkerTabs';
import api, { Agent } from '../../api/client';

describe('AgentWorkerTabs', () => {
  const baseAgent: Agent = {
    name: 'dev-agent',
    namespace: 'default',
    workspaceDir: '/workspace',
    contextsCount: 0,
    credentialsCount: 0,
    skillsCount: 0,
    pluginsCount: 0,
    serverStatus: { ready: false, suspended: true },
    createdAt: '2026-01-01T00:00:00Z',
  };

  it('renders an error banner with retry button and suspended hint when models query fails', async () => {
    const spy = vi.spyOn(api, 'getAgentWorkerModels').mockRejectedValue(new Error('503 Service Unavailable'));
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <AgentWorkerTabs agent={baseAgent} tab="models" />
        </ToastProvider>
      </QueryClientProvider>,
    );

    await waitFor(() => expect(screen.getByRole('alert')).toBeInTheDocument());
    expect(screen.getByText(/503 Service Unavailable/)).toBeInTheDocument();
    expect(screen.getByText(/suspended/i)).toBeInTheDocument();

    fireEvent.click(screen.getByText('Retry'));
    await waitFor(() => expect(spy).toHaveBeenCalledTimes(2));
    spy.mockRestore();
  });

  it('loads cached quota (fresh=false) on Quota tab open and never requests fresh=true automatically', async () => {
    const spy = vi.spyOn(api, 'getAgentWorkerQuota').mockResolvedValue({ buckets: [] } as any);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <AgentWorkerTabs agent={{ ...baseAgent, serverStatus: { ready: true, suspended: false } }} tab="quota" />
        </ToastProvider>
      </QueryClientProvider>,
    );

    await waitFor(() => expect(spy).toHaveBeenCalledWith('default', 'dev-agent', false));
    expect(spy).not.toHaveBeenCalledWith('default', 'dev-agent', true);
    spy.mockRestore();
  });
});
