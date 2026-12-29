import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import { AgentQuotaPanel, QuotaPanel } from '../QuotaPanel';
import api, { ApiError, type Agent } from '../../api/client';

const baseAgent: Agent = {
  name: 'test-agent',
  namespace: 'default',
  workspaceDir: '/workspace',
  credentialsCount: 0,
  pluginsCount: 0,
  createdAt: '2026-01-01T00:00:00Z',
};

describe('AgentQuotaPanel', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('triggers one on-demand refresh on mount without polling on rerender', async () => {
    const getSpy = vi.spyOn(api, 'getAgentQuota').mockResolvedValue({
      enforcement: 'Off',
      snapshots: [],
      decision: {
        mode: 'Off',
        allowed: true,
        would_deny: false,
        reasons: [],
        can_use_percent: 100,
        stale: false,
        refreshed: false,
      },
      status: {
        canUsePercent: 100,
        auditWouldDenyCount: 0,
        denyCount: 0,
        holdCount: 0,
        fetchedAt: '2026-01-01T00:00:00Z',
      },
    });
    const refreshSpy = vi.spyOn(api, 'refreshAgentQuota').mockResolvedValue({
      enforcement: 'Off',
      snapshots: [],
      decision: {
        mode: 'Off',
        allowed: true,
        would_deny: false,
        reasons: [],
        can_use_percent: 100,
        stale: false,
        refreshed: true,
      },
      status: {
        canUsePercent: 100,
        auditWouldDenyCount: 0,
        denyCount: 0,
        holdCount: 0,
        fetchedAt: '2026-01-01T00:00:01Z',
      },
    });

    const { rerender } = renderWithProviders(<AgentQuotaPanel agent={baseAgent} />);

    await waitFor(() => {
      expect(getSpy).toHaveBeenCalledTimes(1);
      expect(refreshSpy).toHaveBeenCalledTimes(1);
    });

    rerender(<AgentQuotaPanel agent={{ ...baseAgent }} />);
    expect(refreshSpy).toHaveBeenCalledTimes(1);
    expect(getSpy).toHaveBeenCalledTimes(1);
  });

  it('asks again until an unreachable agent answers', async () => {
    const gone = new ApiError(502, 'The agent cannot be reached.', 'worker_unreachable');
    const quota = {
      enforcement: 'Off' as const,
      snapshots: [],
      decision: { mode: 'Off' as const, allowed: true, would_deny: false, reasons: [], can_use_percent: 100, stale: false, refreshed: true },
      status: { canUsePercent: 100, auditWouldDenyCount: 0, denyCount: 0, holdCount: 0, fetchedAt: '2026-12-11T17:05:00Z' },
    };
    vi.spyOn(api, 'getAgentQuota').mockRejectedValue(gone);
    const refreshSpy = vi.spyOn(api, 'refreshAgentQuota').mockRejectedValueOnce(gone).mockResolvedValue(quota);

    renderWithProviders(<AgentQuotaPanel agent={baseAgent} />);
    expect(await screen.findByText('The agent cannot be reached. Retrying automatically.')).toBeInTheDocument();
    expect(screen.queryByText('Loading provider quota...')).not.toBeInTheDocument();
    await waitFor(() => expect(refreshSpy).toHaveBeenCalledTimes(2), { timeout: 7000 });
    await waitFor(() => expect(screen.queryByText(/cannot be reached/)).not.toBeInTheDocument());
    expect(screen.getByText('Provider Quota')).toBeInTheDocument();
  }, 10000);

  it('refreshes again when the Refresh button is clicked', async () => {
    vi.spyOn(api, 'getAgentQuota').mockResolvedValue({
      enforcement: 'Off',
      snapshots: [],
      decision: {
        mode: 'Off',
        allowed: true,
        would_deny: false,
        reasons: [],
        can_use_percent: 100,
        stale: false,
        refreshed: false,
      },
      status: {
        canUsePercent: 100,
        auditWouldDenyCount: 0,
        denyCount: 0,
        holdCount: 0,
        fetchedAt: '2026-01-01T00:00:00Z',
      },
    });
    const refreshSpy = vi.spyOn(api, 'refreshAgentQuota').mockResolvedValue({
      enforcement: 'Off',
      snapshots: [],
      decision: {
        mode: 'Off',
        allowed: true,
        would_deny: false,
        reasons: [],
        can_use_percent: 100,
        stale: false,
        refreshed: true,
      },
      status: {
        canUsePercent: 100,
        auditWouldDenyCount: 0,
        denyCount: 0,
        holdCount: 0,
        fetchedAt: '2026-01-01T00:00:01Z',
      },
    });

    renderWithProviders(<AgentQuotaPanel agent={baseAgent} />);

    await waitFor(() => {
      expect(refreshSpy).toHaveBeenCalledTimes(1);
    });

    const button = await screen.findByRole('button', { name: 'Refresh' });
    button.click();
    await waitFor(() => {
      expect(refreshSpy).toHaveBeenCalledTimes(2);
    });
  });

  it('shows refresh errors instead of swallowing them', async () => {
    vi.spyOn(api, 'getAgentQuota').mockResolvedValue({
      enforcement: 'Off',
      snapshots: [],
      decision: {
        mode: 'Off',
        allowed: true,
        would_deny: false,
        reasons: [],
        can_use_percent: 100,
        stale: false,
        refreshed: false,
      },
      status: {
        canUsePercent: 100,
        auditWouldDenyCount: 0,
        denyCount: 0,
        holdCount: 0,
        fetchedAt: '2026-01-01T00:00:00Z',
      },
    });
    vi.spyOn(api, 'refreshAgentQuota').mockRejectedValue(new Error('worker unreachable'));

    renderWithProviders(<AgentQuotaPanel agent={baseAgent} />);

    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain('worker unreachable');
  });

  it('renders all Claude Code quota windows including Opus, Sonnet, and Extra Usage', () => {
    const now = new Date('2026-12-11T17:10:00Z').getTime();
    renderWithProviders(
      <QuotaPanel
        now={now}
        quota={{
          enforcement: 'Off',
          decision: {
            mode: 'Off',
            allowed: true,
            would_deny: false,
            reasons: [],
            can_use_percent: 60,
            stale: false,
            refreshed: true,
          },
          status: {
            canUsePercent: 60,
            auditWouldDenyCount: 0,
            denyCount: 0,
            holdCount: 0,
            fetchedAt: '2026-12-11T17:05:00Z',
          },
          snapshots: [
            {
              engine: 'claude-code',
              account_key: 'default',
              source: 'native',
              via: 'probe',
              fetched_at: '2026-12-11T17:05:00Z',
              windows: [
                {
                  name: 'five_hour',
                  group: 'account',
                  used_percent: 12,
                  remaining_percent: 88,
                  resets_at: '2026-12-11T21:10:00Z',
                  provider_status: 'allowed',
                },
                {
                  name: 'weekly',
                  group: 'account',
                  used_percent: 34,
                  remaining_percent: 66,
                  resets_at: '2026-12-17T00:00:00Z',
                  provider_status: 'allowed',
                },
                {
                  name: 'weekly_opus',
                  group: 'account',
                  used_percent: 5,
                  remaining_percent: 95,
                  resets_at: '2026-12-17T00:00:00Z',
                  provider_status: 'allowed',
                },
                {
                  name: 'weekly_sonnet',
                  group: 'account',
                  used_percent: 40,
                  remaining_percent: 60,
                  resets_at: '2026-12-17T00:00:00Z',
                  provider_status: 'allowed',
                },
                {
                  name: 'extra_usage',
                  group: 'account',
                  used_percent: 25,
                  remaining_percent: 75,
                  resets_at: '',
                  provider_status: 'allowed',
                },
              ],
            },
          ],
        }}
      />
    );

    expect(screen.getByText('Five-Hour Limit')).toBeTruthy();
    expect(screen.getByText('Weekly Limit')).toBeTruthy();
    expect(screen.getByText('Weekly Opus Limit')).toBeTruthy();
    expect(screen.getByText('Weekly Sonnet Limit')).toBeTruthy();
    expect(screen.getByText('Extra Usage')).toBeTruthy();
    expect(screen.getByLabelText('weekly_opus window: 5 percent used')).toBeTruthy();
    expect(screen.getByLabelText('weekly_sonnet window: 40 percent used')).toBeTruthy();
    expect(screen.getByLabelText('extra_usage window: 25 percent used')).toBeTruthy();
  });

  it('keeps data-testid="quota-panel" and Refresh button visible during loading, error, and 429 retryAfter', () => {
    const onRefresh = vi.fn();
    const { rerender } = renderWithProviders(
      <QuotaPanel quota={null} loading canRefresh onRefresh={onRefresh} />
    );
    expect(screen.getByTestId('quota-panel')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Refresh' })).toBeTruthy();

    rerender(
      <QuotaPanel
        quota={null}
        error={new Error('boom')}
        canRefresh
        onRefresh={onRefresh}
      />
    );
    expect(screen.getByTestId('quota-panel')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Refresh' })).toBeTruthy();

    rerender(
      <QuotaPanel
        quota={null}
        canRefresh
        retryAfter={5}
        onRefresh={onRefresh}
      />
    );
    const btn = screen.getByRole('button', { name: 'Refresh' }) as HTMLButtonElement;
    expect(btn.disabled).toBe(false);
    expect(screen.getByText('Retry in 5s')).toBeTruthy();
  });
});

describe('QuotaPanel', () => {
  const now = new Date('2026-12-11T17:10:00Z').getTime();

  it('renders summary panel and model group panels from API data', () => {
    renderWithProviders(
      <QuotaPanel
        now={now}
        quota={{
          enforcement: 'Off',
          decision: {
            mode: 'Off',
            allowed: true,
            would_deny: false,
            reasons: [],
            can_use_percent: 41,
            stale: false,
            refreshed: true,
          },
          status: {
            canUsePercent: 41,
            auditWouldDenyCount: 0,
            denyCount: 0,
            holdCount: 0,
            fetchedAt: '2026-12-11T17:05:00Z',
          },
          snapshots: [
            {
              engine: 'antigravity',
              account_key: 'default:Gemini Models',
              source: 'native',
              via: 'probe',
              fetched_at: '2026-12-11T17:05:00Z',
              windows: [
                {
                  name: 'weekly',
                  group: 'Gemini Models',
                  used_percent: 59,
                  remaining_percent: 41,
                  resets_at: '2026-12-12T23:10:00Z',
                  provider_status: 'allowed',
                },
                {
                  name: 'five_hour',
                  group: 'Gemini Models',
                  used_percent: 36,
                  remaining_percent: 64,
                  resets_at: '2026-12-11T18:36:00Z',
                  provider_status: 'allowed',
                },
              ],
            },
            {
              engine: 'antigravity',
              account_key: 'default:Claude and GPT Models',
              source: 'native',
              via: 'probe',
              fetched_at: '2026-12-11T17:05:00Z',
              windows: [
                {
                  name: 'weekly',
                  group: 'Claude and GPT Models',
                  used_percent: 100,
                  remaining_percent: 0,
                  resets_at: '2026-12-15T09:10:00Z',
                  provider_status: 'rejected',
                },
              ],
            },
          ],
        }}
      />
    );

    expect(screen.getByText('Provider Quota')).toBeTruthy();
    expect(screen.getByText('Enforcement')).toBeTruthy();
    expect(screen.getByText('Last Decision')).toBeTruthy();
    expect(screen.getByText('Source')).toBeTruthy();
    expect(screen.getByText('Last Updated')).toBeTruthy();
    expect(screen.getByText('Native Probe')).toBeTruthy();
    expect(screen.getByText('Gemini Models')).toBeTruthy();
    expect(screen.getByText('Claude and GPT Models')).toBeTruthy();
    expect(screen.getByText('Within Pacing')).toBeTruthy();
    expect(screen.getByText('Available')).toBeTruthy();
    expect(screen.getByText('Limit Reached')).toBeTruthy();
    expect(screen.queryByText(/would-deny/i)).toBeNull();
    expect(screen.queryByText(/via probe/i)).toBeNull();
  });

  it('marks expired reset times as Stale', () => {
    renderWithProviders(
      <QuotaPanel
        now={now}
        quota={{
          enforcement: 'Off',
          decision: {
            mode: 'Off',
            allowed: true,
            would_deny: false,
            reasons: [],
            can_use_percent: 90,
            stale: true,
            refreshed: false,
          },
          status: {
            canUsePercent: 90,
            auditWouldDenyCount: 0,
            denyCount: 0,
            holdCount: 0,
            fetchedAt: '2026-12-11T17:05:00Z',
          },
          snapshots: [
            {
              engine: 'antigravity',
              account_key: 'default',
              source: 'native',
              via: 'probe',
              fetched_at: '2026-12-11T17:05:00Z',
              windows: [
                {
                  name: 'five_hour',
                  group: 'Gemini Models',
                  used_percent: 10,
                  remaining_percent: 90,
                  resets_at: '2026-12-11T16:00:00Z',
                  provider_status: 'allowed',
                },
              ],
            },
          ],
        }}
      />
    );

    expect(screen.getAllByText('Stale').length).toBeGreaterThan(0);
  });

  it('shows a limit without reset time without marking it stale or showing Resets', () => {
    renderWithProviders(
      <QuotaPanel
        now={now}
        quota={{
          enforcement: 'Off',
          decision: {
            mode: 'Off',
            allowed: true,
            would_deny: false,
            reasons: [],
            can_use_percent: 100,
            stale: false,
            refreshed: true,
          },
          status: {
            canUsePercent: 100,
            auditWouldDenyCount: 0,
            denyCount: 0,
            holdCount: 0,
            fetchedAt: '2026-12-11T17:05:00Z',
          },
          snapshots: [
            {
              engine: 'antigravity',
              account_key: 'default:Claude and GPT models',
              source: 'native',
              via: 'probe',
              fetched_at: '2026-12-11T17:05:00Z',
              windows: [
                {
                  name: 'weekly',
                  group: 'Claude and GPT models',
                  used_percent: 0,
                  remaining_percent: 100,
                  resets_at: '',
                  provider_status: 'allowed',
                },
              ],
            },
          ],
        }}
      />
    );

    expect(screen.getByText('Claude and GPT models')).toBeTruthy();
    expect(screen.getByText('Within Pacing')).toBeTruthy();
    expect(screen.queryByText('Stale')).toBeNull();
    expect(screen.queryByText('Resets')).toBeNull();
  });

  it('marks a snapshot stale from the server-provided stale marker', () => {
    // The worker/operator reports the snapshot as expired (a window reset
    // passed); the panel trusts that marker even though this display's clock
    // cannot tell on its own.
    renderWithProviders(
      <QuotaPanel
        now={now}
        quota={{
          enforcement: 'Off',
          decision: {
            mode: 'Off',
            allowed: true,
            would_deny: false,
            reasons: [],
            can_use_percent: 90,
            stale: false,
            refreshed: false,
          },
          status: {
            canUsePercent: 90,
            auditWouldDenyCount: 0,
            denyCount: 0,
            holdCount: 0,
            fetchedAt: '2026-12-11T17:05:00Z',
          },
          snapshots: [
            {
              engine: 'antigravity',
              account_key: 'default',
              source: 'native',
              via: 'probe',
              fetched_at: '2026-12-11T17:05:00Z',
              stale: true,
              windows: [
                {
                  name: 'weekly',
                  group: 'Gemini Models',
                  used_percent: 73,
                  remaining_percent: 27,
                  resets_at: '2026-12-11T17:00:00Z',
                  provider_status: 'allowed',
                },
              ],
            },
          ],
        }}
      />
    );

    expect(screen.getAllByText('Stale').length).toBeGreaterThan(0);
  });

  it('keeps a fresh snapshot current when the server reports it as not stale', () => {
    // A snapshot freshly fetched but past the panel's local stale threshold
    // (e.g. clock skew): the server marker wins and no Stale badge is shown.
    renderWithProviders(
      <QuotaPanel
        now={now}
        quota={{
          enforcement: 'Off',
          decision: {
            mode: 'Off',
            allowed: true,
            would_deny: false,
            reasons: [],
            can_use_percent: 90,
            stale: false,
            refreshed: false,
          },
          status: {
            canUsePercent: 90,
            auditWouldDenyCount: 0,
            denyCount: 0,
            holdCount: 0,
            fetchedAt: '2026-12-11T17:05:00Z',
          },
          snapshots: [
            {
              engine: 'antigravity',
              account_key: 'default',
              source: 'native',
              via: 'probe',
              fetched_at: '2026-12-10T17:00:00Z',
              stale: false,
              windows: [
                {
                  name: 'five_hour',
                  group: 'Gemini Models',
                  used_percent: 10,
                  remaining_percent: 90,
                  resets_at: '2026-12-11T22:00:00Z',
                  provider_status: 'allowed',
                },
              ],
            },
          ],
        }}
      />
    );

    expect(screen.queryByText('Stale')).toBeNull();
    expect(screen.getByText('Available')).toBeTruthy();
  });
});
