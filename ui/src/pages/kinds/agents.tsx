// Copyright Contributors to the kubeadp project

import { useMemo } from 'react';
import api, {
  agentHostsJobs,
  agentHostsSessions,
  engineDisplayName,
  formatHosts,
  type Agent,
} from '../../api/client';
import AgentForm from '../../components/AgentForm';
import AgentStatusBadge from '../../components/AgentStatusBadge';
import { AgentIcon } from '../../components/EmptyState';
import { EngineLabel } from '../../components/EngineLabel';
import { useListParam } from '../../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../../hooks/useListAll';
import { LABEL_AGENT_TEMPLATE } from '../../utils/labels';
import { addLabel, ageCol, monoLink, nameLink, none, nsCol, useFilterOptions } from './columns';
import type { ResourceKindSpec } from './types';

const STATUS_OPTIONS = [
  { value: 'live', label: 'Live' },
  { value: 'starting', label: 'Starting' },
  { value: 'suspended', label: 'Suspended' },
  { value: 'deleting', label: 'Deleting' },
];

function getAgentStatus(agent: Agent): string {
  if (agent.serverStatus?.deleting) return 'deleting';
  if (agent.serverStatus?.suspended) return 'suspended';
  if (agent.serverStatus?.ready) return 'live';
  return 'starting';
}

