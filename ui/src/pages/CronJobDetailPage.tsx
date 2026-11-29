import React, { useState } from 'react';
import { useParams, Link, useNavigate, useLocation } from 'react-router-dom';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api from '../api/client';
import StatusBadge from '../components/StatusBadge';
import Labels from '../components/Labels';
import TimeAgo from '../components/TimeAgo';
import ConfirmDialog from '../components/ConfirmDialog';
import Breadcrumbs from '../components/Breadcrumbs';
import YamlViewer from '../components/YamlViewer';
import { DetailSkeleton } from '../components/Skeleton';
import { useToast } from '../contexts/ToastContext';
import { describeCronExpression } from '../utils/cron';

type CronJobTabId = 'overview' | 'history' | 'yaml';

const CRONJOB_TABS: { id: CronJobTabId; label: string; icon: React.ReactNode }[] = [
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
    id: 'history',
    label: 'Execution History',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="12" cy="12" r="10" />
        <polyline points="12 6 12 12 16 14" />
      </svg>
    ),
  },
  {
    id: 'yaml',
    label: 'YAML',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <polyline points="16 18 22 12 16 6" />
        <polyline points="8 6 2 12 8 18" />
      </svg>
    ),
  },
];

function CronJobDetailPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const location = useLocation();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const [deleteJobName, setDeleteJobName] = useState<string | null>(null);

  const hashTab = location.hash.replace('#', '') as CronJobTabId;
  const initialTab: CronJobTabId = ['overview', 'history', 'yaml'].includes(hashTab) ? hashTab : 'overview';
  const [activeTab, setActiveTab] = useState<CronJobTabId>(initialTab);

  const handleTabChange = (tab: CronJobTabId) => {
    setActiveTab(tab);
    window.history.replaceState(null, '', `${location.pathname}#${tab}`);
  };

  const { data: cronJob, isLoading, error } = useQuery({
    queryKey: ['cronjob', namespace, name],
    queryFn: () => api.getCronJob(namespace!, name!),
    refetchInterval: 3000,
    enabled: !!namespace && !!name,
  });

  const { data: historyData } = useQuery({
    queryKey: ['cronjob-history', namespace, name],
    queryFn: () => api.getCronJobHistory(namespace!, name!, { limit: 20, sortOrder: 'desc' }),
    refetchInterval: 5000,
    enabled: !!namespace && !!name,
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteCronJob(namespace!, name!),
    onSuccess: () => {
      addToast(`CronJob "${name}" deleted successfully`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjobs'] });
      navigate('/cronjobs');
    },
    onError: (err: Error) => {
      addToast(`Failed to delete CronJob: ${err.message}`, 'error');
    },
  });

  const triggerMutation = useMutation({
    mutationFn: () => api.triggerCronJob(namespace!, name!),
    onSuccess: () => {
      addToast(`CronJob "${name}" triggered successfully`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['cronjob-history', namespace, name] });
    },
    onError: (err: Error) => {
      addToast(`Failed to trigger CronJob: ${err.message}`, 'error');
    },
  });

  const suspendMutation = useMutation({
    mutationFn: () => api.suspendCronJob(namespace!, name!),
    onSuccess: () => {
      addToast(`CronJob "${name}" suspended`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
    },
    onError: (err: Error) => {
      addToast(`Failed to suspend CronJob: ${err.message}`, 'error');
    },
  });

  const resumeMutation = useMutation({
    mutationFn: () => api.resumeCronJob(namespace!, name!),
    onSuccess: () => {
      addToast(`CronJob "${name}" resumed`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
    },
    onError: (err: Error) => {
      addToast(`Failed to resume CronJob: ${err.message}`, 'error');
    },
  });

  const deleteJobMutation = useMutation({
    mutationFn: (job: { namespace: string; name: string }) => api.deleteJob(job.namespace, job.name),
    onSuccess: (_data, variables) => {
      addToast(`Job "${variables.name}" deleted successfully`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjob-history', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err: Error) => {
      addToast(`Failed to delete job: ${err.message}`, 'error');
    },
  });

  const isAtRetainedLimit = cronJob && cronJob.maxRetainedJobs && cronJob.maxRetainedJobs > 0
    ? (historyData?.total ?? historyData?.pagination?.totalCount ?? 0) >= cronJob.maxRetainedJobs
    : false;

  if (isLoading) {
    return <DetailSkeleton />;
  }

  if (deleteMutation.isPending || deleteMutation.isSuccess) {
    return (
      <div className="text-center py-16">
        <div className="inline-block animate-spin rounded-full h-6 w-6 border-2 border-stone-200 border-t-stone-600"></div>
        <p className="mt-3 text-sm text-stone-400">Deleting CronJob...</p>
      </div>
    );
  }

  if (error || !cronJob) {
    const errorMessage = (error as Error)?.message || 'Not found';
    const isNotFound = errorMessage.includes('not found');
    return (
      <div className="bg-red-50 border border-red-200 rounded-xl p-6 animate-fade-in">
        <h3 className="font-display text-base font-semibold text-red-800 mb-2">
          {isNotFound ? 'CronJob Not Found' : 'Error Loading CronJob'}
        </h3>
        <p className="text-sm text-red-600 mb-4">
          {isNotFound
            ? `The CronJob "${name}" in namespace "${namespace}" does not exist.`
            : errorMessage}
        </p>
        <Link
          to="/cronjobs"
          className="inline-flex items-center px-4 py-2 text-sm font-medium text-red-700 bg-red-100 rounded-lg hover:bg-red-200 transition-colors"
        >
          Back to CronJobs
        </Link>
      </div>
    );
  }

  const history = historyData?.jobs || [];

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'CronJobs', to: '/cronjobs' },
        { label: namespace!, isNamespace: true },
        { label: name! },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <div className="flex items-center gap-2.5">
                <h2 className="font-display text-xl font-bold text-stone-900">{cronJob.name}</h2>
                {cronJob.suspend ? (
                  <span className="inline-flex items-center text-xs font-medium text-stone-500">
                    <span className="mr-1.5 inline-flex rounded-full h-1.5 w-1.5 bg-stone-400" />
                    Suspended
                  </span>
                ) : (
                  <span className="inline-flex items-center text-xs font-medium text-emerald-700">
                    <span className="mr-1.5 inline-flex rounded-full h-1.5 w-1.5 bg-emerald-400" />
                    Enabled
                  </span>
                )}
              </div>
              <p className="text-sm text-stone-400 mt-0.5 font-mono text-xs">{cronJob.namespace}</p>
            </div>
            <div className="flex items-center space-x-2">
              <button
                onClick={() => triggerMutation.mutate()}
                disabled={triggerMutation.isPending || !!isAtRetainedLimit}
                title={isAtRetainedLimit ? `Cannot trigger: max retained jobs (${cronJob.maxRetainedJobs}) reached. Delete old jobs first.` : 'Trigger a new job now'}
                className={`px-3 py-1.5 text-xs font-medium border rounded-lg transition-colors ${
                  isAtRetainedLimit
                    ? 'text-stone-400 bg-stone-50 border-stone-200 cursor-not-allowed'
                    : 'text-primary-700 bg-primary-50 border-primary-200 hover:bg-primary-100'
                }`}
              >
                {triggerMutation.isPending ? 'Triggering...' : 'Run Now'}
              </button>
              {cronJob.suspend ? (
                <button
                  onClick={() => resumeMutation.mutate()}
                  disabled={resumeMutation.isPending}
                  className="px-3 py-1.5 text-xs font-medium text-emerald-700 bg-emerald-50 border border-emerald-200 rounded-lg hover:bg-emerald-100 transition-colors"
                >
                  {resumeMutation.isPending ? 'Resuming...' : 'Resume'}
                </button>
              ) : (
                <button
                  onClick={() => suspendMutation.mutate()}
                  disabled={suspendMutation.isPending}
                  className="px-3 py-1.5 text-xs font-medium text-amber-700 bg-amber-50 border border-amber-200 rounded-lg hover:bg-amber-100 transition-colors"
                >
                  {suspendMutation.isPending ? 'Suspending...' : 'Suspend'}
                </button>
              )}
              <button
                onClick={() => setShowDeleteDialog(true)}
                disabled={deleteMutation.isPending}
                className="px-3 py-1.5 text-xs font-medium text-red-600 bg-red-50 border border-red-200 rounded-lg hover:bg-red-100 transition-colors"
              >
                Delete
              </button>
            </div>
          </div>
        </div>

        {/* Tab Bar */}
        <div className="px-2 sm:px-6 border-b border-stone-100 bg-stone-50/50 overflow-x-auto">
          <nav className="flex space-x-1 -mb-px min-w-max" aria-label="Tabs">
            {CRONJOB_TABS.map((tab) => {
              const isActive = activeTab === tab.id;
              return (
                <button
                  key={tab.id}
                  onClick={() => handleTabChange(tab.id)}
                  className={`flex items-center gap-1.5 px-3 py-2.5 text-xs font-medium border-b-2 transition-colors ${
                    isActive
                      ? 'border-primary-600 text-primary-700'
                      : 'border-transparent text-stone-500 hover:text-stone-700 hover:border-stone-300'
                  }`}
                >
                  <span className={isActive ? 'text-primary-600' : 'text-stone-400'}>{tab.icon}</span>
                  {tab.label}
                  {tab.id === 'history' && history.length > 0 && (
                    <span className={`text-[10px] px-1.5 py-0.5 rounded-full font-medium ${
                      isActive ? 'bg-primary-100 text-primary-600' : 'bg-stone-200 text-stone-500'
                    }`}>
                      {historyData?.pagination?.totalCount || history.length}
                    </span>
                  )}
                </button>
              );
            })}
          </nav>
        </div>

        {/* Overview Tab */}
        {activeTab === 'overview' && (
          <div className="px-6 py-5 space-y-5">
            {/* Labels */}
            {cronJob.labels && Object.keys(cronJob.labels).length > 0 && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Labels</h3>
                <Labels labels={cronJob.labels} />
              </div>
            )}

            {/* Agent */}
            {cronJob.jobTemplate.agentRef && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Agent</h3>
                <Link
                  to={`/agents/${cronJob.namespace}/${cronJob.jobTemplate.agentRef.name}`}
                  className="inline-flex items-center gap-2 bg-violet-50 rounded-lg px-4 py-2.5 border border-violet-200 hover:border-violet-300 transition-colors group"
                >
                  <svg className="w-4 h-4 text-violet-500" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                    <rect x="5" y="11" width="14" height="10" rx="2" />
                    <circle cx="9" cy="16" r="1" />
                    <circle cx="15" cy="16" r="1" />
                    <path d="M9 7L9 4M15 7L15 4M12 7L12 2" />
                  </svg>
                  <span className="text-sm font-medium text-violet-700 group-hover:text-violet-800">{cronJob.jobTemplate.agentRef.name}</span>
                  <svg className="w-3.5 h-3.5 text-violet-400 group-hover:text-violet-600 transition-colors" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                    <path d="M9 5l7 7-7 7" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                </Link>
              </div>
            )}

            {/* Template */}
            {cronJob.jobTemplate.templateRef && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Template</h3>
                <Link
                  to={`/templates/${cronJob.namespace}/${cronJob.jobTemplate.templateRef.name}`}
                  className="inline-flex items-center gap-2 bg-teal-50 rounded-lg px-4 py-2.5 border border-teal-200 hover:border-teal-300 transition-colors group"
                >
                  <svg className="w-4 h-4 text-teal-500" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                    <rect x="3" y="3" width="7" height="7" rx="1" />
                    <rect x="14" y="3" width="7" height="7" rx="1" />
                    <rect x="3" y="14" width="7" height="7" rx="1" />
                    <rect x="14" y="14" width="7" height="7" rx="1" />
                  </svg>
                  <span className="text-sm font-medium text-teal-700 group-hover:text-teal-800">{cronJob.jobTemplate.templateRef.name}</span>
                  <svg className="w-3.5 h-3.5 text-teal-400 group-hover:text-teal-600 transition-colors" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                    <path d="M9 5l7 7-7 7" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                </Link>
              </div>
            )}

            {/* Schedule */}
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4">Schedule</h3>
              <div className="grid grid-cols-2 gap-x-6 gap-y-4">
                <div>
                  <dt className="text-xs text-stone-400">Cron Expression</dt>
                  <dd className="mt-1 text-sm text-stone-800 font-mono">{cronJob.schedule}</dd>
                  {describeCronExpression(cronJob.schedule) && (
                    <dd className="mt-0.5 text-xs text-primary-600">{describeCronExpression(cronJob.schedule)}</dd>
                  )}
                </div>
                <div>
                  <dt className="text-xs text-stone-400">Timezone</dt>
                  <dd className="mt-1 text-sm text-stone-800 font-mono">{cronJob.timeZone || 'UTC'}</dd>
                </div>
                <div>
                  <dt className="text-xs text-stone-400">Concurrency Policy</dt>
                  <dd className="mt-1 text-sm text-stone-800">{cronJob.concurrencyPolicy}</dd>
                </div>
                {cronJob.startingDeadlineSeconds !== undefined && (
                  <div>
                    <dt className="text-xs text-stone-400">Starting Deadline</dt>
                    <dd className="mt-1 text-sm text-stone-800 font-mono">{cronJob.startingDeadlineSeconds}s</dd>
                  </div>
                )}
              </div>
            </div>

            {/* Execution */}
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4">Execution</h3>
              <div className="grid grid-cols-2 gap-x-6 gap-y-4">
                <div>
                  <dt className="text-xs text-stone-400">Total Executions</dt>
                  <dd className="mt-1 text-sm text-stone-800 font-mono">{cronJob.totalExecutions}</dd>
                </div>
                <div>
                  <dt className="text-xs text-stone-400">Running Jobs</dt>
                  <dd className="mt-1 text-sm text-stone-800 font-mono">{cronJob.active}</dd>
                </div>
                <div>
                  <dt className="text-xs text-stone-400">Last Scheduled</dt>
                  <dd className="mt-1 text-sm text-stone-800">
                    {cronJob.lastScheduleTime ? <TimeAgo date={cronJob.lastScheduleTime} /> : '-'}
                  </dd>
                </div>
                <div>
                  <dt className="text-xs text-stone-400">Next Schedule</dt>
                  <dd className="mt-1 text-sm text-stone-800">
                    {cronJob.nextScheduleTime ? <TimeAgo date={cronJob.nextScheduleTime} /> : '-'}
                  </dd>
                </div>
                <div>
                  <dt className="text-xs text-stone-400">Created</dt>
                  <dd className="mt-1 text-sm text-stone-800">
                    <TimeAgo date={cronJob.createdAt} />
                  </dd>
                </div>
                {cronJob.maxRetainedJobs !== undefined && cronJob.maxRetainedJobs > 0 && (
                  <div>
                    <dt className="text-xs text-stone-400">Max Retained Jobs</dt>
                    <dd className="mt-1 text-sm text-stone-800 font-mono">
                      {historyData?.total ?? historyData?.pagination?.totalCount ?? 0}/{cronJob.maxRetainedJobs}
                    </dd>
                    {isAtRetainedLimit && (
                      <p className="mt-1 text-xs text-amber-600">
                        Limit reached — delete old jobs or configure cleanup to free space
                      </p>
                    )}
                  </div>
                )}
              </div>
            </div>

            {cronJob.jobTemplate.description && (
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Description</dt>
                <dd className="bg-stone-50 rounded-lg p-4 border border-stone-100">
                  <pre className="text-sm text-stone-700 whitespace-pre-wrap font-body leading-relaxed">{cronJob.jobTemplate.description}</pre>
                </dd>
              </div>
            )}

            {cronJob.conditions && cronJob.conditions.length > 0 && (
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Conditions</dt>
                <dd className="space-y-2">
                  {cronJob.conditions.map((condition, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between">
                        <span className="font-medium text-sm text-stone-800">{condition.type}</span>
                        <span
                          className={`text-[11px] px-2 py-0.5 rounded-md border font-medium ${
                            condition.status === 'True'
                              ? 'bg-emerald-50 text-emerald-700 border-emerald-200'
                              : 'bg-stone-50 text-stone-500 border-stone-200'
                          }`}
                        >
                          {condition.status}
                        </span>
                      </div>
                      {condition.reason && (
                        <p className="text-xs text-stone-500 mt-1">Reason: {condition.reason}</p>
                      )}
                      {condition.message && (
                        <p className="text-xs text-stone-400 mt-1">{condition.message}</p>
                      )}
                    </div>
                  ))}
                </dd>
              </div>
            )}
          </div>
        )}

        {/* Execution History Tab */}
        {activeTab === 'history' && (
          <div>
            {isAtRetainedLimit && (
              <div className="mx-6 mt-4 flex items-start gap-3 bg-amber-50 border border-amber-200 rounded-lg px-4 py-3">
                <svg className="w-5 h-5 text-amber-500 shrink-0 mt-0.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z" />
                  <line x1="12" y1="9" x2="12" y2="13" />
                  <line x1="12" y1="17" x2="12.01" y2="17" />
                </svg>
                <div>
                  <p className="text-sm font-medium text-amber-800">
                    Max retained jobs limit reached ({cronJob.maxRetainedJobs})
                  </p>
                  <p className="text-xs text-amber-600 mt-0.5">
                    New jobs cannot be created. Delete old jobs or configure global cleanup (KubeOpenCodeConfig) to free space.
                  </p>
                </div>
              </div>
            )}
            {history.length === 0 ? (
              <div className="px-6 py-12 text-center text-stone-400 text-sm">
                No executions yet.
              </div>
            ) : (
              <div className="overflow-x-auto">
              <table className="min-w-full divide-y divide-stone-100">
                <thead className="bg-stone-50/60">
                  <tr>
                    <th className="px-5 py-3 text-left text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
                      Name
                    </th>
                    <th className="px-5 py-3 text-left text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
                      Status
                    </th>
                    <th className="px-5 py-3 text-left text-xs font-display font-semibold text-stone-500 uppercase tracking-wider hidden sm:table-cell">
                      Duration
                    </th>
                    <th className="px-5 py-3 text-left text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
                      Created
                    </th>
                    <th className="px-5 py-3 text-right text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
                      Actions
                    </th>
                  </tr>
                </thead>
                <tbody className="bg-white divide-y divide-stone-100">
                  {history.map((job) => (
                    <tr key={`${job.namespace}/${job.name}`} className="hover:bg-stone-50/60 transition-colors">
                      <td className="px-5 py-3.5 whitespace-nowrap">
                        <Link
                          to={`/jobs/${job.namespace}/${job.name}`}
                          className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
                        >
                          {job.name}
                        </Link>
                      </td>
                      <td className="px-5 py-3.5 whitespace-nowrap">
                        <div className="flex items-center gap-1.5">
                          <StatusBadge phase={job.phase || 'Pending'} />
                          {job.worker?.status && (
                            <span className={`px-1.5 py-0.5 rounded text-[10px] font-mono uppercase font-semibold ${
                              job.worker.status === 'running' ? 'bg-blue-100 text-blue-700' :
                              job.worker.status === 'done' ? 'bg-emerald-100 text-emerald-700' :
                              'bg-rose-100 text-rose-700'
                            }`}>
                              {job.worker.status}
                            </span>
                          )}
                          {job.worker?.diff && ((job.worker.diff.files ?? 0) > 0 || (job.worker.diff.additions ?? 0) > 0 || (job.worker.diff.deletions ?? 0) > 0) && (
                            <span className="text-[10px] font-mono text-stone-500">
                              <span className="text-emerald-600">+{job.worker.diff.additions}</span>/<span className="text-rose-600">-{job.worker.diff.deletions}</span>
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="px-5 py-3.5 whitespace-nowrap text-sm text-stone-400 hidden sm:table-cell font-mono text-xs">
                        {job.duration || '-'}
                      </td>
                      <td className="px-5 py-3.5 whitespace-nowrap text-xs text-stone-400">
                        <TimeAgo date={job.createdAt} />
                      </td>
                      <td className="px-5 py-3.5 whitespace-nowrap text-right">
                        <button
                          onClick={() => setDeleteJobName(job.name)}
                          disabled={deleteJobMutation.isPending}
                          className="text-stone-400 hover:text-red-600 transition-colors p-1 rounded hover:bg-red-50"
                          title="Delete job"
                        >
                          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                            <polyline points="3 6 5 6 21 6" />
                            <path d="M19 6v14a2 2 0 01-2 2H7a2 2 0 01-2-2V6m3 0V4a2 2 0 012-2h4a2 2 0 012 2v2" />
                            <line x1="10" y1="11" x2="10" y2="17" />
                            <line x1="14" y1="11" x2="14" y2="17" />
                          </svg>
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
              </div>
            )}

            {historyData?.pagination && historyData.pagination.totalCount > 20 && (
              <div className="px-5 py-3 border-t border-stone-100 text-xs text-stone-400">
                Showing {Math.min(20, historyData.pagination.totalCount)} of {historyData.pagination.totalCount} executions
              </div>
            )}
          </div>
        )}

        {/* YAML Tab */}
        {activeTab === 'yaml' && (
          <div className="p-4">
            <YamlViewer
              queryKey={['cronjob-yaml', namespace!, name!]}
              fetchYaml={() => api.getCronJobYaml(namespace!, name!)}
              onSave={async (yaml) => {
                await api.updateCronJobYaml(namespace!, name!, yaml);
                queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
              }}
              defaultOpen
              hideToggle
            />
          </div>
        )}
      </div>

      <ConfirmDialog
        open={showDeleteDialog}
        title="Delete CronJob"
        message={`Are you sure you want to delete CronJob "${name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={() => {
          setShowDeleteDialog(false);
          deleteMutation.mutate();
        }}
        onCancel={() => setShowDeleteDialog(false)}
      />

      <ConfirmDialog
        open={!!deleteJobName}
        title="Delete Job"
        message={`Are you sure you want to delete job "${deleteJobName}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={() => {
          if (deleteJobName && namespace) {
            deleteJobMutation.mutate({ namespace, name: deleteJobName });
          }
          setDeleteJobName(null);
        }}
        onCancel={() => setDeleteJobName(null)}
      />
    </div>
  );
}

export default CronJobDetailPage;
