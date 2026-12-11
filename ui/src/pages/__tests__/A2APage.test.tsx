import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import A2APage from '../A2APage';
import { a2aApi } from '../../api/client';

vi.mock('../../contexts/NamespaceContext', () => ({
  useNamespace: () => ({ namespace: 'default', setNamespace: vi.fn() }),
}));

vi.mock('../../api/client', () => ({
  a2aApi: {
    getDirectory: vi.fn(),
    listPolicies: vi.fn(),
    createPolicy: vi.fn(),
    updatePolicy: vi.fn(),
    deletePolicy: vi.fn(),
    getAudit: vi.fn(),
  },
}));

describe('A2APage', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(a2aApi.getDirectory).mockResolvedValue({
      entries: [
        {
          agent_id: 'orch-1',
          namespace: 'default',
          role: 'orchestrator',
          principal_kind: 'agent',
          team: 'alpha',
          status: 'active',
        },
      ],
    });
    vi.mocked(a2aApi.listPolicies).mockResolvedValue({
      items: [
        {
          name: 'allow-alpha',
          namespace: 'default',
          ready: true,
          bundleRevision: 3,
          spec: {
            rules: [
              {
                name: 'allow-send',
                effect: 'Allow',
                actions: ['send', 'reply'],
              },
            ],
          },
        },
      ],
      total: 1,
    });
    vi.mocked(a2aApi.getAudit).mockResolvedValue({
      rows: [],
      total: 0,
      truncated: false,
    });
  });

  it('renders directory entries on initial load', async () => {
    render(
      <MemoryRouter>
        <A2APage />
      </MemoryRouter>
    );

    await waitFor(() => {
      expect(screen.getByText('orch-1')).toBeInTheDocument();
    });
    expect(screen.getByText('alpha')).toBeInTheDocument();
  });

  it('switches to Policies tab and shows Ready policy', async () => {
    render(
      <MemoryRouter>
        <A2APage />
      </MemoryRouter>
    );

    fireEvent.click(screen.getByRole('button', { name: /Policies/i }));
    await waitFor(() => {
      expect(screen.getByText('allow-alpha')).toBeInTheDocument();
    });
    expect(screen.getByText('Ready')).toBeInTheDocument();
  });

  it('switches to Audit tab and shows "Audit is off" when empty', async () => {
    render(
      <MemoryRouter>
        <A2APage />
      </MemoryRouter>
    );

    fireEvent.click(screen.getByRole('button', { name: /Audit/i }));
    await waitFor(() => {
      expect(screen.getByText('Audit is off')).toBeInTheDocument();
    });
  });
});
