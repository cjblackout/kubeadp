import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import api from '../../api/client';
import { renderWithProviders } from '../../test/utils';
import ServiceAccountsPage from '../ServiceAccountsPage';
import AgentCreatePage from '../AgentCreatePage';

describe('ServiceAccountsPage', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('lists service accounts with name, labels, and usedBy', async () => {
    vi.spyOn(api, 'listServiceAccounts').mockResolvedValue({
      serviceAccounts: [
        {
          name: 'agent-runner',
          createdAt: '2026-02-01T00:00:00Z',
          labels: { team: 'platform' },
          usedBy: [{ kind: 'Agent', name: 'claude-dev' }],
        },
      ],
    });

    renderWithProviders(<ServiceAccountsPage />);

    await waitFor(() => expect(screen.getByText('agent-runner')).toBeInTheDocument());
    expect(screen.getByText('team=platform')).toBeInTheDocument();
    expect(screen.getByText('Agent/claude-dev')).toBeInTheDocument();
  });

  it('validates DNS-1123 name and creates a service account', async () => {
    vi.spyOn(api, 'listServiceAccounts').mockResolvedValue({ serviceAccounts: [] });
    const createSpy = vi.spyOn(api, 'createServiceAccount').mockResolvedValue({
      name: 'my-sa',
      createdAt: '2026-02-01T00:00:00Z',
    });

    renderWithProviders(<ServiceAccountsPage />);

    fireEvent.click(screen.getByRole('button', { name: 'Create Service Account' }));
    fireEvent.change(screen.getByLabelText(/^Name$/i), { target: { value: 'INVALID_NAME' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    expect(screen.getByText(/DNS-1123/i)).toBeInTheDocument();
    expect(createSpy).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText(/^Name$/i), { target: { value: 'my-sa' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => expect(createSpy).toHaveBeenCalledWith('default', { name: 'my-sa' }));
  });

  it('shows 409 error message when deleting a service account in use', async () => {
    vi.spyOn(api, 'listServiceAccounts').mockResolvedValue({
      serviceAccounts: [{ name: 'sa-in-use', createdAt: '2026-01-01T00:00:00Z', usedBy: [{ kind: 'Agent', name: 'a1' }] }],
    });
    vi.spyOn(api, 'deleteServiceAccount').mockRejectedValue(new Error('service account is still in use'));

    renderWithProviders(<ServiceAccountsPage />);

    await screen.findByText('sa-in-use');
    const rowDeleteBtn = await screen.findByRole('button', { name: 'Delete' });
    fireEvent.click(rowDeleteBtn);
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Delete' })).toHaveLength(2));
    fireEvent.click(screen.getAllByRole('button', { name: 'Delete' })[1]);

    expect(await screen.findByText('service account is still in use')).toBeInTheDocument();
  });
});

describe('Service Account dropdown in AgentCreatePage', () => {
  it('populates service account dropdown from listServiceAccounts', async () => {
    vi.spyOn(api, 'listServiceAccounts').mockResolvedValue({
      serviceAccounts: [
        { name: 'default', createdAt: '2026-01-01T00:00:00Z' },
        { name: 'agent-runner', createdAt: '2026-02-01T00:00:00Z' },
      ],
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    const saBtn = await screen.findByRole('button', { name: /Select service account/i });
    fireEvent.click(saBtn);

    await waitFor(() => expect(screen.getByRole('option', { name: 'agent-runner' })).toBeInTheDocument());
  });
});
