import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { api, ApiError, type AccessRolesResponse } from '../../api/client';
import AccessTab from '../AccessTab';
import { hasHighPrivilegeChanges } from '../AccessEditor';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    api: {
      ...actual.api,
      getAccessRoles: vi.fn(),
      getAccessDiscovery: vi.fn(),
      updateSessionAccess: vi.fn(),
      updateJobAccess: vi.fn(),
    },
  };
});

function renderWithClient(ui: React.ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const baseRolesResponse: AccessRolesResponse = {
  roles: [
    {
      kind: 'Role',
      name: 'configmap-reader',
      namespace: 'team-a',
      rules: [{ apiGroups: [''], resources: ['configmaps'], verbs: ['get', 'list'] }],
    },
    {
      kind: 'ClusterRole',
      name: 'view',
      rules: [{ apiGroups: [''], resources: ['pods'], verbs: ['get', 'list'] }],
    },
    {
      kind: 'ClusterRole',
      name: 'cluster-admin',
      rules: [{ apiGroups: ['*'], resources: ['*'], verbs: ['*'] }],
    },
  ],
  operatorGrantAny: true,
  canEscalateRole: true,
  canEscalateClusterRole: true,
  canUpdate: true,
};

describe('hasHighPrivilegeChanges', () => {
  it('ignores existing cluster-wide rules when unchanged', () => {
    const existing = {
      rules: [{ apiGroups: [''], resources: ['pods'], verbs: ['get'] }],
    };
    const result = hasHighPrivilegeChanges(existing, 'team-a', existing);
    expect(result.clusterWide).toEqual([]);
    expect(result.otherNamespaces).toEqual([]);
    expect(result.clusterAdmin).toBe(false);
  });

  it('flags roles in another namespace than the owner', () => {
    const next = {
      roles: [{ kind: 'ClusterRole' as const, name: 'view', namespace: 'team-b' }],
    };
    const result = hasHighPrivilegeChanges(next, 'team-a');
    expect(result.otherNamespaces).toEqual(['team-b']);
    expect(result.clusterWide).toEqual([]);
  });
});

describe('AccessTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.getAccessDiscovery).mockResolvedValue({
      groups: [
        { name: '', resources: [{ name: 'configmaps', namespaced: true, verbs: ['get', 'list'] }] },
      ],
    });
  });

  it('shows loading state then object-specific empty state', async () => {
    let resolveRoles!: (v: AccessRolesResponse) => void;
    vi.mocked(api.getAccessRoles).mockReturnValue(
      new Promise((resolve) => {
        resolveRoles = resolve;
      }),
    );

    renderWithClient(<AccessTab ownerKind="agentsessions" namespace="team-a" name="sess-1" />);
    expect(screen.getByLabelText('Loading access settings')).toBeInTheDocument();

    resolveRoles(baseRolesResponse);
    expect(await screen.findByText('No Access Granted')).toBeInTheDocument();
    expect(
      screen.getByText('The Service Account of this session has no additional roles or custom rules.'),
    ).toBeInTheDocument();
  });

  it('shows error state when roles fail to load', async () => {
    vi.mocked(api.getAccessRoles).mockRejectedValue(new Error('network error'));

    renderWithClient(<AccessTab ownerKind="agentsessions" namespace="team-a" name="sess-1" />);
    expect(await screen.findByText('network error')).toBeInTheDocument();
  });

  it('renders service account and granted, pending, and refused states', async () => {
    vi.mocked(api.getAccessRoles).mockResolvedValue(baseRolesResponse);

    renderWithClient(
      <AccessTab
        ownerKind="agentsessions"
        namespace="team-a"
        name="sess-1"
        access={{
          roles: [
            { kind: 'Role', name: 'configmap-reader', namespace: 'team-a' },
            { kind: 'ClusterRole', name: 'view' },
            { kind: 'Role', name: 'blocked-role', namespace: 'team-a' },
          ],
        }}
        accessStatus={{
          serviceAccountName: 'kubeadp-session-sess-1',
          bindings: [
            { kind: 'Role', name: 'configmap-reader', namespace: 'team-a', state: 'granted' },
            { kind: 'ClusterRole', name: 'view', state: 'pending' },
            {
              kind: 'Role',
              name: 'blocked-role',
              namespace: 'team-a',
              state: 'refused',
              reason: 'Operator may not bind this role.',
            },
          ],
        }}
      />,
    );

    expect(await screen.findByText('kubeadp-session-sess-1')).toBeInTheDocument();
    expect(screen.getAllByText('Granted').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Pending').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Rejected').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Operator may not bind this role.').length).toBeGreaterThan(0);
  });

  it('matches multiple own rules in the same namespace independently', async () => {
    vi.mocked(api.getAccessRoles).mockResolvedValue(baseRolesResponse);

    renderWithClient(
      <AccessTab
        ownerKind="jobs"
        namespace="team-a"
        name="job-1"
        access={{
          rules: [
            { namespace: 'team-a', apiGroups: [''], resources: ['configmaps'], verbs: ['get'] },
            { namespace: 'team-a', apiGroups: [''], resources: ['secrets'], verbs: ['get'] },
          ],
        }}
        accessStatus={{
          bindings: [
            { kind: 'Role', name: 'kubeadp-ao-aaa', namespace: 'team-a', state: 'granted' },
            {
              kind: 'Role',
              name: 'kubeadp-ao-bbb',
              namespace: 'team-a',
              state: 'refused',
              reason: 'Second rule denied.',
            },
          ],
        }}
      />,
    );

    expect(await screen.findAllByText('Granted')).not.toHaveLength(0);
    expect(screen.getAllByText('Rejected')).not.toHaveLength(0);
    expect(screen.getAllByText('Second rule denied.')).not.toHaveLength(0);
  });

  it('is read-only with reason when caller cannot update', async () => {
    vi.mocked(api.getAccessRoles).mockResolvedValue({
      ...baseRolesResponse,
      canUpdate: false,
    });

    renderWithClient(<AccessTab ownerKind="agentsessions" namespace="team-a" name="sess-1" />);
    expect(
      await screen.findByText('You do not have permission to change access settings for this session.'),
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Edit Access' })).not.toBeInTheDocument();
  });

  it('is read-only with reason on finished jobs', async () => {
    vi.mocked(api.getAccessRoles).mockResolvedValue(baseRolesResponse);

    renderWithClient(<AccessTab ownerKind="jobs" namespace="team-a" name="job-1" finished />);
    expect(
      await screen.findByText('This job has finished, so its access settings are read-only.'),
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Edit Access' })).not.toBeInTheDocument();
  });

  it('defaults ClusterRole scope to This Namespace and requires Whole Cluster explicitly for cluster-admin', async () => {
    const user = userEvent.setup();
    vi.mocked(api.getAccessRoles).mockResolvedValue(baseRolesResponse);
    vi.mocked(api.updateSessionAccess).mockResolvedValue({} as never);

    renderWithClient(
      <AccessTab ownerKind="agentsessions" namespace="team-a" name="sess-1" generation={2} />,
    );
    await user.click(await screen.findByRole('button', { name: 'Edit Access' }));
    await user.click(screen.getByRole('button', { name: '+ Add Role' }));
    await user.click(document.querySelector<HTMLElement>('[id$="-role"]')!);
    await user.click(screen.getByRole('option', { name: /^cluster-admin \(/ }));

    const rolesSection = within(screen.getByRole('region', { name: 'Roles' }));
    expect(rolesSection.getByLabelText('Scope')).toHaveTextContent('Namespace team-a');
    await user.click(rolesSection.getByLabelText('Scope'));
    await user.click(screen.getByRole('option', { name: 'Cluster-Wide' }));
    await user.click(rolesSection.getByRole('button', { name: 'Add Role' }));
    await user.click(screen.getByRole('button', { name: 'Save Access' }));

    expect(screen.getByText('Grant Cluster Administrator Role')).toBeInTheDocument();
    expect(api.updateSessionAccess).not.toHaveBeenCalled();

    const confirmButtons = screen.getAllByRole('button', { name: 'Save Access' });
    await user.click(confirmButtons[confirmButtons.length - 1]);
    await waitFor(() => {
      expect(api.updateSessionAccess).toHaveBeenCalledWith(
        'team-a',
        'sess-1',
        { roles: [{ kind: 'ClusterRole', name: 'cluster-admin' }], rules: [] },
        2,
      );
    });
  });

  it('rejects duplicate role entries with an inline message', async () => {
    const user = userEvent.setup();
    vi.mocked(api.getAccessRoles).mockResolvedValue(baseRolesResponse);

    renderWithClient(
      <AccessTab
        ownerKind="agentsessions"
        namespace="team-a"
        name="sess-1"
        access={{ roles: [{ kind: 'Role', name: 'configmap-reader', namespace: 'team-a' }] }}
        generation={1}
      />,
    );
    await user.click(await screen.findByRole('button', { name: 'Edit Access' }));
    await user.click(screen.getByRole('button', { name: '+ Add Role' }));
    await user.click(document.querySelector<HTMLElement>('[id$="-role"]')!);
    await user.click(screen.getByRole('option', { name: /^configmap-reader \(/ }));
    await user.click(screen.getByRole('button', { name: 'Add Role' }));

    expect(screen.getByText('This role has already been added.')).toBeInTheDocument();
  });

  it('shows conflict message with Reload button on 409', async () => {
    const user = userEvent.setup();
    vi.mocked(api.getAccessRoles).mockResolvedValue(baseRolesResponse);
    vi.mocked(api.updateJobAccess).mockRejectedValue(new ApiError(409, 'Conflict', '409'));

    renderWithClient(
      <AccessTab ownerKind="jobs" namespace="team-a" name="job-1" generation={5} />,
    );
    await user.click(await screen.findByRole('button', { name: 'Edit Access' }));
    await user.click(screen.getByRole('button', { name: '+ Add Role' }));
    await user.click(document.querySelector<HTMLElement>('[id$="-role"]')!);
    await user.click(screen.getByRole('option', { name: /^configmap-reader \(/ }));
    await user.click(screen.getByRole('button', { name: 'Add Role' }));
    await user.click(screen.getByRole('button', { name: 'Save Access' }));

    expect(await screen.findByText(/This job was modified by another user/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Reload' })).toBeInTheDocument();
  });

  it('enforces the limit of 12 roles', async () => {
    const user = userEvent.setup();
    vi.mocked(api.getAccessRoles).mockResolvedValue(baseRolesResponse);
    const twelveRoles = Array.from({ length: 12 }, (_, i) => ({
      kind: 'Role' as const,
      name: `role-${i}`,
      namespace: 'team-a',
    }));

    renderWithClient(
      <AccessTab
        ownerKind="agentsessions"
        namespace="team-a"
        name="sess-1"
        access={{ roles: twelveRoles }}
      />,
    );
    await user.click(await screen.findByRole('button', { name: 'Edit Access' }));
    expect(screen.getByText('12 of at most 12')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '+ Add Role' })).toBeDisabled();
  });

  it('defaults typed ClusterRole scope to the owner namespace until Cluster-Wide is picked', async () => {
    const user = userEvent.setup();
    vi.mocked(api.getAccessRoles).mockResolvedValue(baseRolesResponse);

    renderWithClient(
      <AccessTab ownerKind="agentsessions" namespace="team-a" name="sess-1" generation={1} />,
    );
    await user.click(await screen.findByRole('button', { name: 'Edit Access' }));
    await user.click(screen.getByRole('button', { name: '+ Add Role' }));
    await user.click(document.querySelector<HTMLElement>('[id$="-role"]')!);
    await user.click(screen.getByRole('option', { name: 'Other (type name)' }));
    await user.type(screen.getByLabelText(/Role Name/), 'custom-cluster-reader');
    await user.click(screen.getByLabelText('Kind'));
    await user.click(screen.getByRole('option', { name: 'ClusterRole' }));

    const rolesSection = within(screen.getByRole('region', { name: 'Roles' }));
    expect(rolesSection.getByLabelText('Scope')).toHaveTextContent('Namespace team-a');
  });
});
