import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import AgentCreatePage from '../AgentCreatePage';
import api from '../../api/client';

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

describe('AgentCreatePage', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
    vi.spyOn(api, 'listTeams').mockResolvedValue({
      teams: [{ group: 'default' } as never],
      total: 1,
    });
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title', () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    expect(screen.getByRole('heading', { name: 'New Agent' })).toBeInTheDocument();
  });

  it('renders form fields', () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    expect(screen.getByPlaceholderText('e.g. code-worker')).toBeInTheDocument();
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    expect(screen.getByRole('button', { name: 'Cancel' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Create Agent' })).toBeInTheDocument();
  });

  it('shows inline validation errors when submitting without required fields', async () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.click(screen.getByRole('button', { name: 'Create Agent' }));

    await waitFor(() => {
      expect(screen.getAllByText('Agent name is required.').length).toBeGreaterThan(0);
    });
  });

  it('sends worker fields when role is worker', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'worker-1',
      namespace: 'default',
      role: 'worker',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), { target: { value: 'worker-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    fireEvent.change(screen.getByLabelText(/Max Parallel Runs/i), { target: { value: '4' } });
    fireEvent.change(screen.getByLabelText(/Default Model/i), { target: { value: 'claude-3-5-sonnet' } });
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Select team/i })).toHaveTextContent('default');
    });

    fireEvent.click(screen.getByRole('button', { name: /Projects:/i }));
    fireEvent.click(screen.getByRole('button', { name: /^web$/i }));

    fireEvent.click(screen.getByRole('button', { name: 'Create Agent' }));

    await waitFor(() => {
      expect(createSpy).toHaveBeenCalledWith(
        'default',
        'worker-1',
        expect.objectContaining({
          role: 'worker',
          worker: expect.objectContaining({
            maxParallel: 4,
            defaultModel: 'claude-3-5-sonnet',
          }),
        }),
      );
    });
  });

  it('never sends worker when role switches to orchestrator after filling worker fields', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'orch-1',
      namespace: 'default',
      role: 'orchestrator',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), { target: { value: 'orch-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    fireEvent.change(screen.getByLabelText(/Max Parallel Runs/i), { target: { value: '4' } });

    // Switch role to orchestrator
    fireEvent.click(screen.getByLabelText(/^Role$/i));
    const orchOption = await screen.findByRole('option', { name: 'Orchestrator' });
    fireEvent.click(orchOption);

    fireEvent.click(screen.getByRole('button', { name: /Projects:/i }));
    fireEvent.click(screen.getByRole('button', { name: /^web$/i }));

    fireEvent.click(screen.getByRole('button', { name: 'Create Agent' }));

    await waitFor(() => {
      expect(createSpy).toHaveBeenCalled();
    });
    const payload = createSpy.mock.calls[0][2];
    expect(payload.role).toBe('orchestrator');
    expect(payload.worker).toBeUndefined();
  });

  it('sends orchestrator section values when role is orchestrator', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'orch-2',
      namespace: 'default',
      role: 'orchestrator',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.change(screen.getByPlaceholderText('e.g. code-worker'), { target: { value: 'orch-2' } });
    fireEvent.click(screen.getByLabelText(/^Role$/i));
    const orchOption = await screen.findByRole('option', { name: 'Orchestrator' });
    fireEvent.click(orchOption);

    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    fireEvent.change(screen.getByLabelText(/Preview Port Start/i), { target: { value: '18060' } });
    fireEvent.change(screen.getByLabelText(/Preview Port End/i), { target: { value: '18079' } });

    fireEvent.click(screen.getByRole('button', { name: /Projects:/i }));
    fireEvent.click(screen.getByRole('button', { name: /^web$/i }));

    fireEvent.click(screen.getByRole('button', { name: 'Create Agent' }));

    await waitFor(() => {
      expect(createSpy).toHaveBeenCalledWith(
        'default',
        'orch-2',
        expect.objectContaining({
          role: 'orchestrator',
          orchestrator: expect.objectContaining({
            preview: { portStart: 18060, portEnd: 18079 },
          }),
        }),
      );
    });
  });
});
