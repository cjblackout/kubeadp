import React from 'react';
import { ConfigMapKeySelectorInput } from '../api/client';
import Checkbox from './Checkbox';

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

export interface InstructionsEditorProps {
  value: ConfigMapKeySelectorInput;
  onChange: (value: ConfigMapKeySelectorInput) => void;
  idPrefix?: string;
}

/** A ConfigMap key holding instructions for the run. */
export default function InstructionsEditor({
  value,
  onChange,
  idPrefix = 'instructions',
}: InstructionsEditorProps) {
  const name = value.name ?? '';
  const key = value.key ?? '';
  const optional = Boolean(value.optional);

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <div>
          <label htmlFor={`${idPrefix}-name`} className={labelClass}>
            ConfigMap
          </label>
          <input
            type="text"
            id={`${idPrefix}-name`}
            value={name}
            onChange={(e) => onChange({ ...value, name: e.target.value })}
            placeholder="run-instructions"
            className={monoInputClass}
          />
        </div>
        <div>
          <label htmlFor={`${idPrefix}-key`} className={labelClass}>
            Key
          </label>
          <input
            type="text"
            id={`${idPrefix}-key`}
            value={key}
            onChange={(e) => onChange({ ...value, key: e.target.value })}
            placeholder="instructions.md"
            className={monoInputClass}
          />
        </div>
      </div>
      <Checkbox
        id={`${idPrefix}-optional`}
        checked={optional}
        onChange={(checked) => onChange({ ...value, optional: checked || undefined })}
        label="Continue if Instructions Missing"
      />
    </div>
  );
}
