// Copyright Contributors to the kubeadp project

import React, { useEffect, useMemo, useState } from 'react';
import { Link, type NavigateFunction } from 'react-router-dom';
import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  agentHostsJobs, agentHostsSessions, engineDisplayName, formatHosts, isForbiddenError, namespacesError,
  type Agent, type AgentSession, type AgentTemplate, type CronJob, type Job, type ListJobsParams, type Project, type RoleItem, type Team,
} from '../api/client';
import { PlayIcon, RestartIcon, StopIcon } from '../components/ActionIconButtons';
import AgentForm from '../components/AgentForm';
import AgentStatusBadge from '../components/AgentStatusBadge';
import AgentTemplateForm from '../components/AgentTemplateForm';
import type { BatchAction } from '../components/BatchSelection';
import ConfirmDialog from '../components/ConfirmDialog';
import CronJobForm from '../components/CronJobForm';
import { DisplayName, displayNameText } from '../components/DisplayName';
import { AgentIcon, CronIcon, JobIcon, SessionIcon, TemplateIcon } from '../components/EmptyState';
import { EngineLabel } from '../components/EngineLabel';
import JobForm from '../components/JobForm';
import Labels from '../components/Labels';
import ProjectForm from '../components/ProjectForm';
import type { FilterSelect } from '../components/ResourceFilter';
import { DEFAULT_PAGE_SIZE, DeleteActionIcon, EditActionIcon, RowActionButton, RowActionLink, type ResourceColumn } from '../components/ResourceTable';
import RoleForm from '../components/RoleForm';
import { describeRoleDeletion } from '../components/RoleRuleRows';
import SessionForm from '../components/SessionForm';
import { formatCost, formatTokens } from '../components/SessionPanel';
import { DetailSkeleton } from '../components/Skeleton';
import StatusBadge from '../components/StatusBadge';
import TeamForm from '../components/TeamForm';
import TimeAgo from '../components/TimeAgo';
import { useToast } from '../contexts/ToastContext';
import { useListParam, type FilterState, type SortState } from '../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../hooks/useListAll';
import { usePendingRows } from '../hooks/usePendingRows';
import { appendLabelSelector, LABEL_AGENT, LABEL_AGENT_TEMPLATE, LABEL_CRONJOB } from '../utils/labels';
import { jobStateLabel } from '../utils/jobStatus';
import { KUBEADP_ROLE_LABEL_SELECTOR, roleDetailPath, roleEditPath } from '../utils/roleRoutes';
import { teamHealth } from '../utils/teamHealth';
import { templateScope } from '../utils/templates';
import { formatDateTime } from '../utils/time';

export type ResourceKindId = 'jobs' | 'agents' | 'teams' | 'sessions' | 'roles' | 'projects' | 'cronjobs' | 'templates';

export interface ListContext { namespace: string; isAllNamespaces: boolean; filters: FilterState; sort: SortState }
export interface ListResult<T> {
  rows: T[];
  isLoading: boolean;
  error: unknown;
  forbidden?: boolean;
  filtered?: boolean;
  onRetry: () => void;
  selects?: FilterSelect[];
  selectionView?: unknown;
  pagination?: { totalCount: number; hasMore: boolean };
  page?: number;
  pageSize?: number;
  onPageChange?: (page: number) => void;
  onPageSizeChange?: (size: number) => void;
  onSortChange?: () => void;
}
export interface ExtraRowActions { dialog?: React.ReactNode; trigger: (kind: string, row: unknown) => void; isPending: (key: string) => boolean }
export interface ResourceKindSpec<T> {
  id: ResourceKindId;
  label: string;
  noun: string;
  title: string;
  subtitle: string;
  ariaLabel?: string;
  basePath?: string;
  filterPlaceholder: string;
  hideFilterLabels?: boolean;
  defaultSort: [string, 'asc' | 'desc'];
  queryKey: string;
  editQueryKey?: string;
  invalidateKeys?: string[];
  serverSort?: boolean;
  useList: (ctx: ListContext) => ListResult<T>;
  columns: (rows: T[], isAllNamespaces: boolean) => ResourceColumn<T>[];
  getRowKey: (row: T) => string;
  getName: (row: T) => string;
  getSelectionName?: (row: T) => string;
  selection?: { actions: BatchAction<T>[]; isComplete?: (p: { totalCount: number } | undefined, rows: T[]) => boolean };
  editPath?: (row: T) => string;
  editTitle?: string;
  hideEdit?: (row: T) => boolean;
  toggleSuspend?: { isSuspended: (row: T) => boolean; suspend: (row: T) => Promise<unknown>; resume: (row: T) => Promise<unknown> };
  deleteOne: (row: T) => Promise<unknown>;
  deleteActionTitle?: string;
  deleteDisabled?: (row: T) => boolean;
  deleteMessage?: (row: T) => React.ReactNode;
  deleteErrorPrefix?: string;
  useExtraRowActions?: () => ExtraRowActions;
  renderRowActions?: (row: T, extra: ExtraRowActions, onDelete: () => void) => React.ReactNode;
  empty: { icon: React.ReactNode; title: string; description: string; filteredDescription?: string; forbidden?: string; link?: { label: string; to: string }; children?: React.ReactNode };
  form: {
    renderCreate: (ctx: { navigate: NavigateFunction; searchParams: URLSearchParams }) => React.ReactNode;
    renderEdit?: (data: T, ctx: { navigate: NavigateFunction; namespace?: string; name: string; isCluster: boolean; onConflict: () => void }) => React.ReactNode;
    edit?: {
      paramName?: string;
      isCluster?: boolean;
      notFoundNoun?: string;
      queryKey?: (ns: string | undefined, name: string, isCluster: boolean) => unknown[];
      fetchOne: (ns: string | undefined, name: string, isCluster: boolean, globalNs: string) => Promise<T>;
      notFoundDetail?: (name: string, ns?: string) => string;
      errorBackTo?: (ns: string | undefined, name: string, isCluster: boolean) => string;
      errorBackLabel?: string;
      errorBreadcrumbs?: (name: string) => { label: string; to?: string }[];
      loadingView?: React.ReactNode;
      retryOnError?: boolean;
      stickyConflict?: boolean;
    };
  };
}

const none = <span className="text-xs text-stone-400 font-mono">—</span>;
const monoLink = (to: string, text: string) => <Link to={to} className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors">{text}</Link>;
const addLabel = (sel: string, k: string, vals: string[]) => (vals.length === 1 ? appendLabelSelector(sel, `${k}=${vals[0]}`) : vals.length > 1 ? appendLabelSelector(sel, `${k} in (${vals.join(',')})`) : sel);
const nsCol = <T,>(all: boolean, get: (r: T) => string, muted = false): ResourceColumn<T>[] =>
  all ? [{ key: 'namespace', label: 'Namespace', mobileLabel: 'Namespace', sortValue: get, render: (r) => <span className={`${muted ? 'text-stone-400' : 'text-stone-500'} text-xs font-mono`}>{get(r)}</span> }] : [];
