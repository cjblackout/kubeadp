import { describe, it, expect, vi } from 'vitest';
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import ResourceDetailPage from '../ResourceDetailPage';
import { agentsKind } from '../kinds/agents';
import ToastContainer from '../../components/ToastContainer';
import { Route, Routes } from 'react-router-dom';

vi.mock('../../components/YamlViewer', () => ({
  default: () => <div data-testid="yaml-viewer">YamlViewer</div>,
}));

vi.mock('../../components/TerminalPanel', () => ({
  default: () => <div data-testid="terminal-panel">TerminalPanel</div>,
}));

vi.mock('../../components/LogScreen', () => ({
  LogScreen: ({ lines }: { lines: Array<{ id: string; text: string }> }) => (
    <div data-testid="log-screen">{lines.map((l) => <div key={l.id}>{l.text}</div>)}</div>
  ),
}));

vi.mock('../../components/SessionTerminal', () => ({
  default: ({ sessionName }: { sessionName: string }) => (
    <div data-testid={`session-terminal-${sessionName}`}>Terminal for {sessionName}</div>
  ),
}));

function renderAgentDetailPage(namespace: string, name: string, query = '') {
  return renderWithProviders(
    <>
      <Routes>
        <Route path="/agents/:namespace/:name" element={<ResourceDetailPage spec={agentsKind} />} />
      </Routes>
      <ToastContainer />
    </>,
    { initialEntries: [`/agents/${namespace}/${name}${query}`] }
  );
}

