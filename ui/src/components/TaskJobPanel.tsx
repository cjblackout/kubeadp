import type { Task } from '../api/client';

function fmt(t?: string) {
  if (!t) return '-';
  const d = new Date(t);
  return isNaN(d.getTime()) ? t : d.toLocaleString();
}

// TaskJobPanel shows the mirrored worker job (status.job).
export function TaskJobPanel({ task }: { task: Task }) {
  const job = task.job;
  if (!job || !job.id) return null;
  const rows: [string, React.ReactNode][] = [
    ['Job', <span className="font-mono">{job.id}</span>],
    ['Status', job.status || '-'],
    ['Engine', job.engine || '-'],
    ['Model', job.model || '-'],
    ['Started', fmt(job.startedAt)],
    ['Finished', fmt(job.finishedAt)],
    ['Branch', job.branch ? <span className="font-mono">{job.branch}</span> : '-'],
    ['Commit', job.commit ? <span className="font-mono">{job.commit.slice(0, 12)}</span> : '-'],
  ];
  if (job.usage) {
    rows.push(['Tokens', `${job.usage.input ?? 0} in / ${job.usage.output ?? 0} out`]);
  }
  if (job.cost) rows.push(['Cost', job.cost]);
  return (
    <div data-testid="task-job-panel">
      <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Worker Job</dt>
      <dd className="bg-stone-50 rounded-lg p-4 border border-stone-100">
        <dl className="grid grid-cols-1 sm:grid-cols-2 gap-x-6 gap-y-2 text-sm text-stone-700">
          {rows.map(([k, v]) => (
            <div key={k} className="flex justify-between gap-3">
              <dt className="text-stone-500">{k}</dt>
              <dd className="text-right break-all">{v}</dd>
            </div>
          ))}
        </dl>
        {job.commits && job.commits.length > 0 && (
          <p className="mt-3 text-xs text-stone-500 break-all">
            Commits: {job.commits.map((c) => c.slice(0, 8)).join(', ')}
          </p>
        )}
        {job.result && (
          <pre className="mt-3 text-xs text-stone-700 whitespace-pre-wrap font-mono bg-white rounded-md p-3 border border-stone-100 max-h-60 overflow-auto">
            {job.result}
          </pre>
        )}
      </dd>
    </div>
  );
}

// TaskActionsPanel lists the declared actionRequests with their execution result.
export function TaskActionsPanel({ task }: { task: Task }) {
  const requests = task.actionRequests || [];
  if (requests.length === 0) return null;
  const done = new Map((task.actions || []).map((a) => [a.id, a]));
  return (
    <div data-testid="task-actions-panel">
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
                {(res?.error || res?.result) && (
                  <p className="text-xs text-stone-500 break-words">{res.error || res.result}</p>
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
