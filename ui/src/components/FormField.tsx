import React from 'react';
import { errorClass, hintClass, labelClass } from '../lib/formStyles';

interface FormFieldProps {
  /** Element id of the control. */
  id: string;
  label: React.ReactNode;
  required?: boolean;
  /** The unit, the default or the effect of the value. */
  hint?: React.ReactNode;
  /** Replaces the hint. */
  error?: string;
  className?: string;
  children: React.ReactNode;
}

/** One field of a form: label, control, and the hint or the error below it. */
export default function FormField({ id, label, required, hint, error, className = '', children }: FormFieldProps) {
  return (
    <div className={`min-w-0 ${className}`}>
      <label htmlFor={id} className={labelClass}>
        {label}
        {required && <span aria-hidden="true" className="text-red-500">{' *'}</span>}
      </label>
      {children}
      {error ? <p className={errorClass}>{error}</p> : hint ? <p className={hintClass}>{hint}</p> : null}
    </div>
  );
}
