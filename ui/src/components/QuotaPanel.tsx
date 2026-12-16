import React from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, {
  Agent,
  AgentQuota,
  QuotaResponse,
  QuotaSnapshot,
  QuotaWindow,
  QuotaEnforcement,
} from '../api/client';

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
      return 'Jobs that exceed the quota are denied.';
    default:
      return '';
  }
}

const MODE_STYLES: Record<QuotaEnforcement, string> = {
  Off: 'bg-stone-100 text-stone-700 dark:bg-stone-800 dark:text-stone-300',
  Audit: 'bg-sky-100 text-sky-800 dark:bg-sky-900/40 dark:text-sky-300',
  Warn: 'bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-300',
  Strict: 'bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-300',
};

export const EnforcementBadge: React.FC<{ mode?: QuotaEnforcement }> = ({ mode }) => (
  <span
    className={`inline-block px-2 py-0.5 rounded text-xs font-semibold whitespace-nowrap ${
      MODE_STYLES[mode || 'Off']
    }`}
  >
    {mode || 'Off'}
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

/** Deterministic short age, computed from a fixed `now`. */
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

function isWindowExpired(resetsAt: string, now: number): boolean {
  if (!resetsAt) return false;
  const t = new Date(resetsAt).getTime();
  return Number.isFinite(t) && t < now;
}

export function isSnapshotStale(snap: QuotaSnapshot | undefined, now: number): boolean {
  if (!snap || !snap.fetched_at) return true;
  if (snapshotAgeMs(snap.fetched_at, now) > STALE_MS) return true;
  return (snap.windows || []).some((w) => isWindowExpired(w.resets_at, now));
}

function formatSourceLabel(snap?: QuotaSnapshot): string {
  if (!snap) return 'Unknown';
  const src = (snap.source || '').toLowerCase();
  const via = (snap.via || '').toLowerCase();
  if (src === 'native' && via === 'probe') return 'Native Probe';
  if (src === 'native' && via === 'passive') return 'Native Passive';
  if (src === 'headers' || via === 'tap') return 'Header Tap';
  if (src === 'ledger') return 'Usage Ledger';
  if (src) return src.charAt(0).toUpperCase() + src.slice(1);
  return 'Unknown';
}

function formatWindowTitle(name: string): string {
  switch (name) {
    case 'weekly':
      return 'Weekly Limit';
    case 'weekly_opus':
      return 'Weekly Opus Limit';
    case 'weekly_sonnet':
      return 'Weekly Sonnet Limit';
    case 'weekly_oauth_apps':
      return 'Weekly OAuth Apps';
    case 'extra_usage':
      return 'Extra Usage';
    case 'five_hour':
      return 'Five-Hour Limit';
    case 'requests_per_minute':
      return 'Requests / Min';
    case 'tokens_per_minute':
      return 'Tokens / Min';
    case 'budget':
      return 'Budget';
    default:
      return name
        .split('_')
        .map((p) => (p ? p[0].toUpperCase() + p.slice(1) : p))
        .join(' ');
  }
}

function formatWindowDuration(name: string): string {
  switch (name) {
    case 'five_hour':
      return '5 Hours';
    case 'weekly':
    case 'weekly_opus':
    case 'weekly_sonnet':
    case 'weekly_oauth_apps':
      return '7 Days';
    case 'extra_usage':
      return 'Monthly';
    case 'requests_per_minute':
    case 'tokens_per_minute':
      return '1 Minute';
    default:
      return 'Window';
  }
}

function formatTimestamp(iso: string | undefined): string {
  if (!iso) return 'Never';
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime())) return iso;
  return d.toLocaleString(undefined, {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  });
}

type LimitStatus = {
  label: 'Within Pace' | 'Available' | 'Near Limit' | 'Limit Reached' | 'Stale';
  badgeClass: string;
  barClass: string;
};

