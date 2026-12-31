// Copyright Contributors to the kubeadp project

import api, { engineDisplayName, type AgentTemplate } from '../../api/client';
import AgentTemplateForm from '../../components/AgentTemplateForm';
import { TemplateIcon } from '../../components/EmptyState';
import { EngineLabel } from '../../components/EngineLabel';
import { LIST_PAGE_SIZE, useListAll } from '../../hooks/useListAll';
import { templateScope } from '../../utils/templates';
import { ageCol, countCol, nameLink, nsCol } from './columns';
import type { ResourceKindSpec } from './types';

export const templatesKind: ResourceKindSpec<AgentTemplate> = {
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
};
