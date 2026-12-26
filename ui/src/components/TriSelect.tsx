// Copyright Contributors to the kubeadp project
import React from 'react';
import Select from './Select';
import { hintClass, labelClass } from '../lib/formStyles';

export type TriValue = '' | 'true' | 'false';

export function boolToTri(v: boolean | undefined): TriValue {
  return v === undefined ? '' : v ? 'true' : 'false';
}

export function triToBool(v: TriValue): boolean | undefined {
  return v === '' ? undefined : v === 'true';
}

export function triOptions(effectiveDefault?: string) {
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
  /** What "Default" stands for: "On", "Off" or where the value comes from. */
  effectiveDefault?: string;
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
        disabled={disabled}
      />
      {hint ? <p className={hintClass}>{hint}</p> : null}
    </div>
  );
}
