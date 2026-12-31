import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import ResourceFormPage from '../ResourceFormPage';
import { agentsKind } from '../kinds/agents';
const AgentCreatePage = () => <ResourceFormPage spec={agentsKind} mode="create" />;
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

    expect(screen.getByLabelText(/^Name( \*)?$/)).toBeInTheDocument();
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    expect(screen.getByRole('button', { name: 'Cancel' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Create' })).toBeInTheDocument();
  });

  it('shows inline validation errors when submitting without required fields', async () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(screen.getAllByText('Name is required.').length).toBeGreaterThan(0);
    });
  });

  it('sends worker fields when role is worker', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'worker-1',
      namespace: 'default',
      hosts: ['jobs'],
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.change(screen.getByLabelText(/^Name( \*)?$/), { target: { value: 'worker-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    fireEvent.change(document.getElementById('worker-maxRuntime')!, { target: { value: '45' } });
    await waitFor(() => {
      expect(document.getElementById('agent-team')!).toHaveTextContent('default');
    });

    fireEvent.click(screen.getByLabelText('Sessions'));
    fireEvent.click(document.getElementById('agent-projects')!);
    fireEvent.click(await screen.findByRole('button', { name: 'Web App' }));

    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(createSpy).toHaveBeenCalledWith(
        'default',
        'worker-1',
        expect.objectContaining({
          hosts: ['jobs'],
          worker: expect.objectContaining({
            maxRuntime: '45m',
          }),
        }),
      );
    });
  });

  it('never sends worker when role switches to orchestrator after filling worker fields', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'orch-1',
      namespace: 'default',
      hosts: ['sessions'],
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.change(screen.getByLabelText(/^Name( \*)?$/), { target: { value: 'orch-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));

    // Uncheck Jobs so agent hosts sessions only
    fireEvent.click(screen.getByLabelText('Jobs'));

    fireEvent.click(document.getElementById('agent-projects')!);
    fireEvent.click(await screen.findByRole('button', { name: 'Web App' }));

    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(createSpy).toHaveBeenCalled();
    });
    const payload = createSpy.mock.calls[0][2];
    expect(payload.hosts).toEqual(['sessions']);
    expect(payload.worker).toBeUndefined();
  });

  it('sends sessions section values when sessions is hosted', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'orch-2',
      namespace: 'default',
      hosts: ['sessions'],
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.change(screen.getByLabelText(/^Name( \*)?$/), { target: { value: 'orch-2' } });
    fireEvent.click(screen.getByLabelText('Jobs'));

    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    fireEvent.change(document.getElementById('sessions-preview-portStart')!, { target: { value: '18060' } });
    fireEvent.change(document.getElementById('sessions-preview-portEnd')!, { target: { value: '18079' } });

    fireEvent.click(document.getElementById('agent-projects')!);
    fireEvent.click(await screen.findByRole('button', { name: 'Web App' }));

    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(createSpy).toHaveBeenCalledWith(
        'default',
        'orch-2',
        expect.objectContaining({
          hosts: ['sessions'],
          sessions: expect.objectContaining({
            preview: { portStart: 18060, portEnd: 18079 },
          }),
        }),
      );
    });
  });
});
