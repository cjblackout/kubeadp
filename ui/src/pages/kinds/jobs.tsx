// Copyright Contributors to the kubeadp project

import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import api, { type Job, type ListJobsParams } from '../../api/client';
import AccessTab from '../../components/AccessTab';
import { ActionIconButton, RestartIcon, StopIcon } from '../../components/ActionIconButtons';
import ConditionsSection from '../../components/ConditionsSection';
import ConfirmDialog from '../../components/ConfirmDialog';
import CopyButton from '../../components/CopyButton';
import { DisplayName, displayNameText } from '../../components/DisplayName';
import { EditIconButton } from '../../components/EditIconButton';
import EffectiveSettingsPanel from '../../components/EffectiveSettingsPanel';
import { JobIcon } from '../../components/EmptyState';
import { EngineLabel } from '../../components/EngineLabel';
import FilesViewer from '../../components/FilesViewer';
import HindsightMemoryRows from '../../components/HindsightMemoryRows';
import JobActionBar from '../../components/JobActionBar';
import JobDiffViewer from '../../components/JobDiffViewer';
import JobForm from '../../components/JobForm';
import { JobReport } from '../../components/JobReport';
import JobTodoViewer from '../../components/JobTodoViewer';
import JobTranscriptViewer from '../../components/JobTranscriptViewer';
import { JobActionsPanel, JobWorkerPanel } from '../../components/JobWorkerPanel';
import Labels from '../../components/Labels';
import LogViewer from '../../components/LogViewer';
import OriginChip from '../../components/OriginChip';
import { DEFAULT_PAGE_SIZE, type ResourceColumn } from '../../components/ResourceTable';
import SessionPanel, { formatCost, formatTokens } from '../../components/SessionPanel';
import StatusBadge from '../../components/StatusBadge';
import TimeAgo from '../../components/TimeAgo';
import { useListParam } from '../../hooks/useFilterState';
import { jobStateLabel } from '../../utils/jobStatus';
import { LABEL_AGENT, LABEL_CRONJOB } from '../../utils/labels';
import { formatDateTime } from '../../utils/time';
import { addLabel, ageCol, monoLink, none, nsCol, projectCell, useFilterOptions } from './columns';
import { iconDiff, iconFile, iconFolder, iconGrid, iconList, iconLock, iconLog, iconTerminal } from './icons';
import { Facts, Section, type DetailFacts } from '../../components/detail';
import type { DetailContext, DetailTab, ResourceDetailKindSpec } from './types';

/** The server sorts all jobs before cutting the page: column key to API sort key. */
const JOB_SORT_KEYS: Record<string, ListJobsParams['sortBy']> = {
  name: 'name',
  namespace: 'namespace',
  state: 'state',
  project: 'project',
  source: 'agent',
  cost: 'cost',
  created: 'created',
};

const JOB_STATE_OPTIONS = [
  'Pending',
  'Queued',
  'Running',
  'Completed',
  'Failed',
  'Killed',
  'Lost',
  'Paused',
].map((value) => ({ value, label: value }));

const jobLost = (j: Job) => j.worker?.status === 'lost';
const jobHasLogs = (j: Job) => ['Running', 'Completed', 'Failed'].includes(j.phase);

export const jobTabs: DetailTab<Job>[] = [
  { id: 'overview', label: 'Overview', icon: iconGrid(), render: (ctx) => <JobOverview ctx={ctx} /> },
  {
    id: 'diff',
    label: 'Diff',
    icon: iconDiff(),
    padding: 'px-6 py-5',
    hidden: (ctx) => jobLost(ctx.item),
    render: (ctx) => <JobDiffViewer namespace={ctx.namespace!} name={ctx.name} />,
  },
  {
    id: 'files',
    label: 'Files',
    icon: iconFile(),
    padding: 'px-6 py-5',
    hidden: (ctx) => jobLost(ctx.item),
    render: (ctx) => (
      <FilesViewer
        kind="jobs"
        namespace={ctx.namespace!}
        name={ctx.name}
        project={ctx.item.project}
        worktree={ctx.item.worker?.worktree}
      />
    ),
  },
  {
    id: 'todo',
    label: 'To-Do List',
    icon: iconList(),
    padding: 'px-6 py-5',
    hidden: (ctx) => jobLost(ctx.item),
    render: (ctx) => <JobTodoViewer namespace={ctx.namespace!} name={ctx.name} />,
  },
  {
    id: 'transcript',
    label: 'Transcript',
    icon: iconFile(),
    padding: 'p-4',
    hidden: (ctx) => jobLost(ctx.item),
    render: (ctx) => (
      <>
        <JobTranscriptViewer namespace={ctx.namespace!} name={ctx.name} isRunning={ctx.item.phase === 'Running'} />
        <JobReport job={ctx.item} />
      </>
    ),
  },
  {
    id: 'logs',
    label: 'Logs',
    icon: iconLog(),
    padding: 'p-4',
    hidden: (ctx) => !jobHasLogs(ctx.item) || jobLost(ctx.item),
    render: (ctx) => (
      <LogViewer namespace={ctx.namespace!} jobName={ctx.name} isRunning={ctx.item.phase === 'Running'} job={ctx.item} />
    ),
  },
  {
    id: 'access',
    label: 'Access',
    icon: iconLock(),
    padding: 'px-6 py-5',
    render: (ctx) => (
      <AccessTab
        ownerKind="jobs"
        namespace={ctx.namespace!}
        name={ctx.name}
        access={ctx.item.access}
        accessStatus={ctx.item.accessStatus}
        generation={ctx.item.generation}
        finished={['Completed', 'Failed'].includes(ctx.item.phase)}
      />
    ),
  },
];

