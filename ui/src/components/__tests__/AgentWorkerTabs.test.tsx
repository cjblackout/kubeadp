import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/react';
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
    getAgentWorkerAuthStatus: vi.fn(),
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

  it('auth tab: passes provider+method for opencode and never reports a started flow without an actionable result', async () => {
    vi.mocked(api.getAgentWorkerAuthStatus).mockResolvedValue({ authenticated: false });
    vi.mocked(api.startAgentWorkerAuth).mockResolvedValue({
      authenticated: false,
      engine: 'opencode',
      oauth_url: 'https://auth.openai.com/codex/device',
      url: 'https://auth.openai.com/codex/device',
      code: 'HCT0-5UTYX',
    });
    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="auth" />);

    await waitFor(() => expect(screen.getByText('Unauthenticated')).toBeInTheDocument());

    const providerInput = screen.getByPlaceholderText(/Provider \(e.g. openai/);
    const methodInput = screen.getByPlaceholderText(/Method \(e.g. ChatGPT/);
    expect(providerInput).toBeInTheDocument();
    expect(methodInput).toBeInTheDocument();

    // The Start button is disabled until a provider is entered (opencode requires one).
    const startButton = screen.getByRole('button', { name: 'Start OAuth Flow' });
    expect(startButton).toBeDisabled();
  });

  it('auth tab: opencode flow surfaces engine name, normalized url, code and hides the paste-code box', async () => {
    vi.mocked(api.getAgentWorkerAuthStatus).mockResolvedValue({ authenticated: false });
    vi.mocked(api.startAgentWorkerAuth).mockResolvedValue({
      authenticated: false,
      engine: 'opencode',
      oauth_url: 'https://auth.openai.com/codex/device',
      url: 'https://auth.openai.com/codex/device',
      code: 'HCT0-5UTYX',
    });
    renderWithProviders(<AgentWorkerTabs agent={mockAgent} tab="auth" />);

    await waitFor(() => expect(screen.getByText('Unauthenticated')).toBeInTheDocument());

    await waitFor(() => screen.getByPlaceholderText(/Provider \(e.g. openai/));
    const providerInput = screen.getByPlaceholderText(/Provider \(e.g. openai/);
    const methodInput = screen.getByPlaceholderText(/Method \(e.g. ChatGPT/);
    fireEvent.change(providerInput, { target: { value: 'openai' } });
    fireEvent.change(methodInput, { target: { value: 'ChatGPT Pro/Plus (headless)' } });

    const startButton = screen.getByRole('button', { name: 'Start OAuth Flow' });
    expect(startButton).not.toBeDisabled();
    fireEvent.click(startButton);

    await waitFor(() => {
      expect(api.startAgentWorkerAuth).toHaveBeenCalledWith(
        'default',
        'qwen-3-8-27b-nested',
        { provider: 'openai', method: 'ChatGPT Pro/Plus (headless)' },
      );
    });

    await waitFor(() => {
      expect(screen.getByText(/Engine:/)).toBeInTheDocument();
      expect(screen.getByText('OpenCode', { selector: 'span' })).toBeInTheDocument();
      expect(screen.getByText(/HCT0-5UTYX/)).toBeInTheDocument();
      expect(screen.getByText('Open this URL in your browser to authorize:')).toBeInTheDocument();
    });
    // The paste-code box must be absent for the opencode device flow.
    expect(screen.queryByPlaceholderText('Paste callback / auth code here...')).not.toBeInTheDocument();
  });

  it('offers cancel control when auth/start returns 409 auth_in_progress', async () => {
    vi.mocked(api.getAgentWorkerAuthStatus).mockResolvedValue({ authenticated: false });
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
});
