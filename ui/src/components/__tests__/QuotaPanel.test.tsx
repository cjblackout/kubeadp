import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import { AgentQuotaPanel } from '../QuotaPanel';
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
