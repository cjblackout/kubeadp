import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../contexts/ToastContext';
import AgentSessionDetailPage from '../AgentSessionDetailPage';
import api from '../../api/client';

vi.mock('../../components/SessionTerminal', () => ({
  default: () => <div data-testid="session-terminal">SessionTerminal</div>,
}));

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <MemoryRouter initialEntries={['/sessions/default/sess-1']}>
          <Routes>
            <Route path="/sessions/:namespace/:name" element={<AgentSessionDetailPage />} />
            <Route path="/sessions" element={<div>Sessions List</div>} />
          </Routes>
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe('AgentSessionDetailPage', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('shows error details and a link back to /sessions when loading fails', async () => {
    vi.spyOn(api, 'getAgentSession').mockRejectedValue(new Error('Session not found on cluster'));
    vi.spyOn(api, 'getAgentSessionLog').mockResolvedValue('');

    renderPage();

    await waitFor(() => expect(screen.getByText('Error loading session')).toBeInTheDocument());
    expect(screen.getByText('Session not found on cluster')).toBeInTheDocument();
    const backLink = screen.getByRole('link', { name: /back to sessions/i });
    expect(backLink).toHaveAttribute('href', '/sessions');
  });

  it('requires confirmation before deleting a session', async () => {
    vi.spyOn(api, 'getAgentSession').mockResolvedValue({
      name: 'sess-1',
      namespace: 'default',
      agentName: 'orch-1',
      phase: 'Running',
      paused: false,
      controlled: false,
      createdAt: '2026-01-01T00:00:00Z',
    });
    vi.spyOn(api, 'getAgentSessionLog').mockResolvedValue('hello');
    const deleteSpy = vi.spyOn(api, 'deleteAgentSession').mockResolvedValue(undefined);

    renderPage();

    await waitFor(() => expect(screen.getByRole('heading', { name: 'sess-1' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }));

    // ConfirmDialog should appear and delete should not have been called yet
    expect(screen.getByText('Delete Session')).toBeInTheDocument();
    expect(deleteSpy).not.toHaveBeenCalled();

    // Confirm deletion
    const buttons = screen.getAllByRole('button', { name: 'Delete' });
    fireEvent.click(buttons[buttons.length - 1]);
    await waitFor(() => expect(deleteSpy).toHaveBeenCalledWith('default', 'sess-1'));
  });
});
