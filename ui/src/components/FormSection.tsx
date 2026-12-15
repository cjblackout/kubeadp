import React from 'react';

export interface FormSectionProps {
  title?: string;
  description?: string;
  children: React.ReactNode;
  className?: string;
}

/**
 * Standard form card container matching the established dashboard card styling.
 * Wraps its content tightly (no extra min-height or clipping overflow-hidden).
 */
export default function FormSection({
  title,
  description,
  children,
  className = '',
}: FormSectionProps) {
  return (
    <div
      className={`bg-white dark:bg-stone-800/60 rounded-xl border border-stone-200 dark:border-stone-700 shadow-card w-full max-w-3xl ${className}`}
    >
      {(title || description) && (
        <div className="px-6 py-5 border-b border-stone-100 dark:border-stone-700/70">
          {title && (
            <h2 className="font-display text-xl font-bold text-stone-900 dark:text-stone-100">
              {title}
            </h2>
          )}
          {description && (
            <p className="text-sm text-stone-400 dark:text-stone-400 mt-0.5">{description}</p>
          )}
        </div>
      )}
      <div className="px-6 py-5">{children}</div>
    </div>
  );
}
