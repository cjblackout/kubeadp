import React, { useEffect, useState } from 'react';
import { FilterButtons } from './ResourceFilter';
import Select from './Select';
import Choice, { choices } from './Choice';
import MultiSelect from './MultiSelect';
import Checkbox from './Checkbox';
import type { LogSourceOption } from '../utils/logTypes';
import {
  type LogFilters,
  MIN_LEVELS,
  TIME_RANGES,
  DEFAULT_FILTERS,
  DEFAULT_MAX_LINES,
  MAX_LINES_OPTIONS,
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
  'w-full rounded-md border border-stone-200 bg-white px-2 py-1.5 text-xs text-stone-700 placeholder:text-stone-400 focus:border-primary-300 focus:outline-none focus:ring-1 focus:ring-primary-100';
const LABEL = 'mb-1 block text-[10px] font-semibold text-stone-400';

export interface LogFilterBarProps {
  sources: LogSourceOption[];
  filters: LogFilters;
  maxLines: number;
  /** Called by Apply, Clear and by removing a chip. */
  onApply: (f: LogFilters, maxLines: number) => void;
  previous: boolean;
  onPreviousChange: (b: boolean) => void;
  canPrevious: boolean;
  /** Containers of the selected source; empty or one entry hides the selector. */
  containers: string[];
  container: string;
  onContainerChange: (c: string) => void;
  /** The objects, jobs and sessions that the loaded lines name. */
  present: { objects: string[]; jobs: string[]; sessions: string[] };
  /** Number of lines shown after filtering. */
  shown: number;
  /** Number of lines loaded. */
  loaded: number;
}

export const LogFilterBar: React.FC<LogFilterBarProps> = ({
  sources,
  filters,
  maxLines,
  onApply,
  previous,
  onPreviousChange,
  canPrevious,
  containers,
  container,
  onContainerChange,
  present,
  shown,
  loaded,
}) => {
  const isMobile = useMediaQuery('(max-width: 640px)');
  const [open, setOpen] = useState(!isMobile);
  // Start folded on phones, expanded on wider screens.
  useEffect(() => {
    setOpen(!isMobile);
  }, [isMobile]);

  // The choices take effect with Apply; the chips show the applied filters.
  const [draft, setDraft] = useState(filters);
  const [draftMax, setDraftMax] = useState(maxLines);
  useEffect(() => setDraft(filters), [filters]);
  useEffect(() => setDraftMax(maxLines), [maxLines]);
  const set = (patch: Partial<LogFilters>) => setDraft((d) => ({ ...d, ...patch }));
  const same = (a: LogFilters, b: LogFilters) => JSON.stringify(a) === JSON.stringify(b);
  const applied = same(draft, filters) && draftMax === maxLines;
  const cleared = same(filters, DEFAULT_FILTERS) && maxLines === DEFAULT_MAX_LINES;

  const sourceLabel = (id: string) => sources.find((s) => s.id === id)?.label ?? id;
  const chips = filterChips(filters, sourceLabel);
  const regexInvalid = draft.textIsRegex && draft.text !== '' && !isValidRegex(draft.text);

  const sourceOptions = sources.map((s) => ({
    value: s.id,
    label: s.label,
    group: s.group === 'control' ? 'Control Plane' : 'Agents',
  }));

  const containerOptions = containers.map((c) => ({ value: c, label: c }));

  return (
    <div className="rounded-xl border border-stone-200 bg-white" data-testid="log-filter-bar">
      {/* Bar header: toggle on phones, counter, clear. */}
      <div className="flex flex-wrap items-center gap-2 px-3 py-2">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          className={`flex items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-xs ${
            isMobile
              ? 'border-stone-200 bg-white text-stone-600 hover:border-stone-300'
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
        <span className="text-xs text-stone-500" data-testid="log-line-count">
          {shown} of {loaded} lines
        </span>
      </div>

      <div className={open ? 'block' : 'hidden'}>
        {/* Controls */}
        <form
          onSubmit={(e) => {
            e.preventDefault();
            onApply(draft, draftMax);
          }}
          className="flex flex-wrap items-end gap-3 border-t border-stone-100 px-3 py-3"
        >
          <div className="min-w-[160px]">
            <MultiSelect
              options={sourceOptions}
              selected={draft.sources}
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
              value={draft.minLevel}
              onChange={(v) => set({ minLevel: v })}
            />
          </div>
          <div className="w-36">
            <label className={LABEL} htmlFor="log-range">Time Range</label>
            <Select
              id="log-range"
              size="sm"
              options={TIME_RANGES.map((t) => ({ value: t.value, label: t.label }))}
              value={draft.timeRange}
              onChange={(v) => set({ timeRange: v as LogFilters['timeRange'] })}
            />
          </div>
          <div className="w-24">
            <label className={LABEL} htmlFor="log-max-lines">Max Lines</label>
            <Select
              id="log-max-lines"
              size="sm"
              options={MAX_LINES_OPTIONS.map((n) => ({ value: String(n), label: String(n) }))}
              value={String(draftMax)}
              onChange={(v) => setDraftMax(Number(v))}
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
            <Choice
              key={`object-${filters.object}`}
              id="log-object"
              size="sm"
              inputClassName={INPUT}
              emptyLabel="All"
              options={choices(present.objects)}
              example="Part of the name"
              value={draft.object}
              onChange={(object) => set({ object })}
            />
          </div>
          <div className="w-32">
            <label className={LABEL} htmlFor="log-job">Job</label>
            <Choice
              key={`job-${filters.job}`}
              id="log-job"
              size="sm"
              inputClassName={INPUT}
              emptyLabel="All"
              options={choices(present.jobs)}
              example="Part of the name"
              value={draft.job}
              onChange={(job) => set({ job })}
            />
          </div>
          <div className="w-32">
            <label className={LABEL} htmlFor="log-session">Session</label>
            <Choice
              key={`session-${filters.session}`}
              id="log-session"
              size="sm"
              inputClassName={INPUT}
              emptyLabel="All"
              options={choices(present.sessions)}
              example="Part of the name"
              value={draft.session}
              onChange={(session) => set({ session })}
            />
          </div>
          <div className="w-44">
            <label className={LABEL} htmlFor="log-text">Text</label>
            <input
              id="log-text"
              className={`${INPUT} ${regexInvalid ? 'border-rose-400 focus:border-rose-400 focus:ring-rose-100' : ''}`}
              placeholder="Search text"
              value={draft.text}
              onChange={(e) => set({ text: e.target.value })}
            />
            {regexInvalid && <span className="mt-1 block text-[10px] text-rose-500">Invalid regular expression</span>}
          </div>
          <div className="pb-1.5">
            <Checkbox
              id="log-regex"
              checked={draft.textIsRegex}
              onChange={(b) => set({ textIsRegex: b })}
              label="Regex"
            />
          </div>
          <div className="w-44">
            <label className={LABEL} htmlFor="log-field">Field</label>
            <div className="flex items-center gap-1">
              <input
                id="log-field"
                className={`${INPUT} w-1/2`}
                placeholder="key"
                value={draft.fieldKey}
                onChange={(e) => set({ fieldKey: e.target.value })}
              />
              <span className="text-xs text-stone-400">=</span>
              <input
                aria-label="Field value"
                className={`${INPUT} w-1/2`}
                placeholder="value"
                value={draft.fieldValue}
                onChange={(e) => set({ fieldValue: e.target.value })}
              />
            </div>
          </div>
          {canPrevious && (
            <div className="pb-1.5">
              <Checkbox
                id="log-previous"
                checked={previous}
                onChange={onPreviousChange}
                label="Previous Container"
              />
            </div>
          )}
          <FilterButtons
            onApply={() => onApply(draft, draftMax)}
            onClear={() => {
              setDraft(DEFAULT_FILTERS);
              setDraftMax(DEFAULT_MAX_LINES);
              onApply(DEFAULT_FILTERS, DEFAULT_MAX_LINES);
            }}
            canApply={!applied}
            canClear={!cleared || !applied}
          />
          <button type="submit" hidden aria-hidden="true" tabIndex={-1} />
        </form>

        {/* Active filters as removable chips */}
        {chips.length > 0 && (
          <div className="flex flex-wrap items-center gap-2 px-3 pb-3">
            {chips.map((chip) => (
              <button
                key={chip.key}
                type="button"
                onClick={() => onApply(removeChip(filters, chip.key), maxLines)}
                className="flex items-center gap-1 rounded-full bg-stone-100 px-2.5 py-1 text-xs text-stone-600 hover:bg-stone-200"
                data-testid="log-filter-chip"
                aria-label={`Remove Filter ${chip.label}`}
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
