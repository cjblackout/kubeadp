import React, { useState } from 'react';
import { useParams, Link, useNavigate, useLocation } from 'react-router-dom';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, { engineDisplayName } from '../api/client';
import StatusBadge from '../components/StatusBadge';
import { jobStateLabel } from '../utils/jobStatus';
import OriginChip from '../components/OriginChip';
import Labels from '../components/Labels';
import LogViewer from '../components/LogViewer';
import SessionPanel from '../components/SessionPanel';
import TimeAgo from '../components/TimeAgo';
import ConfirmDialog from '../components/ConfirmDialog';
import Breadcrumbs from '../components/Breadcrumbs';
import { ErrorState } from '../components/ErrorState';
import RawButton from '../components/RawButton';
import JobActionBar from '../components/JobActionBar';
import { JobWorkerPanel, JobActionsPanel } from '../components/JobWorkerPanel';
import JobFilesViewer from '../components/JobFilesViewer';
import JobDiffViewer from '../components/JobDiffViewer';
import JobTodoViewer from '../components/JobTodoViewer';
import JobTranscriptViewer from '../components/JobTranscriptViewer';
import { JobReport } from '../components/JobReport';
import ConditionsSection from '../components/ConditionsSection';
import CopyButton from '../components/CopyButton';
import { DetailSkeleton } from '../components/Skeleton';
import { useToast } from '../contexts/ToastContext';
import AccessTab from '../components/AccessTab';

type JobTabId = 'overview' | 'transcript' | 'logs' | 'diff' | 'files' | 'todo' | 'access';

const JOB_TABS: { id: JobTabId; label: string; icon: React.ReactNode }[] = [
  {
    id: 'overview',
    label: 'Overview',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="3" y="3" width="7" height="7" rx="1" />
        <rect x="14" y="3" width="7" height="7" rx="1" />
        <rect x="3" y="14" width="7" height="7" rx="1" />
        <rect x="14" y="14" width="7" height="7" rx="1" />
      </svg>
    ),
  },
  {
    id: 'diff',
    label: 'Diff',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
        <path d="M16 3h5v5M4 20L21 3M21 16v5h-5M15 15l6 6M4 4l5 5" />
      </svg>
    ),
  },
  {
    id: 'files',
    label: 'Files',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
        <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
      </svg>
    ),
  },
  {
    id: 'todo',
    label: 'Todo',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
        <polyline points="9 11 12 14 22 4" />
        <path d="M21 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11" />
      </svg>
    ),
  },
  {
    id: 'transcript',
    label: 'Transcript',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
      </svg>
    ),
  },
  {
    id: 'logs',
    label: 'Logs',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
        <polyline points="14 2 14 8 20 8" />
        <line x1="16" y1="13" x2="8" y2="13" />
        <line x1="16" y1="17" x2="8" y2="17" />
      </svg>
    ),
  },
  {
    id: 'access',
    label: 'Access',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
      </svg>
    ),
  },
];

function JobDetailPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const location = useLocation();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);

  const hashTab = location.hash.replace('#', '') as JobTabId;
  const initialTab: JobTabId = ['overview', 'transcript', 'logs', 'diff', 'files', 'todo'].includes(hashTab)
    ? hashTab
    : 'overview';
  const [activeTab, setActiveTab] = useState<JobTabId>(initialTab);

  const handleTabChange = (tab: JobTabId) => {
    setActiveTab(tab);
    window.history.replaceState(null, '', `${location.pathname}#${tab}`);
  };

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteJob(namespace!, name!),
    onSuccess: () => {
      addToast(`Job "${name}" deleted successfully`, 'success');
      queryClient.invalidateQueries({ queryKey: ['jobs'] });
      navigate('/jobs');
    },
    onError: (err: Error) => {
      addToast(`Failed to delete job: ${err.message}`, 'error');
    },
  });

  const { data: job, isLoading, error } = useQuery({
    queryKey: ['job', namespace, name],
    queryFn: () => api.getJob(namespace!, name!),
    refetchInterval: deleteMutation.isPending ? false : 3000,
    enabled: !!namespace && !!name && !deleteMutation.isSuccess,
  });

  const stopMutation = useMutation({
    mutationFn: () => api.stopJob(namespace!, name!),
    onSuccess: () => {
      addToast(`Job "${name}" stop requested`, 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: Error) => {
      addToast(`Failed to stop job: ${err.message}`, 'error');
    },
  });

  const quotaOverrideMutation = useMutation({
    mutationFn: () => api.overrideJobQuota(namespace!, name!),
    onSuccess: () => {
      addToast(`Job "${name}" quota hold overridden — it will start`, 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: Error) => {
      addToast(`Failed to override quota: ${err.message}`, 'error');
    },
  });

  if (isLoading) {
    return <DetailSkeleton />;
  }

  if (deleteMutation.isPending || deleteMutation.isSuccess) {
    return (
      <div className="text-center py-16">
        <div className="inline-block animate-spin rounded-full h-6 w-6 border-2 border-stone-200 border-t-stone-600"></div>
        <p className="mt-3 text-sm text-stone-400">Deleting job...</p>
      </div>
    );
  }

  if (!job) {
    return (
      <ErrorState
        error={error}
        resource="Job"
        notFoundDetail={`The job "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Jobs', to: '/jobs' }, { label: name || '' }]}
        backTo="/jobs"
        backLabel="Jobs"
      />
    );
  }

  const hasLogs = job.phase === 'Running' || job.phase === 'Completed' || job.phase === 'Failed';
  const safeTrackerUrl = (() => {
    if (!job.trackerUrl) return undefined;
    try {
      const parsed = new URL(job.trackerUrl);
      return parsed.protocol === 'http:' || parsed.protocol === 'https:' ? parsed.toString() : undefined;
    } catch {
      return undefined;
    }
  })();
  const isLost = job.worker?.status === 'lost';
  // A lost job gets exactly one lost explanation: the Worker Job panel banner
  // (which requires a jobId). Without a jobId the banner cannot render, so the
  // JobLost condition stays visible as the explanation instead.
  const lostBannerShown = isLost && !!job.jobId;
  const visibleConditions = (job.conditions || []).filter((c) => !(lostBannerShown && c.type === 'JobLost'));

  const quotaWarningLabel = job.labels?.['kubeadp.io/quota-warning'];
  const quotaDeniedCondition = job.conditions?.find((c) => c.type === 'QuotaDenied' && c.status === 'True');
  const quotaHoldCondition = job.conditions?.find(
    (c) =>
      (c.type === 'QuotaWarning' || c.type === 'QuotaExceeded' || c.type === 'WaitingForQuota' || c.type === 'QuotaExhausted') &&
      c.status === 'True',
  );
  const quotaHoldMessage =
    quotaHoldCondition?.message || quotaWarningLabel || 'The job exceeds the agent provider quota.';
  const quotaDeniedMessage = quotaDeniedCondition?.message || quotaDeniedCondition?.reason || 'The agent provider quota is exhausted.';

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Jobs', to: '/jobs' },
        { label: namespace!, isNamespace: true },
        { label: name! },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2.5">
                <h2 className="font-display text-xl font-bold text-stone-900 break-words">{job.name}</h2>
                <StatusBadge phase={jobStateLabel(job)} />
                <OriginChip job={job} />
                {job.jobId && (
                  <span
                    data-testid="job-local-id"
                    className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-stone-100 dark:bg-stone-800 border border-stone-200 dark:border-stone-700 text-xs font-mono text-stone-600 dark:text-stone-300"
                    title="Agent-local worker job ID"
                  >
                    <span>{job.jobId}</span>
                    <CopyButton text={job.jobId} label="Copy local job ID" className="p-0.5 rounded text-stone-400 hover:text-stone-700" />
                  </span>
                )}
              </div>
              <p className="text-sm text-stone-400 mt-0.5 font-mono text-xs">{job.namespace}</p>
            </div>
            <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
              {job.phase === 'Running' && (
                <button
                  onClick={() => stopMutation.mutate()}
                  disabled={stopMutation.isPending}
                  className="px-3 py-1.5 text-xs font-medium text-amber-700 bg-amber-50 border border-amber-200 rounded-lg hover:bg-amber-100 transition-colors"
                >
                  {stopMutation.isPending ? 'Stopping...' : 'Stop'}
                </button>
              )}
              <Link
                to={`/jobs/create?rerun=${name}&namespace=${namespace}`}
                className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
              >
                Rerun
              </Link>
              <button
                onClick={() => setShowDeleteDialog(true)}
                disabled={deleteMutation.isPending}
                className="px-3 py-1.5 text-xs font-medium text-red-600 bg-red-50 shadow-[0px_0px_0px_1px_rgba(239,68,68,0.2)] rounded-lg hover:bg-red-100 transition-colors"
              >
                Delete
              </button>
              <RawButton
                queryKey={['job', namespace!, name!]}
                loadYaml={() => api.getJobYaml(namespace!, name!)}
                resource="Job"
                subtitle={`${namespace}/${name}`}
              />
            </div>
          </div>
        </div>

        {/* Tab Bar */}
        <div className="tabbar">
          <nav className="tabbar-nav" aria-label="Tabs">
            {JOB_TABS.map((tab) => {
              const isActive = activeTab === tab.id;
              if (tab.id === 'logs' && (!hasLogs || isLost)) return null;
              if ((tab.id === 'diff' || tab.id === 'files' || tab.id === 'todo' || tab.id === 'transcript') && isLost) return null;
              return (
                <button
                  key={tab.id}
                  onClick={() => handleTabChange(tab.id)}
                  className={`tab ${
                    isActive
                      ? 'tab-active'
                      : 'tab-idle'
                  }`}
                >
                  <span className={isActive ? 'text-primary-600' : 'text-stone-400'}>{tab.icon}</span>
                  {tab.label}
                </button>
              );
            })}
          </nav>
        </div>

        {/* Overview Tab */}
        {activeTab === 'overview' && (
          <div className="px-6 py-5 space-y-5">
            {quotaDeniedCondition && (
              <div role="alert" className="rounded-xl border border-red-200 bg-red-50 px-4 py-3">
                <p className="text-sm font-medium text-red-800">
                  Denied by quota (strict): {quotaDeniedMessage}
                </p>
              </div>
            )}
            {!quotaDeniedCondition && quotaWarningLabel && (
              <div role="alert" className="rounded-xl border border-amber-200 bg-amber-50 px-4 py-3">
                <div className="flex items-start justify-between gap-4">
                  <p className="text-sm text-amber-800">
                    <span className="font-semibold">Held for quota:</span> {quotaHoldMessage}{' '}
                    It will not start until you override or re-apply it.
                  </p>
                  <button
                    onClick={() => quotaOverrideMutation.mutate()}
                    disabled={quotaOverrideMutation.isPending}
                    className="shrink-0 inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-white bg-amber-600 rounded-lg hover:bg-amber-700 transition-colors disabled:opacity-60"
                  >
                    {quotaOverrideMutation.isPending && (
                      <span className="inline-block h-3 w-3 animate-spin rounded-full border-2 border-white/40 border-t-white"></span>
                    )}
                    Start anyway
                  </button>
                </div>
              </div>
            )}
            {/* Job Action Bar */}
            <JobActionBar
              namespace={namespace!}
              name={name!}
              agentName={job.agentRef?.name}
              jobId={job.jobId}
              engine={job.worker?.engine}
              workerStatus={job.worker?.status}
              isCompleted={job.phase === 'Completed' || job.phase === 'Failed'}
              hasUncommitted={(job.worker?.diff?.files ?? 0) > 0}
            />
            {/* Labels */}
            {job.labels && Object.keys(job.labels).length > 0 && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Labels</h3>
                <Labels labels={job.labels} />
              </div>
            )}

            {/* Tracker Task */}
            {(job.trackerTask || safeTrackerUrl) && (
              <div data-testid="job-tracker-task">
                <h3 className="text-xs font-display font-semibold text-stone-500 tracking-wider mb-3">Tracker Task</h3>
                {safeTrackerUrl ? (
                  <a
                    href={safeTrackerUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="inline-flex items-center gap-2 bg-stone-50 dark:bg-stone-800 rounded-lg px-4 py-2.5 border border-stone-200 dark:border-stone-700 hover:border-stone-300 dark:hover:border-stone-600 transition-colors text-sm font-medium text-stone-700 dark:text-stone-200"
                  >
                    <span>{job.trackerTask ? `Tracker Task ${job.trackerTask}` : 'Tracker Task'}</span>
                    <svg className="w-3.5 h-3.5 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                      <path d="M14 3h7v7M10 14L21 3M21 14v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5" strokeLinecap="round" strokeLinejoin="round" />
                    </svg>
                  </a>
                ) : (
                  <span className="inline-flex items-center gap-2 bg-stone-50 dark:bg-stone-800 rounded-lg px-4 py-2.5 border border-stone-200 dark:border-stone-700 text-sm font-mono text-stone-700 dark:text-stone-200">
                    {job.trackerTask}
                  </span>
                )}
              </div>
            )}

            {/* Agent */}
            {job.agentRef && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Agent</h3>
                <Link
                  to={`/agents/${job.namespace}/${job.agentRef.name}`}
                  className="inline-flex items-center gap-2 bg-violet-50 rounded-lg px-4 py-2.5 border border-violet-200 hover:border-violet-300 transition-colors group"
                >
                  <svg className="w-4 h-4 text-violet-500" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                    <rect x="5" y="11" width="14" height="10" rx="2" />
                    <circle cx="9" cy="16" r="1" />
                    <circle cx="15" cy="16" r="1" />
                    <path d="M9 7L9 4M15 7L15 4M12 7L12 2" />
                  </svg>
                  <span className="text-sm font-medium text-violet-700 group-hover:text-violet-800">{job.agentRef.name}</span>
                  {job.worker?.engine && (
                    <span className="text-xs font-mono px-1.5 py-0.5 rounded bg-violet-100 text-violet-700">
                      {engineDisplayName(job.worker.engine)}
                    </span>
                  )}
                  <svg className="w-3.5 h-3.5 text-violet-400 group-hover:text-violet-600 transition-colors" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                    <path d="M9 5l7 7-7 7" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                </Link>
              </div>
            )}

            {/* Template */}
            {job.templateRef && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Template</h3>
                <Link
                  to={`/templates/${job.namespace}/${job.templateRef.name}`}
                  className="inline-flex items-center gap-2 bg-teal-50 rounded-lg px-4 py-2.5 border border-teal-200 hover:border-teal-300 transition-colors group"
                >
                  <svg className="w-4 h-4 text-teal-500" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                    <rect x="3" y="3" width="7" height="7" rx="1" />
                    <rect x="14" y="3" width="7" height="7" rx="1" />
                    <rect x="3" y="14" width="7" height="7" rx="1" />
                    <rect x="14" y="14" width="7" height="7" rx="1" />
                  </svg>
                  <span className="text-sm font-medium text-teal-700 group-hover:text-teal-800">{job.templateRef.name}</span>
                  <svg className="w-3.5 h-3.5 text-teal-400 group-hover:text-teal-600 transition-colors" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                    <path d="M9 5l7 7-7 7" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                </Link>
              </div>
            )}

            <div className="grid grid-cols-2 gap-x-6 gap-y-4">
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">Duration</dt>
                <dd className="mt-1.5 text-sm text-stone-800 font-mono text-xs">{job.duration || '-'}</dd>
              </div>
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">Start Time</dt>
                <dd className="mt-1.5 text-sm text-stone-800">
                  {job.startTime ? <TimeAgo date={job.startTime} /> : '-'}
                </dd>
              </div>
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">Completion</dt>
                <dd className="mt-1.5 text-sm text-stone-800">
                  {job.completionTime ? <TimeAgo date={job.completionTime} /> : '-'}
                </dd>
              </div>
              {job.timeout && (
                <div>
                  <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">Timeout</dt>
                  <dd className="mt-1.5 text-sm text-stone-800 font-mono text-xs">{job.timeout}</dd>
                </div>
              )}
              {job.podName && (
                <div>
                  <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">Pod</dt>
                  <dd className="mt-1.5 text-sm text-stone-800 font-mono text-xs">
                    {job.namespace}/{job.podName}
                  </dd>
                </div>
              )}
            </div>

            {job.description && (
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Description</dt>
                <dd className="bg-stone-50 rounded-lg p-4 border border-stone-100">
                  <pre className="text-sm text-stone-700 whitespace-pre-wrap font-body leading-relaxed">{job.description}</pre>
                </dd>
              </div>
            )}

            <JobWorkerPanel job={job} />
            <JobActionsPanel job={job} />

            {/* Session Summary */}
            {job.session && (
              <SessionPanel session={job.session} />
            )}

            <ConditionsSection conditions={visibleConditions} />
          </div>
        )}

        {/* Diff Tab */}
        {activeTab === 'diff' && job.worker?.status !== 'lost' && (
          <div className="px-6 py-5">
            <JobDiffViewer namespace={namespace!} name={name!} />
          </div>
        )}

        {/* Files Tab */}
        {activeTab === 'files' && job.worker?.status !== 'lost' && (
          <div className="px-6 py-5">
            <JobFilesViewer
              namespace={namespace!}
              name={name!}
              project={job.worker?.worktree?.match(/\.agent-jobs\/([^/]+)\//)?.[1]}
              worktree={job.worker?.worktree}
            />
          </div>
        )}

        {/* Todo Tab */}
        {activeTab === 'todo' && job.worker?.status !== 'lost' && (
          <div className="px-6 py-5">
            <JobTodoViewer namespace={namespace!} name={name!} />
          </div>
        )}

        {/* Transcript Tab */}
        {activeTab === 'transcript' && job.worker?.status !== 'lost' && (
          <div className="p-4">
            <JobTranscriptViewer
              namespace={namespace!}
              name={name!}
              isRunning={job.phase === 'Running'}
            />
            <JobReport job={job} />
          </div>
        )}

        {/* Logs Tab */}
        {activeTab === 'logs' && hasLogs && job.worker?.status !== 'lost' && (
          <div className="p-4">
            <LogViewer
              namespace={namespace!}
              jobName={name!}
              podName={job.podName}
              isRunning={job.phase === 'Running'}
              job={job}
            />
          </div>
        )}

        {/* Access Tab */}
        {activeTab === 'access' && (
          <div className="px-6 py-5">
            <AccessTab
              ownerKind="jobs"
              namespace={job.namespace}
              name={job.name}
              access={job.access}
              accessStatus={job.accessStatus}
              generation={job.generation}
              finished={job.phase === 'Completed' || job.phase === 'Failed'}
            />
          </div>
        )}
      </div>

      <ConfirmDialog
        open={showDeleteDialog}
        title="Delete Job"
        message={`Are you sure you want to delete job "${name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={() => {
          setShowDeleteDialog(false);
          deleteMutation.mutate();
        }}
        onCancel={() => setShowDeleteDialog(false)}
      />
    </div>
  );
}

export default JobDetailPage;
