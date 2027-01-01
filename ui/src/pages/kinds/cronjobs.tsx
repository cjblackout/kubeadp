// Copyright Contributors to the kubeadp project

import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import api, { type CronJob, type Job } from '../../api/client';
import { DeleteIconButton, PlayIconButton, SuspendIconButton } from '../../components/ActionIconButtons';
import ConfirmDialog from '../../components/ConfirmDialog';
import { OVERLAP } from '../../components/CronJobForm';
import CronJobForm from '../../components/CronJobForm';
import { DisplayName } from '../../components/DisplayName';
import { CronIcon } from '../../components/EmptyState';
import FactChip from '../../components/FactChip';
import Labels from '../../components/Labels';
import { formatConditionMessage, formatConditionType, formatReason, formatStatus } from '../../lib/conditions';
import { DeleteActionIcon, ResourceTable, RowActionButton, type ResourceColumn } from '../../components/ResourceTable';
import StatusBadge from '../../components/StatusBadge';
import TimeAgo from '../../components/TimeAgo';
import { useListParam } from '../../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../../hooks/useListAll';
import { describeCronExpression } from '../../utils/cron';
import { jobStateLabel } from '../../utils/jobStatus';
import { ageCol, monoLink, nameLink, none, nsCol, projectCell } from './columns';
import { iconClock, iconGrid } from './icons';
import type { DetailContext, DetailTab, ResourceDetailKindSpec } from './types';

interface CronExtras {
  history: Job[];
  total: number;
  deleteJob: Job | null;
  setDeleteJob: (job: Job | null) => void;
}

const atRetainedLimit = (cj: CronJob, total: number) =>
  cj.maxRetainedJobs && cj.maxRetainedJobs > 0 ? total >= cj.maxRetainedJobs : false;

const STATUS_OPTIONS = [
  { value: 'enabled', label: 'Enabled' },
  { value: 'suspended', label: 'Suspended' },
];

const cronTabs: DetailTab<CronJob>[] = [
  { id: 'overview', label: 'Overview', icon: iconGrid(), render: (ctx) => <CronOverview ctx={ctx} /> },
  {
    id: 'history',
    label: 'Execution History',
    icon: iconClock(),
    count: (ctx) => {
      const e = ctx.extras as CronExtras;
      return e.total || e.history.length;
    },
    render: (ctx) => <CronHistory ctx={ctx} />,
  },
];

