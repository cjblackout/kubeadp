// Copyright Contributors to the kubeadp project

import React from 'react';
import { Link } from 'react-router-dom';
import api, { engineDisplayName, formatHosts, type Agent, type AgentTemplate } from '../../api/client';
import AgentTemplateForm from '../../components/AgentTemplateForm';
import { TemplateIcon } from '../../components/EmptyState';
import { EngineLabel } from '../../components/EngineLabel';
import Labels from '../../components/Labels';
import AgentStatusBadge from '../../components/AgentStatusBadge';
import CreateButton from '../../components/CreateButton';
import { LIST_PAGE_SIZE, useListAll } from '../../hooks/useListAll';
import { formatConditionMessage, formatConditionType, formatReason, formatStatus } from '../../lib/conditions';
import { templateScope } from '../../utils/templates';
import { iconGrid, iconRobot } from './icons';
import { ageCol, countCol, nameLink, nsCol } from './columns';
import type { DetailContext, DetailTab, ResourceDetailKindSpec } from './types';

function TemplateOverview({ item }: { item: AgentTemplate }) {
  const sectionCls = 'bg-stone-50 rounded-xl p-5 border border-stone-100';
  const cfg = item.worker;
  return (
    <React.Fragment>
      {item.labels && <Labels labels={item.labels} />}

      <div className={sectionCls}>
        <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">Configuration</h3>
        <dl className="grid grid-cols-2 gap-x-6 gap-y-4">
          <div>
            <dt className="text-xs text-stone-400">Engine</dt>
            <dd className="mt-1 text-sm text-stone-700">{item.engine ? <EngineLabel engine={item.engine} /> : 'Default'}</dd>
          </div>
          <div>
            <dt className="text-xs text-stone-400">Hosted Workloads</dt>
            <dd className="mt-1 text-sm text-stone-700">{formatHosts(item.hosts)}</dd>
          </div>
          <div>
            <dt className="text-xs text-stone-400">Available To</dt>
            <dd className="mt-1 text-sm text-stone-700">{templateScope(item)}</dd>
          </div>
          {item.workspaceDir && (
            <div className="col-span-2">
              <dt className="text-xs text-stone-400">Workspace Directory</dt>
              <dd className="mt-1 text-sm font-mono text-stone-700 break-all">{item.workspaceDir}</dd>
            </div>
          )}
          {cfg && Object.keys(cfg).length > 0 && (
            <div className="col-span-2">
              <dt className="text-xs text-stone-400">Agent Settings</dt>
              <dd className="mt-1">
                <pre className="text-xs font-mono bg-stone-100 text-stone-700 rounded-lg p-3 overflow-x-auto">
                  {JSON.stringify(cfg, null, 2)}
                </pre>
              </dd>
            </div>
          )}
        </dl>
      </div>

      {item.conditions && item.conditions.length > 0 && (
        <div className={sectionCls}>
          <h3 className="font-display text-sm font-semibold text-stone-800 mb-2">Conditions</h3>
          {item.conditions.map((c) => (
            <div key={c.type} className="mb-2 bg-white rounded-lg p-3 border border-stone-100">
              <div className="flex items-center gap-2">
                <span className="text-sm font-medium text-stone-800">{formatConditionType(c.type)}</span>
                <span className={`rounded px-2 py-0.5 text-xs font-medium ${c.status === 'True' ? 'bg-emerald-100 text-emerald-700' : 'bg-stone-200 text-stone-600'}`}>
                  {formatStatus(c.status)}
                </span>
              </div>
              {c.reason && <p className="text-xs text-stone-500 mt-1">Reason: {formatReason(c.reason)}</p>}
              {c.message && <p className="text-xs text-stone-500 mt-0.5">{formatConditionMessage(c.message)}</p>}
            </div>
          ))}
        </div>
      )}

      {item.credentials && item.credentials.length > 0 && (
        <div className={sectionCls}>
          <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">
            Credentials ({item.credentials.length})
          </h3>
          {item.credentials.map((c) => (
            <div key={c.name} className="flex flex-wrap items-center justify-between gap-2 mb-2 bg-white rounded-lg p-3 border border-stone-100">
              <span className="text-sm font-mono text-stone-800 break-all">{c.name}</span>
              <span className="text-xs text-stone-500">{c.secretRef} {c.env ? `· env ${c.env}` : c.mountPath ? `· mount ${c.mountPath}` : '· all keys as variables'}</span>
            </div>
          ))}
        </div>
      )}

      {item.plugins && item.plugins.length > 0 && (
        <div className={sectionCls}>
          <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">
            Plugins ({item.plugins.length})
          </h3>
          {item.plugins.map((p) => (
            <div key={p.name} className="flex flex-wrap items-center justify-between gap-2 mb-2 bg-white rounded-lg p-3 border border-stone-100">
              <span className="text-sm font-mono text-stone-800 break-all">{p.name}</span>
              {p.target && (
                <span className={`rounded px-2 py-0.5 text-xs font-medium ${p.target === 'tui' ? 'bg-amber-100 text-amber-700' : 'bg-teal-100 text-teal-700'}`}>
                  {p.target}
                </span>
              )}
              {p.options && Object.keys(p.options).length > 0 && (
                <pre className="w-full text-xs font-mono bg-stone-100 text-stone-600 rounded-lg p-2 overflow-x-auto">
                  {JSON.stringify(p.options, null, 2)}
                </pre>
              )}
            </div>
          ))}
        </div>
      )}

      {item.config && Object.keys(item.config).length > 0 && (
        <div className={sectionCls}>
          <h3 className="font-display text-sm font-semibold text-stone-800 mb-2">OpenCode Config</h3>
          <pre className="text-xs font-mono bg-stone-100 text-stone-700 rounded-lg p-3 overflow-x-auto">
            {JSON.stringify(item.config, null, 2)}
          </pre>
        </div>
      )}
    </React.Fragment>
  );
}

