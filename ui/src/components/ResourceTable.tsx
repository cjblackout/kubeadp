import React, { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import Checkbox from './Checkbox';
import FactChip from './FactChip';
import Select from './Select';
import { TableSkeleton } from './Skeleton';
import { isForbiddenError } from '../api/client';
import type { SortOrder } from '../hooks/useFilterState';

export interface ResourceColumn<T> {
  key: string;
  label: string;
  render: (item: T) => React.ReactNode;
  /** Value used for client-side sorting. If omitted and sortable is not true, the column is not sortable. */
  sortValue?: (item: T) => string | number | null | undefined;
  /** Mark a column sortable when sorting is performed server-side. */
  sortable?: boolean;
  /** Hide column below this Tailwind breakpoint on desktop table. */
  hideBelow?: 'md' | 'lg' | 'xl';
  align?: 'left' | 'right';
  className?: string;
  headerClassName?: string;
  /** Role in the compact two-line mobile row layout. */
  mobileRole?: 'name' | 'state' | 'meta' | 'hidden';
  /** Optional mobile label prefix rendered before meta values. */
  mobileLabel?: string;
  /** Takes a line of its own in the mobile layout, so its place does not depend on the other values. */
  mobileLine?: boolean;
}

export const DEFAULT_PAGE_SIZE = 20;
export const PAGE_SIZE_OPTIONS = [10, 20, 50];

export interface ResourceTablePagination {
  page: number;
  pageSize: number;
  totalCount: number;
  hasMore: boolean;
  onPageChange: (page: number) => void;
  onPageSizeChange?: (size: number) => void;
  pageSizeOptions?: number[];
}

export interface ResourceTableProps<T> {
  rows: T[];
  columns: ResourceColumn<T>[];
  getRowKey: (item: T) => string;
  isLoading?: boolean;
  error?: Error | string | null;
  errorTitle?: string;
  onRetry?: () => void;
  emptyState: React.ReactNode;
  skeletonRows?: number;
  sortKey?: string;
  sortOrder?: SortOrder;
  onSort?: (key: string) => void;
  /** Disable client-side sorting (use when rows are already sorted by the API). */
  serverSort?: boolean;
  /** Row actions rendered as icon buttons on the right. */
  rowActions?: (item: T) => React.ReactNode;
  /** Optional selection support (used by Jobs batch actions). */
  selectedKeys?: Set<string>;
  onToggleRow?: (item: T) => void;
  onToggleAll?: () => void;
  selectAllLabel?: string;
  getSelectLabel?: (item: T) => string;
  batchBar?: React.ReactNode;
  /** Paging by the server: `rows` is one page. Without it the table sorts and pages all rows itself. */
  pagination?: ResourceTablePagination;
  /** Shows the count and the page size also when all rows fit on one page. */
  paged?: boolean;
  /** Optional accessible label for the table. */
  ariaLabel?: string;
  /** Extra classes on each row. */
  rowClassName?: (item: T) => string;
  /** When provided, rows that are expandable via `isExpandable` can be toggled to show this panel below the row. */
  renderExpanded?: (item: T) => React.ReactNode;
  /** Which rows are expandable; defaults to all rows when `renderExpanded` is set. */
  isExpandable?: (item: T) => boolean;
}

const HIDE_BELOW_CLASS: Record<string, string> = {
  md: 'hidden md:table-cell',
  lg: 'hidden lg:table-cell',
  xl: 'hidden xl:table-cell',
};

function compareValues(
  a: string | number | null | undefined,
  b: string | number | null | undefined,
  order: SortOrder
): number {
  const dir = order === 'asc' ? 1 : -1;
  if (a == null && b == null) return 0;
  if (a == null) return 1;
  if (b == null) return -1;
  if (typeof a === 'number' && typeof b === 'number') {
    return (a - b) * dir;
  }
  return String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: 'base' }) * dir;
}