export const cronjobsKind: ResourceDetailKindSpec<CronJob> = {
  id: 'cronjobs',
  label: 'Cron Job',
  noun: 'cron job',
  title: 'Cron Jobs',
  subtitle: 'Recurring jobs on a schedule.',
  filterPlaceholder: 'Filter cron jobs by name',
  defaultSort: ['age', 'desc'],
  queryKey: 'cronjobs',
  editQueryKey: 'cronjob',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [statusFilter] = useListParam('status');
    const { data, isLoading, error, refetch } = useListAll<CronJob>(
      ['cronjobs', namespace, filters.name, filters.labelSelector],
      (offset) => {
        const params = {
          name: filters.name || undefined,
          labelSelector: filters.labelSelector || undefined,
          limit: LIST_PAGE_SIZE,
          offset,
          sortOrder: 'desc' as const,
        };
        return (
          isAllNamespaces ? api.listAllCronJobs(params) : api.listCronJobs(namespace, params)
        ).then((r) => ({ items: r.cronJobs, total: r.total }));
      },
      { refetchInterval: 30000 },
    );
    const rows = useMemo(
      () =>
        (data ?? []).filter(
          (ct) =>
            statusFilter.length === 0 ||
            statusFilter.includes(ct.suspend ? 'suspended' : 'enabled'),
        ),
      [data, statusFilter.join(',')],
    );
    return {
      rows,
      isLoading,
      error,
      onRetry: () => void refetch(),
      selects: [{ param: 'status', label: 'State', options: STATUS_OPTIONS }],
    };
  },
  columns: (_rows, isAllNamespaces) => [
    nameLink((ct) => `/cronjobs/${ct.namespace}/${ct.name}`, (ct) => ct.name, (ct) => ct.name),
    ...nsCol<CronJob>(isAllNamespaces, (ct) => ct.namespace),
    {
      key: 'schedule',
      label: 'Schedule',
      mobileLabel: 'Schedule',
      sortValue: (ct) => ct.schedule,
      render: (ct) => <span className="text-xs font-mono text-stone-600">{ct.schedule}</span>,
    },
    {
      key: 'source',
      label: 'Agent',
      mobileLabel: 'Agent',
      sortValue: (ct) => ct.jobTemplate.agentRef?.name || '',
      render: (ct) =>
        ct.jobTemplate.agentRef
          ? monoLink(`/agents/${ct.namespace}/${ct.jobTemplate.agentRef.name}`, ct.jobTemplate.agentRef.name)
          : none,
    },
    {
      key: 'project',
      label: 'Project',
      mobileLabel: 'Project',
      hideBelow: 'md',
      sortValue: (ct) => ct.jobTemplate.project || '',
      render: (ct) => projectCell(ct.namespace, ct.jobTemplate.project, ct.jobTemplate.repository, true),
    },
    {
      key: 'state',
      label: 'State',
      mobileRole: 'state',
      sortValue: (ct) => (ct.suspend ? 'Suspended' : 'Enabled'),
      render: (ct) => (
        <StatusBadge phase={ct.suspend ? 'Suspended' : 'Enabled'} tone={ct.suspend ? 'neutral' : 'ok'} />
      ),
    },
    {
      key: 'lastRun',
      label: 'Last Run',
      hideBelow: 'lg',
      mobileRole: 'hidden',
      sortValue: (ct) => (ct.lastScheduleTime ? new Date(ct.lastScheduleTime).getTime() : 0),
      render: (ct) => (
        <span className="text-xs text-stone-500">
          {ct.lastScheduleTime ? <TimeAgo date={ct.lastScheduleTime} /> : '—'}
        </span>
      ),
    },
    {
      key: 'nextRun',
      label: 'Next Run',
      hideBelow: 'lg',
      mobileRole: 'hidden',
      sortValue: (ct) => (ct.nextScheduleTime ? new Date(ct.nextScheduleTime).getTime() : 0),
      render: (ct) => (
        <span className="text-xs text-stone-500">
          {ct.nextScheduleTime ? <TimeAgo date={ct.nextScheduleTime} /> : '—'}
        </span>
      ),
    },
    ageCol((ct) => ct.createdAt, 'age', true),
  ],
  getRowKey: (ct) => `${ct.namespace}/${ct.name}`,
  getName: (ct) => ct.name,
  editPath: (ct) => `/cronjobs/${ct.namespace}/${ct.name}/edit`,
  toggleSuspend: {
    isSuspended: (ct) => ct.suspend,
    suspend: (ct) => api.suspendCronJob(ct.namespace, ct.name),
    resume: (ct) => api.resumeCronJob(ct.namespace, ct.name),
  },
  deleteOne: (ct) => api.deleteCronJob(ct.namespace, ct.name),
  deleteMessage: (ct) =>
    `Are you sure you want to delete cron job "${ct.name}"? Its jobs are deleted as well. This action cannot be undone.`,
  empty: {
    icon: <CronIcon />,
    title: 'No Cron Jobs Found',
    description: 'Recurring jobs on a schedule.',
  },
  form: {
    renderCreate: ({ navigate }) => (
      <CronJobForm
        mode="create"
        onSuccess={(cj) => navigate(`/cronjobs/${cj.namespace}/${cj.name}`)}
        onCancel={() => navigate('/cronjobs')}
      />
    ),
    renderEdit: (cj, { navigate }) => (
      <CronJobForm
        mode="edit"
        initial={cj}
        onSuccess={(u) => navigate(`/cronjobs/${u.namespace}/${u.name}`)}
        onCancel={() => navigate(`/cronjobs/${cj.namespace}/${cj.name}`)}
      />
    ),
    edit: { fetchOne: (ns, name) => api.getCronJob(ns!, name) },
  },
  detail: {
    useExtras: (ns, name): CronExtras => {
      const [deleteJob, setDeleteJob] = useState<Job | null>(null);
      const { data } = useQuery({
        queryKey: ['cronjob-history', ns, name],
        queryFn: () => api.getCronJobHistory(ns!, name!, { limit: 20, sortOrder: 'desc' }),
        refetchInterval: 5000,
        enabled: !!ns && !!name,
      });
      const history = useMemo(() => data?.jobs ?? [], [data]);
      const total = data?.total ?? data?.pagination?.totalCount ?? 0;
      return { history, total, deleteJob, setDeleteJob };
    },
    queryKey: (ns, name) => ['cronjob', ns, name],
    load: (ns, name) => api.getCronJob(ns!, name!),
    enabled: (ns, name) => !!ns && !!name,
    refetchInterval: 3000,
    getName: (cj) => cj.name,
    getDisplayName: () => undefined,
    status: (ctx) =>
      ctx.item.suspend ? (
        <span className="inline-flex items-center whitespace-nowrap text-xs font-medium text-stone-500">
          <span className="mr-1.5 inline-flex rounded-full h-1.5 w-1.5 bg-stone-400" />
          Suspended
        </span>
      ) : (
        <span className="inline-flex items-center whitespace-nowrap text-xs font-medium text-emerald-700">
          <span className="mr-1.5 inline-flex rounded-full h-1.5 w-1.5 bg-emerald-400" />
          Enabled
        </span>
      ),
    namespaceChip: (ctx) => ctx.item.namespace,
    breadcrumbs: (label) => [
      { label: 'Cron Jobs', to: '/cronjobs' },
      { label },
    ],
    backTo: '/cronjobs',
    backLabel: 'Cron Jobs',
    notFoundResource: 'Cron Job',
    notFoundDetail: (name, ns) =>
      `The cron job "${name}" in namespace "${ns}" does not exist.`,
    deleteOne: (ns, name) => api.deleteCronJob(ns!, name!),
    deleteTitle: 'Delete Cron Job',
    deleteMessage: (ctx) =>
      `Are you sure you want to delete cron job "${ctx.name}"? Its jobs are deleted as well. This action cannot be undone.`,
    deleteToastMessage: (cj) => `Cron job "${cj.name}" deleted`,
    deleteErrorPrefix: 'Failed to delete CronJob: ',
    deleteNavigate: '/cronjobs',
    deleteInvalidate: ['cronjobs'],
    actionButtons: (ctx) => [<CronActions key="cron-actions" ctx={ctx} />],
    raw: {
      queryKey: (ns, name) => ['cronjob', ns, name],
      loadYaml: (ns, name) => api.getCronJobYaml(ns!, name!),
      resource: 'Cron Job',
      subtitle: (ns, name) => `${ns}/${name}`,
    },
    editPath: (ctx) => `/cronjobs/${ctx.item.namespace}/${ctx.item.name}/edit`,
    tabs: cronTabs,
    renderOverview: (ctx) => <CronOverview ctx={ctx} />,
    dialogs: (ctx) => [<CronDeleteJobDialog key="cron-delete" ctx={ctx} />],
  },
};

