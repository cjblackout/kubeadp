import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import api, { type Agent, type AgentSession, type Job } from '../../api/client';
import LogsPage from '../LogsPage';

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

const workerPodLines = [
  JSON.stringify({ time: '2026-12-20T09:00:01Z', level: 'info', component: 'worker', job: 'j-42', message: 'Job submitted to worker' }),
  JSON.stringify({ time: '2026-12-20T09:00:02Z', level: 'error', component: 'worker', job: 'j-42', message: 'Model provider failed' }),
  JSON.stringify({ time: '2026-12-20T09:00:03Z', level: 'info', component: 'supervisor', session: 'sess-1', message: 'Session thread for sess-1 started' }),
];

function spyAgentFixtures() {
  vi.spyOn(api, 'listAgents').mockResolvedValue({
    agents: [
      { name: 'worker-agent', namespace: 'default' } as unknown as Agent,
      { name: 'dead-agent', namespace: 'default' } as unknown as Agent,
    ],
    total: 2,
  });
  vi.spyOn(api, 'listJobs').mockResolvedValue({
    jobs: [{ name: 'job-1', namespace: 'default', phase: 'Running', jobId: 'j-42', createdAt: '2026-12-20T08:00:00Z' } as Job],
    total: 1,
  });
  vi.spyOn(api, 'listAgentSessions').mockResolvedValue({
    sessions: [{ name: 'sess-1', namespace: 'default', agentName: 'worker-agent', phase: 'Running' } as unknown as AgentSession],
    total: 1,
  });
  vi.spyOn(api, 'getAgentPods').mockImplementation((_ns: string, name: string) =>
    name === 'dead-agent'
      ? Promise.reject(new Error('agent offline'))
      : Promise.resolve({ pods: [{ name: 'worker-agent-0', phase: 'Running', containers: ['server'], ready: true, restarts: 0 }] }),
  );
  server.use(
    http.get('/api/v1/namespaces/:namespace/agents/:name/pods/:pod/logs', () => {
      const stream = new ReadableStream({
        start(controller) {
          const enc = new TextEncoder();
          for (const content of workerPodLines) {
            controller.enqueue(enc.encode(`data: ${JSON.stringify({ type: 'log', content })}\n\n`));
          }
          controller.close();
        },
      });
      return new HttpResponse(stream, { headers: { 'Content-Type': 'text/event-stream' } });
    }),
  );
}

async function openSourceMenu(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: /Source/ }));
}
async function pickSourceOption(user: ReturnType<typeof userEvent.setup>, label: string) {
  await user.click(await screen.findByRole('button', { name: label }));
}

describe('LogsPage', () => {
  beforeEach(() => {
    written.length = 0;
    navigateMock.mockClear();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    document.cookie.split(';').forEach((c) => {
      document.cookie = `${c.trim().split('=')[0]}=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/`;
    });
  });

  it('renders the heading, the filter bar and the streamed control-plane lines', async () => {
    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });

    await waitFor(() => expect(screen.getByRole('heading', { name: 'Logs' })).toBeInTheDocument());
    expect(screen.getByRole('button', { name: /Source/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Level/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Time Range/ })).toBeInTheDocument();
    expect(screen.getByLabelText('Object')).toBeInTheDocument();
    expect(screen.getByLabelText('Job')).toBeInTheDocument();
    expect(screen.getByLabelText('Session')).toBeInTheDocument();
    expect(screen.getByLabelText('Text')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Follow' })).toBeInTheDocument();

    await waitFor(() => expect(allWritten()).toContain('Reconciling agent'), { timeout: 4000 });
  });

  it('shows a not-permitted state when the caller cannot read the logs', async () => {
    server.use(http.get('/api/v1/system/logs', () => HttpResponse.json({ error: 'forbidden' }, { status: 403 })));
    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });
    await waitFor(() => expect(screen.getByText('Not Permitted')).toBeInTheDocument());
  });

  it('offers the previous container once a single restarted pod is selected', async () => {
    const user = userEvent.setup();
    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });
    await waitFor(() => expect(screen.getByRole('heading', { name: 'Logs' })).toBeInTheDocument());
    expect(screen.queryByLabelText('Previous Container')).not.toBeInTheDocument();

    await openSourceMenu(user);
    await pickSourceOption(user, 'Tracker · kubeadp-tracker-bridge-5a6b7c8d9-ghi56');
    await user.click(screen.getByRole('button', { name: 'Apply' }));
    await waitFor(() => expect(screen.getByLabelText('Previous Container')).toBeInTheDocument());
  });
});

describe('LogsPage agent sources', () => {
  beforeEach(() => {
    document.cookie = 'kubeadp_namespace=default;path=/';
  });

  it('shows agent lines and a warning for an unreachable agent', async () => {
    spyAgentFixtures();
    const user = userEvent.setup();

    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });
    await waitFor(() => expect(screen.getByRole('heading', { name: 'Logs' })).toBeInTheDocument());

    await openSourceMenu(user);
    await pickSourceOption(user, 'All Agents');
    await user.click(screen.getByRole('button', { name: 'Apply' }));
    written.length = 0;

    await waitFor(() => expect(allWritten()).toContain('Job submitted to worker'), { timeout: 4000 });
    expect(screen.getByText('Agent dead-agent is not reachable.')).toBeInTheDocument();
  });

  it('filters the loaded entries by minimum level', async () => {
    spyAgentFixtures();
    const user = userEvent.setup();

    renderWithProviders(<LogsPage />, { initialEntries: ['/logs'] });
    await waitFor(() => expect(screen.getByRole('heading', { name: 'Logs' })).toBeInTheDocument());

    await openSourceMenu(user);
    await pickSourceOption(user, 'worker-agent');
    await user.click(screen.getByRole('button', { name: 'Apply' }));
    written.length = 0;
    await waitFor(() => expect(allWritten()).toContain('Job submitted to worker'), { timeout: 4000 });

    written.length = 0;
    await user.click(screen.getByRole('button', { name: /Level/ }));
    await user.click(await screen.findByRole('option', { name: 'Error' }));
    await user.click(screen.getByRole('button', { name: 'Apply' }));

    await waitFor(() => expect(allWritten()).toContain('Model provider failed'));
    expect(allWritten()).not.toContain('Job submitted to worker');
  });
});
