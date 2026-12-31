import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../contexts/ToastContext';
import { AgentWorkerTabs } from '../AgentWorkerTabs';
import ToastContainer from '../ToastContainer';
import api, { ApiError, type Agent } from '../../api/client';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  const mockedApi = {
    ...actual.api,
    getAgentWorkerModels: vi.fn(),
    getAgentWorkerJobs: vi.fn(),
    listJobs: vi.fn(),
    getAgentWorkerQuota: vi.fn(),
    getAgentWorkerAuthStatus: vi.fn(),
    getAgentWorkerAuthMethods: vi.fn(),
    setAgentWorkerAuthCredentials: vi.fn(),
    deleteAgentWorkerAuthCredentials: vi.fn(),
    startAgentWorkerAuth: vi.fn(),
    submitAgentWorkerAuthCode: vi.fn(),
    cancelAgentWorkerAuth: vi.fn(),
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
  credentialsCount: 0,
  pluginsCount: 0,
  serverStatus: { ready: true, suspended: false },
  createdAt: '2026-01-01T00:00:00Z',
};

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <MemoryRouter>
      <QueryClientProvider client={qc}>
        <ToastProvider>{ui}</ToastProvider>
      </QueryClientProvider>
    </MemoryRouter>,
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
      expect(screen.getByText('No models reported by this engine')).toBeInTheDocument();
    });
  });

  it('says that the agent cannot be reached, without the network error, and that it is being deleted', async () => {
    vi.mocked(api.getAgentWorkerJobs).mockRejectedValue(
      new ApiError(502, 'the agent cannot be reached; its pod is starting, stopping or gone', 'worker_unreachable'),
    );
    vi.mocked(api.listJobs).mockResolvedValue({ jobs: [], total: 0 } as never);
    const { unmount } = renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="jobs" />);
    expect(await screen.findByText('The agent cannot be reached. Retrying automatically.')).toBeInTheDocument();
    unmount();
    renderWithProviders(
      <AgentWorkerTabs agent={{ ...mockAgent, serverStatus: { ready: true, suspended: false, deleting: true } }} tab="jobs" />,
    );
    expect(await screen.findByText('The agent is being deleted.')).toBeInTheDocument();
  });

  it('shows "Model List Unavailable" and auto-retries on a 503 from the worker', async () => {
    const err = Object.assign(new Error('opencode model list is not ready yet; retry the call'), { status: 503 });
    vi.mocked(api.getAgentWorkerModels).mockRejectedValue(err);
    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="models" />);
    await waitFor(() => {
      expect(screen.getByText('Model List Unavailable')).toBeInTheDocument();
    });
    await waitFor(() => {
      expect(api.getAgentWorkerModels).toHaveBeenCalledWith('default', 'qwen-3-8-27b-nested');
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

  it('auth tab: renders provider/method dropdowns, saves API key write-only, and removes configured provider', async () => {
    vi.mocked(api.getAgentWorkerAuthStatus).mockResolvedValue({
      authenticated: true,
      engine: 'opencode',
      providers: [{ id: 'anthropic', authenticated: true, auth_type: 'api' }],
    });
    vi.mocked(api.getAgentWorkerAuthMethods).mockResolvedValue({
      engine: 'opencode',
      providers: [
        {
          id: 'anthropic',
          name: 'Anthropic',
          configured: true,
          auth_type: 'api',
          methods: [
            { id: 'api', label: 'API Key', type: 'api', fields: [{ name: 'api_key', label: 'Anthropic API Key', secret: true }] },
            { id: 'Claude Pro/Max', label: 'Claude Pro/Max', type: 'oauth_code' },
          ],
        },
      ],
    });
    vi.mocked(api.setAgentWorkerAuthCredentials).mockResolvedValue({ authenticated: true, provider: 'anthropic' });
    vi.mocked(api.deleteAgentWorkerAuthCredentials).mockResolvedValue({ deleted: true, provider: 'anthropic' });

    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="auth" />);

    await waitFor(() => expect(screen.getByText('Authenticated')).toBeInTheDocument());
    expect(screen.getByText('Configured Credentials')).toBeInTheDocument();

    const apiInput = screen.getByLabelText('Anthropic API Key') as HTMLInputElement;
    expect(apiInput.type).toBe('password');
    fireEvent.change(apiInput, { target: { value: 'sk-ant-secret-123' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save API Key' }));

    await waitFor(() => {
      expect(api.setAgentWorkerAuthCredentials).toHaveBeenCalledWith('default', 'qwen-3-8-27b-nested', {
        provider: 'anthropic',
        method: 'api',
        api_key: 'sk-ant-secret-123',
      });
    });
    await waitFor(() => expect(apiInput.value).toBe(''));

    // Removing configured credentials asks for confirmation first; the button
    // in the dialog carries the same label, so click it a second time.
    fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
    const dialog = (screen.getByRole('heading', { name: 'Remove Credentials' }).closest('dialog')) as HTMLElement;
    expect(api.deleteAgentWorkerAuthCredentials).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }));
    await waitFor(() => {
      expect(api.deleteAgentWorkerAuthCredentials).toHaveBeenCalledWith('default', 'qwen-3-8-27b-nested', 'anthropic');
    });
  });

  it('returns to the start of the sign-in when the code is refused', async () => {
    vi.mocked(api.getAgentWorkerAuthStatus).mockResolvedValue({ authenticated: false, engine: 'antigravity' } as never);
    vi.mocked(api.getAgentWorkerAuthMethods).mockResolvedValue({
      engine: 'antigravity',
      providers: [{ id: 'google', name: 'Google', configured: false, methods: [{ id: 'oauth', label: 'OAuth (Google)', type: 'oauth_code' }] }],
    } as never);
    vi.mocked(api.startAgentWorkerAuth).mockResolvedValueOnce({ authenticated: false, engine: 'antigravity', flow_type: 'code', url: 'https://example.org/auth' } as never);
    vi.mocked(api.submitAgentWorkerAuthCode).mockRejectedValueOnce(new Error('the code was refused'));

    renderWithProviders(
      <>
        <AgentWorkerTabs agent={{ ...mockAgent, engine: 'antigravity' }} tab="auth" />
        <ToastContainer />
      </>,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Start OAuth Flow' }));
    fireEvent.change(await screen.findByPlaceholderText('Authorization code'), { target: { value: 'abc' } });
    fireEvent.click(screen.getByRole('button', { name: 'Submit Code' }));
    expect(await screen.findByText(/Sign-in failed: the code was refused/)).toBeInTheDocument();
    expect(await screen.findByRole('button', { name: 'Start OAuth Flow' })).toBeInTheDocument();
    expect(screen.queryByPlaceholderText('Authorization code')).toBeNull();
  });

  it('offers cancel control when auth/start returns 409 auth_in_progress', async () => {
    vi.mocked(api.getAgentWorkerAuthStatus).mockResolvedValue({ authenticated: false, engine: 'claude-code', providers: [] });
    vi.mocked(api.getAgentWorkerAuthMethods).mockResolvedValue({
      engine: 'claude-code',
      providers: [
        {
          id: 'anthropic',
          name: 'Anthropic',
          configured: false,
          methods: [
            { id: 'oauth_claudeai', label: 'OAuth (Claude Subscription)', type: 'oauth_code' },
            { id: 'api', label: 'API Key', type: 'api', fields: [{ name: 'api_key', label: 'Anthropic API Key', secret: true }] },
          ],
        },
      ],
    });
    vi.mocked(api.startAgentWorkerAuth).mockRejectedValueOnce(new Error('auth_in_progress'));
    vi.mocked(api.cancelAgentWorkerAuth).mockResolvedValueOnce({ status: 'cancelled' });

    renderWithProviders(<AgentWorkerTabs agent={{ ...mockAgent, engine: 'claude-code' }} tab="auth" />);

    await waitFor(() => expect(screen.getByText('Unauthenticated')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Start OAuth Flow' }));

    await waitFor(() => {
      expect(screen.getByText(/An authentication flow is already in progress/)).toBeInTheDocument();
    });

    const cancelButton = screen.getByRole('button', { name: 'Cancel In-Progress Flow' });
    fireEvent.click(cancelButton);

    await waitFor(() => {
      expect(api.cancelAgentWorkerAuth).toHaveBeenCalledWith('default', 'qwen-3-8-27b-nested');
    });
  });

  it('jobs tab: renders table with Job CR link when matched and Direct when unmatched', async () => {
    vi.mocked(api.getAgentWorkerJobs).mockResolvedValue([
      {
        job_id: 'wjob-1',
        status: 'done',
        engine: 'opencode',
        started_at: '2026-01-01T00:00:00Z',
        completed_at: '2026-01-01T00:01:30Z',
      },
      {
        job_id: 'wjob-direct',
        status: 'running',
        engine: 'opencode',
        created_at: '2026-01-01T00:02:00Z',
      },
    ]);
    vi.mocked(api.listJobs).mockResolvedValue({
      jobs: [
        {
          name: 'kubeadp-job-1',
          namespace: 'default',
          jobId: 'wjob-1',
          phase: 'Completed',
          model: 'claude-3-7',
          createdAt: '2026-01-01T00:00:00Z',
        } as any,
      ],
      total: 1,
    });

    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="jobs" />);

    await waitFor(() => expect(screen.getByText('wjob-1')).toBeInTheDocument());
    expect(screen.getByRole('link', { name: 'kubeadp-job-1' })).toHaveAttribute('href', '/jobs/default/kubeadp-job-1');
    expect(screen.getByText('Direct')).toBeInTheDocument();
    expect(screen.getByText('1m 30s')).toBeInTheDocument();
  });

  it('shows shared not-ready state and skips requests on all worker tabs when agent is not ready', () => {
    const notReadyAgent: Agent = {
      ...mockAgent,
      serverStatus: { ready: false, suspended: false, url: '' },
      conditions: [
        {
          type: 'TeamValid',
          status: 'False',
          reason: 'TeamNotFound',
          message: 'Team "default" not found in namespace "default"',
        },
      ],
    };

    for (const tab of ['models', 'quota', 'projects', 'jobs', 'auth', 'maintenance']) {
      const { unmount } = renderWithProviders(<AgentWorkerTabs agent={notReadyAgent} tab={tab} />);
      expect(screen.getByTestId('agent-worker-not-ready')).toHaveTextContent(
        'Agent is not ready: Team "default" not found in namespace "default"'
      );
      unmount();
    }

    expect(api.getAgentWorkerModels).not.toHaveBeenCalled();
    expect(api.getAgentWorkerQuota).not.toHaveBeenCalled();
    expect(api.getAgentWorkerJobs).not.toHaveBeenCalled();
    expect(api.getAgentWorkerAuthStatus).not.toHaveBeenCalled();
  });
});
