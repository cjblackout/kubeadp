import React from 'react';
import type { CompactionInput } from '../api/client';

const monoInputClass =
  'w-full px-3 py-2 text-sm border border-stone-200 rounded-md bg-white text-stone-900 placeholder-stone-400 focus:outline-none focus:ring-2 focus:ring-stone-900/10 focus:border-stone-400 font-mono disabled:bg-stone-50 disabled:text-stone-500 disabled:cursor-not-allowed';
const inputClass =
  'w-full px-3 py-2 text-sm border border-stone-200 rounded-md bg-white text-stone-900 placeholder-stone-400 focus:outline-none focus:ring-2 focus:ring-stone-900/10 focus:border-stone-400 disabled:bg-stone-50 disabled:text-stone-500 disabled:cursor-not-allowed';
const selectClass =
  'w-full h-[38px] rounded-lg border border-stone-300 bg-white pl-3 pr-9 text-sm text-stone-900 focus:outline-none focus:ring-2 focus:ring-primary-500';

export type TriState = 'inherit' | 'on' | 'off';

const TRISTATE_OPTIONS: { value: TriState; label: string }[] = [
  { value: 'inherit', label: 'Inherited' },
  { value: 'on', label: 'On' },
  { value: 'off', label: 'Off' },
];

interface FieldHeadingProps {
  id: string;
  label: string;
  inherited?: boolean;
  hint?: string;
}

function FieldHeading({ id, label, inherited, hint }: FieldHeadingProps) {
  return (
    <div className="flex items-center gap-2 mb-1.5">
      <label htmlFor={id} className="block text-sm font-medium text-stone-700">
        {label}
      </label>
      {inherited && (
        <span className="text-xs text-stone-500">Inherited: {hint}</span>
      )}
    </div>
  );
}

function numString(v: number | undefined): string {
  return v === undefined || Number.isNaN(v) ? '' : String(v);
}

function parseNum(s: string): number | undefined {
  if (!s.trim()) return undefined;
  const n = Number(s);
  return Number.isNaN(n) ? undefined : n;
}

function triStateOf(v: boolean | undefined): TriState {
  if (v === undefined) return 'inherit';
  return v ? 'on' : 'off';
}

function triStateToBool(v: TriState): boolean | undefined {
  if (v === 'on') return true;
  if (v === 'off') return false;
  return undefined;
}

export interface CompactionSectionProps {
  /** The locally edited values (empty object when nothing set). */
  value?: CompactionInput;
  /** Effective inherited values from a template / agent defaults. */
  inherited?: CompactionInput;
  /** When true, show "Inherited: <value>" hints next to unset fields. */
  showInherited?: boolean;
  onChange: (patch: CompactionInput) => void;
  /** Which fields to show: the usual two, or the rest. */
  part: 'basic' | 'advanced';
}

export function CompactionSection({
  value = {},
  inherited = {},
  showInherited = false,
  onChange,
  part,
}: CompactionSectionProps) {
  const patch = (p: CompactionInput) => onChange({ ...value, ...p });

  const thresholdInherited =
    showInherited && value.thresholdTokens === undefined && inherited.thresholdTokens !== undefined;
  const keepInherited =
    showInherited && value.keepTokens === undefined && inherited.keepTokens !== undefined;
  const modelInherited =
    showInherited && !value.model && !!inherited.model;
  const instructionsInherited =
    showInherited && !value.instructions && !!inherited.instructions;
  const beforeRetryInherited =
    showInherited && value.beforeRetry === undefined && inherited.beforeRetry !== undefined;

  if (part === 'basic') {
    return (
      <div className="space-y-4">
        <p className="text-xs text-stone-500">
          Applies to every session and job, on every engine. Unset fields inherit from the template, then the platform defaults.
        </p>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div>
            <FieldHeading
              id="compaction-auto"
              label="Auto Compaction"
              inherited={showInherited && value.auto === undefined}
              hint={inherited.auto === undefined ? 'On' : inherited.auto ? 'On' : 'Off'}
            />
            <select
              id="compaction-auto"
              value={triStateOf(value.auto)}
              onChange={(e) => patch({ auto: triStateToBool(e.target.value as TriState) })}
              className={selectClass}
            >
              {TRISTATE_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
            <p className="text-xs text-stone-500 mt-1">
              Compacts automatically before the context is full. On by default.
            </p>
          </div>
          <div>
            <FieldHeading
              id="compaction-threshold-tokens"
              label="Threshold Tokens"
              inherited={thresholdInherited}
              hint={inherited.thresholdTokens?.toString()}
            />
            <input
              id="compaction-threshold-tokens"
              type="number"
              min={1000}
              value={numString(value.thresholdTokens)}
              onChange={(e) => patch({ thresholdTokens: parseNum(e.target.value) })}
              className={monoInputClass}
            />
            <p className="text-xs text-stone-500 mt-1">Context size in tokens. Minimum 1000.</p>
          </div>
        </div>
      </div>
    );
  }
  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <div>
          <FieldHeading
            id="compaction-before-retry"
            label="Compact Before Retry"
            inherited={beforeRetryInherited}
            hint={inherited.beforeRetry === undefined ? 'On' : inherited.beforeRetry ? 'On' : 'Off'}
          />
          <select
            id="compaction-before-retry"
            value={triStateOf(value.beforeRetry)}
            onChange={(e) => patch({ beforeRetry: triStateToBool(e.target.value as TriState) })}
            className={selectClass}
          >
            {TRISTATE_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
          <p className="text-xs text-stone-500 mt-1">
            Compacts the conversation before the job is retried. On by default.
          </p>
        </div>
        <div>
          <FieldHeading
            id="compaction-keep-tokens"
            label="Keep Tokens"
            inherited={keepInherited}
            hint={inherited.keepTokens?.toString()}
          />
          <input
            id="compaction-keep-tokens"
            type="number"
            min={0}
            value={numString(value.keepTokens)}
            onChange={(e) => patch({ keepTokens: parseNum(e.target.value) })}
            className={monoInputClass}
          />
          <p className="text-xs text-stone-500 mt-1">
            Newest tokens kept word for word. Smaller than the threshold.
          </p>
        </div>
      </div>
      <div>
        <FieldHeading
          id="compaction-model"
          label="Model"
          inherited={modelInherited}
          hint={inherited.model}
        />
        <input
          id="compaction-model"
          type="text"
          value={value.model ?? ''}
          onChange={(e) => patch({ model: e.target.value.trim() ? e.target.value : undefined })}
          className={monoInputClass}
        />
      </div>
      <div>
        <FieldHeading
          id="compaction-instructions"
          label="Instructions"
          inherited={instructionsInherited}
          hint={inherited.instructions}
        />
        <textarea
          id="compaction-instructions"
          value={value.instructions ?? ''}
          onChange={(e) =>
            patch({ instructions: e.target.value.trim() ? e.target.value : undefined })
          }
          rows={3}
          className={inputClass}
        />
      </div>
    </div>
  );
}
