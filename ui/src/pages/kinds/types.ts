// Copyright Contributors to the kubeadp project

import type React from 'react';
import type { NavigateFunction } from 'react-router-dom';
import type { BatchAction } from '../../components/BatchSelection';
import type { FilterSelect } from '../../components/ResourceFilter';
import type { ResourceColumn } from '../../components/ResourceTable';
import type { FilterState, SortState } from '../../hooks/useFilterState';

export interface NsRow<T> {
  item: T;
  namespace: string;
}

export interface ListContext {
  namespace: string;
  isAllNamespaces: boolean;
  filters: FilterState;
  sort: SortState;
}

export interface ListResult<T> {
  rows: T[];
  isLoading: boolean;
  error: unknown;
  forbidden?: boolean;
  filtered?: boolean;
  onRetry: () => void;
  selects?: FilterSelect[];
  selectionView?: unknown;
  pagination?: { totalCount: number; hasMore: boolean };
  page?: number;
  pageSize?: number;
  onPageChange?: (page: number) => void;
  onPageSizeChange?: (size: number) => void;
  onSortChange?: () => void;
}

export interface ExtraRowActions {
  dialog?: React.ReactNode;
  trigger: (kind: string, row: unknown) => void;
  isPending: (key: string) => boolean;
}

export interface KindFormEditSpec<T> {
  paramName?: string;
  isCluster?: boolean;
  notFoundNoun?: string;
  queryKey?: (ns: string | undefined, name: string, isCluster: boolean) => unknown[];
  fetchOne: (
    ns: string | undefined,
    name: string,
    isCluster: boolean,
    globalNs: string,
  ) => Promise<T>;
  notFoundDetail?: (name: string, ns?: string) => string;
  errorBackTo?: (ns: string | undefined, name: string, isCluster: boolean) => string;
  errorBackLabel?: string;
  errorBreadcrumbs?: (name: string) => { label: string; to?: string }[];
  loadingView?: React.ReactNode;
  retryOnError?: boolean;
  stickyConflict?: boolean;
  conflictMessage?: string;
}

export interface ResourceKindSpec<T> {
  id: string;
  label: string;
  noun: string;
  title: string;
  subtitle: string;
  ariaLabel?: string;
  basePath?: string;
  filterPlaceholder: string;
  hideFilterLabels?: boolean;
  defaultSort: [string, 'asc' | 'desc'];
  queryKey: string;
  editQueryKey?: string;
  invalidateKeys?: string[];
  serverSort?: boolean;
  useList: (ctx: ListContext) => ListResult<T>;
  columns: (rows: T[], isAllNamespaces: boolean) => ResourceColumn<T>[];
  getRowKey: (row: T) => string;
  getName: (row: T) => string;
  getSelectionName?: (row: T) => string;
  selection?: {
    actions: BatchAction<T>[];
    isComplete?: (p: { totalCount: number } | undefined, rows: T[]) => boolean;
  };
  editPath?: (row: T) => string;
  editTitle?: string;
  hideEdit?: (row: T) => boolean;
  toggleSuspend?: {
    isSuspended: (row: T) => boolean;
    suspend: (row: T) => Promise<unknown>;
    resume: (row: T) => Promise<unknown>;
  };
  deleteOne: (row: T) => Promise<unknown>;
  deleteActionTitle?: string;
  deleteDisabled?: (row: T) => boolean;
  deleteMessage?: (row: T) => React.ReactNode;
  deleteErrorPrefix?: string;
  useExtraRowActions?: () => ExtraRowActions;
  renderRowActions?: (row: T, extra: ExtraRowActions, onDelete: () => void) => React.ReactNode;
  empty: {
    icon: React.ReactNode;
    title: string;
    description: string;
    filteredDescription?: string;
    forbidden?: string;
    link?: { label: string; to: string };
    children?: React.ReactNode;
  };
  form: {
    renderCreate: (ctx: {
      navigate: NavigateFunction;
      searchParams: URLSearchParams;
    }) => React.ReactNode;
    renderEdit?: (
      data: T,
      ctx: {
        navigate: NavigateFunction;
        namespace?: string;
        name: string;
        isCluster: boolean;
        onConflict: () => void;
      },
    ) => React.ReactNode;
    edit?: KindFormEditSpec<T>;
  };
}
