import { describe, it, expect, vi, beforeEach } from 'vitest';
import { waitFor } from '@testing-library/react';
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

  it('triggers exactly one automatic quota refresh on mount and none on re-render', async () => {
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

    const { rerender } = renderWithProviders(<AgentQuotaPanel agent={baseAgent} />);

    await waitFor(() => {
      expect(refreshSpy).toHaveBeenCalledTimes(1);
    });

    rerender(<AgentQuotaPanel agent={{ ...baseAgent }} />);
    expect(refreshSpy).toHaveBeenCalledTimes(1);
  });
});
