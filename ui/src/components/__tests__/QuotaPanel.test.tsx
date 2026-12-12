import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import { AgentQuotaPanel, QuotaPanel } from '../QuotaPanel';
import api, { type Agent } from '../../api/client';

const baseAgent: Agent = {
  name: 'test-agent',
  namespace: 'default',
  workspaceDir: '/workspace',
  contextsCount: 0,
  credentialsCount: 0,
  skillsCount: 0,
  pluginsCount: 0,
  createdAt: '2026-01-01T00:00:00Z',
};

describe('AgentQuotaPanel', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('loads the snapshot once on mount without an automatic refresh', async () => {
    const getSpy = vi.spyOn(api, 'getAgentQuota').mockResolvedValue({
      engine: 'antigravity',
      fetchedAt: '2026-01-01T00:00:00Z',
      buckets: [],
    } as any);
    const refreshSpy = vi.spyOn(api, 'refreshAgentQuota').mockResolvedValue({
      engine: 'antigravity',
      fetchedAt: '2026-01-01T00:00:01Z',
      buckets: [],
    } as any);

    const { rerender } = renderWithProviders(<AgentQuotaPanel agent={baseAgent} />);

    await waitFor(() => {
      expect(getSpy).toHaveBeenCalledTimes(1);
    });
    // The panel must not POST /quota/refresh on its own; only an explicit click does.
    expect(refreshSpy).not.toHaveBeenCalled();

    rerender(<AgentQuotaPanel agent={{ ...baseAgent }} />);
    expect(refreshSpy).not.toHaveBeenCalled();
    expect(getSpy).toHaveBeenCalledTimes(1);
  });

  it('refreshes only when the Refresh button is clicked', async () => {
    vi.spyOn(api, 'getAgentQuota').mockResolvedValue({
      engine: 'antigravity',
      fetchedAt: '2026-01-01T00:00:00Z',
      buckets: [],
    } as any);
    const refreshSpy = vi.spyOn(api, 'refreshAgentQuota').mockResolvedValue({
      engine: 'antigravity',
      fetchedAt: '2026-01-01T00:00:01Z',
      buckets: [],
    } as any);

    renderWithProviders(<AgentQuotaPanel agent={baseAgent} />);

    const button = await screen.findByRole('button', { name: 'Refresh' });
    expect(refreshSpy).not.toHaveBeenCalled();
    button.click();
    await waitFor(() => {
      expect(refreshSpy).toHaveBeenCalledTimes(1);
    });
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
    expect(screen.getByText('Within Pace')).toBeTruthy();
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
    expect(screen.getByText('Within Pace')).toBeTruthy();
    expect(screen.queryByText('Stale')).toBeNull();
    expect(screen.queryByText('Resets')).toBeNull();
  });
});
