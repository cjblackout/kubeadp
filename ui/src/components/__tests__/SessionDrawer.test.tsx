import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import SessionDrawer from '../SessionDrawer';
import api, { Agent, AgentSessionRemoteControlStatus } from '../../api/client';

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
      hosts: ['jobs'],
      engine: 'opencode',
      workspaceDir: '/workspace',
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({ sessions: [], total: 0 });

    renderWithProviders(
      <SessionDrawer namespace="default" agentName="worker-1" createSignal={1} />
    );

    await waitFor(() => {
      expect(screen.getByText('Sessions are only supported on agents that host sessions.')).toBeInTheDocument();
    });
  });

  it('renders session create form with read-only engine, validation, and collapsible sections for orchestrator', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'orch-1',
      namespace: 'default',
      hosts: ['sessions'],
      engine: 'claude-code',
      workspaceDir: '/workspace',
      credentialsCount: 0,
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

    // Submit with an empty display name triggers inline validation
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    expect(screen.getAllByText('Display name is required.').length).toBeGreaterThan(0);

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

  it('shows the effective settings table in the config view', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue({
      name: 'orch-1',
      namespace: 'default',
      hosts: ['sessions'],
      engine: 'opencode',
      workspaceDir: '/workspace',
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
      sessions: [
        {
          name: 'sess-1',
          namespace: 'default',
          agentName: 'orch-1',
          phase: 'Running',
          paused: false,
          controlled: true,
          createdAt: '2026-01-01T00:00:00Z',
          effective: {
            credentials: [{ name: 'gh', origin: 'agent' }],
            contexts: [{ name: 'app', origin: 'project' }],
          },
        },
      ],
      total: 1,
    });

    renderWithProviders(<SessionDrawer namespace="default" agentName="orch-1" />);

    // Expand the session row and open the Config view.
    await screen.findByRole('button', { name: /Running session sess-1/ });
    fireEvent.click(screen.getByRole('button', { name: /Running session sess-1/ }));
    fireEvent.click(await screen.findByRole('button', { name: 'Config' }));

    expect(await screen.findByRole('heading', { name: 'Effective Settings' })).toBeInTheDocument();
    expect(screen.getAllByRole('row')).toHaveLength(3);
    expect(screen.getByText('Agent')).toBeInTheDocument();
    expect(screen.getByText('Project')).toBeInTheDocument();
  });

  const orchestrator: Agent = {
    name: 'orch-1',
    namespace: 'default',
    hosts: ['sessions'],
    engine: 'claude-code',
    workspaceDir: '/workspace',
    credentialsCount: 0,
    pluginsCount: 0,
    createdAt: '2026-01-01T00:00:00Z',
  };

  const sessionRow = (remoteControl: AgentSessionRemoteControlStatus | undefined) => ({
    name: 'rc-session',
    namespace: 'default',
    agentName: 'orch-1',
    project: 'web',
    phase: 'Running',
    paused: false,
    controlled: true,
    createdAt: '2026-01-01T00:00:00Z',
    remoteControl,
  });

  it('shows the remote control state, name and link in the session row', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue(orchestrator);
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
      sessions: [sessionRow({ state: 'On', name: 'rc-name', url: 'https://rc.example/sessions/rc', message: 'connected' })],
      total: 1,
    });

    renderWithProviders(<SessionDrawer namespace="default" agentName="orch-1" />);

    await waitFor(() => {
      expect(screen.getByText('rc-name')).toBeInTheDocument();
    });

    // The state chip carries the reason as its tooltip.
    expect(screen.getByTitle('connected')).toHaveTextContent('On');

    // The link opens the reported https address in a new tab.
    const link = screen.getByRole('link', { name: /Open remote control/i });
    expect(link).toHaveAttribute('href', 'https://rc.example/sessions/rc');
    expect(link).toHaveAttribute('target', '_blank');
  });

  it('does not link a remote control address that is not https', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue(orchestrator);
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
      sessions: [sessionRow({ state: 'On', url: 'http://rc.example/sessions/rc' })],
      total: 1,
    });

    renderWithProviders(<SessionDrawer namespace="default" agentName="orch-1" />);

    await waitFor(() => {
      expect(screen.getByText('On')).toBeInTheDocument();
    });
    expect(screen.queryByRole('link', { name: /Open remote control/i })).not.toBeInTheDocument();
  });

  it('shows nothing for the remote control of an engine that does not support it', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue(orchestrator);
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
      sessions: [sessionRow({ state: 'NotSupported' })],
      total: 1,
    });

    renderWithProviders(<SessionDrawer namespace="default" agentName="orch-1" />);

    await waitFor(() => {
      expect(screen.getByText('rc-session')).toBeInTheDocument();
    });
    expect(screen.queryByText('NotSupported')).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /Open remote control/i })).not.toBeInTheDocument();
  });
});
