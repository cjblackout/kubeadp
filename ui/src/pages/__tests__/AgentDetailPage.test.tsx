import { describe, it, expect, vi } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import AgentDetailPage from '../AgentDetailPage';
import { Route, Routes } from 'react-router-dom';

vi.mock('../../components/YamlViewer', () => ({
  default: () => <div data-testid="yaml-viewer">YamlViewer</div>,
}));

vi.mock('../../components/TerminalPanel', () => ({
  default: () => <div data-testid="terminal-panel">TerminalPanel</div>,
}));

function renderAgentDetailPage(namespace: string, name: string) {
  return renderWithProviders(
    <Routes>
      <Route path="/agents/:namespace/:name" element={<AgentDetailPage />} />
    </Routes>,
    { initialEntries: [`/agents/${namespace}/${name}`] }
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

  it('shows executor and agent images', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Executor Image')).toBeInTheDocument();
      expect(screen.getByText('ghcr.io/cjblackout/kubeadp-devbox:latest')).toBeInTheDocument();
    });

    expect(screen.getByText('KubeADP / Worker Image')).toBeInTheDocument();
    expect(screen.getByText('ghcr.io/cjblackout/kubeadp-agent:2026.11.64')).toBeInTheDocument();
  });

  it('shows workspace directory', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Workspace Directory')).toBeInTheDocument();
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

    // "View team" links to the team detail page
    expect(
      screen.getByText('View team').closest('a')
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

    expect(screen.queryByText('View team')).not.toBeInTheDocument();
  });

  it('shows max concurrent jobs', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Max Concurrent Jobs')).toBeInTheDocument();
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

  it('shows contexts section', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Contexts (3)')).toBeInTheDocument();
      expect(screen.getByText('coding-standards')).toBeInTheDocument();
      expect(screen.getByText('source')).toBeInTheDocument();
    });
  });

  it('shows server status for all agents', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByText('Server Status')).toBeInTheDocument();
      expect(screen.getByText('opencode-agent-server')).toBeInTheDocument();
      expect(screen.getByText('http://opencode-agent.default.svc.cluster.local:4096')).toBeInTheDocument();
    });
  });

  it('shows conditions for agents with conditions', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await waitFor(() => {
      expect(screen.getByText('Conditions')).toBeInTheDocument();
      expect(screen.getByText('ServerReady')).toBeInTheDocument();
      expect(screen.getByText('ServerHealthy')).toBeInTheDocument();
    });
  });

  it('describes instructions and mount visibility conditions in plain words', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await waitFor(() => {
      expect(screen.getByText('Global instructions: loaded')).toBeInTheDocument();
    });

    expect(screen.getByText(/Worker loaded global instructions from \/etc\/kubeadp-agent\/instructions\/global\.md/)).toBeInTheDocument();
    expect(screen.getByText('Mounted files or env vars hidden from jobs')).toBeInTheDocument();
    expect(screen.getByText(/worker\.sandbox\.roPaths/)).toBeInTheDocument();
  });

  it('shows "Create Job" button', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      const link = screen.getByText('Create Job');
      expect(link.closest('a')).toHaveAttribute(
        'href',
        '/jobs/create?agent=default/opencode-agent'
      );
    });
  });

  it('renders YamlViewer', async () => {
    const user = userEvent.setup();
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'opencode-agent' })).toBeInTheDocument();
    });

    // Click the YAML tab
    await user.click(screen.getByRole('button', { name: /YAML/i }));

    await waitFor(() => {
      expect(screen.getByTestId('yaml-viewer')).toBeInTheDocument();
    });
  });

  it('shows breadcrumbs', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      const breadcrumb = screen.getByLabelText('Breadcrumb');
      expect(breadcrumb.textContent).toContain('Agents');
      expect(breadcrumb.textContent).toContain('default');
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
      expect(screen.getByText('Orchestrator Configuration & Status')).toBeInTheDocument();
    });

    expect(screen.getByText('Deployment Ready: Yes')).toBeInTheDocument();
    expect(screen.getByText('Repo-Sync Sidecar Ready: Yes')).toBeInTheDocument();
    expect(screen.getByText('Services: orchestrator-agent')).toBeInTheDocument();
    expect(screen.getByText('PVCs: orchestrator-agent-server-sessions')).toBeInTheDocument();
  });

  it('shows unknown values for live component status when orchestrator status is absent', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await waitFor(() => {
      expect(screen.getByText('Orchestrator Configuration & Status')).toBeInTheDocument();
    });

    expect(screen.getByText('Deployment Ready: unknown')).toBeInTheDocument();
    expect(screen.getByText('Repo-Sync Sidecar Ready: unknown')).toBeInTheDocument();
    expect(screen.getByText('Services: unknown')).toBeInTheDocument();
    expect(screen.getByText('PVCs: unknown')).toBeInTheDocument();
  });

  it('shows persistent volumes with sizes for agents with persistence configured', async () => {
    renderAgentDetailPage('test', 'server-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Storage' })).toBeInTheDocument();
    });

    expect(screen.getByText('Sessions (persistent)')).toBeInTheDocument();
    expect(screen.getByText(/PVC server-agent-server-sessions/)).toBeInTheDocument();
    expect(screen.getByText('2Gi')).toBeInTheDocument();
    expect(screen.getByText('Workspace (persistent)')).toBeInTheDocument();
    expect(screen.getByText(/PVC server-agent-server-workspace/)).toBeInTheDocument();
    expect(screen.getByText('20Gi')).toBeInTheDocument();
    expect(screen.getByText(/storageClass standard/)).toBeInTheDocument();
    expect(screen.queryByText(/Ephemeral storage:/)).not.toBeInTheDocument();
  });

  it('states clearly that storage is ephemeral when persistence is not configured', async () => {
    renderAgentDetailPage('default', 'opencode-agent');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Storage' })).toBeInTheDocument();
    });

    expect(screen.getByText(/Ephemeral storage:/)).toBeInTheDocument();
    expect(screen.getByText(/lost when the server Pod restarts/)).toBeInTheDocument();
  });
});
