// Copyright Contributors to the kubeadp project

import type React from 'react';
import type { NavigateFunction } from 'react-router-dom';
import type { BatchAction } from '../../components/BatchSelection';
import type { ResourceColumn } from '../../components/ResourceTable';

export interface NsRow<T> {
  item: T;
  namespace: string;
}

export interface FilterOption {
  value: string;
  label: string;
}

export interface FilterDef<T> {
  param: string;
  label: string;
  value?: (row: T) => string;
  serverParam?: 'state';
  labelKey?: string;
  options:
    | FilterOption[]
    | ((rows: T[]) => string[])
    | ((ns: string, isAll: boolean) => Promise<string[]>);
}

export interface ServerListParams {
  limit: number;
  offset: number;
  sortBy?: string;
  sortOrder: 'asc' | 'desc';
  name?: string;
  labelSelector?: string;
  state?: string;
}

export interface ServerListResponse<T> {
  items: T[];
  pagination?: { totalCount: number; hasMore: boolean };
}

export type ListSource<T> =
  | {
      mode: 'server';
      fetch: (ns: string, isAll: boolean, params: ServerListParams) => Promise<ServerListResponse<T>>;
      sortKeys: Record<string, string>;
      poll?: (rows: T[]) => number;
      filters?: FilterDef<T>[];
    }
  | {
      mode: 'all';
      fetch: (
        ns: string,
        isAll: boolean,
        params: {
          name?: string;
          labelSelector?: string;
          limit: number;
          offset: number;
          sortOrder: 'desc';
        },
      ) => Promise<{ items: T[]; total: number }>;
      poll?: (rows: T[]) => number;
      search?: (row: T) => string[];
      filters?: FilterDef<T>[];
    }
  | {
      mode: 'namespaced';
      fetch: (ns: string) => Promise<{ items: T[] }>;
      search: (row: T) => string[];
    }
  | {
      mode: 'single';
      fetch: (ns: string, isAll: boolean) => Promise<{ items: T[] }>;
      search: (row: T) => string[];
      filters?: FilterDef<T>[];
    };

export interface ExtraRowActions {
  dialog?: React.ReactNode;
  trigger: (kind: string, row: unknown) => void;
  isPending: (key: string) => boolean;
}

export interface KindFormEditSpec<T> {
  paramName?: string;
  isCluster?: boolean;
  queryKey?: (ns: string | undefined, name: string, isCluster: boolean) => unknown[];
  fetchOne: (
    ns: string | undefined,
    name: string,
    isCluster: boolean,
    globalNs: string,
  ) => Promise<T>;
  stickyConflict?: boolean;
}

export interface ResourceKindSpec<T> {
  id: string;
  label: string;
  noun: string;
  title: string;
  subtitle: string;
  filterPlaceholder: string;
  defaultSort: [string, 'asc' | 'desc'];
  queryKey: string;
  invalidateKeys?: string[];
  source: ListSource<T>;
  columns: (rows: T[], isAllNamespaces: boolean) => ResourceColumn<T>[];
  getRowKey: (row: T) => string;
  getName: (row: T) => string;
  getSelectionName?: (row: T) => string;
  selection?: {
    actions: BatchAction<T>[];
    isComplete?: (p: { totalCount: number } | undefined, rows: T[]) => boolean;
  };
  editPath?: (row: T) => string;
  hideEdit?: (row: T) => boolean;
  toggleSuspend?: {
    isSuspended: (row: T) => boolean;
    suspend: (row: T) => Promise<unknown>;
    resume: (row: T) => Promise<unknown>;
  };
  deleteOne: (row: T) => Promise<unknown>;
  deleteDisabled?: (row: T) => boolean;
  deleteMessage?: (row: T) => React.ReactNode;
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
