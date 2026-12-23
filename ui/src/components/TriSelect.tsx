// Copyright Contributors to the kubeadp project
import React from 'react';
import Select from './Select';

export type TriValue = '' | 'true' | 'false';

export function boolToTri(v: boolean | undefined): TriValue {
  return v === undefined ? '' : v ? 'true' : 'false';
}

export function triToBool(v: TriValue): boolean | undefined {
  return v === '' ? undefined : v === 'true';
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';
const helpClass = 'mt-1 text-xs text-stone-400';

export function triOptions(effectiveDefault?: 'On' | 'Off') {
  return [
    { value: '', label: effectiveDefault ? `Default (${effectiveDefault})` : 'Default' },
    { value: 'true', label: 'On' },
    { value: 'false', label: 'Off' },
  ];
}

interface TriSelectProps {
  id: string;
  value: TriValue;
  onChange: (value: TriValue) => void;
  label: string;
  hint?: string;
  /** The default "Default" resolves to, when it is known. */
  effectiveDefault?: 'On' | 'Off';
  disabled?: boolean;
}

export default function TriSelect({
  id,
  value,
  onChange,
  label,
  hint,
  effectiveDefault,
  disabled,
}: TriSelectProps) {
  return (
    <div>
      <label htmlFor={id} className={labelClass}>
        {label}
      </label>
      <Select
        id={id}
        value={value}
        onChange={(v) => onChange(v as TriValue)}
        options={triOptions(effectiveDefault)}
        placeholder="Default"
        size="sm"
        disabled={disabled}
      />
      {hint ? <p className={helpClass}>{hint}</p> : null}
    </div>
  );
}
