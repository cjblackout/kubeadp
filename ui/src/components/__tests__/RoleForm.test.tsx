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
    await user.click(screen.getByRole('button', { name: 'Create Role' }));
    await waitFor(() => expect(screen.getByText('Enter a role name')).toBeInTheDocument());
  });

  it('asks for confirmation before saving privileged rules', async () => {
    const user = userEvent.setup();
    const privileged: RoleItem = {
      ...baseItem,
      kind: 'ClusterRole',
      namespace: undefined,
      scope: 'cluster',
      rules: [{ verbs: ['*'], resources: ['secrets'] }],
    };
    renderForm(<RoleForm mode="edit" initial={privileged} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    await user.click(screen.getByRole('button', { name: 'Save Changes' }));
    await waitFor(() => expect(screen.getByText('Confirm Privileged Rules')).toBeInTheDocument());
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
    await waitFor(() => expect(screen.getByText(/aggregates its rules/)).toBeInTheDocument());
    const toggle = screen.getByLabelText('Available for access');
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
    await user.click(screen.getByLabelText('Available for access'));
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
    expect(screen.getByDisplayValue('other-ns')).toBeInTheDocument();
  });
});
