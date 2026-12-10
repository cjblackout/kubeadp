import React from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, { Agent, AgentQuota, QuotaResponse, QuotaSnapshot, QuotaWindow, QuotaEnforcement, engineDisplayName } from '../api/client';

const STALE_MS = 6 * 60 * 60 * 1000;

/** One-line explanation of each enforcement mode. */
export function enforcementExplain(mode: QuotaEnforcement | undefined): string {
  switch (mode) {
    case 'Off':
      return 'Quota is not enforced; jobs are scheduled normally.';
    case 'Audit':
      return 'Quota decisions are recorded but jobs are still scheduled.';
    case 'Warn':
      return 'Jobs are held with a label until they are patched or re-applied.';
    case 'Strict':
      return 'Jobs that would exceed the quota are denied.';
    default:
      return '';
  }
}

const MODE_STYLES: Record<QuotaEnforcement, string> = {
  Off: 'bg-stone-100 text-stone-600 border-stone-200',
  Audit: 'bg-sky-50 text-sky-700 border-sky-200',
  Warn: 'bg-amber-50 text-amber-700 border-amber-200',
  Strict: 'bg-red-50 text-red-700 border-red-200',
};

export const EnforcementBadge: React.FC<{ mode?: QuotaEnforcement }> = ({ mode }) => (
  <span className={`px-2 py-0.5 rounded-full text-[11px] font-medium border ${MODE_STYLES[mode || 'Warn']}`}>
    {mode || 'Warn'}
  </span>
);

/**
 * Allowed-by-pace % for the weekly window: the fraction of the 7-day cycle
 * (ending at resets_at) that has elapsed. Marks where usage "should" be now.
 */
export function weeklyPace(now: number, resetsAt: string): number {
  const end = new Date(resetsAt).getTime();
  if (!Number.isFinite(end)) return 100;
  const total = 7 * 24 * 60 * 60 * 1000;
  const frac = (now - (end - total)) / total;
  return Math.max(0, Math.min(100, frac * 100));
}

/** Age of a snapshot in milliseconds, relative to `now` (no ticking). */
export function snapshotAgeMs(fetchedAt: string, now: number): number {
  return now - new Date(fetchedAt).getTime();
}

/** Deterministic short age for "as of … (…)", computed from a fixed `now`. */
export function formatAgeMs(ms: number): string {
  if (!Number.isFinite(ms)) return '';
  const abs = Math.abs(ms);
  if (abs < 60000) return 'just now';
  const mins = Math.floor(abs / 60000);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(abs / 3600000);
  if (hours < 24) return `${hours}h`;
  const days = Math.floor(abs / 86400000);
  if (days < 30) return `${days}d`;
  return `${Math.floor(days / 30)}mo`;
}

/** Static "resets in ..." text computed from `now` (no ticking timer). */
export function resetCountdown(resetsAt: string, now: number): string {
  const ms = new Date(resetsAt).getTime() - now;
  if (!Number.isFinite(ms)) return 'unknown';
  const future = ms >= 0;
  const abs = Math.abs(ms);
  const mins = Math.floor(abs / 60000);
  const hours = Math.floor(abs / 3600000);
  const days = Math.floor(abs / 86400000);
  const unit = days >= 1 ? `${days}d` : hours >= 1 ? `${hours}h` : `${mins}m`;
  return future ? `resets in ${unit}` : `reset ${unit} ago`;
}

function providerStatusStyle(status: QuotaWindow['provider_status']): string {
  if (status === 'rejected') return 'text-red-700 bg-red-50 border-red-200';
  if (status === 'allowed') return 'text-emerald-700 bg-emerald-50 border-emerald-200';
  return 'text-stone-500 bg-stone-100 border-stone-200';
}

