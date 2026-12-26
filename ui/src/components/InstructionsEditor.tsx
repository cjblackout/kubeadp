import React from 'react';
import { ConfigMapKeySelectorInput } from '../api/client';
import Checkbox from './Checkbox';
import FormField from './FormField';
import KeyPicker from './KeyPicker';
import ReferencePicker from './ReferencePicker';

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
          <KeyPicker
            id={`${idPrefix}-key`}
            kind="configmap"
            namespace={namespace}
            name={name}
            value={key}
            onChange={(next) => onChange({ ...value, key: next })}
            example="instructions.md"
          />
        </FormField>
      </div>
      <Checkbox
        id={`${idPrefix}-optional`}
        checked={optional}
        onChange={(checked) => onChange({ ...value, optional: checked || undefined })}
        label="Optional Reference"
      />
    </div>
  );
}
