import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import SessionDrawer from '../SessionDrawer';
import api, { Agent, AgentSessionRemoteControlStatus } from '../../api/client';
import { columnTexts } from '../../test/forms';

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
      expect(screen.getByText('This agent does not host sessions.')).toBeInTheDocument();
    });
  });

  it('checks the names in the create form', async () => {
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


    // Submit with an empty display name triggers inline validation
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    expect(screen.getAllByText('Display name is required.').length).toBeGreaterThan(0);

    // Duplicate name triggers inline duplicate error
    fireEvent.click(screen.getByRole('button', { name: 'Set Name' }));
    fireEvent.change(document.getElementById('session-name')!, {
      target: { value: 'existing-session' },
    });
    expect(screen.getAllByText(/already exists on this agent/i).length).toBeGreaterThan(0);

    expect(document.getElementById('section-repository')).toBeNull();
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
    expect(columnTexts(2)).toEqual(['Agent', 'Project']);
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

  it('links the remote control in the session row', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue(orchestrator);
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
      sessions: [sessionRow({ state: 'On', name: 'rc-name', url: 'https://rc.example/sessions/rc', message: 'connected' })],
      total: 1,
    });

    renderWithProviders(<SessionDrawer namespace="default" agentName="orch-1" />);

    // The link opens the reported https address in a new tab.
    const link = await screen.findByRole('link', { name: /Open remote control/i });
    expect(link).toHaveAttribute('href', 'https://rc.example/sessions/rc');
    expect(link).toHaveAttribute('target', '_blank');

    // State and name are in the settings of the session, not in its row.
    expect(screen.queryByText('rc-name')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /session rc-session$/, expanded: false }));
    fireEvent.click(screen.getByRole('button', { name: 'Config' }));
    expect(screen.getByTitle('connected')).toHaveTextContent('On');
    expect(screen.getByRole('link', { name: 'Edit session rc-session' })).toHaveAttribute('href', '/sessions/default/rc-session/edit');
  });

  it('keeps Share and Open Remote Control as separate buttons', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue(orchestrator);
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
      sessions: [sessionRow({ state: 'On', name: 'rc-name', url: 'https://rc.example/sessions/rc', message: 'connected' })],
      total: 1,
    });

    renderWithProviders(<SessionDrawer namespace="default" agentName="orch-1" />);

    // The share link and the remote-control link are distinct controls with
    // their own labels and icons.
    const share = await screen.findByRole('button', { name: 'Share Link rc-session' });
    expect(share).toBeInTheDocument();
    const remote = screen.getByRole('link', { name: 'Open remote control for rc-session' });
    expect(remote).toBeInTheDocument();
  });

  it('does not link a remote control address that is not https', async () => {
    vi.spyOn(api, 'getAgent').mockResolvedValue(orchestrator);
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
      sessions: [sessionRow({ state: 'On', url: 'http://rc.example/sessions/rc' })],
      total: 1,
    });

    renderWithProviders(<SessionDrawer namespace="default" agentName="orch-1" />);

    await waitFor(() => {
      expect(screen.getByText('rc-session')).toBeInTheDocument();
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

  it('disables the restart button only for the session that restarts', async () => {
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
      sessions: ['one', 'two'].map((name) => ({
        name,
        namespace: 'default',
        agentName: 'orch-1',
        project: 'web',
        phase: 'Running',
        paused: false,
        controlled: true,
        createdAt: '2026-01-01T00:00:00Z',
      })),
      total: 2,
    });
    const restart = vi.spyOn(api, 'restartAgentSession').mockReturnValue(new Promise(() => {}));
    renderWithProviders(<SessionDrawer namespace="default" agentName="orch-1" />);

    fireEvent.click(await screen.findByRole('button', { name: 'Restart session one' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Restart' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Restart session one' })).toBeDisabled());
    expect(restart).toHaveBeenCalledWith('default', 'one');
    expect(screen.getByRole('button', { name: 'Restart session two' })).toBeEnabled();
    expect(screen.getByRole('button', { name: 'Stop session two' })).toBeEnabled();
  });
});
