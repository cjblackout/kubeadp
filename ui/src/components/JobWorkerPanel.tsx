import { engineDisplayName, type Job } from '../api/client';

function fmt(t?: string) {
  if (!t) return '-';
  const d = new Date(t);
  return isNaN(d.getTime()) ? t : d.toLocaleString();
}

// JobWorkerPanel shows the worker job the Job CR is bound to (status.worker).
export function JobWorkerPanel({ job }: { job: Job }) {
  const w = job.worker;
  if (!w || !job.jobId) return null;
  const rows: [string, React.ReactNode][] = [
    ['Job ID', <span className="font-mono">{job.jobId}</span>],
    ['Status', w.status || '-'],
    ['Engine', w.engine ? engineDisplayName(w.engine) : '-'],
    ['Model', w.model || '-'],
    ['Started', fmt(w.startedAt)],
    ['Finished', fmt(w.finishedAt)],
    ['Elapsed', w.elapsedSeconds ? `${Math.round(w.elapsedSeconds)}s` : '-'],
    ['Branch', w.branch ? <span className="font-mono">{w.branch}</span> : '-'],
    ['Commit', w.commit ? <span className="font-mono">{w.commit.slice(0, 12)}</span> : '-'],
    ['Worktree', w.worktree ? <span className="font-mono">{w.worktree}</span> : '-'],
    ['Conversation', w.conversationId ? <span className="font-mono">{w.conversationId}</span> : '-'],
  ];
  if (w.usage) {
    rows.push(['Tokens', `${w.usage.input ?? 0} in / ${w.usage.output ?? 0} out`]);
  }
  if (w.cost) rows.push(['Cost', w.cost]);
  return (
    <div data-testid="job-worker-panel">
      <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2 flex items-center gap-2">
        <span>Worker Job</span>
        {w.pendingPermissions != null && w.pendingPermissions > 0 && (
          <span
            role="status"
            className="inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium bg-amber-100 text-amber-800 normal-case tracking-normal"
          >
            {w.pendingPermissions} pending permission{w.pendingPermissions === 1 ? '' : 's'}
          </span>
        )}
      </dt>
      <dd className="bg-stone-50 rounded-lg p-4 border border-stone-100">
        {w.status === 'lost' && (
          <div
            role="status"
            data-testid="worker-job-lost-banner"
            className="mb-3 rounded-md border border-amber-200 bg-amber-50 p-3 text-xs text-amber-900"
          >
            <p className="font-semibold">Worker job lost</p>
            <p className="mt-1">
              The worker no longer has a record of this job. Create a new Job to run it again.
            </p>
          </div>
        )}
        <StallBanner job={job} />
        <dl className="grid grid-cols-1 sm:grid-cols-2 gap-x-6 gap-y-2 text-sm text-stone-700">
          {rows.map(([k, v]) => (
            <div key={k} className="flex justify-between gap-3">
              <dt className="text-stone-500">{k}</dt>
              <dd className="text-right break-all">{v}</dd>
            </div>
          ))}
        </dl>
        {w.commits && w.commits.length > 0 && (
          <p className="mt-3 text-xs text-stone-500 break-all">
            Commits: {w.commits.map((c) => c.slice(0, 8)).join(', ')}
          </p>
        )}
        {w.result && (
          <pre className="mt-3 text-xs text-stone-700 whitespace-pre-wrap font-mono bg-white rounded-md p-3 border border-stone-100 max-h-60 overflow-auto">
            {w.result}
          </pre>
        )}
      </dd>
    </div>
  );
}

// StallBanner surfaces the stalled-job retry state (status.stall).
function StallBanner({ job }: { job: Job }) {
  const s = job.stall;
  if (!s || !s.phase) return null;
  const info =
    s.phase === 'Waiting' || s.phase === 'Restarting'
      ? {
          tone: 'bg-amber-50 border-amber-200 text-amber-900',
          label: s.phase === 'Waiting' ? 'Job stalled' : 'Restarting stalled job',
        }
      : s.phase === 'Aborted'
        ? { tone: 'bg-red-50 border-red-200 text-red-900', label: 'Job aborted (stalled)' }
        : { tone: 'bg-emerald-50 border-emerald-200 text-emerald-900', label: 'Job recovered' };
  const title = `${info.label}${s.maxRetries != null && s.phase !== 'Recovered' ? ` — attempt ${s.attempt ?? 0} of ${s.maxRetries}` : ''}`;
  return (
    <div
      role="status"
      data-testid="job-stall-banner"
      className={`mb-3 rounded-md border p-3 text-xs ${info.tone}`}
    >
      <p className="font-semibold">{title}</p>
      {s.message && <p className="mt-1 break-words">{s.message}</p>}
      <p className="mt-1 text-stone-600">
        {s.nextActionAt
          ? `Next action at ${fmt(s.nextActionAt)}.`
          : s.lastRecoveredAt
            ? `Resumed at ${fmt(s.lastRecoveredAt)}.`
            : s.abortedAt
              ? `Aborted at ${fmt(s.abortedAt)}.`
              : ''}
      </p>
    </div>
  );
}

// JobActionsPanel lists the declared actionRequests with their execution result.
export function JobActionsPanel({ job }: { job: Job }) {
  const requests = job.actionRequests || [];
  if (requests.length === 0) return null;
  const done = new Map((job.actions || []).map((a) => [a.id, a]));
  // Message results get plain words: the worker reports where the message landed.
  const messageResultText: Record<string, string> = {
    delivered: 'Delivered',
    queued: 'Waits for the next turn',
  };
  const resultText = (type: string, result?: string) => {
    if (type !== 'message' || !result) return result;
    return messageResultText[result] ?? result;
  };
  return (
    <div data-testid="job-actions-panel">
      <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Actions</dt>
      <dd className="bg-stone-50 rounded-lg border border-stone-100 divide-y divide-stone-100">
        {requests.map((r) => {
          const res = done.get(r.id);
          const state = !res ? 'pending' : res.error ? 'failed' : 'done';
          const color =
            state === 'done' ? 'text-emerald-700' : state === 'failed' ? 'text-red-600' : 'text-amber-600';
          return (
            <div key={r.id} className="px-4 py-2.5 text-sm flex flex-wrap items-center justify-between gap-2">
              <div className="min-w-0">
                <span className="font-mono text-stone-800">{r.type}</span>
                <span className="ml-2 text-xs text-stone-500 break-all">{r.id}</span>
                {(res?.by || r.by) && <span className="ml-2 text-xs text-stone-500">by {res?.by || r.by}</span>}
                {(res?.error || resultText(r.type, res?.result)) && (
                  <p className="text-xs text-stone-500 break-words">{res?.error || resultText(r.type, res?.result)}</p>
                )}
              </div>
              <span className={`text-xs font-medium ${color}`}>{state}</span>
            </div>
          );
        })}
      </dd>
    </div>
  );
}
