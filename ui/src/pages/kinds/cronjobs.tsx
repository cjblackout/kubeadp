// Copyright Contributors to the kubeadp project

import { useMemo } from 'react';
import api, { type CronJob } from '../../api/client';
import CronJobForm from '../../components/CronJobForm';
import { CronIcon } from '../../components/EmptyState';
import StatusBadge from '../../components/StatusBadge';
import TimeAgo from '../../components/TimeAgo';
import { useListParam } from '../../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../../hooks/useListAll';
import { ageCol, monoLink, nameLink, none, nsCol, projectCell } from './columns';
import type { ResourceKindSpec } from './types';

const STATUS_OPTIONS = [
  { value: 'enabled', label: 'Enabled' },
  { value: 'suspended', label: 'Suspended' },
];

export const cronjobsKind: ResourceKindSpec<CronJob> = {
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
};