export const jobsKind: ResourceDetailKindSpec<Job> = {
  id: 'jobs',
  label: 'Job',
  noun: 'job',
  title: 'Jobs',
  subtitle: 'Non-interactive runs on agents.',
  filterPlaceholder: 'Filter jobs by name',
  defaultSort: ['created', 'desc'],
  queryKey: 'jobs',
  serverSort: true,
  useList: ({ namespace, isAllNamespaces, filters, sort }) => {
    const [page, setPage] = useState(1);
    const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE);
    const [stateFilter] = useListParam('state');
    const [agentFilter] = useListParam('agent');
    const [cronJobFilter] = useListParam('cronjob');

    useEffect(() => {
      setPage(1);
    }, [
      namespace,
      stateFilter.join(','),
      agentFilter.join(','),
      cronJobFilter.join(','),
      filters.name,
      filters.labelSelector,
      sort.key,
      sort.order,
    ]);

    const agentOptions = useFilterOptions('agents-for-filter', namespace, () =>
      (isAllNamespaces
        ? api.listAllAgents({ limit: 100, sortOrder: 'asc' })
        : api.listAgents(namespace, { limit: 100, sortOrder: 'asc' })
      ).then((r) => r.agents.map((a) => a.name)),
    );
    const cronJobOptions = useFilterOptions('cronjobs-for-filter', namespace, () =>
      (isAllNamespaces
        ? api.listAllCronJobs({ limit: 100, sortOrder: 'asc' })
        : api.listCronJobs(namespace, { limit: 100, sortOrder: 'asc' })
      ).then((r) => r.cronJobs.map((c) => c.name)),
    );

    const { data, isLoading, error, refetch } = useQuery({
      queryKey: [
        'jobs',
        namespace,
        page,
        pageSize,
        stateFilter.join(','),
        agentFilter.join(','),
        cronJobFilter.join(','),
        sort.key,
        sort.order,
        filters.name,
        filters.labelSelector,
      ],
      queryFn: () => {
        let labelSelector = addLabel(filters.labelSelector || '', LABEL_AGENT, agentFilter);
        labelSelector = addLabel(labelSelector, LABEL_CRONJOB, cronJobFilter);
        const params = {
          limit: pageSize,
          offset: (page - 1) * pageSize,
          sortBy: JOB_SORT_KEYS[sort.key],
          sortOrder: sort.order,
          name: filters.name || undefined,
          labelSelector: labelSelector || undefined,
          state: stateFilter.length > 0 ? stateFilter.join(',') : undefined,
        };
        return isAllNamespaces ? api.listAllJobs(params) : api.listJobs(namespace, params);
      },
      refetchInterval: (q) =>
        q.state.data?.jobs?.some((t) => ['Running', 'Queued', 'Pending'].includes(t.phase))
          ? 5000
          : 30000,
    });

    return {
      rows: useMemo(() => data?.jobs ?? [], [data]),
      isLoading,
      error,
      filtered: Boolean(
        filters.name ||
          filters.labelSelector ||
          stateFilter.length ||
          agentFilter.length ||
          cronJobFilter.length,
      ),
      onRetry: () => void refetch(),
      selects: [
        { param: 'state', label: 'State', options: JOB_STATE_OPTIONS },
        { param: 'agent', label: 'Agent', options: agentOptions },
        { param: 'cronjob', label: 'Cron Job', options: cronJobOptions },
      ],
      selectionView: [stateFilter, agentFilter, cronJobFilter],
      pagination: data?.pagination,
      page,
      pageSize,
      onPageChange: setPage,
      onPageSizeChange: (size) => {
        setPageSize(size);
        setPage(1);
      },
      onSortChange: () => setPage(1),
    };
  },
  columns: (rows, isAllNamespaces) => {
    const cols: ResourceColumn<Job>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (j) => displayNameText(j.name, j.displayName),
        render: (j) => (
          <div className="flex items-center gap-2 min-w-0">
            <Link
              to={`/jobs/${j.namespace}/${j.name}`}
              className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate"
            >
              <DisplayName name={j.name} displayName={j.displayName} />
            </Link>
          </div>
        ),
      },
      ...nsCol<Job>(isAllNamespaces, (j) => j.namespace, true),
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: jobStateLabel,
        render: (j) => (
          <div className="flex items-center gap-1.5">
            <StatusBadge phase={jobStateLabel(j)} />
            {j.labels?.['kubeadp.io/quota-warning'] ? (
              <span
                title={
                  j.quotaNextCheck
                    ? `Held for quota. Next check: ${formatDateTime(j.quotaNextCheck)}`
                    : 'Held for quota'
                }
                className="px-1.5 py-0.5 rounded text-[10px] font-mono font-semibold bg-amber-100 text-amber-700"
              >
                Held
              </span>
            ) : j.conditions?.some((c) => c.type === 'QuotaDenied' && c.status === 'True') ? (
              <span className="px-1.5 py-0.5 rounded text-[10px] font-mono font-semibold bg-rose-100 text-rose-700">
                Denied
              </span>
            ) : null}
          </div>
        ),
      },
      {
        key: 'project',
        label: 'Project',
        mobileLabel: 'Project',
        hideBelow: 'md',
        sortValue: (j) => j.project || '',
        render: (j) => projectCell(j.namespace, j.project, j.repository),
      },
      {
        key: 'worker',
        label: 'Engine',
        hideBelow: 'md',
        mobileRole: 'hidden',
        render: (j) =>
          j.worker?.engine ? (
            <EngineLabel engine={j.worker.engine} className="text-xs font-mono text-stone-600" />
          ) : (
            none
          ),
      },
      {
        key: 'labels',
        label: 'Labels',
        hideBelow: 'lg',
        mobileRole: 'hidden',
        render: (j) => <Labels labels={j.labels} maxDisplay={2} />,
      },
      {
        key: 'source',
        label: 'Agent',
        mobileLabel: 'Agent',
        sortValue: (j) => j.agentRef?.name || '',
        render: (j) =>
          j.agentRef ? monoLink(`/agents/${j.namespace}/${j.agentRef.name}`, j.agentRef.name) : none,
      },
      {
        key: 'duration',
        label: 'Duration',
        hideBelow: 'md',
        mobileLabel: 'Duration',
        render: (j) => <span className="text-stone-500 font-mono text-xs">{j.duration || '—'}</span>,
      },
      {
        key: 'cost',
        label: 'Cost',
        hideBelow: 'lg',
        mobileRole: 'hidden',
        align: 'right',
        sortValue: (j) => j.session?.summary?.cost ?? 0,
        render: (j) => (
          <span className="text-xs text-stone-500 font-mono">
            {j.session?.summary ? (
              <span
                title={
                  j.session.summary.tokenUsage
                    ? `${formatTokens(j.session.summary.tokenUsage.input || 0)} in / ${formatTokens(j.session.summary.tokenUsage.output || 0)} out tokens`
                    : ''
                }
              >
                {formatCost(j.session.summary.cost)}
              </span>
            ) : (
              '—'
            )}
          </span>
        ),
      },
      ageCol((j) => j.createdAt, 'created', true),
    ];
    // Without labels the column would only push the others out of view.
    return rows.some((j) => Object.keys(j.labels ?? {}).length > 0)
      ? cols
      : cols.filter((c) => c.key !== 'labels');
  },
  getRowKey: (j) => `${j.namespace}/${j.name}`,
  getName: (j) => j.displayName || j.name,
  getSelectionName: (j) => displayNameText(j.name, j.displayName),
  selection: {
    actions: [
      {
        label: 'Stop',
        done: 'stopped',
        run: (j) => api.stopJob(j.namespace, j.name),
        warning: 'Running and waiting jobs will be stopped.',
      },
      {
        label: 'Delete',
        done: 'deleted',
        run: (j) => api.deleteJob(j.namespace, j.name),
        warning: 'This action cannot be undone.',
        danger: true,
      },
    ],
    isComplete: (p, rows) => (p?.totalCount ?? 0) <= rows.length,
  },
  deleteOne: (j) => api.deleteJob(j.namespace, j.name),
  deleteMessage: (j) => (
    <>
      Are you sure you want to delete job <DisplayName name={j.name} displayName={j.displayName} />?
      This action cannot be undone.
    </>
  ),
  empty: {
    icon: <JobIcon />,
    title: 'No Jobs Found',
    description: 'Non-interactive runs of an agent.',
    filteredDescription: 'No job matches the filter.',
    link: { label: 'View Agents', to: '/agents' },
  },
  form: {
    renderCreate: ({ navigate }) => (
      <JobForm
        onSuccess={(job) => navigate(`/jobs/${job.namespace}/${job.name}`)}
        onCancel={() => navigate('/jobs')}
      />
    ),
  },
  detail: {
    queryKey: (ns, name) => ['job', ns, name],
    load: (ns, name) => api.getJob(ns!, name!),
    enabled: (ns, name) => !!ns && !!name,
    refetchInterval: 3000,
    getName: (j) => j.name,
    getDisplayName: (j) => j.displayName,
    status: (ctx) => <StatusBadge phase={jobStateLabel(ctx.item)} />,
    namespaceChip: (ctx) => ctx.item.namespace,
    breadcrumbs: (label) => [
      { label: 'Jobs', to: '/jobs' },
      { label },
    ],
    backTo: '/jobs',
    backLabel: 'Jobs',
    notFoundResource: 'Job',
    notFoundDetail: (name, ns) =>
      `The job "${name}" in namespace "${ns}" does not exist.`,
    deleteOne: (ns, name) => api.deleteJob(ns!, name!),
    deleteTitle: 'Delete Job',
    deleteMessage: (ctx) => (
      <>
        Are you sure you want to delete job{' '}
        <DisplayName name={ctx.item.name} displayName={ctx.item.displayName} />? This action cannot
        be undone.
      </>
    ),
    deleteToastMessage: (j) => `Job "${j.displayName || j.name}" deleted`,
    deleteErrorPrefix: 'Failed to delete job: ',
    deleteNavigate: '/jobs',
    deleteInvalidate: ['jobs'],
    actionButtons: (ctx) => [
      <JobActionBar
        key="job-action-bar"
        namespace={ctx.namespace!}
        name={ctx.name}
        agentName={ctx.item.agentRef?.name}
        jobId={ctx.item.jobId}
        engine={ctx.item.worker?.engine}
        workerStatus={ctx.item.worker?.status}
        isCompleted={['Completed', 'Failed'].includes(ctx.item.phase)}
        hasUncommitted={(ctx.item.worker?.diff?.files ?? 0) > 0}
        compactBeforeRetry={ctx.item.spec?.compaction?.beforeRetry ?? true}
        model={ctx.item.worker?.model || ctx.item.model}
      />,
      <JobActions key="job-actions" ctx={ctx} />,
    ],
    editButton: (ctx) => <JobEditName ctx={ctx} />,
    raw: {
      queryKey: (ns, name) => ['job', ns, name],
      loadYaml: (ns, name) => api.getJobYaml(ns!, name!),
      resource: 'Job',
      subtitle: (ns, name) => `${ns}/${name}`,
    },
    tabs: jobTabs,
    renderOverview: (ctx) => <JobOverview ctx={ctx} />,
  },
};

