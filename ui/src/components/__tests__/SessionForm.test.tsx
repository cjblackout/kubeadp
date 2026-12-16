import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import SessionForm from '../SessionForm';
import { ToastProvider } from '../../contexts/ToastContext';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import api from '../../api/client';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    default: {
      ...actual.default,
      listAgents: vi.fn().mockResolvedValue({
        agents: [
          { name: 'orch-1', namespace: 'default', role: 'orchestrator', engine: 'claude-code' },
          { name: 'worker-1', namespace: 'default', role: 'worker', engine: 'opencode' },
        ],
        total: 2,
      }),
      getAgent: vi.fn().mockResolvedValue({
        name: 'orch-1',
        namespace: 'default',
        role: 'orchestrator',
        engine: 'claude-code',
      }),
      listAgentSessions: vi.fn().mockResolvedValue({ sessions: [], total: 0 }),
      createAgentSession: vi.fn(),
    },
  };
});

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <NamespaceProvider>
          <ToastProvider>{ui}</ToastProvider>
        </NamespaceProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('SessionForm', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
  });

  it('shows Orchestrator Agent dropdown when agent prop is omitted (Sessions page)', async () => {
    renderWithProviders(
      <SessionForm mode="create" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );

    expect(screen.getByLabelText(/Orchestrator Agent/i)).toBeInTheDocument();
    await waitFor(() => {
      expect(api.listAgents).toHaveBeenCalledWith('default', { limit: 200 });
    });
  });

  it('hides Orchestrator Agent dropdown when agent prop is provided (Agent detail page)', async () => {
    renderWithProviders(
      <SessionForm
        mode="create"
        agent="orch-1"
        namespace="default"
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    expect(screen.queryByLabelText(/Orchestrator Agent/i)).not.toBeInTheDocument();
    await waitFor(() => {
      const engineInput = screen.getByLabelText(/Engine/i) as HTMLInputElement;
      expect(engineInput).toBeDisabled();
      expect(engineInput.value).toBe('Claude Code');
    });
  });
});
