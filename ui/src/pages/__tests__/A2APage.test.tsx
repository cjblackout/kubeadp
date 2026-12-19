import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import A2APage from '../A2APage';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import { AUTH_REQUIRED_EVENT, installAuthFetch } from '../../auth';

describe('A2APage error handling', () => {
  const originalFetch = window.fetch;

  beforeEach(() => {
    window.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('shows inline error on 403 without triggering sign-in redirect', async () => {
    const authRequired = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, authRequired);

    window.fetch = vi.fn(async () =>
      new Response(JSON.stringify({ message: 'Forbidden: missing permission list on agents' }), {
        status: 403,
        headers: { 'Content-Type': 'application/json' },
      })
    ) as unknown as typeof fetch;
    installAuthFetch();

    render(
      <MemoryRouter>
        <NamespaceProvider>
          <A2APage />
        </NamespaceProvider>
      </MemoryRouter>
    );

    await waitFor(() => {
      expect(screen.getByText(/Forbidden: missing permission list on agents/i)).toBeInTheDocument();
    });
    expect(authRequired).not.toHaveBeenCalled();
    window.removeEventListener(AUTH_REQUIRED_EVENT, authRequired);
  });

  it('shows inline error on 500 without triggering sign-in redirect', async () => {
    const authRequired = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, authRequired);

    window.fetch = vi.fn(async () =>
      new Response(JSON.stringify({ message: 'Internal server error' }), {
        status: 500,
        headers: { 'Content-Type': 'application/json' },
      })
    ) as unknown as typeof fetch;
    installAuthFetch();

    render(
      <MemoryRouter>
        <NamespaceProvider>
          <A2APage />
        </NamespaceProvider>
      </MemoryRouter>
    );

    await waitFor(() => {
      expect(screen.getByText(/Internal server error/i)).toBeInTheDocument();
    });
    expect(authRequired).not.toHaveBeenCalled();
    window.removeEventListener(AUTH_REQUIRED_EVENT, authRequired);
  });
});
