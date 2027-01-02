// Copyright Contributors to the kubeadp project

import type React from 'react';
import { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQueries, useQuery } from '@tanstack/react-query';
import api, { namespacesError } from '../../api/client';
import type { ResourceColumn } from '../../components/ResourceTable';
import TimeAgo from '../../components/TimeAgo';
import { appendLabelSelector } from '../../utils/labels';
import type { NsRow } from './types';

export const none = <span className="text-xs text-stone-400 font-mono">—</span>;

export function monoLink(to: string, text: string) {
  return (
    <Link to={to} className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors">
      {text}
    </Link>
  );
}

export function addLabel(selector: string, key: string, values: string[]) {
  if (values.length === 1) return appendLabelSelector(selector, `${key}=${values[0]}`);
  if (values.length > 1) return appendLabelSelector(selector, `${key} in (${values.join(',')})`);
  return selector;
}

export function nsCol<T>(
  all: boolean,
  get: (row: T) => string,
  muted = false,
): ResourceColumn<T>[] {
  if (!all) return [];
  return [
    {
      key: 'namespace',
      label: 'Namespace',
      mobileLabel: 'Namespace',
      sortValue: get,
      render: (row) => (
        <span className={`${muted ? 'text-stone-400' : 'text-stone-500'} text-xs font-mono`}>
          {get(row)}
        </span>
      ),
    },
  ];
}

export function ageCol<T>(
  get: (row: T) => string | undefined,
  key = 'age',
  sortable?: boolean,
): ResourceColumn<T> {
  return {
    key,
    label: 'Age',
    mobileLabel: 'Age',
    sortable,
    sortValue: (row) => {
      const date = get(row);
      return date ? new Date(date).getTime() : 0;
    },
    render: (row) => {
      const date = get(row);
      return <span className="text-xs text-stone-500">{date ? <TimeAgo age date={date} /> : '—'}</span>;
    },
  };
}

export function countCol<T>(
  key: string,
  label: string,
  get: (row: T) => number,
): ResourceColumn<T> {
  return {
    key,
    label,
    mobileLabel: label,
    align: 'right',
    sortValue: get,
    render: (row) => <span className="text-xs font-mono text-stone-600">{get(row)}</span>,
  };
}

export function nameLink<T>(
  to: (row: T) => string,
  content: (row: T) => React.ReactNode,
  sortValue: (row: T) => string,
): ResourceColumn<T> {
  return {
    key: 'name',
    label: 'Name',
    mobileRole: 'name',
    sortValue,
    render: (row) => (
      <Link
        to={to(row)}
        className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
      >
        {content(row)}
      </Link>
    ),
  };
}

export function projectCell(ns: string, project?: string, repo?: string, stack = false) {
  if (!project) return none;
  return (
    <div className={stack ? 'flex flex-col' : 'flex items-center gap-1.5 min-w-0'}>
      <Link
        to={`/projects/${ns}/${project}`}
        className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors truncate"
      >
        {project}
      </Link>
      {repo && repo !== project && (
        <span className="text-[11px] text-stone-400 font-mono truncate max-w-[120px]" title={repo}>
          {repo}
        </span>
      )}
    </div>
  );
}

export function useNamespacedList<T, R>(
  key: string,
  ns: string,
  all: boolean,
  fetch: (namespace: string) => Promise<R>,
  pick: (res: R) => T[],
  idOf: (item: T, namespace: string) => string,
  match: (item: T, namespace: string, query: string) => boolean,
  q: string,
) {
  const nsQuery = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: all,
  });
  const namespaces = nsQuery.data?.namespaces || [];
  const perNs = useQueries({
    queries: namespaces.map((n) => ({ queryKey: [key, n], queryFn: () => fetch(n) })),
  });
  const single = useQuery({
    queryKey: [key, ns],
    queryFn: () => fetch(ns),
    enabled: !all,
  });
  const seen = new Set<string>();
  const rows: NsRow<T>[] = [];
  const push = (item: T, n: string) => {
    const id = idOf(item, n);
    if (seen.has(id)) return;
    seen.add(id);
    rows.push({ item, namespace: n });
  };
  if (all) {
    perNs.forEach((p, i) => {
      if (p.data) pick(p.data).forEach((it) => push(it, namespaces[i]));
    });
  } else if (single.data) {
    pick(single.data).forEach((it) => push(it, ns));
  }
  const query = q.toLowerCase();
  return {
    rows: query ? rows.filter((r) => match(r.item, r.namespace, query)) : rows,
    isLoading: all ? nsQuery.isLoading || perNs.some((p) => p.isLoading) : single.isLoading,
    error: all ? nsQuery.error || namespacesError(perNs) : single.error,
    onRetry: () => void (all ? nsQuery.refetch() : single.refetch()),
  };
}

export function useFilterOptions(key: string, ns: string, fetcher: () => Promise<string[]>) {
  const { data } = useQuery({ queryKey: [key, ns], queryFn: fetcher, staleTime: 60_000 });
  return useMemo(() => [...new Set(data ?? [])].map((v) => ({ value: v, label: v })), [data]);
}
