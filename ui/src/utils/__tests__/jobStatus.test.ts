import { describe, it, expect } from 'vitest';
import { jobStateLabel, getJobStatusStyle } from '../jobStatus';

describe('jobStateLabel', () => {
  const cases: Array<{
    name: string;
    phase?: string;
    workerStatus?: string;
    expected: string;
  }> = [
    { name: 'defaults to Pending when phase missing', expected: 'Pending' },
    { name: 'Pending without worker status', phase: 'Pending', expected: 'Pending' },
    { name: 'Queued without worker status', phase: 'Queued', expected: 'Queued' },
    { name: 'Running with running worker', phase: 'Running', workerStatus: 'running', expected: 'Running' },
    { name: 'Running with paused worker', phase: 'Running', workerStatus: 'paused', expected: 'Paused' },
    { name: 'Running with waiting worker', phase: 'Running', workerStatus: 'waiting', expected: 'Waiting' },
    { name: 'Running with interrupted worker', phase: 'Running', workerStatus: 'interrupted', expected: 'Interrupted' },
    { name: 'Completed with done worker', phase: 'Completed', workerStatus: 'done', expected: 'Completed' },
    { name: 'Completed with failed run', phase: 'Completed', workerStatus: 'failed', expected: 'Failed' },
    { name: 'Completed with incomplete run', phase: 'Completed', workerStatus: 'incomplete', expected: 'Incomplete' },
    { name: 'Completed with self-terminated run', phase: 'Completed', workerStatus: 'self-terminated', expected: 'Self-Terminated' },
    { name: 'Completed with quota-exhausted run', phase: 'Completed', workerStatus: 'quota-exhausted', expected: 'Quota Exhausted' },
    { name: 'Failed with failed worker', phase: 'Failed', workerStatus: 'failed', expected: 'Failed' },
    { name: 'Failed with killed worker folds to Killed', phase: 'Failed', workerStatus: 'killed', expected: 'Killed' },
    { name: 'Running with killed worker folds to Killed', phase: 'Running', workerStatus: 'killed', expected: 'Killed' },
    { name: 'Failed with lost worker folds to Lost', phase: 'Failed', workerStatus: 'lost', expected: 'Lost' },
    { name: 'Stopped phase', phase: 'Stopped', expected: 'Stopped' },
  ];

  it.each(cases)('$name -> $expected', ({ phase, workerStatus, expected }) => {
    const label = jobStateLabel({
      phase,
      worker: workerStatus ? { status: workerStatus } : undefined,
    });
    expect(label).toBe(expected);
  });

  it('maps every bad end to red styles', () => {
    for (const label of ['Failed', 'Incomplete', 'Self-Terminated', 'Quota Exhausted']) {
      expect(getJobStatusStyle(label).text).toBe('text-red-700');
    }
    expect(getJobStatusStyle('Killed').text).toBe('text-red-700');
    expect(getJobStatusStyle('Lost').text).toBe('text-red-700');
  });

  it('names the compaction before a retry only while the job runs', () => {
    const live = { compacting: true };
    expect(jobStateLabel({ phase: 'Running', worker: { status: 'running', live } })).toBe('Compacting');
    expect(jobStateLabel({ phase: 'Failed', worker: { status: 'failed', live } })).toBe('Failed');
    expect(getJobStatusStyle('Compacting').text).toBe('text-blue-700');
  });

  it('maps Paused to amber style', () => {
    expect(getJobStatusStyle('Paused').text).toBe('text-amber-700');
  });
});
