import React, { useState, useEffect, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import api, { Job, type ListJobsParams } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import StatusBadge from '../components/StatusBadge';
import { jobStateLabel } from '../utils/jobStatus';
import { formatDateTime } from '../utils/time';
import Labels from '../components/Labels';
import TimeAgo from '../components/TimeAgo';
import { DisplayName, displayNameText } from '../components/DisplayName';
import { formatTokens, formatCost } from '../components/SessionPanel';
import ResourceFilter from '../components/ResourceFilter';
import ConfirmDialog from '../components/ConfirmDialog';
import EmptyState, { JobIcon } from '../components/EmptyState';
import ResourceTable, {
  ResourceColumn,
  RowActionButton,
  DeleteActionIcon,
  DEFAULT_PAGE_SIZE,
  PAGE_SIZE_OPTIONS,
} from '../components/ResourceTable';
import {
  useFilterState,
  useSortState,
  useListParam,
} from '../hooks/useFilterState';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { LABEL_AGENT, LABEL_CRONJOB, appendLabelSelector } from '../utils/labels';
import CreateButton from '../components/CreateButton';

/** The server sorts all jobs before it cuts the page: column to its sort key. */
const JOB_SORT_KEYS: Record<string, ListJobsParams['sortBy']> = {
  name: 'name',
  namespace: 'namespace',
  state: 'state',
  project: 'project',
  source: 'agent',
  cost: 'cost',
  created: 'created',
};
const STATE_OPTIONS = [
  { value: 'Pending', label: 'Pending' },
  { value: 'Queued', label: 'Queued' },
  { value: 'Running', label: 'Running' },
  { value: 'Completed', label: 'Completed' },
  { value: 'Failed', label: 'Failed' },
  { value: 'Killed', label: 'Killed' },
  { value: 'Lost', label: 'Lost' },
  { value: 'Paused', label: 'Paused' },
];

const jobCount = (n: number) => `${n} ${n === 1 ? 'job' : 'jobs'}`;

function JobsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [currentPage, setCurrentPage] = useState(1);
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE);
  const [stateFilter] = useListParam('state');
  const [agentFilter] = useListParam('agent');
  const [cronJobFilter] = useListParam('cronjob');
  const [sort, toggleSort] = useSortState('created', 'desc');
  const [filters] = useFilterState();
  const [selectedJobs, setSelectedJobs] = useState<Set<string>>(new Set());
  const [batchAction, setBatchAction] = useState<'delete' | 'stop' | null>(null);
  const [batchProcessing, setBatchProcessing] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Job | null>(null);

  useEffect(() => {
    setCurrentPage(1);
    setSelectedJobs(new Set());
  }, [namespace, stateFilter.join(','), agentFilter.join(','), cronJobFilter.join(','), filters.name, filters.labelSelector, sort.key, sort.order]);

  const { data: agentsData } = useQuery({
    queryKey: ['agents-for-filter', namespace],
    queryFn: () =>
      isAllNamespaces
        ? api.listAllAgents({ limit: 100, sortOrder: 'asc' })
        : api.listAgents(namespace, { limit: 100, sortOrder: 'asc' }),
    staleTime: 60_000,
  });

  const agentOptions = useMemo(() => {
    const names = agentsData ? [...new Set(agentsData.agents.map((a) => a.name))] : [];
    return names.map((name) => ({ value: name, label: name }));
  }, [agentsData]);

  const { data: cronJobsData } = useQuery({
    queryKey: ['cronjobs-for-filter', namespace],
    queryFn: () =>
      isAllNamespaces
        ? api.listAllCronJobs({ limit: 100, sortOrder: 'asc' })
        : api.listCronJobs(namespace, { limit: 100, sortOrder: 'asc' }),
    staleTime: 60_000,
  });

  const cronJobOptions = useMemo(() => {
    const names = cronJobsData ? [...new Set(cronJobsData.cronJobs.map((ct) => ct.name))] : [];
    return names.map((name) => ({ value: name, label: name }));
  }, [cronJobsData]);

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['jobs', namespace, currentPage, pageSize, stateFilter.join(','), agentFilter.join(','), cronJobFilter.join(','), sort.key, sort.order, filters.name, filters.labelSelector],
    queryFn: () => {
      let labelSelector = filters.labelSelector || '';
      if (agentFilter.length === 1) {
        labelSelector = appendLabelSelector(labelSelector, `${LABEL_AGENT}=${agentFilter[0]}`);
      } else if (agentFilter.length > 1) {
        labelSelector = appendLabelSelector(labelSelector, `${LABEL_AGENT} in (${agentFilter.join(',')})`);
      }
      if (cronJobFilter.length === 1) {
        labelSelector = appendLabelSelector(labelSelector, `${LABEL_CRONJOB}=${cronJobFilter[0]}`);
      } else if (cronJobFilter.length > 1) {
        labelSelector = appendLabelSelector(labelSelector, `${LABEL_CRONJOB} in (${cronJobFilter.join(',')})`);
      }
      const params = {
        limit: pageSize,
        offset: (currentPage - 1) * pageSize,
        sortBy: JOB_SORT_KEYS[sort.key],
        sortOrder: sort.order,
        name: filters.name || undefined,
        labelSelector: labelSelector || undefined,
        state: stateFilter.length > 0 ? stateFilter.join(',') : undefined,
      };
      return isAllNamespaces
        ? api.listAllJobs(params)
        : api.listJobs(namespace, params);
    },
    refetchInterval: (query) => {
      const jobs = query.state.data?.jobs;
      if (jobs?.some((t) => ['Running', 'Queued', 'Pending'].includes(t.phase))) return 5000;
      return 30000;
    },
  });

  const filtered = Boolean(
    filters.name || filters.labelSelector || stateFilter.length || agentFilter.length || cronJobFilter.length,
  );
  const currentJobs = useMemo(() => data?.jobs ?? [], [data]);

  // A job that is gone cannot stay selected: the count would be wrong. With
  // several pages it may just be on another one.
  useEffect(() => {
    if (!data || (data.pagination?.totalCount ?? 0) > currentJobs.length) return;
    const listed = new Set(currentJobs.map((t) => `${t.namespace}/${t.name}`));
    setSelectedJobs((prev) => {
      const next = new Set([...prev].filter((key) => listed.has(key)));
      return next.size === prev.size ? prev : next;
    });
  }, [data, currentJobs]);

  const allSelected = currentJobs.length > 0 && currentJobs.every((t) => selectedJobs.has(`${t.namespace}/${t.name}`));

  const toggleJob = (job: Job) => {
    const key = `${job.namespace}/${job.name}`;
    setSelectedJobs((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key); else next.add(key);
      return next;
    });
  };

  const toggleAll = () => {
    if (allSelected) {
      setSelectedJobs(new Set());
    } else {
      setSelectedJobs(new Set(currentJobs.map((t) => `${t.namespace}/${t.name}`)));
    }
  };

  const executeBatch = async (action: 'delete' | 'stop') => {
    setBatchProcessing(true);
    const items = Array.from(selectedJobs);
    let success = 0;
    let failed = 0;
    for (const key of items) {
      const [ns, ...nameParts] = key.split('/');
      const name = nameParts.join('/');
      try {
        if (action === 'delete') {
          await api.deleteJob(ns, name);
        } else {
          await api.stopJob(ns, name);
        }
        success++;
      } catch {
        failed++;
      }
    }
    setBatchProcessing(false);
    setSelectedJobs(new Set());
    setBatchAction(null);
    queryClient.invalidateQueries({ queryKey: ['jobs'] });
    if (failed === 0) {
      addToast(`${success} ${success === 1 ? 'job' : 'jobs'} ${action === 'delete' ? 'deleted' : 'stopped'}`, 'success');
    } else {
      addToast(`${success} succeeded, ${failed} failed`, 'error');
    }
  };

  const handleDeleteOne = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteJob(deleteTarget.namespace, deleteTarget.name);
      addToast(`Job "${deleteTarget.displayName || deleteTarget.name}" deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['jobs'] });
    } catch (err) {
      addToast(`Failed to delete job: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };

  const hasLabels = currentJobs.some((j) => Object.keys(j.labels ?? {}).length > 0);
  const columns = useMemo<ResourceColumn<Job>[]>(() => {
    const cols: ResourceColumn<Job>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (job) => displayNameText(job.name, job.displayName),
        render: (job) => (
          <div className="flex items-center gap-2 min-w-0">
            <Link
              to={`/jobs/${job.namespace}/${job.name}`}
              className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate"
            >
              <DisplayName name={job.name} displayName={job.displayName} />
            </Link>
          </div>
        ),
      },
    ];
    if (isAllNamespaces) {
      cols.push({
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'Namespace',
        sortValue: (job) => job.namespace,
        render: (job) => <span className="text-sm text-stone-400 font-mono text-xs">{job.namespace}</span>,
      });
    }
    cols.push(
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (job) => jobStateLabel(job),
        render: (job) => (
          <div className="flex items-center gap-1.5">
            <StatusBadge phase={jobStateLabel(job)} />
            {job.labels?.['kubeadp.io/quota-warning'] ? (
              <span
                title={
                  job.quotaNextCheck
                    ? `Held for quota. Next check: ${formatDateTime(job.quotaNextCheck)}`
                    : 'Held for quota'
                }
                className="px-1.5 py-0.5 rounded text-[10px] font-mono font-semibold bg-amber-100 text-amber-700"
              >
                Held
              </span>
            ) : job.conditions?.some((c) => c.type === 'QuotaDenied' && c.status === 'True') ? (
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
        sortValue: (job) => job.project || '',
        render: (job) =>
          job.project ? (
            <div className="flex items-center gap-1.5 min-w-0">
              <Link
                to={`/projects/${job.namespace}/${job.project}`}
                className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors truncate"
              >
                {job.project}
              </Link>
              {job.repository && job.repository !== job.project ? (
                <span className="text-[11px] text-stone-400 font-mono truncate max-w-[120px]" title={job.repository}>
                  {job.repository}
                </span>
              ) : null}
            </div>
          ) : (
            <span className="text-xs text-stone-400 font-mono">—</span>
          ),
      },
      {
        key: 'worker',
        label: 'Engine',
        hideBelow: 'md',
        mobileRole: 'hidden',
        render: (job) => (
          <div className="flex flex-col gap-0.5">
            {job.worker?.engine && (
              <EngineLabel engine={job.worker.engine} className="text-xs font-mono text-stone-600" />
            )}
            {job.worker?.model && (
              <span className="text-[11px] text-stone-500 font-mono max-w-[140px] truncate" title={job.worker.model}>
                {job.worker.model}
              </span>
            )}
            {job.worker?.diff && ((job.worker.diff.files ?? 0) > 0 || (job.worker.diff.additions ?? 0) > 0 || (job.worker.diff.deletions ?? 0) > 0) ? (
              <div className="flex items-center gap-1 text-[11px] font-mono">
                <span className="text-stone-500">{job.worker.diff.files} files</span>
                <span className="text-emerald-600 font-semibold">+{job.worker.diff.additions}</span>
                <span className="text-rose-600 font-semibold">-{job.worker.diff.deletions}</span>
              </div>
            ) : null}
          </div>
        ),
      },
      {
        key: 'labels',
        label: 'Labels',
        hideBelow: 'lg',
        mobileRole: 'hidden',
        render: (job) => <Labels labels={job.labels} maxDisplay={2} />,
      },
      {
        key: 'source',
        label: 'Agent',
        mobileLabel: 'Agent',
        sortValue: (job) => job.agentRef?.name || '',
        render: (job) => (
          job.agentRef ? (
            <Link to={`/agents/${job.namespace}/${job.agentRef.name}`} className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors">
              {job.agentRef.name}
            </Link>
          ) : (
            <span className="text-xs text-stone-400 font-mono">—</span>
          )
        ),
      },
      {
        key: 'duration',
        label: 'Duration',
        hideBelow: 'md',
        mobileLabel: 'Duration',
        render: (job) => <span className="text-stone-500 font-mono text-xs">{job.duration || '—'}</span>,
      },
      {
        key: 'cost',
        label: 'Cost',
        hideBelow: 'lg',
        mobileRole: 'hidden',
        align: 'right',
        sortValue: (job) => job.session?.summary?.cost ?? 0,
        render: (job) => (
          <span className="text-xs text-stone-500 font-mono">
            {job.session?.summary ? (
              <span title={job.session.summary.tokenUsage ? `${formatTokens(job.session.summary.tokenUsage.input || 0)} in / ${formatTokens(job.session.summary.tokenUsage.output || 0)} out tokens` : ''}>
                {formatCost(job.session.summary.cost)}
              </span>
            ) : '—'}
          </span>
        ),
      },
      {
        key: 'created',
        label: 'Age',
        mobileLabel: 'Age',
        sortable: true,
        sortValue: (job) => (job.createdAt ? new Date(job.createdAt).getTime() : 0),
        render: (job) => <span className="text-xs text-stone-500"><TimeAgo date={job.createdAt} /></span>,
      }
    );
    // Without labels the column would only push the others out of view.
    return hasLabels ? cols : cols.filter((c) => c.key !== 'labels');
  }, [isAllNamespaces, hasLabels]);

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Jobs</h2>
          <p className="mt-1 text-sm text-stone-500">
            Non-interactive runs on agents.
          </p>
        </div>
        <div className="mt-4 sm:mt-0">
          <CreateButton items={[{ label: 'Job', to: '/jobs/create' }]} />
        </div>
      </div>

      <div className="mb-4">
        <ResourceFilter
          placeholder="Filter jobs by name"
          selects={[
            { param: 'state', label: 'State', options: STATE_OPTIONS },
            { param: 'agent', label: 'Agent', options: agentOptions },
            { param: 'cronjob', label: 'Cron Job', options: cronJobOptions },
          ]}
        />
      </div>

      <ResourceTable
        rows={currentJobs}
        columns={columns}
        getRowKey={(j) => `${j.namespace}/${j.name}`}
        isLoading={isLoading}
        error={error as Error | null}
        errorTitle="Error loading jobs"
        onRetry={() => refetch()}
        sortKey={sort.key}
        sortOrder={sort.order}
        onSort={(key) => {
          toggleSort(key);
          setCurrentPage(1);
        }}
        serverSort
        ariaLabel="Jobs"
        selectedKeys={selectedJobs}
        onToggleRow={toggleJob}
        onToggleAll={toggleAll}
        selectAllLabel="Select all jobs"
        getSelectLabel={(j) => `Select job ${j.name}`}
        batchBar={
          selectedJobs.size > 0 ? (
            <div className="bg-primary-50 border-b border-primary-200 px-4 py-2.5 flex items-center justify-between gap-3">
              <span className="text-xs font-medium text-primary-700">
                {jobCount(selectedJobs.size)} selected
              </span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => setBatchAction('stop')}
                  disabled={batchProcessing}
                  className="px-3 py-1.5 text-xs font-medium text-amber-700 bg-amber-50 border border-amber-200 rounded-lg hover:bg-amber-100 transition-colors disabled:opacity-50"
                >
                  Stop Selected
                </button>
                <button
                  type="button"
                  onClick={() => setBatchAction('delete')}
                  disabled={batchProcessing}
                  className="px-3 py-1.5 text-xs font-medium text-red-600 bg-red-50 border border-red-200 rounded-lg hover:bg-red-100 transition-colors disabled:opacity-50"
                >
                  Delete Selected
                </button>
                <button
                  type="button"
                  onClick={() => setSelectedJobs(new Set())}
                  className="px-3 py-1.5 text-xs font-medium text-stone-500 hover:text-stone-700 transition-colors"
                >
                  Clear
                </button>
              </div>
            </div>
          ) : null
        }
        emptyState={
          filtered ? (
            <EmptyState icon={<JobIcon />} title="No Jobs Found" description="No job matches the filter." />
          ) : (
            <EmptyState
              icon={<JobIcon />}
              title="No Jobs Found"
              description="Non-interactive runs of an agent."
              link={{ label: 'View Agents', to: '/agents' }}
            />
          )
        }
        rowActions={(job) => (
          <RowActionButton
            variant="danger"
            title={`Delete ${job.name}`}
            onClick={() => setDeleteTarget(job)}
          >
            <DeleteActionIcon />
          </RowActionButton>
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
        open={batchAction !== null}
        title={batchAction === 'delete' ? 'Delete Jobs' : 'Stop Jobs'}
        message={`Are you sure you want to ${batchAction} ${jobCount(selectedJobs.size)}? ${batchAction === 'delete' ? 'This action cannot be undone.' : 'Running and waiting jobs will be stopped.'}`}
        confirmLabel={batchAction === 'delete' ? 'Delete All' : 'Stop All'}
        variant={batchAction === 'delete' ? 'danger' : 'warning'}
        onConfirm={() => {
          if (batchAction) executeBatch(batchAction);
        }}
        onCancel={() => setBatchAction(null)}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Job"
        message={
          <>
            Are you sure you want to delete job{' '}
            <DisplayName name={deleteTarget?.name ?? ''} displayName={deleteTarget?.displayName} />
            ? This action cannot be undone.
          </>
        }
        confirmLabel="Delete"
        variant="danger"
        onConfirm={handleDeleteOne}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}

export default JobsPage;