const HISTORY_COLUMNS: ResourceColumn<Job>[] = [
  {
    key: 'name',
    label: 'Name',
    mobileRole: 'name',
    render: (job) => (
      <Link
        to={`/jobs/${job.namespace}/${job.name}`}
        className="font-medium text-stone-800 hover:text-primary-600 transition-colors"
      >
        <DisplayName name={job.name} displayName={job.displayName} className="break-words" />
      </Link>
    ),
  },
  {
    key: 'status',
    label: 'Status',
    mobileRole: 'state',
    render: (job) => {
      const diff = job.worker?.diff;
      return (
        <span className="inline-flex items-center gap-1.5">
          <StatusBadge phase={jobStateLabel(job)} />
          {diff &&
            ((diff.files ?? 0) > 0 || (diff.additions ?? 0) > 0 || (diff.deletions ?? 0) > 0) && (
              <span className="text-[10px] font-mono text-stone-500">
                <span className="text-emerald-600">+{diff.additions}</span>/
                <span className="text-rose-600">-{diff.deletions}</span>
              </span>
            )}
        </span>
      );
    },
  },
  {
    key: 'duration',
    label: 'Duration',
    mobileLabel: 'Duration',
    render: (job) => (
      <span className="font-mono text-xs text-stone-400">{job.duration || '—'}</span>
    ),
  },
  {
    key: 'created',
    label: 'Created',
    mobileLabel: 'Created',
    render: (job) => (
      <span className="text-xs text-stone-400">
        <TimeAgo date={job.createdAt} />
      </span>
    ),
  },
];

