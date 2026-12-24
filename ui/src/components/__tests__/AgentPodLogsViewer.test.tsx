import { describe, it, expect, vi } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import AgentPodLogsViewer from '../AgentPodLogsViewer';
import api from '../../api/client';

describe('AgentPodLogsViewer', () => {
  it('shows no pods state when agent has no pods', async () => {
    vi.spyOn(api, 'getAgentPods').mockResolvedValueOnce({ pods: [] });
    renderWithProviders(<AgentPodLogsViewer namespace="test" agentName="my-agent" />);
    await waitFor(() => {
      expect(screen.getByText('No pods found for this agent.')).toBeInTheDocument();
    });
  });

  it('shows pod pending state with phase and reason', async () => {
    vi.spyOn(api, 'getAgentPods').mockResolvedValueOnce({
      pods: [{ name: 'my-agent-0', phase: 'Pending', containers: ['server'], ready: false, restarts: 0, reason: 'Unschedulable' }],
    });
    renderWithProviders(<AgentPodLogsViewer namespace="test" agentName="my-agent" />);
    await waitFor(() => {
      expect(screen.getAllByText('Pod pending (Unschedulable)').length).toBeGreaterThan(0);
    });
  });

  it('renders the shared LogTable with filters for a ready pod', async () => {
    vi.spyOn(api, 'getAgentPods').mockResolvedValueOnce({
      pods: [{ name: 'my-agent-0', phase: 'Running', containers: ['server'], ready: true, restarts: 0 }],
    });
    renderWithProviders(<AgentPodLogsViewer namespace="test" agentName="my-agent" />);
    await waitFor(() => {
      expect(screen.getByTestId('agent-pod-logs-viewer')).toBeInTheDocument();
    });
    expect(screen.getByLabelText('Level')).toBeInTheDocument();
    expect(screen.getByLabelText('Component')).toBeInTheDocument();
    expect(screen.getByLabelText('Job or Session')).toBeInTheDocument();
    expect(screen.getByLabelText('Search messages')).toBeInTheDocument();
    expect(screen.getByLabelText('Follow')).toBeInTheDocument();
  });
});
