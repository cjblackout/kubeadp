import React, { useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import ResourceFilter, { type ResourceFilterProps } from './ResourceFilter';
import ConfirmDialog from './ConfirmDialog';
import ResourceTable, {
  type ResourceColumn,
  type ResourceTableProps,
  RowActionButton,
  RowActionLink,
  EditActionIcon,
  DeleteActionIcon,
} from './ResourceTable';
import CreateButton, { type CreateItem } from './CreateButton';
import TimeAgo from './TimeAgo';
import { useToast } from '../contexts/ToastContext';

export interface DeleteConfig<T> {
  title: string;
  label: (row: T) => string;
  message?: (row: T) => React.ReactNode;
  confirmLabel?: string;
  onDelete: (row: T) => Promise<unknown>;
  invalidateKeys?: readonly (readonly unknown[])[];
  successMessage?: (row: T) => string;
  errorPrefix?: string;
}

export interface ResourceListPageProps<T> {
  title: string;
  description: React.ReactNode;
  createItems?: CreateItem[];
  headerActions?: React.ReactNode;
  filterProps?: ResourceFilterProps | false;
  beforeTable?: React.ReactNode;
  rows: T[];
  columns: ResourceColumn<T>[];
  getRowKey: (row: T) => string;
  isLoading: boolean;
  error: Error | null;
  errorTitle?: string;
  onRetry: () => void;
  sortKey: string;
  sortOrder: 'asc' | 'desc';
  onSort: (key: string) => void;
  ariaLabel: string;
  emptyState: React.ReactNode;
  paged?: boolean;
  tableProps?: Partial<ResourceTableProps<T>>;
  /** Standard edit link per row (rendered before delete when rowActions is omitted or combined). */
  editPath?: (row: T) => string;
  editTitle?: (row: T) => string;
  deleteConfig?: DeleteConfig<T>;
  /** Custom row actions; receives openDelete(row) when deleteConfig is provided. */
  rowActions?: (row: T, openDelete: (row: T) => void) => React.ReactNode;
  children?: React.ReactNode;
}

export function namespaceColumn<T>(getNamespace: (row: T) => string): ResourceColumn<T> {
  return {
    key: 'namespace',
    label: 'Namespace',
    mobileLabel: 'Namespace',
    sortValue: getNamespace,
    render: (row) => <span className="text-stone-500 text-xs font-mono">{getNamespace(row)}</span>,
  };
}

export function ageColumn<T>(getDate: (row: T) => string | undefined): ResourceColumn<T> {
  return {
    key: 'age',
    label: 'Age',
    mobileLabel: 'Age',
    sortValue: (row) => {
      const d = getDate(row);
      return d ? new Date(d).getTime() : 0;
    },
    render: (row) => {
      const d = getDate(row);
      return <span className="text-xs text-stone-500">{d ? <TimeAgo date={d} /> : '—'}</span>;
    },
  };
}

export default function ResourceListPage<T>({
  title,
  description,
  createItems,
  headerActions,
  filterProps,
  beforeTable,
  rows,
  columns,
  getRowKey,
  isLoading,
  error,
  errorTitle,
  onRetry,
  sortKey,
  sortOrder,
  onSort,
  ariaLabel,
  emptyState,
  paged = true,
  tableProps,
  editPath,
  editTitle,
  deleteConfig,
  rowActions,
  children,
}: ResourceListPageProps<T>) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [deleteTarget, setDeleteTarget] = useState<T | null>(null);

  const handleDelete = async () => {
    if (!deleteTarget || !deleteConfig) return;
    const target = deleteTarget;
    try {
      await deleteConfig.onDelete(target);
      const label = deleteConfig.label(target);
      addToast(
        deleteConfig.successMessage ? deleteConfig.successMessage(target) : `${deleteConfig.title.replace(/^Delete\s+/i, '')} "${label}" deleted`,
        'success',
      );
      for (const key of deleteConfig.invalidateKeys ?? []) {
        queryClient.invalidateQueries({ queryKey: [...key] });
      }
    } catch (err) {
      addToast(
        `${deleteConfig.errorPrefix ?? `Failed to delete ${deleteConfig.title.replace(/^Delete\s+/i, '').toLowerCase()}`}: ${(err as Error).message}`,
        'error',
      );
    } finally {
      setDeleteTarget(null);
    }
  };

  const renderRowActions = rowActions
    ? (row: T) => rowActions(row, setDeleteTarget)
    : editPath || deleteConfig
      ? (row: T) => (
          <>
            {editPath && (
              <RowActionLink
                to={editPath(row)}
                title={editTitle ? editTitle(row) : `Edit ${deleteConfig ? deleteConfig.label(row) : ''}`}
              >
                <EditActionIcon />
              </RowActionLink>
            )}
            {deleteConfig && (
              <RowActionButton
                variant="danger"
                title={`Delete ${deleteConfig.label(row)}`}
                onClick={() => setDeleteTarget(row)}
              >
                <DeleteActionIcon />
              </RowActionButton>
            )}
          </>
        )
      : undefined;

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">{title}</h2>
          <p className="mt-1 text-sm text-stone-500">{description}</p>
        </div>
        {headerActions ?? (createItems && <CreateButton items={createItems} className="mt-4 sm:mt-0" />)}
      </div>

      {filterProps !== false && (
        <div className="mb-4">
          <ResourceFilter {...filterProps} />
        </div>
      )}

      {beforeTable}

      <ResourceTable
        {...tableProps}
        paged={paged}
        rows={rows}
        columns={columns}
        getRowKey={getRowKey}
        isLoading={isLoading}
        error={error}
        errorTitle={errorTitle}
        onRetry={onRetry}
        sortKey={sortKey}
        sortOrder={sortOrder}
        onSort={onSort}
        ariaLabel={ariaLabel}
        emptyState={emptyState}
        rowActions={renderRowActions}
      />

      {deleteConfig && (
        <ConfirmDialog
          open={deleteTarget !== null}
          title={deleteConfig.title}
          message={
            deleteTarget
              ? deleteConfig.message
                ? deleteConfig.message(deleteTarget)
                : `Are you sure you want to delete ${deleteConfig.title.replace(/^Delete\s+/i, '').toLowerCase()} "${deleteConfig.label(deleteTarget)}"? This action cannot be undone.`
              : ''
          }
          confirmLabel={deleteConfig.confirmLabel ?? 'Delete'}
          variant="danger"
          onConfirm={handleDelete}
          onCancel={() => setDeleteTarget(null)}
        />
      )}

      {children}
    </div>
  );
}