/** Sort rows using column sortValue definitions. */
export function sortRows<T>(
  rows: T[],
  columns: ResourceColumn<T>[],
  sortKey?: string,
  sortOrder: SortOrder = 'asc'
): T[] {
  if (!sortKey) return rows;
  const col = columns.find((c) => c.key === sortKey);
  if (!col?.sortValue) return rows;
  const getter = col.sortValue;
  return [...rows].sort((a, b) => compareValues(getter(a), getter(b), sortOrder));
}

function useIsMobile(): boolean {
  const [isMobile, setIsMobile] = useState(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return false;
    return window.matchMedia('(max-width: 639px)').matches;
  });
  useEffect(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return;
    const mq = window.matchMedia('(max-width: 639px)');
    const onChange = (e: MediaQueryListEvent) => setIsMobile(e.matches);
    setIsMobile(mq.matches);
    mq.addEventListener?.('change', onChange);
    return () => mq.removeEventListener?.('change', onChange);
  }, []);
  return isMobile;
}

/** The full text of a cell as its tooltip, only while a part of it is cut off. */
function titleWhenCut(e: React.MouseEvent<HTMLElement>) {
  const cell = e.currentTarget;
  const cut = [cell, ...cell.querySelectorAll<HTMLElement>('div, a, span')].some((n) => n.clientWidth > 0 && n.scrollWidth > n.clientWidth);
  if (cut) cell.title = (cell.querySelector('[data-testid^="fact-"] > :last-child') ?? cell).textContent ?? '';
  else cell.removeAttribute('title');
}

