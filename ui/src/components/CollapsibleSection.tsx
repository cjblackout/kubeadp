import React, { useEffect, useId, useState } from 'react';

export interface CollapsibleSectionProps {
  title: string;
  description?: string;
  defaultOpen?: boolean;
  hasError?: boolean;
  children: React.ReactNode;
  className?: string;
  id?: string;
}

export default function CollapsibleSection({
  title,
  description,
  defaultOpen = false,
  hasError = false,
  children,
  className = '',
  id,
}: CollapsibleSectionProps) {
  const [isOpen, setIsOpen] = useState(defaultOpen || hasError);
  const generatedId = useId();
  const contentId = id ? `${id}-content` : `collapsible-${generatedId}`;

  useEffect(() => {
    if (hasError) {
      setIsOpen(true);
    }
  }, [hasError]);

  return (
    <section
      id={id}
      className={`rounded-xl border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-800/60 overflow-hidden ${className}`}
    >
      <button
        type="button"
        aria-expanded={isOpen}
        aria-controls={contentId}
        onClick={() => setIsOpen((prev) => !prev)}
        className="w-full flex items-center justify-between px-4 py-3 text-left hover:bg-stone-50 dark:hover:bg-stone-800 transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500"
      >
        <div>
          <div className="flex items-center gap-2">
            <span className="text-sm font-display font-semibold text-stone-800 dark:text-stone-100">
              {title}
            </span>
            {hasError && (
              <span className="inline-block w-2 h-2 rounded-full bg-red-500" aria-label="Contains validation error" />
            )}
          </div>
          {description && (
            <p className="text-xs text-stone-400 dark:text-stone-400 mt-0.5">{description}</p>
          )}
        </div>
        <svg
          className={`w-4 h-4 text-stone-400 dark:text-stone-400 transition-transform duration-150 shrink-0 ${
            isOpen ? 'rotate-180' : ''
          }`}
          viewBox="0 0 20 20"
          fill="currentColor"
          aria-hidden="true"
        >
          <path
            fillRule="evenodd"
            d="M5.23 7.21a.75.75 0 011.06.02L10 11.168l3.71-3.938a.75.75 0 111.08 1.04l-4.25 4.5a.75.75 0 01-1.08 0l-4.25-4.5a.75.75 0 01.02-1.06z"
            clipRule="evenodd"
          />
        </svg>
      </button>
      {isOpen && (
        <div
          id={contentId}
          className="px-4 py-4 border-t border-stone-100 dark:border-stone-700/70 space-y-4"
        >
          {children}
        </div>
      )}
    </section>
  );
}
