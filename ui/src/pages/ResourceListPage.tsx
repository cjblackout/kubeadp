// Copyright Contributors to the kubeadp project

import { useMemo, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { PauseIcon, PlayIcon } from '../components/ActionIconButtons';
import { useBatchSelection } from '../components/BatchSelection';
import ConfirmDialog from '../components/ConfirmDialog';
import CreateButton from '../components/CreateButton';
import EmptyState from '../components/EmptyState';
import ResourceFilter from '../components/ResourceFilter';
import ResourceTable, {
  DeleteActionIcon,
  EditActionIcon,
  PAGE_SIZE_OPTIONS,
  RowActionButton,
  RowActionLink,
} from '../components/ResourceTable';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import type { ResourceKindSpec } from './kinds/types';

/** Generic list page driven solely by a ResourceKindSpec. */
export default function ResourceListPage<T>({ spec }: { spec: ResourceKindSpec<T> }) {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [filters] = useFilterState();
  const [sort, toggleSort] = useSortState(spec.defaultSort[0], spec.defaultSort[1]);
  const [deleteTarget, setDeleteTarget] = useState<T | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [suspendPending, setSuspendPending] = useState<string | null>(null);

  const list = spec.useList({ namespace, isAllNamespaces, filters, sort });
  const extra = spec.useExtraRowActions?.();
  const columns = useMemo(
    () => spec.columns(list.rows, isAllNamespaces),
    [spec, list.rows, isAllNamespaces],
  );
  const invalidate = () =>
    (spec.invalidateKeys ?? [spec.queryKey]).forEach((k) =>
      void queryClient.invalidateQueries({ queryKey: [k] }),
    );

  const selection = useBatchSelection({
    noun: spec.noun,
    rows: list.rows,
    keyOf: spec.getRowKey,
    nameOf: spec.getSelectionName ?? spec.getName,
    actions: spec.selection?.actions ?? [],
    view: JSON.stringify([isAllNamespaces, namespace, list.selectionView, filters]),
    complete: spec.selection?.isComplete
      ? spec.selection.isComplete(list.pagination, list.rows)
      : true,
    onDone: invalidate,
  });

  const toggleSuspend = async (row: T) => {
    const s = spec.toggleSuspend!;
    const key = spec.getRowKey(row);
    const suspended = s.isSuspended(row);
    setSuspendPending(key);
    try {
      await (suspended ? s.resume(row) : s.suspend(row));
      addToast(`${spec.label} "${spec.getName(row)}" ${suspended ? 'resumed' : 'suspended'}`, 'success');
      invalidate();
    } catch (err) {
      addToast(`Failed to ${suspended ? 'resume' : 'suspend'} ${spec.noun}: ${(err as Error).message}`, 'error');
    } finally {
      setSuspendPending(null);
    }
  };

  const handleDelete = async () => {
    if (deleteTarget === null) return;
    setDeleting(true);
    try {
      await spec.deleteOne(deleteTarget);
      addToast(`${spec.label} "${spec.getName(deleteTarget)}" deleted`, 'success');
      invalidate();
      setDeleteTarget(null);
    } catch (err) {
      const msg = typeof err === 'string' ? err : err instanceof Error ? err.message : 'unknown error';
      addToast(`${spec.deleteErrorPrefix ?? `Failed to delete ${spec.noun}: `}${msg}`, 'error');
    } finally {
      setDeleting(false);
    }
  };

  const empty =
    list.forbidden && spec.empty.forbidden ? (
      <EmptyState icon={spec.empty.icon} title={spec.empty.title} description={spec.empty.forbidden} />
    ) : list.filtered && spec.empty.filteredDescription ? (
      <EmptyState
        icon={spec.empty.icon}
        title={spec.empty.title}
        description={spec.empty.filteredDescription}
      />
    ) : (
      <EmptyState
        icon={spec.empty.icon}
        title={spec.empty.title}
        description={spec.empty.description}
        link={spec.empty.link}
      >
        {spec.empty.children}
      </EmptyState>
    );

  const rowActions = (row: T) => {
    if (spec.renderRowActions && extra) {
      return spec.renderRowActions(row, extra, () => setDeleteTarget(row));
    }
    const name = spec.getName(row);
    const editPath = spec.editPath?.(row);
    const suspended = spec.toggleSuspend?.isSuspended(row) ?? false;
    return (
      <>
        {editPath && !spec.hideEdit?.(row) && (
          <RowActionLink to={editPath} title={spec.editTitle ?? `Edit ${name}`}>
            <EditActionIcon />
          </RowActionLink>
        )}
        {spec.toggleSuspend && (
          <RowActionButton
            variant={suspended ? 'success' : 'warning'}
            title={`${suspended ? 'Resume' : 'Suspend'} ${name}`}
            onClick={() => void toggleSuspend(row)}
            disabled={suspendPending === spec.getRowKey(row)}
          >
            {suspended ? <PlayIcon /> : <PauseIcon />}
          </RowActionButton>
        )}
        <RowActionButton
          variant="danger"
          title={spec.deleteActionTitle ?? `Delete ${name}`}
          disabled={spec.deleteDisabled?.(row)}
          onClick={() => setDeleteTarget(row)}
        >
          <DeleteActionIcon />
        </RowActionButton>
      </>
    );
  };

  const basePath = spec.basePath ?? `/${spec.id}`;
  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">{spec.title}</h2>
          <p className="mt-1 text-sm text-stone-500">{spec.subtitle}</p>
        </div>
        <div className="mt-4 flex items-center gap-2 sm:mt-0">
          <CreateButton items={[{ label: spec.label, to: `${basePath}/create` }]} />
          {spec.selection && selection.toggle}
        </div>
      </div>

      <div className="mb-4">
        <ResourceFilter
          placeholder={spec.filterPlaceholder}
          hideLabels={spec.hideFilterLabels}
          selects={list.selects}
        />
      </div>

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
        onSort={(key) => {
          toggleSort(key);
          list.onSortChange?.();
        }}
        serverSort={spec.serverSort}
        ariaLabel={spec.ariaLabel ?? spec.title}
        paged={spec.serverSort ? undefined : true}
        {...(spec.selection ? selection.table : {})}
        emptyState={empty}
        rowActions={rowActions}
        pagination={
          list.pagination && list.onPageChange && list.onPageSizeChange
            ? {
                page: list.page ?? 1,
                pageSize: list.pageSize ?? 20,
                totalCount: list.pagination.totalCount,
                hasMore: list.pagination.hasMore,
                onPageChange: list.onPageChange,
                onPageSizeChange: list.onPageSizeChange,
                pageSizeOptions: PAGE_SIZE_OPTIONS,
              }
            : undefined
        }
      />

      {spec.selection && selection.dialog}
      {extra?.dialog}

      <ConfirmDialog
        open={deleteTarget !== null}
        title={`Delete ${spec.label}`}
        message={
          deleteTarget !== null
            ? spec.deleteMessage
              ? spec.deleteMessage(deleteTarget)
              : `Are you sure you want to delete ${spec.noun} "${spec.getName(deleteTarget)}"? This action cannot be undone.`
            : ''
        }
        confirmLabel="Delete"
        variant="danger"
        busy={deleting}
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
