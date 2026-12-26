import React, { useState, useCallback, useEffect } from 'react';
import type { FilterState } from '../hooks/useFilterState';

interface ResourceFilterProps {
  onFilterChange: (filters: FilterState) => void;
  filters: FilterState;
  placeholder?: string;
  /** For kinds that carry no labels. */
  hideLabels?: boolean;
  children?: React.ReactNode;
  /** Whether one of the filters in `children` is set. */
  childrenActive?: boolean;
  /** Resets the filters in `children`. */
  onClear?: () => void;
}

/** Apply and Clear of a filter, the same on every page. */
export function FilterButtons({
  onApply,
  onClear,
  canApply = true,
  canClear,
}: {
  onApply: () => void;
  onClear: () => void;
  canApply?: boolean;
  canClear: boolean;
}) {
  return (
    <div className="flex items-center gap-2">
      <button
        type="button"
        onClick={onApply}
        disabled={!canApply}
        className="always-dark px-4 py-2 text-sm font-medium text-white bg-stone-800 rounded-lg hover:bg-stone-700 active:bg-stone-900 disabled:opacity-50 disabled:cursor-not-allowed transition-colors shadow-sm"
      >
        Apply
      </button>
      <button
        type="button"
        onClick={onClear}
        disabled={!canClear}
        className="px-4 py-2 text-sm font-medium text-stone-700 bg-white border border-stone-200 rounded-lg hover:bg-stone-50 disabled:opacity-50 disabled:cursor-not-allowed transition-colors shadow-sm"
      >
        Clear
      </button>
    </div>
  );
}

function ResourceFilter({ onFilterChange, filters, placeholder, hideLabels = false, children, childrenActive = false, onClear }: ResourceFilterProps) {
  const [name, setName] = useState(filters.name);
  const [labelSelector, setLabelSelector] = useState(filters.labelSelector);

  useEffect(() => {
    setName(filters.name);
    setLabelSelector(filters.labelSelector);
  }, [filters.name, filters.labelSelector]);

  const handleApply = useCallback(() => {
    onFilterChange({ name, labelSelector });
  }, [name, labelSelector, onFilterChange]);

  const handleClear = useCallback(() => {
    setName('');
    setLabelSelector('');
    onFilterChange({ name: '', labelSelector: '' });
    onClear?.();
  }, [onFilterChange, onClear]);

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      if (e.key === 'Enter') {
        handleApply();
      }
    },
    [handleApply]
  );

  const hasFilters = !!name || !!labelSelector || childrenActive;

  return (
    <div className="bg-white rounded-xl border-0 shadow-card overflow-visible">
      <div className="flex flex-wrap items-center gap-2 p-3">
        <div className="relative flex-1 min-w-[180px]">
          <svg className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            onKeyDown={handleKeyDown}
            placeholder={placeholder || 'Filter by name'}
            className="block w-full pl-9 pr-3 py-2 rounded-lg border border-stone-200 bg-stone-50 focus:bg-white focus:border-primary-400 focus:ring-1 focus:ring-primary-200 text-sm text-stone-700 placeholder:text-stone-400 transition-colors"
          />
        </div>

        {!hideLabels && (
          <div className="relative flex-1 min-w-[180px]">
            <svg className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <path d="M20.59 13.41l-7.17 7.17a2 2 0 01-2.83 0L2 12V2h10l8.59 8.59a2 2 0 010 2.82z" />
              <line x1="7" y1="7" x2="7.01" y2="7" />
            </svg>
            <input
              type="text"
              value={labelSelector}
              onChange={(e) => setLabelSelector(e.target.value)}
              onKeyDown={handleKeyDown}
              placeholder="Label selector (e.g. app=myapp)"
              className="block w-full pl-9 pr-3 py-2 rounded-lg border border-stone-200 bg-stone-50 focus:bg-white focus:border-primary-400 focus:ring-1 focus:ring-primary-200 text-sm text-stone-700 placeholder:text-stone-400 transition-colors"
            />
          </div>
        )}

        <FilterButtons onApply={handleApply} onClear={handleClear} canClear={hasFilters} />
      </div>

      {children && (
        <div className="flex items-center gap-2 flex-wrap px-3 pb-3 pt-2.5 border-t border-stone-100">
          {children}
        </div>
      )}
    </div>
  );
}

export default ResourceFilter;
