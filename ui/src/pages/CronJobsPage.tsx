import React, { useMemo } from 'react';
import { Link } from 'react-router-dom';
import api, { CronJob } from '../api/client';
import StatusBadge from '../components/StatusBadge';
import TimeAgo from '../components/TimeAgo';
import EmptyState, { CronIcon } from '../components/EmptyState';
import { type ResourceColumn } from '../components/ResourceTable';
import ResourceListPage, { namespaceColumn, ageColumn } from '../components/ResourceListPage';
import { useFilterState, useSortState, useListParam } from '../hooks/useFilterState';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { useNamespace } from '../contexts/NamespaceContext';

const STATUS_OPTIONS = [
  { value: 'enabled', label: 'Enabled' },
  { value: 'suspended', label: 'Suspended' },
];

function CronJobsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const [sort, toggleSort] = useSortState('age', 'desc');
  const [statusFilter] = useListParam('status');
  const [filters] = useFilterState();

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
      return (isAllNamespaces ? api.listAllCronJobs(params) : api.listCronJobs(namespace, params)).then(
        (res) => ({ items: res.cronJobs, total: res.total }),
      );
    },
    { refetchInterval: 30000 },
  );

  const rows = useMemo(
    () =>
      (data ?? []).filter(
        (ct) => statusFilter.length === 0 || statusFilter.includes(ct.suspend ? 'suspended' : 'enabled'),
      ),
    [data, statusFilter.join(',')],
  );

  const columns = useMemo<ResourceColumn<CronJob>[]>(() => {
    const cols: ResourceColumn<CronJob>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (ct) => ct.name,
        render: (ct) => (
          <Link
            to={`/cronjobs/${ct.namespace}/${ct.name}`}
            className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
          >
            {ct.name}
          </Link>
        ),
      },
    ];
    if (isAllNamespaces) cols.push(namespaceColumn((ct) => ct.namespace));
    cols.push(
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
          ct.jobTemplate.agentRef ? (
            <Link to={`/agents/${ct.namespace}/${ct.jobTemplate.agentRef.name}`} className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors">
              {ct.jobTemplate.agentRef.name}
            </Link>
          ) : (
            <span className="text-xs text-stone-400 font-mono">—</span>
          ),
      },
      {
        key: 'project',
        label: 'Project',
        mobileLabel: 'Project',
        hideBelow: 'md',
        sortValue: (ct) => ct.jobTemplate.project || '',
        render: (ct) =>
          ct.jobTemplate.project ? (
            <div className="flex flex-col">
              <Link
                to={`/projects/${ct.namespace}/${ct.jobTemplate.project}`}
                className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors truncate"
              >
                {ct.jobTemplate.project}
              </Link>
              {ct.jobTemplate.repository && ct.jobTemplate.repository !== ct.jobTemplate.project && (
                <span className="text-[11px] text-stone-400 font-mono truncate max-w-[120px]" title={ct.jobTemplate.repository}>
                  {ct.jobTemplate.repository}
                </span>
              )}
            </div>
          ) : (
            <span className="text-xs text-stone-400 font-mono">—</span>
          ),
      },
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (ct) => (ct.suspend ? 'Suspended' : 'Enabled'),
        render: (ct) =>
          <StatusBadge phase={ct.suspend ? 'Suspended' : 'Enabled'} tone={ct.suspend ? 'neutral' : 'ok'} />,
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
      ageColumn((ct) => ct.createdAt),
    );
    return cols;
  }, [isAllNamespaces]);

  return (
    <ResourceListPage
      title="Cron Jobs"
      description="Recurring jobs on a schedule."
      createItems={[{ label: 'Cron Job', to: '/cronjobs/create' }]}
      filterProps={{
        placeholder: 'Filter cron jobs by name',
        selects: [{ param: 'status', label: 'State', options: STATUS_OPTIONS }],
      }}
      rows={rows}
      columns={columns}
      getRowKey={(ct) => `${ct.namespace}/${ct.name}`}
      isLoading={isLoading}
      error={error as Error | null}
      errorTitle="Error loading cron jobs"
      onRetry={() => refetch()}
      sortKey={sort.key}
      sortOrder={sort.order}
      onSort={toggleSort}
      ariaLabel="Cron Jobs"
      emptyState={
        <EmptyState
          icon={<CronIcon />}
          title="No Cron Jobs Found"
          description="Recurring jobs on a schedule."
        />
      }
      editPath={(ct) => `/cronjobs/${ct.namespace}/${ct.name}/edit`}
      deleteConfig={{
        title: 'Delete Cron Job',
        label: (ct) => ct.name,
        message: (ct) =>
          `Are you sure you want to delete cron job "${ct.name}"? Its jobs are deleted as well. This action cannot be undone.`,
        onDelete: (ct) => api.deleteCronJob(ct.namespace, ct.name),
        invalidateKeys: [['cronjobs']],
      }}
    />
  );
}

export default CronJobsPage;
