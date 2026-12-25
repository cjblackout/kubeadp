// Copyright Contributors to the kubeadp project
import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries, useQueryClient } from '@tanstack/react-query';
import { api, isForbiddenError, type RoleItem } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import ResourceTable, {
  type ResourceColumn,
  RowActionLink,
  RowActionButton,
  EditActionIcon,
  DeleteActionIcon,
} from '../components/ResourceTable';
import EmptyState from '../components/EmptyState';
import ResourceFilter from '../components/ResourceFilter';
import TimeAgo from '../components/TimeAgo';
import ConfirmDialog from '../components/ConfirmDialog';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import { useToast } from '../contexts/ToastContext';
import { roleDetailPath, roleEditPath, roleUserPath } from '../utils/roleRoutes';
import { describeRoleDeletion } from '../components/RoleRuleRows';

type ScopeFilter = 'all' | 'namespace' | 'cluster';

export default function RolesPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [filters, setFilters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');
  const [scopeFilter, setScopeFilter] = useState<ScopeFilter>('all');
  const [showSystem, setShowSystem] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<RoleItem | null>(null);
  const [deleting, setDeleting] = useState(false);

  const namespacesQuery = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: isAllNamespaces,
  });
  const namespaces = isAllNamespaces ? (namespacesQuery.data?.namespaces ?? []) : [namespace];

  const perNsQueries = useQueries({
    queries: namespaces.map((ns) => ({
      queryKey: ['roles', ns],
      queryFn: () => api.listRoles(ns),
    })),
  });
  const singleQuery = useQuery({
    queryKey: ['roles', namespace],
    queryFn: () => api.listRoles(namespace),
    enabled: !isAllNamespaces,
  });
  const clusterQuery = useQuery({
    queryKey: ['clusterroles', 'all'],
    queryFn: () => api.listClusterRoles(),
  });

  const loading =
    (isAllNamespaces
      ? namespacesQuery.isLoading || perNsQueries.some((q) => q.isLoading)
      : singleQuery.isLoading) || clusterQuery.isLoading;

  // A 403 on one source is a partial permission gap, not a hard failure: we still
  // show whatever the caller may list and annotate the missing sources with a note.
  const clusterForbidden =
    Boolean(clusterQuery.error) && isForbiddenError(clusterQuery.error);
  const clusterHard =
    clusterQuery.error && !isForbiddenError(clusterQuery.error)
      ? clusterQuery.error
      : undefined;

  const forbiddenNs: string[] = [];
  let nsHard: Error | undefined = undefined;
  if (isAllNamespaces) {
    namespaces.forEach((ns, i) => {
      const q = perNsQueries[i];
      if (!q.error) return;
      if (isForbiddenError(q.error)) forbiddenNs.push(ns);
      else if (nsHard === undefined) nsHard = q.error;
    });
    if (nsHard === undefined && namespacesQuery.error && !isForbiddenError(namespacesQuery.error)) {
      nsHard = namespacesQuery.error;
    }
  } else if (singleQuery.error) {
    if (isForbiddenError(singleQuery.error)) forbiddenNs.push(namespace);
    else nsHard = singleQuery.error;
  }
  const error = nsHard || clusterHard;

  const permissionNotes: string[] = [];
  if (clusterForbidden) permissionNotes.push('Cluster Roles: No Permission');
  for (const ns of forbiddenNs) permissionNotes.push(`${ns}: No Permission`);

  const items = useMemo(() => {
    const rows: RoleItem[] = [];
    const seen = new Set<string>();
    const sources = isAllNamespaces
      ? [...perNsQueries.map((q) => q.data?.items ?? []), clusterQuery.data?.items ?? []]
      : [singleQuery.data?.items ?? [], clusterQuery.data?.items ?? []];
    for (const src of sources) for (const it of src) {
      const k = `${it.kind}:${it.namespace ?? ''}:${it.name}`;
      if (!seen.has(k)) { seen.add(k); rows.push(it); }
    }
    const name = filters.name.trim().toLowerCase();
    return rows
      .filter((it) => (name ? it.name.toLowerCase().includes(name) : true))
      .filter((it) => (scopeFilter === 'all' ? true : it.scope === scopeFilter))
      .filter((it) => (showSystem ? true : !it.system))
      .sort((a, b) => {
        const dir = sort.order === 'asc' ? 1 : -1;
        if (sort.key === 'scope') return a.scope.localeCompare(b.scope) * dir;
        if (sort.key === 'rules') return ((a.rules?.length ?? 0) - (b.rules?.length ?? 0)) * dir;
        if (sort.key === 'available')
          return (boolVal(a.availableForAccess) - boolVal(b.availableForAccess)) * dir;
        if (sort.key === 'usedBy') return ((a.usedBy?.length ?? 0) - (b.usedBy?.length ?? 0)) * dir;
        return a.name.localeCompare(b.name) * dir;
      });
  }, [
    isAllNamespaces, perNsQueries, singleQuery.data, clusterQuery.data,
    filters.name, scopeFilter, showSystem, sort.key, sort.order,
  ]);

  const columns = useMemo<ResourceColumn<RoleItem>[]>(
    () => [
      {
        key: 'name',
        label: 'Name',
        sortable: true,
        mobileRole: 'name',
        render: (item) => (
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <Link to={roleDetailPath(item)} className="text-primary-600 hover:underline truncate block">
                {item.name}
              </Link>
              {item.system && (
                <span className="text-xs text-amber-700 shrstone-0" title="System role, read only">
                  System
                </span>
              )}
            </div>
            {item.scope === 'namespace' && (
              <span className="block text-xs text-stone-500 truncate">{item.namespace}</span>
            )}
          </div>
        ),
      },
      {
        key: 'scope',
        label: 'Scope',
        sortable: true,
        mobileRole: 'state',
        render: (item) =>
          item.scope === 'cluster' ? (
            <span className="text-primary-700">Cluster</span>
          ) : (
            <span className="text-stone-700">{item.namespace}</span>
          ),
      },
      {
        key: 'rules',
        label: 'Rules',
        sortable: true,
        align: 'right',
        mobileRole: 'meta',
        mobileLabel: 'Rules',
        render: (item) => (
          <span className="tabular-nums">{item.rules?.length ?? 0}</span>
        ),
      },
      {
        key: 'available',
        label: 'Available for Access',
        sortable: true,
        mobileRole: 'meta',
        mobileLabel: 'Available',
        render: (item) => (
          <span
            className={
              item.availableForAccess === null
                ? 'text-stone-400'
                : item.availableForAccess
                  ? 'text-green-700'
                  : 'text-stone-500'
            }
            title={item.availableError || undefined}
          >
            {item.availableForAccess === null ? '—' : item.availableForAccess ? 'Yes' : 'No'}
          </span>
        ),
      },
      {
        key: 'usedBy',
        label: 'Used By',
        sortable: true,
        align: 'right',
        mobileRole: 'hidden',
        render: (item) => (
          <div
            className="flex items-center justify-end gap-1"
            title={
              item.usedByIncomplete
                ? 'The list of users is incomplete; more may reference this role.'
                : undefined
            }
          >
            <span className="tabular-nums text-stone-600">
              {item.usedBy?.length ?? 0}
              {item.usedByIncomplete ? '+' : ''}
            </span>
            {item.usedBy && item.usedBy.length > 0 && (
              <span className="hidden xl:inline text-xs text-stone-400 truncate max-w-[180px]" title={usedByText(item)}>
                {usedByText(item)}
              </span>
            )}
          </div>
        ),
      },
      {
        key: 'age',
        label: 'Age',
        mobileRole: 'hidden',
        render: (item) => (
          <TimeAgo date={item.creationTimestamp} />
        ),
      },
    ],
    [],
  );

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      if (deleteTarget.scope === 'cluster') {
        await api.deleteClusterRole(deleteTarget.name);
      } else {
        await api.deleteRole(deleteTarget.namespace!, deleteTarget.name);
      }
      addToast(`Deleted role "${deleteTarget.name}".`, 'success');
      setDeleteTarget(null);
      queryClient.invalidateQueries({ queryKey: ['roles'] });
      queryClient.invalidateQueries({ queryKey: ['clusterroles'] });
    } catch (e) {
      addToast(`Could not delete role: ${errText(e)}`, 'error');
    } finally {
      setDeleting(false);
    }
  };

  const emptyAction = { label: 'New Role', to: '/roles/create' };

  return (
    <div className="space-y-6">
      <header className="flex items-center justify-between">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900">Roles</h2>
          <p className="mt-1 text-sm text-stone-500">Kubernetes roles that sessions and jobs can use.</p>
        </div>
        <Link
          to="/roles/create"
          className="flex items-center gap-2 bg-primary-600 text-sm text-white font-medium rounded-lg px-4 py-2 hover:bg-primary-700 transition-colors"
        >
          <svg className="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" strokeWidth={2}>
            <path strokeLinecap="round" strokeLinejoin="round" d="M12 4.5v15m7.5-7.5h-15" />
          </svg>
          New Role
        </Link>
      </header>

      <div className="flex flex-wrap items-center gap-3">
        <div className="w-full">
          <ResourceFilter filters={filters} onFilterChange={setFilters} placeholder="Filter by role name..." />
        </div>
        <select
          aria-label="Filter by scope"
          value={scopeFilter}
          onChange={(e) => setScopeFilter(e.target.value as ScopeFilter)}
          className="rounded-lg border border-stone-200 bg-white pl-3 pr-9 py-2 text-sm"
        >
          <option value="all">All Scopes</option>
          <option value="namespace">Namespace Roles</option>
          <option value="cluster">Cluster Roles</option>
        </select>
        <label className="flex items-center gap-2 text-sm text-stone-700 cursor-pointer select-none">
          <input
            type="checkbox"
            checked={showSystem}
            onChange={(e) => setShowSystem(e.target.checked)}
            className="rounded border-stone-300"
          />
          System Roles
        </label>
      </div>

      {permissionNotes.length > 0 && (
        <div className="space-y-1">
          {permissionNotes.map((note) => (
            <p key={note} className="text-sm text-amber-700">{note}</p>
          ))}
        </div>
      )}

      <ResourceTable
        rows={items}
        columns={columns}
        getRowKey={(it) => `${it.kind}:${it.namespace ?? ''}:${it.name}`}
        isLoading={loading}
        error={error}
        onRetry={() => {
          if (isAllNamespaces) {
            void namespacesQuery.refetch();
            // A failed per-namespace list still holds its error and is not
            // covered by the namespace-list refetch: retry those too.
            perNsQueries.forEach((q) => {
              if (q.error) void q.refetch();
            });
          } else {
            void singleQuery.refetch();
          }
          void clusterQuery.refetch();
        }}
        sortKey={sort.key}
        sortOrder={sort.order}
        onSort={toggleSort}
        ariaLabel="Roles and Cluster Roles"
        emptyState={
          <EmptyState
            icon={<ShieldIcon />}
            title="No Roles"
            description="Create a role so sessions and jobs can request access to it."
            action={emptyAction}
          />
        }
        rowActions={(item) => (
          <>
            {!item.system && (
              <RowActionLink to={roleEditPath(item)} title="Edit role">
                <EditActionIcon />
              </RowActionLink>
            )}
            <RowActionButton
              title="Delete role"
              variant="danger"
              disabled={item.system}
              onClick={() => setDeleteTarget(item)}
            >
              <DeleteActionIcon />
            </RowActionButton>
          </>
        )}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Role"
        message={describeRoleDeletion(deleteTarget)}
        confirmLabel="Delete"
        variant="danger"
        busy={deleting}
        onConfirm={confirmDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}

function usedByText(item: RoleItem): string {
  return (item.usedBy ?? [])
    .map((u) => `${u.kind.toLowerCase()}/${u.name} (${u.namespace})`)
    .join(', ');
}

function ShieldIcon() {
  return <svg className="w-7 h-7 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true"><path strokeLinecap="round" strokeLinejoin="round" d="M12 3l7 3v5c0 4.5-3 8.5-7 10-4-1.5-7-5.5-7-10V6l7-3z" /></svg>;
}

function boolVal(v: boolean | null | undefined): number {
  return v === true ? 1 : v === false ? 0 : -1;
}

function errText(e: unknown): string {
  if (typeof e === 'string') return e;
  if (e instanceof Error) return e.message;
  return 'unknown error';
}
