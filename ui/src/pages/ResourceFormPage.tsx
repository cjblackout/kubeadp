// Copyright Contributors to the kubeadp project

import { useState } from 'react';
import { useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { ErrorState } from '../components/ErrorState';
import { DetailSkeleton } from '../components/Skeleton';
import { useNamespace } from '../contexts/NamespaceContext';
import type { ResourceKindSpec } from './kinds/types';

/** Generic create and edit page driven solely by a ResourceKindSpec. */
export default function ResourceFormPage<T>({
  spec,
  mode,
}: {
  spec: ResourceKindSpec<T>;
  mode: 'create' | 'edit';
}) {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const params = useParams<Record<string, string>>();
  const { namespace: globalNamespace } = useNamespace();
  const [conflict, setConflict] = useState(false);

  const edit = spec.form.edit;
  const basePath = `/${spec.id}`;
  const namespace = params.namespace;
  const name = params[edit?.paramName ?? 'name'] ?? '';
  const isCluster = Boolean(edit?.isCluster && namespace === undefined);

  // When stickyConflict is enabled, the edit page owns its query and must not
  // refetch on window focus (a refetch could replace the form key and drop typed input).
  const query = useQuery({
    queryKey: edit
      ? edit.queryKey
        ? edit.queryKey(namespace, name, isCluster)
        : [spec.noun.replace(/\s+/g, ''), namespace, name]
      : ['noop'],
    queryFn: () => edit!.fetchOne(namespace, name, isCluster, globalNamespace),
    enabled: mode === 'edit' && Boolean(edit && name && (isCluster || namespace)),
    ...(edit?.stickyConflict
      ? { refetchOnWindowFocus: false, refetchOnReconnect: false, staleTime: Infinity, gcTime: 0 }
      : {}),
  });

  if (mode === 'create' || !edit) {
    return <>{spec.form.renderCreate({ navigate, searchParams })}</>;
  }
  if (query.isLoading) {
    return <DetailSkeleton />;
  }

  // In stickyConflict mode, a failed reload keeps the loaded object and typed input.
  if (edit.stickyConflict ? !query.data : query.isError || !query.data) {
    return (
      <ErrorState
        error={query.error}
        resource={spec.label}
        notFoundDetail={
          isCluster
            ? `This ${spec.noun} no longer exists.`
            : `The ${spec.noun} "${name}" in namespace "${namespace}" does not exist.`
        }
        breadcrumbs={[{ label: spec.title, to: basePath }, { label: name || '' }]}
        backTo={basePath}
        backLabel={spec.title}
        onRetry={() => void query.refetch()}
      />
    );
  }

  const form = spec.form.renderEdit!(query.data!, {
    navigate,
    namespace,
    name,
    isCluster,
    onConflict: () => setConflict(true),
  });
  if (!edit.stickyConflict) return <>{form}</>;

  return (
    <div className="space-y-4">
      {conflict && (
        <div
          role="alert"
          className="flex flex-col gap-3 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-800 sm:flex-row sm:items-center sm:justify-between"
        >
          <span>This {spec.noun} was modified by another user. Reload to load the current version.</span>
          <button
            type="button"
            onClick={() =>
              void query.refetch().then((r) => {
                if (!r.isError) setConflict(false);
              })
            }
            className="shrink-0 rounded-md border border-amber-400 bg-white px-3 py-1.5 font-medium text-amber-800 hover:bg-amber-100"
          >
            Reload
          </button>
        </div>
      )}
      {form}
    </div>
  );
}
