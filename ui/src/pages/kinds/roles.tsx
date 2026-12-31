// Copyright Contributors to the kubeadp project

import { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, { isForbiddenError, type RoleItem } from '../../api/client';
import RoleForm from '../../components/RoleForm';
import { describeRoleDeletion } from '../../components/RoleRuleRows';
import { DetailSkeleton } from '../../components/Skeleton';
import TimeAgo from '../../components/TimeAgo';
import { useListParam } from '../../hooks/useFilterState';
import { KUBEADP_ROLE_LABEL_SELECTOR, roleDetailPath, roleEditPath } from '../../utils/roleRoutes';
import type { ResourceKindSpec } from './types';

function ShieldIcon() {
  return (
    <svg
      className="w-7 h-7 text-stone-400"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      aria-hidden="true"
    >
      <path
        strokeLinecap="round"
        strokeLinejoin="round"
        d="M12 3l7 3v5c0 4.5-3 8.5-7 10-4-1.5-7-5.5-7-10V6l7-3z"
      />
    </svg>
  );
}

function usedByText(item: RoleItem): string {
  return (item.usedBy ?? [])
    .map((u) => `${u.kind.toLowerCase()}/${u.name} (${u.namespace})`)
    .join(', ');
}

export const rolesKind: ResourceKindSpec<RoleItem> = {
  id: 'roles',
  label: 'Role',
  noun: 'role',
  title: 'Roles',
  subtitle: 'Kubernetes roles for sessions, jobs and cron jobs.',
  ariaLabel: 'Roles and Cluster Roles',
  filterPlaceholder: 'Filter by role name',
  hideFilterLabels: true,
  defaultSort: ['name', 'asc'],
  queryKey: 'roles',
  invalidateKeys: ['roles', 'clusterroles'],
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [scopeFilter] = useListParam('scope');
    const rolesQuery = useQuery({
      queryKey: ['roles', isAllNamespaces ? 'all' : namespace],
      queryFn: () => api.listAllRoles(isAllNamespaces ? undefined : namespace),
    });
    const forbidden = Boolean(rolesQuery.error) && isForbiddenError(rolesQuery.error);
    const rows = useMemo(() => {
      const name = filters.name.trim().toLowerCase();
      return (rolesQuery.data?.items ?? [])
        .filter((it) => (!name || it.name.toLowerCase().includes(name)))
        .filter((it) => (scopeFilter.length === 0 ? true : scopeFilter.includes(it.scope)));
    }, [rolesQuery.data, filters.name, scopeFilter.join(',')]);
    return {
      rows,
      isLoading: rolesQuery.isLoading,
      error: rolesQuery.error && !forbidden ? rolesQuery.error : null,
      forbidden,
      onRetry: () => void rolesQuery.refetch(),
      selects: [
        {
          param: 'scope',
          label: 'Scope',
          options: [
            { value: 'namespace', label: 'Namespace' },
            { value: 'cluster', label: 'Cluster' },
          ],
        },
      ],
    };
  },
  columns: () => [
    {
      key: 'name',
      label: 'Name',
      sortValue: (it) => it.name,
      mobileRole: 'name',
      render: (it) => (
        <div className="min-w-0 flex items-center gap-2">
          <Link
            to={roleDetailPath(it)}
            className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate block"
          >
            {it.name}
          </Link>
          {it.system && (
            <span className="text-xs text-amber-700 shrink-0" title="System role, read only">
              System
            </span>
          )}
        </div>
      ),
    },
    {
      key: 'scope',
      label: 'Scope',
      sortValue: (it) => (it.scope === 'cluster' ? 'Cluster' : it.namespace),
      mobileRole: 'meta',
      mobileLabel: 'Scope',
      render: (it) => (it.scope === 'cluster' ? 'Cluster' : it.namespace),
    },
    {
      key: 'rules',
      label: 'Rules',
      sortValue: (it) => it.rules?.length ?? 0,
      align: 'right',
      mobileRole: 'meta',
      mobileLabel: 'Rules',
      render: (it) => <span className="tabular-nums">{it.rules?.length ?? 0}</span>,
    },
    {
      key: 'available',
      label: 'Available for Access',
      sortValue: (it) => (it.availableForAccess == null ? null : Number(it.availableForAccess)),
      mobileRole: 'meta',
      mobileLabel: 'Available',
      render: (it) => (
        <span
          className={
            it.availableForAccess === null
              ? 'text-stone-400'
              : it.availableForAccess
                ? 'text-emerald-700'
                : 'text-stone-500'
          }
          title={it.availableError || undefined}
        >
          {it.availableForAccess === null ? '—' : it.availableForAccess ? 'Yes' : 'No'}
        </span>
      ),
    },
    {
      key: 'usedBy',
      label: 'Used By',
      sortValue: (it) => it.usedBy?.length ?? 0,
      align: 'right',
      mobileRole: 'hidden',
      render: (it) => (
        <div
          className="flex items-center justify-end gap-1"
          title={it.usedByIncomplete ? 'The list of references is incomplete.' : undefined}
        >
          <span className="tabular-nums text-stone-600">
            {it.usedBy?.length ?? 0}
            {it.usedByIncomplete ? '+' : ''}
          </span>
          {it.usedBy && it.usedBy.length > 0 && (
            <span
              className="hidden xl:inline text-xs text-stone-400 truncate max-w-[180px]"
              title={usedByText(it)}
            >
              {usedByText(it)}
            </span>
          )}
        </div>
      ),
    },
    {
      key: 'age',
      label: 'Age',
      sortValue: (it) => (it.creationTimestamp ? new Date(it.creationTimestamp).getTime() : null),
      mobileRole: 'meta',
      mobileLabel: 'Age',
      render: (it) => <TimeAgo age date={it.creationTimestamp} />,
    },
  ],
  getRowKey: (it) => `${it.kind}:${it.namespace ?? ''}:${it.name}`,
  getName: (it) => it.name,
  editPath: roleEditPath,
  editTitle: 'Edit role',
  hideEdit: (it) => Boolean(it.system),
  deleteOne: (it) =>
    it.scope === 'cluster' ? api.deleteClusterRole(it.name) : api.deleteRole(it.namespace!, it.name),
  deleteActionTitle: 'Delete role',
  deleteDisabled: (it) => Boolean(it.system),
  deleteMessage: describeRoleDeletion,
  deleteErrorPrefix: 'Could not delete role: ',
  empty: {
    icon: <ShieldIcon />,
    title: 'No Roles',
    forbidden: 'You do not have permission to view roles.',
    description: `Only Roles and ClusterRoles labelled ${KUBEADP_ROLE_LABEL_SELECTOR} are shown here. The label does not grant access.`,
    children: (
      <pre className="mt-4 text-left text-xs font-mono bg-stone-100 text-stone-700 rounded-lg p-3 overflow-x-auto max-w-xl mx-auto">
        {`kubectl label role <name> -n <namespace> ${KUBEADP_ROLE_LABEL_SELECTOR}\nkubectl label clusterrole <name> ${KUBEADP_ROLE_LABEL_SELECTOR}`}
      </pre>
    ),
  },
  form: {
    renderCreate: ({ navigate, searchParams }) => (
      <RoleForm
        mode="create"
        namespace={searchParams.get('namespace') || undefined}
        onSuccess={(it) => navigate(roleDetailPath(it))}
        onCancel={() => navigate('/roles')}
      />
    ),
    renderEdit: (data, { navigate, namespace, name, isCluster, onConflict }) => {
      const backTo = isCluster ? `/roles/cluster/${name}` : `/roles/${namespace}/${name}`;
      return (
        <RoleForm
          mode="edit"
          initial={data}
          key={data.resourceVersion}
          onConflict={onConflict}
          onSuccess={() => navigate(backTo)}
          onCancel={() => navigate(backTo)}
        />
      );
    },
    edit: {
      isCluster: true,
      stickyConflict: true,
      conflictMessage: 'This role was modified by another user. Reload to load the current version.',
      queryKey: (ns, name, isCluster) => ['role-edit', isCluster ? 'cluster' : ns, name],
      fetchOne: (ns, name, isCluster, globalNs) =>
        isCluster ? api.getClusterRole(name, globalNs) : api.getRole(ns!, name),
      notFoundDetail: () => 'This role no longer exists.',
      errorBackTo: (ns, name, isCluster) =>
        isCluster ? `/roles/cluster/${name}` : `/roles/${ns}/${name}`,
      errorBackLabel: 'Role',
      errorBreadcrumbs: () => [{ label: 'Roles', to: '/roles' }],
      loadingView: (
        <div className="rounded-xl border border-stone-200 bg-white">
          <DetailSkeleton />
        </div>
      ),
    },
  },
};