const Bar: React.FC<{
  window: QuotaWindow;
  canUse: number;
  pace?: number;
  now: number;
}> = ({ window: w, canUse, pace, now }) => {
  const used = Math.max(0, Math.min(100, w.used_percent));
  const rejected = w.provider_status === 'rejected';
  const markerTop = Math.max(0, Math.min(100, canUse));
  const paceTop = pace === undefined ? undefined : Math.max(0, Math.min(100, pace));
  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between gap-2 text-xs">
        <span className="font-mono font-medium text-stone-800">
          {w.name}
          {w.group ? <span className="text-stone-400"> · {w.group}</span> : null}
        </span>
        <span className="flex items-center gap-2 font-mono text-stone-600">
          <span>{used}% used</span>
          <span className="text-stone-400">{w.remaining_percent}% left</span>
        </span>
      </div>
      <div
        className="relative h-3 w-full rounded-full bg-stone-100 overflow-visible"
        role="progressbar"
        aria-valuenow={Math.round(used)}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-label={`${w.name} window: ${Math.round(used)} percent used`}
      >
        <div
          className={`h-3 rounded-full ${rejected ? 'bg-red-500' : 'bg-primary-600'}`}
          style={{ width: `${used}%` }}
        />
        {/* can-use marker: what may still be used now */}
        <div
          className="absolute -top-0.5 bottom-[-2px] w-0.5 bg-stone-900"
          style={{ left: `${markerTop}%` }}
          title={`can-use ${canUse}%`}
          aria-hidden="true"
        />
        {paceTop !== undefined && (
          <div
            className="absolute -top-0.5 bottom-[-2px] w-0.5 bg-amber-500"
            style={{ left: `${paceTop}%` }}
            title={`allowed by pace ${Math.round(paceTop)}%`}
            aria-hidden="true"
          />
        )}
      </div>
      <div className="flex items-center justify-between text-[11px] text-stone-400">
        <span>
          {resetCountdown(w.resets_at, now)} · {new Date(w.resets_at).toLocaleString()}
        </span>
        {rejected && (
          <span className="font-medium text-red-600">provider rejected</span>
        )}
      </div>
      <div className="flex items-center gap-4 text-[10px] text-stone-400">
        <span className="flex items-center gap-1">
          <span className="inline-block h-2 w-0.5 bg-stone-900" /> can-use {canUse}%
        </span>
        {paceTop !== undefined && (
          <span className="flex items-center gap-1">
            <span className="inline-block h-2 w-0.5 bg-amber-500" /> pace {Math.round(paceTop)}%
          </span>
        )}
      </div>
    </div>
  );
};

export interface QuotaPanelProps {
  quota: AgentQuota | null;
  loading?: boolean;
  error?: unknown;
  canRefresh?: boolean;
  refreshing?: boolean;
  retryAfter?: number | null;
  onRefresh?: () => void;
  now?: number;
}

/**
 * Presentational provider-quota panel. Pure: age, stale and reset countdowns are
 * computed from `now` (never a ticking timer) so it is deterministic to test.
 */
