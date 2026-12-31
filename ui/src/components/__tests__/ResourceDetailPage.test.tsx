import React from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../contexts/ToastContext';
import ResourceDetailPage, { TAB_ICONS, type DetailTab } from '../ResourceDetailPage';

function renderWithProviders(ui: React.ReactElement, initialEntries = ['/items/default/demo']) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <ToastProvider>
        <MemoryRouter initialEntries={initialEntries}>
          <Routes>
            <Route path="/items/:namespace/:name" element={ui} />
            <Route path="/items" element={<div data-testid="list-landing">List Landing</div>} />
          </Routes>
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe('ResourceDetailPage', () => {
  const TAB_KINDS: Array<{ kind: string; tabs: DetailTab[] }> = [
    {
      kind: 'Agent',
      tabs: [
        { id: 'overview', label: 'Overview' },
        { id: 'projects', label: 'Projects' },
        { id: 'sessions', label: 'Sessions' },
        { id: 'jobs', label: 'Jobs' },
        { id: 'terminal', label: 'Terminal' },
        { id: 'logs', label: 'Logs' },
        { id: 'models', label: 'Models' },
        { id: 'quota', label: 'Quota' },
        { id: 'auth', label: 'Auth' },
        { id: 'maintenance', label: 'Maintenance' },
      ],
    },
    {
      kind: 'Job',
      tabs: [
        { id: 'overview', label: 'Overview' },
        { id: 'diff', label: 'Diff' },
        { id: 'files', label: 'Files' },
        { id: 'todo', label: 'To-Do List' },
        { id: 'transcript', label: 'Transcript' },
        { id: 'logs', label: 'Logs' },
        { id: 'access', label: 'Access' },
      ],
    },
    {
      kind: 'CronJob',
      tabs: [
        { id: 'overview', label: 'Overview' },
        { id: 'history', label: 'Execution History' },
      ],
    },
    {
      kind: 'AgentTemplate',
      tabs: [
        { id: 'overview', label: 'Overview' },
        { id: 'agents', label: 'Agents' },
      ],
    },
  ];

  it.each(TAB_KINDS)('renders tab icons and tabbar classes for $kind', ({ kind, tabs }) => {
    const onTabChange = vi.fn();
    const { container } = renderWithProviders(
      <ResourceDetailPage
        breadcrumbs={[{ label: `${kind}s`, to: '/items' }, { label: 'demo' }]}
        title="demo"
        namespace="default"
        tabs={tabs}
        activeTab={tabs[0].id}
        onTabChange={onTabChange}
      >
        <div>Body</div>
      </ResourceDetailPage>,
    );

    expect(container.querySelector('.tabbar')).not.toBeNull();
    expect(container.querySelector('.tabbar-nav')).not.toBeNull();

    const buttons = Array.from(container.querySelectorAll('.tabbar-nav button.tab'));
    expect(buttons).toHaveLength(tabs.length);
    expect(buttons[0].className).toContain('tab-active');
    for (let i = 1; i < buttons.length; i++) {
      expect(buttons[i].className).toContain('tab-idle');
    }
    for (const btn of buttons) {
      expect(btn.querySelector('svg')).not.toBeNull();
    }
    for (const tab of tabs) {
      expect(TAB_ICONS[tab.id]).toBeDefined();
    }
  });

  const ACTION_KINDS = ['Agent', 'Job', 'CronJob', 'AgentTemplate', 'Project', 'Team', 'Role'];

  it.each(ACTION_KINDS)('renders actions in order: special, Raw, Edit, Delete for %s', (kind) => {
    renderWithProviders(
      <ResourceDetailPage
        breadcrumbs={[{ label: `${kind}s`, to: '/items' }, { label: 'demo' }]}
        title="demo"
        namespace="default"
        actions={<button type="button">Special Action</button>}
        rawAction={{
          queryKey: [kind.toLowerCase(), 'default', 'demo'],
          loadYaml: () => 'kind: Demo\n',
          resource: kind,
        }}
        editTo="/items/default/demo/edit"
        deleteAction={{
          title: `Delete ${kind}`,
          message: `Delete ${kind} demo?`,
          onDelete: vi.fn().mockResolvedValue(undefined),
          successMessage: `${kind} deleted`,
          navigateTo: '/items',
        }}
      >
        <div>Body</div>
      </ResourceDetailPage>,
    );

    const special = screen.getByRole('button', { name: 'Special Action' });
    const raw = screen.getByRole('button', { name: 'Raw' });
    const edit = screen.getByRole('link', { name: 'Edit' });
    const del = screen.getByRole('button', { name: 'Delete' });

    expect(special.compareDocumentPosition(raw) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(raw.compareDocumentPosition(edit) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(edit.compareDocumentPosition(del) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it.each(['Agent', 'Job', 'CronJob', 'Project', 'Team'])('shows deleting state and navigates on delete for %s', async (kind) => {
    let resolveDelete!: () => void;
    const onDelete = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveDelete = resolve;
        }),
    );

    renderWithProviders(
      <ResourceDetailPage
        breadcrumbs={[{ label: `${kind}s`, to: '/items' }, { label: 'demo' }]}
        title="demo"
        namespace="default"
        deleteAction={{
          title: `Delete ${kind}`,
          message: `Delete ${kind} demo?`,
          onDelete,
          successMessage: `${kind} deleted`,
          navigateTo: '/items',
        }}
      >
        <div>Body</div>
      </ResourceDetailPage>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
    const confirmButtons = screen.getAllByRole('button', { name: 'Delete' });
    fireEvent.click(confirmButtons[confirmButtons.length - 1]);

    expect(await screen.findByText(`Deleting ${kind.toLowerCase()}...`)).toBeInTheDocument();
    expect(screen.queryByText(/not found/i)).not.toBeInTheDocument();

    resolveDelete();
    await waitFor(() => {
      expect(screen.getByTestId('list-landing')).toBeInTheDocument();
    });
  });

  it.each(['Agent', 'Job', 'Project', 'Team', 'Role'])('keeps showing data when a later refresh fails for %s', (kind) => {
    renderWithProviders(
      <ResourceDetailPage
        breadcrumbs={[{ label: `${kind}s`, to: '/items' }, { label: 'demo' }]}
        isLoading={false}
        notFound={false}
        error={new Error('500 Internal Server Error')}
        errorResource={kind}
        title="demo"
        namespace="default"
      >
        <div data-testid="detail-body">Loaded Content</div>
      </ResourceDetailPage>,
    );

    expect(screen.getByTestId('detail-body')).toBeInTheDocument();
    expect(screen.queryByText(/500 Internal Server Error/)).not.toBeInTheDocument();
  });
});
