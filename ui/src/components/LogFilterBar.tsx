import React, { useEffect, useState } from 'react';
import Select from './Select';
import MultiSelect from './MultiSelect';
import Checkbox from './Checkbox';
import type { LogSourceOption } from '../utils/logTypes';
import {
  type LogFilters,
  MIN_LEVELS,
  TIME_RANGES,
  DEFAULT_FILTERS,
  filterChips,
  removeChip,
  isValidRegex,
} from '../utils/logFilters';

// Track a CSS media query (used to fold the filters behind a button on phones).
// Falls back to "no match" when matchMedia is unavailable (e.g. in tests).
function useMediaQuery(query: string): boolean {
  const getMatches = () =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia(query).matches
      : false;
  const [matches, setMatches] = useState(getMatches);
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
    const mql = window.matchMedia(query);
    const onChange = () => setMatches(mql.matches);
    mql.addEventListener('change', onChange);
    return () => mql.removeEventListener('change', onChange);
  }, [query]);
  return matches;
}

const INPUT =
  'w-full rounded-md border border-stone-200 bg-white px-2 py-1.5 text-xs text-stone-700 placeholder:text-stone-400 focus:border-primary-300 focus:outline-none focus:ring-1 focus:ring-primary-100 dark:border-stone-700 dark:bg-stone-900 dark:text-stone-200 dark:placeholder:text-stone-500';
const LABEL = 'mb-1 block text-[10px] font-semibold uppercase tracking-wide text-stone-400';

export interface LogFilterBarProps {
  sources: LogSourceOption[];
  filters: LogFilters;
  onFiltersChange: (f: LogFilters) => void;
  follow: boolean;
  onFollowChange: (b: boolean) => void;
  previous: boolean;
  onPreviousChange: (b: boolean) => void;
  canPrevious: boolean;
  /** Containers of the selected source; empty or one entry hides the selector. */
  containers: string[];
  container: string;
  onContainerChange: (c: string) => void;
  /** Number of lines shown after filtering. */
  shown: number;
  /** Number of lines loaded. */
  loaded: number;
}

