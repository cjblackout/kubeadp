// Copyright Contributors to the kubeadp project

import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useLocation, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useHashTab } from '../hooks/useHashTab';
import Breadcrumbs from '../components/Breadcrumbs';
import FactChip from '../components/FactChip';
import ConfirmDialog from '../components/ConfirmDialog';
import ConditionsSection from '../components/ConditionsSection';
import { DetailSkeleton } from '../components/Skeleton';
import { ErrorState } from '../components/ErrorState';
import RawButton from '../components/RawButton';
import { DisplayName } from '../components/DisplayName';
import { EditIconButton } from '../components/EditIconButton';
import { DeleteIconButton } from '../components/ActionIconButtons';
import type { DetailContext, DetailSummaryEntry, ResourceDetailKindSpec } from './kinds/types';

function SummaryGrid<T>({ entries, ctx }: { entries: DetailSummaryEntry<T>[]; ctx: DetailContext<T> }) {
  return (
    <dl className="grid grid-cols-2 gap-x-6 gap-y-4">
      {entries.map((e) => (
        <div key={e.label} className={e.span === 2 ? 'col-span-2' : undefined}>
          <dt className="text-xs text-stone-400">{e.label}</dt>
          <dd className="mt-1 text-sm text-stone-700 break-words">{e.value(ctx)}</dd>
        </div>
      ))}
    </dl>
  );
}

