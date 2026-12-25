// Copyright Contributors to the kubeadp project
import { describe, it, expect, beforeEach, afterEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import { Routes, Route } from 'react-router-dom';
import RoleEditPage from '../RoleEditPage';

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

describe('RoleEditPage', () => {
  beforeEach(() => {
    document.cookie = 'kubeadp_namespace=default;path=/';
  });

  afterEach(() => {
    server.resetHandlers();
  });

  it('offers to reload when the role changes while editing (conflict, no silent overwrite)', async () => {
    const user = userEvent.setup();
    server.use(
      http.get('**/namespaces/default/roles/reader', () => HttpResponse.json(reader)),
      http.put('**/namespaces/default/roles/reader', () => new HttpResponse(null, { status: 409 })),
    );
    renderWithProviders(
      <Routes>
        <Route path="/roles/:namespace/:name/edit" element={<RoleEditPage />} />
      </Routes>,
      { initialEntries: ['/roles/default/reader/edit'] },
    );
    // Open every accordion section so the availability switch is present in the DOM.
    await user.click(await screen.findByRole('button', { name: 'Expand All' }));
    await user.click(await screen.findByLabelText('Available for access'));
    const save = screen.getByRole('button', { name: 'Save Changes' });
    await waitFor(() => expect(save).toBeEnabled());
    await user.click(save);
    await waitFor(() => expect(screen.getByText(/This role was changed/)).toBeInTheDocument());
    expect(screen.getByRole('button', { name: 'Reload' })).toBeInTheDocument();
  });
});
