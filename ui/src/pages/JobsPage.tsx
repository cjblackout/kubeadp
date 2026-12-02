import React, { useState, useEffect, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import api from '../api/client';
import StatusBadge from '../components/StatusBadge';
import Labels from '../components/Labels';
import TimeAgo from '../components/TimeAgo';
import OriginChip from '../components/OriginChip';
import { formatTokens, formatCost } from '../components/SessionPanel';
import ResourceFilter from '../components/ResourceFilter';
import MultiSelect from '../components/MultiSelect';
import SortableHeader from '../components/SortableHeader';
import ConfirmDialog from '../components/ConfirmDialog';
import EmptyState, { JobIcon } from '../components/EmptyState';
import { TableSkeleton } from '../components/Skeleton';
import { useFilterState } from '../hooks/useFilterState';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { LABEL_AGENT, LABEL_AGENT_TEMPLATE, LABEL_CRONJOB, appendLabelSelector } from '../utils/labels';

const PAGE_SIZE_OPTIONS = [10, 20, 50];
const PHASE_OPTIONS = [
  { value: 'Pending', label: 'Pending' },
  { value: 'Queued', label: 'Queued' },
  { value: 'Running', label: 'Running' },
  { value: 'Completed', label: 'Completed' },
  { value: 'Failed', label: 'Failed' },
];

type SourceFilter = '' | 'agent' | 'template';

function JobsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [currentPage, setCurrentPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [phaseFilter, setPhaseFilter] = useState<string[]>([]);
  const [agentFilter, setAgentFilter] = useState<string[]>([]);
  const [cronJobFilter, setCronJobFilter] = useState<string[]>([]);
  const [sourceFilter, setSourceFilter] = useState<SourceFilter>('');
  const [sortOrder, setSortOrder] = useState<'asc' | 'desc'>('desc');
  const [filters, setFilters] = useFilterState();
  const [selectedJobs, setSelectedJobs] = useState<Set<string>>(new Set());
  const [batchAction, setBatchAction] = useState<'delete' | 'stop' | null>(null);
  const [batchProcessing, setBatchProcessing] = useState(false);

  useEffect(() => {
    setCurrentPage(1);
    setSelectedJobs(new Set());
  }, [namespace, phaseFilter, agentFilter, cronJobFilter, sourceFilter, filters.name, filters.labelSelector]);

  // Reset filters when namespace changes
  useEffect(() => {
    setAgentFilter([]);
    setCronJobFilter([]);
    setSourceFilter('');
  }, [namespace]);

  const { data: agentsData } = useQuery({
    queryKey: ['agents-for-filter', namespace],
    queryFn: () =>
      isAllNamespaces
        ? api.listAllAgents({ limit: 100, sortOrder: 'asc' })
        : api.listAgents(namespace, { limit: 100, sortOrder: 'asc' }),
    staleTime: 60_000,
  });

  const uniqueAgentNames = useMemo(
    () => agentsData ? [...new Set(agentsData.agents.map((a) => a.name))] : [],
    [agentsData]
  );

  const { data: cronJobsData } = useQuery({
    queryKey: ['cronjobs-for-filter', namespace],
    queryFn: () =>
      isAllNamespaces
        ? api.listAllCronJobs({ limit: 100, sortOrder: 'asc' })
        : api.listCronJobs(namespace, { limit: 100, sortOrder: 'asc' }),
    staleTime: 60_000,
  });

  const uniqueCronJobNames = useMemo(
    () => cronJobsData ? [...new Set(cronJobsData.cronJobs.map((ct) => ct.name))] : [],
    [cronJobsData]
  );

  const agentOptions = useMemo(
    () => uniqueAgentNames.map((name) => ({ value: name, label: name })),
    [uniqueAgentNames]
  );

  const cronJobOptions = useMemo(
    () => uniqueCronJobNames.map((name) => ({ value: name, label: name })),
    [uniqueCronJobNames]
  );

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['jobs', namespace, currentPage, pageSize, phaseFilter, agentFilter, cronJobFilter, sourceFilter, sortOrder, filters.name, filters.labelSelector],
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
      if (sourceFilter === 'agent') {
        labelSelector = appendLabelSelector(labelSelector, LABEL_AGENT);
      } else if (sourceFilter === 'template') {
        labelSelector = appendLabelSelector(labelSelector, `!${LABEL_AGENT}`);
      }
      const params = {
        limit: pageSize,
        offset: (currentPage - 1) * pageSize,
        sortOrder,
        name: filters.name || undefined,
        labelSelector: labelSelector || undefined,
        phase: phaseFilter.length > 0 ? phaseFilter.join(',') : undefined,
      };
      return isAllNamespaces
        ? api.listAllJobs(params)
        : api.listJobs(namespace, params);
    },
    refetchInterval: (query) => {
      const jobs = query.state.data?.jobs;
      // Poll frequently while jobs are in active states, slow down otherwise
      if (jobs?.some((t) => ['Running', 'Queued', 'Pending'].includes(t.phase))) return 5000;
      return 30000;
    },
  });

  const currentJobs = data?.jobs || [];
  const allSelected = currentJobs.length > 0 && currentJobs.every(t => selectedJobs.has(`${t.namespace}/${t.name}`));

  const toggleJob = (ns: string, name: string) => {
    const key = `${ns}/${name}`;
    setSelectedJobs(prev => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key); else next.add(key);
      return next;
    });
  };

  const toggleAll = () => {
    if (allSelected) {
      setSelectedJobs(new Set());
    } else {
      setSelectedJobs(new Set(currentJobs.map(t => `${t.namespace}/${t.name}`)));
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
      addToast(`${success} job(s) ${action === 'delete' ? 'deleted' : 'stopped'} successfully`, 'success');
    } else {
      addToast(`${success} succeeded, ${failed} failed`, failed > 0 ? 'error' : 'success');
    }
  };

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6 [&>a:last-child]:mt-4 sm:[&>a:last-child]:mt-0">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Jobs</h2>
          <p className="mt-1 text-sm text-stone-500">
            Manage and monitor AI agent jobs
          </p>
        </div>
        <div className="mt-4 sm:mt-0">
          <Link
            to="/jobs/create"
            className="inline-flex items-center gap-2 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
          >
            <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
              <path d="M12 5v14M5 12h14" strokeLinecap="round" />
            </svg>
            New Job
          </Link>
        </div>
      </div>

      {/* Filter bar */}
      <div className="mb-4">
        <ResourceFilter
          filters={filters}
          onFilterChange={setFilters}
          placeholder="Filter jobs by name..."
        >
          <MultiSelect
            options={PHASE_OPTIONS}
            selected={phaseFilter}
            onChange={setPhaseFilter}
            label="Status"
          />
          <div className="flex items-center gap-1.5">
            <span className="text-xs text-stone-400 font-medium">Source:</span>
            <select
              value={sourceFilter}
              onChange={(e) => setSourceFilter(e.target.value as SourceFilter)}
              className="block w-32 rounded-md border border-stone-200 bg-stone-50 focus:bg-white focus:border-primary-400 focus:ring-1 focus:ring-primary-200 text-xs text-stone-600 py-1.5 transition-colors"
            >
              <option value="">All</option>
              <option value="agent">Agent</option>
              <option value="template">Template</option>
            </select>
          </div>
          {agentOptions.length > 0 && (
            <MultiSelect
              options={agentOptions}
              selected={agentFilter}
              onChange={setAgentFilter}
              label="Agent"
            />
          )}
          {cronJobOptions.length > 0 && (
            <MultiSelect
              options={cronJobOptions}
              selected={cronJobFilter}
              onChange={setCronJobFilter}
              label="CronJob"
            />
          )}
        </ResourceFilter>
      </div>

      {isLoading ? (
        <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
          <TableSkeleton rows={5} cols={isAllNamespaces ? 9 : 8} />
        </div>
      ) : error ? (
        <div className="bg-red-50 border border-red-200 rounded-xl p-5">
          <p className="text-red-700 text-sm">Error loading jobs: {(error as Error).message}</p>
          <button
            onClick={() => refetch()}
            className="mt-3 text-sm text-red-600 hover:text-red-800 font-medium"
          >
            Retry
          </button>
        </div>
      ) : (
        <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
          {/* Batch action bar */}
          {selectedJobs.size > 0 && (
            <div className="bg-primary-50 border-b border-primary-200 px-5 py-2.5 flex items-center justify-between gap-3">
              <span className="text-xs font-medium text-primary-700">
                {selectedJobs.size} job(s) selected
              </span>
              <div className="flex items-center gap-2">
                <button
                  onClick={() => setBatchAction('stop')}
                  disabled={batchProcessing}
                  className="px-3 py-1.5 text-xs font-medium text-amber-700 bg-amber-50 border border-amber-200 rounded-lg hover:bg-amber-100 transition-colors disabled:opacity-50"
                >
                  Stop Selected
                </button>
                <button
                  onClick={() => setBatchAction('delete')}
                  disabled={batchProcessing}
                  className="px-3 py-1.5 text-xs font-medium text-red-600 bg-red-50 border border-red-200 rounded-lg hover:bg-red-100 transition-colors disabled:opacity-50"
                >
                  Delete Selected
                </button>
                <button
                  onClick={() => setSelectedJobs(new Set())}
                  className="px-3 py-1.5 text-xs font-medium text-stone-500 hover:text-stone-700 transition-colors"
                >
                  Clear
                </button>
              </div>
            </div>
          )}

          <div className="overflow-x-auto">
          <table className="min-w-full divide-y divide-stone-100">
            <thead className="bg-stone-50/60">
              <tr>
                <th className="px-3 py-3 w-8">
                  <input
                    type="checkbox"
                    checked={allSelected}
                    onChange={toggleAll}
                    className="rounded border-stone-300 text-primary-600 focus:ring-primary-500"
                  />
                </th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                  Name
                </th>
                {isAllNamespaces && (
                  <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                    Namespace
                  </th>
                )}
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                  Status
                </th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider hidden md:table-cell">
                  Worker / Diff
                </th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider hidden lg:table-cell">
                  Labels
                </th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                  Source
                </th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider hidden sm:table-cell">
                  Duration
                </th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider hidden lg:table-cell">
                  Cost
                </th>
                <SortableHeader
                  label="Created"
                  active={true}
                  order={sortOrder}
                  onToggle={() => { setSortOrder(o => o === 'desc' ? 'asc' : 'desc'); setCurrentPage(1); }}
                />
              </tr>
            </thead>
            <tbody className="bg-white divide-y divide-stone-100">
              {data?.jobs.length === 0 ? (
                <tr>
                  <td colSpan={isAllNamespaces ? 9 : 8}>
                    <EmptyState
                      icon={<JobIcon />}
                      title="No jobs found"
                      description="Jobs are units of work sent to AI agents. Create a job to get started with automated coding, code review, or any AI-powered workflow."
                      action={{ label: 'Create Job', to: '/jobs/create' }}
                      secondaryAction={{ label: 'View Agents', to: '/agents' }}
                    />
                  </td>
                </tr>
              ) : (
                data?.jobs.map((job) => (
                  <tr key={`${job.namespace}/${job.name}`} className={`hover:bg-stone-50/60 transition-colors ${selectedJobs.has(`${job.namespace}/${job.name}`) ? 'bg-primary-50/40' : ''}`}>
                    <td className="px-3 py-3.5 w-8">
                      <input
                        type="checkbox"
                        checked={selectedJobs.has(`${job.namespace}/${job.name}`)}
                        onChange={() => toggleJob(job.namespace, job.name)}
                        className="rounded border-stone-300 text-primary-600 focus:ring-primary-500"
                      />
                    </td>
                    <td className="px-5 py-3.5 whitespace-nowrap">
                      <div className="flex items-center gap-2">
                        <Link
                          to={`/jobs/${job.namespace}/${job.name}`}
                          className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
                        >
                          {job.name}
                        </Link>
                        <OriginChip job={job} />
                      </div>
                    </td>
                    {isAllNamespaces && (
                      <td className="px-5 py-3.5 whitespace-nowrap text-sm text-stone-400">
                        {job.namespace}
                      </td>
                    )}
                    <td className="px-5 py-3.5 whitespace-nowrap">
                      <div className="flex items-center gap-1.5">
                        <StatusBadge phase={job.phase || 'Pending'} />
                        {job.labels?.['kubeadp.io/quota-warning'] ? (
                          <span className="px-1.5 py-0.5 rounded text-[10px] font-mono uppercase font-semibold bg-amber-100 text-amber-700">
                            held
                          </span>
                        ) : job.conditions?.some((c) => c.type === 'QuotaDenied' && c.status === 'True') ? (
                          <span className="px-1.5 py-0.5 rounded text-[10px] font-mono uppercase font-semibold bg-rose-100 text-rose-700">
                            denied
                          </span>
                        ) : null}
                        {job.worker?.status && (
                          <span className={`px-1.5 py-0.5 rounded text-[10px] font-mono uppercase font-semibold ${
                            job.worker.status === 'running' ? 'bg-blue-100 text-blue-700' :
                            job.worker.status === 'done' ? 'bg-emerald-100 text-emerald-700' :
                            job.worker.status === 'failed' || job.worker.status === 'killed' ? 'bg-rose-100 text-rose-700' :
                            'bg-stone-100 text-stone-600'
                          }`}>
                            {job.worker.status}
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="px-5 py-3.5 whitespace-nowrap hidden md:table-cell">
                      <div className="flex flex-col gap-0.5">
                        <div className="flex items-center gap-1.5">
                          {job.worker?.engine && (
                            <span className="text-[11px] px-1.5 py-0.5 rounded bg-stone-100 text-stone-700 font-mono font-medium">
                              {job.worker.engine}
                            </span>
                          )}
                          {job.worker?.model && (
                            <span className="text-[11px] text-stone-500 font-mono truncate max-w-[120px]" title={job.worker.model}>
                              {job.worker.model}
                            </span>
                          )}
                        </div>
                        {job.worker?.diff && ((job.worker.diff.files ?? 0) > 0 || (job.worker.diff.additions ?? 0) > 0 || (job.worker.diff.deletions ?? 0) > 0) ? (
                          <div className="flex items-center gap-1 text-[11px] font-mono">
                            <span className="text-stone-500">{job.worker.diff.files} files</span>
                            <span className="text-emerald-600 font-semibold">+{job.worker.diff.additions}</span>
                            <span className="text-rose-600 font-semibold">-{job.worker.diff.deletions}</span>
                          </div>
                        ) : null}
                      </div>
                    </td>
                    <td className="px-5 py-3.5 hidden lg:table-cell">
                      <Labels labels={job.labels} maxDisplay={2} />
                    </td>
                    <td className="px-5 py-3.5 whitespace-nowrap text-xs">
                      {job.agentRef ? (
                        <Link to={`/agents/${job.namespace}/${job.agentRef.name}`} className="text-stone-500 hover:text-primary-600 font-mono transition-colors">
                          {job.agentRef.name}
                        </Link>
                      ) : job.templateRef ? (
                        <Link to={`/templates/${job.namespace}/${job.templateRef.name}`} className="text-amber-600 hover:text-amber-700 font-mono transition-colors">
                          {job.templateRef.name}
                        </Link>
                      ) : (
                        <span className="text-stone-400 font-mono">-</span>
                      )}
                    </td>
                    <td className="px-5 py-3.5 whitespace-nowrap text-sm text-stone-400 hidden sm:table-cell font-mono text-xs">
                      {job.duration || '-'}
                    </td>
                    <td className="px-5 py-3.5 whitespace-nowrap text-xs text-stone-400 hidden lg:table-cell font-mono">
                      {job.session?.summary ? (
                        <span title={job.session.summary.tokenUsage ? `${formatTokens((job.session.summary.tokenUsage.input || 0) + (job.session.summary.tokenUsage.output || 0))} tokens` : ''}>
                          {formatCost(job.session.summary.cost)}
                        </span>
                      ) : '-'}
                    </td>
                    <td className="px-5 py-3.5 whitespace-nowrap text-xs text-stone-400">
                      <TimeAgo date={job.createdAt} />
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
          </div>

          {/* Pagination */}
          {data?.pagination && data.pagination.totalCount > 0 && (
            <div className="bg-white px-5 py-3 flex items-center justify-between gap-3 border-t border-stone-100">
              <div className="flex-1 flex justify-between sm:hidden">
                <button
                  onClick={() => setCurrentPage(p => Math.max(1, p - 1))}
                  disabled={currentPage === 1}
                  className="px-3 py-1.5 text-sm font-medium text-stone-600 bg-stone-100 rounded-lg hover:bg-stone-200 disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
                >
                  Previous
                </button>
                <button
                  onClick={() => setCurrentPage(p => p + 1)}
                  disabled={!data.pagination.hasMore}
                  className="ml-3 px-3 py-1.5 text-sm font-medium text-stone-600 bg-stone-100 rounded-lg hover:bg-stone-200 disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
                >
                  Next
                </button>
              </div>
              <div className="hidden sm:flex-1 sm:flex sm:items-center sm:justify-between gap-3">
                <div className="flex items-center space-x-4">
                  <p className="text-xs text-stone-400">
                    <span className="font-medium text-stone-600">{data.pagination.offset + 1}</span>
                    {' '}-{' '}
                    <span className="font-medium text-stone-600">
                      {Math.min(data.pagination.offset + data.jobs.length, data.pagination.totalCount)}
                    </span>
                    {' '}of{' '}
                    <span className="font-medium text-stone-600">{data.pagination.totalCount}</span>
                  </p>
                  <select
                    value={pageSize}
                    onChange={(e) => {
                      setPageSize(Number(e.target.value));
                      setCurrentPage(1);
                    }}
                    className="block w-16 rounded-lg border-stone-200 text-xs text-stone-600 focus:border-primary-500 focus:ring-primary-500"
                  >
                    {PAGE_SIZE_OPTIONS.map((size) => (
                      <option key={size} value={size}>{size}</option>
                    ))}
                  </select>
                </div>
                <div className="flex items-center space-x-1">
                  <button
                    onClick={() => setCurrentPage(p => Math.max(1, p - 1))}
                    disabled={currentPage === 1}
                    className="px-3 py-1.5 text-xs font-medium text-stone-500 bg-stone-50 border border-stone-200 rounded-lg hover:bg-stone-100 disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
                  >
                    Prev
                  </button>
                  <span className="px-3 py-1.5 text-xs font-mono text-stone-500">
                    {currentPage}/{Math.ceil(data.pagination.totalCount / pageSize)}
                  </span>
                  <button
                    onClick={() => setCurrentPage(p => p + 1)}
                    disabled={!data.pagination.hasMore}
                    className="px-3 py-1.5 text-xs font-medium text-stone-500 bg-stone-50 border border-stone-200 rounded-lg hover:bg-stone-100 disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
                  >
                    Next
                  </button>
                </div>
              </div>
            </div>
          )}
        </div>
      )}

      <ConfirmDialog
        open={batchAction !== null}
        title={batchAction === 'delete' ? 'Delete Jobs' : 'Stop Jobs'}
        message={`Are you sure you want to ${batchAction} ${selectedJobs.size} job(s)? ${batchAction === 'delete' ? 'This action cannot be undone.' : 'Running jobs will be stopped.'}`}
        confirmLabel={batchAction === 'delete' ? 'Delete All' : 'Stop All'}
        variant={batchAction === 'delete' ? 'danger' : 'warning'}
        onConfirm={() => {
          if (batchAction) executeBatch(batchAction);
        }}
        onCancel={() => setBatchAction(null)}
      />
    </div>
  );
}

export default JobsPage;