const ageCol = <T,>(get: (r: T) => string | undefined, key = 'age', sortable?: boolean): ResourceColumn<T> => ({
  key, label: 'Age', mobileLabel: 'Age', sortable,
  sortValue: (r) => { const d = get(r); return d ? new Date(d).getTime() : 0; },
  render: (r) => { const d = get(r); return <span className="text-xs text-stone-500">{d ? <TimeAgo age date={d} /> : '—'}</span>; },
});
const countCol = <T,>(key: string, label: string, get: (r: T) => number): ResourceColumn<T> => ({
  key, label, mobileLabel: label, align: 'right', sortValue: get, render: (r) => <span className="text-xs font-mono text-stone-600">{get(r)}</span>,
});
const nameLink = <T,>(to: (r: T) => string, content: (r: T) => React.ReactNode, sortValue: (r: T) => string): ResourceColumn<T> => ({
  key: 'name', label: 'Name', mobileRole: 'name', sortValue,
  render: (r) => <Link to={to(r)} className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors">{content(r)}</Link>,
});
const projectCell = (ns: string, project?: string, repo?: string, stack = false) =>
  project ? (
    <div className={stack ? 'flex flex-col' : 'flex items-center gap-1.5 min-w-0'}>
      <Link to={`/projects/${ns}/${project}`} className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors truncate">{project}</Link>
      {repo && repo !== project && <span className="text-[11px] text-stone-400 font-mono truncate max-w-[120px]" title={repo}>{repo}</span>}
    </div>
  ) : none;

function useNamespacedList<T, R>(
  key: string, ns: string, all: boolean, fetch: (n: string) => Promise<R>, pick: (r: R) => T[], idOf: (t: T, n: string) => string,
  match: (t: T, n: string, q: string) => boolean, q: string,
) {
  const nsQ = useQuery({ queryKey: ['namespaces'], queryFn: () => api.getNamespaces(), enabled: all });
  const namespaces = nsQ.data?.namespaces || [];
  const perNs = useQueries({ queries: namespaces.map((n) => ({ queryKey: [key, n], queryFn: () => fetch(n) })) });
  const single = useQuery({ queryKey: [key, ns], queryFn: () => fetch(ns), enabled: !all });
  const seen = new Set<string>();
  const rows: { item: T; namespace: string }[] = [];
  const push = (item: T, n: string) => { const id = idOf(item, n); if (!seen.has(id)) { seen.add(id); rows.push({ item, namespace: n }); } };
  if (all) perNs.forEach((p, i) => p.data && pick(p.data).forEach((it) => push(it, namespaces[i])));
  else if (single.data) pick(single.data).forEach((it) => push(it, ns));
  const query = q.toLowerCase();
  return {
    rows: query ? rows.filter((r) => match(r.item, r.namespace, query)) : rows,
    isLoading: all ? nsQ.isLoading || perNs.some((p) => p.isLoading) : single.isLoading,
    error: all ? nsQ.error || namespacesError(perNs) : single.error,
    onRetry: () => void (all ? nsQ.refetch() : single.refetch()),
  };
}

function useFilterOptions(key: string, ns: string, fetcher: () => Promise<string[]>) {
  const { data } = useQuery({ queryKey: [key, ns], queryFn: fetcher, staleTime: 60_000 });
  return useMemo(() => [...new Set(data ?? [])].map((v) => ({ value: v, label: v })), [data]);
}

const JOB_SORT: Record<string, ListJobsParams['sortBy']> = { name: 'name', namespace: 'namespace', state: 'state', project: 'project', source: 'agent', cost: 'cost', created: 'created' };
const JOB_STATES = ['Pending', 'Queued', 'Running', 'Completed', 'Failed', 'Killed', 'Lost', 'Paused'].map((v) => ({ value: v, label: v }));
const AGENT_STATES = [['live', 'Live'], ['starting', 'Starting'], ['suspended', 'Suspended'], ['deleting', 'Deleting']].map(([value, label]) => ({ value, label }));
const CRON_STATES = [['enabled', 'Enabled'], ['suspended', 'Suspended']].map(([value, label]) => ({ value, label }));
const agentStatus = (a: Agent) => (a.serverStatus?.deleting ? 'deleting' : a.serverStatus?.suspended ? 'suspended' : a.serverStatus?.ready ? 'live' : 'starting');
const projectCtxCount = (p: Project) => (p.spec?.repos ?? p.repos ?? []).length + (p.spec?.contexts?.length ?? 0) + (p.spec?.skills?.length ?? 0);
const teamPolicy = (t: Team) => (!t.spec?.a2a ? 'Default' : t.spec.a2a.enabled === false ? 'Disabled' : 'Enabled');
const UsersIcon = () => <svg className="w-7 h-7 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"><path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" /><circle cx="9" cy="7" r="4" /><path d="M23 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75" /></svg>;
const FolderIcon = () => <svg className="w-7 h-7 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" /></svg>;
const ShieldIcon = () => <svg className="w-7 h-7 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true"><path strokeLinecap="round" strokeLinejoin="round" d="M12 3l7 3v5c0 4.5-3 8.5-7 10-4-1.5-7-5.5-7-10V6l7-3z" /></svg>;

const SESSION_ACTIONS = {
  start: { run: (ns: string, n: string) => api.startAgentSession(ns, n), done: 'started' },
  stop: { run: (ns: string, n: string) => api.stopAgentSession(ns, n), done: 'stopped' },
  restart: { run: (ns: string, n: string) => api.restartAgentSession(ns, n), done: 'restarted' },
  delete: { run: (ns: string, n: string) => api.deleteAgentSession(ns, n), done: 'deleted' },
};
const SESSION_QUESTIONS = {
  stop: { label: 'Stop', effect: 'The running turn is interrupted.' },
  restart: { label: 'Restart', effect: 'The running turn is interrupted.' },
  delete: { label: 'Delete', effect: 'The folder of the session is deleted; commits that were not pushed are lost.' },
};
const DOT: Record<string, string> = { Running: 'bg-emerald-500', Stopped: 'bg-amber-400', Failed: 'bg-red-500' };
const sessionUrl = (s: { namespace: string; agentName: string; name: string }) => `/agents/${s.namespace}/${s.agentName}?session=${encodeURIComponent(s.name)}`;

interface NsRow<T> { item: T; namespace: string }

