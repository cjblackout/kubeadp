// Copyright Contributors to the kubeadp project

import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, { type Job, type ListJobsParams } from '../../api/client';
import { DisplayName, displayNameText } from '../../components/DisplayName';
import { JobIcon } from '../../components/EmptyState';
import { EngineLabel } from '../../components/EngineLabel';
import JobForm from '../../components/JobForm';
import Labels from '../../components/Labels';
import { DEFAULT_PAGE_SIZE, type ResourceColumn } from '../../components/ResourceTable';
import { formatCost, formatTokens } from '../../components/SessionPanel';
import StatusBadge from '../../components/StatusBadge';
import { useListParam } from '../../hooks/useFilterState';
import { jobStateLabel } from '../../utils/jobStatus';
import { LABEL_AGENT, LABEL_CRONJOB } from '../../utils/labels';
import { formatDateTime } from '../../utils/time';
import { addLabel, ageCol, monoLink, none, nsCol, projectCell, useFilterOptions } from './columns';
import type { ResourceKindSpec } from './types';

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

export const jobsKind: ResourceKindSpec<Job> = {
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
};
