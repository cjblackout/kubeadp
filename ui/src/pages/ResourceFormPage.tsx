// Copyright Contributors to the kubeadp project

import { useState } from 'react';
import { useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { ErrorState } from '../components/ErrorState';
import { DetailSkeleton } from '../components/Skeleton';
import { useNamespace } from '../contexts/NamespaceContext';
import { RESOURCE_KINDS, type ResourceKindId, type ResourceKindSpec } from './resourceKinds';

/** Single generic create and edit page driven by RESOURCE_KINDS. */
export default function ResourceFormPage({ kind, mode }: { kind: ResourceKindId; mode: 'create' | 'edit' }) {
  const spec = RESOURCE_KINDS[kind] as ResourceKindSpec<unknown>;
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const params = useParams<Record<string, string>>();
  const { namespace: globalNamespace } = useNamespace();
  const [conflict, setConflict] = useState(false);

  const edit = spec.form.edit;
  const basePath = spec.basePath ?? `/${spec.id}`;
  const namespace = params.namespace;
  const name = params[edit?.paramName ?? 'name'] ?? '';
  const isCluster = Boolean(edit?.isCluster && namespace === undefined);

  const query = useQuery({
    queryKey: edit ? (edit.queryKey ? edit.queryKey(namespace, name, isCluster) : [spec.editQueryKey ?? spec.queryKey, namespace, name]) : ['noop'],
    queryFn: () => edit!.fetchOne(namespace, name, isCluster, globalNamespace),
    enabled: mode === 'edit' && Boolean(edit && name && (isCluster || namespace)),
    ...(edit?.stickyConflict ? { refetchOnWindowFocus: false, refetchOnReconnect: false, staleTime: Infinity, gcTime: 0 } : {}),
  });

  if (mode === 'create' || !edit) return <>{spec.form.renderCreate({ navigate, searchParams })}</>;
  if (query.isLoading) return edit.loadingView ? <>{edit.loadingView}</> : <DetailSkeleton />;

  if (edit.stickyConflict ? !query.data : query.isError || !query.data) {
    return (
      <ErrorState
        error={query.error}
        resource={spec.label}
        notFoundDetail={edit.notFoundDetail ? edit.notFoundDetail(name, namespace) : `The ${edit.notFoundNoun ?? spec.noun} "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={edit.errorBreadcrumbs ? edit.errorBreadcrumbs(name) : [{ label: spec.title, to: basePath }, { label: name || '' }]}
        backTo={edit.errorBackTo ? edit.errorBackTo(namespace, name, isCluster) : basePath}
        backLabel={edit.errorBackLabel ?? spec.title}
        onRetry={edit.retryOnError ? () => void query.refetch() : undefined}
      />
    );
  }

  const form = spec.form.renderEdit!(query.data, { navigate, namespace, name, isCluster, onConflict: () => setConflict(true) });
  if (!edit.stickyConflict) return <>{form}</>;

  return (
    <div className="space-y-4">
      {conflict && (
        <div role="alert" className="flex flex-col gap-3 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-800 sm:flex-row sm:items-center sm:justify-between">
          <span>This role was modified by another user. Reload to load the current version.</span>
          <button
            type="button"
            onClick={() => void query.refetch().then((r) => { if (!r.isError) setConflict(false); })}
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
