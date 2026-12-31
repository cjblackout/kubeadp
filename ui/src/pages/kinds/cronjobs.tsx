// Copyright Contributors to the kubeadp project

import api, { type CronJob } from '../../api/client';
import { PauseIcon, PlayIcon } from '../../components/ActionIconButtons';
import CronJobForm from '../../components/CronJobForm';
import { CronIcon } from '../../components/EmptyState';
import { DeleteActionIcon } from '../../components/ResourceTable';
import { ageCol, dateCol, linkCol, nameCol, nsCol, projectCol, stateCol, textCol } from './columns';
import type { ResourceKindSpec } from './types';

const STATUS_OPTIONS = [{ value: 'enabled', label: 'Enabled' }, { value: 'suspended', label: 'Suspended' }];

export const cronjobsKind: ResourceKindSpec<CronJob> = {
  id: 'cronjobs', label: 'Cron Job', noun: 'cron job', title: 'Cron Jobs', subtitle: 'Recurring jobs on a schedule.',
  filterPlaceholder: 'Filter cron jobs by name', defaultSort: ['age', 'desc'], queryKey: 'cronjobs',
  source: {
    mode: 'all',
    fetch: (ns, isAll, params) => (isAll ? api.listAllCronJobs(params) : api.listCronJobs(ns, params)).then((r) => ({ items: r.cronJobs, total: r.total })),
    poll: () => 30000,
    filters: [{ param: 'status', label: 'State', value: (ct) => (ct.suspend ? 'suspended' : 'enabled'), options: STATUS_OPTIONS }],
  },
  columns: (_rows, isAllNamespaces) => [
    nameCol((ct) => `/cronjobs/${ct.namespace}/${ct.name}`, (ct) => ct.name, (ct) => ct.name),
    ...nsCol<CronJob>(isAllNamespaces, (ct) => ct.namespace),
    textCol('schedule', 'Schedule', (ct) => ct.schedule, { mono: true }),
    linkCol('source', 'Agent', (ct) => ct.jobTemplate.agentRef?.name, (ct, a) => `/agents/${ct.namespace}/${a}`),
    projectCol((ct) => ct.namespace, (ct) => ct.jobTemplate.project, (ct) => ct.jobTemplate.repository, true),
    stateCol((ct) => ({ phase: ct.suspend ? 'Suspended' : 'Enabled', tone: ct.suspend ? 'neutral' : 'ok' })),
    dateCol('lastRun', 'Last Run', (ct) => ct.lastScheduleTime),
    dateCol('nextRun', 'Next Run', (ct) => ct.nextScheduleTime),
    ageCol((ct) => ct.createdAt, 'age', true),
  ],
  getRowKey: (ct) => `${ct.namespace}/${ct.name}`,
  getName: (ct) => ct.name,
  editPath: (ct) => `/cronjobs/${ct.namespace}/${ct.name}/edit`,
  actions: [
    {
      id: 'toggle-suspend',
      label: (ct) => (ct.suspend ? 'Resume' : 'Suspend'),
      done: 'updated',
      icon: (ct) => (ct.suspend ? <PlayIcon /> : <PauseIcon />),
      variant: (ct) => (ct.suspend ? 'success' : 'warning'),
      run: (ct) => (ct.suspend ? api.resumeCronJob(ct.namespace, ct.name) : api.suspendCronJob(ct.namespace, ct.name)),
      toast: (_r, ct) => ({ text: `Cron job "${ct.name}" ${ct.suspend ? 'resumed' : 'suspended'}`, tone: 'success' }),
    },
    { id: 'delete', label: 'Delete', done: 'deleted', icon: <DeleteActionIcon />, variant: 'danger', run: (ct) => api.deleteCronJob(ct.namespace, ct.name), confirm: { effect: 'Its jobs are deleted as well. This action cannot be undone.' } },
  ],
  empty: { icon: <CronIcon />, title: 'No Cron Jobs Found', description: 'Recurring jobs on a schedule.' },
  form: {
    renderCreate: ({ navigate }) => <CronJobForm mode="create" onSuccess={(cj) => navigate(`/cronjobs/${cj.namespace}/${cj.name}`)} onCancel={() => navigate('/cronjobs')} />,
    renderEdit: (cj, { navigate }) => <CronJobForm mode="edit" initial={cj} onSuccess={(u) => navigate(`/cronjobs/${u.namespace}/${u.name}`)} onCancel={() => navigate(`/cronjobs/${cj.namespace}/${cj.name}`)} />,
    edit: { fetchOne: (ns, name) => api.getCronJob(ns!, name) },
  },
};
