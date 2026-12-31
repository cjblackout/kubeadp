// Copyright Contributors to the kubeadp project

import api, { engineDisplayName, type AgentTemplate } from '../../api/client';
import AgentTemplateForm from '../../components/AgentTemplateForm';
import { TemplateIcon } from '../../components/EmptyState';
import { DeleteActionIcon } from '../../components/ResourceTable';
import { templateScope } from '../../utils/templates';
import { ageCol, countCol, engineCol, nameCol, nsCol, textCol } from './columns';
import type { ResourceKindSpec } from './types';

export const templatesKind: ResourceKindSpec<AgentTemplate> = {
  id: 'templates', label: 'Template', noun: 'template', title: 'Templates', subtitle: 'Reusable base configurations for agents.',
  filterPlaceholder: 'Filter templates by name', defaultSort: ['name', 'asc'], queryKey: 'agent-templates',
  source: {
    mode: 'all',
    fetch: (ns, isAll, params) => (isAll ? api.listAllAgentTemplates(params) : api.listAgentTemplates(ns, params)).then((r) => ({ items: r.templates, total: r.total })),
  },
  columns: (_rows, isAllNamespaces) => [
    nameCol((t) => `/templates/${t.namespace}/${t.name}`, (t) => t.name, (t) => t.name),
    ...nsCol<AgentTemplate>(isAllNamespaces, (t) => t.namespace),
    engineCol((t) => t.engine, 'engine', (t) => (t.engine ? engineDisplayName(t.engine) : '')),
    textCol('scope', 'Used By', templateScope),
    countCol('agents', 'Agents', (t) => t.agentCount ?? 0),
    ageCol((t) => t.createdAt),
  ],
  getRowKey: (t) => `${t.namespace}/${t.name}`,
  getName: (t) => t.name,
  editPath: (t) => `/templates/${t.namespace}/${t.name}/edit`,
  actions: [
    { id: 'delete', label: 'Delete', done: 'deleted', icon: <DeleteActionIcon />, variant: 'danger', run: (t) => api.deleteAgentTemplate(t.namespace, t.name), confirm: {} },
  ],
  empty: { icon: <TemplateIcon />, title: 'No Templates Found', description: 'Reusable base configurations for agents.' },
  form: {
    renderCreate: ({ navigate }) => <AgentTemplateForm mode="create" onSuccess={(t) => navigate(`/templates/${t.namespace}/${t.name}`)} onCancel={() => navigate('/templates')} />,
    renderEdit: (t, { navigate }) => <AgentTemplateForm mode="edit" initial={t} onSuccess={(u) => navigate(`/templates/${u.namespace}/${u.name}`)} onCancel={() => navigate(`/templates/${t.namespace}/${t.name}`)} />,
    edit: { fetchOne: (ns, name) => api.getAgentTemplate(ns!, name) },
  },
};
