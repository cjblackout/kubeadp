import { describe, it, expect } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { ToastProvider } from '../../contexts/ToastContext';
import {
  QuotaPanel,
  AgentQuotaPanel,
  weeklyPace,
  resetCountdown,
  snapshotAgeMs,
  enforcementExplain,
} from '../QuotaPanel';
import { mockAgentQuota } from '../../mocks/data';
import { Agent, AgentQuota } from '../../api/client';

// The mock snapshot's fetched_at / status.fetchedAt is 2026-12-01T00:00:00Z.
const FRESH_NOW = Date.parse('2026-12-01T01:00:00Z'); // 1h after
const STALE_NOW = Date.parse('2026-12-01T10:00:00Z'); // 10h after

function presentationalRender(props: Partial<{
  quota: AgentQuota;
  now: number;
  canRefresh: boolean;
  onRefresh: () => void;
  retryAfter: number | null;
  loading: boolean;
}> = {}) {
  return render(<QuotaPanel quota={mockAgentQuota as AgentQuota} now={FRESH_NOW} {...props} />);
}

describe('QuotaPanel (presentational)', () => {
  it('renders the enforcement badge with its one-line explanation', () => {
    presentationalRender();
    expect(screen.getByText('Warn')).toBeInTheDocument();
    expect(screen.getByText(/held with a label/)).toBeInTheDocument();
  });

  it('renders five_hour and weekly as progress bars with the correct used/remaining math', () => {
    presentationalRender();
    // aria-valuenow reflects used_percent
    expect(screen.getByRole('progressbar', { name: /five_hour.*62 percent used/i })).toHaveAttribute('aria-valuenow', '62');
    expect(screen.getByRole('progressbar', { name: /weekly.*45 percent used/i })).toHaveAttribute('aria-valuenow', '45');
    expect(screen.getByText('62% used')).toBeInTheDocument();
    expect(screen.getByText('38% left')).toBeInTheDocument();
    expect(screen.getByText('45% used')).toBeInTheDocument();
    expect(screen.getByText('55% left')).toBeInTheDocument();
  });

  it('renders a can-use marker label and a pace marker only for the weekly window', () => {
    presentationalRender();
    // can-use legend appears (canUse = 0) — both bars carry it
    expect(screen.getAllByText('can-use 0%').length).toBeGreaterThanOrEqual(1);
    // weekly has a pace legend; five_hour does not
    const pace = screen.getByText(/pace \d+%/);
    expect(pace).toBeInTheDocument();
  });

  it('shows "as of" with the deterministic age and does NOT flag a 1h-old snapshot as stale', () => {
    presentationalRender({ now: FRESH_NOW });
    expect(screen.getByText(/as of/)).toBeInTheDocument();
    expect(screen.getByText(/\(1h\)/)).toBeInTheDocument();
    expect(screen.queryByText(/stale/i)).not.toBeInTheDocument();
  });

  it('flags a snapshot older than 6h as stale', () => {
    presentationalRender({ now: STALE_NOW });
    expect(screen.getByText(/stale — older than 6h/)).toBeInTheDocument();
    expect(screen.getByText(/\(10h\)/)).toBeInTheDocument();
  });

  it('highlights a rejected provider window and lists the provider limits separately', () => {
    presentationalRender();
    // provider limits appear in the secondary list (not bars)
    expect(screen.getByText('Provider limits')).toBeInTheDocument();
    expect(screen.getByText('requests_per_minute')).toBeInTheDocument();
    // the rejected window is flagged with a status badge and a red row highlight
    expect(screen.getByText('rejected')).toBeInTheDocument();
    const rpmRow = screen.getByText('requests_per_minute').closest('li');
    expect(rpmRow?.className).toContain('bg-red-50');
  });

  it('renders the source badge (native) + via, and the spend-only snapshot note', () => {
    presentationalRender();
    expect(screen.getByText('native')).toBeInTheDocument();
    // both snapshots report via passive
    expect(screen.getAllByText('via passive').length).toBe(2);
    // spend-only snapshot (antigravity, source none) shows its note
    expect(screen.getByText('not measurable')).toBeInTheDocument();
    expect(screen.getByText('no upstream limit reported')).toBeInTheDocument();
  });

  it('renders the last decision and the audit/held/denied counters', () => {
    presentationalRender();
    expect(screen.getByText('Last decision')).toBeInTheDocument();
    expect(screen.getByText(/would deny/)).toBeInTheDocument();
    expect(screen.getByText(/audit would-deny: 3/)).toBeInTheDocument();
    expect(screen.getByText(/held: 2/)).toBeInTheDocument();
    expect(screen.getByText(/denied: 0/)).toBeInTheDocument();
  });

  it('shows the retry message when rate limited', () => {
    presentationalRender({ canRefresh: true, onRefresh: () => {}, retryAfter: 5 });
    expect(screen.getByText(/try again in 5s/)).toBeInTheDocument();
  });

  it('shows the legacy-buckets hint when there is no provider snapshot', () => {
    const empty: AgentQuota = {
      enforcement: 'Warn',
      snapshots: [],
      decision: { mode: 'Warn', allowed: true, would_deny: false, reasons: [], can_use_percent: 100, stale: false, refreshed: false },
      status: { canUsePercent: 100, auditWouldDenyCount: 0, denyCount: 0, holdCount: 0, fetchedAt: '2026-12-01T00:00:00Z' },
    };
    presentationalRender({ quota: empty });
    expect(screen.getByText(/No provider quota snapshot reported/)).toBeInTheDocument();
  });
});