const jobsKind: ResourceKindSpec<Job> = {
  id: 'jobs', label: 'Job', noun: 'job', title: 'Jobs', subtitle: 'Non-interactive runs on agents.',
  filterPlaceholder: 'Filter jobs by name', defaultSort: ['created', 'desc'], queryKey: 'jobs', serverSort: true,
  useList: ({ namespace, isAllNamespaces, filters, sort }) => {
    const [page, setPage] = useState(1);
    const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE);
    const [stateF] = useListParam('state');
    const [agentF] = useListParam('agent');
    const [cronF] = useListParam('cronjob');
    useEffect(() => setPage(1), [namespace, stateF.join(','), agentF.join(','), cronF.join(','), filters.name, filters.labelSelector, sort.key, sort.order]);
    const agentOpts = useFilterOptions('agents-for-filter', namespace, () => (isAllNamespaces ? api.listAllAgents({ limit: 100, sortOrder: 'asc' }) : api.listAgents(namespace, { limit: 100, sortOrder: 'asc' })).then((r) => r.agents.map((a) => a.name)));
    const cronOpts = useFilterOptions('cronjobs-for-filter', namespace, () => (isAllNamespaces ? api.listAllCronJobs({ limit: 100, sortOrder: 'asc' }) : api.listCronJobs(namespace, { limit: 100, sortOrder: 'asc' })).then((r) => r.cronJobs.map((c) => c.name)));
    const { data, isLoading, error, refetch } = useQuery({
      queryKey: ['jobs', namespace, page, pageSize, stateF.join(','), agentF.join(','), cronF.join(','), sort.key, sort.order, filters.name, filters.labelSelector],
      queryFn: () => {
        const labelSelector = addLabel(addLabel(filters.labelSelector || '', LABEL_AGENT, agentF), LABEL_CRONJOB, cronF) || undefined;
        const params = { limit: pageSize, offset: (page - 1) * pageSize, sortBy: JOB_SORT[sort.key], sortOrder: sort.order, name: filters.name || undefined, labelSelector, state: stateF.length ? stateF.join(',') : undefined };
        return isAllNamespaces ? api.listAllJobs(params) : api.listJobs(namespace, params);
      },
      refetchInterval: (q) => (q.state.data?.jobs?.some((t) => ['Running', 'Queued', 'Pending'].includes(t.phase)) ? 5000 : 30000),
    });
    return {
      rows: useMemo(() => data?.jobs ?? [], [data]), isLoading, error, onRetry: () => void refetch(),
      filtered: Boolean(filters.name || filters.labelSelector || stateF.length || agentF.length || cronF.length),
      selects: [{ param: 'state', label: 'State', options: JOB_STATES }, { param: 'agent', label: 'Agent', options: agentOpts }, { param: 'cronjob', label: 'Cron Job', options: cronOpts }],
      selectionView: [stateF, agentF, cronF], pagination: data?.pagination, page, pageSize,
      onPageChange: setPage, onPageSizeChange: (s) => { setPageSize(s); setPage(1); }, onSortChange: () => setPage(1),
    };
  },
  columns: (rows, all) => {
    const cols: ResourceColumn<Job>[] = [
      { key: 'name', label: 'Name', mobileRole: 'name', sortValue: (j) => displayNameText(j.name, j.displayName), render: (j) => <div className="flex items-center gap-2 min-w-0"><Link to={`/jobs/${j.namespace}/${j.name}`} className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate"><DisplayName name={j.name} displayName={j.displayName} /></Link></div> },
      ...nsCol(all, (j) => j.namespace, true),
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
      { key: 'project', label: 'Project', mobileLabel: 'Project', hideBelow: 'md', sortValue: (j) => j.project || '', render: (j) => projectCell(j.namespace, j.project, j.repository) },
      { key: 'worker', label: 'Engine', hideBelow: 'md', mobileRole: 'hidden', render: (j) => (j.worker?.engine ? <EngineLabel engine={j.worker.engine} className="text-xs font-mono text-stone-600" /> : none) },
      { key: 'labels', label: 'Labels', hideBelow: 'lg', mobileRole: 'hidden', render: (j) => <Labels labels={j.labels} maxDisplay={2} /> },
      { key: 'source', label: 'Agent', mobileLabel: 'Agent', sortValue: (j) => j.agentRef?.name || '', render: (j) => (j.agentRef ? monoLink(`/agents/${j.namespace}/${j.agentRef.name}`, j.agentRef.name) : none) },
      { key: 'duration', label: 'Duration', hideBelow: 'md', mobileLabel: 'Duration', render: (j) => <span className="text-stone-500 font-mono text-xs">{j.duration || '—'}</span> },
      {
        key: 'cost', label: 'Cost', hideBelow: 'lg', mobileRole: 'hidden', align: 'right', sortValue: (j) => j.session?.summary?.cost ?? 0,
        render: (j) => <span className="text-xs text-stone-500 font-mono">{j.session?.summary ? <span title={j.session.summary.tokenUsage ? `${formatTokens(j.session.summary.tokenUsage.input || 0)} in / ${formatTokens(j.session.summary.tokenUsage.output || 0)} out tokens` : ''}>{formatCost(j.session.summary.cost)}</span> : '—'}</span>,
      },
      ageCol((j) => j.createdAt, 'created', true),
    ];
    return rows.some((j) => Object.keys(j.labels ?? {}).length > 0) ? cols : cols.filter((c) => c.key !== 'labels');
  },
  getRowKey: (j) => `${j.namespace}/${j.name}`,
  getName: (j) => j.displayName || j.name,
  getSelectionName: (j) => displayNameText(j.name, j.displayName),
  selection: {
    actions: [
      { label: 'Stop', done: 'stopped', run: (j) => api.stopJob(j.namespace, j.name), warning: 'Running and waiting jobs will be stopped.' },
      { label: 'Delete', done: 'deleted', run: (j) => api.deleteJob(j.namespace, j.name), warning: 'This action cannot be undone.', danger: true },
    ],
    isComplete: (p, rows) => (p?.totalCount ?? 0) <= rows.length,
  },
  deleteOne: (j) => api.deleteJob(j.namespace, j.name),
  deleteMessage: (j) => <>Are you sure you want to delete job <DisplayName name={j.name} displayName={j.displayName} />? This action cannot be undone.</>,
  empty: { icon: <JobIcon />, title: 'No Jobs Found', description: 'Non-interactive runs of an agent.', filteredDescription: 'No job matches the filter.', link: { label: 'View Agents', to: '/agents' } },
  form: { renderCreate: ({ navigate }) => <JobForm onSuccess={(job) => navigate(`/jobs/${job.namespace}/${job.name}`)} onCancel={() => navigate('/jobs')} /> },
};

