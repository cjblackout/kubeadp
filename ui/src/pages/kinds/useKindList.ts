// Copyright Contributors to the kubeadp project

import { useEffect, useMemo, useState } from 'react';
import { useQueries, useQuery } from '@tanstack/react-query';
import api, { isForbiddenError, namespacesError } from '../../api/client';
import type { FilterSelect } from '../../components/ResourceFilter';
import { DEFAULT_PAGE_SIZE } from '../../components/ResourceTable';
import { useListParam, type FilterState, type SortState } from '../../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../../hooks/useListAll';
import { appendLabelSelector } from '../../utils/labels';
import type { FilterDef, ResourceKindSpec } from './types';

function addLabel(selector: string, key: string, values: string[]) {
  if (values.length === 1) return appendLabelSelector(selector, `${key}=${values[0]}`);
  if (values.length > 1) return appendLabelSelector(selector, `${key} in (${values.join(',')})`);
  return selector;
}

function useFilterParams<T>(defs: FilterDef<T>[]) {
  // Each kind has a fixed filter definition list, so hook order is stable.
  const values: Record<string, string[]> = {};
  for (const def of defs) {
    // eslint-disable-next-line react-hooks/rules-of-hooks
    const [vals] = useListParam(def.param);
    values[def.param] = vals;
  }
  return values;
}

function useFilterSelects<T>(
  defs: FilterDef<T>[],
  rows: T[],
  namespace: string,
  isAllNamespaces: boolean,
): FilterSelect[] {
  const selects: FilterSelect[] = [];
  for (const def of defs) {
    const isAsync = typeof def.options === 'function' && def.options.length === 2;
    // eslint-disable-next-line react-hooks/rules-of-hooks
    const { data } = useQuery({
      queryKey: [`filter-opts-${def.param}`, namespace, isAllNamespaces],
      queryFn: () => (def.options as (ns: string, all: boolean) => Promise<string[]>)(namespace, isAllNamespaces),
      enabled: isAsync,
      staleTime: 60_000,
    });
    const options = Array.isArray(def.options)
      ? def.options
      : isAsync
        ? [...new Set(data ?? [])].map((v) => ({ value: v, label: v }))
        : [...new Set((def.options as (r: T[]) => string[])(rows))].sort().map((v) => ({ value: v, label: v }));
    selects.push({ param: def.param, label: def.label, options });
  }
  return selects;
}

function applyClientFilters<T>(
  rows: T[],
  query: string,
  search: ((row: T) => string[]) | undefined,
  defs: FilterDef<T>[],
  paramValues: Record<string, string[]>,
) {
  const q = query.trim().toLowerCase();
  return rows.filter((row) => {
    if (q && search && !search(row).some((text) => text.toLowerCase().includes(q))) return false;
    return defs.every((def) => {
      if (!def.value) return true;
      const selected = paramValues[def.param];
      return !selected?.length || selected.includes(def.value(row));
    });
  });
}

function buildLabelSelector<T>(
  base: string,
  defs: FilterDef<T>[],
  paramValues: Record<string, string[]>,
) {
  let selector = base;
  for (const def of defs) {
    if (def.labelKey) selector = addLabel(selector, def.labelKey, paramValues[def.param] ?? []);
  }
  return selector || undefined;
}

