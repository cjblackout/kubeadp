import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import App from '../App';

vi.mock('../pages/ShareTerminalPage', () => ({
  default: () => <div data-testid="share-terminal-page">Share Terminal</div>,
}));

function mockUnauthorizedFetch() {
  window.fetch = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === 'string' ? input : input.toString();
    if (url === '/auth/config') {
      return new Response(JSON.stringify({ enabled: true, issuer: 'https://idp.example.com' }), {
        status: 200,
      });
    }
    if (url === '/api/v1/info') {
      return new Response('unauthorized', { status: 401 });
    }
    return new Response('{}', { status: 200 });
  }) as unknown as typeof fetch;
}

describe('App routing and AuthGate placement', () => {
  beforeEach(() => {
    vi.stubGlobal('localStorage', {
      getItem: () => null,
      setItem: () => undefined,
      removeItem: () => undefined,
    });
    mockUnauthorizedFetch();
  });

  it('renders ShareTerminalPage at /s/:token without AuthGate blocking', async () => {
    window.history.pushState(null, '', '/s/test-share-token');
    const qc = new QueryClient();
    render(
      <QueryClientProvider client={qc}>
        <App />
      </QueryClientProvider>,
    );

    expect(await screen.findByTestId('share-terminal-page')).toBeInTheDocument();
    expect(screen.queryByText('Sign in with SSO')).toBeNull();
  });

  it('protects admin routes with AuthGate when unauthenticated', async () => {
    window.history.pushState(null, '', '/');
    const qc = new QueryClient();
    render(
      <QueryClientProvider client={qc}>
        <App />
      </QueryClientProvider>,
    );

    await waitFor(() => expect(screen.getByText('Sign in with SSO')).toBeInTheDocument());
  });
});
