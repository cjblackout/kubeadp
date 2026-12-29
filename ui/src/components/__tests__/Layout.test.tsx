import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import { ToastProvider } from '../../contexts/ToastContext';
import Layout from '../Layout';

function renderLayout(initialPath = '/') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <NamespaceProvider>
          <MemoryRouter initialEntries={[initialPath]}>
            <Layout />
          </MemoryRouter>
        </NamespaceProvider>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe('Layout sidebar sections and collapsed navigation', () => {
  beforeEach(() => {
    localStorage.clear();
    window.fetch = vi.fn(
      async () => new Response(JSON.stringify({ namespaces: ['default'], version: 'v1' }), { status: 200 })
    ) as unknown as typeof fetch;
  });

  it('renders Dashboard and all four sections with no Service Accounts entry', () => {
    renderLayout('/');
    expect(screen.getByRole('link', { name: 'Dashboard' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Work' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Agents' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Organisation' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'System', expanded: true })).toHaveAttribute(
      'aria-controls',
      'sidebar-section-system'
    );
    expect(screen.getByRole('link', { name: 'Cron Jobs' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Sessions' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Templates' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Messaging' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Configuration' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /Service Accounts/i })).not.toBeInTheDocument();
  });

  it('collapses a section and persists the choice in localStorage', () => {
    renderLayout('/');
    const workBtn = screen.getByRole('button', { name: 'Work' });
    expect(workBtn).toHaveAttribute('aria-expanded', 'true');
    fireEvent.click(workBtn);
    expect(workBtn).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByRole('link', { name: 'Cron Jobs' })).not.toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem('kubeadp:sidebar-collapsed-sections') || '{}')).toEqual({
      work: true,
    });
  });

  it('keeps the active route section unfolded even if collapsed in localStorage', () => {
    localStorage.setItem('kubeadp:sidebar-collapsed-sections', JSON.stringify({ work: true }));
    renderLayout('/jobs');
    expect(screen.getByRole('button', { name: 'Work' })).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByRole('link', { name: 'Jobs' })).toBeInTheDocument();
  });

  it('shows grouped dividers and tooltips when collapsed to icon rail', () => {
    renderLayout('/');
    const collapseBtn = screen.getByRole('button', { name: 'Collapse sidebar' });
    expect(collapseBtn).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Open navigation menu' })).toBeInTheDocument();

    fireEvent.click(collapseBtn);
    expect(screen.getByTitle('Sessions')).toBeInTheDocument();
    expect(screen.getByTitle('Cron Jobs')).toBeInTheDocument();
    expect(screen.getByTitle('Templates')).toBeInTheDocument();
    expect(screen.getByTitle('Messaging')).toBeInTheDocument();
    expect(screen.getByTitle('Configuration')).toBeInTheDocument();
    expect(screen.getAllByRole('separator').length).toBe(4);
  });

  it('renders the Roles entry in the System section, unfolded on a roles route', () => {
    localStorage.setItem('kubeadp:sidebar-collapsed-sections', JSON.stringify({ system: true }));
    renderLayout('/roles');
    const systemBtn = screen.getByRole('button', { name: 'System', expanded: true });
    expect(systemBtn).toHaveAttribute('aria-controls', 'sidebar-section-system');
    expect(screen.getByRole('link', { name: 'Roles' })).toBeInTheDocument();
  });
});