describe('QuotaPanel helpers', () => {
  it('weeklyPace maps the position in the 7-day cycle ending at resets_at', () => {
    const resets = Date.parse('2026-12-06T00:00:00Z');
    // at the very start of the cycle (resets - 7d) pace is ~0
    expect(weeklyPace(resets - 7 * 86400000, '2026-12-06T00:00:00Z')).toBeCloseTo(0, 5);
    // at reset time pace is 100
    expect(weeklyPace(resets, '2026-12-06T00:00:00Z')).toBe(100);
    // midway is ~50
    expect(weeklyPace(resets - 3.5 * 86400000, '2026-12-06T00:00:00Z')).toBeCloseTo(50, 5);
  });

  it('resetCountdown renders a static countdown from now', () => {
    const now = Date.parse('2026-12-01T00:00:00Z');
    expect(resetCountdown('2026-12-01T01:00:00Z', now)).toBe('resets in 1h');
    expect(resetCountdown('2026-12-03T00:00:00Z', now)).toBe('resets in 2d');
    expect(resetCountdown('2026-11-30T00:00:00Z', now)).toBe('reset 1d ago');
  });

  it('snapshotAgeMs measures age relative to now', () => {
    expect(snapshotAgeMs('2026-12-01T00:00:00Z', STALE_NOW)).toBe(10 * 3600000);
  });

  it('enforcementExplain gives one line per mode', () => {
    expect(enforcementExplain('Off')).toMatch(/not enforced/);
    expect(enforcementExplain('Audit')).toMatch(/recorded/);
    expect(enforcementExplain('Warn')).toMatch(/held/);
    expect(enforcementExplain('Strict')).toMatch(/denied/);
  });
});

function dataBackedRender(agent: Agent) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <AgentQuotaPanel agent={agent} />
      </ToastProvider>
    </QueryClientProvider>
  );
}

describe('AgentQuotaPanel (data-backed: load once, refresh only on click)', () => {
  const agent: Agent = {
    name: 'opencode-agent',
    namespace: 'default',
    workspaceDir: '/workspace',
    contextsCount: 0,
    credentialsCount: 0,
    skillsCount: 0,
    pluginsCount: 0,
    createdAt: '2026-01-01T00:00:00Z',
    serverStatus: { ready: true, suspended: false },
  };

  it('loads the snapshot exactly once and does NOT re-fetch without a click', async () => {
    let getCalls = 0;
    let refreshCalls = 0;
    server.use(
      http.get('/api/v1/namespaces/:namespace/agents/:name/quota', () => {
        getCalls += 1;
        return HttpResponse.json(mockAgentQuota);
      }),
      http.post('/api/v1/namespaces/:namespace/agents/:name/quota/refresh', () => {
        refreshCalls += 1;
        return HttpResponse.json(mockAgentQuota);
      }),
    );

    dataBackedRender(agent);

    await waitFor(() => expect(screen.getByTestId('quota-panel')).toBeInTheDocument());
    expect(getCalls).toBeGreaterThan(0);
    const afterInitial = getCalls;

    // Let any (nonexistent) polling settle — without a click the GET count must not move.
    await new Promise((r) => setTimeout(r, 300));
    expect(getCalls).toBe(afterInitial);
    expect(refreshCalls).toBe(0);

    server.resetHandlers();
  });

  it('POSTs to /quota/refresh only when the Refresh button is clicked', async () => {
    let getCalls = 0;
    let refreshCalls = 0;
    server.use(
      http.get('/api/v1/namespaces/:namespace/agents/:name/quota', () => {
        getCalls += 1;
        return HttpResponse.json(mockAgentQuota);
      }),
      http.post('/api/v1/namespaces/:namespace/agents/:name/quota/refresh', () => {
        refreshCalls += 1;
        return HttpResponse.json(mockAgentQuota);
      }),
    );

    dataBackedRender(agent);
    await waitFor(() => expect(screen.getByText('Refresh')).toBeInTheDocument());

    const before = getCalls;
    fireEvent.click(screen.getByText('Refresh'));
    await waitFor(() => expect(refreshCalls).toBe(1));
    // The refresh is strictly a POST-then-replace: no second GET is ever issued.
    expect(getCalls).toBe(before);

    server.resetHandlers();
  });

  it('shows the Retry-After message when the refresh is 429 rate limited', async () => {
    server.use(
      http.get('/api/v1/namespaces/:namespace/agents/:name/quota', () => HttpResponse.json(mockAgentQuota)),
      http.post('/api/v1/namespaces/:namespace/agents/:name/quota/refresh', () =>
        HttpResponse.json({ error: 'quota refresh rate limited' }, { status: 429, headers: { 'Retry-After': '5' } })
      ),
    );

    dataBackedRender(agent);
    await waitFor(() => expect(screen.getByText('Refresh')).toBeInTheDocument());

    fireEvent.click(screen.getByText('Refresh'));
    await waitFor(() => expect(screen.getByText(/try again in 5s/)).toBeInTheDocument());

    server.resetHandlers();
  });
});
