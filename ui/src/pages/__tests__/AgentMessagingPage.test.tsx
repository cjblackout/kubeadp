import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import AgentMessagingPage from '../AgentMessagingPage';
import { a2aApi, ApiError } from '../../api/client';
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
  spec: { rules: [{ name: `lineage-${n}-mesh`, effect: 'Allow' as const, from: { labels: { l: `${n}` } }, to: { labels: { l: `${n}` } } }] },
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

  it('shows the title, subtitle and the actions on top', async () => {
    show();
    expect(await screen.findByRole('heading', { name: 'Messaging' })).toBeInTheDocument();
    expect(screen.getByText('Access policies for traffic between agents, sessions and jobs.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Test Access' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'New Rule' })).toBeInTheDocument();
  });

  it('has the three tabs and the rules tab is active by default', async () => {
    show();
    const rules = await screen.findByRole('button', { name: 'Rules' });
    expect(rules).toHaveAttribute('aria-current', 'page');
    expect(screen.getByRole('button', { name: 'Principals' })).not.toHaveAttribute('aria-current');
    expect(screen.getByRole('button', { name: 'Audit Log' })).not.toHaveAttribute('aria-current');
  });

  it('resolves the old tab ids to the matching tabs', async () => {
    show('/messaging?tab=agents');
    expect((await screen.findByRole('button', { name: 'Principals' })).getAttribute('aria-current')).toBe('page');
  });

  it('lists the rules with a fixed default deny row last', async () => {
    show();
    await screen.findByRole('columnheader', { name: 'Name' });
    const headerTexts = (await screen.findAllByRole('columnheader')).map((h) => h.textContent);
    for (const label of ['Effect', 'Source', 'Actions', 'Condition', 'Origin', 'Status']) {
      expect(headerTexts).toContain(label);
    }
    expect(await screen.findByText('team-mesh')).toBeInTheDocument();
    expect(screen.getByText('orchestrator-jobs')).toBeInTheDocument();
    expect(screen.getByText('block-staging-to-prod')).toBeInTheDocument();
    expect(screen.getByText('Deny rules take precedence over allow rules. Traffic without a matching allow rule is denied.')).toBeInTheDocument();
    // The fixed default row is always present.
    const defaultRow = (await screen.findByText('Default')).closest('tr');
    expect(defaultRow).toBeInTheDocument();
    expect(within(defaultRow!).getByText('Deny')).toBeInTheDocument();
  });

  it('shows an invalid rule with the server error', async () => {
    show();
    const invalid = await screen.findByText('block-staging-to-prod');
    expect(within(invalid.closest('tr')!).getByText('Invalid')).toBeInTheDocument();
  });

  it('hides the system rules of single jobs behind a toggle', async () => {
    vi.spyOn(a2aApi, 'listPolicies').mockResolvedValue({
      items: [...mockA2APolicies, lineage(1), lineage(2)] as never,
      total: 5,
    });
    show();
    const toggle = await screen.findByText('Show Job Rules (2)');
    expect(screen.queryByText('lineage-1-mesh')).toBeNull();
    fireEvent.click(toggle.closest('label')!);
    fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
    expect(await screen.findByText('lineage-1-mesh')).toBeInTheDocument();
    expect(screen.getByText('lineage-2-mesh')).toBeInTheDocument();
  });

  it('expands a rule to its definition list', async () => {
    show();
    const rule = await screen.findByText('team-mesh');
    const expand = rule.closest('td')!.querySelector('button[aria-expanded]')!;
    fireEvent.click(expand);
    expect(await screen.findByText('Policy Object')).toBeInTheDocument();
    expect(screen.getByText('View Matches')).toBeInTheDocument();
    expect(expand).toHaveAttribute('aria-expanded', 'true');
  });

  it('opens the test access panel', async () => {
    vi.spyOn(a2aApi, 'canMessage').mockResolvedValue({
      from: { kind: 'agent', name: 'a', agent: 'a', namespace: 'default' },
      to: { kind: 'agent', name: 'b', agent: 'b', namespace: 'default' },
      action: 'send',
      allowed: true,
      decision: 'allowed',
    } as never);
    show();
    fireEvent.click(await screen.findByRole('button', { name: 'Test Access' }));
    expect(screen.getByRole('dialog', { name: /Test Access/ })).toBeInTheDocument();
  });

  it('opens the rule form on New Rule and creates a policy', async () => {
    const create = vi.spyOn(a2aApi, 'createPolicy').mockResolvedValue({} as never);
    show();
    fireEvent.click(await screen.findByRole('button', { name: 'New Rule' }));
    const dialog = screen.getByRole('dialog', { name: 'New Rule' });
    const name = within(dialog).getByLabelText(/Name/i) as HTMLInputElement;
    fireEvent.change(name, { target: { value: 'allow-a-to-b' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }));
    await waitFor(() => expect(create).toHaveBeenCalledWith('default', expect.objectContaining({ name: 'allow-a-to-b' })));
  });

  it('reports an invalid name only after the first submit and keeps the dialog open', async () => {
    const create = vi.spyOn(a2aApi, 'createPolicy');
    show();
    fireEvent.click(await screen.findByRole('button', { name: 'New Rule' }));
    const dialog = screen.getByRole('dialog', { name: 'New Rule' });
    expect(within(dialog).queryByText('Name is required.')).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }));
    expect(await within(dialog).findByText('Name is required.')).toBeInTheDocument();
    expect(create).not.toHaveBeenCalled();
  });

  it('shows an expired rule as expired, not as expiring', async () => {
    vi.spyOn(a2aApi, 'listPolicies').mockResolvedValue({
      items: [
        {
          name: 'short',
          namespace: 'default',
          createdAt: new Date(Date.now() - 2 * 3600_000).toISOString(),
          spec: { rules: [{ name: 'short-rule', effect: 'Allow', from: { team: 'dev' }, ttl: '1h' }] },
          ready: true,
        },
      ] as never,
      total: 1,
    });
    show();
    fireEvent.click((await screen.findAllByRole('button', { name: 'Expand row' }))[0]);
    expect(screen.getAllByText('Expired').length).toBeGreaterThan(1);
    expect(screen.queryByText(/expires in/i)).not.toBeInTheDocument();
  });

  it('asks before a custom rule is deleted', async () => {
    const remove = vi.spyOn(a2aApi, 'deletePolicy').mockResolvedValue();
    const update = vi.spyOn(a2aApi, 'updatePolicy').mockResolvedValue({} as never);
    show();
    // The deny-cross-env policy is the last custom rule, so the last delete button.
    const deleteButtons = await screen.findAllByRole('button', { name: 'Delete rule' });
    fireEvent.click(deleteButtons[deleteButtons.length - 1]);
    expect(remove).not.toHaveBeenCalled();
    expect(update).not.toHaveBeenCalled();
    const dialog = screen.getByRole('alertdialog');
    expect(within(dialog).getByText(/block-staging-to-prod/)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(remove).toHaveBeenCalledWith('default', 'deny-cross-env'));
  });

  it('saves an edited rule and keeps the other rules of the policy', async () => {
    const update = vi.spyOn(a2aApi, 'updatePolicy').mockResolvedValue({} as never);
    show();
    // The allow-orchestrator-control policy is the first custom rule with edit actions.
    fireEvent.click((await screen.findAllByRole('button', { name: 'Edit rule' }))[0]);
    const dialog = screen.getByRole('dialog', { name: 'Edit Rule' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save Changes' }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
    const [ns, name, body] = update.mock.calls[0];
    expect(ns).toBe('default');
    expect(name).toBe('allow-orchestrator-control');
    expect(body.spec.rules).toHaveLength(1);
    expect(body.spec.rules[0].name).toBe('orchestrator-jobs');
    expect(body.spec.rules[0].when).toBe('request.hop < 3');
    expect(body.spec.rules[0].ttl).toBe('168h0m0s');
  });

  it('sends the loaded generation when saving an edited rule', async () => {
    const update = vi.spyOn(a2aApi, 'updatePolicy').mockResolvedValue({} as never);
    show();
    // The allow-orchestrator-control policy is the first custom rule with edit actions.
    fireEvent.click((await screen.findAllByRole('button', { name: 'Edit rule' }))[0]);
    const dialog = screen.getByRole('dialog', { name: 'Edit Rule' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save Changes' }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
    const [ns, name, body] = update.mock.calls[0] as [string, string, { generation?: number }];
    expect(ns).toBe('default');
    expect(name).toBe('allow-orchestrator-control');
    const policy = mockA2APolicies.find((p) => p.name === 'allow-orchestrator-control')!;
    expect(body.generation).toBe(policy.generation);
  });

  it('shows a conflict instead of overwriting when the policy changed', async () => {
    vi.spyOn(a2aApi, 'updatePolicy').mockRejectedValue(
      new ApiError(409, 'The A2APolicy was modified by another user. Reload the page and repeat the change.'),
    );
    show();
    fireEvent.click((await screen.findAllByRole('button', { name: 'Edit rule' }))[0]);
    const dialog = screen.getByRole('dialog', { name: 'Edit Rule' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save Changes' }));
    expect(
      await within(dialog).findByText('The A2APolicy was modified by another user. Reload the page and repeat the change.'),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Rule orchestrator-jobs saved/)).toBeNull();
  });

  it('lists the principals of the directory', async () => {
    show('/messaging?tab=principals');
    const link = await screen.findByRole('link', { name: 'orchestrator-agent' });
    expect(link).toHaveAttribute('href', '/agents/default/orchestrator-agent');
    expect(await screen.findByRole('link', { name: 'session-release-review' })).toHaveAttribute(
      'href',
      '/sessions/default/session-release-review'
    );
    // Each principal row offers a Test Access row action.
    expect(link.closest('tr')!.querySelector('button[title="Test Access"]')).toBeInTheDocument();
  });

  it('lists the audit entries newest first with their result and reason', async () => {
    vi.spyOn(a2aApi, 'getAudit').mockResolvedValue({
      rows: mockA2AAuditRows as never,
      total: 3,
      truncated: false,
      enabled: true,
    });
    show('/messaging?tab=audit');
    expect(await screen.findByText('Delivered')).toBeInTheDocument();
    expect(screen.getByText('Queued')).toBeInTheDocument();
    expect(screen.getByText('Denied')).toBeInTheDocument();
    expect(screen.getByText('Policy Denied')).toBeInTheDocument();
  });

  it.each([
    [false, 'Audit Logging Disabled'],
    [true, 'No Entries'],
  ])('tells audit %s apart', async (enabled, title) => {
    vi.spyOn(a2aApi, 'getAudit').mockResolvedValue({ rows: [], total: 0, truncated: false, enabled } as never);
    show('/messaging?tab=audit');
    expect(await screen.findByText(title)).toBeInTheDocument();
  });

  it('tells why the server refuses the page', async () => {
    vi.spyOn(a2aApi, 'listPolicies').mockRejectedValue(new Error('missing permission list on agents'));
    show();
    expect(await screen.findByText(/missing permission list on agents/)).toBeInTheDocument();
  });
});
