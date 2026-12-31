// Copyright Contributors to the kubeadp project

import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import api from '../../api/client';
import { renderWithProviders } from '../../test/utils';
import ResourceListPage from '../ResourceListPage';
import { sessionsKind } from '../kinds/sessions';
const SessionsPage = () => <ResourceListPage spec={sessionsKind} />;

describe('SessionsPage', () => {
  afterEach(() => vi.restoreAllMocks());

  it('lists the sessions as a table with links to the session on its agent', async () => {
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    const table = await screen.findByRole('table', { name: 'Sessions' });
    await within(table).findAllByRole('row');
    const hrefs = (await within(table).findAllByRole('link')).map((l) => l.getAttribute('href'));
    expect(hrefs).toContain('/agents/default/orchestrator-agent?session=sess-1');
    expect(within(table).getByRole('link', { name: 'Edit sess-1' })).toHaveAttribute('href', '/sessions/default/sess-1/edit');
    for (const name of ['Name', 'Namespace', 'Project', 'Engine', 'Agent', 'Age']) {
      expect(within(table).getByRole('columnheader', { name: new RegExp(`^${name}\\b`) })).toBeInTheDocument();
    }
    expect(within(table).queryByRole('columnheader', { name: /^State\b/ })).toBeNull();
  });

  it('shows only the engine in the Engine column', async () => {
    const list = await api.listAllAgentSessions();
    const session = { ...list.sessions[0], engine: 'antigravity', spec: { ...list.sessions[0].spec!, model: 'some-model' } };
    vi.spyOn(api, 'listAllAgentSessions').mockResolvedValue({ sessions: [session], total: 1 });
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    const table = await screen.findByRole('table', { name: 'Sessions' });
    expect(await within(table).findByText('Antigravity')).toBeInTheDocument();
    expect(within(table).queryByText('some-model')).toBeNull();
  });

  it('shows a colored state dot to the left of each session name', async () => {
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    const table = await screen.findByRole('table', { name: 'Sessions' });
    await within(table).findAllByRole('row');
    // The all-namespaces view shows several sessions; each Running row has a
    // green dot and each stopped row a yellow one.
    expect(within(table).getAllByRole('img', { name: 'Running' }).length).toBeGreaterThan(0);
    expect(within(table).getAllByRole('img', { name: 'Stopped' }).length).toBeGreaterThan(0);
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

  it('asks before it stops or restarts a session', async () => {
    const user = userEvent.setup();
    const restart = vi.spyOn(api, 'restartAgentSession').mockResolvedValue(undefined as never);
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    await user.click((await screen.findAllByRole('button', { name: 'Restart sess-1' }))[0]);
    expect(restart).not.toHaveBeenCalled();
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Restart' }));
    expect(restart).toHaveBeenCalledWith('default', 'sess-1');
  });

  it('disables only the buttons of the session that is starting', async () => {
    const user = userEvent.setup();
    vi.spyOn(api, 'startAgentSession').mockReturnValue(new Promise(() => {}) as never);
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    const start = (await screen.findAllByRole('button', { name: /^Start / }))[0];
    const name = start.getAttribute('title')!.replace('Start ', '');
    await user.click(start);
    expect((await screen.findAllByRole('button', { name: `Restart ${name}` }))[0]).toBeDisabled();
    const others = screen.getAllByRole('button', { name: /^Restart / }).filter((b) => b.getAttribute('title') !== `Restart ${name}`);
    expect(others.length).toBeGreaterThan(0);
    for (const button of others) expect(button).toBeEnabled();
  });

  it('ends the selection with the same button', async () => {
    const user = userEvent.setup();
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    const table = await screen.findByRole('table', { name: 'Sessions' });
    await user.click(screen.getByRole('button', { name: 'Select' }));
    expect(screen.getByRole('button', { name: 'Actions' })).toBeDisabled();
    await user.click(screen.getByRole('button', { name: 'End Selection' }));
    expect(within(table).queryAllByRole('checkbox')).toEqual([]);
    expect(screen.queryByText('0 sessions selected')).toBeNull();
  });

  it('deletes the selected sessions from the Actions dropdown after confirmation', async () => {
    const user = userEvent.setup();
    const remove = vi.spyOn(api, 'deleteAgentSession').mockResolvedValue(undefined as never);
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    const table = await screen.findByRole('table', { name: 'Sessions' });
    await within(table).findAllByRole('row');
    expect(within(table).queryAllByRole('checkbox')).toEqual([]);
    await user.click(screen.getByRole('button', { name: 'Select' }));
    await user.click(within(table).getByRole('checkbox', { name: 'Select session Release retro' }));
    expect(screen.getByText('1 session selected')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Actions' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Delete Selected' }));
    expect(remove).not.toHaveBeenCalled();
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }));
    expect(remove).toHaveBeenCalledWith('default', 'sess-1');
  });

  it('selects all sessions with the header checkbox', async () => {
    const user = userEvent.setup();
    renderWithProviders(<SessionsPage />, { initialEntries: ['/sessions'] });
    const table = await screen.findByRole('table', { name: 'Sessions' });
    await within(table).findAllByRole('row');
    expect(within(table).queryAllByRole('checkbox')).toEqual([]);
    await user.click(screen.getByRole('button', { name: 'Select' }));
    await user.click(within(table).getByRole('checkbox', { name: 'Select all sessions' }));
    expect(screen.getByText(/sessions selected/)).toBeInTheDocument();
  });
});