function getLimitStatus(w: QuotaWindow, stale: boolean, pace: number | undefined, now: number): LimitStatus {
  if (stale || isWindowExpired(w.resets_at, now)) {
    return {
      label: 'Stale',
      badgeClass: 'text-amber-800 bg-amber-100 dark:text-amber-300 dark:bg-amber-900/40',
      barClass: 'bg-amber-500 dark:bg-amber-400',
    };
  }
  if (w.provider_status === 'rejected' || w.remaining_percent <= 0) {
    return {
      label: 'Limit Reached',
      badgeClass: 'text-red-800 bg-red-100 dark:text-red-300 dark:bg-red-900/40',
      barClass: 'bg-red-700 dark:bg-red-500',
    };
  }
  const overPace = pace !== undefined && w.used_percent > pace;
  if (w.remaining_percent <= 15 || overPace) {
    return {
      label: 'Near Limit',
      badgeClass: 'text-amber-800 bg-amber-100 dark:text-amber-300 dark:bg-amber-900/40',
      barClass: 'bg-amber-500 dark:bg-amber-400',
    };
  }
  if (w.name === 'weekly') {
    return {
      label: 'Within Pace',
      badgeClass: 'text-emerald-800 bg-emerald-100 dark:text-emerald-300 dark:bg-emerald-900/40',
      barClass: 'bg-emerald-700 dark:bg-emerald-500',
    };
  }
  return {
    label: 'Available',
    badgeClass: 'text-emerald-800 bg-emerald-100 dark:text-emerald-300 dark:bg-emerald-900/40',
    barClass: 'bg-emerald-700 dark:bg-emerald-500',
  };
}

const LimitRow: React.FC<{
  window: QuotaWindow;
  stale: boolean;
  now: number;
}> = ({ window: w, stale, now }) => {
  const used = Math.max(0, Math.min(100, Math.round(w.used_percent)));
  const remaining = Math.max(0, Math.min(100, Math.round(w.remaining_percent)));
  const pace = w.name === 'weekly' && w.resets_at ? weeklyPace(now, w.resets_at) : undefined;
  const paceRounded = pace !== undefined ? Math.max(0, Math.min(100, Math.round(pace))) : undefined;
  const status = getLimitStatus(w, stale, pace, now);
  const title = formatWindowTitle(w.name);

  return (
    <div className="p-3.5 border-t border-stone-200 dark:border-stone-700 flex flex-col gap-2.5">
      <div className="flex items-center justify-between gap-2">
        <h3 className="m-0 text-sm font-semibold text-stone-900 dark:text-stone-100">{title}</h3>
        <span
          className={`inline-block px-2 py-0.5 rounded text-xs font-semibold whitespace-nowrap ${status.badgeClass}`}
        >
          {status.label}
        </span>
      </div>

      <div
        role="progressbar"
        aria-valuenow={used}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-label={`${w.name} window: ${used} percent used`}
        className="relative h-2 w-full rounded bg-stone-200 dark:bg-stone-700"
      >
        <div className={`h-2 rounded ${status.barClass}`} style={{ width: `${used}%` }} />
        {paceRounded !== undefined && (
          <div
            aria-hidden="true"
            className="absolute -top-[3px] w-0.5 h-3.5 bg-stone-900 dark:bg-stone-100"
            style={{ left: `${paceRounded}%` }}
            title={`Pace Target ${paceRounded}%`}
          />
        )}
      </div>

      <div className="grid grid-cols-3 gap-2">
        <div className="flex flex-col gap-0.5">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-stone-500 dark:text-stone-400">
            Used
          </span>
          <span className="text-sm font-semibold text-stone-900 dark:text-stone-100">{used}%</span>
        </div>
        <div className="flex flex-col gap-0.5">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-stone-500 dark:text-stone-400">
            Remaining
          </span>
          <span className="text-sm font-semibold text-stone-900 dark:text-stone-100">{remaining}%</span>
        </div>
        <div className="flex flex-col gap-0.5">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-stone-500 dark:text-stone-400">
            {paceRounded !== undefined ? 'Pace Target' : 'Window'}
          </span>
          <span className="text-sm font-semibold text-stone-900 dark:text-stone-100">
            {paceRounded !== undefined ? `${paceRounded}%` : formatWindowDuration(w.name)}
          </span>
        </div>
      </div>

      {w.resets_at && (
        <div className="flex items-center justify-between gap-2">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-stone-500 dark:text-stone-400">
            Resets
          </span>
          <span className="text-[13px] text-stone-700 dark:text-stone-300">
            {formatTimestamp(w.resets_at)} ({resetCountdown(w.resets_at, now)})
          </span>
        </div>
      )}
    </div>
  );
};

export interface QuotaPanelProps {
  quota: AgentQuota | null | undefined;
  loading?: boolean;
  error?: unknown;
  canRefresh?: boolean;
  refreshing?: boolean;
  retryAfter?: number | null;
  onRefresh?: () => void;
  now?: number;
}

