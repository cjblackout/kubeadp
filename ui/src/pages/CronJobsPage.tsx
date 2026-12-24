import React, { useState, useEffect, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import api, { CronJob } from '../api/client';
import TimeAgo from '../components/TimeAgo';
import ResourceFilter from '../components/ResourceFilter';
import MultiSelect from '../components/MultiSelect';
import EmptyState, { CronIcon } from '../components/EmptyState';
import ConfirmDialog from '../components/ConfirmDialog';
import ResourceTable, {
  ResourceColumn,
  RowActionButton,
  RowActionLink,
  EditActionIcon,
  DeleteActionIcon,
} from '../components/ResourceTable';
import { useFilterState, useSortState, useListParam } from '../hooks/useFilterState';
import { fetchAllPages, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';

const PAGE_SIZE_OPTIONS = [10, 20, 50];

const STATUS_OPTIONS = [
  { value: 'enabled', label: 'Enabled' },
  { value: 'suspended', label: 'Suspended' },
];

function CronJobsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [currentPage, setCurrentPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [sort, toggleSort] = useSortState('age', 'desc');
  const [statusFilter, setStatusFilter] = useListParam('status');
  const [filters, setFilters] = useFilterState();
  const [deleteTarget, setDeleteTarget] = useState<CronJob | null>(null);

  useEffect(() => {
    setCurrentPage(1);
  }, [namespace, filters.name, filters.labelSelector, statusFilter.join(','), sort.key, sort.order]);

  const hasStatusFilter = statusFilter.length > 0;
  const serverSort = sort.key === 'age';

  const { data: rawData, isLoading, error, refetch } = useQuery({
    queryKey: ['cronjobs', namespace, currentPage, pageSize, sort.order, filters.name, filters.labelSelector, statusFilter.join(',')],
    queryFn: async () => {
      const params = {
        limit: hasStatusFilter ? LIST_PAGE_SIZE : pageSize,
        offset: hasStatusFilter ? 0 : (currentPage - 1) * pageSize,
        sortOrder: sort.order,
        name: filters.name || undefined,
        labelSelector: filters.labelSelector || undefined,
      };
      if (!hasStatusFilter) {
        return isAllNamespaces
          ? api.listAllCronJobs(params)
          : api.listCronJobs(namespace, params);
      }
      // The status filter is applied client-side, so page through the whole
      // list instead of filtering the first page only.
      const all = await fetchAllPages((offset) =>
        (isAllNamespaces
          ? api.listAllCronJobs({ ...params, limit: LIST_PAGE_SIZE, offset })
          : api.listCronJobs(namespace, { ...params, limit: LIST_PAGE_SIZE, offset })
        ).then((res) => ({ items: res.cronJobs, total: res.total })),
      );
      return {
        cronJobs: all,
        total: all.length,
        pagination: { limit: all.length, offset: 0, totalCount: all.length, hasMore: false },
      };
    },
    refetchInterval: 30000,
  });

  const data = useMemo(() => {
    if (!rawData) return rawData;
    if (!hasStatusFilter) return rawData;
    const filtered = rawData.cronJobs.filter((ct) => {
      const status = ct.suspend ? 'suspended' : 'enabled';
      return statusFilter.includes(status);
    });
    const totalCount = filtered.length;
    const start = (currentPage - 1) * pageSize;
    const end = Math.min(start + pageSize, totalCount);
    return {
      ...rawData,
      cronJobs: filtered.slice(start, end),
      pagination: {
        ...rawData.pagination,
        offset: start,
        totalCount,
        hasMore: end < totalCount,
      },
    };
  }, [rawData, statusFilter, hasStatusFilter, currentPage, pageSize]);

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
        mobileLabel: 'NS',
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
          ct.suspend ? (
            <span className="inline-flex items-center text-xs font-medium text-stone-500">
              <span className="mr-1.5 inline-flex rounded-full h-1.5 w-1.5 bg-stone-400" />
              Suspended
            </span>
          ) : (
            <span className="inline-flex items-center text-xs font-medium text-emerald-700">
              <span className="mr-1.5 inline-flex rounded-full h-1.5 w-1.5 bg-emerald-400" />
              Enabled
            </span>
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
      {
        key: 'age',
        label: 'Age',
        mobileLabel: 'Age',
        sortable: true,
        sortValue: (ct) => (ct.createdAt ? new Date(ct.createdAt).getTime() : 0),
        render: (ct) => <span className="text-xs text-stone-500"><TimeAgo date={ct.createdAt} /></span>,
      }
    );
    return cols;
  }, [isAllNamespaces]);

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteCronJob(deleteTarget.namespace, deleteTarget.name);
      addToast(`Scheduled job ${deleteTarget.name} deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjobs'] });
    } catch (err) {
      addToast(`Failed to delete scheduled job: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Scheduled Jobs</h2>
          <p className="mt-1 text-sm text-stone-500">
            AI agent jobs running on a cron schedule.
          </p>
        </div>
        <div className="mt-4 sm:mt-0">
          <Link
            to="/cronjobs/create"
            className="inline-flex items-center gap-2 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
          >
            <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
              <path d="M12 5v14M5 12h14" strokeLinecap="round" />
            </svg>
            New Scheduled Job
          </Link>
        </div>
      </div>

      <div className="mb-4">
        <ResourceFilter
          filters={filters}
          onFilterChange={setFilters}
          placeholder="Filter scheduled jobs by name..."
        >
          <MultiSelect
            label="State"
            options={STATUS_OPTIONS}
            selected={statusFilter}
            onChange={setStatusFilter}
            allLabel="All states"
          />
        </ResourceFilter>
      </div>

      <ResourceTable
        rows={data?.cronJobs || []}
        columns={columns}
        getRowKey={(ct) => `${ct.namespace}/${ct.name}`}
        isLoading={isLoading}
        error={error as Error | null}
        errorTitle="Error loading scheduled jobs"
        onRetry={() => refetch()}
        sortKey={sort.key}
        sortOrder={sort.order}
        onSort={(key) => {
          toggleSort(key);
          setCurrentPage(1);
        }}
        serverSort={serverSort}
        ariaLabel="Scheduled Jobs"
        emptyState={
          <EmptyState
            icon={<CronIcon />}
            title="No Scheduled Jobs Found"
            description="Scheduled jobs run AI agent jobs on a cron schedule, like daily code scans or weekly reviews."
            action={{ label: 'Create Scheduled Job', to: '/cronjobs/create' }}
          />
        }
        rowActions={(ct) => (
          <>
            <RowActionLink to={`/cronjobs/${ct.namespace}/${ct.name}/edit`} title={`Edit ${ct.name}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton
              variant="danger"
              title={`Delete ${ct.name}`}
              onClick={() => setDeleteTarget(ct)}
            >
              <DeleteActionIcon />
            </RowActionButton>
          </>
        )}
        pagination={
          data?.pagination
            ? {
                page: currentPage,
                pageSize,
                totalCount: data.pagination.totalCount,
                hasMore: data.pagination.hasMore,
                onPageChange: setCurrentPage,
                onPageSizeChange: (size) => {
                  setPageSize(size);
                  setCurrentPage(1);
                },
                pageSizeOptions: PAGE_SIZE_OPTIONS,
              }
            : undefined
        }
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Scheduled Job"
        message={`Are you sure you want to delete scheduled job "${deleteTarget?.name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}

export default CronJobsPage;