const agentsKind: ResourceKindSpec<Agent> = {
  id: 'agents', label: 'Agent', noun: 'agent', title: 'Agents', subtitle: 'Agents with their jobs and sessions.',
  filterPlaceholder: 'Filter agents by name', defaultSort: ['name', 'asc'], queryKey: 'agents',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [tplF] = useListParam('template');
    const [statusF] = useListParam('status');
    const tplOpts = useFilterOptions('templates-for-filter', namespace, () => (isAllNamespaces ? api.listAllAgentTemplates({ limit: 100, sortOrder: 'asc' }) : api.listAgentTemplates(namespace, { limit: 100, sortOrder: 'asc' })).then((r) => r.templates.map((t) => t.name)));
    const { data, isLoading, error, refetch } = useListAll<Agent>(
      ['agents', namespace, tplF.join(','), filters.name, filters.labelSelector],
      (offset) => {
        const params = { name: filters.name || undefined, labelSelector: addLabel(filters.labelSelector || '', LABEL_AGENT_TEMPLATE, tplF) || undefined, limit: LIST_PAGE_SIZE, offset, sortOrder: 'desc' as const };
        return (isAllNamespaces ? api.listAllAgents(params) : api.listAgents(namespace, params)).then((res) => ({ items: res.agents, total: res.total }));
      },
      { refetchInterval: (q) => (q.state.data?.some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready) ? 5000 : 15000) },
    );
    const rows = useMemo(() => (statusF.length ? (data || []).filter((a) => statusF.includes(agentStatus(a))) : data || []), [data, statusF]);
    return { rows, isLoading, error, onRetry: () => void refetch(), selects: [{ param: 'status', label: 'State', options: AGENT_STATES }, { param: 'template', label: 'Template', options: tplOpts }] };
  },
  columns: (_rows, all) => [
    nameLink((a) => `/agents/${a.namespace}/${a.name}`, (a) => a.name, (a) => a.name),
    ...nsCol(all, (a) => a.namespace),
    { key: 'engine', label: 'Engine', mobileLabel: 'Engine', sortValue: (a) => engineDisplayName(a.engine || 'opencode'), render: (a) => <span className="text-xs font-mono text-stone-700"><EngineLabel engine={a.engine || 'opencode'} /></span> },
    { key: 'hosts', label: 'Hosts', hideBelow: 'md', mobileLabel: 'Hosts', sortValue: (a) => formatHosts(a.hosts), render: (a) => <span className="text-xs text-stone-600">{formatHosts(a.hosts)}</span> },
    { key: 'jobs', label: 'Jobs', hideBelow: 'md', mobileLabel: 'Jobs', align: 'right', sortValue: (a) => (agentHostsJobs(a) ? (a.runningJobs ?? 0) : -1), render: (a) => (agentHostsJobs(a) ? <span className="text-xs font-mono text-stone-600 whitespace-nowrap">{a.runningJobs ?? '—'} / {a.maxConcurrentJobs ?? '∞'}</span> : none) },
    { key: 'sessions', label: 'Sessions', hideBelow: 'md', mobileLabel: 'Sessions', align: 'right', sortValue: (a) => (agentHostsSessions(a) ? (a.sessionsCount ?? 0) : -1), render: (a) => (agentHostsSessions(a) ? <span className="text-xs font-mono text-stone-600 whitespace-nowrap">{a.sessionsCount ?? '—'}</span> : none) },
    { key: 'state', label: 'State', mobileRole: 'state', sortValue: agentStatus, render: (a) => <AgentStatusBadge suspended={a.serverStatus?.suspended} ready={a.serverStatus?.ready} deleting={a.serverStatus?.deleting} /> },
    { key: 'team', label: 'Team', hideBelow: 'lg', mobileRole: 'hidden', sortValue: (a) => a.teamRef?.name || a.peerGroup || '', render: (a) => { const t = a.teamRef?.name || a.peerGroup; return t ? monoLink(`/teams/${a.namespace}/${t}`, t) : none; } },
    { key: 'projects', label: 'Projects', hideBelow: 'lg', mobileRole: 'hidden', sortValue: (a) => a.projects?.length ?? 0, render: (a) => { const n = (a.projects || []).map((p) => p.name); return n.length ? <span className="text-xs text-stone-600 truncate max-w-[160px] inline-block align-bottom" title={n.join(', ')}>{n.join(', ')}</span> : none; } },
    ageCol((a) => a.createdAt),
  ],
  getRowKey: (a) => `${a.namespace}/${a.name}`,
  getName: (a) => a.name,
  editPath: (a) => `/agents/${a.namespace}/${a.name}/edit`,
  toggleSuspend: { isSuspended: (a) => !!a.serverStatus?.suspended, suspend: (a) => api.suspendAgent(a.namespace, a.name), resume: (a) => api.resumeAgent(a.namespace, a.name) },
  deleteOne: (a) => api.deleteAgent(a.namespace, a.name),
  empty: { icon: <AgentIcon />, title: 'No Agents Found', description: 'Agents run jobs and host sessions.', link: { label: 'View Templates', to: '/templates' } },
  form: {
    renderCreate: ({ navigate, searchParams }) => <AgentForm mode="create" initialTemplate={searchParams.get('template') ?? ''} initialNamespace={searchParams.get('namespace') || undefined} breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: 'New Agent' }]} onSuccess={(a) => navigate(`/agents/${a.namespace}/${a.name}`)} onCancel={() => navigate('/agents')} />,
    renderEdit: (a, { navigate }) => <AgentForm mode="edit" initial={a} breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: a.name, to: `/agents/${a.namespace}/${a.name}` }, { label: 'Edit' }]} onSuccess={(s) => navigate(`/agents/${s.namespace}/${s.name}`)} onCancel={() => navigate(`/agents/${a.namespace}/${a.name}`)} />,
    edit: { fetchOne: (ns, name) => api.getAgent(ns!, name), loadingView: <div className="bg-white rounded-xl border border-stone-200 p-8 text-center text-sm text-stone-500">Loading agent...</div>, retryOnError: true },
  },
};

