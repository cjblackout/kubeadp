import { useState } from 'react';
import Select from './Select';
import Checkbox from './Checkbox';
import type { ValueOrSecretRefInput } from '../api/client';

const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm text-sm text-stone-700 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500 font-mono';
const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';

interface Props {
  id: string;
  label: string;
  value: ValueOrSecretRefInput | undefined;
  onChange: (next: ValueOrSecretRefInput | undefined) => void;
  valuePlaceholder?: string;
}

/**
 * A field that is either a literal value or a reference to a secret key,
 * matching the worker proxy "value or secretKeyRef" XValidation (exactly one).
 */
export default function SecretOrValueField({
  id,
  label,
  value,
  onChange,
  valuePlaceholder,
}: Props) {
  const [mode, setMode] = useState<'value' | 'secret'>(
    value?.secretKeyRef && !value.value ? 'secret' : 'value',
  );

  const setSecret = (patch: Partial<NonNullable<ValueOrSecretRefInput['secretKeyRef']>>) => {
    onChange({ value: undefined, secretKeyRef: { ...value?.secretKeyRef, ...patch } });
  };

  return (
    <div>
      <label htmlFor={id} className={labelClass}>
        {label}
      </label>
      <div className="space-y-2">
        <Select
          id={`${id}-mode`}
          value={mode}
          onChange={(v) => {
            setMode(v as 'value' | 'secret');
            if (v === 'secret') {
              onChange({ value: undefined, secretKeyRef: { name: '' } });
            } else {
              onChange({ value: '', secretKeyRef: undefined });
            }
          }}
          options={[
            { value: 'value', label: 'Literal Value' },
            { value: 'secret', label: 'Secret Reference' },
          ]}
        />
        {mode === 'value' ? (
          <input
            id={id}
            type="text"
            value={value?.value ?? ''}
            onChange={(e) => onChange({ value: e.target.value, secretKeyRef: undefined })}
            placeholder={valuePlaceholder}
            className={inputClass}
          />
        ) : (
          <div className="space-y-2">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              <input
                type="text"
                value={value?.secretKeyRef?.name ?? ''}
                onChange={(e) => setSecret({ name: e.target.value })}
                placeholder="Secret name"
                className={inputClass}
              />
              <input
                type="text"
                value={value?.secretKeyRef?.key ?? ''}
                onChange={(e) => setSecret({ key: e.target.value })}
                placeholder="Key (optional)"
                className={inputClass}
              />
            </div>
            <Checkbox
              id={`${id}-optional`}
              checked={value?.secretKeyRef?.optional ?? false}
              onChange={(checked) => setSecret({ optional: checked })}
              label="Optional"
            />
          </div>
        )}
      </div>
    </div>
  );
}
