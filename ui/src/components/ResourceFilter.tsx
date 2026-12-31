import React from 'react';
import MultiSelect, { type MultiSelectOption } from './MultiSelect';
import Checkbox from './Checkbox';
import { useFilterDraft } from '../hooks/useFilterState';
import { labelSelectorError } from '../utils/labels';

export interface FilterSelect {
  /** The URL parameter; several values are separated by commas. */
  param: string;
  label: string;
  options: MultiSelectOption[];
}

export interface ResourceFilterProps {
  placeholder?: string;
  /** For kinds that carry no labels. */
  hideLabels?: boolean;
  /** Dropdowns; one without options is left out. */
  selects?: FilterSelect[];
  /** Switches, on with the value `1` of their URL parameter. */
  toggles?: { param: string; label: string }[];
}

/** Apply and Clear of a filter, the same on every page. */
export function FilterButtons({
  onApply,
  onClear,
  canApply = true,
  canClear,
  size = 'md',
}: {
  onApply: () => void;
  onClear: () => void;
  canApply?: boolean;
  canClear: boolean;
  size?: 'sm' | 'md';
}) {
  const box = size === 'sm' ? 'px-2.5 py-1.5 max-sm:min-h-9 text-xs rounded-md' : 'px-4 py-2 text-sm rounded-lg';
  return (
    <div className="flex items-center gap-2">
      <button
        type="button"
        onClick={onApply}
        disabled={!canApply}
        className={`${box} always-dark font-medium text-white bg-stone-800 hover:bg-stone-700 active:bg-stone-900 disabled:opacity-50 disabled:cursor-not-allowed transition-colors shadow-sm`}
      >
        Apply
      </button>
      <button
        type="button"
        onClick={onClear}
        disabled={!canClear}
        className={`${box} font-medium text-stone-700 bg-white border border-stone-200 hover:bg-stone-50 disabled:opacity-50 disabled:cursor-not-allowed transition-colors shadow-sm`}
      >
        Clear
      </button>
    </div>
  );
}

/**
 * The filter of a list. Its parameters live in the URL (`name`, `labels` and
 * those of the dropdowns) and take effect with Apply.
 */
function ResourceFilter({ placeholder, hideLabels = false, selects = [], toggles = [] }: ResourceFilterProps) {
  const draft = useFilterDraft([
    'name',
    ...(hideLabels ? [] : ['labels']),
    ...selects.map((s) => s.param),
    ...toggles.map((t) => t.param),
  ]);
  const shown = selects.filter((s) => s.options.length > 0 || draft.value(s.param));

  const labelsError = hideLabels ? null : labelSelectorError(draft.value('labels'));
  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Enter' && !labelsError) draft.apply();
  };

  return (
    <div className="bg-white rounded-xl border-0 shadow-card overflow-visible">
      <div className="flex flex-wrap items-center gap-2 p-3">
        <div className="relative flex-1 min-w-[180px]">
          <svg className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
          <input
            type="text"
            value={draft.value('name')}
            onChange={(e) => draft.set('name', e.target.value)}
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
              value={draft.value('labels')}
              onChange={(e) => draft.set('labels', e.target.value)}
              onKeyDown={handleKeyDown}
              placeholder="Label selector (e.g. app=myapp)"
              aria-invalid={labelsError ? true : undefined}
              aria-describedby={labelsError ? 'label-selector-error' : undefined}
              className={`block w-full pl-9 pr-3 py-2 rounded-lg border ${labelsError ? 'border-red-300' : 'border-stone-200'} bg-stone-50 focus:bg-white focus:border-primary-400 focus:ring-1 focus:ring-primary-200 text-sm text-stone-700 placeholder:text-stone-400 transition-colors`}
            />
          </div>
        )}

        <FilterButtons onApply={draft.apply} onClear={draft.clear} canApply={draft.canApply && !labelsError} canClear={draft.canClear} />
      </div>
      {labelsError && (
        <p id="label-selector-error" role="alert" className="px-3 pb-2 -mt-1 text-xs text-red-600">
          {labelsError}
        </p>
      )}

      {(shown.length > 0 || toggles.length > 0) && (
        <div className="flex items-center gap-2 flex-wrap px-3 pb-3 pt-2.5 border-t border-stone-100">
          {shown.map((s) => (
            <MultiSelect
              key={s.param}
              label={s.label}
              options={s.options}
              selected={draft.value(s.param).split(',').filter(Boolean)}
              onChange={(values) => draft.set(s.param, values.join(','))}
            />
          ))}
          {toggles.map((t) => (
            <Checkbox
              key={t.param}
              label={t.label}
              checked={draft.value(t.param) === '1'}
              onChange={(on) => draft.set(t.param, on ? '1' : '')}
            />
          ))}
        </div>
      )}
    </div>
  );
}

export default ResourceFilter;
