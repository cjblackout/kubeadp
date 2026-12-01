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

  it('shows job fields and result', () => {
    render(
      <JobWorkerPanel
        job={{ ...base, jobId: 'j1', worker: { status: 'done', engine: 'agy', commit: 'abcdef1234567890', result: 'all good', usage: { input: 3, output: 4 } } }}
      />,
    );
    expect(screen.getByText('j1')).toBeTruthy();
    expect(screen.getByText('agy')).toBeTruthy();
    expect(screen.getByText('abcdef123456')).toBeTruthy();
    expect(screen.getByText('all good')).toBeTruthy();
    expect(screen.getByText('3 in / 4 out')).toBeTruthy();
  });

  it('displays a pendingPermissions badge when greater than zero', () => {
    render(
      <JobWorkerPanel
        job={{ ...base, jobId: 'j1', worker: { status: 'running', pendingPermissions: 2 } }}
      />,
    );
    expect(screen.getByRole('status')).toHaveTextContent('2 pending permissions');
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
