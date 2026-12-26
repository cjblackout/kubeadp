import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import AgentPodLogsViewer from '../AgentPodLogsViewer';
import api from '../../api/client';

const { written } = vi.hoisted(() => ({ written: [] as string[] }));
const allWritten = () => written.join('');

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    loadAddon = vi.fn();
    open = vi.fn();
    write = (s: string) => written.push(s);
    onScroll = () => ({ dispose: vi.fn() });
    registerLinkProvider = vi.fn(() => ({ dispose: vi.fn() }));
    refresh = vi.fn();
    reset = vi.fn();
    scrollToBottom = vi.fn();
    dispose = vi.fn();
    rows = 24;
    buffer = { active: { viewportY: 0, length: 1, baseY: 0, getLine: () => null } };
  },
}));
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit = vi.fn(); } }));
vi.mock('@xterm/addon-clipboard', () => ({ ClipboardAddon: class {} }));
vi.mock('@xterm/addon-search', () => ({
  SearchAddon: class { findNext = vi.fn(); findPrevious = vi.fn(); clearDecorations = vi.fn(); },
}));
vi.mock('@xterm/addon-webgl', () => ({ WebglAddon: class {} }));

const { navigateMock } = vi.hoisted(() => ({ navigateMock: vi.fn() }));
vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  return { ...actual, useNavigate: () => navigateMock };
});

const podLines = [
  JSON.stringify({ time: '2026-12-20T09:00:01Z', level: 'info', component: 'worker', job: 'j-42', message: 'job started' }),
  JSON.stringify({ time: '2026-12-20T09:00:02Z', level: 'error', component: 'git', message: 'fetch failed' }),
];

function mockAgentPodLogs() {
  vi.spyOn(api, 'listJobs').mockResolvedValue({
    jobs: [{ name: 'job-1', namespace: 'test', phase: 'Running', jobId: 'j-42' } as never],
    total: 1,
  });
  vi.spyOn(api, 'listAgentSessions').mockResolvedValue({ sessions: [], total: 0 });
  vi.spyOn(api, 'getAgentPods').mockResolvedValue({
    pods: [{ name: 'my-agent-0', phase: 'Running', containers: ['kubeadp-agent'], ready: true, restarts: 0 }],
  });
  server.use(
    http.get('/api/v1/namespaces/test/agents/my-agent/pods/my-agent-0/logs', () => {
      const stream = new ReadableStream({
        start(controller) {
          const enc = new TextEncoder();
          for (const content of podLines) {
            controller.enqueue(enc.encode(`data: ${JSON.stringify({ type: 'log', content })}\n\n`));
          }
          controller.close();
        },
      });
      return new HttpResponse(stream, { headers: { 'Content-Type': 'text/event-stream' } });
    }),
  );
}

describe('AgentPodLogsViewer', () => {
  beforeEach(() => {
    written.length = 0;
    navigateMock.mockClear();
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('shows a warning when the agent has no pods', async () => {
    vi.spyOn(api, 'listJobs').mockResolvedValue({ jobs: [], total: 0 });
    vi.spyOn(api, 'listAgentSessions').mockResolvedValue({ sessions: [], total: 0 });
    vi.spyOn(api, 'getAgentPods').mockResolvedValue({ pods: [] });
    renderWithProviders(<AgentPodLogsViewer namespace="test" agentName="my-agent" />);
    await waitFor(() => expect(screen.getByText('Agent my-agent is not reachable.')).toBeInTheDocument());
  });

  it('renders the shared filter bar and streams the agent lines', async () => {
    mockAgentPodLogs();
    renderWithProviders(<AgentPodLogsViewer namespace="test" agentName="my-agent" />);

    expect(screen.getByRole('button', { name: /Source/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Follow' })).toBeInTheDocument();
    await waitFor(() => expect(allWritten()).toContain('job started'), { timeout: 4000 });
    expect(allWritten()).toContain('fetch failed');
  });
});
