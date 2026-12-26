import React from 'react';
import { ConfigMapKeySelectorInput } from '../api/client';
import Checkbox from './Checkbox';
import FormField from './FormField';
import ReferencePicker from './ReferencePicker';
import { monoInputClass } from '../lib/formStyles';


export interface InstructionsEditorProps {
  value: ConfigMapKeySelectorInput;
  onChange: (value: ConfigMapKeySelectorInput) => void;
  namespace?: string;
  idPrefix?: string;
}

/** A ConfigMap key holding instructions for the run. */
export default function InstructionsEditor({
  value,
  onChange,
  namespace,
  idPrefix = 'instructions',
}: InstructionsEditorProps) {
  const name = value.name ?? '';
  const key = value.key ?? '';
  const optional = Boolean(value.optional);

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <FormField id={`${idPrefix}-name`} label="ConfigMap">
          <ReferencePicker
            id={`${idPrefix}-name`}
            kind="configmap"
            namespace={namespace}
            value={name}
            onChange={(next) => onChange({ ...value, name: next })}
            includeEmpty
            allowCustom
          />
        </FormField>
        <FormField id={`${idPrefix}-key`} label="Key">
          <input
            type="text"
            id={`${idPrefix}-key`}
            value={key}
            onChange={(e) => onChange({ ...value, key: e.target.value })}
            placeholder="instructions.md"
            className={monoInputClass}
          />
        </FormField>
      </div>
      <Checkbox
        id={`${idPrefix}-optional`}
        checked={optional}
        onChange={(checked) => onChange({ ...value, optional: checked || undefined })}
        label="Start Without Instructions if They Are Missing"
      />
    </div>
  );
}
