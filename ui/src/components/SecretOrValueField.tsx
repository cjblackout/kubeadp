import { useState } from 'react';
import Select from './Select';
import Checkbox from './Checkbox';
import type { ValueOrSecretRefInput } from '../api/client';
import { labelClass, monoInputClass as inputClass } from '../lib/formStyles';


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
          aria-label={`${label} Source`}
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
            { value: 'value', label: 'Written here' },
            { value: 'secret', label: 'From a Secret' },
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
                aria-label={`${label} Secret`}
                placeholder="Secret"
                className={inputClass}
              />
              <input
                type="text"
                value={value?.secretKeyRef?.key ?? ''}
                onChange={(e) => setSecret({ key: e.target.value })}
                aria-label={`${label} Key`}
                placeholder="Key"
                className={inputClass}
              />
            </div>
            <Checkbox
              id={`${id}-optional`}
              checked={value?.secretKeyRef?.optional ?? false}
              onChange={(checked) => setSecret({ optional: checked })}
              label="Start Without the Secret if It Is Missing"
            />
          </div>
        )}
      </div>
    </div>
  );
}
