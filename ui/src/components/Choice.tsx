import { useState } from 'react';
import { monoInputClass } from '../lib/formStyles';
import Select, { type SelectOption } from './Select';

const OTHER = '__other__';

interface ChoiceProps {
  id?: string;
  value: string;
  onChange: (value: string) => void;
  options: SelectOption[];
  /** Label of the empty choice. Without it the value is required. */
  emptyLabel?: string;
  loading?: boolean;
  disabled?: boolean;
  placeholder?: string;
  /** Example in the text box. */
  example?: string;
  size?: 'sm' | 'md';
  inputClassName?: string;
  'aria-label'?: string;
}

/**
 * A dropdown of the known values. "Other" takes a value that is not listed;
 * a required value without known ones is a text box.
 */
export default function Choice({
  id,
  value,
  onChange,
  options,
  emptyLabel,
  loading = false,
  disabled = false,
  placeholder,
  example,
  size,
  inputClassName = monoInputClass,
  'aria-label': ariaLabel,
}: ChoiceProps) {
  const [other, setOther] = useState(false);
  const typing = other || (value !== '' && !options.some((o) => o.value === value));
  const textBox = (label?: string, boxId?: string) => (
    <input
      id={boxId}
      type="text"
      value={value}
      onChange={(e) => onChange(e.target.value)}
      disabled={disabled}
      placeholder={example}
      aria-label={label}
      className={inputClassName}
    />
  );

  if (loading) {
    return (
      <Select id={id} aria-label={ariaLabel} size={size} value={value} onChange={() => {}} options={value ? [{ value, label: value }] : []} placeholder="Loading" disabled />
    );
  }
  if (options.length === 0 && emptyLabel === undefined) return textBox(ariaLabel, id);
  return (
    <div className="space-y-1.5">
      <Select
        id={id}
        aria-label={ariaLabel}
        size={size}
        value={typing ? OTHER : value}
        onChange={(next) => {
          setOther(next === OTHER);
          onChange(next === OTHER ? '' : next);
        }}
        options={[
          ...(emptyLabel !== undefined ? [{ value: '', label: emptyLabel }] : []),
          ...options,
          { value: OTHER, label: 'Other' },
        ]}
        placeholder={placeholder}
        disabled={disabled}
      />
      {typing && textBox(ariaLabel ? `${ariaLabel}: Other` : 'Other value')}
    </div>
  );
}

export const choices = (values: string[]): SelectOption[] => values.map((value) => ({ value, label: value }));
