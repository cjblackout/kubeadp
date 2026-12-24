import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import SessionDrawer from '../SessionDrawer';
import api from '../../api/client';

vi.mock('../SessionTerminal', () => ({
  default: () => <div data-testid="session-terminal" />,
}));

describe('SessionDrawer', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('shows orchestrator-only message when agent is a worker', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'worker-1',
      namespace: 'default',
      role: 'worker',
      engine: 'opencode',
      workspaceDir: '/workspace',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({ sessions: [], total: 0 });

    renderWithProviders(
      <SessionDrawer namespace="default" agentName="worker-1" createSignal={1} />
    );

    await waitFor(() => {
      expect(screen.getByText('Sessions are only supported on orchestrator agents.')).toBeInTheDocument();
    });
  });

  it('renders session create form with read-only engine, validation, and collapsible sections for orchestrator', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'orch-1',
      namespace: 'default',
      role: 'orchestrator',
      engine: 'claude-code',
      workspaceDir: '/workspace',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
      sessions: [
        {
          name: 'existing-session',
          namespace: 'default',
          agentName: 'orch-1',
          project: 'web',
          phase: 'Running',
          paused: false,
          controlled: true,
          createdAt: '2026-01-01T00:00:00Z',
        },
      ],
      total: 1,
    });

    renderWithProviders(
      <SessionDrawer namespace="default" agentName="orch-1" createSignal={1} />
    );

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'New Session' })).toBeInTheDocument();
    });

    await waitFor(() => {
      expect(screen.getByDisplayValue('Claude Code')).toBeInTheDocument();
    });

    // D3: the session's project from the spec is a link to the project page.
    const sessionProjectLink = screen.getAllByRole('link').find(
      (a) => a.getAttribute('href') === '/projects/default/web',
    );
    expect(sessionProjectLink).toBeTruthy();

    // Submit with empty name triggers inline validation
    fireEvent.click(screen.getByRole('button', { name: 'Create Session' }));
    expect(screen.getAllByText('Session name or display name is required.').length).toBeGreaterThan(0);

    // Duplicate name triggers inline duplicate error
    fireEvent.change(screen.getByLabelText(/^Name/), {
      target: { value: 'existing-session' },
    });
    expect(screen.getAllByText(/already exists on this agent/i).length).toBeGreaterThan(0);

    // Toggle Repository and Instructions section
    expect(screen.queryByLabelText('Repository URL')).not.toBeInTheDocument();
    fireEvent.click(screen.getByText('Repository and Instructions'));
    expect(screen.getByLabelText('Repository URL')).toBeInTheDocument();
  });
});
