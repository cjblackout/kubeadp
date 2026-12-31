// Copyright Contributors to the kubeadp project
import { describe, it, expect, beforeEach, afterEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { Routes, Route } from 'react-router-dom';
import { focusManager } from '@tanstack/react-query';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import ResourceFormPage from '../ResourceFormPage';
import { rolesKind } from '../kinds/roles';
const RoleEditPage = () => <ResourceFormPage spec={rolesKind} mode="edit" />;

describe('RoleEditPage', () => {
  beforeEach(() => {
    document.cookie = 'kubeadp_namespace=default;path=/';
  });

  afterEach(() => {
    server.resetHandlers();
  });

  it('keeps typed input when the window regains focus with a changed server object', async () => {
    const user = userEvent.setup();
    // The server object changes after the first read (new resource version);
    // a refetch would hand the form a new key and throw the input away.
    let requests = 0;
    server.use(
      http.get('/api/v1/namespaces/default/roles/reader', () => {
        requests += 1;
        return HttpResponse.json({
          kind: 'Role',
          name: 'reader',
          namespace: 'default',
          scope: 'namespace',
          system: false,
          availableForAccess: false,
          releasedHere: true,
          usedBy: [],
          creationTimestamp: '2026-01-01T00:00:00Z',
          resourceVersion: requests > 1 ? '2' : '1',
          rules: [],
          object: {
            apiVersion: 'rbac.authorization.k8s.io/v1',
            kind: 'Role',
            metadata: { name: 'reader', namespace: 'default' },
            rules: [],
          },
        });
      }),
    );

    renderWithProviders(
      <Routes>
        <Route path="/roles/:namespace/:name/edit" element={<RoleEditPage />} />
      </Routes>,
      { initialEntries: ['/roles/default/reader/edit'] },
    );
    await screen.findByRole('button', { name: 'Save Changes' });

    // The form is an accordion; open the availability section, then make the
    // change the user typed.
    const toggleAll = screen.queryByRole('button', { name: 'Expand All' });
    if (toggleAll) await user.click(toggleAll);
    const toggle = screen.getByLabelText('Assignable to Sessions, Jobs and Cron Jobs');
    await user.click(toggle);
    expect(toggle).toBeChecked();

    // The window regains focus while the server object has changed.
    focusManager.setFocused(false);
    focusManager.setFocused(true);
    // Let any (buggy) refetch and remount settle before asserting.
    await new Promise((resolve) => setTimeout(resolve, 300));

    // No refetch happened, so the typed input survived the focus event.
    expect(requests).toBe(1);
    expect(screen.getByLabelText('Assignable to Sessions, Jobs and Cron Jobs')).toBeChecked();
  });

  it('keeps the form and the message on a conflict until a reload succeeds', async () => {
    const user = userEvent.setup();
    const reader = {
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
      object: {},
    };
    let failReload = false;
    let version = 1;
    server.use(
      http.get('/api/v1/namespaces/default/roles/reader', () =>
        failReload
          ? HttpResponse.json({ error: 'boom' }, { status: 500 })
          : HttpResponse.json({ ...reader, resourceVersion: String(version) }),
      ),
      http.put('/api/v1/namespaces/default/roles/reader', () =>
        HttpResponse.json({ error: 'conflict' }, { status: 409 }),
      ),
    );

    renderWithProviders(
      <Routes>
        <Route path="/roles/:namespace/:name/edit" element={<RoleEditPage />} />
      </Routes>,
      { initialEntries: ['/roles/default/reader/edit'] },
    );
    const save = await screen.findByRole('button', { name: 'Save Changes' });
    const toggleAll = screen.queryByRole('button', { name: 'Expand All' });
    if (toggleAll) await user.click(toggleAll);
    const label = 'Assignable to Sessions, Jobs and Cron Jobs';
    await user.click(screen.getByLabelText(label));
    await user.click(save);
    expect(await screen.findByText(/This role was modified/)).toBeInTheDocument();

    failReload = true;
    await user.click(screen.getByRole('button', { name: 'Reload' }));
    await new Promise((resolve) => setTimeout(resolve, 300));
    expect(screen.getByText(/This role was modified/)).toBeInTheDocument();
    expect(screen.getByLabelText(label)).toBeChecked();

    failReload = false;
    version = 2;
    await user.click(screen.getByRole('button', { name: 'Reload' }));
    await waitFor(() => expect(screen.queryByText(/This role was modified/)).toBeNull());
  });
});
