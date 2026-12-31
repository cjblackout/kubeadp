// Copyright Contributors to the kubeadp project

import { useMemo, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useBatchSelection, type BatchAction } from '../components/BatchSelection';
import ConfirmDialog from '../components/ConfirmDialog';
import CreateButton from '../components/CreateButton';
import EmptyState from '../components/EmptyState';
import ResourceFilter from '../components/ResourceFilter';
import ResourceTable, { EditActionIcon, PAGE_SIZE_OPTIONS, RowActionButton, RowActionLink } from '../components/ResourceTable';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import { usePendingRows } from '../hooks/usePendingRows';
import { useKindList } from './kinds/useKindList';
import type { KindAction, ResourceKindSpec } from './kinds/types';

/** Generic list page driven solely by a ResourceKindSpec. */
export default function ResourceListPage<T>({ spec }: { spec: ResourceKindSpec<T> }) {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [filters] = useFilterState();
  const [sort, toggleSort] = useSortState(spec.defaultSort[0], spec.defaultSort[1]);
  const [pending, setPending] = useState<{ action: KindAction<T>; row: T } | null>(null);

  const list = useKindList(spec, namespace, isAllNamespaces, filters, sort);
  const columns = useMemo(() => spec.columns(list.rows, isAllNamespaces), [spec, list.rows, isAllNamespaces]);
  const invalidate = () => (spec.invalidateKeys ?? [spec.queryKey]).forEach((k) => void queryClient.invalidateQueries({ queryKey: [k] }));

  const rowPending = usePendingRows([`action-${spec.id}`], ({ row }: { row: T }) => spec.getRowKey(row));
  const exec = useMutation({
    mutationKey: [`action-${spec.id}`],
    mutationFn: ({ action, row }: { action: KindAction<T>; row: T }) => action.run(row),
    onSuccess: (result, { action, row }) => {
      const custom = action.toast?.(result, row);
      if (custom) addToast(custom.text, custom.tone);
      else addToast(`${spec.label} "${spec.getName(row)}" ${action.done}`, 'success');
      invalidate();
    },
    onError: (err: unknown, { action }) => {
      const msg = typeof err === 'string' ? err : err instanceof Error ? err.message : 'unknown error';
      addToast(`Failed to ${typeof action.label === 'string' ? action.label.toLowerCase() : action.id} ${spec.noun}: ${msg}`, 'error');
    },
    onSettled: (_res, _err, { row }) => setPending((open) => (open && spec.getRowKey(open.row) === spec.getRowKey(row) ? null : open)),
  });

  const batchActions = useMemo<BatchAction<T>[]>(
    () =>
      spec.actions
        .filter((a) => a.batch)
        .map((a) => ({
          label: typeof a.label === 'string' ? a.label : a.id,
          done: a.done,
          run: a.run,
          warning: typeof a.batch === 'object' ? a.batch.warning : undefined,
          danger: a.variant === 'danger',
        })),
    [spec.actions],
  );

  const selection = useBatchSelection({
    noun: spec.noun,
    rows: list.rows,
    keyOf: spec.getRowKey,
    nameOf: spec.getSelectionName ?? spec.getName,
    actions: batchActions,
    view: JSON.stringify([isAllNamespaces, namespace, list.selectionView, filters]),
    complete: spec.selectionComplete ? spec.selectionComplete(list.pagination, list.rows) : true,
    onDone: invalidate,
  });

  const empty = list.forbidden && spec.empty.forbidden
    ? <EmptyState icon={spec.empty.icon} title={spec.empty.title} description={spec.empty.forbidden} />
    : list.filtered && spec.empty.filteredDescription
      ? <EmptyState icon={spec.empty.icon} title={spec.empty.title} description={spec.empty.filteredDescription} />
      : <EmptyState icon={spec.empty.icon} title={spec.empty.title} description={spec.empty.description} link={spec.empty.link}>{spec.empty.children}</EmptyState>;

  const rowActions = (row: T) => {
    const name = spec.getName(row);
    const editPath = spec.editPath?.(row);
    return (
      <>
        {editPath && !spec.hideEdit?.(row) && (
          <RowActionLink to={editPath} title={`Edit ${name}`}><EditActionIcon /></RowActionLink>
        )}
        {spec.actions.filter((a) => !a.when || a.when(row)).map((action) => {
          const label = typeof action.label === 'function' ? action.label(row) : action.label;
          const variant = typeof action.variant === 'function' ? action.variant(row) : action.variant;
          const icon = typeof action.icon === 'function' ? action.icon(row) : action.icon;
          return (
            <RowActionButton
              key={action.id}
              variant={variant}
              title={`${label} ${name}`}
              disabled={action.disabled?.(row) || rowPending(spec.getRowKey(row))}
              onClick={() => (action.confirm ? setPending({ action, row }) : exec.mutate({ action, row }))}
            >
              {icon}
            </RowActionButton>
          );
        })}
      </>
    );
  };

  const confirm = pending?.action.confirm;
  const confirmLabel = pending ? (typeof pending.action.label === 'function' ? pending.action.label(pending.row) : pending.action.label) : '';
  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">{spec.title}</h2>
          <p className="mt-1 text-sm text-stone-500">{spec.subtitle}</p>
        </div>
        <div className="mt-4 flex items-center gap-2 sm:mt-0">
          <CreateButton items={[{ label: spec.label, to: `/${spec.id}/create` }]} />
          {batchActions.length > 0 && selection.toggle}
        </div>
      </div>

      <div className="mb-4"><ResourceFilter placeholder={spec.filterPlaceholder} selects={list.selects} /></div>

      <ResourceTable
        rows={list.rows}
        columns={columns}
        getRowKey={spec.getRowKey}
        isLoading={list.isLoading}
        error={list.error as Error | null}
        errorTitle={`Error loading ${spec.noun}s`}
        onRetry={list.onRetry}
        sortKey={sort.key}
        sortOrder={sort.order}
        onSort={(key) => { toggleSort(key); list.onSortChange?.(); }}
        serverSort={spec.source.mode === 'server'}
        ariaLabel={spec.title}
        paged={spec.source.mode === 'server' ? undefined : true}
        {...(batchActions.length > 0 ? selection.table : {})}
        emptyState={empty}
        rowActions={rowActions}
        pagination={
          list.pagination
            ? { page: list.page, pageSize: list.pageSize, totalCount: list.pagination.totalCount, hasMore: list.pagination.hasMore, onPageChange: list.onPageChange, onPageSizeChange: list.onPageSizeChange, pageSizeOptions: PAGE_SIZE_OPTIONS }
            : undefined
        }
      />

      {batchActions.length > 0 && selection.dialog}
      <ConfirmDialog
        open={pending !== null}
        title={confirm?.title ?? `${confirmLabel} ${spec.label}`}
        message={
          pending
            ? confirm?.message
              ? confirm.message(pending.row)
              : `${confirmLabel} ${spec.noun} "${spec.getName(pending.row)}"? ${confirm?.effect ?? 'This action cannot be undone.'}`
            : ''
        }
        confirmLabel={confirmLabel}
        variant={confirm?.variant ?? (pending?.action.variant === 'danger' ? 'danger' : 'warning')}
        busy={exec.isPending}
        onConfirm={() => pending && exec.mutate(pending)}
        onCancel={() => setPending(null)}
      />
    </div>
  );
}
