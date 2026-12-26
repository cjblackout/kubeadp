import React from 'react';
import { useQuery } from '@tanstack/react-query';
import api, { retryUnlessClientError, type Job } from '../api/client';
import { Markdown } from './Markdown';
import { jobStateLabel } from '../utils/jobStatus';

/** Why there is no report, in words. */
function missingReport(job: Job): string {
  switch (job.phase) {
    case 'Pending':
    case 'Queued':
      return 'The job has not started yet. The report appears here when it finishes.';
    case 'Running':
      return 'The job is running. The report appears here when it finishes.';
    case 'Failed':
      return 'The job failed without a report.';
    default:
      if (job.worker?.status === 'killed') return 'The job was stopped before it wrote a report.';
      return jobStateLabel(job) === 'Completed'
        ? 'The job finished without a report.'
        : 'The job failed without a report.';
  }
}

/** The final report of a job, shown below its transcript. */
export function JobReport({ job }: { job: Job }) {
  const finished = job.phase === 'Completed' || job.phase === 'Failed';
  const { data, isLoading } = useQuery({
    queryKey: ['jobReport', job.namespace, job.name, job.completionTime],
    queryFn: () => api.getJobReport(job.namespace, job.name),
    enabled: finished && !!job.jobId,
    retry: retryUnlessClientError,
  });
  // The status keeps a shortened copy for when the agent cannot be asked.
  const report = finished ? data?.report?.trim() || job.worker?.result?.trim() : undefined;

  return (
    <section data-testid="job-report" className="mt-4 always-dark rounded-xl border border-stone-800 bg-stone-900 text-stone-100 overflow-hidden">
      <h3 className="px-4 py-2 bg-stone-950 border-b border-stone-800 text-xs text-stone-400 font-semibold">Report</h3>
      <div className="p-4 max-h-[560px] overflow-y-auto text-sm leading-relaxed">
        {report ? (
          <Markdown>{report}</Markdown>
        ) : (
          <p className="text-stone-300">{isLoading ? 'Loading report...' : missingReport(job)}</p>
        )}
      </div>
    </section>
  );
}
