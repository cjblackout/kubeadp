import React from 'react';
import { ConfigMapKeySelectorInput } from '../api/client';
import Checkbox from './Checkbox';
import { labelClass, monoInputClass } from '../lib/formStyles';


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
