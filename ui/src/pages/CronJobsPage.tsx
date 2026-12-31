import React, { useState, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQueryClient } from '@tanstack/react-query';
import api, { CronJob } from '../api/client';
import StatusBadge from '../components/StatusBadge';
import TimeAgo from '../components/TimeAgo';
import ResourceFilter from '../components/ResourceFilter';
import EmptyState, { CronIcon } from '../components/EmptyState';
import ConfirmDialog from '../components/ConfirmDialog';
import { PauseIcon, PlayIcon } from '../components/ActionIconButtons';
import ResourceTable, {
  ResourceColumn,
  RowActionButton,
  RowActionLink,
  EditActionIcon,
  DeleteActionIcon,
} from '../components/ResourceTable';
import { useFilterState, useSortState, useListParam } from '../hooks/useFilterState';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import CreateButton from '../components/CreateButton';

const STATUS_OPTIONS = [
  { value: 'enabled', label: 'Enabled' },
  { value: 'suspended', label: 'Suspended' },
];

function CronJobsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [sort, toggleSort] = useSortState('age', 'desc');
  const [statusFilter] = useListParam('status');
  const [filters] = useFilterState();
  const [deleteTarget, setDeleteTarget] = useState<CronJob | null>(null);
  const [suspendPending, setSuspendPending] = useState<string | null>(null);

  const toggleSuspend = async (ct: CronJob) => {
    const key = `${ct.namespace}/${ct.name}`;
    setSuspendPending(key);
    try {
      if (ct.suspend) {
        await api.resumeCronJob(ct.namespace, ct.name);
        addToast(`Cron job "${ct.name}" resumed`, 'success');
      } else {
        await api.suspendCronJob(ct.namespace, ct.name);
        addToast(`Cron job "${ct.name}" suspended`, 'success');
      }
      void queryClient.invalidateQueries({ queryKey: ['cronjobs'] });
    } catch (err) {
      addToast(`Failed to ${ct.suspend ? 'resume' : 'suspend'} cron job: ${(err as Error).message}`, 'error');
    } finally {
      setSuspendPending(null);
    }
  };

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
    if (isAllNamespaces) {
      cols.push({
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'Namespace',
        sortValue: (ct) => ct.namespace,
        render: (ct) => <span className="text-xs font-mono text-stone-500">{ct.namespace}</span>,
      });
    }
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
      {
        key: 'age',
        label: 'Age',
        mobileLabel: 'Age',
        sortable: true,
        sortValue: (ct) => (ct.createdAt ? new Date(ct.createdAt).getTime() : 0),
        render: (ct) => <span className="text-xs text-stone-500"><TimeAgo age date={ct.createdAt} /></span>,
      }
    );
    return cols;
  }, [isAllNamespaces]);

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteCronJob(deleteTarget.namespace, deleteTarget.name);
      addToast(`Cron job "${deleteTarget.name}" deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjobs'] });
    } catch (err) {
      addToast(`Failed to delete cron job: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Cron Jobs</h2>
          <p className="mt-1 text-sm text-stone-500">
            Recurring jobs on a schedule.
          </p>
        </div>
        <div className="mt-4 sm:mt-0">
          <CreateButton items={[{ label: 'Cron Job', to: '/cronjobs/create' }]} />
        </div>
      </div>

      <div className="mb-4">
        <ResourceFilter
          placeholder="Filter cron jobs by name"
          selects={[{ param: 'status', label: 'State', options: STATUS_OPTIONS }]}
        />
      </div>

      <ResourceTable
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
        rowActions={(ct) => (
          <>
            <RowActionLink to={`/cronjobs/${ct.namespace}/${ct.name}/edit`} title={`Edit ${ct.name}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton
              variant={ct.suspend ? 'success' : 'warning'}
              title={ct.suspend ? `Resume ${ct.name}` : `Suspend ${ct.name}`}
              onClick={() => toggleSuspend(ct)}
              disabled={suspendPending === `${ct.namespace}/${ct.name}`}
            >
              {ct.suspend ? <PlayIcon /> : <PauseIcon />}
            </RowActionButton>
            <RowActionButton
              variant="danger"
              title={`Delete ${ct.name}`}
              onClick={() => setDeleteTarget(ct)}
            >
              <DeleteActionIcon />
            </RowActionButton>
          </>
        )}
        paged
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Cron Job"
        message={`Are you sure you want to delete cron job "${deleteTarget?.name}"? Its jobs are deleted as well. This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}

export default CronJobsPage;