function TemplateAgents({ ctx }: { ctx: DetailContext<AgentTemplate> }) {
  const agents = (ctx.extras as { referencingAgents: Agent[] } | undefined)?.referencingAgents ?? [];
  if (agents.length === 0) {
    return (
      <div className="px-6 py-12 flex flex-col items-center text-center space-y-3">
        <TemplateIcon />
        <p className="text-sm text-stone-500">No agents use this template.</p>
        <Link
          to={`/agents/create?template=${ctx.namespace}/${ctx.name}`}
          className="text-sm font-medium text-primary-600 hover:underline"
        >
          New Agent from this Template
        </Link>
      </div>
    );
  }
  return (
    <div className="px-6 py-5 space-y-2">
      {agents.map((a) => (
        <Link
          key={a.name}
          to={`/agents/${ctx.namespace}/${a.name}`}
          className="flex items-center justify-between gap-3 p-4 rounded-xl border border-stone-100 bg-stone-50 hover:border-primary-200 hover:bg-stone-100 transition-colors"
        >
          <div className="min-w-0">
            <p className="font-medium text-stone-800">{a.name}</p>
            <p className="text-xs text-stone-500">{a.namespace}</p>
          </div>
          <div className="flex items-center gap-3">
            <span className="text-xs text-stone-500">{a.profile}</span>
            <AgentStatusBadge suspended={a.serverStatus?.suspended} ready={a.serverStatus?.ready} deleting={a.serverStatus?.deleting} />
          </div>
        </Link>
      ))}
    </div>
  );
}

const templateTabs: DetailTab<AgentTemplate>[] = [
  { id: 'overview', label: 'Overview', icon: iconGrid(), render: ({ item }) => <TemplateOverview item={item} /> },
  {
    id: 'agents',
    label: 'Agents',
    icon: iconRobot(),
    count: (ctx) => ((ctx.extras as { referencingAgents?: Agent[] } | undefined)?.referencingAgents?.length ?? 0) || undefined,
    render: (ctx) => <TemplateAgents ctx={ctx} />,
  },
];

