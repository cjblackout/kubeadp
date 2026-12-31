// Copyright Contributors to the kubeadp project

import { Link } from 'react-router-dom';
import api, { type Job, type ListJobsParams } from '../../api/client';
import { StopIcon } from '../../components/ActionIconButtons';
import { DisplayName, displayNameText } from '../../components/DisplayName';
import { JobIcon } from '../../components/EmptyState';
import JobForm from '../../components/JobForm';
import Labels from '../../components/Labels';
import { DeleteActionIcon, type ResourceColumn } from '../../components/ResourceTable';
import { formatCost, formatTokens } from '../../components/SessionPanel';
import StatusBadge from '../../components/StatusBadge';
import { jobStateLabel } from '../../utils/jobStatus';
import { LABEL_AGENT, LABEL_CRONJOB } from '../../utils/labels';
import { formatDateTime } from '../../utils/time';
import { ageCol, engineCol, linkCol, nsCol, projectCol, textCol } from './columns';
import type { ResourceKindSpec } from './types';

const JOB_SORT_KEYS: Record<string, string> = {
  name: 'name', namespace: 'namespace', state: 'state', project: 'project', source: 'agent', cost: 'cost', created: 'created',
};
const JOB_STATE_OPTIONS = ['Pending', 'Queued', 'Running', 'Completed', 'Failed', 'Killed', 'Lost', 'Paused'].map((value) => ({ value, label: value }));

export const jobsKind: ResourceKindSpec<Job> = {
  id: 'jobs', label: 'Job', noun: 'job', title: 'Jobs', subtitle: 'Non-interactive runs on agents.',
  filterPlaceholder: 'Filter jobs by name', defaultSort: ['created', 'desc'], queryKey: 'jobs',
  source: {
    mode: 'server',
    sortKeys: JOB_SORT_KEYS,
    fetch: (ns, isAll, params) =>
      (isAll
        ? api.listAllJobs({ ...params, sortBy: params.sortBy as ListJobsParams['sortBy'] })
        : api.listJobs(ns, { ...params, sortBy: params.sortBy as ListJobsParams['sortBy'] })
      ).then((r) => ({ items: r.jobs, pagination: r.pagination })),
    poll: (rows) => (rows.some((t) => ['Running', 'Queued', 'Pending'].includes(t.phase)) ? 5000 : 30000),
    filters: [
      { param: 'state', label: 'State', serverParam: 'state', options: JOB_STATE_OPTIONS },
      { param: 'agent', label: 'Agent', labelKey: LABEL_AGENT, options: (ns, isAll) => (isAll ? api.listAllAgents({ limit: 100, sortOrder: 'asc' }) : api.listAgents(ns, { limit: 100, sortOrder: 'asc' })).then((r) => r.agents.map((a) => a.name)) },
      { param: 'cronjob', label: 'Cron Job', labelKey: LABEL_CRONJOB, options: (ns, isAll) => (isAll ? api.listAllCronJobs({ limit: 100, sortOrder: 'asc' }) : api.listCronJobs(ns, { limit: 100, sortOrder: 'asc' })).then((r) => r.cronJobs.map((c) => c.name)) },
    ],
  },
  columns: (rows, isAllNamespaces) => {
    const cols: ResourceColumn<Job>[] = [
      {
        key: 'name', label: 'Name', mobileRole: 'name', sortValue: (j) => displayNameText(j.name, j.displayName),
        render: (j) => (
          <div className="flex items-center gap-2 min-w-0">
            <Link to={`/jobs/${j.namespace}/${j.name}`} className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate">
              <DisplayName name={j.name} displayName={j.displayName} />
            </Link>
          </div>
        ),
      },
      ...nsCol<Job>(isAllNamespaces, (j) => j.namespace, true),
      {
        key: 'state', label: 'State', mobileRole: 'state', sortValue: jobStateLabel,
        render: (j) => (
          <div className="flex items-center gap-1.5">
            <StatusBadge phase={jobStateLabel(j)} />
            {j.labels?.['kubeadp.io/quota-warning'] ? (
              <span title={j.quotaNextCheck ? `Held for quota. Next check: ${formatDateTime(j.quotaNextCheck)}` : 'Held for quota'} className="px-1.5 py-0.5 rounded text-[10px] font-mono font-semibold bg-amber-100 text-amber-700">Held</span>
            ) : j.conditions?.some((c) => c.type === 'QuotaDenied' && c.status === 'True') ? (
              <span className="px-1.5 py-0.5 rounded text-[10px] font-mono font-semibold bg-rose-100 text-rose-700">Denied</span>
            ) : null}
          </div>
        ),
      },
      projectCol((j) => j.namespace, (j) => j.project, (j) => j.repository),
      engineCol((j) => j.worker?.engine, 'worker'),
      { key: 'labels', label: 'Labels', hideBelow: 'lg', mobileRole: 'hidden', render: (j) => <Labels labels={j.labels} maxDisplay={2} /> },
      linkCol('source', 'Agent', (j) => j.agentRef?.name, (j, v) => `/agents/${j.namespace}/${v}`),
      textCol('duration', 'Duration', (j) => j.duration || '—', { mono: true, hideBelow: 'md' }),
      {
        key: 'cost', label: 'Cost', hideBelow: 'lg', mobileRole: 'hidden', align: 'right', sortValue: (j) => j.session?.summary?.cost ?? 0,
        render: (j) => (
          <span className="text-xs text-stone-500 font-mono">
            {j.session?.summary ? (
              <span title={j.session.summary.tokenUsage ? `${formatTokens(j.session.summary.tokenUsage.input || 0)} in / ${formatTokens(j.session.summary.tokenUsage.output || 0)} out tokens` : ''}>
                {formatCost(j.session.summary.cost)}
              </span>
            ) : '—'}
          </span>
        ),
      },
      ageCol((j) => j.createdAt, 'created', true),
    ];
    return rows.some((j) => Object.keys(j.labels ?? {}).length > 0) ? cols : cols.filter((c) => c.key !== 'labels');
  },
  getRowKey: (j) => `${j.namespace}/${j.name}`,
  getName: (j) => j.displayName || j.name,
  getSelectionName: (j) => displayNameText(j.name, j.displayName),
  selectionComplete: (p, rows) => (p?.totalCount ?? 0) <= rows.length,
  actions: [
    { id: 'stop', label: 'Stop', done: 'stopped', icon: <StopIcon />, when: () => false, run: (j) => api.stopJob(j.namespace, j.name), batch: { warning: 'Running and waiting jobs will be stopped.' } },
    {
      id: 'delete', label: 'Delete', done: 'deleted', icon: <DeleteActionIcon />, variant: 'danger',
      run: (j) => api.deleteJob(j.namespace, j.name),
      confirm: { message: (j) => <>Are you sure you want to delete job <DisplayName name={j.name} displayName={j.displayName} />? This action cannot be undone.</> },
      batch: { warning: 'This action cannot be undone.' },
    },
  ],
  empty: { icon: <JobIcon />, title: 'No Jobs Found', description: 'Non-interactive runs of an agent.', filteredDescription: 'No job matches the filter.', link: { label: 'View Agents', to: '/agents' } },
  form: { renderCreate: ({ navigate }) => <JobForm onSuccess={(job) => navigate(`/jobs/${job.namespace}/${job.name}`)} onCancel={() => navigate('/jobs')} /> },
};