const teamsKind: ResourceKindSpec<NsRow<Team>> = {
  id: 'teams', label: 'Team', noun: 'team', title: 'Teams', subtitle: 'Groups of cooperating agents.',
  filterPlaceholder: 'Filter teams by name or namespace', defaultSort: ['name', 'asc'], queryKey: 'teams', editQueryKey: 'team',
  useList: ({ namespace, isAllNamespaces, filters }) => useNamespacedList('teams', namespace, isAllNamespaces, (n) => api.listTeams(n, { limit: 100 }), (r) => r.teams || [], (t, n) => `${t.namespace || n}/${t.group}`, (t, n, q) => t.group.toLowerCase().includes(q) || (t.displayName || '').toLowerCase().includes(q) || n.toLowerCase().includes(q), filters.name),
  columns: (_rows, all) => [
    nameLink((r) => `/teams/${r.namespace}/${r.item.group}`, (r) => <DisplayName name={r.item.group} displayName={r.item.displayName} />, (r) => r.item.displayName || r.item.group),
    ...nsCol(all, (r) => r.namespace),
    { key: 'state', label: 'State', mobileRole: 'state', sortValue: (r) => teamHealth(r.item).status, render: ({ item }) => { const h = teamHealth(item); return <StatusBadge phase={h.status} tone={h.tone} />; } },
    countCol('members', 'Members', (r) => r.item.members.length),
    { key: 'sessionHosts', label: 'Session Hosts', hideBelow: 'md', mobileLabel: 'Sessions', align: 'right', sortValue: (r) => r.item.members.filter((m) => m.hosts?.includes('sessions')).length, render: ({ item }) => <span className="text-xs font-mono text-stone-600">{item.members.filter((m) => m.hosts?.includes('sessions')).length}</span> },
    { key: 'policy', label: 'Policy', hideBelow: 'lg', mobileRole: 'hidden', sortValue: (r) => teamPolicy(r.item), render: ({ item }) => <span className="text-xs text-stone-600">{teamPolicy(item)}</span> },
    ageCol((r) => r.item.createdAt),
  ],
  getRowKey: (r) => `${r.namespace}/${r.item.group}`,
  getName: (r) => r.item.group,
  selection: { actions: [{ label: 'Delete', done: 'deleted', run: (r) => api.deleteTeam(r.namespace, r.item.group), warning: 'This action cannot be undone.', danger: true }] },
  editPath: (r) => `/teams/${r.namespace}/${r.item.group}/edit`,
  deleteOne: (r) => api.deleteTeam(r.namespace, r.item.group),
  empty: { icon: <UsersIcon />, title: 'No Teams', description: 'Groups of cooperating agents.' },
  form: {
    renderCreate: ({ navigate, searchParams }) => <TeamForm mode="create" namespace={searchParams.get('namespace') || undefined} onSuccess={(n, ns) => navigate(`/teams/${ns}/${n}`)} onCancel={() => navigate('/teams')} />,
    renderEdit: (r, { navigate, namespace, name }) => <TeamForm mode="edit" initial={r.item} namespace={namespace} onSuccess={(tn, ns) => navigate(`/teams/${ns}/${tn}`)} onCancel={() => navigate(`/teams/${namespace}/${name}`)} />,
    edit: { paramName: 'group', fetchOne: async (ns, g) => ({ item: await api.getTeam(ns!, g), namespace: ns! }) },
  },
};

const sessionsKind: ResourceKindSpec<AgentSession> = {
  id: 'sessions', label: 'Session', noun: 'session', title: 'Sessions', subtitle: 'Interactive terminals on agents.',
  filterPlaceholder: 'Filter sessions by name', hideFilterLabels: true, defaultSort: ['created', 'desc'], queryKey: 'agent-sessions', editQueryKey: 'agentsession',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [stateF] = useListParam('state');
    const [agentF] = useListParam('agent');
    const { data, isLoading, error, refetch } = useListAll<AgentSession>(
      ['agent-sessions', isAllNamespaces ? 'all' : namespace],
      (offset) => (isAllNamespaces ? api.listAllAgentSessions({ limit: LIST_PAGE_SIZE, offset }) : api.listAgentSessions(namespace, { limit: LIST_PAGE_SIZE, offset })).then((res) => ({ items: res.sessions, total: res.total })),
      { refetchInterval: 5000 },
    );
    const sessions = data ?? [];
    const search = filters.name.toLowerCase();
    const rows = sessions.filter((s) => (!search || s.name.toLowerCase().includes(search) || (s.displayName ?? '').toLowerCase().includes(search)) && (!stateF.length || stateF.includes(s.phase || 'Pending')) && (!agentF.length || agentF.includes(s.agentName)));
    return {
      rows, isLoading, error, filtered: sessions.length > 0, selectionView: [stateF, agentF], onRetry: () => void refetch(),
      selects: [
        { param: 'state', label: 'State', options: [...new Set(sessions.map((s) => s.phase || 'Pending'))].sort().map((v) => ({ value: v, label: v })) },
        { param: 'agent', label: 'Agent', options: [...new Set(sessions.map((s) => s.agentName))].sort().map((v) => ({ value: v, label: v })) },
      ],
    };
  },
  columns: (_rows, all) => [
    {
      key: 'name', label: 'Name', mobileRole: 'name', sortValue: (s) => s.displayName || s.name,
      render: (s) => (
        <span className="inline-flex min-w-0 max-w-full items-center gap-2">
          <span role="img" aria-label={s.phase || 'Pending'} title={s.phase || 'Pending'} className={`inline-block h-2 w-2 shrink-0 rounded-full ${DOT[s.phase || 'Pending'] ?? 'bg-stone-400'}`} />
          <Link to={sessionUrl(s)} className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate"><DisplayName name={s.name} displayName={s.displayName} /></Link>
          {s.lastHealthResult === 'not-logged-in' && <span className="inline-flex shrink-0 items-center rounded bg-amber-100 px-1.5 py-0.5 text-[11px] font-medium text-amber-800" title="Sign in on the Auth tab of the Agent">Signed out</span>}
        </span>
      ),
    },
    ...nsCol(all, (s) => s.namespace, true),
    { key: 'project', label: 'Project', mobileLabel: 'Project', hideBelow: 'md', sortValue: (s) => s.project || '', render: (s) => (s.project ? monoLink(`/projects/${s.namespace}/${s.project}`, s.project) : none) },
    { key: 'engine', label: 'Engine', hideBelow: 'md', mobileRole: 'hidden', sortValue: (s) => s.engine || '', render: (s) => (s.engine ? <EngineLabel engine={s.engine} className="text-xs font-mono text-stone-600" /> : none) },
    { key: 'agent', label: 'Agent', mobileLabel: 'Agent', sortValue: (s) => s.agentName, render: (s) => monoLink(`/agents/${s.namespace}/${s.agentName}`, s.agentName) },
    ageCol((s) => s.createdAt, 'created'),
  ],
  getRowKey: (s) => `${s.namespace}/${s.name}`,
  getName: (s) => s.displayName || s.name,
  selection: {
    actions: [
      { label: 'Start', done: 'started', run: (s) => SESSION_ACTIONS.start.run(s.namespace, s.name) },
      { label: 'Stop', done: 'stopped', run: (s) => SESSION_ACTIONS.stop.run(s.namespace, s.name), warning: 'Running turns are interrupted.' },
      { label: 'Restart', done: 'restarted', run: (s) => SESSION_ACTIONS.restart.run(s.namespace, s.name), warning: 'Running turns are interrupted.' },
      { label: 'Delete', done: 'deleted', run: (s) => SESSION_ACTIONS.delete.run(s.namespace, s.name), warning: 'The folders of the sessions are deleted; commits that were not pushed are lost.', danger: true },
    ],
  },
  deleteOne: (s) => api.deleteAgentSession(s.namespace, s.name),
  useExtraRowActions: () => {
    const { addToast } = useToast();
    const qc = useQueryClient();
    const [q, setQ] = useState<{ kind: 'stop' | 'restart' | 'delete'; session: AgentSession } | null>(null);
    const isPending = usePendingRows(['session-action'], ({ session }: { session: AgentSession }) => `${session.namespace}/${session.name}`);
    const m = useMutation({
      mutationKey: ['session-action'],
      mutationFn: ({ kind, session }: { kind: keyof typeof SESSION_ACTIONS; session: AgentSession }) => SESSION_ACTIONS[kind].run(session.namespace, session.name),
      onSuccess: (res, { kind, session }) => {
        const restarting = kind === 'restart' && (res as AgentSession | undefined)?.phase === 'Restarting';
        addToast(restarting ? `Session "${session.name}" restart started` : `Session "${session.name}" ${SESSION_ACTIONS[kind].done}`, restarting ? 'info' : 'success');
        void qc.invalidateQueries({ queryKey: ['agent-sessions'] });
      },
      onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
      onSettled: (_r, _e, { session }) => setQ((open) => (open?.session.name === session.name && open.session.namespace === session.namespace ? null : open)),
    });
    return {
      isPending,
      trigger: (kind, row) => { const s = row as AgentSession; if (kind === 'start') m.mutate({ kind: 'start', session: s }); else setQ({ kind: kind as 'stop' | 'restart' | 'delete', session: s }); },
      dialog: <ConfirmDialog open={q !== null} title={q ? `${SESSION_QUESTIONS[q.kind].label} Session` : ''} message={q && <>{SESSION_QUESTIONS[q.kind].label} session <DisplayName name={q.session.name} displayName={q.session.displayName} />? {SESSION_QUESTIONS[q.kind].effect}</>} confirmLabel={q ? SESSION_QUESTIONS[q.kind].label : undefined} variant={q?.kind === 'delete' ? 'danger' : 'warning'} busy={m.isPending} onConfirm={() => q && m.mutate(q)} onCancel={() => setQ(null)} />,
    };
  },
  renderRowActions: (s, extra) => {
    const btn = (kind: keyof typeof SESSION_ACTIONS, label: string, icon: React.ReactNode) => <RowActionButton title={`${label} ${s.name}`} onClick={() => extra.trigger(kind, s)} disabled={extra.isPending(`${s.namespace}/${s.name}`)}>{icon}</RowActionButton>;
    return (
      <>
        {s.phase === 'Running' ? btn('stop', 'Stop', <StopIcon />) : btn('start', 'Start', <PlayIcon />)}
        {btn('restart', 'Restart', <RestartIcon />)}
        <RowActionLink to={`/sessions/${s.namespace}/${s.name}/edit`} title={`Edit ${s.name}`}><EditActionIcon /></RowActionLink>
        <RowActionButton variant="danger" title={`Delete ${s.name}`} onClick={() => extra.trigger('delete', s)}><DeleteActionIcon /></RowActionButton>
      </>
    );
  },
  empty: { icon: <SessionIcon />, title: 'No Sessions Found', description: 'Interactive terminals on agents.', filteredDescription: 'No session matches the filter.', link: { label: 'View Agents', to: '/agents' } },
  form: {
    renderCreate: ({ navigate }) => <SessionForm mode="create" breadcrumbs={[{ label: 'Sessions', to: '/sessions' }, { label: 'New Session' }]} onSuccess={(s) => navigate(sessionUrl(s))} onCancel={() => navigate('/sessions')} />,
    renderEdit: (s, { navigate }) => <SessionForm mode="edit" initial={s} namespace={s.namespace} breadcrumbs={[{ label: 'Sessions', to: '/sessions' }, { label: s.displayName || s.name }, { label: 'Edit' }]} onSuccess={() => navigate(sessionUrl(s))} onCancel={() => navigate(sessionUrl(s))} />,
    edit: { fetchOne: (ns, name) => api.getAgentSession(ns!, name) },
  },
};