function CronActions({ ctx }: { ctx: DetailContext<CronJob> }) {
  const cj = ctx.item;
  const e = ctx.extras as CronExtras;
  const isAt = atRetainedLimit(cj, e.total);
  const trigger = useMutation({
    mutationFn: () => api.triggerCronJob(cj.namespace, cj.name),
    onSuccess: () => {
      ctx.addToast(`Cron job "${cj.name}" triggered`, 'success');
      ctx.invalidate();
    },
    onError: (err: Error & { status?: number }) =>
      ctx.addToast(
        err.status === 409
          ? `Cron job trigger skipped: ${err.message}`
          : `Failed to trigger CronJob: ${err.message}`,
        'error',
      ),
  });
  const toggle = useMutation({
    mutationFn: () =>
      cj.suspend
        ? api.resumeCronJob(cj.namespace, cj.name)
        : api.suspendCronJob(cj.namespace, cj.name),
    onSuccess: () => {
      ctx.addToast(`Cron job "${cj.name}" ${cj.suspend ? 'resumed' : 'suspended'}`, 'success');
      ctx.invalidate();
    },
    onError: (err: Error) =>
      ctx.addToast(`Failed to ${cj.suspend ? 'resume' : 'suspend'} CronJob: ${err.message}`, 'error'),
  });
  return (
    <>
      <PlayIconButton
        onClick={() => trigger.mutate()}
        disabled={trigger.isPending || !!isAt}
        label={isAt ? `Run Now: the limit of ${cj.maxRetainedJobs} retained jobs is reached` : 'Run Now'}
      />
      <SuspendIconButton
        suspended={!!cj.suspend}
        onClick={() => toggle.mutate()}
        disabled={toggle.isPending}
      />
    </>
  );
}