export default function ResourceDetailPage<T>({ spec }: { spec: ResourceDetailKindSpec<T> }) {
  const detail = spec.detail;
  const params = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: globalNs, isAllNamespaces } = useNamespace();
  const [deleteOpen, setDeleteOpen] = useState(false);

  const isCluster = Boolean(detail.isCluster) && params.namespace === undefined;
  const namespace = detail.fixed ? undefined : params.namespace;
  const name = detail.fixed ? '' : (params.name ?? '');

  const tabIds = useMemo(() => (detail.tabs ?? []).map((t) => t.id), [detail.tabs]);
  const [activeTab, setActiveTab] = useHashTab(tabIds.length ? tabIds : ['overview'], 'overview');
  const { pathname: locPath, search: locSearch } = useLocation();
  const extras = detail.useExtras?.(namespace, name, isCluster);

  // A kind may choose its initial tab from the address (e.g. an agent opened
  // with ?session=...), keeping the hash and the opened tab in sync.
  const didInit = useRef(false);
  useEffect(() => {
    if (didInit.current) return;
    didInit.current = true;
    const init = detail.initialTab?.(new URLSearchParams(locSearch));
    if (init && init !== activeTab && tabIds.includes(init as never)) {
      setActiveTab(init);
      window.history.replaceState(null, '', `${locPath}${locSearch}#${init}`);
    }
    // Mount only: the address (search) does not change for a page reload.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const deleteMutation = useMutation({
    mutationFn: () => (detail.deleteOne ? detail.deleteOne(namespace, name, isCluster) : Promise.resolve()),
    onSuccess: () => {
      setDeleteOpen(false);
      if (item && detail.deleteToastMessage) addToast(detail.deleteToastMessage(item), 'success');
      const toInvalidate = Array.isArray(detail.deleteInvalidate)
        ? detail.deleteInvalidate
        : detail.deleteInvalidate?.(namespace, name, isCluster);
      toInvalidate?.forEach((k) => queryClient.invalidateQueries({ queryKey: [k] }));
      if (detail.deleteNavigate) navigate(detail.deleteNavigate);
    },
    onError: (err: Error) => {
      addToast(`${detail.deleteErrorPrefix ?? `Failed to delete ${spec.noun}: `}${err.message}`, 'error');
    },
  });

  const deleting = deleteMutation.isPending || deleteMutation.isSuccess;
  const query = useQuery({
    queryKey: detail.queryKey(namespace, name, isCluster),
    queryFn: () => detail.load(namespace, name, isCluster, globalNs, isAllNamespaces),
    enabled: (detail.enabled ? detail.enabled(namespace, name, isCluster) : detail.fixed || !!name) && !deleteMutation.isSuccess,
    refetchInterval: (q) =>
      deleting ? false : typeof detail.refetchInterval === 'function' ? detail.refetchInterval(q) : detail.refetchInterval ?? false,
  });
  const { data: item, isLoading, error, refetch } = query;

  if (isLoading && !item) {
    return <DetailSkeleton />;
  }

  if (deleting) {
    return (
      <div className="animate-fade-in">
        <Breadcrumbs items={detail.breadcrumbs(detail.fixed ? '' : name)} />
        <div className="bg-white rounded-xl overflow-hidden shadow-card flex items-center justify-center gap-2 py-16 text-stone-500">
          <span
            className="inline-block h-4 w-4 animate-spin rounded-full border-2 border-stone-300 border-t-primary-600"
            aria-hidden
          />
          <span>{(detail.deletingLabel ?? `Deleting ${spec.noun}...`)}</span>
        </div>
      </div>
    );
  }

  const ctx: DetailContext<T> = {
    item: item as T,
    namespace,
    name,
    isCluster,
    globalNs,
    isAllNamespaces,
    activeTab,
    extras,
    navigate,
    addToast,
    refetch,
    invalidate: () => {
      queryClient.invalidateQueries({ queryKey: detail.queryKey(namespace, name, isCluster) });
      const toInvalidate = Array.isArray(detail.deleteInvalidate)
        ? detail.deleteInvalidate
        : detail.deleteInvalidate?.(namespace, name, isCluster);
      toInvalidate?.forEach((k) => queryClient.invalidateQueries({ queryKey: [k] }));
    },
    openDelete: () => setDeleteOpen(true),
    setActiveTab,
  };

  const notFound = Boolean(error) || !item;
  if (notFound) {
    const status = (error as { status?: number } | null)?.status;
    if (detail.renderNotFound && (detail.renderNotFoundAlways || status === 404)) {
      return (
        <div className="animate-fade-in">
          <Breadcrumbs items={detail.breadcrumbs(name)} />
          {detail.renderNotFound(ctx, error)}
        </div>
      );
    }
    return (
      <ErrorState
        error={error}
        resource={detail.notFoundResource}
        notFoundDetail={detail.notFoundDetail(name, namespace, isCluster)}
        breadcrumbs={detail.breadcrumbs(name)}
        backTo={detail.backTo}
        backLabel={detail.backLabel}
        onRetry={() => refetch()}
      />
    );
  }

  const display = (detail.getDisplayName ? detail.getDisplayName(item) : undefined) ?? detail.getName(item);
  const itemCtx = { ...ctx };

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={detail.breadcrumbs(display)} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900 break-words">
                  <DisplayName name={detail.getName(item)} displayName={detail.getDisplayName?.(item)} />
                </h2>
                {detail.headerBadgesFirst ? detail.badges?.(itemCtx) : detail.status?.(itemCtx)}
                {detail.headerBadgesFirst ? detail.status?.(itemCtx) : detail.badges?.(itemCtx)}
              </div>
              {(() => {
                const chip = detail.namespaceChip;
                if (!chip) return null;
                const value = chip(itemCtx);
                return value != null ? (
                  <div className="mt-1.5">
                    <FactChip label="Namespace">{value}</FactChip>
                  </div>
                ) : null;
              })()}
              {detail.blocking?.(itemCtx)}
            </div>
            <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
              {detail.actionButtons?.(itemCtx)}
              <RawButton
                queryKey={detail.raw.queryKey(namespace, name, isCluster)}
                loadYaml={() => detail.raw.loadYaml(namespace, name, item)}
                resource={detail.raw.resource}
                subtitle={detail.raw.subtitle(namespace, name)}
              />
              {detail.editPath && !detail.hideEdit?.(itemCtx) && (
                <EditIconButton to={detail.editPath(itemCtx)} />
              )}
              {detail.editButton?.(itemCtx)}
              {detail.deleteOne && !detail.hideDelete?.(itemCtx) && (
                <DeleteIconButton onClick={() => setDeleteOpen(true)} disabled={deleteMutation.isPending} />
              )}
            </div>
          </div>
        </div>

        {detail.tabs && detail.tabs.length > 0 && (
          <div className="tabbar">
            <nav className="tabbar-nav" aria-label="Tabs">
              {detail.tabs
                .filter((tab) => !tab.hidden?.(itemCtx))
                .map((tab) => {
                  const isActive = activeTab === tab.id;
                  const count = tab.count?.(itemCtx);
                  return (
                    <button
                      key={tab.id}
                      onClick={() => setActiveTab(tab.id)}
                      className={`tab ${isActive ? 'tab-active' : 'tab-idle'}`}
                    >
                      <span className={isActive ? 'text-primary-600' : 'text-stone-400'}>{tab.icon}</span>
                      {tab.label}
                      {count !== undefined && count > 0 && (
                        <span
                          className={`text-[10px] px-1.5 py-0.5 rounded-full font-medium ${
                            isActive ? 'bg-primary-100 text-primary-600' : 'bg-stone-200 text-stone-700'
                          }`}
                        >
                          {count}
                        </span>
                      )}
                    </button>
                  );
                })}
            </nav>
          </div>
        )}

        {activeTab === 'overview' || !detail.tabs?.length ? (
          <div className="px-6 py-5 space-y-6">
            {detail.renderOverview ? (
              detail.renderOverview(itemCtx)
            ) : (
              <>
                {detail.summary && <SummaryGrid entries={detail.summary(itemCtx)} ctx={itemCtx} />}
                {detail.conditions && <ConditionsSection conditions={detail.conditions(itemCtx)} />}
                {detail.events?.(itemCtx)}
              </>
            )}
          </div>
        ) : (
          <div data-testid="detail-tab-content" className={detail.tabs?.find((t) => t.id === activeTab)?.padding}>
            {detail.tabs?.find((t) => t.id === activeTab)?.render(itemCtx)}
          </div>
        )}
      </div>

      {detail.deleteOne && (
        <ConfirmDialog
          open={deleteOpen}
          title={detail.deleteTitle ?? `Delete ${spec.label}`}
          message={detail.deleteMessage?.(itemCtx)}
          confirmLabel="Delete"
          variant="danger"
          busy={deleteMutation.isPending}
          error={deleteMutation.error ? (deleteMutation.error as Error).message : null}
          onConfirm={() => deleteMutation.mutate()}
          onCancel={() => setDeleteOpen(false)}
        />
      )}
      {detail.dialogs?.(itemCtx)}
    </div>
  );
}
