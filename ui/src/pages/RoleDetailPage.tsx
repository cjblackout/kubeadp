// Copyright Contributors to the kubeadp project
import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api from '../api/client';
import { ErrorState } from '../components/ErrorState';
import { DetailSkeleton } from '../components/Skeleton';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import RawButton from '../components/RawButton';
import { EditIconButton } from '../components/EditIconButton';
import { resourceToYaml } from '../lib/yaml';
import { roleUserPath } from '../utils/roleRoutes';
import { RoleRuleRows, describeRoleDeletion } from '../components/RoleRuleRows';
import { ActionIconButton, DeleteIconButton, RestartIcon } from '../components/ActionIconButtons';
import ResourceDetailPage, { DetailCard } from '../components/ResourceDetailPage';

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
      addToast(`Role "${name}" deleted`, 'success');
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

  if (!item) {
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

  const users = item.usedBy ?? [];
  const userList = (
    <ul className="divide-y divide-stone-100">
      {users.map((u) => (
        <li key={`${u.kind}-${u.namespace}-${u.name}`} className="px-5 py-3">
          <div className="flex items-center gap-2 text-sm">
            <span className="px-2 py-0.5 rounded-md text-xs font-medium bg-stone-100 text-stone-700">
              {u.kind}
            </span>
            <Link
              to={roleUserPath(u)}
              className="font-medium text-stone-800 hover:text-primary-600 transition-colors"
            >
              {u.name}
            </Link>
            <span className="text-xs text-stone-500">Namespace: <span className="font-mono">{u.namespace}</span></span>
          </div>
        </li>
      ))}
    </ul>
  );

  return (
    <ResourceDetailPage
      breadcrumbs={[{ label: 'Roles', to: '/roles' }, { label: item.name }]}
      title={item.name}
      titleBadges={
        <>
          <span className="px-2 py-0.5 rounded-md text-xs font-medium bg-stone-100 text-stone-700">
            {item.scope === 'cluster' ? 'Cluster Role' : 'Role'}
          </span>
          {item.system && (
            <span className="px-2 py-0.5 rounded-md text-xs font-medium bg-amber-100 text-amber-800">
              System
            </span>
          )}
        </>
      }
      namespace={!isCluster ? (item.namespace || globalNs) : undefined}
      actions={
        <>
          <ActionIconButton label="Refresh" onClick={() => refetch()}>
            <RestartIcon />
          </ActionIconButton>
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
          {!item.system && (
            <DeleteIconButton onClick={() => setDeleteOpen(true)} disabled={deleteMutation.isPending} />
          )}
        </>
      }
      deleteDialog={{
        open: deleteOpen,
        title: 'Delete Role',
        busy: deleteMutation.isPending,
        message: describeRoleDeletion(item),
        onConfirm: () => deleteMutation.mutate(),
        onCancel: () => setDeleteOpen(false),
      }}
    >
      <div className="p-6 space-y-6">
        <DetailCard
          title="Available for Access"
          action={
            <span
              className={`px-2.5 py-0.5 rounded-md text-xs font-medium ${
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
                  ? 'Not Available'
                  : 'Unknown'}
            </span>
          }
        >
          {item.availableError && <p className="text-xs text-stone-500">{item.availableError}</p>}
        </DetailCard>

        <DetailCard
          tone="white"
          title="Rules"
          action={
            <span className="text-xs text-stone-400">
              {item.rules.length} rule{item.rules.length === 1 ? '' : 's'}
            </span>
          }
        >
          <div className="p-2">
            <RoleRuleRows rules={item.rules} />
          </div>
        </DetailCard>

        <DetailCard
          tone="white"
          title="Used By"
          action={
            <span className="text-xs text-stone-400">
              {users.length}
              {item.usedByIncomplete ? '+' : ''} user{users.length === 1 ? '' : 's'}
            </span>
          }
        >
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
        </DetailCard>
      </div>
    </ResourceDetailPage>
  );
}

export default RoleDetailPage;
