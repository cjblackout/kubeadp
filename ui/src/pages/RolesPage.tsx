// Copyright Contributors to the kubeadp project
import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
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
import { useFilterState, useListParam, useSortState } from '../hooks/useFilterState';
import { useToast } from '../contexts/ToastContext';
import {
  KUBEADP_ROLE_LABEL_SELECTOR,
  roleDetailPath,
  roleEditPath,
} from '../utils/roleRoutes';
import { describeRoleDeletion } from '../components/RoleRuleRows';
import CreateButton from '../components/CreateButton';


export default function RolesPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [filters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');
  const [scopeFilter] = useListParam('scope');
  const [deleteTarget, setDeleteTarget] = useState<RoleItem | null>(null);
  const [deleting, setDeleting] = useState(false);

  const rolesQuery = useQuery({
    queryKey: ['roles', isAllNamespaces ? 'all' : namespace],
    queryFn: () => api.listAllRoles(isAllNamespaces ? undefined : namespace),
  });

  const loading = rolesQuery.isLoading;
  const forbidden = Boolean(rolesQuery.error) && isForbiddenError(rolesQuery.error);
  const error =
    rolesQuery.error && !isForbiddenError(rolesQuery.error)
      ? rolesQuery.error
      : undefined;

  const items = useMemo(() => {
    const rows = rolesQuery.data?.items ?? [];
    const name = filters.name.trim().toLowerCase();
    return rows
      .filter((it) => (name ? it.name.toLowerCase().includes(name) : true))
      .filter((it) => (scopeFilter.length === 0 ? true : scopeFilter.includes(it.scope)));
  }, [rolesQuery.data, filters.name, scopeFilter.join(',')]);

  const columns = useMemo<ResourceColumn<RoleItem>[]>(
    () => [
      {
        key: 'name',
        label: 'Name',
        sortValue: (item) => item.name,
        mobileRole: 'name',
        render: (item) => (
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <Link to={roleDetailPath(item)} className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate block">
                {item.name}
              </Link>
              {item.system && (
                <span className="text-xs text-amber-700 shrink-0" title="System role, read only">
                  System
                </span>
              )}
            </div>
          </div>
        ),
      },
      {
        key: 'scope',
        label: 'Scope',
        sortValue: (item) => (item.scope === 'cluster' ? 'Cluster' : item.namespace),
        mobileRole: 'meta',
        mobileLabel: 'Scope',
        render: (item) => (item.scope === 'cluster' ? 'Cluster' : item.namespace),
      },
      {
        key: 'rules',
        label: 'Rules',
        sortValue: (item) => item.rules?.length ?? 0,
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
        sortValue: (item) => (item.availableForAccess == null ? null : Number(item.availableForAccess)),
        mobileRole: 'meta',
        mobileLabel: 'Available',
        render: (item) => (
          <span
            className={
              item.availableForAccess === null
                ? 'text-stone-400'
                : item.availableForAccess
                  ? 'text-emerald-700'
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
        sortValue: (item) => item.usedBy?.length ?? 0,
        align: 'right',
        mobileRole: 'hidden',
        render: (item) => (
          <div
            className="flex items-center justify-end gap-1"
            title={
              item.usedByIncomplete
                ? 'The list of references is incomplete.'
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
        sortValue: (item) => (item.creationTimestamp ? new Date(item.creationTimestamp).getTime() : null),
        mobileRole: 'meta',
        mobileLabel: 'Age',
        render: (item) => (
          <TimeAgo age date={item.creationTimestamp} />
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
      addToast(`Role "${deleteTarget.name}" deleted`, 'success');
      setDeleteTarget(null);
      queryClient.invalidateQueries({ queryKey: ['roles'] });
      queryClient.invalidateQueries({ queryKey: ['clusterroles'] });
    } catch (e) {
      addToast(`Could not delete role: ${errText(e)}`, 'error');
    } finally {
      setDeleting(false);
    }
  };


  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Roles</h2>
          <p className="mt-1 text-sm text-stone-500">Kubernetes roles for sessions, jobs and cron jobs.</p>
        </div>
        <div className="mt-4 flex items-center gap-2 sm:mt-0">
          <CreateButton items={[{ label: 'Role', to: '/roles/create' }]} />
        </div>
      </div>

      <div className="mb-4">
        <ResourceFilter
          placeholder="Filter by role name"
          hideLabels
          selects={[
            {
              param: 'scope',
              label: 'Scope',
              options: [
                { value: 'namespace', label: 'Namespace' },
                { value: 'cluster', label: 'Cluster' },
              ],
            },
          ]}
        />
      </div>

      <ResourceTable
        paged
        rows={items}
        columns={columns}
        getRowKey={(it) => `${it.kind}:${it.namespace ?? ''}:${it.name}`}
        isLoading={loading}
        error={error}
        onRetry={() => {
          void rolesQuery.refetch();
        }}
        sortKey={sort.key}
        sortOrder={sort.order}
        onSort={toggleSort}
        ariaLabel="Roles and Cluster Roles"
        emptyState={
          forbidden ? (
            <EmptyState
              icon={<ShieldIcon />}
              title="No Roles"
              description="You do not have permission to view roles."
            />
          ) : (
            <EmptyState
              icon={<ShieldIcon />}
              title="No Roles"
              description={`Only Roles and ClusterRoles labelled ${KUBEADP_ROLE_LABEL_SELECTOR} are shown here. The label does not grant access.`}
            >
              <pre className="mt-4 text-left text-xs font-mono bg-stone-100 text-stone-700 rounded-lg p-3 overflow-x-auto max-w-xl mx-auto">
{`kubectl label role <name> -n <namespace> ${KUBEADP_ROLE_LABEL_SELECTOR}
kubectl label clusterrole <name> ${KUBEADP_ROLE_LABEL_SELECTOR}`}
              </pre>
            </EmptyState>
          )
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

function errText(e: unknown): string {
  if (typeof e === 'string') return e;
  if (e instanceof Error) return e.message;
  return 'unknown error';
}