const rolesKind: ResourceKindSpec<RoleItem> = {
  id: 'roles', label: 'Role', noun: 'role', title: 'Roles', subtitle: 'Kubernetes roles for sessions, jobs and cron jobs.', ariaLabel: 'Roles and Cluster Roles',
  filterPlaceholder: 'Filter by role name', hideFilterLabels: true, defaultSort: ['name', 'asc'], queryKey: 'roles', invalidateKeys: ['roles', 'clusterroles'],
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [scopeF] = useListParam('scope');
    const q = useQuery({ queryKey: ['roles', isAllNamespaces ? 'all' : namespace], queryFn: () => api.listAllRoles(isAllNamespaces ? undefined : namespace) });
    const forbidden = Boolean(q.error) && isForbiddenError(q.error);
    const rows = useMemo(() => {
      const n = filters.name.trim().toLowerCase();
      return (q.data?.items ?? []).filter((it) => (!n || it.name.toLowerCase().includes(n)) && (!scopeF.length || scopeF.includes(it.scope)));
    }, [q.data, filters.name, scopeF.join(',')]);
    return { rows, isLoading: q.isLoading, error: q.error && !forbidden ? q.error : null, forbidden, onRetry: () => void q.refetch(), selects: [{ param: 'scope', label: 'Scope', options: [{ value: 'namespace', label: 'Namespace' }, { value: 'cluster', label: 'Cluster' }] }] };
  },
  columns: () => [
    { key: 'name', label: 'Name', sortValue: (it) => it.name, mobileRole: 'name', render: (it) => <div className="min-w-0 flex items-center gap-2"><Link to={roleDetailPath(it)} className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate block">{it.name}</Link>{it.system && <span className="text-xs text-amber-700 shrink-0" title="System role, read only">System</span>}</div> },
    { key: 'scope', label: 'Scope', sortValue: (it) => (it.scope === 'cluster' ? 'Cluster' : it.namespace), mobileRole: 'meta', mobileLabel: 'Scope', render: (it) => (it.scope === 'cluster' ? 'Cluster' : it.namespace) },
    { key: 'rules', label: 'Rules', sortValue: (it) => it.rules?.length ?? 0, align: 'right', mobileRole: 'meta', mobileLabel: 'Rules', render: (it) => <span className="tabular-nums">{it.rules?.length ?? 0}</span> },
    { key: 'available', label: 'Available for Access', sortValue: (it) => (it.availableForAccess == null ? null : Number(it.availableForAccess)), mobileRole: 'meta', mobileLabel: 'Available', render: (it) => <span className={it.availableForAccess === null ? 'text-stone-400' : it.availableForAccess ? 'text-emerald-700' : 'text-stone-500'} title={it.availableError || undefined}>{it.availableForAccess === null ? '—' : it.availableForAccess ? 'Yes' : 'No'}</span> },
    { key: 'usedBy', label: 'Used By', sortValue: (it) => it.usedBy?.length ?? 0, align: 'right', mobileRole: 'hidden', render: (it) => { const txt = (it.usedBy ?? []).map((u) => `${u.kind.toLowerCase()}/${u.name} (${u.namespace})`).join(', '); return <div className="flex items-center justify-end gap-1" title={it.usedByIncomplete ? 'The list of references is incomplete.' : undefined}><span className="tabular-nums text-stone-600">{it.usedBy?.length ?? 0}{it.usedByIncomplete ? '+' : ''}</span>{!!it.usedBy?.length && <span className="hidden xl:inline text-xs text-stone-400 truncate max-w-[180px]" title={txt}>{txt}</span>}</div>; } },
    { key: 'age', label: 'Age', sortValue: (it) => (it.creationTimestamp ? new Date(it.creationTimestamp).getTime() : null), mobileRole: 'meta', mobileLabel: 'Age', render: (it) => <TimeAgo age date={it.creationTimestamp} /> },
  ],
  getRowKey: (it) => `${it.kind}:${it.namespace ?? ''}:${it.name}`,
  getName: (it) => it.name,
  editPath: roleEditPath, editTitle: 'Edit role', hideEdit: (it) => Boolean(it.system),
  deleteOne: (it) => (it.scope === 'cluster' ? api.deleteClusterRole(it.name) : api.deleteRole(it.namespace!, it.name)),
  deleteActionTitle: 'Delete role', deleteDisabled: (it) => Boolean(it.system), deleteMessage: describeRoleDeletion, deleteErrorPrefix: 'Could not delete role: ',
  empty: {
    icon: <ShieldIcon />, title: 'No Roles', forbidden: 'You do not have permission to view roles.',
    description: `Only Roles and ClusterRoles labelled ${KUBEADP_ROLE_LABEL_SELECTOR} are shown here. The label does not grant access.`,
    children: <pre className="mt-4 text-left text-xs font-mono bg-stone-100 text-stone-700 rounded-lg p-3 overflow-x-auto max-w-xl mx-auto">{`kubectl label role <name> -n <namespace> ${KUBEADP_ROLE_LABEL_SELECTOR}\nkubectl label clusterrole <name> ${KUBEADP_ROLE_LABEL_SELECTOR}`}</pre>,
  },
  form: {
    renderCreate: ({ navigate, searchParams }) => <RoleForm mode="create" namespace={searchParams.get('namespace') || undefined} onSuccess={(it) => navigate(roleDetailPath(it))} onCancel={() => navigate('/roles')} />,
    renderEdit: (d, { navigate, namespace, name, isCluster, onConflict }) => { const back = isCluster ? `/roles/cluster/${name}` : `/roles/${namespace}/${name}`; return <RoleForm mode="edit" initial={d} key={d.resourceVersion} onConflict={onConflict} onSuccess={() => navigate(back)} onCancel={() => navigate(back)} />; },
    edit: {
      isCluster: true, stickyConflict: true,
      queryKey: (ns, name, isCluster) => ['role-edit', isCluster ? 'cluster' : ns, name],
      fetchOne: (ns, name, isCluster, gNs) => (isCluster ? api.getClusterRole(name, gNs) : api.getRole(ns!, name)),
      notFoundDetail: () => 'This role no longer exists.',
      errorBackTo: (ns, name, isCluster) => (isCluster ? `/roles/cluster/${name}` : `/roles/${ns}/${name}`),
      errorBackLabel: 'Role', errorBreadcrumbs: () => [{ label: 'Roles', to: '/roles' }],
      loadingView: <div className="rounded-xl border border-stone-200 bg-white"><DetailSkeleton /></div>,
    },
  },
};

