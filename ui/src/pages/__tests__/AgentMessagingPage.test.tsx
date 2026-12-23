import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import AgentMessagingPage from '../AgentMessagingPage';
import { a2aApi } from '../../api/client';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import { ToastProvider } from '../../contexts/ToastContext';
import { mockA2AAuditRows, mockA2ADirectory, mockA2APolicies } from '../../mocks/data';

vi.mock('../../contexts/NamespaceContext', async (original) => ({
  ...(await original<object>()),
  useNamespace: () => ({ namespace: 'default', isAllNamespaces: false, setNamespace: vi.fn() }),
}));

function show(path = '/messaging') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <NamespaceProvider>
          <ToastProvider>
            <AgentMessagingPage />
          </ToastProvider>
        </NamespaceProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

const lineage = (n: number) => ({
  name: `lineage-${n}`,
  namespace: 'default',
  labels: { 'kubeadp.io/managed': 'true', 'kubeadp.io/a2a-lineage': `uid-${n}` },
  spec: { rules: [{ name: 'lineage', effect: 'Allow' as const, from: { labels: { l: `${n}` } }, to: { labels: { l: `${n}` } } }] },
  ready: true,
  ownerKind: 'Job',
  ownerName: `job-${n}`,
});

describe('AgentMessagingPage', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(a2aApi, 'getDirectory').mockResolvedValue({
      entries: mockA2ADirectory as never,
      total: mockA2ADirectory.length,
    });
    vi.spyOn(a2aApi, 'listPolicies').mockResolvedValue({ items: mockA2APolicies as never, total: 3 });
  });

  it('lists agents by team with their sessions and whom they may message', async () => {
    show();
    const row = (await screen.findByRole('link', { name: 'orchestrator-agent' })).closest('li')!;
    expect(within(row).getByText('OpenCode')).toBeInTheDocument();
    expect(within(row).getByText(/May message everyone in its team/)).toBeInTheDocument();
    expect(within(row).getByRole('link', { name: 'session-release-review' })).toHaveAttribute(
      'href',
      '/sessions/default/session-release-review'
    );
    expect(screen.getAllByTestId('talk-group').length).toBe(2);
  });

  it('separates own rules from automatic ones and folds the rules of jobs', async () => {
    vi.spyOn(a2aApi, 'listPolicies').mockResolvedValue({
      items: [...mockA2APolicies, ...Array.from({ length: 60 }, (_, n) => lineage(n))] as never,
      total: 63,
    });
    show('/messaging?tab=rules');
    const own = await screen.findByRole('region', { name: 'Your Rules' });
    expect(within(own).getAllByTestId('rule-line')).toHaveLength(2);
    expect(within(own).getByText(/Not in effect/)).toBeInTheDocument();
    const automatic = screen.getByRole('region', { name: 'Automatic Rules' });
    expect(within(automatic).getByText('Created for the team platform.')).toBeInTheDocument();
    expect(within(automatic).queryByRole('button', { name: /Delete rule/ })).toBeNull();
    expect(within(automatic).getByText(/Rules for Jobs and Their Starters \(60\)/)).toBeInTheDocument();
  });

  it('asks before a rule is deleted', async () => {
    const remove = vi.spyOn(a2aApi, 'deletePolicy').mockResolvedValue();
    show('/messaging?tab=rules');
    fireEvent.click(await screen.findByRole('button', { name: 'Delete rule orchestrator-jobs' }));
    expect(remove).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(remove).toHaveBeenCalledWith('default', 'allow-orchestrator-control'));
  });

  it('saves an edited rule with every field it had', async () => {
    const update = vi.spyOn(a2aApi, 'updatePolicy').mockResolvedValue({} as never);
    show('/messaging?tab=rules');
    fireEvent.click(await screen.findByRole('button', { name: 'Edit rule orchestrator-jobs' }));
    const dialog = screen.getByRole('dialog', { name: 'Edit Rule' });
    fireEvent.click(within(dialog).getByLabelText('Send Messages'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save Rule' }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    const before = mockA2APolicies[1];
    expect(update.mock.calls[0]).toEqual([
      'default',
      before.name,
      {
        labels: before.labels,
        spec: { rules: [{ ...before.spec.rules[0], actions: ['send', 'interrupt', 'jobs:start', 'jobs:control'] }] },
      },
    ]);
  });

  it('shows newest messages first with their result', async () => {
    vi.spyOn(a2aApi, 'getAudit').mockResolvedValue({
      rows: mockA2AAuditRows as never,
      total: 3,
      truncated: false,
      enabled: true,
    });
    show('/messaging?tab=activity');
    const rows = within(await screen.findByTestId('activity-list')).getAllByRole('listitem');
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringContaining('No rule allows it, or a rule refuses it'),
      expect.stringContaining('Waiting'),
      expect.stringContaining('session-release-reviewtomigrate-databaseDelivered'),
    ]);
  });

  it.each([
    [false, 'Recording Is Off'],
    [true, 'No Messages Yet'],
  ])('tells recording %s apart', async (enabled, title) => {
    vi.spyOn(a2aApi, 'getAudit').mockResolvedValue({ rows: [], total: 0, truncated: false, enabled });
    show('/messaging?tab=activity');
    expect(await screen.findByText(title)).toBeInTheDocument();
  });

  it('shows why the server refuses the page', async () => {
    vi.spyOn(a2aApi, 'getDirectory').mockRejectedValue(new Error('missing permission list on agents'));
    show();
    expect(await screen.findByText(/missing permission list on agents/)).toBeInTheDocument();
  });
});
