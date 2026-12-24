import React, { useState, useEffect, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQueryClient } from '@tanstack/react-query';
import api, { AgentTemplate, engineDisplayName } from '../api/client';
import { templateScope } from '../utils/templates';
import TimeAgo from '../components/TimeAgo';
import EmptyState, { TemplateIcon } from '../components/EmptyState';
import ResourceFilter from '../components/ResourceFilter';
import ConfirmDialog from '../components/ConfirmDialog';
import ResourceTable, {
  ResourceColumn,
  RowActionButton,
  RowActionLink,
  EditActionIcon,
  DeleteActionIcon,
} from '../components/ResourceTable';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';

const PAGE_SIZE = 20;

function AgentTemplatesPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [currentPage, setCurrentPage] = useState(1);
  const [filters, setFilters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');
  const [deleteTarget, setDeleteTarget] = useState<AgentTemplate | null>(null);

  useEffect(() => {
    setCurrentPage(1);
  }, [namespace, filters.name, filters.labelSelector, sort.key, sort.order]);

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
    if (isAllNamespaces) {
      cols.push({
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'NS',
        sortValue: (t) => t.namespace,
        render: (t) => <span className="text-stone-500 text-xs font-mono">{t.namespace}</span>,
      });
    }
    cols.push(
      {
        key: 'engine',
        label: 'Engine',
        mobileLabel: 'Engine',
        sortValue: (t) => (t.engine ? engineDisplayName(t.engine) : ''),
        render: (t) => (
          <span className="text-xs font-mono text-stone-700">
            {t.engine ? engineDisplayName(t.engine) : '—'}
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
      {
        key: 'age',
        label: 'Age',
        mobileLabel: 'Age',
        sortValue: (t) => (t.createdAt ? new Date(t.createdAt).getTime() : 0),
        render: (t) => <span className="text-xs text-stone-500"><TimeAgo date={t.createdAt} /></span>,
      }
    );
    return cols;
  }, [isAllNamespaces]);

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteAgentTemplate(deleteTarget.namespace, deleteTarget.name);
      addToast(`Template ${deleteTarget.name} deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['agent-templates'] });
    } catch (err) {
      addToast(`Failed to delete template: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };

  const rows = templates || [];
  const totalCount = rows.length;
  const start = (currentPage - 1) * PAGE_SIZE;
  const pageRows = rows.slice(start, start + PAGE_SIZE);

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Templates</h2>
          <p className="mt-1 text-sm text-stone-500">
            Reusable base configurations for creating agents.
          </p>
        </div>
        <Link
          to="/templates/create"
          className="mt-4 sm:mt-0 inline-flex items-center gap-1.5 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M12 5v14M5 12h14" strokeLinecap="round" />
          </svg>
          Create Template
        </Link>
      </div>

      <div className="mb-4">
        <ResourceFilter
          filters={filters}
          onFilterChange={setFilters}
          placeholder="Filter templates by name..."
        />
      </div>

      <ResourceTable
        rows={pageRows}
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
            description="Templates are reusable blueprints for creating agents with shared images, credentials, and contexts."
            action={{ label: 'Create Template', to: '/templates/create' }}
          />
        }
        rowActions={(t) => (
          <>
            <RowActionLink to={`/templates/${t.namespace}/${t.name}/edit`} title={`Edit ${t.name}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton
              variant="danger"
              title={`Delete ${t.name}`}
              onClick={() => setDeleteTarget(t)}
            >
              <DeleteActionIcon />
            </RowActionButton>
          </>
        )}
        pagination={{
          page: currentPage,
          pageSize: PAGE_SIZE,
          totalCount,
          hasMore: start + PAGE_SIZE < totalCount,
          onPageChange: setCurrentPage,
        }}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Template"
        message={`Are you sure you want to delete template "${deleteTarget?.name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}

export default AgentTemplatesPage;
