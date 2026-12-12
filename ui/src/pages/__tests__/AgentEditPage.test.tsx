import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { Route, Routes } from 'react-router-dom';
import api from '../../api/client';
import { renderWithProviders } from '../../test/utils';
import AgentEditPage from '../AgentEditPage';

describe('AgentEditPage', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('prefills fields, shows immutable fields read-only, and submits updateAgent', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'agent-1',
      namespace: 'default',
      role: 'worker',
      engine: 'opencode',
      profile: 'Test profile',
      workspaceDir: '/workspace',
      webTerminal: { enabled: true },
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    const updateSpy = vi.spyOn(api, 'updateAgent').mockResolvedValue({
      name: 'agent-1',
      namespace: 'default',
      role: 'worker',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(
      <Routes>
        <Route path="/agents/:namespace/:name/edit" element={<AgentEditPage />} />
        <Route path="/agents/:namespace/:name" element={<div>Agent Detail</div>} />
      </Routes>,
      { initialEntries: ['/agents/default/agent-1/edit'] },
    );

    await waitFor(() => expect(screen.getByDisplayValue('Test profile')).toBeInTheDocument());
    expect(screen.getByText(/Name, namespace, and role are immutable/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }));

    await waitFor(() => expect(updateSpy).toHaveBeenCalledWith('default', 'agent-1', expect.objectContaining({
      name: 'agent-1',
      role: 'worker',
      webTerminal: { enabled: true },
    })));
  });

  it('shows conflict message on 409', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'agent-1',
      namespace: 'default',
      role: 'worker',
      workspaceDir: '/workspace',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    const err: any = new Error('conflict');
    err.status = 409;
    vi.spyOn(api, 'updateAgent').mockRejectedValue(err);

    renderWithProviders(
      <Routes>
        <Route path="/agents/:namespace/:name/edit" element={<AgentEditPage />} />
      </Routes>,
      { initialEntries: ['/agents/default/agent-1/edit'] },
    );

    await waitFor(() => expect(screen.getByRole('button', { name: 'Save Changes' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }));

    await waitFor(() => expect(screen.getByText('The agent changed, reload')).toBeInTheDocument());
  });
});