function CronOverview({ ctx }: { ctx: DetailContext<CronJob> }) {
  const cj = ctx.item;
  const e = ctx.extras as CronExtras;
  const isAt = atRetainedLimit(cj, e.total);
  return (
    <>
      {cj.labels && Object.keys(cj.labels).length > 0 && (
        <section>
          <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Labels</h3>
          <Labels labels={cj.labels} />
        </section>
      )}
      {cj.jobTemplate.agentRef && (
        <section>
          <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Agent</h3>
          <Link
            to={`/agents/${cj.namespace}/${cj.jobTemplate.agentRef.name}`}
            className="inline-flex items-center gap-2 bg-violet-50 rounded-lg px-4 py-2.5 border border-violet-200 hover:border-violet-300 transition-colors group"
          >
            <svg className="w-4 h-4 text-violet-500" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
              <rect x="5" y="11" width="14" height="10" rx="2" />
              <circle cx="9" cy="16" r="1" />
              <circle cx="15" cy="16" r="1" />
              <path d="M9 7L9 4M15 7L15 4M12 7L12 2" />
            </svg>
            <span className="text-sm font-medium text-violet-700 group-hover:text-violet-800">
              {cj.jobTemplate.agentRef.name}
            </span>
            <svg className="w-3.5 h-3.5 text-violet-400 group-hover:text-violet-600 transition-colors" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
              <path d="M9 5l7 7-7 7" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
          </Link>
        </section>
      )}
      <section>
        <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Schedule</h3>
        <dl className="grid grid-cols-2 gap-x-6 gap-y-4">
          <div>
            <dt className="text-xs text-stone-400">Cron Expression</dt>
            <dd className="mt-1 text-sm text-stone-800 font-mono">{cj.schedule}</dd>
            {describeCronExpression(cj.schedule) && (
              <dd className="mt-0.5 text-xs text-primary-600">{describeCronExpression(cj.schedule)}</dd>
            )}
          </div>
          <div>
            <dt className="text-xs text-stone-400">Time Zone</dt>
            <dd className="mt-1 text-sm text-stone-800 font-mono">{cj.timeZone || 'UTC'}</dd>
          </div>
          <div>
            <dt className="text-xs text-stone-400">Concurrency Policy</dt>
            <dd className="mt-1 text-sm text-stone-800">
              {OVERLAP[cj.concurrencyPolicy]?.label ?? cj.concurrencyPolicy}
            </dd>
          </div>
          {cj.startingDeadlineSeconds !== undefined && (
            <div>
              <dt className="text-xs text-stone-400">Start Deadline</dt>
              <dd className="mt-1 text-sm text-stone-800 font-mono">{cj.startingDeadlineSeconds}s</dd>
            </div>
          )}
        </dl>
      </section>
      <section>
        <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Execution</h3>
        <dl className="grid grid-cols-2 gap-x-6 gap-y-4">
          <div>
            <dt className="text-xs text-stone-400">Total Executions</dt>
            <dd className="mt-1 text-sm text-stone-800 font-mono">{cj.totalExecutions}</dd>
          </div>
          <div>
            <dt className="text-xs text-stone-400">Running Jobs</dt>
            <dd className="mt-1 text-sm text-stone-800 font-mono">{cj.active}</dd>
          </div>
          <div>
            <dt className="text-xs text-stone-400">Last Scheduled</dt>
            <dd className="mt-1 text-sm text-stone-800">
              {cj.lastScheduleTime ? <TimeAgo date={cj.lastScheduleTime} /> : '—'}
            </dd>
          </div>
          <div>
            <dt className="text-xs text-stone-400">Next Schedule</dt>
            <dd className="mt-1 text-sm text-stone-800">
              {cj.nextScheduleTime ? <TimeAgo date={cj.nextScheduleTime} /> : '—'}
            </dd>
          </div>
          <div>
            <dt className="text-xs text-stone-400">Created</dt>
            <dd className="mt-1 text-sm text-stone-800">
              <TimeAgo date={cj.createdAt} />
            </dd>
          </div>
          {cj.maxRetainedJobs !== undefined && cj.maxRetainedJobs > 0 && (
            <div>
              <dt className="text-xs text-stone-400">Retained Jobs</dt>
              <dd className="mt-1 text-sm text-stone-800 font-mono">
                {e.total}/{cj.maxRetainedJobs}
              </dd>
              {isAt && (
                <p className="mt-1 text-xs text-amber-600">
                  Limit reached. Delete finished jobs or configure cleanup.
                </p>
              )}
            </div>
          )}
        </dl>
      </section>
      {cj.jobTemplate.description && (
        <div>
          <dt className="text-xs font-display font-semibold text-stone-500 mb-2">Description</dt>
          <dd className="bg-stone-50 rounded-lg p-4 border border-stone-100">
            <pre className="text-sm text-stone-700 whitespace-pre-wrap font-body leading-relaxed">
              {cj.jobTemplate.description}
            </pre>
          </dd>
        </div>
      )}
      {cj.conditions && cj.conditions.length > 0 && (
        <div>
          <dt className="text-xs font-display font-semibold text-stone-500 mb-2">Conditions</dt>
          <dd className="space-y-2">
            {cj.conditions.map((condition, idx) => (
              <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                <div className="flex items-center justify-between gap-3">
                  <span className="font-medium text-sm text-stone-800">
                    {formatConditionType(condition.type)}
                  </span>
                  <span
                    className={`text-[11px] px-2 py-0.5 rounded-md border font-medium ${
                      condition.status === 'True'
                        ? 'bg-emerald-50 text-emerald-700 border-emerald-200'
                        : 'bg-stone-50 text-stone-500 border-stone-200'
                    }`}
                  >
                    {formatStatus(condition.status)}
                  </span>
                </div>
                {condition.reason && (
                  <p className="text-xs text-stone-500 mt-1">Reason: {formatReason(condition.reason)}</p>
                )}
                {condition.message && (
                  <p className="text-xs text-stone-400 mt-1 whitespace-pre-line break-words">
                    {formatConditionMessage(condition.message)}
                  </p>
                )}
              </div>
            ))}
          </dd>
        </div>
      )}
    </>
  );
}