describe('AgentDetailPage', () => {
  it('renders agent name and namespace', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'opencode-agent' })).toBeInTheDocument();
    });
  });

  it('shows live status badge for agents', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Live')).toBeInTheDocument();
    });
  });

  it('shows agent profile when available', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText(/Full-stack development agent/)).toBeInTheDocument();
    });
  });

  it('shows workspace directory', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getAllByText('Workspace Directory')[0]).toBeInTheDocument();
      expect(screen.getByText('/workspace')).toBeInTheDocument();
    });
  });

  it('shows a Team panel for agents in a peer group', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'server-agent' })).toBeInTheDocument();
    });

    // The panel header
    await waitFor(() => {
      expect(screen.getAllByText('Team').length).toBeGreaterThan(0);
    });

    // "View Team" links to the team detail page
    expect(
      screen.getByText('View Team').closest('a')
    ).toHaveAttribute('href', '/teams/test/dev-team');

    // The other members are listed and link to their agent pages
    expect(screen.getByText('pod-agent').closest('a')).toHaveAttribute(
      'href',
      '/agents/test/pod-agent'
    );
    expect(screen.getByText('suspended-agent').closest('a')).toHaveAttribute(
      'href',
      '/agents/test/suspended-agent'
    );
  });

  it('does not show a Team panel for agents without a peer group', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'opencode-agent' })).toBeInTheDocument();
    });

    expect(screen.queryByText('View Team')).not.toBeInTheDocument();
  });

  it('shows max concurrent jobs', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Maximum Concurrent Jobs')).toBeInTheDocument();
      expect(screen.getByText('5')).toBeInTheDocument();
    });
  });

  it('shows labels section', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Labels')).toBeInTheDocument();
      expect(screen.getByText('platform')).toBeInTheDocument();
      expect(screen.getByText('core')).toBeInTheDocument();
    });
  });

  it('shows credentials section', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Credentials (2)')).toBeInTheDocument();
      expect(screen.getByText('github-token')).toBeInTheDocument();
      expect(screen.getByText(/github-creds/)).toBeInTheDocument();
    });
  });

  it('shows one Runtime section with the server status', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Runtime' })).toBeInTheDocument();
      expect(screen.queryByText('Server Status')).not.toBeInTheDocument();
      expect(screen.queryByText('Runtime State')).not.toBeInTheDocument();
      expect(screen.getByText('opencode-agent-server')).toBeInTheDocument();
      expect(screen.getByText('http://opencode-agent.default.svc.cluster.local:4096')).toBeInTheDocument();
    });
  });

  it('shows conditions for agents with conditions', async () => {
    renderAgentDetailPage('test', 'server-agent');

    const condBtn = await screen.findByRole('button', { name: /Conditions/i });
    if (condBtn.getAttribute('aria-expanded') === 'false') {
      fireEvent.click(condBtn);
    }
    expect(screen.getByText('Server Ready')).toBeInTheDocument();
    expect(screen.getByText('Server Healthy')).toBeInTheDocument();
  });

  it('describes instructions and mount visibility conditions in plain words', async () => {
    renderAgentDetailPage('test', 'server-agent');

    const condBtn = await screen.findByRole('button', { name: /Conditions/i });
    if (condBtn.getAttribute('aria-expanded') === 'false') {
      fireEvent.click(condBtn);
    }
    const instrRow = screen.getByRole('button', { name: /Instructions loaded/i });
    fireEvent.click(instrRow);
    const mountsRow = screen.getByRole('button', { name: /Mounts visible/i });
    fireEvent.click(mountsRow);

    expect(screen.getByText(/Worker loaded global instructions from \/etc\/kubeadp-agent\/instructions\/global\.md/)).toBeInTheDocument();
    expect(screen.getByText(/Invisible/)).toBeInTheDocument();
    expect(screen.getByText(/spec\.grants\.roPaths of the Job, Session or Project/)).toBeInTheDocument();
  });

  it('shows "New Job" button', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByRole('link', { name: 'New Job' })).toHaveAttribute(
        'href',
        '/jobs/create?agent=default/opencode-agent'
      );
    });
  });

  it('opens the read-only Raw view from the header', async () => {
    const user = userEvent.setup();
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'opencode-agent' })).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Raw' }));

    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeInTheDocument();
    });
    expect(screen.queryByRole('button', { name: /YAML/i })).not.toBeInTheDocument();
  });

  it('shows breadcrumbs', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      const breadcrumb = screen.getByLabelText('Breadcrumb');
      expect(breadcrumb.textContent).toContain('Agents');
      expect(breadcrumb.textContent).not.toContain('default');
      expect(screen.getByTestId('fact-namespace')).toHaveTextContent('Namespacedefault');
      expect(breadcrumb.textContent).toContain('opencode-agent');
    });
  });

  it('shows plugins section when agent has plugins', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Plugins (2)')).toBeInTheDocument();
      expect(screen.getByText('@kubeadp/opencode-slack-plugin')).toBeInTheDocument();
      expect(screen.getByText('opencode-plugin-otel')).toBeInTheDocument();
    });

    // Check target badges are rendered
    const serverBadges = screen.getAllByText('server');
    expect(serverBadges.length).toBeGreaterThanOrEqual(2);
  });

  it('shows opencode config section when agent has config', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('OpenCode Config')).toBeInTheDocument();
      expect(screen.getByText(/anthropic\/claude-sonnet/)).toBeInTheDocument();
    });
  });

  it('shows error state for nonexistent agent', async () => {
    renderAgentDetailPage('default', 'nonexistent-agent');

    await waitFor(() => {
      expect(screen.getByText(/not found/i)).toBeInTheDocument();
    });
  });

  it('shows live component status for an orchestrator with populated status', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');

    await waitFor(() => {
      expect(screen.getByText('Session Hosting')).toBeInTheDocument();
    });

    expect(screen.getByText('Deployment Ready: Yes')).toBeInTheDocument();
    expect(screen.getByText('Synchronization Sidecar Ready: Yes')).toBeInTheDocument();
    expect(screen.getByText('Services: orchestrator-agent')).toBeInTheDocument();
  });

  it('shows unknown values for live component status when orchestrator status is absent', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await waitFor(() => {
      expect(screen.getByText('Session Hosting')).toBeInTheDocument();
    });

    expect(screen.getByText('Deployment Ready: unknown')).toBeInTheDocument();
    expect(screen.getByText('Synchronization Sidecar Ready: unknown')).toBeInTheDocument();
    expect(screen.getByText('Services: unknown')).toBeInTheDocument();
  });

  it('shows persistent volumes with sizes for agents with persistence configured', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Storage' })).toBeInTheDocument();
    });

    expect(screen.getAllByText('Sessions').length).toBeGreaterThan(0);
    expect(screen.getByText(/PVC server-agent-server-sessions/)).toBeInTheDocument();
    expect(screen.getByText('2Gi')).toBeInTheDocument();
    expect(screen.getByText('Workspace')).toBeInTheDocument();
    expect(screen.getByText(/PVC server-agent-server-workspace/)).toBeInTheDocument();
    expect(screen.getByText('20Gi')).toBeInTheDocument();
    expect(screen.getByText(/storage class standard/)).toBeInTheDocument();
    expect(screen.queryByText(/Ephemeral storage:/)).not.toBeInTheDocument();
  });

  it('shows default persistent PVCs when persistence overrides are not configured', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Storage' })).toBeInTheDocument();
    });

    expect(screen.getByText(/opencode-agent-server-sessions/)).toBeInTheDocument();
    expect(screen.getByText('1Gi')).toBeInTheDocument();
    expect(screen.getByText(/opencode-agent-server-workspace/)).toBeInTheDocument();
    expect(screen.getByText('10Gi')).toBeInTheDocument();
  });

  it('shows used and requested storage for each volume when the worker reports it', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Storage' })).toBeInTheDocument();
    });

    // Each volume shows a "Used" size and a "Requested" size when the worker reports them.
    // Sessions volume: 1.0 GiB used of 2.0 GiB requested.
    expect(screen.getByText(/1\.0 GiB 2\.0 GiB/)).toBeInTheDocument();
    // Workspace volume: 3.0 GiB used of 20.0 GiB requested.
    expect(screen.getByText(/3\.0 GiB 20\.0 GiB/)).toBeInTheDocument();
  });

  it('shows wanted and actual claim size when they differ', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/agents/:name', ({ params }) =>
        HttpResponse.json({
          name: params.name,
          namespace: params.namespace,
          persistence: {
            sessions: { size: '5Gi', storageClassName: 'local-path' },
            workspace: { size: '10Gi', storageClassName: 'standard' },
          },
          workerStatus: {
            storage: {
              sessions: { usedBytes: 512 * 1024 * 1024, requestedBytes: 1024 * 1024 * 1024 },
              workspace: { usedBytes: 2 * 1024 * 1024 * 1024, requestedBytes: 10 * 1024 * 1024 * 1024 },
            },
          },
        }),
      ),
    );

    renderAgentDetailPage('test', 'mismatch-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Storage' })).toBeInTheDocument();
    });

    expect(screen.getByText('1.0 GiB (wanted 5Gi)')).toBeInTheDocument();
    expect(screen.getByText('Claim', { exact: false })).toBeInTheDocument();
    expect(screen.getByText('10Gi')).toBeInTheDocument();
  });
});

