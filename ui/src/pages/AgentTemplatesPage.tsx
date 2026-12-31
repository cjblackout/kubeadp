import React, { useMemo } from 'react';
import { Link } from 'react-router-dom';
import api, { AgentTemplate, engineDisplayName } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import { templateScope } from '../utils/templates';
import EmptyState, { TemplateIcon } from '../components/EmptyState';
import { type ResourceColumn } from '../components/ResourceTable';
import ResourceListPage, { namespaceColumn, ageColumn } from '../components/ResourceListPage';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { useNamespace } from '../contexts/NamespaceContext';

function AgentTemplatesPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const [filters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');

  const { data: templates, isLoading, error, refetch } = useListAll<AgentTemplate>(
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
        isAllNamespaces ? api.listAllAgentTemplates(params) : api.listAgentTemplates(namespace, params)
      ).then((res) => ({ items: res.templates, total: res.total }));
    },
  );

  const columns = useMemo<ResourceColumn<AgentTemplate>[]>(() => {
    const cols: ResourceColumn<AgentTemplate>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (t) => t.name,
        render: (t) => (
          <Link
            to={`/templates/${t.namespace}/${t.name}`}
            className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
          >
            {t.name}
          </Link>
        ),
      },
    ];
    if (isAllNamespaces) cols.push(namespaceColumn((t) => t.namespace));
    cols.push(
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
      {
        key: 'agents',
        label: 'Agents',
        mobileLabel: 'Agents',
        align: 'right',
        sortValue: (t) => t.agentCount ?? 0,
        render: (t) => <span className="text-xs font-mono text-stone-600">{t.agentCount ?? 0}</span>,
      },
      ageColumn((t) => t.createdAt),
    );
    return cols;
  }, [isAllNamespaces]);

  return (
    <ResourceListPage
      title="Templates"
      description="Reusable base configurations for agents."
      createItems={[{ label: 'Template', to: '/templates/create' }]}
      filterProps={{ placeholder: 'Filter templates by name' }}
      rows={templates || []}
      columns={columns}
      getRowKey={(t) => `${t.namespace}/${t.name}`}
      isLoading={isLoading}
      error={error as Error | null}
      errorTitle="Error loading templates"
      onRetry={() => refetch()}
      sortKey={sort.key}
      sortOrder={sort.order}
      onSort={toggleSort}
      ariaLabel="Templates"
      emptyState={
        <EmptyState
          icon={<TemplateIcon />}
          title="No Templates Found"
          description="Reusable base configurations for agents."
        />
      }
      editPath={(t) => `/templates/${t.namespace}/${t.name}/edit`}
      deleteConfig={{
        title: 'Delete Template',
        label: (t) => t.name,
        onDelete: (t) => api.deleteAgentTemplate(t.namespace, t.name),
        invalidateKeys: [['agent-templates']],
      }}
    />
  );
}

export default AgentTemplatesPage;
