import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import { ToastProvider } from '../../contexts/ToastContext';
import Layout from '../Layout';

describe('Layout sidebar accessibility and collapsed navigation', () => {
  beforeEach(() => {
    window.fetch = vi.fn(async () => new Response(JSON.stringify({ namespaces: ['default'], version: 'v1' }), { status: 200 })) as unknown as typeof fetch;
  });

  it('has aria-labels on toggle buttons and no Sessions entry when collapsed', () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <NamespaceProvider>
            <MemoryRouter initialEntries={['/']}>
              <Layout />
            </MemoryRouter>
          </NamespaceProvider>
        </ToastProvider>
      </QueryClientProvider>,
    );

    const collapseBtn = screen.getByRole('button', { name: 'Collapse sidebar' });
    expect(collapseBtn).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Open navigation menu' })).toBeInTheDocument();

    fireEvent.click(collapseBtn);
    // The global Sessions page is gone: no Sessions entry in the sidebar
    expect(screen.queryByTitle('Sessions')).not.toBeInTheDocument();
  });
});