export function ResourceTable<T>({
  rows,
  columns,
  getRowKey,
  isLoading,
  error,
  errorTitle,
  onRetry,
  emptyState,
  skeletonRows = 5,
  sortKey,
  sortOrder = 'asc',
  onSort,
  serverSort = false,
  rowActions,
  selectedKeys,
  onToggleRow,
  onToggleAll,
  selectAllLabel = 'Select all rows',
  getSelectLabel,
  batchBar,
  pagination: serverPagination,
  paged = false,
  ariaLabel,
  rowClassName,
  renderExpanded,
  isExpandable,
}: ResourceTableProps<T>) {
  const isMobile = useIsMobile();
  const selectable = Boolean(selectedKeys && onToggleRow && onToggleAll);
  const totalCols = columns.length + (selectable ? 1 : 0) + (rowActions ? 1 : 0);
  const expandable = Boolean(renderExpanded);
  const [expandedKey, setExpandedKey] = useState<string | null>(null);

  const canExpand = (item: T) => expandable && (isExpandable ? isExpandable(item) : true);
  const toggle = (item: T) => {
    const key = getRowKey(item);
    setExpandedKey((prev) => (prev === key ? null : key));
  };

  const sortedRows = useMemo(() => {
    if (serverSort || !sortKey) return rows;
    return sortRows(rows, columns, sortKey, sortOrder);
  }, [rows, columns, sortKey, sortOrder, serverSort]);

  // All rows are here: page them after sorting. Another filter, sorting or
  // list starts at the first page; a page that no longer exists is the last one.
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE);
  const { search } = window.location;
  useEffect(() => setPage(1), [search, sortKey, sortOrder, isLoading]);
  const pages = Math.max(1, Math.ceil(sortedRows.length / pageSize));
  const current = Math.min(page, pages);
  const pagination: ResourceTablePagination | undefined =
    serverPagination ??
    (paged || sortedRows.length > DEFAULT_PAGE_SIZE
      ? {
          page: current,
          pageSize,
          totalCount: sortedRows.length,
          hasMore: current < pages,
          onPageChange: setPage,
          onPageSizeChange: (size) => {
            setPageSize(size);
            setPage(1);
          },
          pageSizeOptions: PAGE_SIZE_OPTIONS,
        }
      : undefined);
  const displayRows = serverPagination
    ? sortedRows
    : sortedRows.slice((current - 1) * pageSize, current * pageSize);

  const allSelected = selectable && rows.length > 0 && rows.every((r) => selectedKeys!.has(getRowKey(r)));

  if (isLoading) {
    return (
      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        <TableSkeleton rows={skeletonRows} cols={Math.max(4, totalCols)} />
      </div>
    );
  }

  if (error) {
    const message = typeof error === 'string' ? error : error.message;
    return (
      <div className="bg-red-50 border border-red-200 rounded-xl p-5">
        <p className="text-red-700 text-sm">
          {errorTitle ? `${errorTitle}: ${message}` : message}
        </p>
        {isForbiddenError(error) && (
          <p className="mt-1 text-sm text-red-700">Select a namespace your account has access to.</p>
        )}
        {onRetry && (
          <button
            type="button"
            onClick={onRetry}
            className="mt-3 text-sm text-red-600 hover:text-red-800 font-medium"
          >
            Retry
          </button>
        )}
      </div>
    );
  }

  const nameCol = columns.find((c) => c.mobileRole === 'name') ?? columns[0];
  const stateCol = columns.find((c) => c.mobileRole === 'state');
  const metaCols = columns.filter(
    (c) => c !== nameCol && c !== stateCol && c.mobileRole !== 'hidden'
  );

  return (
    <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
      {batchBar}

      {displayRows.length === 0 ? (
        emptyState
      ) : !isMobile ? (
        /* Desktop table */
        <div className="relative overflow-x-auto">
            <table className="min-w-full divide-y divide-stone-100" aria-label={ariaLabel}>
              <thead className="bg-stone-50">
                <tr>
                  {selectable && (
                    <th className="px-3 py-2.5 w-8 align-middle leading-none">
                      <Checkbox
                        checked={allSelected}
                        onChange={() => onToggleAll!()}
                        aria-label={selectAllLabel}
                      />
                    </th>
                  )}
                  {columns.map((col) => {
                    const isSortable = Boolean(onSort && (col.sortValue || col.sortable));
                    const isActive = sortKey === col.key;
                    const hideCls = col.hideBelow ? HIDE_BELOW_CLASS[col.hideBelow] : '';
                    const alignCls = col.align === 'right' ? 'text-right' : 'text-left';
                    return (
                      <th
                        key={col.key}
                        scope="col"
                        aria-sort={isSortable ? (isActive ? (sortOrder === 'asc' ? 'ascending' : 'descending') : 'none') : undefined}
                        className={`px-1.5 first:pl-4 last:pr-4 py-2.5 text-xs font-display font-medium text-stone-500 whitespace-nowrap ${alignCls} ${hideCls} ${col.headerClassName || ''}`}
                      >
                        {isSortable ? (
                          <button
                            type="button"
                            onClick={() => onSort!(col.key)}
                            className={`inline-flex items-center gap-1 hover:text-stone-800 transition-colors cursor-pointer select-none`}
                          >
                            <span>{col.label}</span>
                            <svg
                              className={`w-3 h-3 transition-transform ${isActive ? 'text-stone-700' : 'text-stone-300'} ${isActive && sortOrder === 'asc' ? 'rotate-180' : ''}`}
                              viewBox="0 0 24 24"
                              fill="none"
                              stroke="currentColor"
                              strokeWidth="2.5"
                              aria-hidden="true"
                            >
                              <path d="M6 9l6 6 6-6" strokeLinecap="round" strokeLinejoin="round" />
                            </svg>
                          </button>
                        ) : (
                          col.label
                        )}
                      </th>
                    );
                  })}
                  {rowActions && (
                    <th scope="col" className="sticky right-0 border-l border-stone-100 bg-stone-50 px-2.5 pr-4 py-2.5 text-right text-xs font-display font-medium text-stone-500 w-px whitespace-nowrap">
                      <span className="sr-only">Actions</span>
                    </th>
                  )}
                </tr>
              </thead>
              <tbody className="bg-white divide-y divide-stone-100">
                {displayRows.map((item) => {
                  const key = getRowKey(item);
                  const selected = selectable && selectedKeys!.has(key);
                  const expandableRow = canExpand(item);
                  const expanded = expandedKey === key;
                  return (
                    <React.Fragment key={key}>
                    <tr
                      onClick={
                        expandableRow
                          ? (e) => {
                              if (!(e.target as HTMLElement).closest('a, button, input')) toggle(item);
                            }
                          : undefined
                      }
                      className={`hover:bg-stone-50 transition-colors ${expandableRow ? 'cursor-pointer' : ''} ${selected ? 'bg-primary-50' : 'bg-white'} ${rowClassName ? rowClassName(item) : ''}`}
                    >
                      {selectable && (
                        <td className="px-3 py-2.5 w-8 align-middle leading-none">
                          <Checkbox
                            checked={selected}
                            onChange={() => onToggleRow!(item)}
                            aria-label={getSelectLabel ? getSelectLabel(item) : `Select ${key}`}
                          />
                        </td>
                      )}
                      {columns.map((col, idx) => {
                        const hideCls = col.hideBelow ? HIDE_BELOW_CLASS[col.hideBelow] : '';
                        const alignCls = col.align === 'right' ? 'text-right' : 'text-left';
                        const showToggle = idx === 0 && expandableRow;
                        const value = col === nameCol || col === stateCol || !col.label ? col.render(item) : <FactChip label={col.label} valueOnly>{col.render(item)}</FactChip>;
                        return (
                          <td
                            key={col.key}
                            className={`px-1.5 first:pl-4 last:pr-4 py-2.5 whitespace-nowrap text-sm ${alignCls} ${hideCls} ${col.className || ''}`}
                          >
                            <div className="cell-clip" onMouseEnter={titleWhenCut}>
                              {showToggle ? (
                                <span className="inline-flex items-center gap-1.5">
                                  <button
                                    type="button"
                                    aria-expanded={expanded}
                                    aria-label={expanded ? 'Collapse row' : 'Expand row'}
                                    onClick={() => toggle(item)}
                                    onKeyDown={(e) => {
                                      if (e.key === 'Enter' || e.key === ' ') {
                                        e.preventDefault();
                                        toggle(item);
                                      }
                                    }}
                                    className="inline-flex items-center justify-center w-5 h-5 rounded text-stone-400 hover:text-stone-700 hover:bg-stone-100 transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500"
                                  >
                                    <svg
                                      className={`w-3.5 h-3.5 transition-transform ${expanded ? 'rotate-90' : ''}`}
                                      viewBox="0 0 24 24"
                                      fill="none"
                                      stroke="currentColor"
                                      strokeWidth="2.5"
                                      aria-hidden="true"
                                    >
                                      <path d="M9 6l6 6-6 6" strokeLinecap="round" strokeLinejoin="round" />
                                    </svg>
                                  </button>
                                  <span className={col.align === 'right' ? 'text-right' : ''}>{value}</span>
                                </span>
                              ) : (
                                value
                              )}
                            </div>
                          </td>
                        );
                      })}
                      {rowActions && (
                        <td className="sticky right-0 border-l border-stone-100 bg-inherit px-2.5 pr-4 py-2.5 whitespace-nowrap text-right">
                          <div className="inline-flex items-center justify-end gap-1">
                            {rowActions(item)}
                          </div>
                        </td>
                      )}
                    </tr>
                    {expanded && renderExpanded && (
                      <tr className="bg-stone-50/60" aria-hidden={false}>
                        <td colSpan={totalCols} className="px-4 py-4">
                          {renderExpanded(item)}
                        </td>
                      </tr>
                    )}
                    </React.Fragment>
                  );
                })}
              </tbody>
            </table>
        </div>
      ) : (
        /* Mobile compact two-line list (no horizontal scrolling) */
        <ul className="divide-y divide-stone-100" aria-label={ariaLabel}>
            {displayRows.map((item) => {
              const key = getRowKey(item);
              const selected = selectable && selectedKeys!.has(key);
              const expandableRow = canExpand(item);
              const expanded = expandedKey === key;
              return (
                <li
                  key={key}
                  className={`px-4 py-3 ${selected ? 'bg-primary-50' : ''} ${rowClassName ? rowClassName(item) : ''}`}
                >
                  <div
                    className="flex items-center justify-between gap-2 min-w-0"
                    onClick={
                      expandableRow
                        ? (e) => {
                            if (!(e.target as HTMLElement).closest('a, button, input')) toggle(item);
                          }
                        : undefined
                    }
                  >
                    <div className="flex items-center gap-2 min-w-0 flex-1">
                      {selectable && (
                        <Checkbox
                          checked={selected}
                          onChange={() => onToggleRow!(item)}
                          aria-label={getSelectLabel ? getSelectLabel(item) : `Select ${key}`}
                        />
                      )}
                      {expandableRow && (
                        <button
                          type="button"
                          aria-expanded={expanded}
                          aria-label={expanded ? 'Collapse row' : 'Expand row'}
                          onClick={() => toggle(item)}
                          className="inline-flex items-center justify-center w-5 h-5 rounded text-stone-400 hover:text-stone-700 hover:bg-stone-100 transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 shrink-0"
                        >
                          <svg
                            className={`w-3.5 h-3.5 transition-transform ${expanded ? 'rotate-90' : ''}`}
                            viewBox="0 0 24 24"
                            fill="none"
                            stroke="currentColor"
                            strokeWidth="2.5"
                            aria-hidden="true"
                          >
                            <path d="M9 6l6 6-6 6" strokeLinecap="round" strokeLinejoin="round" />
                          </svg>
                        </button>
                      )}
                      <div className="min-w-0 truncate text-sm font-medium">
                        {nameCol?.render(item)}
                      </div>
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0">
                      {stateCol?.render(item)}
                      {rowActions && (
                        <div className="inline-flex items-center gap-0.5">
                          {rowActions(item)}
                        </div>
                      )}
                    </div>
                  </div>
                  {metaCols.length > 0 && (
                    <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-stone-500">
                      {metaCols.slice(0, 6).map((col) => (
                        <span key={col.key} className={`${col.mobileLine ? 'flex basis-full flex-wrap' : 'inline-flex'} items-center gap-1 min-w-0`}>
                          {col.mobileLabel ? <FactChip label={col.mobileLabel}>{col.render(item)}</FactChip> : col.render(item)}
                        </span>
                      ))}
                    </div>
                  )}
                  {expanded && renderExpanded && (
                    <div className="mt-3">{renderExpanded(item)}</div>
                  )}
                </li>
              );
            })}
        </ul>
      )}

      {pagination && pagination.totalCount > 0 && (
        <div className="bg-white px-4 py-3 flex items-center justify-between gap-3 border-t border-stone-100">
          <div className="flex-1 flex justify-between sm:hidden">
            <button
              type="button"
              onClick={() => pagination.onPageChange(Math.max(1, pagination.page - 1))}
              disabled={pagination.page <= 1}
              className="min-h-9 px-3 py-1.5 text-sm font-medium text-stone-600 bg-stone-100 rounded-lg hover:bg-stone-200 disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
            >
              Previous
            </button>
            <button
              type="button"
              onClick={() => pagination.onPageChange(pagination.page + 1)}
              disabled={!pagination.hasMore}
              className="ml-3 min-h-9 px-3 py-1.5 text-sm font-medium text-stone-600 bg-stone-100 rounded-lg hover:bg-stone-200 disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
            >
              Next
            </button>
          </div>
          <div className="hidden sm:flex-1 sm:flex sm:items-center sm:justify-between gap-3">
            <div className="flex items-center space-x-4">
              <p className="text-xs text-stone-400">
                <span className="font-medium text-stone-600">
                  {(pagination.page - 1) * pagination.pageSize + 1}
                </span>
                {' '}-{' '}
                <span className="font-medium text-stone-600">
                  {Math.min(pagination.page * pagination.pageSize, pagination.totalCount)}
                </span>
                {' '}of{' '}
                <span className="font-medium text-stone-600">{pagination.totalCount}</span>
              </p>
              {pagination.onPageSizeChange && pagination.pageSizeOptions && (
                <Select
                  size="sm"
                  aria-label="Page size"
                  className="w-20"
                  value={String(pagination.pageSize)}
                  onChange={(v) => pagination.onPageSizeChange!(Number(v))}
                  options={pagination.pageSizeOptions.map((size) => ({
                    value: String(size),
                    label: String(size),
                  }))}
                />
              )}
            </div>
            <div className="flex items-center space-x-1">
              <button
                type="button"
                onClick={() => pagination.onPageChange(Math.max(1, pagination.page - 1))}
                disabled={pagination.page <= 1}
                className="px-3 py-1.5 text-xs font-medium text-stone-500 bg-stone-50 border border-stone-200 rounded-lg hover:bg-stone-100 disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
              >
                Previous
              </button>
              <span className="px-3 py-1.5 text-xs font-mono text-stone-500">
                {pagination.page}/{Math.max(1, Math.ceil(pagination.totalCount / pagination.pageSize))}
              </span>
              <button
                type="button"
                onClick={() => pagination.onPageChange(pagination.page + 1)}
                disabled={!pagination.hasMore}
                className="px-3 py-1.5 text-xs font-medium text-stone-500 bg-stone-50 border border-stone-200 rounded-lg hover:bg-stone-100 disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
              >
                Next
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

/** Small icon link for row actions (view/edit). */
export function RowActionLink({
  to,
  title,
  children,
}: {
  to: string;
  title: string;
  children: React.ReactNode;
}) {
  return (
    <Link
      to={to}
      title={title}
      aria-label={title}
      className="inline-flex items-center justify-center w-7 h-7 max-sm:w-9 max-sm:h-9 rounded-md text-stone-400 hover:text-stone-700 hover:bg-stone-100 transition-colors"
    >
      {children}
    </Link>
  );
}

/** Small icon button for row actions (delete/stop). */
export function RowActionButton({
  onClick,
  title,
  variant = 'default',
  disabled = false,
  children,
}: {
  onClick: () => void;
  title: string;
  variant?: 'default' | 'warning' | 'success' | 'danger';
  disabled?: boolean;
  children: React.ReactNode;
}) {
  const colorClass = {
    default: 'text-stone-400 hover:text-stone-700 hover:bg-stone-100',
    warning: 'text-stone-400 hover:text-amber-700 hover:bg-amber-50',
    success: 'text-stone-400 hover:text-emerald-700 hover:bg-emerald-50',
    danger: 'text-stone-400 hover:text-red-600 hover:bg-red-50',
  }[variant];
  return (
    <button
      type="button"
      onClick={onClick}
      title={title}
      aria-label={title}
      disabled={disabled}
      className={`inline-flex items-center justify-center w-7 h-7 max-sm:w-9 max-sm:h-9 rounded-md transition-colors disabled:opacity-40 disabled:cursor-not-allowed ${colorClass}`}
    >
      {children}
    </button>
  );
}

export const EditActionIcon = () => (
  <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7" />
    <path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z" />
  </svg>
);

export const DeleteActionIcon = () => (
  <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <polyline points="3 6 5 6 21 6" />
    <path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" />
    <path d="M10 11v6M14 11v6M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2" />
  </svg>
);

export default ResourceTable;