/** Header actions of a job: Stop (with its dialog) and Rerun. */
function JobActions({ ctx }: { ctx: DetailContext<Job> }) {
  const job = ctx.item;
  const [stopOpen, setStopOpen] = useState(false);
  const phase = job.phase;
  const showStop = ['Running', 'Queued', 'Pending'].includes(phase);

  const stop = useMutation({
    mutationFn: () => api.stopJob(job.namespace, job.name),
    onSuccess: () => {
      setStopOpen(false);
      ctx.addToast(`Job "${job.name}" stop requested`, 'success');
      ctx.invalidate();
    },
    onError: (e: Error) => ctx.addToast(`Failed to stop job: ${e.message}`, 'error'),
  });

  return (
    <>
      {showStop && (
        <ActionIconButton label="Stop" onClick={() => setStopOpen(true)} disabled={stop.isPending}>
          <StopIcon />
        </ActionIconButton>
      )}
      <ActionIconButton
        label="Rerun"
        onClick={() => ctx.navigate(`/jobs/create?rerun=${job.name}&namespace=${job.namespace}`)}
      >
        <RestartIcon />
      </ActionIconButton>
      <ConfirmDialog
        open={stopOpen}
        title="Stop Job"
        message={
          <>
            Stop job <DisplayName name={job.name} displayName={job.displayName} />? The run is
            terminated. The files are retained.
          </>
        }
        confirmLabel="Stop"
        variant="warning"
        busy={stop.isPending}
        onConfirm={() => stop.mutate()}
        onCancel={() => setStopOpen(false)}
      />
    </>
  );
}

