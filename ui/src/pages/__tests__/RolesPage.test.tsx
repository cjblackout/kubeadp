// Copyright Contributors to the kubeadp project
import { describe, it, expect, beforeEach, afterEach } from 'vitest';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import ResourceListPage from '../ResourceListPage';
import { rolesKind } from '../kinds/roles';
const RolesPage = () => <ResourceListPage spec={rolesKind} />;

describe('RolesPage', () => {
  beforeEach(() => {
    document.cookie = 'kubeadp_namespace=default;path=/';
  });

  afterEach(() => {
    server.resetHandlers();
  });

  it('lists labelled namespace and cluster roles in a single /api/v1/roles request', async () => {
    const requestedPaths: string[] = [];
    server.use(
      http.get('**/api/v1/roles', ({ request }) => {
        requestedPaths.push(new URL(request.url).pathname);
        return HttpResponse.json({
          items: [
            {
              kind: 'Role',
              name: 'configmap-reader',
              namespace: 'default',
              scope: 'namespace',
              system: false,
              availableForAccess: true,
              releasedHere: true,
              usedBy: [],
              creationTimestamp: '2026-12-01T10:00:00Z',
              resourceVersion: '1',
              rules: [{ apiGroups: [''], resources: ['configmaps'], verbs: ['get'] }],
              object: { metadata: { labels: { 'kubeadp.io/role': 'true' } } },
            },
            {
              kind: 'ClusterRole',
              name: 'view',
              scope: 'cluster',
              system: false,
              availableForAccess: false,
              releasedHere: true,
              usedBy: [],
              creationTimestamp: '2026-11-20T08:00:00Z',
              resourceVersion: '2',
              rules: [{ apiGroups: [''], resources: ['pods'], verbs: ['get'] }],
              object: { metadata: { labels: { 'kubeadp.io/role': 'true' } } },
            },
          ],
        });
      }),
    );
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    const table = await screen.findByRole('table', { name: 'Roles and Cluster Roles' });
    expect(await within(table).findByText('configmap-reader')).toBeTruthy();
    expect(within(table).getByText('view')).toBeTruthy();
    expect(within(table).queryByText('system:controller')).toBeNull();
    expect(screen.queryByLabelText('System Roles')).toBeNull();
    expect(requestedPaths).toEqual(['/api/v1/roles']);
  });

  it('filters by scope', async () => {
    const user = userEvent.setup();
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    await screen.findByText('configmap-reader');
    await user.click(screen.getByRole('button', { name: /^Scope:/ }));
    await user.click(screen.getAllByRole('button', { name: 'Namespace' }).slice(-1)[0]);
    await user.click(screen.getByRole('button', { name: 'Apply' }));
    expect(screen.queryByText('view')).toBeNull();
    expect(screen.getByText('configmap-reader')).toBeTruthy();
  });

  it('shows one short line once when the caller has no permission to view roles', async () => {
    server.use(http.get('**/api/v1/roles', () => new HttpResponse(null, { status: 403 })));
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    expect(await screen.findAllByText('You do not have permission to view roles.')).toHaveLength(1);
    expect(screen.queryByText(/Cluster Roles: No Permission/)).toBeNull();
  });

  it('shows kubectl label commands in the empty state', async () => {
    server.use(http.get('**/api/v1/roles', () => HttpResponse.json({ items: [] })));
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    expect(await screen.findByText(/kubectl label role/)).toBeTruthy();
    expect(screen.getByText(/kubectl label clusterrole/)).toBeTruthy();
  });

  it('retries the roles list on server error', async () => {
    const user = userEvent.setup();
    document.cookie = 'kubeadp_namespace=__all__;path=/';
    server.use(
      http.get('**/api/v1/roles', () => new HttpResponse(null, { status: 500 })),
    );
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    const retry = await screen.findByRole('button', { name: 'Retry' });
    server.resetHandlers();
    await user.click(retry);
    expect(await screen.findByText('configmap-reader')).toBeTruthy();
  });

  it('does not blame agents', async () => {
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    await screen.findByText('configmap-reader');
    expect(screen.queryByText(/agents? and jobs/i)).toBeNull();
  });
});
