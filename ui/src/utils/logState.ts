import type { Job } from '../api/client';

export interface LogStreamState {
  connectedOnce: boolean;
  isConnected: boolean;
  reconnecting: boolean;
  attempt: number;
  nextRetrySeconds?: number;
  hasLogs: boolean;
}

export interface LogViewState {
  shouldConnect: boolean;
  statusMessage: string;
  failureMessage?: string;
}

/**
 * Maps a Job's phase/conditions and the SSE stream state to a deterministic
 * status message and whether the log stream should be opened.
 */
export function resolveLogViewState(
  job: {
    phase?: string;
    jobId?: string;
    conditions?: Array<{ type: string; status: string; reason?: string; message?: string }>;
  },
  stream: LogStreamState,
): LogViewState {
  const phase = job.phase || 'Pending';

  if (phase === 'Pending') {
    return {
      shouldConnect: false,
      statusMessage: 'Waiting for the job pod to be scheduled',
    };
  }

  if (phase === 'Queued') {
    const queued = job.conditions?.find((c) => c.type === 'Queued' && c.status === 'True');
    return {
      shouldConnect: false,
      statusMessage: queued?.message || queued?.reason || 'Waiting for a free slot',
    };
  }

  if ((phase === 'Submitting' || phase === 'Running') && !job.jobId) {
    return {
      shouldConnect: false,
      statusMessage: 'Submitting the job to the worker',
    };
  }

  if (phase === 'Completed' || phase === 'Failed' || phase === 'Stopped') {
    let failureMessage: string | undefined;
    if (phase === 'Failed' && !stream.hasLogs) {
      const failCond =
        job.conditions?.find((c) => c.type === 'JobStalled' && c.status === 'True') ||
        job.conditions?.find((c) => c.type === 'Failed' && c.status === 'True') ||
        job.conditions?.find((c) => c.status === 'False' && c.message);
      failureMessage = failCond?.message || failCond?.reason || 'Job failed';
    }
    return {
      shouldConnect: false,
      statusMessage: phase,
      failureMessage,
    };
  }

  if (stream.isConnected) {
    return {
      shouldConnect: true,
      statusMessage: 'Connected',
    };
  }

  if (stream.reconnecting && stream.connectedOnce) {
    const retryHint = stream.nextRetrySeconds ? `, next retry in ${stream.nextRetrySeconds}s` : '';
    return {
      shouldConnect: true,
      statusMessage: `Reconnecting (attempt ${stream.attempt}${retryHint})...`,
    };
  }

  return {
    shouldConnect: true,
    statusMessage: 'Connecting to the log stream',
  };
}
