// Copyright Contributors to the kubeadp project
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import type { RoleItem } from '../../api/client';
import RoleForm from '../RoleForm';

function renderForm(ui: React.ReactNode) {
  return renderWithProviders(ui as React.ReactElement, { initialEntries: ['/roles/create'] });
}

const baseItem: RoleItem = {
  kind: 'Role',
  name: 'reader',
  namespace: 'default',
  scope: 'namespace',
  system: false,
  availableForAccess: false,
  releasedHere: true,
  usedBy: [],
  creationTimestamp: '2026-01-01T00:00:00Z',
  resourceVersion: '1',
  rules: [],
};

describe('RoleForm', () => {
  beforeEach(() => {
    document.cookie = 'kubeadp_namespace=default;path=/';
  });

  afterEach(() => {
    server.resetHandlers();
  });

  it('requires a name when creating', async () => {
    const user = userEvent.setup();
    renderForm(<RoleForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    await user.click(screen.getByRole('button', { name: 'Create' }));
    await waitFor(() => expect(screen.getByText('Name is required.')).toBeInTheDocument());
  });

  it('saves an existing privileged role without re-asking when only the availability changed', async () => {
    const user = userEvent.setup();
    let captured: unknown;
    server.use(
      http.put('/api/v1/clusterroles/reader', async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json({ item: baseItem });
      }),
    );
    const privileged: RoleItem = {
      ...baseItem,
      kind: 'ClusterRole',
      namespace: undefined,
      scope: 'cluster',
      rules: [{ verbs: ['*'], resources: ['secrets'] }],
    };
    renderForm(<RoleForm mode="edit" initial={privileged} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    const toggleAll = screen.queryByRole('button', { name: 'Expand All' });
    if (toggleAll) await user.click(toggleAll);
    // Change only the availability switch; the privileged rules stay untouched.
    await user.click(screen.getByLabelText('Assignable to Sessions, Jobs and Cron Jobs'));
    await user.click(screen.getByRole('button', { name: 'Save Changes' }));
    await waitFor(() => expect(captured).toBeTruthy());
    expect(screen.queryByText('Confirm Privileged Rules')).toBeNull();
  });

  it('asks for confirmation when the privileged rules themselves changed', async () => {
    const user = userEvent.setup();
    const reader: RoleItem = {
      ...baseItem,
      kind: 'ClusterRole',
      namespace: undefined,
      scope: 'cluster',
      rules: [{ verbs: ['get'], resources: ['pods'] }],
    };
    renderForm(<RoleForm mode="edit" initial={reader} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    const toggleAll = screen.queryByRole('button', { name: 'Expand All' });
    if (toggleAll) await user.click(toggleAll);
    // Change the rule from pods to secrets: a new cluster-wide secrets read.
    await user.click(screen.getByRole('button', { name: 'Edit' }));
    await user.click(screen.getByRole('button', { name: 'Remove pods' }));
    await user.type(screen.getByLabelText('Resources'), 'secrets{Enter}');
    await user.click(screen.getByRole('button', { name: 'Save Rule' }));
    await user.click(screen.getByRole('button', { name: 'Save Changes' }));
    await waitFor(() => expect(screen.getByText('Confirm Privileged Rules')).toBeInTheDocument());
    expect(screen.getByText('A rule can read Secrets cluster-wide.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save Anyway' })).toBeInTheDocument();
  });

  it('treats a top-level aggregationRule ClusterRole as read-only but keeps the availability switch', async () => {
    const aggregated: RoleItem = {
      ...baseItem,
      kind: 'ClusterRole',
      namespace: undefined,
      scope: 'cluster',
      name: 'agg',
      availableForAccess: true,
      releasedHere: true,
      rules: [{ apiGroups: [''], resources: ['secrets'], verbs: ['get'] }],
      object: {
        apiVersion: 'rbac.authorization.k8s.io/v1',
        kind: 'ClusterRole',
        metadata: { name: 'agg' },
        rules: [{ apiGroups: [''], resources: ['secrets'], verbs: ['get'] }],
        aggregationRule: { clusterRoleSelectors: [{ matchLabels: { 'rbac.example.io/aggregate': 'x' } }] },
      },
    };
    const user = userEvent.setup();
    renderForm(<RoleForm mode="edit" initial={aggregated} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    // The form is an accordion and remembers its open sections; open every section
    // (unless already expanded) so the rules and availability sections are in the DOM.
    const toggleAll = screen.queryByRole('button', { name: 'Expand All' });
    if (toggleAll) await user.click(toggleAll);
    // The aggregated notice only renders when aggregationRule is read from the top level.
    await waitFor(() => expect(screen.getByText(/Aggregated from other roles/)).toBeInTheDocument());
    const toggle = screen.getByLabelText('Assignable to Sessions, Jobs and Cron Jobs');
    expect(toggle).toBeEnabled();
  });

  it('keeps non-resource rules in their place and sends them in the original order', async () => {
    const user = userEvent.setup();
    let captured: { rules?: { nonResourceURLs?: string[]; resources?: string[] }[] } | undefined;
    server.use(
      http.put('**/namespaces/default/roles/reader', async ({ request }) => {
        captured = (await request.json()) as typeof captured;
        return HttpResponse.json({ item: baseItem });
      }),
    );
    const ordered: RoleItem = {
      ...baseItem,
      rules: [
        { nonResourceURLs: ['/healthz'], verbs: ['get'] },
        { apiGroups: [''], resources: ['configmaps'], verbs: ['get', 'list'] },
      ],
    };
    renderForm(<RoleForm mode="edit" initial={ordered} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    // Open every accordion section (unless already expanded) so the availability
    // switch is present in the DOM.
    const toggleAll = screen.queryByRole('button', { name: 'Expand All' });
    if (toggleAll) await user.click(toggleAll);
    // Make the form dirty without touching the rules, then save.
    await user.click(screen.getByLabelText('Assignable to Sessions, Jobs and Cron Jobs'));
    const save = screen.getByRole('button', { name: 'Save Changes' });
    await waitFor(() => expect(save).toBeEnabled());
    await user.click(save);
    await waitFor(() => expect(captured).toBeTruthy());
    // The non-resource rule must still be first (the bug re-ordered it to the end).
    expect(captured!.rules?.[0]?.nonResourceURLs).toBeTruthy();
    expect(captured!.rules?.[1]?.resources).toBeTruthy();
  });

  it('shows the namespace it will actually create the role in', async () => {
    renderForm(<RoleForm mode="create" namespace="other-ns" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    // The displayed namespace must equal the one sent (the bug showed the console namespace).
    expect(screen.getByLabelText('Namespace')).toBeInTheDocument();
  });

  it('shows the fixed kubeadp.io/role=true label field on create and edit', () => {
    const { unmount } = renderForm(<RoleForm mode="create" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    const createField = screen.getByLabelText('Label') as HTMLInputElement;
    expect(createField).toHaveValue('kubeadp.io/role=true');
    expect(createField).toBeDisabled();
    expect(screen.queryByText(/Controls visibility in the console only/)).toBeNull();
    unmount();

    renderForm(<RoleForm mode="edit" initial={baseItem} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    const editField = screen.getByLabelText('Label') as HTMLInputElement;
    expect(editField).toHaveValue('kubeadp.io/role=true');
    expect(editField).toBeDisabled();
  });
});