export const LogFilterBar: React.FC<LogFilterBarProps> = ({
  sources,
  filters,
  onFiltersChange,
  follow,
  onFollowChange,
  previous,
  onPreviousChange,
  canPrevious,
  containers,
  container,
  onContainerChange,
  shown,
  loaded,
}) => {
  const isMobile = useMediaQuery('(max-width: 640px)');
  const [open, setOpen] = useState(!isMobile);
  // Start folded on phones, expanded on wider screens.
  useEffect(() => {
    setOpen(!isMobile);
  }, [isMobile]);

  const set = (patch: Partial<LogFilters>) => onFiltersChange({ ...filters, ...patch });

  const sourceLabel = (id: string) => sources.find((s) => s.id === id)?.label ?? id;
  const chips = filterChips(filters, sourceLabel);
  const regexInvalid = filters.textIsRegex && filters.text !== '' && !isValidRegex(filters.text);

  const sourceOptions = sources.map((s) => ({
    value: s.id,
    label: s.label,
    group: s.group === 'control' ? 'Control Plane' : 'Agents',
  }));

  const containerOptions = containers.map((c) => ({ value: c, label: c }));

  return (
    <div className="rounded-xl border border-stone-200 bg-white dark:border-stone-800 dark:bg-stone-900" data-testid="log-filter-bar">
      {/* Bar header: toggle on phones, counter, clear. */}
      <div className="flex flex-wrap items-center gap-2 px-3 py-2">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          className={`flex items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-xs ${
            isMobile
              ? 'border-stone-200 bg-white text-stone-600 hover:border-stone-300 dark:border-stone-700 dark:bg-stone-900 dark:text-stone-300'
              : 'hidden'
          }`}
          aria-expanded={open}
        >
          Filters
          {chips.length > 0 && (
            <span className="rounded-full bg-primary-100 px-1.5 text-[10px] font-medium text-primary-700 dark:bg-primary-900/40 dark:text-primary-300">
              {chips.length}
            </span>
          )}
        </button>
        <span className="text-xs text-stone-500 dark:text-stone-400" data-testid="log-line-count">
          {shown} of {loaded} lines
        </span>
        {chips.length > 0 && (
          <button
            type="button"
            onClick={() => onFiltersChange({ ...DEFAULT_FILTERS })}
            className="ml-auto rounded-md px-2 py-1 text-xs text-stone-500 hover:text-stone-700 dark:text-stone-400 dark:hover:text-stone-200"
          >
            Clear Filters
          </button>
        )}
      </div>

      <div className={open ? 'block' : 'hidden'}>
        {/* Controls */}
        <div className="flex flex-wrap items-end gap-3 border-t border-stone-100 px-3 py-3 dark:border-stone-800">
          <div className="min-w-[160px]">
            <span className={LABEL}>Source</span>
            <MultiSelect
              options={sourceOptions}
              selected={filters.sources}
              onChange={(sources) => set({ sources })}
              label="Source"
              allLabel="Default"
            />
          </div>
          <div className="w-24">
            <label className={LABEL} htmlFor="log-level">Level</label>
            <Select
              id="log-level"
              size="sm"
              options={MIN_LEVELS.map((l) => ({ value: l.value, label: l.label }))}
              value={filters.minLevel}
              onChange={(v) => set({ minLevel: v })}
            />
          </div>
          <div className="w-36">
            <label className={LABEL} htmlFor="log-range">Time Range</label>
            <Select
              id="log-range"
              size="sm"
              options={TIME_RANGES.map((t) => ({ value: t.value, label: t.label }))}
              value={filters.timeRange}
              onChange={(v) => set({ timeRange: v as LogFilters['timeRange'] })}
            />
          </div>
          {containers.length > 1 && (
            <div className="w-40">
              <label className={LABEL} htmlFor="log-container">Container</label>
              <Select
                id="log-container"
                size="sm"
                options={containerOptions}
                value={container}
                onChange={onContainerChange}
              />
            </div>
          )}
          <div className="w-32">
            <label className={LABEL} htmlFor="log-object">Object</label>
            <input
              id="log-object"
              className={INPUT}
              placeholder="Filter by object"
              value={filters.object}
              onChange={(e) => set({ object: e.target.value })}
            />
          </div>
          <div className="w-32">
            <label className={LABEL} htmlFor="log-job">Job</label>
            <input
              id="log-job"
              className={INPUT}
              placeholder="Filter by job"
              value={filters.job}
              onChange={(e) => set({ job: e.target.value })}
            />
          </div>
          <div className="w-32">
            <label className={LABEL} htmlFor="log-session">Session</label>
            <input
              id="log-session"
              className={INPUT}
              placeholder="Filter by session"
              value={filters.session}
              onChange={(e) => set({ session: e.target.value })}
            />
          </div>
          <div className="w-44">
            <label className={LABEL} htmlFor="log-text">Text</label>
            <input
              id="log-text"
              className={`${INPUT} ${regexInvalid ? 'border-rose-400 focus:border-rose-400 focus:ring-rose-100' : ''}`}
              placeholder="Search plain or regular expression"
              value={filters.text}
              onChange={(e) => set({ text: e.target.value })}
            />
            {regexInvalid && <span className="mt-1 block text-[10px] text-rose-500">Invalid regular expression</span>}
          </div>
          <div className="w-44">
            <label className={LABEL} htmlFor="log-field">Field</label>
            <div className="flex items-center gap-1">
              <input
                id="log-field"
                className={`${INPUT} w-1/2`}
                placeholder="key"
                value={filters.fieldKey}
                onChange={(e) => set({ fieldKey: e.target.value })}
              />
              <span className="text-xs text-stone-400">=</span>
              <input
                aria-label="Field value"
                className={`${INPUT} w-1/2`}
                placeholder="value"
                value={filters.fieldValue}
                onChange={(e) => set({ fieldValue: e.target.value })}
              />
            </div>
          </div>
          <div className="flex items-center gap-4 pb-1.5">
            <Checkbox
              id="log-regex"
              checked={filters.textIsRegex}
              onChange={(b) => set({ textIsRegex: b })}
              label="Regex"
            />
            {canPrevious && (
              <Checkbox
                id="log-previous"
                checked={previous}
                onChange={onPreviousChange}
                label="Previous Container"
              />
            )}
            <Checkbox id="log-follow" checked={follow} onChange={onFollowChange} label="Follow" />
          </div>
        </div>

        {/* Active filters as removable chips */}
        {chips.length > 0 && (
          <div className="flex flex-wrap items-center gap-2 px-3 pb-3">
            {chips.map((chip) => (
              <button
                key={chip.key}
                type="button"
                onClick={() => onFiltersChange(removeChip(filters, chip.key))}
                className="flex items-center gap-1 rounded-full bg-stone-100 px-2.5 py-1 text-xs text-stone-600 hover:bg-stone-200 dark:bg-stone-800 dark:text-stone-300 dark:hover:bg-stone-700"
                data-testid="log-filter-chip"
              >
                {chip.label}
                <span aria-hidden="true" className="text-stone-400">
                  ×
                </span>
              </button>
            ))}
          </div>
        )}
      </div>
    </div>
  );
};

export default LogFilterBar;