export const QuotaPanel: React.FC<QuotaPanelProps> = ({
  quota,
  loading = false,
  error,
  canRefresh = false,
  refreshing = false,
  retryAfter = null,
  onRefresh,
  now = Date.now(),
}) => {
  if (loading) {
    return <p className="text-xs text-stone-400">Loading quota...</p>;
  }
  if (error) {
    const message = error instanceof Error ? error.message : String(error);
    return (
      <div role="alert" className="bg-red-50 border border-red-200 rounded-lg p-3 text-xs text-red-700">
        <p className="font-medium">Failed to load quota: {message}</p>
      </div>
    );
  }
  if (!quota) {
    return <p className="text-xs text-stone-400 font-mono">No quota data reported.</p>;
  }

  const snapshots = quota.snapshots ?? [];
  const hasSnapshots = snapshots.length > 0;
  const canUse = quota.decision?.can_use_percent ?? 0;
  const fetchedAt = quota.status?.fetchedAt ?? snapshots[0]?.fetched_at ?? '';
  const ageMs = fetchedAt ? snapshotAgeMs(fetchedAt, now) : NaN;
  const stale = Boolean(quota.decision?.stale) || (Number.isFinite(ageMs) && ageMs > STALE_MS);

  return (
    <div className="px-6 py-5 space-y-4" data-testid="quota-panel">
      <div className="flex items-center justify-between gap-3 flex-wrap">
        <div className="flex items-center gap-2 flex-wrap">
          <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
            Provider Quota
          </h3>
          <EnforcementBadge mode={quota.enforcement} />
          <span className="text-[11px] text-stone-500">{enforcementExplain(quota.enforcement)}</span>
        </div>
        {canRefresh && (
          <button
            type="button"
            onClick={onRefresh}
            disabled={refreshing}
            className="px-2.5 py-1 text-xs text-stone-600 bg-stone-100 hover:bg-stone-200 rounded font-medium transition-colors disabled:opacity-60 flex items-center gap-1.5"
          >
            {refreshing ? (
              <>
                <span className="inline-block h-3 w-3 rounded-full border-2 border-stone-400 border-t-transparent animate-spin" />
                Refreshing...
              </>
            ) : (
              'Refresh'
            )}
          </button>
        )}
      </div>

      {retryAfter != null && (
        <p role="status" className="text-[11px] text-amber-700">
          Rate limited — try again in {retryAfter}s.
        </p>
      )}

      {hasSnapshots && (
        <div className="flex items-center gap-3 flex-wrap text-[11px] text-stone-500">
          <span>
            as of {new Date(fetchedAt).toLocaleString()}
            {Number.isFinite(ageMs) ? ` (${formatAgeMs(ageMs)})` : ''}
          </span>
          {stale && (
            <span role="status" className="px-2 py-0.5 rounded-full bg-amber-50 text-amber-700 border border-amber-200 font-medium">
              stale — older than 6h
            </span>
          )}
        </div>
      )}

      {!hasSnapshots ? (
        <p className="text-xs text-stone-400 font-mono">
          No provider quota snapshot reported. See the worker quota buckets below.
        </p>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          {snapshots.map((snap, idx) => (
            <SnapshotCard key={`${snap.engine}-${idx}`} snap={snap} canUse={canUse} now={now} />
          ))}
        </div>
      )}

      {hasSnapshots && quota.status && (
        <div className="bg-stone-50 border border-stone-200 rounded-lg p-3 text-xs space-y-2">
          <div className="font-medium text-stone-700 uppercase tracking-wider text-[11px]">
            Last decision
          </div>
          {quota.status.lastDecision ? (
            <div className="flex items-center gap-2 flex-wrap">
              <span
                className={
                  quota.status.lastDecision.allowed
                    ? 'text-emerald-700 font-medium'
                    : 'text-red-700 font-medium'
                }
              >
                {quota.status.lastDecision.allowed ? 'allowed' : quota.status.lastDecision.wouldDeny ? 'would deny' : 'denied'}
              </span>
              {quota.status.lastDecision.reason && (
                <span className="text-stone-600">{quota.status.lastDecision.reason}</span>
              )}
              <span className="text-stone-400">at {new Date(quota.status.lastDecision.time).toLocaleString()}</span>
            </div>
          ) : (
            <p className="text-stone-400">No decision recorded yet.</p>
          )}
          <div className="flex items-center gap-4 font-mono text-stone-600">
            <span title="audit would-deny">audit would-deny: {quota.status.auditWouldDenyCount}</span>
            <span title="held">held: {quota.status.holdCount}</span>
            <span title="denied">denied: {quota.status.denyCount}</span>
          </div>
        </div>
      )}
    </div>
  );
};

