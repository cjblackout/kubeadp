import { describe, it, expect, beforeEach, vi } from 'vitest';
import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import api, { ApiError } from '../../api/client';
import ResourceListPage from '../ResourceListPage';
import { projectsKind } from '../kinds/projects';
const ProjectsPage = () => <ResourceListPage spec={projectsKind} />;

function setNs(ns: string) {
  document.cookie = `kubeadp_namespace=${encodeURIComponent(ns)};path=/`;
}

describe('ProjectsPage', () => {
  beforeEach(() => {
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
    setNs('default');
  });

  it('renders the project list', async () => {
    renderWithProviders(<ProjectsPage />, { initialEntries: ['/projects'] });

    const table = await screen.findByRole('table', { name: 'Projects' });
    expect(within(table).getByRole('link', { name: 'Web App' })).toHaveAttribute(
      'href',
      '/projects/default/web'
    );
  });

  it('leaves out a namespace the caller may not read', async () => {
    setNs('__all__');
    vi.spyOn(api, 'getNamespaces').mockResolvedValue({ namespaces: ['default', 'closed'] } as never);
    const list = vi.spyOn(api, 'listProjects').mockImplementation(async (ns: string) => {
      if (ns === 'closed') throw new ApiError(403, 'projects.kubeadp.io is forbidden');
      return { projects: [{ name: 'web', namespace: ns, displayName: 'Web App' }], total: 1 } as never;
    });
    renderWithProviders(<ProjectsPage />, { initialEntries: ['/projects'] });
    expect(await screen.findByRole('link', { name: 'Web App' })).toBeInTheDocument();
    expect(list).toHaveBeenCalledWith('closed');
    expect(screen.queryByText(/forbidden/)).toBeNull();
    vi.restoreAllMocks();
  });

  it('deletes the selected projects from the Actions dropdown after confirmation', async () => {
    const user = userEvent.setup();
    const remove = vi.spyOn(api, 'deleteProject').mockResolvedValue(undefined as never);
    renderWithProviders(<ProjectsPage />, { initialEntries: ['/projects'] });

    const table = await screen.findByRole('table', { name: 'Projects' });
    await within(table).findAllByRole('row');
    expect(within(table).queryAllByRole('checkbox')).toEqual([]);
    await user.click(screen.getByRole('button', { name: 'Select' }));
    await user.click(within(table).getAllByRole('checkbox', { name: /Select project / })[0]);
    expect(screen.getByText(/project selected/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Actions' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Delete Selected' }));
    expect(remove).not.toHaveBeenCalled();
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }));
    expect(remove).toHaveBeenCalled();
  });
});