export const QuotaPanel: React.FC<QuotaPanelProps> = ({
  quota,
  loading,
  error,
  canRefresh,
  refreshing,
  retryAfter,
  onRefresh,
  now: nowProp,
}) => {
  const now = nowProp ?? Date.now();

  const header = (
    <div className="flex items-center justify-between gap-3">
      <h2 className="m-0 text-lg font-bold text-stone-900 dark:text-stone-100">
        Provider Quota
      </h2>
      {canRefresh && onRefresh && (
        <div className="flex items-center gap-2">
          {retryAfter !== null && retryAfter !== undefined && retryAfter > 0 && (
            <span className="text-xs text-amber-700 dark:text-amber-300">
              Retry in {retryAfter}s
            </span>
          )}
          <button
            type="button"
            onClick={onRefresh}
            disabled={Boolean(refreshing)}
            className="h-11 px-4 rounded-md text-sm font-semibold bg-white dark:bg-stone-900 border border-stone-300 dark:border-stone-600 text-stone-900 dark:text-stone-100 hover:bg-stone-50 dark:hover:bg-stone-800 disabled:opacity-50 cursor-pointer inline-flex items-center gap-2"
          >
            {refreshing && (
              <span
                aria-hidden="true"
                className="inline-block h-3.5 w-3.5 animate-spin rounded-full border-2 border-stone-400 border-t-transparent"
              />
            )}
            {refreshing ? 'Refreshing...' : 'Refresh'}
          </button>
        </div>
      )}
    </div>
  );

  if (loading && !quota) {
    return (
      <div
        data-testid="quota-panel"
        className="p-4 flex flex-col gap-4 bg-stone-50 dark:bg-stone-950/40"
      >
        {header}
        <div className="text-sm text-stone-500 dark:text-stone-400">
          Loading provider quota...
        </div>
      </div>
    );
  }
  if (error && !quota) {
    const msg = error instanceof Error ? error.message : String(error);
    return (
      <div
        data-testid="quota-panel"
        className="p-4 flex flex-col gap-4 bg-stone-50 dark:bg-stone-950/40"
      >
        {header}
        <div
          role="alert"
          className="rounded-md bg-red-50 dark:bg-red-900/30 border border-red-200 dark:border-red-800 px-3 py-2 text-xs text-red-700 dark:text-red-300"
        >
          {msg}
        </div>
      </div>
    );
  }

  const snapshots = quota?.snapshots || [];
  const primarySnap = snapshots[0];
  const anyStale =
    Boolean(quota?.decision?.stale) || snapshots.some((s) => isSnapshotStale(s, now));
  const enforcement = quota?.enforcement || 'Off';

  let decisionLabel = 'Allowed';
  let decisionClass = 'text-emerald-800 bg-emerald-100 dark:text-emerald-300 dark:bg-emerald-900/40';
  if (quota?.decision) {
    if (!quota.decision.allowed) {
      decisionLabel = enforcement === 'Warn' ? 'Held' : 'Denied';
      decisionClass =
        enforcement === 'Warn'
          ? 'text-amber-800 bg-amber-100 dark:text-amber-300 dark:bg-amber-900/40'
          : 'text-red-800 bg-red-100 dark:text-red-300 dark:bg-red-900/40';
    } else if (anyStale) {
      decisionLabel = 'Stale';
      decisionClass = 'text-amber-800 bg-amber-100 dark:text-amber-300 dark:bg-amber-900/40';
    }
  } else if (anyStale && snapshots.length > 0) {
    decisionLabel = 'Stale';
    decisionClass = 'text-amber-800 bg-amber-100 dark:text-amber-300 dark:bg-amber-900/40';
  }

  const status = quota?.status;
  const holdCount = status?.holdCount ?? 0;
  const denyCount = status?.denyCount ?? 0;
  const auditCount = status?.auditWouldDenyCount ?? 0;
  const hasAuditCounts = holdCount > 0 || denyCount > 0 || auditCount > 0;
  const decisionReasons = quota?.decision?.reasons?.filter(Boolean) || [];

  // Group windows by model group, preserving order and snapshot notes.
  const groups: Array<{
    name: string;
    stale: boolean;
    notes: string[];
    windows: QuotaWindow[];
  }> = [];
  const groupIndex = new Map<string, number>();
  for (const snap of snapshots) {
    const snapStale = isSnapshotStale(snap, now);
    const snapNote = snap.note?.trim() || '';
    for (const w of snap.windows || []) {
      const groupName = w.group || snap.account_key || 'Default';
      const idx = groupIndex.get(groupName);
      if (idx === undefined) {
        groupIndex.set(groupName, groups.length);
        groups.push({
          name: groupName,
          stale: snapStale,
          notes: snapNote ? [snapNote] : [],
          windows: [w],
        });
      } else {
        groups[idx].stale = groups[idx].stale || snapStale;
        if (snapNote && !groups[idx].notes.includes(snapNote)) {
          groups[idx].notes.push(snapNote);
        }
        groups[idx].windows.push(w);
      }
    }
  }
  const orphanNotes =
    groups.length === 0
      ? Array.from(
          new Set(snapshots.map((s) => s.note?.trim()).filter((n): n is string => Boolean(n)))
        )
      : [];

  return (
    <div
      data-testid="quota-panel"
      className="p-4 flex flex-col gap-4 bg-stone-50 dark:bg-stone-950/40"
    >
      {header}

      <div className="border border-stone-200 dark:border-stone-700 rounded-md bg-white dark:bg-stone-900 p-3.5 grid grid-cols-2 sm:grid-cols-4 gap-3.5">
        <div className="flex flex-col gap-1 items-start">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-stone-500 dark:text-stone-400">
            Enforcement
          </span>
          <EnforcementBadge mode={enforcement} />
        </div>
        <div className="flex flex-col gap-1 items-start">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-stone-500 dark:text-stone-400">
            Last Decision
          </span>
          <span
            className={`inline-block px-2 py-0.5 rounded text-xs font-semibold whitespace-nowrap ${decisionClass}`}
          >
            {decisionLabel}
          </span>
        </div>
        <div className="flex flex-col gap-1 items-start">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-stone-500 dark:text-stone-400">
            Source
          </span>
          <span className="inline-block px-2 py-0.5 rounded text-xs font-semibold whitespace-nowrap text-blue-800 bg-blue-100 dark:text-blue-300 dark:bg-blue-900/40">
            {formatSourceLabel(primarySnap)}
          </span>
        </div>
        <div className="flex flex-col gap-0.5">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-stone-500 dark:text-stone-400">
            Last Updated
          </span>
          <span className="text-sm font-semibold text-stone-900 dark:text-stone-100">
            {formatTimestamp(primarySnap?.fetched_at)}
          </span>
        </div>
      </div>

      {(hasAuditCounts || decisionReasons.length > 0) && (
        <div className="border border-stone-200 dark:border-stone-700 rounded-md bg-white dark:bg-stone-900 px-3.5 py-2.5 text-xs text-stone-700 dark:text-stone-300 flex flex-wrap items-center gap-3">
          {holdCount > 0 && <span>Held: {holdCount}</span>}
          {denyCount > 0 && <span>Denied: {denyCount}</span>}
          {auditCount > 0 && <span>Recorded: {auditCount}</span>}
          {decisionReasons.length > 0 && (
            <span className="text-stone-600 dark:text-stone-400">
              {decisionReasons.join('; ')}
            </span>
          )}
        </div>
      )}

      {groups.length === 0 ? (
        <div className="border border-stone-200 dark:border-stone-700 rounded-md bg-white dark:bg-stone-900 p-4 text-sm text-stone-500 dark:text-stone-400 flex flex-col gap-2">
          <span>No provider quota snapshot reported.</span>
          {orphanNotes.map((note, idx) => (
            <div
              key={`orphan-note-${idx}`}
              data-testid="quota-snapshot-note"
              className="rounded-md border border-amber-200 dark:border-amber-800/60 bg-amber-50 dark:bg-amber-900/20 px-3 py-2 text-xs text-amber-800 dark:text-amber-300"
            >
              {note}
            </div>
          ))}
        </div>
      ) : (
        groups.map((group) => (
          <section
            key={group.name}
            className="border border-stone-200 dark:border-stone-700 rounded-md overflow-hidden bg-white dark:bg-stone-900"
          >
            <div className="px-3.5 py-2.5 bg-stone-100 dark:bg-stone-800">
              <h2 className="m-0 text-[13px] font-bold uppercase tracking-wide text-stone-800 dark:text-stone-200">
                {group.name}
              </h2>
            </div>
            {group.notes.map((note, idx) => (
              <div
                key={`note-${idx}`}
                data-testid="quota-snapshot-note"
                className="px-3.5 py-2 border-t border-amber-200 dark:border-amber-800/60 bg-amber-50 dark:bg-amber-900/20 text-xs text-amber-800 dark:text-amber-300"
              >
                {note}
              </div>
            ))}
            {group.windows.map((w, idx) => (
              <LimitRow
                key={`${group.name}-${w.name}-${idx}`}
                window={w}
                stale={group.stale}
                now={now}
              />
            ))}
          </section>
        ))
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
 * Data-backed wrapper: loads the agent quota snapshot and triggers one
 * on-demand refresh when opened (no polling, no refetch-on-focus). Subsequent
 * updates happen on explicit Refresh clicks, which POST /quota/refresh and
 * replace the cached snapshot.
 */
export const AgentQuotaPanel: React.FC<AgentQuotaPanelProps> = ({
  agent,
  legacyQuota,
  legacyLoading,
}) => {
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
  const autoRefreshedKeyRef = React.useRef<string | null>(null);

  const refreshMutation = useMutation({
    mutationFn: () => api.refreshAgentQuota(agent.namespace, agent.name),
    onMutate: () => {
      setRetryAfter(null);
      setRefreshError(null);
    },
    onSuccess: (fresh) => {
      queryClient.setQueryData(key, fresh);
    },
    onError: (err: unknown) => {
      const status = (err as { status?: number })?.status;
      if (status === 429) {
        const ra = (err as { retryAfter?: number })?.retryAfter;
        setRetryAfter(typeof ra === 'number' ? ra : 5);
        return;
      }
      setRefreshError(
        err instanceof Error ? err.message : 'Failed to refresh provider quota'
      );
    },
  });

  const agentKey = `${agent.namespace}/${agent.name}`;
  React.useEffect(() => {
    if (autoRefreshedKeyRef.current === agentKey) return;
    autoRefreshedKeyRef.current = agentKey;
    refreshMutation.mutate();
  }, [agentKey]);

  React.useEffect(() => {
    if (retryAfter === null || retryAfter <= 0) return;
    const timer = window.setTimeout(() => {
      setRetryAfter((prev) => (prev !== null && prev > 1 ? prev - 1 : null));
    }, 1000);
    return () => window.clearTimeout(timer);
  }, [retryAfter]);

  return (
    <div>
      {refreshError && (
        <div
          role="alert"
          className="mx-4 mt-4 rounded-md bg-red-50 dark:bg-red-900/30 border border-red-200 dark:border-red-800 px-3 py-2 text-xs text-red-700 dark:text-red-300"
        >
          {refreshError}
        </div>
      )}
      <QuotaPanel
        quota={quota ?? null}
        loading={isLoading || (!quota && refreshMutation.isPending)}
        error={error}
        canRefresh
        refreshing={refreshMutation.isPending}
        retryAfter={retryAfter}
        onRefresh={() => refreshMutation.mutate()}
      />
      {quota && (!quota.snapshots || quota.snapshots.length === 0) && (
        <div className="px-4 pb-5 space-y-2">
          <div className="text-xs font-semibold text-stone-500 dark:text-stone-400 uppercase tracking-wider">
            Worker Quota &amp; Rate Limits
          </div>
          {legacyLoading ? (
            <p className="text-xs text-stone-400">Loading quota...</p>
          ) : legacyQuota?.buckets && legacyQuota.buckets.length > 0 ? (
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              {legacyQuota.buckets.map((entry) => (
                <div
                  key={entry.name}
                  className="bg-stone-50 dark:bg-stone-900 border border-stone-200 dark:border-stone-700 rounded-md p-3"
                >
                  <div className="flex items-center justify-between gap-3 mb-1">
                    <span className="text-xs font-medium text-stone-800 dark:text-stone-200">
                      {entry.name}
                    </span>
                    {entry.remaining !== undefined && entry.limit !== undefined && (
                      <span className="text-xs text-stone-600 dark:text-stone-400 font-semibold">
                        {entry.remaining} / {entry.limit}
                      </span>
                    )}
                  </div>
                  {entry.percent !== undefined && (
                    <p className="text-[11px] text-stone-400">
                      {entry.percent.toFixed(0)}% used
                    </p>
                  )}
                </div>
              ))}
            </div>
          ) : (
            <p className="text-xs text-stone-400">
              No active quota limits or groups reported.
            </p>
          )}
        </div>
      )}
    </div>
  );
};
