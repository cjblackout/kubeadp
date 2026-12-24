import React, { useState, useEffect, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQueryClient } from '@tanstack/react-query';
import api, { Registry } from '../api/client';
import TimeAgo from '../components/TimeAgo';
import EmptyState from '../components/EmptyState';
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

function RegistriesPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [currentPage, setCurrentPage] = useState(1);
  const [filters, setFilters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');
  const [deleteTarget, setDeleteTarget] = useState<Registry | null>(null);

  useEffect(() => {
    setCurrentPage(1);
  }, [namespace, filters.name, filters.labelSelector, sort.key, sort.order]);

  const { data: registries, isLoading, error, refetch } = useListAll<Registry>(
    ['registries', namespace, filters.name, filters.labelSelector],
    (offset) => {
      const params = {
        name: filters.name || undefined,
        labelSelector: filters.labelSelector || undefined,
        limit: LIST_PAGE_SIZE,
        offset,
        sortOrder: 'desc' as const,
      };
      return (isAllNamespaces ? api.listAllRegistries(params) : api.listRegistries(namespace, params)).then(
        (res) => ({ items: res.registries, total: res.total }),
      );
    },
  );

  const columns = useMemo<ResourceColumn<Registry>[]>(() => {
    const cols: ResourceColumn<Registry>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (r) => r.name,
        render: (r) => (
          <Link
            to={`/registries/${r.namespace}/${r.name}`}
            className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
          >
            {r.name}
          </Link>
        ),
      },
    ];
    if (isAllNamespaces) {
      cols.push({
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'NS',
        sortValue: (r) => r.namespace,
        render: (r) => <span className="text-stone-500 text-xs font-mono">{r.namespace}</span>,
      });
    }
    cols.push(
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (r) => {
          const { readyCount, totalCount } = r.summary;
          return totalCount > 0 ? readyCount / totalCount : -1;
        },
        render: (r) => {
          const { readyCount, totalCount } = r.summary;
          let badgeColor = 'bg-stone-100 text-stone-500';
          if (totalCount > 0 && readyCount === totalCount) {
            badgeColor = 'bg-emerald-50 text-emerald-700';
          } else if (totalCount > 0 && readyCount > 0) {
            badgeColor = 'bg-amber-50 text-amber-700';
          }
          return (
            <span className={`text-xs px-2 py-0.5 rounded-full font-medium ${badgeColor}`}>
              {readyCount}/{totalCount}
            </span>
          );
        },
      },
      {
        key: 'images',
        label: 'Images',
        mobileLabel: 'Images',
        align: 'right',
        sortValue: (r) => r.summary.images,
        render: (r) => <span className="text-xs font-mono text-stone-600">{r.summary.images}</span>,
      },
      {
        key: 'skills',
        label: 'Skills',
        mobileLabel: 'Skills',
        align: 'right',
        sortValue: (r) => r.summary.skills,
        render: (r) => <span className="text-xs font-mono text-stone-600">{r.summary.skills}</span>,
      },
      {
        key: 'plugins',
        label: 'Plugins',
        mobileLabel: 'Plugins',
        align: 'right',
        sortValue: (r) => r.summary.plugins,
        render: (r) => <span className="text-xs font-mono text-stone-600">{r.summary.plugins}</span>,
      },
      {
        key: 'age',
        label: 'Age',
        mobileLabel: 'Age',
        sortValue: (r) => (r.createdAt ? new Date(r.createdAt).getTime() : 0),
        render: (r) => <span className="text-xs text-stone-500"><TimeAgo date={r.createdAt} /></span>,
      }
    );
    return cols;
  }, [isAllNamespaces]);

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteRegistry(deleteTarget.namespace, deleteTarget.name);
      addToast(`Registry ${deleteTarget.name} deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['registries'] });
    } catch (err) {
      addToast(`Failed to delete registry: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };

  const rows = registries || [];
  const totalCount = rows.length;
  const start = (currentPage - 1) * PAGE_SIZE;
  const pageRows = rows.slice(start, start + PAGE_SIZE);

  return (
    <div className="animate-fade-in">
      <div className="mb-6 flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Registries</h2>
          <p className="mt-1 text-sm text-stone-500">
            Asset catalogs for agent assembly.
          </p>
        </div>
        <Link
          to="/registries/create"
          className="shrink-0 whitespace-nowrap px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 transition-colors shadow-sm"
        >
          New Registry
        </Link>
      </div>

      <div className="mb-4">
        <ResourceFilter
          filters={filters}
          onFilterChange={setFilters}
          placeholder="Filter registries by name..."
        />
      </div>

      <ResourceTable
        rows={pageRows}
        columns={columns}
        getRowKey={(r) => `${r.namespace}/${r.name}`}
        isLoading={isLoading}
        error={error as Error | null}
        errorTitle="Error loading registries"
        onRetry={() => refetch()}
        sortKey={sort.key}
        sortOrder={sort.order}
        onSort={toggleSort}
        ariaLabel="Registries"
        emptyState={
          <EmptyState
            icon={
              <svg className="w-10 h-10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                <path d="M20 7l-8-4-8 4m16 0l-8 4m8-4v10l-8 4m0-10L4 7m8 4v10M4 7v10l8 4" />
              </svg>
            }
            title="No Registries Found"
            description="Registries are asset catalogs that define images, skills, and plugins available for agent assembly."
            action={{ label: 'New Registry', to: '/registries/create' }}
          />
        }
        rowActions={(r) => (
          <>
            <RowActionLink to={`/registries/${r.namespace}/${r.name}/edit`} title={`Edit ${r.name}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton
              variant="danger"
              title={`Delete ${r.name}`}
              onClick={() => setDeleteTarget(r)}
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
        title="Delete Registry"
        message={`Are you sure you want to delete registry "${deleteTarget?.name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}

export default RegistriesPage;
