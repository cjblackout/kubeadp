import { describe, it, expect, vi, afterEach } from 'vitest';
import { screen } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import { JobReport } from '../JobReport';
import api, { type Job } from '../../api/client';

const base: Job = { name: 't', namespace: 'ns', phase: 'Running', jobId: 'j1', createdAt: '2026-01-01T00:00:00Z' };

describe('JobReport', () => {
  afterEach(() => vi.restoreAllMocks());

  it('renders the full report as markdown and leaves HTML alone', async () => {
    vi.spyOn(api, 'getJobReport').mockResolvedValue({
      report: '## Result\n\n| Gate | State |\n|---|---|\n| test | pass |\n\n<img src=x onerror=alert(1)>',
    });
    renderWithProviders(<JobReport job={{ ...base, phase: 'Completed', worker: { status: 'done', result: 'short' } }} />);
    expect(await screen.findByRole('heading', { name: 'Result' })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: 'pass' })).toBeInTheDocument();
    expect(document.querySelector('img')).toBeNull();
  });

  it('falls back to the shortened report when the agent does not answer', async () => {
    vi.spyOn(api, 'getJobReport').mockRejectedValue(new Error('unreachable'));
    renderWithProviders(<JobReport job={{ ...base, phase: 'Completed', worker: { status: 'done', result: 'All good' } }} />);
    expect(await screen.findByText('All good')).toBeInTheDocument();
  });

  it.each([
    ['Queued', undefined, 'The job has not started yet. The report appears here when it finishes.'],
    ['Running', undefined, 'The job is running. The report appears here when it finishes.'],
    ['Failed', undefined, 'The job failed without a report.'],
    ['Completed', 'killed', 'The job was stopped before it wrote a report.'],
    ['Completed', 'done', 'The job finished without a report.'],
  ] as const)('says why there is none: %s %s', async (phase, status, text) => {
    vi.spyOn(api, 'getJobReport').mockResolvedValue({ report: '' });
    renderWithProviders(<JobReport job={{ ...base, phase, worker: status ? { status } : undefined }} />);
    expect(await screen.findByText(text)).toBeInTheDocument();
  });
});
