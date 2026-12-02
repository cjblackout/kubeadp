import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AgentWorkerTabs } from '../AgentWorkerTabs';
import { api } from '../../api/client';
import type { Agent } from '../../api/types';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    api: {
      ...actual.api,
      getAgentWorkerModels: vi.fn(),
      getAgentWorkerRemoteControlStatus: vi.fn(),
    },
  };
});

vi.mock('../Toast', () => ({
  useToast: () => ({ addToast: vi.fn() }),
}));

const mockAgent: Agent = {
  name: 'qwen-3-8-27b-nested',
  namespace: 'default',
  engine: 'opencode',
  workspaceDir: '/workspace',
  port: 4096,
  status: { phase: 'Ready', readyReplicas: 1, desiredReplicas: 1 },
} as unknown as Agent;

function renderWithQuery(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

describe('AgentWorkerTabs', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('shows "No models configured for this engine" when models list is empty', async () => {
    vi.mocked(api.getAgentWorkerModels).mockResolvedValue([]);
    renderWithQuery(<AgentWorkerTabs agent={mockAgent} tab="models" />);
    await waitFor(() => {
      expect(screen.getByText('No models configured for this engine')).toBeInTheDocument();
    });
  });

  it('shows "Not available for this engine" when remote-control status returns 501', async () => {
    const err = Object.assign(new Error('remote control is not supported by engine opencode'), { status: 501 });
    vi.mocked(api.getAgentWorkerRemoteControlStatus).mockRejectedValue(err);
    renderWithQuery(<AgentWorkerTabs agent={mockAgent} tab="maintenance" />);
    await waitFor(() => {
      expect(screen.getByText('Not available for this engine')).toBeInTheDocument();
    });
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
