import React from 'react';
import Select from '../Select';
import { podInputClass, podLabelClass } from './styles';

export type QuantityKind = 'cpu' | 'memory';

export interface QuantityInputProps {
  label: string;
  kind: QuantityKind;
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  id?: string;
  disabled?: boolean;
}

const CPU_UNITS = [
  { value: 'm', label: 'm (millicores)' },
  { value: '', label: 'Cores' },
];

const MEMORY_UNITS = [
  { value: 'Ki', label: 'Ki' },
  { value: 'Mi', label: 'Mi' },
  { value: 'Gi', label: 'Gi' },
  { value: 'Ti', label: 'Ti' },
];

function parseQuantity(raw: string, kind: QuantityKind): { num: string; unit: string; custom: boolean } {
  const trimmed = raw.trim();
  if (!trimmed) {
    return { num: '', unit: kind === 'cpu' ? 'm' : 'Mi', custom: false };
  }
  if (kind === 'cpu') {
    const m = /^([0-9]+(?:\.[0-9]+)?)(m)?$/.exec(trimmed);
    if (!m) return { num: trimmed, unit: '', custom: true };
    return { num: m[1], unit: m[2] || '', custom: false };
  }
  const m = /^([0-9]+(?:\.[0-9]+)?)(Ki|Mi|Gi|Ti)$/.exec(trimmed);
  if (!m) return { num: trimmed, unit: '', custom: true };
  return { num: m[1], unit: m[2], custom: false };
}

export default function QuantityInput({
  label,
  kind,
  value,
  onChange,
  placeholder,
  id,
  disabled = false,
}: QuantityInputProps) {
  const parsed = parseQuantity(value, kind);
  const units = kind === 'cpu' ? CPU_UNITS : MEMORY_UNITS;

  if (parsed.custom) {
    return (
      <div>
        <label htmlFor={id} className={podLabelClass}>
          {label}
        </label>
        <input
          id={id}
          type="text"
          value={value}
          disabled={disabled}
          onChange={(e) => onChange(e.target.value)}
          placeholder={placeholder}
          className={`${podInputClass} font-mono`}
        />
      </div>
    );
  }

  return (
    <div>
      <label htmlFor={id} className={podLabelClass}>
        {label}
      </label>
      <div className="flex items-stretch gap-1.5">
        <input
          id={id}
          type="number"
          min="0"
          step={kind === 'cpu' && parsed.unit === '' ? '0.1' : '1'}
          value={parsed.num}
          disabled={disabled}
          onChange={(e) => {
            const nextNum = e.target.value;
            onChange(nextNum ? `${nextNum}${parsed.unit}` : '');
          }}
          placeholder={placeholder}
          className={`${podInputClass} font-mono flex-1 min-w-0`}
        />
        <div className="w-32 shrink-0">
          <Select
            value={parsed.unit}
            onChange={(nextUnit) => {
              onChange(parsed.num ? `${parsed.num}${nextUnit}` : '');
            }}
            options={units}
            size="sm"
            disabled={disabled}
            aria-label={`${label} Unit`}
          />
        </div>
      </div>
    </div>
  );
}
