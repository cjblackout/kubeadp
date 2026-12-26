// Copyright Contributors to the kubeadp project
import { useRef } from 'react';
import { useQuery, type UseQueryOptions } from '@tanstack/react-query';

// The server caps a single list response at 100 items (the filter handler
// clamps `limit` to at most 100 and defaults it to 20), so a caller that
// asks for more than 100 silently gets only the first page. Callers that
// need the whole collection therefore page through the list endpoint.

export const LIST_PAGE_SIZE = 100;

export interface PageResult<T> {
  items: T[];
  total: number;
}

// Safety bound so a server that keeps reporting a growing total cannot
// turn a list request into an endless loop.
const MAX_OFFSET = 100_000;

/**
 * Pages through a list endpoint with `limit` of {@link LIST_PAGE_SIZE} and a
 * growing offset until the server reports that all items have been
 * delivered, then resolves with the combined list in server order.
 */
export async function fetchAllPages<T>(
  fetchPage: (offset: number) => Promise<PageResult<T>>,
): Promise<T[]> {
  const items: T[] = [];
  let offset = 0;
  for (;;) {
    const page = await fetchPage(offset);
    const total =
      typeof page.total === 'number' ? page.total : items.length + page.items.length;
    items.push(...page.items);
    if (page.items.length === 0 || items.length >= total || offset >= MAX_OFFSET) break;
    offset = items.length;
  }
  return items;
}

export type ListAllOptions<T> = Omit<UseQueryOptions<T[], Error>, 'queryKey' | 'queryFn'>;

/**
 * Like useQuery, but the collection is fetched in full: the fetcher is
 * called with a growing offset until the server's total is reached, so
 * lists longer than one page are not silently truncated. Returns the
 * combined item array as `data`.
 */
export function useListAll<T>(
  queryKey: readonly unknown[],
  fetchPage: (offset: number) => Promise<PageResult<T>>,
  options?: ListAllOptions<T>,
) {
  const fetchRef = useRef(fetchPage);
  fetchRef.current = fetchPage;
  return useQuery<T[], Error>({
    queryKey,
    queryFn: () => fetchAllPages((offset) => fetchRef.current(offset)),
    ...options,
  });
}
