// Shared job/session status colors.
//
// "Running" is blue here, deliberately distinct from the red brand (`primary`)
// palette, which stays reserved for buttons, nav and accents. Import these
// everywhere a running job is colored so the blue lives in one place.

export interface JobStatusStyle {
  bg: string;
  text: string;
  dot: string;
  border: string;
}

export const jobStatusStyles: Record<string, JobStatusStyle> = {
  pending: { bg: 'bg-slate-50', text: 'text-slate-600', dot: 'bg-slate-400', border: 'border-slate-200' },
  queued: { bg: 'bg-amber-50', text: 'text-amber-700', dot: 'bg-amber-400', border: 'border-amber-200' },
  paused: { bg: 'bg-amber-50', text: 'text-amber-700', dot: 'bg-amber-400', border: 'border-amber-200' },
  waiting: { bg: 'bg-amber-50', text: 'text-amber-700', dot: 'bg-amber-400', border: 'border-amber-200' },
  interrupted: { bg: 'bg-amber-50', text: 'text-amber-700', dot: 'bg-amber-400', border: 'border-amber-200' },
  running: { bg: 'bg-blue-50', text: 'text-blue-700', dot: 'bg-blue-400', border: 'border-blue-200' },
  compacting: { bg: 'bg-blue-50', text: 'text-blue-700', dot: 'bg-blue-400', border: 'border-blue-200' },
  completed: { bg: 'bg-emerald-50', text: 'text-emerald-700', dot: 'bg-emerald-400', border: 'border-emerald-200' },
  failed: { bg: 'bg-red-50', text: 'text-red-700', dot: 'bg-red-400', border: 'border-red-200' },
  killed: { bg: 'bg-red-50', text: 'text-red-700', dot: 'bg-red-400', border: 'border-red-200' },
  lost: { bg: 'bg-red-50', text: 'text-red-700', dot: 'bg-red-400', border: 'border-red-200' },
  incomplete: { bg: 'bg-red-50', text: 'text-red-700', dot: 'bg-red-400', border: 'border-red-200' },
  'self-terminated': { bg: 'bg-red-50', text: 'text-red-700', dot: 'bg-red-400', border: 'border-red-200' },
  'quota exhausted': { bg: 'bg-red-50', text: 'text-red-700', dot: 'bg-red-400', border: 'border-red-200' },
  stopped: { bg: 'bg-slate-50', text: 'text-slate-600', dot: 'bg-slate-400', border: 'border-slate-200' },
};

const ENDED_LABELS: Record<string, string> = {
  done: 'Completed',
  failed: 'Failed',
  incomplete: 'Incomplete',
  'self-terminated': 'Self-Terminated',
  'quota-exhausted': 'Quota Exhausted',
};

/** The status of a run on the agent, in the words of the job states. */
export function runStatusLabel(status: string): string {
  const s = status.toLowerCase();
  return ENDED_LABELS[s] ?? s.charAt(0).toUpperCase() + s.slice(1);
}

/**
 * Single user-facing state label for a job. The phase Completed only says that
 * the run has ended; how it ended is the status of the run.
 */
export function jobStateLabel(job: { phase?: string; worker?: { status?: string; live?: { compacting?: boolean } } }): string {
  const workerStatus = job.worker?.status?.toLowerCase();
  if (workerStatus === 'killed') return 'Killed';
  if (workerStatus === 'lost') return 'Lost';
  if (workerStatus === 'paused') return 'Paused';
  if (workerStatus === 'waiting') return 'Waiting';
  if (workerStatus === 'interrupted') return 'Interrupted';
  if (workerStatus === 'running' && job.worker?.live?.compacting) return 'Compacting';
  if (job.phase === 'Completed' && workerStatus) return ENDED_LABELS[workerStatus] ?? 'Completed';
  return job.phase || 'Pending';
}

/** Case-insensitive lookup of a job phase's badge style; unknown phases fall back to pending. */
export function getJobStatusStyle(phase: string): JobStatusStyle {
  return jobStatusStyles[phase.toLowerCase()] || jobStatusStyles.pending;
}

/** Dashboard stat card: the Running card's tinted surface + number accent. */
export const runningStatCardClasses = {
  color: 'bg-blue-50/80 border-blue-200 text-blue-700',
  accent: 'text-blue-900',
};

/** Big-number accent for running counts (dashboard teams summary, team detail). */
export const runningNumberClass = 'text-blue-600';

/** Top-bar "N running" pill. */
export const runningPillClasses = {
  surface: 'bg-blue-50 border-blue-100',
  ping: 'bg-blue-400',
  dot: 'bg-blue-500',
  text: 'text-blue-700',
};

/** Success-rate bar segments (also used as the legend swatch colors). */
export const successRateColors = {
  completed: 'bg-emerald-400',
  running: 'bg-blue-400',
  failed: 'bg-red-400',
};

/**
 * Badge classes for a session remote-control state. On is green, Off is
 * neutral, Pending is amber, Unavailable is red; unknown states fall back
 * to neutral.
 */
export function sessionRemoteControlBadgeClasses(state: string): string {
  if (state === 'On') return 'bg-emerald-100 text-emerald-700';
  if (state === 'Off') return 'bg-stone-100 text-stone-600';
  if (state === 'Pending') return 'bg-amber-100 text-amber-700';
  if (state === 'Unavailable') return 'bg-rose-100 text-rose-700';
  return 'bg-stone-100 text-stone-600';
}
