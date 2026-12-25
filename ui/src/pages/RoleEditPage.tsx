// Copyright Contributors to the kubeadp project
import { useState } from 'react';
import { useParams, useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import RoleForm from '../components/RoleForm';
import { DetailSkeleton } from '../components/Skeleton';
import { ErrorState } from '../components/ErrorState';

export default function RoleEditPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const { namespace: globalNamespace } = useNamespace();
  const navigate = useNavigate();
  const isCluster = namespace === undefined;
  const [conflict, setConflict] = useState(false);

  const backTo = isCluster
    ? `/roles/cluster/${name}`
    : `/roles/${namespace}/${name}`;

  // The edit page owns its query: it must not refetch when the window regains
  // focus (a refetch would change the form's key and throw away typed input)
  // and must not be replaced by the detail page's ['role', ...] query or its
  // invalidations. Only the Reload button refetches.
  const query = useQuery({
    queryKey: ['role-edit', isCluster ? 'cluster' : namespace, name],
    queryFn: () =>
      isCluster
        ? api.getClusterRole(name!, globalNamespace)
        : api.getRole(namespace!, name!),
    enabled: !!name,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    staleTime: Infinity,
  });

  if (query.isLoading) {
    return (
      <div className="rounded-xl border border-stone-200 bg-white">
        <DetailSkeleton />
      </div>
    );
  }

  if (query.isError || !query.data) {
    return (
      <ErrorState
        error={query.error}
        resource="Role"
        notFoundDetail="This role no longer exists."
        breadcrumbs={[{ label: 'Roles', to: '/roles' }]}
        backTo={backTo}
        backLabel="Role"
      />
    );
  }

  return (
    <div className="space-y-4">
      {conflict && (
        <div
          role="alert"
          className="flex flex-col gap-3 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-800 sm:flex-row sm:items-center sm:justify-between"
        >
          <span>This role was changed while you were editing it. Reload to continue from the latest version.</span>
          <button
            type="button"
            onClick={() => {
              // On a failed reload the conflict stays visible.
              void query.refetch().then(() => setConflict(false));
            }}
            className="shrink-0 rounded-md border border-amber-400 bg-white px-3 py-1.5 font-medium text-amber-800 hover:bg-amber-100"
          >
            Reload
          </button>
        </div>
      )}
      <RoleForm
        mode="edit"
        initial={query.data}
        key={query.data.resourceVersion}
        onConflict={() => setConflict(true)}
        onSuccess={() => navigate(backTo)}
        onCancel={() => navigate(backTo)}
      />
    </div>
  );
}
