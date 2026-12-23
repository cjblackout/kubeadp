import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import { JobWorkerPanel, JobActionsPanel } from '../JobWorkerPanel';
import type { Job } from '../../api/client';

const base: Job = { name: 't', namespace: 'ns', phase: 'Running', createdAt: '2026-01-01T00:00:00Z' };

describe('JobWorkerPanel', () => {
  it('renders nothing without a job', () => {
    const { container } = render(<JobWorkerPanel job={base} />);
    expect(container.firstChild).toBeNull();
  });

  it('shows job fields', () => {
    render(
      <JobWorkerPanel
        job={{ ...base, jobId: 'j1', worker: { status: 'done', engine: 'antigravity', commit: 'abcdef1234567890', result: 'all good', usage: { input: 3, output: 4 } } }}
      />,
    );
    expect(screen.getByText('j1')).toBeTruthy();
    expect(screen.getByText('Antigravity')).toBeTruthy();
    expect(screen.getByText('abcdef123456')).toBeTruthy();
    expect(screen.getByText('3 in / 4 out')).toBeTruthy();
    // The final report is no longer shown in the worker panel; it moved to the
    // report sub-section on the Transcript page.
    expect(screen.queryByText('all good')).toBeNull();
  });

  it('displays a pendingPermissions badge when greater than zero', () => {
    render(
      <JobWorkerPanel
        job={{ ...base, jobId: 'j1', worker: { status: 'running', pendingPermissions: 2 } }}
      />,
    );
    expect(screen.getByRole('status')).toHaveTextContent('2 pending permissions');
  });

  it('shows the stalled-job banner with attempt and next action', () => {
    render(
      <JobWorkerPanel
        job={{
          ...base,
          jobId: 'j1',
          worker: { status: 'running' },
          stall: { phase: 'Waiting', attempt: 1, maxRetries: 2, nextActionAt: '2026-01-01T01:00:00Z', message: 'Job stall stalled' },
        }}
      />,
    );
    expect(screen.getByTestId('job-stall-banner')).toHaveTextContent('attempt 1 of 2');
    expect(screen.getByTestId('job-stall-banner')).toHaveTextContent('Job stall stalled');
    expect(screen.getByTestId('job-stall-banner')).toHaveTextContent('Next action at');
  });

  it('shows the aborted banner', () => {
    render(
      <JobWorkerPanel
        job={{
          ...base,
          jobId: 'j1',
          worker: { status: 'failed' },
          stall: { phase: 'Aborted', attempt: 2, maxRetries: 2, abortedAt: '2026-01-01T02:00:00Z', message: 'Job stall aborted' },
        }}
      />,
    );
    expect(screen.getByTestId('job-stall-banner')).toHaveTextContent('Job aborted (stalled)');
    expect(screen.getByTestId('job-stall-banner')).toHaveTextContent('2 of 2');
  });
});

describe('JobActionsPanel', () => {
  it('marks requests pending, done and failed', () => {
    render(
      <JobActionsPanel
        job={{
          ...base,
          actionRequests: [
            { id: 'a1', type: 'retry' },
            { id: 'a2', type: 'kill' },
            { id: 'a3', type: 'resume' },
          ],
          actions: [
            { id: 'a1', type: 'retry', result: 'retried', by: 'alice' },
            { id: 'a2', type: 'kill', error: 'worker down' },
          ],
        }}
      />,
    );
    expect(screen.getByText('done')).toBeTruthy();
    expect(screen.getByText('failed')).toBeTruthy();
    expect(screen.getByText('pending')).toBeTruthy();
    expect(screen.getByText('worker down')).toBeTruthy();
  });
});
