import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import AuthGate from '../AuthGate';
import { AUTH_REQUIRED_EVENT } from '../../auth';

function renderGate(info: number) {
  const qc = new QueryClient();
  qc.setQueryData(['secret'], 'cached data');
  window.fetch = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === 'string' ? input : input.toString();
    if (url === '/auth/config') return new Response(JSON.stringify({ enabled: true, issuer: 'https://idp.example.com' }), { status: 200 });
    if (url === '/api/v1/info') return new Response('x', { status: info });
    return new Response('{}', { status: 200 });
  }) as unknown as typeof fetch;
  render(
    <QueryClientProvider client={qc}>
      <AuthGate>
        <div>application data</div>
      </AuthGate>
    </QueryClientProvider>,
  );
  return qc;
}

describe('AuthGate', () => {
  beforeEach(() => {
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => undefined, removeItem: () => undefined });
  });

  it('shows the login and none of the application while unauthenticated', async () => {
    renderGate(401);
    await waitFor(() => expect(screen.getByText('Sign in with SSO')).toBeTruthy());
    expect(screen.queryByText('application data')).toBeNull();
    expect(screen.queryByText(/session has expired/i)).toBeNull();
  });

  it('renders the application once the server accepts the caller', async () => {
    renderGate(200);
    await waitFor(() => expect(screen.getByText('application data')).toBeTruthy());
  });

  it('drops cached data and shows the login when a session ends', async () => {
    const qc = renderGate(200);
    await waitFor(() => expect(screen.getByText('application data')).toBeTruthy());
    window.dispatchEvent(new Event(AUTH_REQUIRED_EVENT));
    await waitFor(() => expect(screen.getByText('Sign in with SSO')).toBeTruthy());
    expect(screen.queryByText('application data')).toBeNull();
    expect(qc.getQueryData(['secret'])).toBeUndefined();
    expect(screen.getByText(/session has expired/i)).toBeTruthy();
  });

  it('explains a refused login on the login screen', async () => {
    window.history.pushState(null, '', '/?login_error=not_allowed');
    renderGate(401);
    await waitFor(() => expect(screen.getByRole('alert').textContent).toMatch(/not permitted/i));
    expect(window.location.search).toBe('');
  });

  it('never shows login when auth mode is disabled', async () => {
    const qc = new QueryClient();
    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/info') {
        return new Response(JSON.stringify({ version: 'dev', auth: { mode: 'disabled' } }), { status: 200 });
      }
      return new Response('{}', { status: 200 });
    }) as unknown as typeof fetch;
    render(
      <QueryClientProvider client={qc}>
        <AuthGate>
          <div>application data</div>
        </AuthGate>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText('application data')).toBeTruthy());
    window.dispatchEvent(new Event(AUTH_REQUIRED_EVENT));
    expect(screen.getByText('application data')).toBeTruthy();
    expect(screen.queryByText('Sign in with SSO')).toBeNull();
  });
});
