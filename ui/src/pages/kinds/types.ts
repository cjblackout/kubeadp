// Copyright Contributors to the kubeadp project

import type React from 'react';
import type { NavigateFunction } from 'react-router-dom';
import type { BatchAction } from '../../components/BatchSelection';
import type { ConditionItem } from '../../components/ConditionsSection';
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

/** Context handed from the generic detail page to a kind's detail renderers. */
export interface DetailContext<T, E = any> {
  item: T;
  namespace?: string;
  name: string;
  isCluster: boolean;
  globalNs: string;
  isAllNamespaces: boolean;
  activeTab: string;
  extras: E;
  navigate: NavigateFunction;
  addToast: (message: string, type?: 'success' | 'error' | 'info') => void;
  refetch: () => void;
  invalidate: () => void;
  openDelete: () => void;
  setActiveTab: (tab: string) => void;
}

export interface DetailSummaryEntry<T> {
  label: string;
  span?: number;
  value: (ctx: DetailContext<T>) => React.ReactNode;
}

export interface DetailTab<T> {
  id: string;
  label: string;
  icon: React.ReactNode;
  count?: (ctx: DetailContext<T>) => number | undefined;
  hidden?: (ctx: DetailContext<T>) => boolean;
  /** Padding for a tab whose content brings none. */
  padding?: string;
  render: (ctx: DetailContext<T>) => React.ReactNode;
}

export interface ResourceDetailSpec<T> {
  /** Cluster-scoped kinds have no namespace param on their route. */
  isCluster?: boolean;
  /** Singleton kinds (no :namespace/:name route segments), e.g. config. */
  fixed?: boolean;
  queryKey: (ns: string | undefined, name: string, isCluster: boolean) => unknown[];
  load: (
    ns: string | undefined,
    name: string,
    isCluster: boolean,
    globalNs: string,
    isAllNamespaces: boolean,
  ) => Promise<T>;
  /** Always called by the page (rules-of-hooks safe); lets a kind run its own
   *  secondary queries (history, referencing agents, team jobs) and hand the
   *  results to tabs/counts via `ctx.extras`. Return undefined when none. */
  useExtras?: (ns: string | undefined, name: string, isCluster: boolean) => unknown;
  /** Choose the initial tab from the address (e.g. an agent opened with ?session=). */
  initialTab?: (search: URLSearchParams) => string | undefined;
  enabled?: (ns: string | undefined, name: string, isCluster: boolean) => boolean;
  refetchInterval?: number | ((q: { state: { data?: T } }) => number | false);
  getName: (item: T) => string;
  getDisplayName?: (item: T) => string | undefined;
  status?: (ctx: DetailContext<T>) => React.ReactNode;
  badges?: (ctx: DetailContext<T>) => React.ReactNode[];
  /** Render the badge group before the status node in the header (agents: engine
   *  chip, then status badge). Defaults to status-first. */
  headerBadgesFirst?: boolean;
  namespaceChip?: (ctx: DetailContext<T>) => string | undefined;
  breadcrumbs: (label: string) => { label: string; to?: string }[];
  backTo: string;
  backLabel: string;
  notFoundResource: string;
  notFoundDetail: (name: string, ns: string | undefined, isCluster: boolean) => string;
  /** Show a custom panel instead of ErrorState when the object is not found (404). */
  renderNotFound?: (ctx: DetailContext<T>, error: unknown) => React.ReactNode;
  /** Also render `renderNotFound` for non-404 load errors (e.g. the config page
   *  shows its amber "Error Loading Configuration" panel on any failure). */
  renderNotFoundAlways?: boolean;
  deleteOne?: (ns: string | undefined, name: string, isCluster: boolean) => Promise<unknown>;
  deleteTitle?: string;
  deleteMessage?: (ctx: DetailContext<T>) => React.ReactNode;
  deleteToastMessage?: (item: T) => string;
  deleteErrorPrefix?: string;
  deleteNavigate?: string;
  /** Query keys invalidated after a successful delete, passed as the root of
   *  each queryKey. May be a function of the deleted object's ns/name/isCluster. */
  deleteInvalidate?: string[] | ((ns: string | undefined, name: string, isCluster: boolean) => string[]);
  /** Deleting-screen title (e.g. "Deleting Cron Job..."). Defaults to
   *  `Deleting ${noun}...`; nouns are lower-case and reused by list toasts. */
  deletingLabel?: string;
  /** Extra header action buttons (before Raw/Edit/Delete), in order. */
  actionButtons?: (ctx: DetailContext<T>) => React.ReactNode[];
  /** Edit button for a kind that has no edit page; same place as the link. */
  editButton?: (ctx: DetailContext<T>) => React.ReactNode;
  raw: {
    queryKey: (ns: string | undefined, name: string, isCluster: boolean) => unknown[];
    loadYaml: (ns: string | undefined, name: string, item: T) => Promise<string>;
    resource: string;
    subtitle: (ns: string | undefined, name: string) => string;
  };
  editPath?: (ctx: DetailContext<T>) => string;
  hideEdit?: (ctx: DetailContext<T>) => boolean;
  hideDelete?: (ctx: DetailContext<T>) => boolean;
  tabs?: DetailTab<T>[];
  summary?: (ctx: DetailContext<T>) => DetailSummaryEntry<T>[];
  renderOverview?: (ctx: DetailContext<T>) => React.ReactNode;
  conditions?: (ctx: DetailContext<T>) => ConditionItem[] | undefined;
  events?: (ctx: DetailContext<T>) => React.ReactNode;
  blocking?: (ctx: DetailContext<T>) => React.ReactNode;
  dialogs?: (ctx: DetailContext<T>) => React.ReactNode;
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
  /** Description of the detail page: tabs, summary, actions, delete. */
  detail?: ResourceDetailSpec<T>;
}

/** A kind tied to a detail page: `detail` is present. */
export type ResourceDetailKindSpec<T> = ResourceKindSpec<T> & { detail: ResourceDetailSpec<T> };