const projectsKind: ResourceKindSpec<NsRow<Project>> = {
  id: 'projects', label: 'Project', noun: 'project', title: 'Projects', subtitle: 'Contexts, skills, credentials and memory shared by agents.',
  filterPlaceholder: 'Filter projects by name or description', defaultSort: ['name', 'asc'], queryKey: 'projects', editQueryKey: 'project',
  useList: ({ namespace, isAllNamespaces, filters }) => useNamespacedList('projects', namespace, isAllNamespaces, (n) => api.listProjects(n), (r) => r.projects || [], (p, n) => `${p.namespace || n}/${p.name}`, (p, n, q) => p.name.toLowerCase().includes(q) || (p.displayName || '').toLowerCase().includes(q) || (p.description || '').toLowerCase().includes(q) || n.toLowerCase().includes(q), filters.name),
  columns: (_rows, all) => [
    nameLink((r) => `/projects/${r.namespace}/${r.item.name}`, (r) => <DisplayName name={r.item.name} displayName={r.item.displayName} />, (r) => r.item.displayName || r.item.name),
    ...nsCol(all, (r) => r.namespace),
    { key: 'state', label: 'State', mobileRole: 'state', sortValue: (r) => (r.item.valid ? 'Valid' : 'Pending'), render: ({ item }) => <StatusBadge phase={item.valid ? 'Valid' : 'Pending'} tone={item.valid ? 'ok' : 'warn'} /> },
    countCol('contexts', 'Contexts', (r) => projectCtxCount(r.item)),
    countCol('agents', 'Agents', (r) => r.item.agents?.length ?? 0),
    ageCol((r) => r.item.createdAt),
  ],
  getRowKey: (r) => `${r.namespace}/${r.item.name}`,
  getName: (r) => r.item.name,
  selection: { actions: [{ label: 'Delete', done: 'deleted', run: (r) => api.deleteProject(r.namespace, r.item.name), warning: 'This action cannot be undone.', danger: true }] },
  editPath: (r) => `/projects/${r.namespace}/${r.item.name}/edit`,
  deleteOne: (r) => api.deleteProject(r.namespace, r.item.name),
  empty: { icon: <FolderIcon />, title: 'No Projects', description: 'Contexts, skills, credentials and memory shared by agents.' },
  form: {
    renderCreate: ({ navigate, searchParams }) => <ProjectForm mode="create" namespace={searchParams.get('namespace') || undefined} onSuccess={(p, ns) => navigate(`/projects/${ns}/${p.name}`)} onCancel={() => navigate('/projects')} />,
    renderEdit: (r, { navigate }) => <ProjectForm mode="edit" initial={r.item} onSuccess={(u, ns) => navigate(`/projects/${ns}/${u.name}`)} onCancel={() => navigate(`/projects/${r.item.namespace}/${r.item.name}`)} />,
    edit: { fetchOne: async (ns, n) => ({ item: await api.getProject(ns!, n), namespace: ns! }) },
  },
};

