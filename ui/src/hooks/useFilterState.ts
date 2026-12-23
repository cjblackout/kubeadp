import { useCallback } from 'react';
import { useSearchParams } from 'react-router-dom';

export interface FilterState {
  name: string;
  labelSelector: string;
}

export type SortOrder = 'asc' | 'desc';

export interface SortState {
  key: string;
  order: SortOrder;
}

/**
 * Custom hook for URL-based filter state persistence.
 * Reads and writes filter state to URL search params.
 */
export function useFilterState(): [FilterState, (filters: FilterState) => void] {
  const [searchParams, setSearchParams] = useSearchParams();

  const filters: FilterState = {
    name: searchParams.get('name') || '',
    labelSelector: searchParams.get('labels') || '',
  };

  const setFilters = useCallback(
    (newFilters: FilterState) => {
      const params = new URLSearchParams(searchParams);

      if (newFilters.name) {
        params.set('name', newFilters.name);
      } else {
        params.delete('name');
      }

      if (newFilters.labelSelector) {
        params.set('labels', newFilters.labelSelector);
      } else {
        params.delete('labels');
      }

      setSearchParams(params, { replace: true });
    },
    [searchParams, setSearchParams]
  );

  return [filters, setFilters];
}

/**
 * URL-persisted sort state (`sort` and `order` search params).
 */
export function useSortState(
  defaultKey: string,
  defaultOrder: SortOrder = 'asc'
): [SortState, (key: string) => void, (order: SortOrder) => void] {
  const [searchParams, setSearchParams] = useSearchParams();
  const key = searchParams.get('sort') || defaultKey;
  const rawOrder = searchParams.get('order');
  const order: SortOrder = rawOrder === 'asc' || rawOrder === 'desc' ? rawOrder : defaultOrder;

  const toggleSort = useCallback(
    (nextKey: string) => {
      const params = new URLSearchParams(searchParams);
      if (nextKey === key) {
        params.set('sort', nextKey);
        params.set('order', order === 'asc' ? 'desc' : 'asc');
      } else {
        params.set('sort', nextKey);
        params.set('order', 'asc');
      }
      setSearchParams(params, { replace: true });
    },
    [searchParams, setSearchParams, key, order]
  );

  const setOrder = useCallback(
    (nextOrder: SortOrder) => {
      const params = new URLSearchParams(searchParams);
      params.set('sort', key);
      params.set('order', nextOrder);
      setSearchParams(params, { replace: true });
    },
    [searchParams, setSearchParams, key]
  );

  return [{ key, order }, toggleSort, setOrder];
}

/**
 * URL-persisted comma-separated list filter param.
 */
export function useListParam(paramName: string): [string[], (values: string[]) => void] {
  const [searchParams, setSearchParams] = useSearchParams();
  const raw = searchParams.get(paramName) || '';
  const values = raw ? raw.split(',').filter(Boolean) : [];

  const setValues = useCallback(
    (next: string[]) => {
      const params = new URLSearchParams(searchParams);
      if (next.length > 0) {
        params.set(paramName, next.join(','));
      } else {
        params.delete(paramName);
      }
      setSearchParams(params, { replace: true });
    },
    [searchParams, setSearchParams, paramName]
  );

  return [values, setValues];
}

/**
 * URL-persisted scalar string filter param.
 */
export function useStringParam(paramName: string): [string, (value: string) => void] {
  const [searchParams, setSearchParams] = useSearchParams();
  const value = searchParams.get(paramName) || '';

  const setValue = useCallback(
    (next: string) => {
      const params = new URLSearchParams(searchParams);
      if (next) {
        params.set(paramName, next);
      } else {
        params.delete(paramName);
      }
      setSearchParams(params, { replace: true });
    },
    [searchParams, setSearchParams, paramName]
  );

  return [value, setValue];
}

export default useFilterState;