export const templatesKind: ResourceDetailKindSpec<AgentTemplate> = {
  id: 'templates',
  label: 'Template',
  noun: 'template',
  title: 'Templates',
  subtitle: 'Reusable base configurations for agents.',
  filterPlaceholder: 'Filter templates by name',
  defaultSort: ['name', 'asc'],
  queryKey: 'agent-templates',
  editQueryKey: 'agent-template',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const { data, isLoading, error, refetch } = useListAll<AgentTemplate>(
      ['agent-templates', namespace, filters.name, filters.labelSelector],
      (offset) => {
        const params = {
          name: filters.name || undefined,
          labelSelector: filters.labelSelector || undefined,
          limit: LIST_PAGE_SIZE,
          offset,
          sortOrder: 'desc' as const,
        };
        return (
          isAllNamespaces
            ? api.listAllAgentTemplates(params)
            : api.listAgentTemplates(namespace, params)
        ).then((r) => ({ items: r.templates, total: r.total }));
      },
    );
    return { rows: data || [], isLoading, error, onRetry: () => void refetch() };
  },
  columns: (_rows, isAllNamespaces) => [
    nameLink((t) => `/templates/${t.namespace}/${t.name}`, (t) => t.name, (t) => t.name),
    ...nsCol<AgentTemplate>(isAllNamespaces, (t) => t.namespace),
    {
      key: 'engine',
      label: 'Engine',
      mobileLabel: 'Engine',
      sortValue: (t) => (t.engine ? engineDisplayName(t.engine) : ''),
      render: (t) => (
        <span className="text-xs font-mono text-stone-700">
          {t.engine ? <EngineLabel engine={t.engine} /> : '—'}
        </span>
      ),
    },
    {
      key: 'scope',
      label: 'Used By',
      mobileLabel: 'Used By',
      sortValue: templateScope,
      render: (t) => <span className="text-xs text-stone-700">{templateScope(t)}</span>,
    },
    countCol('agents', 'Agents', (t) => t.agentCount ?? 0),
    ageCol((t) => t.createdAt),
  ],
  getRowKey: (t) => `${t.namespace}/${t.name}`,
  getName: (t) => t.name,
  editPath: (t) => `/templates/${t.namespace}/${t.name}/edit`,
  deleteOne: (t) => api.deleteAgentTemplate(t.namespace, t.name),
  empty: {
    icon: <TemplateIcon />,
    title: 'No Templates Found',
    description: 'Reusable base configurations for agents.',
  },
  form: {
    renderCreate: ({ navigate }) => (
      <AgentTemplateForm
        mode="create"
        onSuccess={(t) => navigate(`/templates/${t.namespace}/${t.name}`)}
        onCancel={() => navigate('/templates')}
      />
    ),
    renderEdit: (t, { navigate }) => (
      <AgentTemplateForm
        mode="edit"
        initial={t}
        onSuccess={(u) => navigate(`/templates/${u.namespace}/${u.name}`)}
        onCancel={() => navigate(`/templates/${t.namespace}/${t.name}`)}
      />
    ),
    edit: { notFoundNoun: 'agent template', fetchOne: (ns, name) => api.getAgentTemplate(ns!, name) },
  },
  detail: {
    queryKey: (ns, name) => ['agent-template', ns, name],
    load: (ns, name) => api.getAgentTemplate(ns!, name),
    useExtras: (ns, name) => {
      const { data } = useListAll<Agent>(
        ['template-agents', ns, name],
        (offset) =>
          api
            .listAgents(ns!, {
              labelSelector: `kubeadp.io/agent-template=${name}`,
              limit: LIST_PAGE_SIZE,
              offset,
            })
            .then((res) => ({ items: res.agents, total: res.total })),
        {
          enabled: Boolean(ns) && Boolean(name),
          refetchInterval: (query: { state: { data?: unknown[] } }) =>
            ((query.state.data ?? []) as Agent[]).some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready)
              ? 5000
              : 15000,
        },
      );
      return { referencingAgents: data ?? [] };
    },
    enabled: (ns, name) => Boolean(ns) && Boolean(name),
    getName: (t) => t.name,
    namespaceChip: (ctx) => ctx.namespace,
    breadcrumbs: (label) => [{ label: 'Templates', to: '/templates' }, { label }],
    backTo: '/templates',
    backLabel: 'Templates',
    notFoundResource: 'Template',
    notFoundDetail: (name, ns) => `The agent template "${name}" in namespace "${ns}" does not exist.`,
    deleteOne: (ns, name) => api.deleteAgentTemplate(ns!, name),
    deleteTitle: 'Delete Template',
    deleteMessage: (ctx) => `Are you sure you want to delete template "${ctx.name}"? This action cannot be undone.`,
    deleteToastMessage: (t) => `Template "${t.name}" deleted`,
    deleteErrorPrefix: 'Failed to delete template: ',
    deleteNavigate: '/templates',
    deleteInvalidate: ['agent-templates'],
    actionButtons: (ctx) => [
      <CreateButton
        key="create"
        items={[{ label: 'Agent', to: `/agents/create?template=${ctx.namespace}/${ctx.name}` }]}
      />,
    ],
    raw: {
      queryKey: (ns, name) => ['agent-template', ns, name],
      loadYaml: (ns, name) => api.getAgentTemplateYaml(ns!, name),
      resource: 'AgentTemplate',
      subtitle: (ns, name) => `${ns}/${name}`,
    },
    editPath: (ctx) => `/templates/${ctx.namespace}/${ctx.name}/edit`,
    tabs: templateTabs,
    renderOverview: ({ item }) => <TemplateOverview item={item} />,
  },
};