function CronHistory({ ctx }: { ctx: DetailContext<CronJob> }) {
  const cj = ctx.item;
  const e = ctx.extras as CronExtras;
  const isAt = atRetainedLimit(cj, e.total);
  const del = useMutation({
    mutationFn: (job: { namespace: string; name: string }) => api.deleteJob(job.namespace, job.name),
    onSuccess: (_data, variables) => {
      ctx.addToast(`Job "${variables.name}" deleted`, 'success');
      ctx.invalidate();
    },
    onError: (err: Error) => ctx.addToast(`Failed to delete job: ${err.message}`, 'error'),
  });
  return (
    <div>
      {isAt && (
        <div className="mx-6 mt-4 flex items-start gap-3 bg-amber-50 border border-amber-200 rounded-lg px-4 py-3">
          <svg className="w-5 h-5 text-amber-500 shrink-0 mt-0.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z" />
            <line x1="12" y1="9" x2="12" y2="13" />
            <line x1="12" y1="17" x2="12.01" y2="17" />
          </svg>
          <div>
            <p className="text-sm font-medium text-amber-800">
              Limit of retained jobs reached ({cj.maxRetainedJobs})
            </p>
            <p className="text-xs text-amber-600 mt-0.5">
              New jobs are blocked. Delete finished jobs or configure cleanup under Configuration.
            </p>
          </div>
        </div>
      )}
      {e.history.length === 0 ? (
        <div className="px-6 py-12 text-center text-stone-400 text-sm">No executions.</div>
      ) : (
        <ResourceTable<Job>
          rows={e.history}
          columns={HISTORY_COLUMNS}
          getRowKey={(job) => `${job.namespace}/${job.name}`}
          emptyState={null}
          ariaLabel="Execution history"
          rowActions={(job) => (
            <RowActionButton
              title="Delete job"
              variant="danger"
              onClick={() => e.setDeleteJob(job)}
              disabled={del.isPending}
            >
              <DeleteActionIcon />
            </RowActionButton>
          )}
        />
      )}
      {e.total > 20 && (
        <div className="px-5 py-3 border-t border-stone-100 text-xs text-stone-400">
          Showing {Math.min(20, e.total)} of {e.total} executions
        </div>
      )}
    </div>
  );
}

function CronDeleteJobDialog({ ctx }: { ctx: DetailContext<CronJob> }) {
  const cj = ctx.item;
  const e = ctx.extras as CronExtras;
  const del = useMutation({
    mutationFn: (job: typeof e.deleteJob) => api.deleteJob(job!.namespace, job!.name),
    onSuccess: (_data, variables) => {
      e.setDeleteJob(null);
      ctx.addToast(`Job "${variables!.name}" deleted`, 'success');
      ctx.invalidate();
    },
    onError: (err: Error) => ctx.addToast(`Failed to delete job: ${err.message}`, 'error'),
  });
  return (
    <ConfirmDialog
      open={!!e.deleteJob}
      title="Delete Job"
      message={
        <>
          Are you sure you want to delete job{' '}
          <DisplayName name={e.deleteJob?.name ?? ''} displayName={e.deleteJob?.displayName} />? This
          action cannot be undone.
        </>
      }
      confirmLabel="Delete"
      variant="danger"
      onConfirm={() => del.mutate(e.deleteJob)}
      onCancel={() => e.setDeleteJob(null)}
    />
  );
}
