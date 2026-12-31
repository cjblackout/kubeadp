// Copyright Contributors to the kubeadp project

import api, { agentHostsJobs, agentHostsSessions, engineDisplayName, formatHosts, type Agent } from '../../api/client';
import { PauseIcon, PlayIcon } from '../../components/ActionIconButtons';
import AgentForm from '../../components/AgentForm';
import AgentStatusBadge from '../../components/AgentStatusBadge';
import { AgentIcon } from '../../components/EmptyState';
import { DeleteActionIcon } from '../../components/ResourceTable';
import { LABEL_AGENT_TEMPLATE } from '../../utils/labels';
import { ageCol, engineCol, linkCol, nameCol, none, nsCol, textCol } from './columns';
import type { ResourceKindSpec } from './types';

const STATUS_OPTIONS = [
  { value: 'live', label: 'Live' },
  { value: 'starting', label: 'Starting' },
  { value: 'suspended', label: 'Suspended' },
  { value: 'deleting', label: 'Deleting' },
];

const getAgentStatus = (a: Agent) =>
  a.serverStatus?.deleting ? 'deleting' : a.serverStatus?.suspended ? 'suspended' : a.serverStatus?.ready ? 'live' : 'starting';

export const agentsKind: ResourceKindSpec<Agent> = {
  id: 'agents', label: 'Agent', noun: 'agent', title: 'Agents', subtitle: 'Agents with their jobs and sessions.',
  filterPlaceholder: 'Filter agents by name', defaultSort: ['name', 'asc'], queryKey: 'agents',
  source: {
    mode: 'all',
    fetch: (ns, isAll, params) => (isAll ? api.listAllAgents(params) : api.listAgents(ns, params)).then((r) => ({ items: r.agents, total: r.total })),
    poll: (rows) => (rows.some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready) ? 5000 : 15000),
    filters: [
      { param: 'status', label: 'State', value: getAgentStatus, options: STATUS_OPTIONS },
      { param: 'template', label: 'Template', labelKey: LABEL_AGENT_TEMPLATE, options: (ns, isAll) => (isAll ? api.listAllAgentTemplates({ limit: 100, sortOrder: 'asc' }) : api.listAgentTemplates(ns, { limit: 100, sortOrder: 'asc' })).then((r) => r.templates.map((t) => t.name)) },
    ],
  },
  columns: (_rows, isAllNamespaces) => [
    nameCol((a) => `/agents/${a.namespace}/${a.name}`, (a) => a.name, (a) => a.name),
    ...nsCol<Agent>(isAllNamespaces, (a) => a.namespace),
    engineCol((a) => a.engine || 'opencode', 'engine', (a) => engineDisplayName(a.engine || 'opencode')),
    textCol('hosts', 'Hosts', (a) => formatHosts(a.hosts), { hideBelow: 'md' }),
    {
      key: 'jobs', label: 'Jobs', hideBelow: 'md', mobileLabel: 'Jobs', align: 'right',
      sortValue: (a) => (agentHostsJobs(a) ? (a.runningJobs ?? 0) : -1),
      render: (a) => agentHostsJobs(a) ? <span className="text-xs font-mono text-stone-600 whitespace-nowrap">{a.runningJobs ?? '—'} / {a.maxConcurrentJobs ?? '∞'}</span> : none,
    },
    {
      key: 'sessions', label: 'Sessions', hideBelow: 'md', mobileLabel: 'Sessions', align: 'right',
      sortValue: (a) => (agentHostsSessions(a) ? (a.sessionsCount ?? 0) : -1),
      render: (a) => agentHostsSessions(a) ? <span className="text-xs font-mono text-stone-600 whitespace-nowrap">{a.sessionsCount ?? '—'}</span> : none,
    },
    {
      key: 'state', label: 'State', mobileRole: 'state', sortValue: getAgentStatus,
      render: (a) => <AgentStatusBadge suspended={a.serverStatus?.suspended} ready={a.serverStatus?.ready} deleting={a.serverStatus?.deleting} />,
    },
    linkCol('team', 'Team', (a) => a.teamRef?.name || a.peerGroup, (a, t) => `/teams/${a.namespace}/${t}`, { hideBelow: 'lg', mobileRole: 'hidden' }),
    {
      key: 'projects', label: 'Projects', hideBelow: 'lg', mobileRole: 'hidden', sortValue: (a) => a.projects?.length ?? 0,
      render: (a) => {
        const names = (a.projects || []).map((p) => p.name);
        return names.length ? <span className="text-xs text-stone-600 truncate max-w-[160px] inline-block align-bottom" title={names.join(', ')}>{names.join(', ')}</span> : none;
      },
    },
    ageCol((a) => a.createdAt),
  ],
  getRowKey: (a) => `${a.namespace}/${a.name}`,
  getName: (a) => a.name,
  editPath: (a) => `/agents/${a.namespace}/${a.name}/edit`,
  actions: [
    {
      id: 'toggle-suspend',
      label: (a) => (a.serverStatus?.suspended ? 'Resume' : 'Suspend'),
      done: 'updated',
      icon: (a) => (a.serverStatus?.suspended ? <PlayIcon /> : <PauseIcon />),
      variant: (a) => (a.serverStatus?.suspended ? 'success' : 'warning'),
      run: (a) => (a.serverStatus?.suspended ? api.resumeAgent(a.namespace, a.name) : api.suspendAgent(a.namespace, a.name)),
      toast: (_r, a) => ({ text: `Agent "${a.name}" ${a.serverStatus?.suspended ? 'resumed' : 'suspended'}`, tone: 'success' }),
    },
    { id: 'delete', label: 'Delete', done: 'deleted', icon: <DeleteActionIcon />, variant: 'danger', run: (a) => api.deleteAgent(a.namespace, a.name), confirm: {} },
  ],
  empty: { icon: <AgentIcon />, title: 'No Agents Found', description: 'Agents run jobs and host sessions.', link: { label: 'View Templates', to: '/templates' } },
  form: {
    renderCreate: ({ navigate, searchParams }) => (
      <AgentForm mode="create" initialTemplate={searchParams.get('template') ?? ''} initialNamespace={searchParams.get('namespace') || undefined} breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: 'New Agent' }]} onSuccess={(a) => navigate(`/agents/${a.namespace}/${a.name}`)} onCancel={() => navigate('/agents')} />
    ),
    renderEdit: (a, { navigate }) => (
      <AgentForm mode="edit" initial={a} breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: a.name, to: `/agents/${a.namespace}/${a.name}` }, { label: 'Edit' }]} onSuccess={(saved) => navigate(`/agents/${saved.namespace}/${saved.name}`)} onCancel={() => navigate(`/agents/${a.namespace}/${a.name}`)} />
    ),
    edit: { fetchOne: (ns, name) => api.getAgent(ns!, name) },
  },
};
