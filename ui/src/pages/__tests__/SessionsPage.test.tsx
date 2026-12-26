// Copyright Contributors to the kubeadp project

import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import api from '../../api/client';
import { renderWithProviders } from '../../test/utils';
import SessionsPage from '../SessionsPage';

describe('SessionsPage', () => {
  afterEach(() => vi.restoreAllMocks());

  it('lists the sessions as a table with links to the session on its agent', async () => {
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    const table = await screen.findByRole('table', { name: 'Sessions' });
    await within(table).findAllByRole('row');
    const hrefs = (await within(table).findAllByRole('link')).map((l) => l.getAttribute('href'));
    expect(hrefs).toContain('/agents/default/orchestrator-agent?session=sess-1');
    expect(within(table).getByRole('link', { name: 'Edit sess-1' })).toHaveAttribute('href', '/sessions/default/sess-1/edit');
    for (const name of ['Name', 'Namespace', 'State', 'Project', 'Engine', 'Agent', 'Age']) {
      expect(within(table).getByRole('columnheader', { name: new RegExp(`^${name}\\b`) })).toBeInTheDocument();
    }
  });

  it('asks before it deletes a session', async () => {
    const user = userEvent.setup();
    const remove = vi.spyOn(api, 'deleteAgentSession').mockResolvedValue(undefined as never);
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    await user.click((await screen.findAllByRole('button', { name: 'Delete sess-1' }))[0]);
    expect(remove).not.toHaveBeenCalled();
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }));
    expect(remove).toHaveBeenCalledWith('default', 'sess-1');
  });
});
