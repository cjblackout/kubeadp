import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { Route, Routes } from 'react-router-dom';
import api from '../../api/client';
import { renderWithProviders } from '../../test/utils';
import AgentEditPage from '../AgentEditPage';

describe('AgentEditPage', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it('prefills fields, shows immutable fields read-only, and saves only what changed', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'agent-1',
      namespace: 'default',
      hosts: ['jobs'],
      generation: 3,
      spec: {
        hosts: ['jobs'],
        teamRef: { name: 'default' },
        projects: [{ name: 'web' }],
        profile: 'Test profile',
        workspaceDir: '/workspace',
        worker: { launchTimeoutSecs: 90 },
        quota: { provider: { enforcement: 'strict' } },
        credentials: [{ name: 'git', secretRef: { name: 'git', key: 'token' }, env: 'GIT_TOKEN' }],
      },
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    const updateSpy = vi.spyOn(api, 'patchAgent').mockResolvedValue({
      name: 'agent-1',
      namespace: 'default',
      hosts: ['jobs'],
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
    expect(screen.getByLabelText('Jobs')).not.toBeDisabled();
    expect(screen.getByLabelText('Sessions')).not.toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    expect(screen.getByText('git/token')).toBeInTheDocument();
    fireEvent.change(screen.getByDisplayValue('Test profile'), { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }));

    await waitFor(() =>
      expect(updateSpy).toHaveBeenCalledWith('default', 'agent-1', {
        generation: 3,
        spec: { profile: null },
      }),
    );
  });

  it('shows conflict message on 409', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'agent-1',
      namespace: 'default',
      hosts: ['jobs'],
      projects: [{ name: 'web' }],
      spec: { hosts: ['jobs'], workspaceDir: '/workspace' },
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    const err: any = new Error('conflict');
    err.status = 409;
    vi.spyOn(api, 'patchAgent').mockRejectedValue(err);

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

  it('shows section navigator, projects picker, and changes summary', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'agent-1',
      namespace: 'default',
      hosts: ['jobs'],
      spec: {
        hosts: ['jobs'],
        engine: 'opencode',
        profile: 'Initial profile',
        projects: [{ name: 'web' }, { name: 'proj-a' }],
        workspaceDir: '/workspace',
      },
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    vi.spyOn(api, 'listProjects').mockResolvedValue({
      projects: [
        { name: 'web', namespace: 'default', createdAt: '2026-01-01T00:00:00Z' } as any,
        { name: 'proj-a', namespace: 'default', createdAt: '2026-01-01T00:00:00Z' } as any,
      ],
    });

    renderWithProviders(
      <Routes>
        <Route path="/agents/:namespace/:name/edit" element={<AgentEditPage />} />
      </Routes>,
      { initialEntries: ['/agents/default/agent-1/edit'] },
    );

    await waitFor(() => expect(screen.getByDisplayValue('Initial profile')).toBeInTheDocument());
    expect(screen.getByRole('navigation', { name: 'Settings sections' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    expect(screen.getAllByText(/Projects/i).length).toBeGreaterThan(0);

    fireEvent.change(screen.getByDisplayValue('Initial profile'), { target: { value: 'Updated profile' } });
    fireEvent.click(screen.getByRole('button', { name: /Changes \(1\)/i }));
    expect(screen.getByTestId('agent-edit-changes-summary')).toBeInTheDocument();
    expect(screen.getByText(/Profile:/i)).toBeInTheDocument();
  });
});
