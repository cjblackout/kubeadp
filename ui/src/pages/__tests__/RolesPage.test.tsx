// Copyright Contributors to the kubeadp project
import { describe, it, expect, beforeEach, afterEach } from 'vitest';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import RolesPage from '../RolesPage';

describe('RolesPage', () => {
  beforeEach(() => {
    document.cookie = 'kubeadp_namespace=default;path=/';
  });

  afterEach(() => {
    server.resetHandlers();
  });

  it('lists namespace and cluster roles, hiding system roles by default', async () => {
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    const table = await screen.findByRole('table', { name: 'Roles and Cluster Roles' });
    expect(await within(table).findByText('configmap-reader')).toBeTruthy();
    expect(within(table).getByText('view')).toBeTruthy();
    expect(within(table).queryByText('system:controller')).toBeNull();
  });

  it('shows system roles when the filter is enabled', async () => {
    const user = userEvent.setup();
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    await screen.findByText('configmap-reader');
    await user.click(screen.getByLabelText('System Roles'));
    expect(screen.queryByText('system:controller')).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Apply' }));
    expect(await screen.findByText('system:controller')).toBeTruthy();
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

  it('still lists namespace roles with a note when cluster roles are forbidden', async () => {
    server.use(http.get('**/clusterroles', () => new HttpResponse(null, { status: 403 })));
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    // The allowed namespace role is still shown (a cluster 403 is not a hard failure).
    expect(await screen.findByText('configmap-reader')).toBeTruthy();
    expect(await screen.findByText('Cluster Roles: No Permission')).toBeTruthy();
  });

  it('retries the failed namespace list in the all-namespaces view', async () => {
    const user = userEvent.setup();
    document.cookie = 'kubeadp_namespace=__all__;path=/';
    server.use(
      http.get('**/namespaces/default/roles', () => new HttpResponse(null, { status: 500 })),
    );
    renderWithProviders(<RolesPage />, { initialEntries: ['/roles'] });
    const retry = await screen.findByRole('button', { name: 'Retry' });
    // The endpoint recovers before the user retries.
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