export const agentsKind: ResourceKindSpec<Agent> = {
  id: 'agents',
  label: 'Agent',
  noun: 'agent',
  title: 'Agents',
  subtitle: 'Agents with their jobs and sessions.',
  filterPlaceholder: 'Filter agents by name',
  defaultSort: ['name', 'asc'],
  queryKey: 'agents',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [templateFilter] = useListParam('template');
    const [statusFilter] = useListParam('status');
    const templateOptions = useFilterOptions('templates-for-filter', namespace, () =>
      (isAllNamespaces
        ? api.listAllAgentTemplates({ limit: 100, sortOrder: 'asc' })
        : api.listAgentTemplates(namespace, { limit: 100, sortOrder: 'asc' })
      ).then((r) => r.templates.map((t) => t.name)),
    );
    const { data, isLoading, error, refetch } = useListAll<Agent>(
      ['agents', namespace, templateFilter.join(','), filters.name, filters.labelSelector],
      (offset) => {
        const params = {
          name: filters.name || undefined,
          labelSelector:
            addLabel(filters.labelSelector || '', LABEL_AGENT_TEMPLATE, templateFilter) ||
            undefined,
          limit: LIST_PAGE_SIZE,
          offset,
          sortOrder: 'desc' as const,
        };
        return (isAllNamespaces ? api.listAllAgents(params) : api.listAgents(namespace, params)).then(
          (res) => ({ items: res.agents, total: res.total }),
        );
      },
      {
        refetchInterval: (q) =>
          q.state.data?.some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready)
            ? 5000
            : 15000,
      },
    );
    const rows = useMemo(
      () =>
        statusFilter.length === 0
          ? data || []
          : (data || []).filter((a) => statusFilter.includes(getAgentStatus(a))),
      [data, statusFilter],
    );
    return {
      rows,
      isLoading,
      error,
      onRetry: () => void refetch(),
      selects: [
        { param: 'status', label: 'State', options: STATUS_OPTIONS },
        { param: 'template', label: 'Template', options: templateOptions },
      ],
    };
  },
  columns: (_rows, isAllNamespaces) => [
    nameLink((a) => `/agents/${a.namespace}/${a.name}`, (a) => a.name, (a) => a.name),
    ...nsCol<Agent>(isAllNamespaces, (a) => a.namespace),
    {
      key: 'engine',
      label: 'Engine',
      mobileLabel: 'Engine',
      sortValue: (a) => engineDisplayName(a.engine || 'opencode'),
      render: (a) => (
        <span className="text-xs font-mono text-stone-700">
          <EngineLabel engine={a.engine || 'opencode'} />
        </span>
      ),
    },
    {
      key: 'hosts',
      label: 'Hosts',
      hideBelow: 'md',
      mobileLabel: 'Hosts',
      sortValue: (a) => formatHosts(a.hosts),
      render: (a) => <span className="text-xs text-stone-600">{formatHosts(a.hosts)}</span>,
    },
    {
      key: 'jobs',
      label: 'Jobs',
      hideBelow: 'md',
      mobileLabel: 'Jobs',
      align: 'right',
      sortValue: (a) => (agentHostsJobs(a) ? (a.runningJobs ?? 0) : -1),
      render: (a) =>
        agentHostsJobs(a) ? (
          <span className="text-xs font-mono text-stone-600 whitespace-nowrap">
            {a.runningJobs ?? '—'} / {a.maxConcurrentJobs ?? '∞'}
          </span>
        ) : (
          none
        ),
    },
    {
      key: 'sessions',
      label: 'Sessions',
      hideBelow: 'md',
      mobileLabel: 'Sessions',
      align: 'right',
      sortValue: (a) => (agentHostsSessions(a) ? (a.sessionsCount ?? 0) : -1),
      render: (a) =>
        agentHostsSessions(a) ? (
          <span className="text-xs font-mono text-stone-600 whitespace-nowrap">
            {a.sessionsCount ?? '—'}
          </span>
        ) : (
          none
        ),
    },
    {
      key: 'state',
      label: 'State',
      mobileRole: 'state',
      sortValue: getAgentStatus,
      render: (a) => (
        <AgentStatusBadge
          suspended={a.serverStatus?.suspended}
          ready={a.serverStatus?.ready}
          deleting={a.serverStatus?.deleting}
        />
      ),
    },
    {
      key: 'team',
      label: 'Team',
      hideBelow: 'lg',
      mobileRole: 'hidden',
      sortValue: (a) => a.teamRef?.name || a.peerGroup || '',
      render: (a) => {
        const team = a.teamRef?.name || a.peerGroup;
        return team ? monoLink(`/teams/${a.namespace}/${team}`, team) : none;
      },
    },
    {
      key: 'projects',
      label: 'Projects',
      hideBelow: 'lg',
      mobileRole: 'hidden',
      sortValue: (a) => a.projects?.length ?? 0,
      render: (a) => {
        const names = (a.projects || []).map((p) => p.name);
        if (names.length === 0) return none;
        return (
          <span
            className="text-xs text-stone-600 truncate max-w-[160px] inline-block align-bottom"
            title={names.join(', ')}
          >
            {names.join(', ')}
          </span>
        );
      },
    },
    ageCol((a) => a.createdAt),
  ],
  getRowKey: (a) => `${a.namespace}/${a.name}`,
  getName: (a) => a.name,
  editPath: (a) => `/agents/${a.namespace}/${a.name}/edit`,
  toggleSuspend: {
    isSuspended: (a) => !!a.serverStatus?.suspended,
    suspend: (a) => api.suspendAgent(a.namespace, a.name),
    resume: (a) => api.resumeAgent(a.namespace, a.name),
  },
  deleteOne: (a) => api.deleteAgent(a.namespace, a.name),
  empty: {
    icon: <AgentIcon />,
    title: 'No Agents Found',
    description: 'Agents run jobs and host sessions.',
    link: { label: 'View Templates', to: '/templates' },
  },
  form: {
    renderCreate: ({ navigate, searchParams }) => (
      <AgentForm
        mode="create"
        initialTemplate={searchParams.get('template') ?? ''}
        initialNamespace={searchParams.get('namespace') || undefined}
        breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: 'New Agent' }]}
        onSuccess={(a) => navigate(`/agents/${a.namespace}/${a.name}`)}
        onCancel={() => navigate('/agents')}
      />
    ),
    renderEdit: (a, { navigate }) => (
      <AgentForm
        mode="edit"
        initial={a}
        breadcrumbs={[
          { label: 'Agents', to: '/agents' },
          { label: a.name, to: `/agents/${a.namespace}/${a.name}` },
          { label: 'Edit' },
        ]}
        onSuccess={(saved) => navigate(`/agents/${saved.namespace}/${saved.name}`)}
        onCancel={() => navigate(`/agents/${a.namespace}/${a.name}`)}
      />
    ),
    edit: {
      fetchOne: (ns, name) => api.getAgent(ns!, name),
      loadingView: (
        <div className="bg-white rounded-xl border border-stone-200 p-8 text-center text-sm text-stone-500">
          Loading agent...
        </div>
      ),
      retryOnError: true,
    },
  },
};
