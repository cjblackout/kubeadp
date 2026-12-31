import React, { useState } from 'react';
import { useParams, Link, useNavigate } from 'react-router-dom';
import { useHashTab } from '../hooks/useHashTab';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import StatusBadge from '../components/StatusBadge';
import { jobStateLabel } from '../utils/jobStatus';
import { formatDateTime } from '../utils/time';
import OriginChip from '../components/OriginChip';
import Labels from '../components/Labels';
import LogViewer from '../components/LogViewer';
import SessionPanel from '../components/SessionPanel';
import TimeAgo from '../components/TimeAgo';
import HindsightMemoryRows from '../components/HindsightMemoryRows';
import { DisplayName, displayNameText } from '../components/DisplayName';
import ConfirmDialog from '../components/ConfirmDialog';
import JobActionBar from '../components/JobActionBar';
import { JobWorkerPanel, JobActionsPanel } from '../components/JobWorkerPanel';
import EffectiveSettingsPanel from '../components/EffectiveSettingsPanel';
import FilesViewer from '../components/FilesViewer';
import JobDiffViewer from '../components/JobDiffViewer';
import JobTodoViewer from '../components/JobTodoViewer';
import JobTranscriptViewer from '../components/JobTranscriptViewer';
import { JobReport } from '../components/JobReport';
import ConditionsSection from '../components/ConditionsSection';
import CopyButton from '../components/CopyButton';
import { useToast } from '../contexts/ToastContext';
import AccessTab from '../components/AccessTab';
import { ActionIconButton, RestartIcon, StopIcon } from '../components/ActionIconButtons';
import ResourceDetailPage, { type DetailTab } from '../components/ResourceDetailPage';

type JobTabId = 'overview' | 'transcript' | 'logs' | 'diff' | 'files' | 'todo' | 'access';

const JOB_TABS: readonly DetailTab<JobTabId>[] = [
  { id: 'overview', label: 'Overview' },
  { id: 'diff', label: 'Diff' },
  { id: 'files', label: 'Files' },
  { id: 'todo', label: 'To-Do List' },
  { id: 'transcript', label: 'Transcript' },
  { id: 'logs', label: 'Logs' },
  { id: 'access', label: 'Access' },
];

const TAB_IDS: readonly JobTabId[] = JOB_TABS.map((t) => t.id);

function JobDetailPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [showStopDialog, setShowStopDialog] = useState(false);
  const [showEditNameDialog, setShowEditNameDialog] = useState(false);
  const [editName, setEditName] = useState('');
  const [deleting, setDeleting] = useState(false);

  const [activeTab, handleTabChange] = useHashTab(TAB_IDS, 'overview');

  const { data: job, isLoading, error } = useQuery({
    queryKey: ['job', namespace, name],
    queryFn: () => api.getJob(namespace!, name!),
    refetchInterval: deleting ? false : 3000,
    enabled: !!namespace && !!name && !deleting,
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

  const editNameMutation = useMutation({
    mutationFn: () =>
      api.patchJobDisplayName(namespace!, name!, editName.trim(), job?.generation),
    onSuccess: () => {
      addToast(`Job "${name}" display name updated`, 'success');
      setShowEditNameDialog(false);
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err: Error) => {
      addToast(`Failed to update display name: ${err.message}`, 'error');
    },
  });

  const quotaWarningLabel = job?.labels?.['kubeadp.io/quota-warning'];
  const quotaDeniedCondition = job?.conditions?.find((c) => c.type === 'QuotaDenied' && c.status === 'True');

  // Whether the current user may start a held job anyway (the right the
  // "Start Anyway" action requires); only fetched while the hold banner shows.
  const quotaOverrideRight = useQuery({
    queryKey: ['quota-override-right', namespace, name],
    queryFn: () => api.getQuotaOverrideRight(namespace!, name!),
    enabled: !!namespace && !!name && !!quotaWarningLabel && !quotaDeniedCondition,
    staleTime: 30_000,
  });
  const quotaOverrideAllowed = quotaOverrideRight.data?.allowed === true;

  if (isLoading || !job) {
    return (
      <ResourceDetailPage
        breadcrumbs={[{ label: 'Jobs', to: '/jobs' }, { label: name || '' }]}
        isLoading={isLoading}
        notFound={!isLoading && !job}
        error={error}
        errorResource="Job"
        notFoundDetail={`The job "${name}" in namespace "${namespace}" does not exist.`}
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

  const quotaHoldCondition = job.conditions?.find(
    (c) =>
      (c.type === 'QuotaWarning' || c.type === 'QuotaExceeded' || c.type === 'WaitingForQuota' || c.type === 'QuotaExhausted') &&
      c.status === 'True',
  );
  const quotaHoldMessage =
    quotaHoldCondition?.message || quotaWarningLabel || 'The job exceeds the agent provider quota.';
  const quotaDeniedMessage = quotaDeniedCondition?.message || quotaDeniedCondition?.reason || 'The agent provider quota is exhausted.';

  // The override note (the annotation name) is only part of the hold message
  // in Warn mode, so it is the single source of truth for whether "Start
  // anyway" applies to this hold.
  const quotaOverridePossible = quotaHoldMessage.includes('kubeadp.io/quota-override=true');
  const quotaNextCheckText = job.quotaNextCheck ? formatDateTime(job.quotaNextCheck) : '';

  const visibleTabs = JOB_TABS.filter((tab) => {
    if (tab.id === 'logs' && (!hasLogs || isLost)) return false;
    if ((tab.id === 'diff' || tab.id === 'files' || tab.id === 'todo' || tab.id === 'transcript') && isLost) return false;
    return true;
  });

  return (
    <ResourceDetailPage
      breadcrumbs={[
        { label: 'Jobs', to: '/jobs' },
        { label: displayNameText(job.name, job.displayName) },
      ]}
      title={<DisplayName name={job.name} displayName={job.displayName} />}
      titleBadges={<StatusBadge phase={jobStateLabel(job)} />}
      namespace={job.namespace}
      actions={
        <>
          <JobActionBar
            namespace={namespace!}
            name={name!}
            agentName={job.agentRef?.name}
            jobId={job.jobId}
            engine={job.worker?.engine}
            workerStatus={job.worker?.status}
            isCompleted={job.phase === 'Completed' || job.phase === 'Failed'}
            hasUncommitted={(job.worker?.diff?.files ?? 0) > 0}
            compactBeforeRetry={job.spec?.compaction?.beforeRetry ?? true}
            model={job.worker?.model || job.model}
          />
          {['Running', 'Queued', 'Pending'].includes(job.phase) && (
            <ActionIconButton
              label="Stop"
              onClick={() => setShowStopDialog(true)}
              disabled={stopMutation.isPending}
            >
              <StopIcon />
            </ActionIconButton>
          )}
          <ActionIconButton
            label="Rerun"
            onClick={() => navigate(`/jobs/create?rerun=${name}&namespace=${namespace}`)}
          >
            <RestartIcon />
          </ActionIconButton>
        </>
      }
      rawAction={{
        queryKey: ['job', namespace!, name!],
        loadYaml: () => api.getJobYaml(namespace!, name!),
        resource: 'Job',
        subtitle: `${namespace}/${name}`,
      }}
      editAction={
        job.phase !== 'Completed' && job.phase !== 'Failed'
          ? {
              onClick: () => {
                setEditName(job.displayName ?? '');
                setShowEditNameDialog(true);
              },
              label: 'Edit Display Name',
            }
          : undefined
      }
      deleteAction={{
        title: 'Delete Job',
        message: (
          <>
            Are you sure you want to delete job{' '}
            <DisplayName name={name!} displayName={job.displayName} />
            ? This action cannot be undone.
          </>
        ),
        onDelete: () => api.deleteJob(namespace!, name!),
        onDeletingChange: setDeleting,
        successMessage: `Job "${job.displayName || name}" deleted`,
        navigateTo: '/jobs',
        invalidateKeys: [['jobs']],
      }}
      tabs={visibleTabs}
      activeTab={activeTab}
      onTabChange={handleTabChange}
      afterCard={
        <>
          <ConfirmDialog
            open={showStopDialog}
            title="Stop Job"
            message={
              <>
                Stop job <DisplayName name={name!} displayName={job?.displayName} />? The run is terminated. The files are retained.
              </>
            }
            confirmLabel="Stop"
            variant="warning"
            onConfirm={() => {
              setShowStopDialog(false);
              stopMutation.mutate();
            }}
            onCancel={() => setShowStopDialog(false)}
          />
          <ConfirmDialog
            open={showEditNameDialog}
            title="Edit Display Name"
            message={
              <div>
                <label
                  className="block text-[11px] font-display font-medium text-stone-500 mb-1.5"
                  htmlFor="job-display-name-input"
                >
                  Display Name
                </label>
                <input
                  id="job-display-name-input"
                  type="text"
                  value={editName}
                  onChange={(e) => setEditName(e.target.value)}
                  placeholder="e.g. Fix login bug"
                  disabled={editNameMutation.isPending}
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400"
                />
              </div>
            }
            confirmLabel="Save"
            busy={editNameMutation.isPending}
            error={editNameMutation.error?.message ?? null}
            onConfirm={() => editNameMutation.mutate()}
            onCancel={() => setShowEditNameDialog(false)}
          />
        </>
      }
    >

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
                    Starts automatically when the quota allows it.
                    {quotaNextCheckText && (
                      <span className="block text-xs text-amber-700">Next check: {quotaNextCheckText}</span>
                    )}
                  </p>
                  {quotaOverridePossible && quotaOverrideAllowed && (
                    <button
                      onClick={() => quotaOverrideMutation.mutate()}
                      disabled={quotaOverrideMutation.isPending}
                      className="shrink-0 inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-white bg-amber-600 rounded-lg hover:bg-amber-700 transition-colors disabled:opacity-60"
                    >
                      {quotaOverrideMutation.isPending && (
                        <span className="inline-block h-3 w-3 animate-spin rounded-full border-2 border-white/40 border-t-white"></span>
                      )}
                      Start Anyway
                    </button>
                  )}
                </div>
              </div>
            )}
            {/* Labels */}
            {job.labels && Object.keys(job.labels).length > 0 && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Labels</h3>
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
                    className="inline-flex items-center gap-2 bg-stone-50 rounded-lg px-4 py-2.5 border border-stone-200 hover:border-stone-300 transition-colors text-sm font-medium text-stone-700"
                  >
                    <span>{job.trackerTask ? `Tracker Task ${job.trackerTask}` : 'Tracker Task'}</span>
                    <svg className="w-3.5 h-3.5 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                      <path d="M14 3h7v7M10 14L21 3M21 14v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5" strokeLinecap="round" strokeLinejoin="round" />
                    </svg>
                  </a>
                ) : (
                  <span className="inline-flex items-center gap-2 bg-stone-50 rounded-lg px-4 py-2.5 border border-stone-200 text-sm font-mono text-stone-700">
                    {job.trackerTask}
                  </span>
                )}
              </div>
            )}

            {/* Agent */}
            {job.agentRef && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Agent</h3>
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
                      <EngineLabel engine={job.worker.engine} />
                    </span>
                  )}
                  <svg className="w-3.5 h-3.5 text-violet-400 group-hover:text-violet-600 transition-colors" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                    <path d="M9 5l7 7-7 7" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                </Link>
              </div>
            )}

            <div className="grid grid-cols-2 gap-x-6 gap-y-4">
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500">Name</dt>
                <dd className="mt-1.5 text-xs text-stone-800 font-mono break-all">{job.name}</dd>
              </div>
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500">Job ID</dt>
                <dd className="mt-1.5 flex items-center gap-1 text-xs text-stone-800 font-mono" data-testid="job-local-id">
                  {job.jobId ? (
                    <>
                      <span>{job.jobId}</span>
                      <CopyButton text={job.jobId} label="Copy job ID" className="p-0.5 rounded text-stone-400 hover:text-stone-700" />
                    </>
                  ) : (
                    '—'
                  )}
                </dd>
              </div>
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500">Origin</dt>
                <dd className="mt-1.5">
                  <OriginChip job={job} />
                </dd>
              </div>
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500">Project</dt>
                <dd className="mt-1.5 text-sm text-stone-800">
                  {job.project ? (
                    <Link
                      to={`/projects/${job.namespace}/${job.project}`}
                      className="text-primary-600 hover:text-primary-700 font-medium"
                    >
                      {job.project}
                    </Link>
                  ) : (
                    '—'
                  )}
                  {job.project && job.repository && job.repository !== job.project && (
                    <span className="ml-1.5 text-xs text-stone-400 font-mono" title={job.repository}>
                      {job.repository}
                    </span>
                  )}
                </dd>
              </div>
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500">Duration</dt>
                <dd className="mt-1.5 text-sm text-stone-800 font-mono text-xs">{job.duration || '—'}</dd>
              </div>
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500">Start Time</dt>
                <dd className="mt-1.5 text-sm text-stone-800">
                  {job.startTime ? <TimeAgo date={job.startTime} /> : '—'}
                </dd>
              </div>
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500">Completion</dt>
                <dd className="mt-1.5 text-sm text-stone-800">
                  {job.completionTime ? <TimeAgo date={job.completionTime} /> : '—'}
                </dd>
              </div>
              {job.timeout && (
                <div>
                  <dt className="text-xs font-display font-semibold text-stone-500">Timeout</dt>
                  <dd className="mt-1.5 text-sm text-stone-800 font-mono text-xs">{job.timeout}</dd>
                </div>
              )}
              <HindsightMemoryRows
                bank={job.hindsightBank}
                memory={job.hindsightMemory}
              />
            </div>

            {job.description && (
              <div>
                <dt className="text-xs font-display font-semibold text-stone-500 mb-2">Description</dt>
                <dd className="bg-stone-50 rounded-lg p-4 border border-stone-100">
                  <pre className="text-sm text-stone-700 whitespace-pre-wrap font-body leading-relaxed">{job.description}</pre>
                </dd>
              </div>
            )}

            <EffectiveSettingsPanel effective={job.effective} />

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
            <FilesViewer
              kind="jobs"
              namespace={namespace!}
              name={name!}
              project={job.project}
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
    </ResourceDetailPage>
  );
}

export default JobDetailPage;
