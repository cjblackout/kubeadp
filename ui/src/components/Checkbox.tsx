import React from 'react';

export interface CheckboxProps {
  id?: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: React.ReactNode;
  hint?: React.ReactNode;
  disabled?: boolean;
  className?: string;
  'aria-label'?: string;
  onClick?: React.MouseEventHandler<HTMLInputElement>;
}

export default function Checkbox({
  id,
  checked,
  onChange,
  label,
  hint,
  disabled = false,
  className = '',
  'aria-label': ariaLabel,
  onClick,
}: CheckboxProps) {
  const input = (
    <input
      id={id}
      type="checkbox"
      checked={checked}
      disabled={disabled}
      aria-label={ariaLabel}
      onClick={onClick}
      onChange={(e) => onChange(e.target.checked)}
      className="h-4 w-4 rounded border-stone-300 dark:border-stone-600 text-primary-600 focus:ring-primary-500 bg-white dark:bg-stone-800 disabled:opacity-50 disabled:cursor-not-allowed cursor-pointer"
    />
  );

  if (!label && !hint) {
    return <span className={className}>{input}</span>;
  }

  return (
    <label
      htmlFor={id}
      className={`inline-flex items-start gap-2.5 select-none ${
        disabled ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer'
      } ${className}`}
    >
      <span className="mt-0.5">{input}</span>
      <span className="flex flex-col">
        {label && (
          <span className="text-sm font-medium text-stone-700 dark:text-stone-200 leading-tight">
            {label}
          </span>
        )}
        {hint && (
          <span className="text-xs text-stone-400 dark:text-stone-400 mt-0.5">{hint}</span>
        )}
      </span>
    </label>
  );
}