function JobEditName({ ctx }: { ctx: DetailContext<Job> }) {
  const job = ctx.item;
  const [editOpen, setEditOpen] = useState(false);
  const [editName, setEditName] = useState('');
  const [editMsg, setEditMsg] = useState<string | null>(null);

  const edit = useMutation({
    mutationFn: () =>
      api.patchJobDisplayName(job.namespace, job.name, editName.trim(), job.generation),
    onSuccess: () => {
      setEditOpen(false);
      ctx.addToast(`Job "${job.name}" display name updated`, 'success');
      ctx.invalidate();
    },
    onError: (e: Error) => setEditMsg(e.message),
  });

  if (job.phase === 'Completed' || job.phase === 'Failed') return null;
  return (
    <>
      <EditIconButton
        label="Edit Display Name"
        onClick={() => {
          setEditName(job.displayName || '');
          setEditMsg(null);
          setEditOpen(true);
        }}
      />
      <ConfirmDialog
        open={editOpen}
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
              placeholder="e.g. Fix login bug"
              value={editName}
              onChange={(e) => setEditName(e.target.value)}
              className="w-full rounded-lg border border-stone-200 px-3 py-2 text-sm text-stone-800 focus:outline-none focus:ring-2 focus:ring-primary-500"
            />
          </div>
        }
        confirmLabel="Save"
        busy={edit.isPending}
        error={editMsg}
        onConfirm={() => edit.mutate()}
        onCancel={() => setEditOpen(false)}
      />
    </>
  );
}