describe('AgentDetailPage — session sections (orchestrator)', () => {
  const clickSessionsTab = async () => {
    const user = userEvent.setup();
    const tab = await screen.findByRole('button', { name: /^Sessions$/ });
    await user.click(tab);
  };

  const drawer = () => screen.getByTestId('session-drawer');

  it('lists each session as a collapsed section with name and state', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    // A session shows its display name, or its object name without one.
    await screen.findByText('Release retro');
    expect(screen.queryByText('(sess-1)')).not.toBeInTheDocument();
    expect(screen.getByText('sess-2')).toBeInTheDocument();
    expect(screen.getByText('Running')).toBeInTheDocument();
    expect(screen.getByText('Stopped')).toBeInTheDocument();
    // Collapsed by default: the inline terminal is not mounted.
    expect(screen.queryByTestId('session-terminal-sess-1')).not.toBeInTheDocument();
  });

  it('opens the session section with the terminal when its header is clicked', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    const sess1Header = await screen.findByRole('button', { name: /^Running session sess-1/ });
    await userEvent.click(sess1Header);

    expect(screen.getByTestId('session-terminal-sess-1')).toBeInTheDocument();
    expect(sess1Header).toHaveAttribute('aria-expanded', 'true');
  });

  it('keeps only one section open at a time', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    const sess1Header = await screen.findByRole('button', { name: /^Running session sess-1/ });
    const sess2Header = screen.getByRole('button', { name: /^Stopped session sess-2/ });

    await userEvent.click(sess1Header);
    expect(screen.getByTestId('session-terminal-sess-1')).toBeInTheDocument();

    await userEvent.click(sess2Header);
    expect(screen.getByTestId('session-terminal-sess-2')).toBeInTheDocument();
    expect(screen.queryByTestId('session-terminal-sess-1')).not.toBeInTheDocument();
    expect(sess1Header).toHaveAttribute('aria-expanded', 'false');
  });

  it('collapses the section (and disconnects the terminal) when closed again', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    const sess1Header = await screen.findByRole('button', { name: /^Running session sess-1/ });
    await userEvent.click(sess1Header);
    expect(screen.getByTestId('session-terminal-sess-1')).toBeInTheDocument();

    await userEvent.click(sess1Header);
    expect(screen.queryByTestId('session-terminal-sess-1')).not.toBeInTheDocument();
    expect(sess1Header).toHaveAttribute('aria-expanded', 'false');
  });

  it('shows the log view for an opened session', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    await userEvent.click(await screen.findByRole('button', { name: /^Running session sess-1/ }));
    await userEvent.click(within(drawer()).getByRole('button', { name: 'Log' }));

    // The session log shows readable event rows (verb + message), not raw JSON.
    expect(await screen.findAllByText(/STARTED/)).not.toHaveLength(0);
    expect(await screen.findByText(/Session sess-1 started/)).toBeInTheDocument();
    expect(await screen.findByText(/SIGNED IN\s+sign-in restored/)).toBeInTheDocument();
    expect(await screen.findByText(/Turn 1 finished on sess-1/)).toBeInTheDocument();
  });

  it('hides the Message option for an orchestrator session', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    await userEvent.click(await screen.findByRole('button', { name: /^Running session sess-1/ }));
    expect(within(drawer()).queryByRole('button', { name: 'Message' })).not.toBeInTheDocument();
  });

  it('shows the config view of an opened session', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    await userEvent.click(await screen.findByRole('button', { name: /^Running session sess-1/ }));
    await userEvent.click(within(drawer()).getByRole('button', { name: 'Config' }));

    expect(screen.getByText('Configuration Fingerprint')).toBeInTheDocument();
    expect(screen.getByText('cfg-1')).toBeInTheDocument();
  });

  it('deletes a session from its section', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    await userEvent.click(await screen.findByRole('button', { name: /^Running session sess-1/ }));
    await userEvent.click(screen.getByRole('button', { name: 'Delete session sess-1' }));

    const dialog = screen.getByRole('heading', { name: 'Delete Session' }).closest('dialog') as HTMLElement;
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));

    await screen.findByText(/Session "Release retro" deleted/);
    // The open section collapsed, disconnecting its terminal.
    expect(screen.queryByTestId('session-terminal-sess-1')).not.toBeInTheDocument();
  });

  it('opens the create form from the header "New Session" button', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    await userEvent.click(screen.getByRole('button', { name: 'New Session' }));
    await screen.findByRole('heading', { name: 'New Session' });
    // The display name is required; the object name stays optional.
    expect(screen.getByLabelText(/Display Name/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Set Name' })).toBeInTheDocument();
  });

  it('creates a session from the inline form', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    await userEvent.click(screen.getByRole('button', { name: 'New Session' }));
    const displayInput = await screen.findByRole('textbox', { name: /Display Name/ });
    await userEvent.type(displayInput, 'Third session');
    await userEvent.click(screen.getByRole('button', { name: 'Set Name' }));
    const nameInput = screen.getByRole('textbox', { name: /^Name/ });
    await userEvent.type(nameInput, 'sess-3');
    await waitFor(() => expect(document.getElementById('session-model')).toBeEnabled());
    await userEvent.click(document.getElementById('session-model')!);
    await userEvent.click(await screen.findByRole('option', { name: /claude-sonnet/ }));
    await userEvent.click(screen.getByRole('button', { name: 'Create' }));

    await screen.findByText(/Session "sess-3" created/);
  });

  it('starts a stopped session from its section actions', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent');
    await clickSessionsTab();

    const sess2Header = await screen.findByRole('button', { name: /^Stopped session sess-2/ });
    await userEvent.click(screen.getByRole('button', { name: 'Start session sess-2' }));
    expect(sess2Header).toBeInTheDocument();
    await screen.findByText(/Session started/);
  });

  it('expands the session named in the URL', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent', '?session=sess-1');

    // The Sessions tab is activated and the named section is expanded.
    const sess1Header = await screen.findByRole('button', { name: /^Running session sess-1/ });
    await waitFor(() => expect(sess1Header).toHaveAttribute('aria-expanded', 'true'));
    expect(screen.getByTestId('session-terminal-sess-1')).toBeInTheDocument();
    // A reload of the page keeps the session.
    expect(window.location.search + window.location.hash).toBe('?session=sess-1#sessions');
  });

  it('auto-opens the new session form for ?create=1', async () => {
    renderAgentDetailPage('default', 'orchestrator-agent', '?create=1');

    // ?create=1 activates the Sessions tab and opens the "new session" form
    // without any further interaction.
    expect(await screen.findByRole('heading', { name: 'New Session' })).toBeInTheDocument();
  });

  it('does not show the sessions tab for non-orchestrator agents', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await screen.findByRole('heading', { name: 'opencode-agent' });
    expect(screen.queryByRole('button', { name: /Sessions/i })).not.toBeInTheDocument();
  });

  it('says when the sandbox of the agent cannot start', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/agents/:name', ({ params }) =>
        HttpResponse.json({
          name: params.name,
          namespace: params.namespace,
          conditions: [
            { type: 'SandboxReady', status: 'False', reason: 'ProbeFailed', message: 'The sandbox cannot start on this node' },
          ],
        }),
      ),
    );
    renderAgentDetailPage('default', 'opencode-agent');
    expect(await screen.findByTestId('agent-blocking-conditions')).toHaveTextContent('The sandbox cannot start on this node');
  });

  it('shows recorded out-of-memory kills on the agent', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/agents/:name', ({ params }) =>
        HttpResponse.json({
          name: params.name,
          namespace: params.namespace,
          hosts: ['jobs'],
          workerStatus: {
            oomKillCount: 2,
            lastOOMKillAt: '2026-12-23T10:00:00Z',
          },
        }),
      ),
    );
    renderAgentDetailPage('default', 'opencode-agent');

    expect(await screen.findByRole('heading', { name: 'Memory' })).toBeInTheDocument();
    expect(screen.getByText(/OOM Kills/)).toBeInTheDocument();
    expect(screen.getByText(/OOM Kills/).closest('p')).toHaveTextContent('OOM Kills 2');
  });

  it('shows no memory section when no out-of-memory kill was recorded', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await screen.findByRole('heading', { name: 'Storage' });
    expect(screen.queryByRole('heading', { name: 'Memory' })).not.toBeInTheDocument();
  });

  it('shows a waiting update and applies it only after a confirmation', async () => {
    let forced = 0;
    server.use(
      http.get('/api/v1/namespaces/:namespace/agents/:name', ({ params }) =>
        HttpResponse.json({
          name: params.name,
          namespace: params.namespace,
          conditions: [
            {
              type: 'UpdatePending',
              status: 'True',
              reason: 'JobsRunning',
              message: 'An update waits for running jobs (2) to finish, at most 1h0m0s',
            },
          ],
        }),
      ),
      http.post('/api/v1/namespaces/:namespace/agents/:name/update-now', () => {
        forced += 1;
        return HttpResponse.json({});
      }),
    );
    renderAgentDetailPage('default', 'opencode-agent');

    const notice = await screen.findByTestId('agent-update-pending');
    expect(notice).toHaveTextContent('An update waits for running jobs (2)');
    fireEvent.click(within(notice).getByRole('button', { name: 'Update Now' }));
    expect(forced).toBe(0);
    expect(screen.getByText(/Running jobs are interrupted and resumed afterwards/)).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole('button', { name: 'Update Now' }).slice(-1)[0]);
    await waitFor(() => expect(forced).toBe(1));
  });
});
