// Copyright Contributors to the kubeadp project
import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { type RoleItem } from '../api/client';
import Breadcrumbs from '../components/Breadcrumbs';
import { ErrorState } from '../components/ErrorState';
import { DetailSkeleton } from '../components/Skeleton';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import RawButton from '../components/RawButton';
import { EditIconButton } from '../components/EditIconButton';
import { resourceToYaml } from '../lib/yaml';
import ConfirmDialog from '../components/ConfirmDialog';
import { roleUserPath } from '../utils/roleRoutes';
import { RoleRuleRows, describeRoleDeletion } from '../components/RoleRuleRows';

function RoleDetailPage() {
  const { namespace, name = '' } = useParams<{ namespace: string; name: string }>();
  const isCluster = namespace === undefined;
  const { namespace: globalNs, isAllNamespaces } = useNamespace();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [deleteOpen, setDeleteOpen] = useState(false);

  const queryNs = isCluster && !isAllNamespaces ? globalNs : undefined;
  const { data: item, isLoading, error, refetch } = useQuery({
    queryKey: ['role', isCluster ? 'cluster' : namespace, name],
    queryFn: () =>
      isCluster ? api.getClusterRole(name, queryNs) : api.getRole(namespace!, name),
    refetchInterval: 5000,
    enabled: name.length > 0,
  });

  const deleteMutation = useMutation({
    mutationFn: () =>
      isCluster ? api.deleteClusterRole(name) : api.deleteRole(namespace!, name),
    onSuccess: () => {
      setDeleteOpen(false);
      queryClient.invalidateQueries({ queryKey: ['roles'] });
      queryClient.invalidateQueries({ queryKey: ['clusterroles'] });
      addToast(`Deleted role "${name}".`, 'success');
      navigate('/roles');
    },
    onError: (e: Error) => addToast(`Could not delete role: ${e.message}`, 'error'),
  });

  if (isLoading) {
    return (
      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        <DetailSkeleton />
      </div>
    );
  }

  if (error || !item) {
    return (
      <ErrorState
        error={error}
        resource="Role"
        notFoundDetail={`Role "${name}" not found.`}
        breadcrumbs={[{ label: 'Roles', to: '/roles' }, { label: name }]}
        backTo="/roles"
        backLabel="Roles"
      />
    );
  }

  const scopeLabel = item.scope === 'cluster' ? 'Cluster' : item.namespace || globalNs;
  const users = item.usedBy ?? [];
  const userList = (
    <ul className="divide-y divide-stone-100">
      {users.map((u) => (
        <li key={`${u.kind}-${u.namespace}-${u.name}`} className="px-5 py-3">
          <div className="flex items-center gap-2 text-sm">
            <span className="px-2 py-0.5 rounded-full text-xs font-medium bg-stone-100 text-stone-700">
              {u.kind}
            </span>
            <Link
              to={roleUserPath(u)}
              className="font-medium text-stone-800 hover:text-brand-600 transition-colors"
            >
              {u.name}
            </Link>
            <span className="text-xs text-stone-400 font-mono">{u.namespace}</span>
          </div>
        </li>
      ))}
    </ul>
  );

  return (
    <div className="animate-fade-in">
      <Breadcrumbs
        items={[
          { label: 'Roles', to: '/roles' },
          ...(isCluster ? [] : [{ label: item.namespace || globalNs, isNamespace: true }]),
          { label: item.name },
        ]}
      />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900 break-words">
                  {item.name}
                </h2>
                <span className="px-2 py-0.5 rounded-full text-xs font-medium bg-stone-100 text-stone-700">
                  {item.scope === 'cluster' ? 'Cluster Role' : 'Role'}
                </span>
                {item.system && (
                  <span className="px-2 py-0.5 rounded-full text-xs font-medium bg-amber-100 text-amber-800">
                    System
                  </span>
                )}
              </div>
              <p className="text-xs text-stone-400 mt-1 font-mono break-words">
                {scopeLabel} · {item.rules.length} rule{item.rules.length === 1 ? '' : 's'} ·{' '}
                {users.length}
                {item.usedByIncomplete ? '+' : ''} user{users.length === 1 ? '' : 's'}
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
              <button
                type="button"
                onClick={() => refetch()}
                className="px-3 py-1.5 text-xs font-medium text-stone-700 bg-white border border-stone-200 hover:bg-stone-50 rounded-lg transition-colors"
              >
                Refresh
              </button>
              {!item.system && (
                <button
                  type="button"
                  onClick={() => setDeleteOpen(true)}
                  disabled={deleteMutation.isPending}
                  className="px-3 py-1.5 text-xs font-medium text-rose-700 bg-rose-50 hover:bg-rose-100 rounded-lg transition-colors disabled:opacity-50"
                >
                  {deleteMutation.isPending ? 'Deleting...' : 'Delete'}
                </button>
              )}
              <RawButton
                queryKey={['role', isCluster ? 'cluster' : namespace, name]}
                loadYaml={() =>
                  resourceToYaml(item.object ?? {
                    apiVersion: 'rbac.authorization.k8s.io/v1',
                    kind: item.kind,
                    metadata: { name: item.name, ...(item.namespace ? { namespace: item.namespace } : {}) },
                    rules: item.rules,
                  })
                }
                resource="Role"
                subtitle={`${item.kind === 'ClusterRole' ? 'Cluster' : item.namespace}/${item.name}`}
              />
              {!item.system && <EditIconButton to={`/roles/${isCluster ? 'cluster' : item.namespace}/${item.name}/edit`} />}
            </div>
          </div>
        </div>

        <div className="p-6 space-y-6">
          {/* Available for Access */}
          <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
            <div className="flex items-center justify-between">
              <h3 className="font-display text-sm font-semibold text-stone-800">
                Available for Access
              </h3>
              <span
                className={`px-2.5 py-0.5 rounded-full text-xs font-medium ${
                  item.availableForAccess === true
                    ? 'bg-emerald-100 text-emerald-700'
                    : item.availableForAccess === false
                      ? 'bg-stone-200 text-stone-600'
                      : 'bg-amber-100 text-amber-800'
                }`}
              >
                {item.availableForAccess === true
                  ? 'Available'
                  : item.availableForAccess === false
                    ? 'Not available'
                    : 'Unknown'}
              </span>
            </div>
            {item.availableError && (
              <p className="text-xs text-stone-500 mt-2">{item.availableError}</p>
            )}
            <p className="text-xs text-stone-500 mt-2">
              {item.availableForAccess
                ? 'Sessions, jobs and cron jobs can request this role.'
                : 'Sessions, jobs and cron jobs cannot request this role yet.'}
            </p>
          </div>

          {/* Rules */}
          <div className="bg-white rounded-xl border border-stone-200 overflow-hidden shadow-card">
            <div className="px-5 py-4 border-b border-stone-100 flex items-center justify-between">
              <h3 className="font-display text-sm font-semibold text-stone-800">Rules</h3>
              <span className="text-xs text-stone-400">
                {item.rules.length} rule{item.rules.length === 1 ? '' : 's'}
              </span>
            </div>
            <div className="p-2">
              <RoleRuleRows rules={item.rules} />
            </div>
          </div>

          {/* Used By */}
          <div className="bg-white rounded-xl border border-stone-200 overflow-hidden shadow-card">
            <div className="px-5 py-4 border-b border-stone-100 flex items-center justify-between">
              <h3 className="font-display text-sm font-semibold text-stone-800">Used By</h3>
              <span className="text-xs text-stone-400">
                {users.length}
                {item.usedByIncomplete ? '+' : ''} user{users.length === 1 ? '' : 's'}
              </span>
            </div>
            {item.usedByIncomplete ? (
              <div className="p-5 space-y-3">
                <p className="text-sm text-amber-700">
                  The list of users of this role is incomplete; more may reference it.
                </p>
                {users.length === 0 ? null : userList}
              </div>
            ) : users.length === 0 ? (
              <p className="px-5 py-6 text-sm text-stone-500">
                No session, job or cron job references this role.
              </p>
            ) : (
              userList
            )}
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={deleteOpen}
        title="Delete Role"
        variant="danger"
        confirmLabel="Delete"
        busy={deleteMutation.isPending}
        message={describeRoleDeletion(item)}
        onConfirm={() => deleteMutation.mutate()}
        onCancel={() => setDeleteOpen(false)}
      />
    </div>
  );
}

export default RoleDetailPage;