function JobOverview({ ctx }: { ctx: DetailContext<Job> }) {
  const job = ctx.item;
  const namespace = ctx.namespace!;
  const name = ctx.name;
  const worker = job.worker;
  const phase = job.phase;
  const labels = job.labels ?? {};
  const conditions = job.conditions ?? [];
  const isLost = worker?.status === 'lost';
  const lostBannerShown = isLost && !!job.jobId;
  const visibleConditions = lostBannerShown
    ? conditions.filter((c) => c.type !== 'JobLost')
    : conditions;

  const quotaWarningLabel = labels['kubeadp.io/quota-warning'];
  const quotaDeniedCondition = conditions.find(
    (c) => c.type === 'QuotaDenied' && c.status === 'True',
  );
  const quotaHoldCondition = conditions.find(
    (c) =>
      ['QuotaWarning', 'QuotaExceeded', 'WaitingForQuota', 'QuotaExhausted'].includes(c.type) &&
      c.status === 'True',
  );
  const quotaHoldMessage =
    quotaHoldCondition?.message || quotaWarningLabel || 'The job exceeds the agent provider quota.';
  const quotaDeniedMessage =
    quotaDeniedCondition?.message ||
    quotaDeniedCondition?.reason ||
    'The agent provider quota is exhausted.';
  const quotaOverridePossible = quotaHoldMessage.includes('kubeadp.io/quota-override=true');

  const { data: right } = useQuery({
    queryKey: ['quota-override-right', namespace, name],
    queryFn: () => api.getQuotaOverrideRight(namespace, name),
    enabled: !!quotaWarningLabel && !quotaDeniedCondition,
    staleTime: 30000,
  });
  const quotaAllowed = right?.allowed === true;
  const override = useMutation({
    mutationFn: () => api.overrideJobQuota(namespace, name),
    onSuccess: () => {
      ctx.addToast(`Job "${name}" quota hold overridden — it will start`, 'success');
      ctx.invalidate();
    },
    onError: (e: Error) => ctx.addToast(`Failed to override quota: ${e.message}`, 'error'),
  });

  const trackerTask = job.trackerTask;
  const trackerUrl = job.trackerUrl;
  const safeTrackerUrl = trackerUrl && /^https?:\/\//i.test(trackerUrl);
  const hasTrackerBlock = Boolean(trackerTask || safeTrackerUrl);

  const facts: DetailFacts = [
    { label: 'Name', value: job.name },
    ...(job.jobId
      ? [
          {
            label: 'Job ID',
            value: (
              <span data-testid="job-local-id" className="inline-flex items-center gap-1 font-mono">
                {job.jobId}
                <CopyButton label="Copy job ID" text={job.jobId} />
              </span>
            ),
          },
        ]
      : []),
    { label: 'Origin', value: <OriginChip job={job} /> },
    {
      label: 'Project',
      value: job.project ? (
        <>
          <Link to={`/projects/${namespace}/${job.project}`} className="text-sm font-medium text-primary-600 hover:text-primary-700">
            {job.project}
          </Link>
          {job.repository && job.repository !== job.project && (
            <div className="text-xs text-stone-400">{job.repository}</div>
          )}
        </>
      ) : (
        '—'
      ),
    },
    { label: 'Duration', value: job.duration || '—' },
    { label: 'Start Time', value: job.startTime ? <TimeAgo date={job.startTime} /> : '—' },
    { label: 'Completion', value: job.completionTime ? <TimeAgo date={job.completionTime} /> : '—' },
    ...(job.timeout ? [{ label: 'Timeout', value: job.timeout }] : []),
    ...(job.hindsightBank || job.hindsightMemory
      ? [
          {
            label: 'Hindsight Memory',
            span: 2,
            value: <HindsightMemoryRows bank={job.hindsightBank} memory={job.hindsightMemory} />,
          },
        ]
      : []),
  ];

  return (
    <>
      {quotaDeniedCondition && (
        <div
          role="alert"
          className="rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700"
        >
          <span className="font-medium">Denied by quota (strict): </span>
          {quotaDeniedMessage}
        </div>
      )}
      {quotaHoldCondition && (
        <div
          role="alert"
          className="rounded-xl border border-amber-200 bg-amber-50 px-4 py-3 text-sm text-amber-700"
        >
          <span className="font-medium">Held for quota: </span>
          {quotaHoldMessage} Starts automatically when the quota allows it.
          {job.quotaNextCheck ? (
            <div className="mt-1">Next check: {formatDateTime(job.quotaNextCheck)}</div>
          ) : null}
          {quotaOverridePossible && quotaAllowed && (
            <button
              type="button"
              onClick={() => override.mutate()}
              disabled={override.isPending}
              className="mt-2 inline-flex items-center rounded-lg border border-amber-300 bg-amber-100 px-3 py-1.5 text-sm font-medium text-amber-800 hover:bg-amber-200 disabled:opacity-50"
            >
              Start Anyway
            </button>
          )}
        </div>
      )}

      {Object.keys(labels).length > 0 && (
        <Section title="Labels">
          <Labels labels={labels} />
        </Section>
      )}

      {hasTrackerBlock && (
        <Section title="Tracker Task">
          <div data-testid="job-tracker-task">
            {safeTrackerUrl ? (
              <a
                href={trackerUrl}
                target="_blank"
                rel="noreferrer"
                className="text-sm font-medium text-primary-600 hover:text-primary-700"
              >
                Tracker Task {trackerTask}
              </a>
            ) : (
              <span className="font-mono text-sm text-stone-700">{trackerTask}</span>
            )}
          </div>
        </Section>
      )}

      {job.agentRef && (
        <Link
          to={`/agents/${namespace}/${job.agentRef.name}`}
          className="flex items-center gap-3 rounded-xl border border-violet-200 bg-violet-50 px-4 py-3 hover:border-violet-300"
        >
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} className="h-5 w-5 text-violet-600" aria-hidden="true">
            <rect x="4" y="8" width="16" height="11" rx="2" />
            <path d="M12 8V4M9 13h.01M15 13h.01M9 17h6" />
            <circle cx="12" cy="4" r="1" />
          </svg>
          <span className="text-sm font-medium text-stone-800">{job.agentRef.name}</span>
          {worker?.engine && <EngineLabel engine={worker.engine} />}
        </Link>
      )}

      <Facts rows={facts} />

      {job.description && (
        <Section title="Description">
          <pre className="whitespace-pre-wrap text-sm text-stone-600">{job.description}</pre>
        </Section>
      )}
      {job.effective && <EffectiveSettingsPanel effective={job.effective} />}
      <JobWorkerPanel job={job} />
      <JobActionsPanel job={job} />
      {job.session && <SessionPanel session={job.session} />}
      <ConditionsSection conditions={visibleConditions} />
    </>
  );
}
