import { describe, it, expect } from 'vitest';
import { resolveLogViewState, type LogStreamState } from '../logState';

const baseStream: LogStreamState = {
  connectedOnce: false,
  isConnected: false,
  reconnecting: false,
  attempt: 0,
  hasLogs: false,
};

describe('resolveLogViewState', () => {
  const cases: Array<{
    name: string;
    job: { phase?: string; jobId?: string; conditions?: Array<{ type: string; status: string; reason?: string; message?: string }> };
    stream?: Partial<LogStreamState>;
    expectedConnect: boolean;
    expectedStatus: string;
    expectedFailure?: string;
  }> = [
    {
      name: 'Pending waits for pod scheduling',
      job: { phase: 'Pending' },
      expectedConnect: false,
      expectedStatus: 'Waiting for the job pod to be scheduled',
    },
    {
      name: 'Queued uses Queued condition message',
      job: {
        phase: 'Queued',
        conditions: [{ type: 'Queued', status: 'True', message: 'Waiting for agent server to become ready' }],
      },
      expectedConnect: false,
      expectedStatus: 'Waiting for agent server to become ready',
    },
    {
      name: 'Running without jobId waits for worker submission',
      job: { phase: 'Running' },
      expectedConnect: false,
      expectedStatus: 'Submitting the job to the worker',
    },
    {
      name: 'Running with jobId connects to stream',
      job: { phase: 'Running', jobId: 'j-1' },
      expectedConnect: true,
      expectedStatus: 'Connecting to the log stream',
    },
    {
      name: 'Running with jobId and connected shows Connected',
      job: { phase: 'Running', jobId: 'j-1' },
      stream: { isConnected: true, connectedOnce: true },
      expectedConnect: true,
      expectedStatus: 'Connected',
    },
    {
      name: 'Running with jobId after drop shows Reconnecting with attempt and hint',
      job: { phase: 'Running', jobId: 'j-1' },
      stream: { connectedOnce: true, reconnecting: true, attempt: 2, nextRetrySeconds: 4 },
      expectedConnect: true,
      expectedStatus: 'Reconnecting (attempt 2, next retry in 4s)...',
    },
    {
      name: 'Completed does not open stream',
      job: { phase: 'Completed', jobId: 'j-1' },
      stream: { hasLogs: true },
      expectedConnect: false,
      expectedStatus: 'Completed',
    },
    {
      name: 'Failed without logs surfaces condition failure reason',
      job: {
        phase: 'Failed',
        jobId: 'j-1',
        conditions: [{ type: 'JobStalled', status: 'True', message: 'No progress for 15m' }],
      },
      stream: { hasLogs: false },
      expectedConnect: false,
      expectedStatus: 'Failed',
      expectedFailure: 'No progress for 15m',
    },
  ];

  it.each(cases)('$name', ({ job, stream, expectedConnect, expectedStatus, expectedFailure }) => {
    const res = resolveLogViewState(job, { ...baseStream, ...stream });
    expect(res.shouldConnect).toBe(expectedConnect);
    expect(res.statusMessage).toBe(expectedStatus);
    expect(res.failureMessage).toBe(expectedFailure);
  });
});