/** Single data-driven list hook backing server, all-page, namespaced fan-out, and single-request sources. */
export function useKindList<T>(
  spec: ResourceKindSpec<T>,
  namespace: string,
  isAllNamespaces: boolean,
  filters: FilterState,
  sort: SortState,
) {
  const source = spec.source;
  const defs = source.mode === 'namespaced' ? [] : source.filters ?? [];
  const paramValues = useFilterParams(defs);
  const paramSig = defs.map((d) => (paramValues[d.param] ?? []).join(',')).join('|');

  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE);
  useEffect(() => {
    if (source.mode === 'server') setPage(1);
  }, [source.mode, namespace, paramSig, filters.name, filters.labelSelector, sort.key, sort.order]);

  const labelSelector = useMemo(
    () => buildLabelSelector(filters.labelSelector || '', defs, paramValues),
    [filters.labelSelector, paramSig],
  );
  const stateParam = defs.find((d) => d.serverParam === 'state');
  const stateValue = stateParam && paramValues[stateParam.param]?.length
    ? paramValues[stateParam.param].join(',')
    : undefined;

  const serverQuery = useQuery({
    queryKey: [spec.queryKey, namespace, page, pageSize, paramSig, sort.key, sort.order, filters.name, filters.labelSelector],
    queryFn: () =>
      source.mode === 'server'
        ? source.fetch(namespace, isAllNamespaces, {
            limit: pageSize,
            offset: (page - 1) * pageSize,
            sortBy: source.sortKeys[sort.key],
            sortOrder: sort.order,
            name: filters.name || undefined,
            labelSelector,
            state: stateValue,
          })
        : Promise.resolve({ items: [] as T[] }),
    enabled: source.mode === 'server',
    refetchInterval: (q) => (source.mode === 'server' && source.poll ? source.poll(q.state.data?.items ?? []) : false),
  });

  const allQuery = useListAll<T>(
    [spec.queryKey, isAllNamespaces ? 'all' : namespace, labelSelector ?? '', filters.name],
    (offset) =>
      source.mode === 'all'
        ? source.fetch(namespace, isAllNamespaces, {
            name: filters.name || undefined,
            labelSelector,
            limit: LIST_PAGE_SIZE,
            offset,
            sortOrder: 'desc',
          })
        : Promise.resolve({ items: [] as T[], total: 0 }),
    {
      enabled: source.mode === 'all',
      refetchInterval: (q) => (source.mode === 'all' && source.poll ? source.poll(q.state.data ?? []) : false),
    },
  );

  const nsQuery = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: source.mode === 'namespaced' && isAllNamespaces,
  });
  const namespaces = nsQuery.data?.namespaces || [];
  const perNsQueries = useQueries({
    queries:
      source.mode === 'namespaced' && isAllNamespaces
        ? namespaces.map((ns) => ({ queryKey: [spec.queryKey, ns], queryFn: () => source.fetch(ns) }))
        : [],
  });
  const singleNsQuery = useQuery({
    queryKey: [spec.queryKey, namespace],
    queryFn: () => (source.mode === 'namespaced' ? source.fetch(namespace) : Promise.resolve({ items: [] as T[] })),
    enabled: source.mode === 'namespaced' && !isAllNamespaces,
  });

  const singleQuery = useQuery({
    queryKey: [spec.queryKey, isAllNamespaces ? 'all' : namespace],
    queryFn: () => (source.mode === 'single' ? source.fetch(namespace, isAllNamespaces) : Promise.resolve({ items: [] as T[] })),
    enabled: source.mode === 'single',
  });

  let rawRows: T[] = [];
  let isLoading = false;
  let error: unknown = null;
  let forbidden = false;
  let onRetry = () => {};

  if (source.mode === 'server') {
    rawRows = serverQuery.data?.items ?? [];
    isLoading = serverQuery.isLoading;
    error = serverQuery.error;
    onRetry = () => void serverQuery.refetch();
  } else if (source.mode === 'all') {
    rawRows = allQuery.data ?? [];
    isLoading = allQuery.isLoading;
    error = allQuery.error;
    onRetry = () => void allQuery.refetch();
  } else if (source.mode === 'namespaced') {
    const seen = new Set<string>();
    const push = (list: T[]) => {
      for (const item of list) {
        const key = spec.getRowKey(item);
        if (!seen.has(key)) {
          seen.add(key);
          rawRows.push(item);
        }
      }
    };
    if (isAllNamespaces) {
      perNsQueries.forEach((q) => q.data && push(q.data.items));
      isLoading = nsQuery.isLoading || perNsQueries.some((q) => q.isLoading);
      error = nsQuery.error || namespacesError(perNsQueries);
      onRetry = () => void nsQuery.refetch();
    } else {
      if (singleNsQuery.data) push(singleNsQuery.data.items);
      isLoading = singleNsQuery.isLoading;
      error = singleNsQuery.error;
      onRetry = () => void singleNsQuery.refetch();
    }
  } else {
    rawRows = singleQuery.data?.items ?? [];
    isLoading = singleQuery.isLoading;
    forbidden = Boolean(singleQuery.error) && isForbiddenError(singleQuery.error);
    error = singleQuery.error && !forbidden ? singleQuery.error : null;
    onRetry = () => void singleQuery.refetch();
  }

  const rows = useMemo(() => {
    if (source.mode === 'server') return rawRows;
    const search = source.mode === 'all' ? source.search : source.search;
    return applyClientFilters(rawRows, filters.name, search, defs, paramValues);
  }, [rawRows, filters.name, paramSig, source.mode]);

  const selects = useFilterSelects(defs, rawRows, namespace, isAllNamespaces);
  const filtered = Boolean(
    filters.name ||
      filters.labelSelector ||
      defs.some((d) => (paramValues[d.param] ?? []).length > 0),
  );

  return {
    rows,
    isLoading,
    error,
    forbidden,
    filtered,
    onRetry,
    selects,
    selectionView: paramSig,
    pagination: source.mode === 'server' ? serverQuery.data?.pagination : undefined,
    page,
    pageSize,
    onPageChange: setPage,
    onPageSizeChange: (size: number) => {
      setPageSize(size);
      setPage(1);
    },
    onSortChange: () => setPage(1),
  };
}
