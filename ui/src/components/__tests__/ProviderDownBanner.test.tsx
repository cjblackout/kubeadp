import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import ProviderDownBanner from '../ProviderDownBanner';
import {
  PROVIDER_AVAILABLE_EVENT,
  PROVIDER_UNAVAILABLE_EVENT,
} from '../../auth';

// The banner is presentational: it reflects the provider-outage state the auth
// module publishes as window events. These tests drive those events directly.
describe('ProviderDownBanner', () => {
  beforeEach(() => {
    // A Retry triggers a refresh; keep the network stubbed to the outage body.
    window.fetch = vi.fn(async () =>
      new Response(JSON.stringify({ code: 'identity_provider_unavailable' }), { status: 503 })
    ) as unknown as typeof fetch;
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('is hidden while the provider is up', () => {
    render(<ProviderDownBanner />);
    expect(screen.queryByTestId('provider-down-banner')).toBeNull();
  });

  it('shows the outage with the last-attempt time and a Retry button', async () => {
    render(<ProviderDownBanner />);
    const at = Date.parse('2026-12-23T15:00:00Z');
    window.dispatchEvent(new CustomEvent(PROVIDER_UNAVAILABLE_EVENT, { detail: { at } }));

    const banner = await screen.findByTestId('provider-down-banner');
    expect(banner).toBeTruthy();
    expect(screen.getByText('Identity Provider Unavailable')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy();
    expect(banner.textContent).toContain('Last attempt');
  });

  it('retries on demand and hides again once the provider recovers', async () => {
    // Fake timers so the scheduled retry never becomes a real handle. The
    // banner's update from the native event is flushed with act + microtasks.
    vi.useFakeTimers();
    render(<ProviderDownBanner />);
    window.dispatchEvent(
      new CustomEvent(PROVIDER_UNAVAILABLE_EVENT, { detail: { at: Date.now() } })
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    const retry = screen.getByTestId('provider-retry');

    fireEvent.click(retry);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    // The click tried a refresh (the stubbed network was hit).
    expect(window.fetch).toHaveBeenCalled();

    window.dispatchEvent(new Event(PROVIDER_AVAILABLE_EVENT));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.queryByTestId('provider-down-banner')).toBeNull();
  });
});
