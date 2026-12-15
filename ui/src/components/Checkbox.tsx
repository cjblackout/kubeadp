import React, { useEffect, useRef } from 'react';

export interface CheckboxProps {
  id?: string;
  checked: boolean;
  indeterminate?: boolean;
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
  indeterminate = false,
  onChange,
  label,
  hint,
  disabled = false,
  className = '',
  'aria-label': ariaLabel,
  onClick,
}: CheckboxProps) {
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (inputRef.current) {
      inputRef.current.indeterminate = indeterminate;
    }
  }, [indeterminate]);

  const isActive = checked || indeterminate;

  const control = (
    <span className="relative inline-flex h-4 w-4 items-center justify-center shrink-0">
      <input
        ref={inputRef}
        id={id}
        type="checkbox"
        checked={checked}
        disabled={disabled}
        aria-label={ariaLabel}
        aria-checked={indeterminate ? 'mixed' : checked}
        onClick={onClick}
        onChange={(e) => onChange(e.target.checked)}
        className="peer sr-only"
      />
      <span
        aria-hidden="true"
        className={`flex h-4 w-4 items-center justify-center rounded-[5px] border transition-all duration-150 peer-focus-visible:ring-2 peer-focus-visible:ring-primary-500/40 peer-focus-visible:ring-offset-1 ${
          isActive
            ? 'border-primary-600 bg-primary-600 text-white dark:border-primary-500 dark:bg-primary-500'
            : 'border-stone-300 bg-white hover:border-stone-400 dark:border-stone-600 dark:bg-stone-800 dark:hover:border-stone-500'
        } ${disabled ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer'}`}
      >
        {indeterminate ? (
          <svg className="h-3 w-3" viewBox="0 0 12 12" fill="none" stroke="currentColor" strokeWidth="2.2">
            <path d="M2.5 6h7" strokeLinecap="round" />
          </svg>
        ) : checked ? (
          <svg className="h-3 w-3" viewBox="0 0 12 12" fill="none" stroke="currentColor" strokeWidth="2.2">
            <path d="M2.5 6.2L5 8.7L9.5 3.5" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        ) : null}
      </span>
    </span>
  );

  if (!label && !hint) {
    return (
      <label
        htmlFor={id}
        className={`inline-flex items-center ${disabled ? 'cursor-not-allowed' : 'cursor-pointer'} ${className}`}
      >
        {control}
      </label>
    );
  }

  if (!hint) {
    return (
      <label
        htmlFor={id}
        className={`inline-flex items-center gap-2.5 select-none ${
          disabled ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer'
        } ${className}`}
      >
        {control}
        {label && (
          <span className="text-sm font-medium text-stone-700 dark:text-stone-200 leading-5">
            {label}
          </span>
        )}
      </label>
    );
  }

  return (
    <label
      htmlFor={id}
      className={`inline-flex items-start gap-2.5 select-none ${
        disabled ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer'
      } ${className}`}
    >
      <span className="inline-flex h-5 items-center shrink-0">{control}</span>
      <span className="flex flex-col">
        {label && (
          <span className="text-sm font-medium text-stone-700 dark:text-stone-200 leading-5">
            {label}
          </span>
        )}
        <span className="text-xs text-stone-400 dark:text-stone-400 mt-0.5 leading-4">{hint}</span>
      </span>
    </label>
  );
}