const SnapshotCard: React.FC<{ snap: QuotaSnapshot; canUse: number; now: number }> = ({ snap, canUse, now }) => {
  const bars = snap.windows.filter((w) => w.name === 'five_hour' || w.name === 'weekly');
  const providerWindows = snap.windows.filter((w) =>
    w.name === 'requests_per_minute' || w.name === 'tokens_per_minute' || w.name === 'budget'
  );
  const sourceLabel = snap.source === 'none' ? 'not measurable' : snap.source;
  return (
    <div className="bg-stone-50 border border-stone-200 rounded-lg p-3 space-y-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-mono font-semibold text-stone-800">{engineDisplayName(snap.engine)}</span>
        <span className="flex items-center gap-1.5">
          <span className="px-1.5 py-0.5 rounded bg-stone-200/60 text-[10px] text-stone-600">
            {sourceLabel}
          </span>
          <span className="px-1.5 py-0.5 rounded bg-stone-100 text-[10px] text-stone-500">
            via {snap.via}
          </span>
        </span>
      </div>
      {snap.note && <p className="text-[11px] text-stone-400 italic">{snap.note}</p>}
      {bars.length === 0 && providerWindows.length === 0 && (
        <p className="text-[11px] text-stone-400">No spend windows.</p>
      )}
      {bars.map((w) => (
        <Bar
          key={w.name}
          window={w}
          canUse={canUse}
          now={now}
          pace={w.name === 'weekly' ? weeklyPace(now, w.resets_at) : undefined}
        />
      ))}
      {providerWindows.length > 0 && (
        <div className="pt-1">
          <div className="text-[11px] font-medium text-stone-500 uppercase tracking-wider mb-1.5">
            Provider limits
          </div>
          <ul className="space-y-1">
            {providerWindows.map((w) => (
              <li
                key={w.name}
                className={`flex items-center justify-between gap-2 text-xs rounded ${
                  w.provider_status === 'rejected' ? 'bg-red-50/60 px-2' : ''
                }`}
              >
                <span className="font-mono text-stone-700">
                  {w.name}
                  {w.group ? <span className="text-stone-400"> · {w.group}</span> : null}
                </span>
                <span className="flex items-center gap-2">
                  <span className="font-mono text-stone-600">{w.used_percent}% used</span>
                  <span
                    className={`px-1.5 py-0.5 rounded border text-[10px] ${providerStatusStyle(w.provider_status)}`}
                  >
                    {w.provider_status}
                  </span>
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
};

export interface AgentQuotaPanelProps {
  agent: Agent;
  /** Also show the legacy worker buckets when the provider snapshot is empty. */
  legacyQuota?: QuotaResponse | null;
  legacyLoading?: boolean;
}

/**
 * Data-backed wrapper: loads the agent quota snapshot ONCE (no polling, no
 * refetch-on-focus). The panel only updates after an explicit Refresh click,
 * which POSTs /quota/refresh and replaces the cached snapshot.
 */
export const AgentQuotaPanel: React.FC<AgentQuotaPanelProps> = ({ agent, legacyQuota, legacyLoading }) => {
  const queryClient = useQueryClient();
  const key = ['agent-quota-panel', agent.namespace, agent.name];
  const { data: quota, isLoading, error } = useQuery({
    queryKey: key,
    queryFn: () => api.getAgentQuota(agent.namespace, agent.name),
    enabled: true,
    refetchOnWindowFocus: false,
    refetchOnMount: false,
  });

  const [retryAfter, setRetryAfter] = React.useState<number | null>(null);
  const [refreshError, setRefreshError] = React.useState<string | null>(null);

  const refreshMutation = useMutation({
    mutationFn: () => api.refreshAgentQuota(agent.namespace, agent.name),
    onMutate: () => {
      setRetryAfter(null);
      setRefreshError(null);
    },
    onSuccess: (fresh) => {
      // POST then replace: swap in the fresh snapshot without issuing a new GET.
      queryClient.setQueryData(key, fresh);
    },
    onError: (err: unknown) => {
      const status = (err as { status?: number })?.status;
      if (status === 429) {
        const ra = (err as { retryAfter?: number })?.retryAfter;
        setRetryAfter(typeof ra === 'number' ? ra : 5);
        return;
      }
      setRefreshError(err instanceof Error ? err.message : 'Failed to refresh provider quota');
    },
  });

  const autoRefreshedKeyRef = React.useRef<string | null>(null);
  const agentKey = `${agent.namespace}/${agent.name}`;
  const supportsQuotaRefresh =
    (agent.workerStatus?.capabilities as Record<string, unknown> | undefined)?.quota !== false;

  React.useEffect(() => {
    if (!supportsQuotaRefresh) return;
    if (autoRefreshedKeyRef.current === agentKey) return;
    autoRefreshedKeyRef.current = agentKey;
    refreshMutation.mutate();
  }, [agentKey, supportsQuotaRefresh]);

  return (
    <div>
      {refreshError && (
        <div className="mx-6 mt-4 rounded-lg bg-red-50 border border-red-200 px-3 py-2 text-xs text-red-700">
          {refreshError}
        </div>
      )}
      <QuotaPanel
        quota={quota ?? null}
        loading={isLoading}
        error={error}
        canRefresh
        refreshing={refreshMutation.isPending}
        retryAfter={retryAfter}
        onRefresh={() => refreshMutation.mutate()}
      />
      {quota && (!quota.snapshots || quota.snapshots.length === 0) && (
        <div className="px-6 pb-5 -mt-2 space-y-2">
          <div className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
            Worker Quota &amp; Rate Limits
          </div>
          {legacyLoading ? (
            <p className="text-xs text-stone-400">Loading quota...</p>
          ) : legacyQuota?.buckets && legacyQuota.buckets.length > 0 ? (
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              {legacyQuota.buckets.map((entry) => (
                <div key={entry.name} className="bg-stone-50 border border-stone-200 rounded-lg p-3">
                  <div className="flex items-center justify-between gap-3 mb-1">
                    <span className="text-xs font-medium text-stone-800 font-mono">{entry.name}</span>
                    {entry.remaining !== undefined && entry.limit !== undefined && (
                      <span className="text-xs font-mono text-stone-600 font-semibold">
                        {entry.remaining} / {entry.limit}
                      </span>
                    )}
                  </div>
                  {entry.percent !== undefined && (
                    <p className="text-[11px] text-stone-400">{entry.percent.toFixed(0)}% used</p>
                  )}
                </div>
              ))}
            </div>
          ) : (
            <p className="text-xs text-stone-400 font-mono">No active quota limits or groups reported.</p>
          )}
        </div>
      )}
    </div>
  );
};