const cronjobsKind: ResourceKindSpec<CronJob> = {
  id: 'cronjobs', label: 'Cron Job', noun: 'cron job', title: 'Cron Jobs', subtitle: 'Recurring jobs on a schedule.',
  filterPlaceholder: 'Filter cron jobs by name', defaultSort: ['age', 'desc'], queryKey: 'cronjobs', editQueryKey: 'cronjob',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [statusF] = useListParam('status');
    const { data, isLoading, error, refetch } = useListAll<CronJob>(
      ['cronjobs', namespace, filters.name, filters.labelSelector],
      (offset) => {
        const params = { name: filters.name || undefined, labelSelector: filters.labelSelector || undefined, limit: LIST_PAGE_SIZE, offset, sortOrder: 'desc' as const };
        return (isAllNamespaces ? api.listAllCronJobs(params) : api.listCronJobs(namespace, params)).then((r) => ({ items: r.cronJobs, total: r.total }));
      },
      { refetchInterval: 30000 },
    );
    const rows = useMemo(() => (data ?? []).filter((ct) => !statusF.length || statusF.includes(ct.suspend ? 'suspended' : 'enabled')), [data, statusF.join(',')]);
    return { rows, isLoading, error, onRetry: () => void refetch(), selects: [{ param: 'status', label: 'State', options: CRON_STATES }] };
  },
  columns: (_rows, all) => [
    nameLink((ct) => `/cronjobs/${ct.namespace}/${ct.name}`, (ct) => ct.name, (ct) => ct.name),
    ...nsCol(all, (ct) => ct.namespace),
    { key: 'schedule', label: 'Schedule', mobileLabel: 'Schedule', sortValue: (ct) => ct.schedule, render: (ct) => <span className="text-xs font-mono text-stone-600">{ct.schedule}</span> },
    { key: 'source', label: 'Agent', mobileLabel: 'Agent', sortValue: (ct) => ct.jobTemplate.agentRef?.name || '', render: (ct) => (ct.jobTemplate.agentRef ? monoLink(`/agents/${ct.namespace}/${ct.jobTemplate.agentRef.name}`, ct.jobTemplate.agentRef.name) : none) },
    { key: 'project', label: 'Project', mobileLabel: 'Project', hideBelow: 'md', sortValue: (ct) => ct.jobTemplate.project || '', render: (ct) => projectCell(ct.namespace, ct.jobTemplate.project, ct.jobTemplate.repository, true) },
    { key: 'state', label: 'State', mobileRole: 'state', sortValue: (ct) => (ct.suspend ? 'Suspended' : 'Enabled'), render: (ct) => <StatusBadge phase={ct.suspend ? 'Suspended' : 'Enabled'} tone={ct.suspend ? 'neutral' : 'ok'} /> },
    { key: 'lastRun', label: 'Last Run', hideBelow: 'lg', mobileRole: 'hidden', sortValue: (ct) => (ct.lastScheduleTime ? new Date(ct.lastScheduleTime).getTime() : 0), render: (ct) => <span className="text-xs text-stone-500">{ct.lastScheduleTime ? <TimeAgo date={ct.lastScheduleTime} /> : '—'}</span> },
    { key: 'nextRun', label: 'Next Run', hideBelow: 'lg', mobileRole: 'hidden', sortValue: (ct) => (ct.nextScheduleTime ? new Date(ct.nextScheduleTime).getTime() : 0), render: (ct) => <span className="text-xs text-stone-500">{ct.nextScheduleTime ? <TimeAgo date={ct.nextScheduleTime} /> : '—'}</span> },
    ageCol((ct) => ct.createdAt, 'age', true),
  ],
  getRowKey: (ct) => `${ct.namespace}/${ct.name}`,
  getName: (ct) => ct.name,
  editPath: (ct) => `/cronjobs/${ct.namespace}/${ct.name}/edit`,
  toggleSuspend: { isSuspended: (ct) => ct.suspend, suspend: (ct) => api.suspendCronJob(ct.namespace, ct.name), resume: (ct) => api.resumeCronJob(ct.namespace, ct.name) },
  deleteOne: (ct) => api.deleteCronJob(ct.namespace, ct.name),
  deleteMessage: (ct) => `Are you sure you want to delete cron job "${ct.name}"? Its jobs are deleted as well. This action cannot be undone.`,
  empty: { icon: <CronIcon />, title: 'No Cron Jobs Found', description: 'Recurring jobs on a schedule.' },
  form: {
    renderCreate: ({ navigate }) => <CronJobForm mode="create" onSuccess={(cj) => navigate(`/cronjobs/${cj.namespace}/${cj.name}`)} onCancel={() => navigate('/cronjobs')} />,
    renderEdit: (cj, { navigate }) => <CronJobForm mode="edit" initial={cj} onSuccess={(u) => navigate(`/cronjobs/${u.namespace}/${u.name}`)} onCancel={() => navigate(`/cronjobs/${cj.namespace}/${cj.name}`)} />,
    edit: { fetchOne: (ns, n) => api.getCronJob(ns!, n) },
  },
};

const templatesKind: ResourceKindSpec<AgentTemplate> = {
  id: 'templates', label: 'Template', noun: 'template', title: 'Templates', subtitle: 'Reusable base configurations for agents.',
  filterPlaceholder: 'Filter templates by name', defaultSort: ['name', 'asc'], queryKey: 'agent-templates', editQueryKey: 'agent-template',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const { data, isLoading, error, refetch } = useListAll<AgentTemplate>(
      ['agent-templates', namespace, filters.name, filters.labelSelector],
      (offset) => {
        const params = { name: filters.name || undefined, labelSelector: filters.labelSelector || undefined, limit: LIST_PAGE_SIZE, offset, sortOrder: 'desc' as const };
        return (isAllNamespaces ? api.listAllAgentTemplates(params) : api.listAgentTemplates(namespace, params)).then((r) => ({ items: r.templates, total: r.total }));
      },
    );
    return { rows: data || [], isLoading, error, onRetry: () => void refetch() };
  },
  columns: (_rows, all) => [
    nameLink((t) => `/templates/${t.namespace}/${t.name}`, (t) => t.name, (t) => t.name),
    ...nsCol(all, (t) => t.namespace),
    { key: 'engine', label: 'Engine', mobileLabel: 'Engine', sortValue: (t) => (t.engine ? engineDisplayName(t.engine) : ''), render: (t) => <span className="text-xs font-mono text-stone-700">{t.engine ? <EngineLabel engine={t.engine} /> : '—'}</span> },
    { key: 'scope', label: 'Used By', mobileLabel: 'Used By', sortValue: templateScope, render: (t) => <span className="text-xs text-stone-700">{templateScope(t)}</span> },
    countCol('agents', 'Agents', (t) => t.agentCount ?? 0),
    ageCol((t) => t.createdAt),
  ],
  getRowKey: (t) => `${t.namespace}/${t.name}`,
  getName: (t) => t.name,
  editPath: (t) => `/templates/${t.namespace}/${t.name}/edit`,
  deleteOne: (t) => api.deleteAgentTemplate(t.namespace, t.name),
  empty: { icon: <TemplateIcon />, title: 'No Templates Found', description: 'Reusable base configurations for agents.' },
  form: {
    renderCreate: ({ navigate }) => <AgentTemplateForm mode="create" onSuccess={(t) => navigate(`/templates/${t.namespace}/${t.name}`)} onCancel={() => navigate('/templates')} />,
    renderEdit: (t, { navigate }) => <AgentTemplateForm mode="edit" initial={t} onSuccess={(u) => navigate(`/templates/${u.namespace}/${u.name}`)} onCancel={() => navigate(`/templates/${t.namespace}/${t.name}`)} />,
    edit: { notFoundNoun: 'agent template', fetchOne: (ns, n) => api.getAgentTemplate(ns!, n) },
  },
};

export const RESOURCE_KINDS = {
  jobs: jobsKind, agents: agentsKind, teams: teamsKind, sessions: sessionsKind, roles: rolesKind, projects: projectsKind, cronjobs: cronjobsKind, templates: templatesKind,
} as Record<ResourceKindId, ResourceKindSpec<unknown>>;
