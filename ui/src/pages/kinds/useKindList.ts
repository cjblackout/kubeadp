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
  // Each kind defines a fixed filter list, so hook call order stays stable.
  const values: Record<string, string[]> = {};
  for (const def of defs) {
    // eslint-disable-next-line react-hooks/rules-of-hooks
    values[def.param] = useListParam(def.param)[0];
  }
  return values;
}

function useFilterSelects<T>(
  defs: FilterDef<T>[],
  rows: T[],
  namespace: string,
  isAllNamespaces: boolean,
): FilterSelect[] {
  return defs.map((def) => {
    const isAsync = typeof def.options === 'function' && def.options.length === 2;
    // eslint-disable-next-line react-hooks/rules-of-hooks
    const { data } = useQuery({
      queryKey: [`filter-opts-${def.param}`, namespace, isAllNamespaces],
      queryFn: () => (def.options as (ns: string, all: boolean) => Promise<string[]>)(namespace, isAllNamespaces),
      enabled: isAsync,
      staleTime: 60_000,
    });
    const toOpts = (list: string[]) => [...new Set(list)].map((v) => ({ value: v, label: v }));
    const options = Array.isArray(def.options)
      ? def.options
      : isAsync
        ? toOpts(data ?? [])
        : toOpts((def.options as (r: T[]) => string[])(rows).sort());
    return { param: def.param, label: def.label, options };
  });
}

/** Single data-driven list hook backing server, all-page, namespaced, and single sources. */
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

  const labelSelector = useMemo(() => {
    let sel = filters.labelSelector || '';
    for (const def of defs) {
      if (def.labelKey) sel = addLabel(sel, def.labelKey, paramValues[def.param] ?? []);
    }
    return sel || undefined;
  }, [filters.labelSelector, paramSig]);

  const stateParam = defs.find((d) => d.serverParam === 'state');
  const stateValue = stateParam && paramValues[stateParam.param]?.length
    ? paramValues[stateParam.param].join(',')
    : undefined;

  const serverQ = useQuery({
    queryKey: [spec.queryKey, namespace, page, pageSize, paramSig, sort.key, sort.order, filters.name, filters.labelSelector],
    queryFn: () =>
      source.mode === 'server'
        ? source.fetch(namespace, isAllNamespaces, {
            limit: pageSize, offset: (page - 1) * pageSize, sortBy: source.sortKeys[sort.key],
            sortOrder: sort.order, name: filters.name || undefined, labelSelector, state: stateValue,
          })
        : Promise.resolve<{ items: T[]; pagination?: { totalCount: number; hasMore: boolean } }>({ items: [] }),
    enabled: source.mode === 'server',
    refetchInterval: (q) => (source.mode === 'server' && source.poll ? source.poll(q.state.data?.items ?? []) : false),
  });

  const allQ = useListAll<T>(
    [spec.queryKey, isAllNamespaces ? 'all' : namespace, labelSelector ?? '', filters.name],
    (offset) =>
      source.mode === 'all'
        ? source.fetch(namespace, isAllNamespaces, { name: filters.name || undefined, labelSelector, limit: LIST_PAGE_SIZE, offset, sortOrder: 'desc' })
        : Promise.resolve({ items: [] as T[], total: 0 }),
    { enabled: source.mode === 'all', refetchInterval: (q) => (source.mode === 'all' && source.poll ? source.poll(q.state.data ?? []) : false) },
  );

  const nsQ = useQuery({ queryKey: ['namespaces'], queryFn: () => api.getNamespaces(), enabled: source.mode === 'namespaced' && isAllNamespaces });
  const namespaces = nsQ.data?.namespaces || [];
  const perNsQs = useQueries({
    queries: source.mode === 'namespaced' && isAllNamespaces
      ? namespaces.map((ns) => ({ queryKey: [spec.queryKey, ns], queryFn: () => source.fetch(ns) }))
      : [],
  });
  const singleNsQ = useQuery({
    queryKey: [spec.queryKey, namespace],
    queryFn: () => (source.mode === 'namespaced' ? source.fetch(namespace) : Promise.resolve({ items: [] as T[] })),
    enabled: source.mode === 'namespaced' && !isAllNamespaces,
  });
  const singleQ = useQuery({
    queryKey: [spec.queryKey, isAllNamespaces ? 'all' : namespace],
    queryFn: () => (source.mode === 'single' ? source.fetch(namespace, isAllNamespaces) : Promise.resolve({ items: [] as T[] })),
    enabled: source.mode === 'single',
  });

  const state = (() => {
    if (source.mode === 'server') {
      return { raw: serverQ.data?.items ?? [], isLoading: serverQ.isLoading, error: serverQ.error, forbidden: false, onRetry: () => void serverQ.refetch() };
    }
    if (source.mode === 'all') {
      return { raw: allQ.data ?? [], isLoading: allQ.isLoading, error: allQ.error, forbidden: false, onRetry: () => void allQ.refetch() };
    }
    if (source.mode === 'namespaced') {
      const seen = new Set<string>();
      const raw: T[] = [];
      const lists = isAllNamespaces ? perNsQs.map((q) => q.data?.items ?? []) : [singleNsQ.data?.items ?? []];
      for (const list of lists) {
        for (const item of list) {
          const key = spec.getRowKey(item);
          if (!seen.has(key)) { seen.add(key); raw.push(item); }
        }
      }
      return isAllNamespaces
        ? { raw, isLoading: nsQ.isLoading || perNsQs.some((q) => q.isLoading), error: nsQ.error || namespacesError(perNsQs), forbidden: false, onRetry: () => void nsQ.refetch() }
        : { raw, isLoading: singleNsQ.isLoading, error: singleNsQ.error, forbidden: false, onRetry: () => void singleNsQ.refetch() };
    }
    const forbidden = Boolean(singleQ.error) && isForbiddenError(singleQ.error);
    return { raw: singleQ.data?.items ?? [], isLoading: singleQ.isLoading, error: singleQ.error && !forbidden ? singleQ.error : null, forbidden, onRetry: () => void singleQ.refetch() };
  })();

  const rows = useMemo(() => {
    if (source.mode === 'server') return state.raw;
    const q = filters.name.trim().toLowerCase();
    return state.raw.filter((row) => {
      if (q && source.search && !source.search(row).some((text) => text.toLowerCase().includes(q))) return false;
      return defs.every((def) => !def.value || !paramValues[def.param]?.length || paramValues[def.param].includes(def.value(row)));
    });
  }, [state.raw, filters.name, paramSig, source.mode]);

  const selects = useFilterSelects(defs, state.raw, namespace, isAllNamespaces);
  const filtered = Boolean(filters.name || filters.labelSelector || defs.some((d) => (paramValues[d.param] ?? []).length > 0));
  return {
    rows, isLoading: state.isLoading, error: state.error, forbidden: state.forbidden, filtered,
    onRetry: state.onRetry, selects, selectionView: paramSig,
    pagination: source.mode === 'server' ? serverQ.data?.pagination : undefined,
    page, pageSize, onPageChange: setPage, onPageSizeChange: (size: number) => { setPageSize(size); setPage(1); }, onSortChange: () => setPage(1),
  };
}
